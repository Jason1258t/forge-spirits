package backend

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	ts "forge.local/contracts/taskservice/v1"
)

func card(t ts.Task) object {
	if !slices.Contains([]string{"pending", "queued", "running", "blocked", "review", "verified", "done", "failed", "cancelled"}, t.Status) {
		t.Status = "unknown"
	}
	out := object{"projectId": t.ProjectID, "taskId": t.TaskID, "revision": decimal(t.Revision), "generation": t.Generation, "status": t.Status,
		"fields": object{"title": t.Fields.Title, "description": t.Fields.Description, "criteria": append([]string{}, t.Fields.Criteria...), "dependsOn": append([]string{}, t.Fields.DependsOn...)}}
	if t.Workspace != nil {
		out["workspace"] = t.Workspace
	}
	return out
}

func (q *request) tasks() (any, error) {
	k := ts.Key{ProjectID: q.Project, TaskID: q.Task}
	w := ts.Write{ActorID: q.actor, IdempotencyKey: q.key}
	var t ts.Task
	var err error
	var f ts.Fields
	if q.Operation == "createTask" || q.Operation == "replaceTaskFields" {
		if err = json.Unmarshal(encode(q.body), &f); err != nil {
			return nil, invalid
		}
	}
	switch q.Operation {
	case "taskCapabilities":
		if !q.allowed(Access{Operation: "listTasks", Project: q.Project}) {
			return nil, denied
		}
		if _, err := q.catalog.List(q, q.Project, ts.Page{Limit: 1}); err != nil {
			return nil, err
		}
		_, ok := q.editor.(ts.WorkspaceEditor)
		_, full := q.editor.(ts.FullCreator)
		_, files := q.editor.(attachmentEditor)
		status := "unsupported"
		if files && q.files != nil {
			authority, e := q.uploadAuthority(q.editor.(attachmentEditor))
			if e == nil {
				_, _, e = q.attachmentScope(authority)
			}
			switch {
			case e == nil:
				status = "ready"
			case errors.Is(e, problem{409, "attachments_disabled"}):
				status = "disabled"
			case !errors.Is(e, unsupportedWorkspace):
				status = "unavailable"
			}
		}
		return object{"workspace": ok, "attachments": status == "ready", "attachmentStatus": status, "fullCreate": full && ok}, nil
	case "createFullTask":
		creator, ok := q.editor.(ts.FullCreator)
		if !ok {
			return nil, unsupportedWorkspace
		}
		if !q.allowed(Access{Operation: "createTask", Project: q.Project}) {
			return nil, denied
		}
		var edit ts.Edit
		if err := json.Unmarshal(encode(q.body), &edit); err != nil {
			return nil, invalid
		}
		if receipt, err := q.prepareFiles(w, k, edit); err != nil {
			return nil, err
		} else if receipt != nil {
			t = *receipt
			break
		}
		t, err = creator.CreateFull(q, w, q.Project, edit)
	case "amendTask":
		t, err = q.amend(w, k)
	case "listProjects", "listTasks":
		return q.catalogPage()
	case "getTask":
		t, err = q.catalog.Get(q, k)
	case "createTask":
		if creator, ok := q.editor.(ts.WorkspaceCreator); ok {
			t, err = creator.CreateWithWorkspace(q, w, q.Project, f)
		} else {
			t, err = q.editor.Create(q, w, q.Project, f)
		}
	case "replaceTaskFields":
		t, err = q.editor.Replace(q, w, k, q.rev, f)
	case "deleteTask":
		return nil, q.editor.Delete(q, w, k, q.rev)
	case "enqueueTask":
		t, err = q.editor.Enqueue(q, w, k, q.rev)
	}
	if err != nil {
		return nil, err
	}
	if t.ProjectID != q.Project || q.Task != "" && t.TaskID != q.Task {
		return nil, ts.ErrUnavailable
	}
	// A legacy write-only role may receive its v1 receipt but never journal
	// or attachment metadata from a task it cannot read.
	if t.Workspace != nil && !q.allowed(Access{Operation: "getTask", Project: t.ProjectID, Task: t.TaskID}) {
		t.Workspace = nil
	}
	return card(t), nil
}

func (q *request) catalogPage() (object, error) {
	authority, err := q.catalog.AuthorityID(q)
	if err != nil || authority == "" {
		return nil, ts.ErrUnavailable
	}
	scope := q.scope("page", authority, q.Operation, q.Project)
	if q.page.PageToken != "" {
		q.page.PageToken, err = q.resolve(scope, q.page.PageToken)
		if err != nil {
			return nil, err
		}
	}
	items := []object{}
	var next string
	out := object{"nextCursor": nil}
	if q.Operation == "listProjects" {
		p, err := q.catalog.Projects(q, q.page)
		if err != nil {
			return nil, err
		}
		next = p.NextPageToken
		for _, v := range p.Items {
			if q.allowed(Access{Operation: "listTasks", Project: v.ProjectID}) {
				archived, rev, err := archiveState(q, q.db, authority, v.ProjectID)
				if err != nil {
					return nil, err
				}
				items = append(items, object{"projectId": v.ProjectID, "name": v.Name, "archive": archiveResult(archived, rev)})
			}
		}
	} else {
		p, err := q.catalog.List(q, q.Project, q.page)
		if err != nil {
			return nil, err
		}
		next = p.NextPageToken
		for _, v := range p.Items {
			if v.ProjectID != q.Project {
				return nil, ts.ErrUnavailable
			}
			if q.allowed(Access{Operation: "getTask", Project: q.Project, Task: v.TaskID}) {
				// Do not broadcast journal text or historical evidence on list pages.
				if v.Workspace != nil {
					summary := *v.Workspace
					summary.Journal, summary.History, summary.Marks = nil, nil, nil
					v.Workspace = &summary
				}
				items = append(items, card(v))
			}
		}
		out["cursor"], err = q.cursor(q.scope("project", authority, q.Project), p.Cursor)
		if err != nil {
			return nil, err
		}
	}
	out["items"] = items
	if next != "" {
		out["nextCursor"], err = q.cursor(scope, next)
	}
	return out, err
}

