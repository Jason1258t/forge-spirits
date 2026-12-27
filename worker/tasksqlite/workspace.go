package tasksqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	t "forge.local/contracts/taskservice/v1"
)

var _ t.WorkspaceLookup = (*Store)(nil)
var _ t.FullCreator = (*Store)(nil)
var _ t.WorkspaceEditor = (*Store)(nil)
var _ t.OrderResolver = (*Store)(nil)

// publish runs under the same BEGIN IMMEDIATE as the grant and receipt.
// Re-evaluate both directions: revocation makes queued work unsafe again.
func (c cards) publish(tx *sql.Tx, v t.Task) error {
	if err := c.persist(tx, v, false); err != nil {
		return err
	}
	for _, child := range c {
		if child.Key == v.Key || (child.Status != "blocked" && child.Status != "queued") {
			continue
		}
		status := "blocked"
		if c.ready(child) {
			status = "queued"
		}
		if child.Status != status {
			child.Status = status
			child.Revision++
			if err := c.persist(tx, child, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// CreateFull is a single editor intent. A legacy reader can never observe
// a pending card before its admission constraints and inputs are present.
func (s *Store) CreateFull(ctx context.Context, w t.Write, project string, edit t.Edit) (t.Task, error) {
	if s.owner != "" {
		return t.Task{}, t.ErrState
	}
	return write(ctx, s, w, createIntent(project, edit), func(tx *sql.Tx) (t.Task, error) {
		c, err := load(tx, project)
		if err != nil {
			return t.Task{}, err
		}
		k := t.Key{ProjectID: project, TaskID: "t" + rand.Text()}
		v, err := t.ApplyCreate(c, k, edit, w.ActorID, time.Now().UTC())
		if err != nil {
			return t.Task{}, err
		}
		return v, c.publish(tx, v)
	})
}

func (s *Store) Amend(ctx context.Context, w t.Write, k t.Key, rev uint64, edit t.Edit) (t.Task, error) {
	if s.owner != "" && (s.owner != w.ActorID || edit.Note == nil || edit.Cancel || edit.Revoke || edit.Fields != nil || edit.Details != nil || edit.Attachment != nil || len(edit.Attachments) != 0 || len(edit.DetachIDs) != 0 || edit.Detach != "") {
		return t.Task{}, t.ErrState
	}
	return write(ctx, s, w, s.editIntent(k, rev, edit), func(tx *sql.Tx) (t.Task, error) {
		c, err := load(tx, k.ProjectID)
		if err != nil {
			return t.Task{}, err
		}
		v, err := t.ApplyEdit(c, k, rev, edit, w.ActorID, time.Now().UTC())
		if err != nil {
			return t.Task{}, err
		}
		return v, c.publish(tx, v)
	})
}

func (s *Store) ResolveOrder(ctx context.Context, w t.Write, k t.Key, rev uint64, r t.OrderResult) (t.Task, error) {
	if s.owner == "" || s.owner != w.ActorID {
		return t.Task{}, t.ErrState
	}
	return write(ctx, s, w, []any{"resolve-order", k, rev, r}, func(tx *sql.Tx) (t.Task, error) {
		c, err := load(tx, k.ProjectID)
		if err != nil {
			return t.Task{}, err
		}
		v, err := t.ApplyOrder(c, k, rev, r, w.ActorID, time.Now().UTC())
		if err != nil {
			return t.Task{}, err
		}
		return v, c.publish(tx, v)
	})
}

func createIntent(project string, edit t.Edit) []any {
	return []any{"create-full", project, edit}
}

func (s *Store) editIntent(k t.Key, rev uint64, edit t.Edit) []any {
	op := "amend"
	if s.owner != "" {
		op = "annotate"
	}
	return []any{op, k, rev, edit}
}

// LookupWorkspace never invokes a mutation. It returns the original receipt,
// including a generated task ID, even after the current card has advanced.
func (s *Store) LookupWorkspace(ctx context.Context, w t.Write, k t.Key, rev uint64, edit t.Edit) (t.Task, error) {
	if s.owner != "" {
		return t.Task{}, t.ErrState
	}
	if w.ActorID == "" || w.IdempotencyKey == "" || k.ProjectID == "" || (k.TaskID == "") != (rev == 0) {
		return t.Task{}, t.ErrInvalidRequest
	}
	input := s.editIntent(k, rev, edit)
	if k.TaskID == "" {
		input = createIntent(k.ProjectID, edit)
	}
	body, err := json.Marshal(input)
	if err != nil {
		return t.Task{}, err
	}
	fingerprint := sha256.Sum256(body)
	var old, raw []byte
	err = s.db.QueryRowContext(ctx, "SELECT fingerprint,result FROM intents WHERE actor=? AND k=?", w.ActorID, w.IdempotencyKey).Scan(&old, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return t.Task{}, t.ErrNotFound
	}
	if err != nil {
		return t.Task{}, err
	}
	if !slices.Equal(old, fingerprint[:]) {
		return t.Task{}, t.ErrKeyReuse
	}
	var v t.Task
	if json.Unmarshal(raw, &v) != nil || v.ProjectID != k.ProjectID || v.TaskID == "" || (k.TaskID != "" && v.TaskID != k.TaskID) {
		return t.Task{}, t.ErrUnavailable
	}
	return v, nil
}
