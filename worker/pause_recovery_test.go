package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

// Model-generated pause_review proposed recovery by the original key rather
// than replay. Exercise that invariant with a real queued task, a real local
// checkpoint and an unavailable catalog, counting Acquire at the boundary.
type pauseFaultSource struct {
	ts.TaskService
	unavailable bool
	claims      []ts.Claim
}

func (s *pauseFaultSource) Projects(ctx context.Context, page ts.Page) (ts.Projects, error) {
	if s.unavailable {
		return ts.Projects{}, ts.ErrUnavailable
	}
	return s.TaskService.Projects(ctx, page)
}

func (s *pauseFaultSource) Acquire(ctx context.Context, write ts.Write, claim ts.Claim) (ts.Grant, error) {
	s.claims = append(s.claims, claim)
	return s.TaskService.Acquire(ctx, write, claim)
}

func TestPauseConfirmedBeforeAdmission(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	cfg := demoFixture(t, dir)
	db, err := tasksqlite.Open(filepath.Join(dir, "tasks.db"))
	must(t, err)
	defer db.Close()
	write := func(id string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: id} }
	_, err = db.RegisterProject(ctx, write("register"), "site", dir)
	must(t, err)
	svc := &pauseFaultSource{TaskService: db.ForWorker("home")}
	w, err := Open(ctx, cfg, Ports{Tasks: svc})
	must(t, err)
	defer func() {
		if w != nil {
			w.Close()
		}
	}()
	before := w.Status()
	// The caller discards the response. No retry; reconcile by Lookup after a
	// restart. A separate CLI test injects actual socket response loss.
	_, err = w.Apply(Command{ID: "operation", Actor: "local", Action: "pause"}, true, nil)
	must(t, err)
	task, err := db.Create(ctx, write("create"), "site", ts.Fields{Title: "test"})
	must(t, err)
	queued, err := db.Enqueue(ctx, write("queue"), task.Key, task.Revision)
	must(t, err)
	w.Close()
	w = nil
	svc.unavailable = true
	w, err = Open(ctx, cfg, Ports{Tasks: svc})
	must(t, err)
	if state := w.Status(); state.Epoch == before.Epoch || !state.Paused || state.Reason != "task service unavailable" || len(svc.claims) != 0 {
		t.Fatalf("unavailable source on restart: %+v", state)
	}
	// Recovered catalog alone does not grant authorization to resume.
	svc.unavailable = false
	w.provisioner.next = time.Time{}
	must(t, w.tick(ctx))
	if state := w.Status(); !state.Paused || state.Queued != 1 || state.Active != 0 || state.Reserved != 0 || len(svc.claims) != 0 {
		t.Fatalf("source recovery issued work while paused: %+v", state)
	}
	if receipt := w.Lookup("operation"); receipt.Phase != "applied" || receipt.Intent.Epoch != before.Epoch || receipt.State == nil || !receipt.State.Paused {
		t.Fatalf("missing pause receipt: %+v", receipt)
	}
	_, err = w.Apply(Command{ID: "resume-confirmed", Actor: "local", Action: "resume"}, true, nil)
	must(t, err)
	if receipt := w.Lookup("resume-confirmed"); receipt.Phase != "applied" || receipt.Intent.Epoch != w.Status().Epoch {
		t.Fatalf("missing resume receipt: %+v", receipt)
	}
	must(t, w.tick(ctx))
	if len(svc.claims) != 1 || svc.claims[0].Key != queued.Key || svc.claims[0].Generation != queued.Generation || len(w.durable.Attempts) != 1 {
		t.Fatalf("expected one post-confirmation claim, got %d", len(svc.claims))
	}
}
