package tasksqlite_test

import (
	"errors"
	"path/filepath"
	"testing"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

// A failed parent releases the Contractor, but its queued successor still
// relies on the selected project profile. A pending draft does not.
func TestProfileSwapWithBlockedSuccessor(t *testing.T) {
	ctx := t.Context()
	db, err := tasksqlite.Open(filepath.Join(t.TempDir(), "tasks.db"))
	must(t, err)
	defer db.Close()
	for _, p := range []string{"industry", "other"} {
		_, err = db.RegisterProject(ctx, intent("init-"+p), p, "")
		must(t, err)
	}
	check := func(project string, allowed bool) {
		t.Helper()
		calls := 0
		err := db.WhileIdle(ctx, project, func() error { calls++; return nil })
		if allowed {
			must(t, err)
			if calls != 1 {
				t.Fatal("missing publication")
			}
		} else if !errors.Is(err, ts.ErrState) || calls != 0 {
			t.Fatalf("profile changed for busy project: calls=%d err=%v", calls, err)
		}
	}
	parent, err := db.CreateWithWorkspace(ctx, intent("first"), "industry", ts.Fields{Title: "recipe"})
	must(t, err)
	child, err := db.CreateWithWorkspace(ctx, intent("next"), "industry", ts.Fields{Title: "balance", DependsOn: []string{parent.TaskID}})
	must(t, err)
	check("industry", true)
	q, err := db.Enqueue(ctx, intent("queue-first"), parent.Key, parent.Revision)
	must(t, err)
	check("industry", false)
	grant, err := db.Acquire(ctx, intent("claim"), ts.Claim{Key: q.Key, Generation: q.Generation, ExpectedRevision: q.Revision, WorkerID: "owner", AttemptID: "one"})
	must(t, err)
	check("industry", false)
	_, err = db.Finish(ctx, intent("finish"), grant, ts.Outcome{Status: "failed", ReportID: "report"})
	must(t, err)
	check("industry", true)
	blocked, err := db.Enqueue(ctx, intent("queue-next"), child.Key, child.Revision)
	must(t, err)
	if blocked.Status != "blocked" {
		t.Fatal(blocked.Status)
	}
	check("industry", false)
	check("other", true)
	current, err := db.Get(ctx, child.Key)
	must(t, err)
	if current.Status != "blocked" || current.Generation != blocked.Generation || current.Revision != blocked.Revision {
		t.Fatal("idle check changed queue state")
	}
}
