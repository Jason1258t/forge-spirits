package office

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"slices"
	"strings"

	st "forge.local/contracts/storage/v1"
	t "forge.local/contracts/taskservice/v1"
)

// JournalAccess is supplied by the operator separately from an order.
// An assignment never grants itself access to a task or its files.
type JournalAccess struct {
	Authority, Project, Task, Actor, Order, Kind, Attempt string
	Append, Confirm                                       bool
	Diagnostics                                           []string
}

// TaskJournal delegates persistence to the task authority. A service receives
// an authenticated actor and order, never a caller-selected task or blob path.
type TaskJournal struct {
	Access JournalAccess
	Office *Store
	Tasks  t.Catalog
	Writer t.WorkspaceEditor
	Blobs  st.BlobStore
}

type JournalQuery struct {
	Project, Order, Kind, Query string
	After                       uint64
	Limit                       int
	Brief                       bool
}
type JournalPage struct {
	Entries                  []t.Entry
	After, Version, Revision uint64
	Archived                 bool
}

func (j TaskJournal) scope(ctx context.Context, actor, project, id string, receipt bool) (*Order, t.Task, error) {
	if j.Office == nil || j.Tasks == nil {
		return nil, t.Task{}, ErrDisabled
	}
	res, err := j.Office.Do(ctx, actor, Request{Action: "show", Project: project, ID: id})
	if err != nil {
		return nil, t.Task{}, err
	}
	o := res.Order
	if o == nil || o.Task == "" || o.Project != project || o.Target != actor || o.State != "running" && o.State != "approved" || !receipt && !j.Office.now().Before(o.Deadline) || j.Office.cfg.Projects[project][o.Sender] != o.SenderRole || !j.Office.cfg.Policies[project].permits(o.Kind, o.Subject, o.Destination) {
		return nil, t.Task{}, ErrDenied
	}
	a := j.Access
	if a.Authority == "" || a.Project != project || a.Task != o.Task || a.Actor != actor ||
		a.Order != o.ID || a.Kind != o.Kind || a.Attempt != o.Attempt || receipt && !a.Confirm {
		return nil, t.Task{}, ErrDenied
	}
	source, err := j.Tasks.AuthorityID(ctx)
	if err != nil {
		return nil, t.Task{}, err
	}
	if source != a.Authority {
		return nil, t.Task{}, ErrDenied
	}
	key := t.Key{ProjectID: project, TaskID: o.Task}
	v, err := j.Tasks.Get(ctx, key)
	if err != nil {
		return nil, t.Task{}, err
	}
	if v.Key != key {
		return nil, t.Task{}, ErrDenied
	}
	return o, v, nil
}

func visible(n t.Entry, o *Order) bool {
	return (n.OrderID == "" || n.OrderID == o.ID) && !sensitive.MatchString(n.Text+"\n"+n.Evidence)
}

func (j TaskJournal) Read(ctx context.Context, actor string, q JournalQuery) (JournalPage, error) {
	var page JournalPage
	o, v, err := j.scope(ctx, actor, q.Project, q.Order, false)
	if err != nil {
		return page, err
	}
	page.Revision = v.Revision
	page.After = q.After
	if v.Workspace == nil {
		return page, nil
	}
	page.Version = v.Workspace.Version
	page.Archived = v.Workspace.Archived
	if q.Limit <= 0 || q.Limit > 100 {
		q.Limit = 20
	}
	for _, n := range v.Workspace.Journal {
		if n.Sequence <= q.After {
			continue
		}
		page.After = n.Sequence
		if !visible(n, o) || q.Kind != "" && q.Kind != n.Kind || !strings.Contains(strings.ToLower(n.Text), strings.ToLower(q.Query)) {
			continue
		}
		if q.Brief {
			text := []rune(n.Text)
			if len(text) > 160 {
				n.Text = string(text[:160]) + "…"
			}
		}
		page.Entries = append(page.Entries, n)
		if len(page.Entries) == q.Limit {
			break
		}
	}
	return page, nil
}

