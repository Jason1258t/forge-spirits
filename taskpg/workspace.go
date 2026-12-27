package taskpg

import (
	"context"
	"encoding/json"
	"time"

	t "forge.local/contracts/taskservice/v1"
)

var _ t.WorkspaceLookup = (*Store)(nil)
var _ t.FullCreator = (*Store)(nil)
var _ t.WorkspaceEditor = (*Store)(nil)
var _ t.OrderResolver = (*Store)(nil)

// The private RPC authenticates the login before replaying a receipt, then
// locks the project. Apply the same domain rules as SQLite to that snapshot.
// Only the published projection is excluded from the request fingerprint.
func (s *Store) transition(ctx context.Context, w t.Write, op string, arg args, apply func(map[string]t.Task, string) (t.Task, error)) (t.Task, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return t.Task{}, translate(err, false)
	}
	defer tx.Rollback(ctx)
	arg["authority"] = s.authority
	query := func(out any) error {
		var raw []byte
		err := tx.QueryRow(ctx, "SELECT forge_tasks.write($1,$2,$3,$4)", op, w.ActorID, w.IdempotencyKey, arg).Scan(&raw)
		if err != nil {
			return translate(err, false)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return t.ErrUnavailable
		}
		return nil
	}
	var snap struct {
		TaskID string
		Cards  map[string]t.Task
		Replay *t.Task
	}
	arg["prepare"] = true
	if err := query(&snap); err != nil {
		return t.Task{}, err
	}
	if snap.Replay != nil {
		return *snap.Replay, nil
	}
	if snap.Cards == nil {
		return t.Task{}, t.ErrUnavailable
	}
	next, err := apply(snap.Cards, snap.TaskID)
	if err != nil {
		return t.Task{}, err
	}
	delete(arg, "prepare")
	arg["candidate"] = next
	var out t.Task
	if err := query(&out); err != nil {
		return t.Task{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return t.Task{}, translate(err, true)
	}
	return out, nil
}

func normalizeEdit(edit t.Edit) t.Edit {
	// The v1 PostgreSQL API represents empty collections as arrays.
	if edit.Fields != nil {
		f := *edit.Fields
		if f.Criteria == nil {
			f.Criteria = []string{}
		}
		if f.DependsOn == nil {
			f.DependsOn = []string{}
		}
		edit.Fields = &f
	}
	return edit
}

func (s *Store) CreateFull(ctx context.Context, w t.Write, project string, edit t.Edit) (t.Task, error) {
	if s.owner != "" {
		return t.Task{}, t.ErrState
	}
	edit = normalizeEdit(edit)
	arg := args{"project": project, "rev": 0, "edit": edit}
	return s.transition(ctx, w, "create-full", arg, func(cards map[string]t.Task, taskID string) (t.Task, error) {
		if taskID == "" {
			return t.Task{}, t.ErrUnavailable
		}
		return t.ApplyCreate(cards, t.Key{ProjectID: project, TaskID: taskID}, edit, w.ActorID, time.Now().UTC())
	})
}

func (s *Store) Amend(ctx context.Context, w t.Write, k t.Key, rev uint64, edit t.Edit) (t.Task, error) {
	op := "amend"
	if s.owner != "" {
		if s.owner != w.ActorID || edit.Note == nil || edit.Cancel || edit.Revoke || edit.Fields != nil || edit.Details != nil || edit.Attachment != nil || len(edit.Attachments) != 0 || len(edit.DetachIDs) != 0 || edit.Detach != "" {
			return t.Task{}, t.ErrState
		}
		op = "annotate"
	}
	edit = normalizeEdit(edit)
	arg := args{"project": k.ProjectID, "task": k.TaskID, "rev": rev, "edit": edit}
	return s.transition(ctx, w, op, arg, func(cards map[string]t.Task, _ string) (t.Task, error) {
		return t.ApplyEdit(cards, k, rev, edit, w.ActorID, time.Now().UTC())
	})
}

func (s *Store) ResolveOrder(ctx context.Context, w t.Write, k t.Key, rev uint64, r t.OrderResult) (t.Task, error) {
	if s.owner == "" || s.owner != w.ActorID {
		return t.Task{}, t.ErrState
	}
	arg := args{"project": k.ProjectID, "task": k.TaskID, "rev": rev, "order": r}
	return s.transition(ctx, w, "resolve-order", arg, func(cards map[string]t.Task, _ string) (t.Task, error) {
		return t.ApplyOrder(cards, k, rev, r, w.ActorID, time.Now().UTC())
	})
}

// LookupWorkspace checks the same normalized intent via the read-only RPC.
// The server checks the current login and editor binding before any receipt.
func (s *Store) LookupWorkspace(ctx context.Context, w t.Write, k t.Key, rev uint64, edit t.Edit) (t.Task, error) {
	if s.owner != "" {
		return t.Task{}, t.ErrState
	}
	if w.ActorID == "" || w.IdempotencyKey == "" || k.ProjectID == "" || (k.TaskID == "") != (rev == 0) {
		return t.Task{}, t.ErrInvalidRequest
	}
	arg := args{"project": k.ProjectID, "rev": rev, "edit": normalizeEdit(edit), "actor": w.ActorID, "intent": w.IdempotencyKey}
	if k.TaskID != "" {
		arg["task"] = k.TaskID
	}
	v, err := call[t.Task](ctx, s, "workspace-receipt", nil, arg)
	if err != nil {
		return t.Task{}, err
	}
	if v.ProjectID != k.ProjectID || v.TaskID == "" || (k.TaskID != "" && v.TaskID != k.TaskID) {
		return t.Task{}, t.ErrUnavailable
	}
	return v, nil
}
