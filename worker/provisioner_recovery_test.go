package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

// The authority commits the grant, but the worker never receives it.
// Record calls at the port so idempotency in SQLite cannot mask a replay.
type lostAcquire struct {
	ts.TaskService
	claims  []ts.Claim
	lookups []string
}

func (s *lostAcquire) Acquire(ctx context.Context, write ts.Write, claim ts.Claim) (ts.Grant, error) {
	s.claims = append(s.claims, claim)
	if _, err := s.TaskService.Acquire(ctx, write, claim); err != nil {
		return ts.Grant{}, err
	}
	return ts.Grant{}, ts.ErrUnknown
}

func (s *lostAcquire) Lookup(ctx context.Context, key ts.Key, generation uint64, id string) (ts.Resolution, error) {
	s.lookups = append(s.lookups, id)
	return s.TaskService.Lookup(ctx, key, generation, id)
}

func TestAcquireReplyLostWithRepeatedWakeup(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	cfg := demoFixture(t, dir)
	db, err := tasksqlite.Open(filepath.Join(dir, "tasks.db"))
	must(t, err)
	defer db.Close()
	write := func(id string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: id} }
	_, err = db.RegisterProject(ctx, write("register"), "site", dir)
	must(t, err)
	task, err := db.Create(ctx, write("create"), "site", ts.Fields{Title: "first"})
	must(t, err)
	queued, err := db.Enqueue(ctx, write("queue"), task.Key, task.Revision)
	must(t, err)
	svc := &lostAcquire{TaskService: db.ForWorker("home")}
	open := func() *Worker {
		w, err := Open(ctx, cfg, Ports{Tasks: svc})
		must(t, err)
		return w
	}
	w := open()
	defer func() { w.Close() }()
	if len(svc.claims) != 1 || len(w.durable.Attempts) != 1 || w.Status().Reserved != 1 || w.Status().Active != 0 {
		t.Fatal("uncertain grant must retain exactly one reservation and no process")
	}
	claim := svc.claims[0]
	if claim.Key != queued.Key || claim.Generation != queued.Generation || w.durable.Attempts[0].Stage != "claim" || w.durable.Attempts[0].Workspace != "" {
		t.Fatal("allocation before authoritative lookup")
	}
	_, err = w.Apply(Command{ID: "pause", Actor: "local", Action: "pause"}, true, nil)
	must(t, err)
	w.Close()
	w = open()
	if len(w.durable.Attempts) != 1 || !w.Status().Paused || len(svc.lookups) == 0 || svc.lookups[0] != claim.AttemptID || w.durable.Attempts[0].Workspace != "" {
		t.Fatal("restart must reconcile the original grant without bypassing pause")
	}
	// Simulate a redelivered queue command and the resulting duplicate wakeups.
	again, err := db.Enqueue(ctx, write("queue"), task.Key, task.Revision)
	must(t, err)
	if again.Generation != queued.Generation {
		t.Fatal("enqueue replay changed generation")
	}
	_, err = w.Apply(Command{ID: "resume", Actor: "local", Action: "resume"}, true, nil)
	must(t, err)
	for range 2 {
		w.provisioner.next = time.Time{}
		must(t, w.tick(ctx))
	}
	if len(svc.claims) != 1 || len(w.durable.Attempts) != 1 || w.durable.Attempts[0].Claim != claim || w.durable.Attempts[0].SessionID == "" {
		t.Fatal("expected a single grant and session for the original attempt")
	}
}
