package taskservice

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func NewWorkspace(k Key, actor string, now time.Time) *Workspace {
	sum := sha256.Sum256([]byte(k.ProjectID + "/" + k.TaskID))
	return &Workspace{Number: fmt.Sprintf("%X", sum[:5]), Author: actor, CreatedAt: now, UpdatedAt: now}
}

func copyWorkspace(v Task) Task {
	w := *v.Workspace
	w.Journal = slices.Clone(w.Journal)
	w.History = slices.Clone(w.History)
	w.Marks = slices.Clone(w.Marks)
	w.Attachments = slices.Clone(w.Attachments)
	w.Receipts = slices.Clone(w.Receipts)
	v.Workspace = &w
	return v
}

func (w *Workspace) log(actor string, now time.Time, n Note) {
	w.Version++
	w.UpdatedAt = now
	w.Journal = append(w.Journal, Entry{Note: n, Actor: actor, At: now, Sequence: uint64(len(w.Journal)) + 1})
}

var secret = regexp.MustCompile("(?i)(bearer[ ]+[^ ]+|-----BEGIN [A-Z ]*PRIVATE KEY|github_pat_|gh[pousr]_[a-z0-9]{20,}|https?://[^/[:space:]]+@|(?:password|api[_-]?key|token|secret)[ ]*[:=][ ]*[^ ]+)")

func textOK(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max && !strings.ContainsRune(s, 0)
}
func validateDetails(d Details) error {
	if d.Priority < 0 || d.Priority > 5 || len(d.Checklist) > 1000 || len(d.Documents) > 64 || len(d.Orders) > 64 || len(d.Tags) > 100 || len(d.Constraints) > 65536 {
		return ErrInvalidRequest
	}
	if d.SourceURL != "" {
		u, err := url.Parse(d.SourceURL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return ErrInvalidRequest
		}
	}
	seen := map[string]bool{}
	for _, id := range d.Orders {
		if !token.MatchString(id) || seen[id] || id == "deploy" && d.Feature == nil {
			return ErrInvalidRequest
		}
		seen[id] = true
	}
	seen = map[string]bool{}
	for _, item := range d.Checklist {
		if !token.MatchString(item.ID) || seen[item.ID] || !textOK(item.Text, 2048) || len(item.Evidence) > 1024 {
			return ErrInvalidRequest
		}
		seen[item.ID] = true
	}
	seen = map[string]bool{}
	selected := d.PlanID == ""
	for _, doc := range d.Documents {
		if !token.MatchString(doc.ID) || seen[doc.ID] || !textOK(doc.Title, 512) || len(doc.Body) > 256<<10 || doc.Kind != "plan" && doc.Kind != "document" {
			return ErrInvalidRequest
		}
		seen[doc.ID] = true
		if doc.Kind == "plan" && doc.ID == d.PlanID {
			selected = true
		}
	}
	if !selected {
		return ErrInvalidRequest
	}
	return nil
}

func (w *Workspace) updateDetails(d Details, actor string, now time.Time) {
	old := map[string]Item{}
	for _, i := range w.Details.Checklist {
		old[i.ID] = i
	}
	for _, i := range d.Checklist {
		if old[i.ID] != i {
			w.Marks = append(w.Marks, Mark{Item: i, Actor: actor, At: now})
		}
		delete(old, i.ID)
	}
	for _, i := range w.Details.Checklist {
		if _, removed := old[i.ID]; removed {
			w.Marks = append(w.Marks, Mark{Item: i, Actor: actor, At: now, Removed: true})
		}
	}
	for _, doc := range d.Documents {
		var version uint64
		for _, e := range w.History {
			if e.ID == doc.ID {
				version = e.Version
			}
		}
		if !slices.ContainsFunc(w.Details.Documents, func(old Document) bool { return reflect.DeepEqual(doc, old) }) {
			w.History = append(w.History, Edition{Document: doc, Actor: actor, At: now, Version: version + 1})
		}
	}
	w.Details = d
}

func (w *Workspace) hasFile(id string) bool {
	return slices.ContainsFunc(w.Attachments, func(a Attachment) bool { return a.ID == id })
}

func amendFiles(w *Workspace, e Edit) (bool, error) {
	essential := false
	if e.Attachment != nil && len(e.Attachments) > 0 || e.Detach != "" && len(e.DetachIDs) > 0 || len(e.DetachIDs) > 128 || len(e.Attachments) > 128 {
		return false, ErrInvalidRequest
	}
	remove := e.DetachIDs
	if e.Detach != "" {
		remove = []string{e.Detach}
	}
	for _, id := range remove {
		if !w.hasFile(id) || slices.ContainsFunc(w.Journal, func(n Entry) bool { return n.AttachmentID == id }) {
			return false, ErrState
		}
		for i, a := range w.Attachments {
			if a.ID == id {
				essential = essential || a.Purpose == "input"
				w.Attachments = slices.Delete(w.Attachments, i, i+1)
				break
			}
		}
	}
	add := e.Attachments
	if e.Attachment != nil {
		add = []Attachment{*e.Attachment}
	}
	for _, a := range add {
		if !token.MatchString(a.ID) || w.hasFile(a.ID) || slices.Contains(remove, a.ID) || !textOK(a.Name, 255) || strings.ContainsAny(a.Name, "/\\\r\n") || !digest.MatchString(a.SHA256) || a.SizeBytes <= 0 || a.SizeBytes > 8<<20 || a.Purpose != "input" && a.Purpose != "diagnostic" {
			return false, ErrInvalidRequest
		}
		w.Attachments = append(w.Attachments, a)
		essential = essential || a.Purpose == "input"
	}
	var total int64
	for _, a := range w.Attachments {
		total += a.SizeBytes
	}
	if total > 64<<20 || len(w.Attachments) > 128 {
		return false, ErrInvalidRequest
	}
	return essential, nil
}