// Evidence only opens a diagnostic file referenced by a visible entry.
func (j TaskJournal) Evidence(ctx context.Context, actor, project, id string, sequence uint64) (io.ReadCloser, error) {
	o, v, err := j.scope(ctx, actor, project, id, false)
	if err != nil {
		return nil, err
	}
	if j.Blobs == nil {
		return nil, ErrDisabled
	}
	if v.Workspace == nil || sequence == 0 || sequence > uint64(len(v.Workspace.Journal)) {
		return nil, ErrDenied
	}
	n := v.Workspace.Journal[sequence-1]
	if !visible(n, o) || n.Sequence != sequence || n.AttachmentID == "" || !slices.Contains(j.Access.Diagnostics, n.AttachmentID) {
		return nil, ErrDenied
	}
	for _, a := range v.Workspace.Attachments {
		if a.Purpose == "diagnostic" && a.ID == n.AttachmentID {
			return j.Blobs.Open(ctx, st.Object{ProjectID: project, ArtifactID: a.ID, SHA256: a.SHA256, SizeBytes: a.SizeBytes})
		}
	}
	return nil, ErrDenied
}

func (j TaskJournal) Append(ctx context.Context, actor, project, id, key string, revision, version uint64, n t.Note) error {
	o, v, err := j.scope(ctx, actor, project, id, false)
	if err != nil {
		return err
	}
	if j.Writer == nil {
		return ErrDisabled
	}
	if !j.Access.Append || o.State != "running" || !refPattern.MatchString(key) || sensitive.MatchString(n.Text+"\n"+n.Evidence) {
		return ErrDenied
	}
	if !j.sameAuthority(ctx, j.Writer) {
		return ErrDenied
	}
	if n.AttachmentID != "" {
		if !slices.Contains(j.Access.Diagnostics, n.AttachmentID) {
			return ErrDenied
		}
		allowed := false
		if v.Workspace != nil {
			for _, entry := range v.Workspace.Journal {
				if entry.AttachmentID == n.AttachmentID && visible(entry, o) {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return ErrDenied
		}
	}
	n.OrderID, n.AttemptID = o.ID, o.Attempt
	_, err = j.Writer.Amend(ctx, t.Write{ActorID: "office-" + actor, IdempotencyKey: key}, v.Key, revision, t.Edit{Version: version, Note: &n})
	return err
}

// ConfirmCheck consumes a sealed, predeclared check. Generic office activity,
// an approved order for another package and journal notes cannot close a task.
func (j TaskJournal) ConfirmCheck(ctx context.Context, resolver t.OrderResolver, actor, project, id string) error {
	o, v, err := j.scope(ctx, actor, project, id, true)
	if err != nil {
		return err
	}
	if resolver == nil || !j.sameAuthority(ctx, resolver) || id == "deploy" || o.State != "approved" || o.Kind != "acceptance" || o.Verdict != "pass" || v.Workspace == nil || v.Workspace.Implementation == nil {
		return ErrDenied
	}
	p := v.Workspace.Implementation
	if p.AttemptID != o.Attempt || p.SHA256 != o.Subject {
		return ErrDenied
	}
	var evidence string
	for _, event := range o.History {
		if event.State == "submitted" && event.Actor == actor {
			evidence = event.Evidence
		}
	}
	if evidence == "" {
		return ErrDenied
	}
	op := fmt.Sprintf("office-%x", sha256.Sum256([]byte(project+"/"+id+"/"+o.Attempt)))
	r := t.OrderResult{ID: id, AttemptID: p.AttemptID, Commit: p.Commit, OperationID: op, Evidence: evidence}
	if old := v.Receipt(id); old != nil {
		if *old == r {
			return nil
		}
		return ErrConflict
	}
	_, err = resolver.ResolveOrder(ctx, t.Write{ActorID: p.WorkerID, IdempotencyKey: op}, v.Key, v.Revision, r)
	return err
}

func (j TaskJournal) sameAuthority(ctx context.Context, port any) bool {
	catalog, ok := port.(t.Catalog)
	if !ok {
		return false
	}
	a, err := j.Tasks.AuthorityID(ctx)
	if err != nil || a == "" {
		return false
	}
	b, err := catalog.AuthorityID(ctx)
	return err == nil && a == b
}
