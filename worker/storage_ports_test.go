package worker

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/localstore"
	"forge.local/worker/tasksqlite"
)

func TestIndependentHistoryPorts(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	cfg := demoFixture(t, dir)
	db, err := tasksqlite.Open(filepath.Join(dir, "authority.db"))
	must(t, err)
	defer db.Close()
	history := func(name string) *localstore.History {
		h, err := localstore.Open(filepath.Join(dir, name+".db"))
		must(t, err)
		t.Cleanup(func() { h.Close() })
		return h
	}
	logs, sessions, reports := history("events"), history("sessions"), history("reports")
	// Expose only each public interface, even though the adapters support all three.
	ports := Ports{
		Tasks:    db.ForWorker("home"),
		Logs:     struct{ st.LogStorage }{logs},
		Sessions: struct{ st.SessionStorage }{sessions},
		Reports:  struct{ st.TaskReports }{reports},
	}
	write := func(key string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: key} }
	_, err = db.RegisterProject(ctx, write("register"), "site", dir)
	must(t, err)
	task, err := db.Create(ctx, write("create"), "site", ts.Fields{Title: "test"})
	must(t, err)
	_, err = db.Enqueue(ctx, write("queue"), task.Key, task.Revision)
	must(t, err)
	w, err := Open(ctx, cfg, ports)
	must(t, err)
	defer func() {
		if w != nil {
			w.Close()
		}
	}()
	if len(w.durable.Attempts) != 1 {
		t.Fatal("expected a single attempt")
	}
	a := w.durable.Attempts[0]
	time.Sleep(time.Until(a.Due))
	must(t, w.tick(ctx))
	if a.Status != "completed" {
		t.Fatal(a.Status)
	}
	w.Close()
	// A caller-owned adapter must still be usable by the replacement Worker.
	w, err = Open(ctx, cfg, ports)
	must(t, err)
	read := func(op, id string) any {
		t.Helper()
		result, err := w.Local(ctx, Request{Version: 1, WorkerID: "home", Op: op, Args: []string{id}})
		must(t, err)
		return result
	}
	events := read("logs", a.Claim.AttemptID).([]st.Event)
	if len(events) != 2 || events[0].EventID != "start" || events[1].EventID != "end" {
		t.Fatal("unexpected log sequence")
	}
	session := read("session tail", a.SessionID).(Object)
	report := read("report show", a.ReportID).(Object)
	if session["attemptId"] != a.Claim.AttemptID || report["attemptId"] != a.Claim.AttemptID || len(session["lines"].([]Object)) != 1 {
		t.Fatal("session and report not bound to the same attempt")
	}
	if _, err := os.Stat(cfg.History.Path); !os.IsNotExist(err) {
		t.Fatal("unexpected fallback database", err)
	}
	if _, err := logs.Get(ctx, "site", a.ReportID); !os.IsNotExist(err) {
		t.Fatal("report copied to log storage", err)
	}
	if _, _, err := reports.Tail(ctx, "site", a.SessionID, 1); !os.IsNotExist(err) {
		t.Fatal("session copied to report storage", err)
	}
}