var unsupportedWorkspace = problem{501, "unsupported"}

func (q *request) amend(w ts.Write, k ts.Key) (ts.Task, error) {
	editor, ok := q.editor.(ts.WorkspaceEditor)
	if !ok {
		return ts.Task{}, unsupportedWorkspace
	}
	if !q.allowed(Access{Operation: "getTask", Project: k.ProjectID, Task: k.TaskID}) {
		return ts.Task{}, denied
	}
	var edit ts.Edit
	if err := json.Unmarshal(encode(q.body), &edit); err != nil {
		return ts.Task{}, invalid
	}
	// Authorization is per effect even when the editor saves several sections together.
	check := func(action string) bool {
		return q.allowed(Access{Operation: "amendTask", Project: k.ProjectID, Task: k.TaskID, Action: action})
	}
	if (edit.Details != nil || edit.Fields != nil) && !q.allowed(Access{Operation: "replaceTaskFields", Project: k.ProjectID, Task: k.TaskID}) ||
		edit.Cancel && !check("cancel") || edit.Revoke && !check("revoke") ||
		edit.Note != nil && !check("note") {
		return ts.Task{}, denied
	}
	if receipt, err := q.prepareFiles(w, k, edit); err != nil {
		return ts.Task{}, err
	} else if receipt != nil {
		return *receipt, nil
	}
	return editor.Amend(q, w, k, q.rev, edit)
}

// Reject the entire batch before making any change. During creation the
// attachment grant applies to the project, before any task ID exists.
func (q *request) prepareFiles(w ts.Write, k ts.Key, edit ts.Edit) (*ts.Task, error) {
	files := edit.Attachments
	if edit.Attachment != nil {
		if len(files) > 0 {
			return nil, invalid
		}
		files = []ts.Attachment{*edit.Attachment}
	}
	detach := edit.DetachIDs
	if edit.Detach != "" {
		if len(detach) > 0 {
			return nil, invalid
		}
		detach = []string{edit.Detach}
	}
	allowed := func(action, id string) bool {
		return q.allowed(Access{Operation: q.Operation, Project: q.Project, Task: q.Task, Action: action, Artifact: id})
	}
	seen := map[string]bool{}
	for _, id := range detach {
		if !idPattern.MatchString(id) || seen[id] {
			return nil, invalid
		}
		if !allowed("detach", id) {
			return nil, denied
		}
		seen[id] = true
	}
	var total int64
	for _, a := range files {
		total += a.SizeBytes
		if seen[a.ID] || total > 64<<20 {
			return nil, invalid
		}
		if !allowed("attach", a.ID) || !q.allowed(Access{Operation: "uploadTaskAttachment", Project: q.Project, Action: a.Purpose}) {
			return nil, denied
		}
		seen[a.ID] = true
	}
	if len(files) == 0 && len(detach) == 0 && (edit.Note == nil || edit.Note.AttachmentID == "") {
		return nil, nil
	}
	editor, ok := q.editor.(attachmentEditor)
	if !ok {
		return nil, unsupportedWorkspace
	}
	authority, err := q.uploadAuthority(editor)
	if err != nil {
		return nil, err
	}
	// The receipt belongs to TaskService. Once committed, this exact write
	// no longer depends on the upload lease or availability of the file.
	receipt, err := editor.LookupWorkspace(q, w, k, q.rev, edit)
	if err == nil {
		return &receipt, nil
	}
	if !errors.Is(err, ts.ErrNotFound) {
		return nil, err
	}
	if _, _, err = q.attachmentScope(authority); err != nil {
		return nil, err
	}
	for _, a := range files {
		if err := q.checkUpload(authority, a); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// Never pass an adapter error through to the browser. Show only visible
// task identifiers and the two milestones defined by the dependency graph.
func (q *request) cycleMessage(err error) string {
	var cycle *ts.DependencyCycle
	if !errors.As(err, &cycle) || len(cycle.Path) < 2 {
		return ""
	}
	parts := make([]string, 0, len(cycle.Path))
	for _, node := range cycle.Path {
		id, done := strings.CutPrefix(node, "done/")
		if !idPattern.MatchString(id) || !q.allowed(Access{Operation: "getTask", Project: q.Project, Task: id}) {
			return ""
		}
		if done {
			parts = append(parts, "завершение "+id)
		} else {
			parts = append(parts, "реализация "+id)
		}
	}
	msg := []rune("Цикл ожидания " + strings.Join(parts, " → "))
	if len(msg) > 512 {
		msg = append(msg[:511], '…')
	}
	return string(msg)
}