// ApplyEdit edits the current card under a project lock. Only changes in
// execution inputs bump Revision. All edits advance the journal cursor.
func ApplyEdit(cards map[string]Task, k Key, rev uint64, e Edit, actor string, now time.Time) (Task, error) {
	v := cards[k.TaskID]
	if v.Key != k {
		return v, ErrNotFound
	}
	if v.Workspace == nil {
		v.Workspace = NewWorkspace(k, actor, now)
	}
	v = copyWorkspace(v)
	w := v.Workspace
	if v.Revision != rev || w.Version != e.Version {
		return v, ErrConflict
	}
	if w.Archived || v.Status == "cancelled" || v.Status == "done" {
		return v, ErrState
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > 1<<20 || secret.Match(raw) || actor == "" {
		return v, ErrInvalidRequest
	}
	essential, err := amendFiles(w, e)
	if err != nil {
		return v, err
	}
	if e.Fields != nil {
		f := *e.Fields
		if !textOK(f.Title, 512) || utf8.RuneCountInString(f.Description) > 16384 {
			return v, ErrInvalidRequest
		}
		for _, s := range f.Criteria {
			if !textOK(s, 1024) {
				return v, ErrInvalidRequest
			}
		}
		essential = essential || !reflect.DeepEqual(f, v.Fields)
		v.Fields = f
	}
	if e.Details != nil {
		d := *e.Details
		if !reflect.DeepEqual(d.Feature, w.Details.Feature) {
			for _, member := range Members(cards, v) {
				if member.Workspace != nil && (member.Status == "running" || member.Workspace.Implementation != nil) {
					return v, ErrState
				}
			}
		}
		if err := validateDetails(d); err != nil {
			return v, err
		}
		essential = essential || !reflect.DeepEqual(d, w.Details)
		w.updateDetails(d, actor, now)
	}
	if essential && (v.Status == "running" || v.Status == "verified") {
		return v, ErrState
	}
	if e.Cancel || e.Revoke {
		if e.Cancel && e.Revoke || essential || v.Status == "running" || w.Deployment != nil || len(w.Receipts) > 0 || e.Revoke && v.Status != "verified" {
			return v, ErrState
		}
		if f := v.Feature(); f != nil {
			for _, m := range Members(cards, v) {
				if e.Cancel && m.Workspace != nil && (m.Status == "running" || m.Workspace.Implementation != nil) {
					return v, ErrState
				}
				if m.Workspace != nil && (m.Workspace.Deployment != nil || m.Feature().Position >= f.Position && (m.Status == "running" || m.Status == "done" || len(m.Workspace.Receipts) > 0)) {
					return v, ErrState
				}
			}
		}
		essential = true
		if e.Cancel {
			v.Status = "cancelled"
			w.Archived = true
		} else {
			v.Status = "failed"
		}
	}
	if err := ValidateGraph(cards, v); err != nil {
		return v, err
	}
	if essential {
		v.Revision++
		if v.Status == "queued" || v.Status == "blocked" {
			v.Status = "blocked"
			candidate := maps.Clone(cards)
			candidate[k.TaskID] = v
			if Ready(candidate, v) {
				v.Status = "queued"
			}
		}
	}
	if e.Note != nil {
		n := e.Note
		if !textOK(n.Kind, 48) || !textOK(n.Text, 16384) || len(n.Evidence) > 1024 || n.AttachmentID != "" && !w.hasFile(n.AttachmentID) || n.DocumentID != "" && !slices.ContainsFunc(w.History, func(h Edition) bool { return h.ID == n.DocumentID }) || n.Kind == "confirmed" || n.Kind == "intent" || n.Kind == "attempt" {
			return v, ErrInvalidRequest
		}
		w.log(actor, now, *n)
	} else {
		msg := "Карточка обновлена"
		switch {
		case e.Cancel:
			msg = "Задача отменена"
		case e.Revoke:
			msg = "Реализация отозвана"
		case e.Attachment != nil:
			msg = "Добавлен файл " + e.Attachment.Name
		case e.Detach != "":
			msg = "Файл отвязан"
		case rev == 0:
			msg = "Карточка создана"
		case len(e.Attachments)+len(e.DetachIDs) > 0:
			msg = "Материалы обновлены"
		case e.Fields == nil && e.Details == nil:
			return v, ErrInvalidRequest
		}
		w.log(actor, now, Note{Kind: "edit", Text: msg})
	}
	return v, nil
}

func ApplyCreate(cards map[string]Task, k Key, e Edit, actor string, now time.Time) (Task, error) {
	if k.ProjectID == "" || k.TaskID == "" || e.Version != 0 || e.Fields == nil || e.Details == nil || e.Attachment != nil || e.Detach != "" || len(e.DetachIDs) != 0 || e.Note != nil || e.Cancel || e.Revoke {
		return Task{}, ErrInvalidRequest
	}
	if _, exists := cards[k.TaskID]; exists {
		return Task{}, ErrConflict
	}
	// Use a private map so failed validation cannot leave a partial card.
	snapshot := make(map[string]Task, len(cards)+1)
	for id, v := range cards {
		snapshot[id] = v
	}
	snapshot[k.TaskID] = Task{Key: k, Status: "pending"}
	return ApplyEdit(snapshot, k, 0, e, actor, now)
}
