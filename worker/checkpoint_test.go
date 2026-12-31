package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/config"
	"modernc.org/sqlite"
)

// A full state DB must not turn a provisional in-memory result into a
// receipt. The trigger consumes pages only on the command phase under test.
func limitCheckpoint(t *testing.T, w *Worker, phase string) {
	t.Helper()
	_, e := w.state.Exec(`CREATE TABLE pressure(p BLOB);
 CREATE TRIGGER consume BEFORE INSERT ON checkpoint
 WHEN coalesce(json_extract(CAST(NEW.data AS TEXT), '$.Commands.operation.phase'), 'claim') = '` + phase + `'
 BEGIN INSERT INTO pressure VALUES(zeroblob(1048576)); END;`)
	must(t, e)
	var n int
	must(t, w.state.QueryRow("PRAGMA page_count").Scan(&n))
	limit := n + 8
	must(t, w.state.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", limit)).Scan(&n))
	if n != limit {
		t.Fatal("failed to set isolated database cap")
	}
}

func TestCheckpointFullCommand(t *testing.T) {
	for _, action := range []string{"pause", "cancelAttempt"} {
		for _, phase := range []string{"accepted", "applied"} {
			t.Run(action+"/"+phase, func(t *testing.T) {
				f, _ := queuedDelivery(t)
				a := f.open(t, nil)
				w := f.w
				prev := Command{ID: "previous", Actor: "local", Action: "resume"}
				if _, err := w.Apply(prev, true, nil); err != nil {
					t.Fatal(err)
				}
				c := Command{ID: "operation", Actor: "local", Action: action}
				if action == "cancelAttempt" {
					c.AttemptID = a.Claim.AttemptID
				}
				limitCheckpoint(t, w, phase)
				calls := 0
				start := time.Now()
				_, err := w.Apply(c, true, func(r Result) { calls++ })
				var sqliteErr *sqlite.Error
				if time.Since(start) >= 3*time.Second || !errors.Is(err, ts.ErrUnknown) || !errors.As(w.fault, &sqliteErr) || sqliteErr.Code() != 13 {
					t.Fatalf("expected SQLITE_FULL and unknown response, got %v / %v", err, w.fault)
				}
				if (phase == "applied") != (calls == 1) || w.Lookup(c.ID).Phase != "unknown" || w.Lookup(prev.ID).Phase != "applied" || w.Status().Paused || a.Cancel {
					t.Fatalf("uncommitted effect visible: calls=%d phase=%q paused=%t cancel=%t", calls, w.Lookup(c.ID).Phase, w.Status().Paused, a.Cancel)
				}
				if e := w.tick(t.Context()); e == nil {
					t.Fatal("admitted work after checkpoint failure")
				}
				if _, err := w.Apply(c, true, nil); !errors.Is(err, ts.ErrUnknown) {
					t.Fatal("retried uncertain write", err)
				}
				f.statuses(t, "running", "blocked")
				id := a.Claim.AttemptID
				root := a.Workspace
				recovered := f.open(t, nil)
				if recovered.Stage != "interrupted" || recovered.Status != "unknown" || recovered.Claim.AttemptID != id || recovered.Workspace != root || f.w.Status().Reserved != 1 || f.w.Status().Paused || recovered.Cancel || len(f.w.supervisor.jobs) != 0 {
					t.Fatal("lost reservation or replayed after full checkpoint")
				}
				if _, err := os.Stat(root); err != nil {
					t.Fatal("workspace disappeared", err)
				}
				result := f.w.Lookup(c.ID)
				if phase == "accepted" && result.Phase != "unknown" || phase == "applied" && (result.Phase != "failed" || result.Reason != "interrupted_before_commit") {
					t.Fatalf("wrong restart receipt: %+v", result)
				}
				if f.w.Lookup(prev.ID).Phase != "applied" {
					t.Fatal("discarded prior receipt")
				}
				f.statuses(t, "running", "blocked")
			})
		}
	}
}

func TestCheckpointFullBeforeClaim(t *testing.T) {
	f, _ := queuedDelivery(t)
	f.cfg.Worker.InitiallyPaused = true
	w, err := Open(t.Context(), f.cfg, Ports{Tasks: f.remote})
	must(t, err)
	f.w = w
	_, err = w.Apply(Command{ID: "start", Action: "resume", Actor: "local"}, true, nil)
	must(t, err)
	limitCheckpoint(t, w, "claim")
	var sqliteErr *sqlite.Error
	if err = w.tick(t.Context()); !errors.As(err, &sqliteErr) || sqliteErr.Code() != 13 {
		t.Fatal("expected SQLITE_FULL before claim", err)
	}
	f.statuses(t, "queued", "blocked")
	if len(w.supervisor.jobs) != 0 || f.remote.calls != 0 {
		t.Fatal("external work without commit")
	}
}

func TestCheckpointSlowCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.yaml")
	must(t, config.Init(path))
	cfg, err := config.Load(path)
	must(t, err)
	w, err := Open(t.Context(), cfg, Ports{})
	must(t, err)
	defer func() {
		if w != nil {
			w.Close()
		}
	}()
	// Hold the only SQLite connection past the control deadline.
	conn, err := w.state.Conn(t.Context())
	must(t, err)
	defer conn.Close()
	done := make(chan error, 1)
	go func() {
		_, e := w.Apply(Command{ID: "slow", Action: "pause", Actor: "local"}, true, nil)
		done <- e
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ts.ErrUnknown) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		conn.Close()
		<-done
		t.Fatal("pause did not return before CLI deadline")
	}
	if w.Lookup("slow").Phase != "unknown" || w.fault == nil || w.Status().Paused {
		t.Fatal("late write escaped quarantine")
	}
	if _, e := w.Apply(Command{ID: "resume", Action: "resume", Actor: "local"}, true, nil); !errors.Is(e, ts.ErrUnknown) {
		t.Fatal("resume despite unresolved checkpoint")
	}
	// A real checkpoint deadline is returned by Run, which serve propagates
	// to its process owner. This proves one exit mechanism, not the cause of
	// a historical production timeout. No command is replayed to recover.
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err = w.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("worker exit after timed-out checkpoint: %v", err)
	}
	checkRunDeadline(t, err, w.epoch, "control_checkpoint", "accepted", "slow")
	old := w.Status()
	w.Close()
	w, err = Open(t.Context(), cfg, Ports{})
	if err != nil {
		t.Fatal(err)
	}
	if status := w.Status(); status.Epoch == old.Epoch || status.Paused || status.Active != 0 || status.Reserved != 0 {
		t.Fatalf("uncommitted pause or work replayed after restart: %+v", status)
	}
	if receipt := w.Lookup("slow"); receipt.Phase != "unknown" || receipt.Reason != "not_found" {
		t.Fatalf("unexpected receipt for pause before commit: %+v", receipt)
	}
}

// Timeout the second write after durable acceptance while holding the only
// checkpoint connection. It is not safe to infer committed effect merely
// from the phase included in the exit diagnostic.
func TestCheckpointDeadlineOriginFinalWrite(t *testing.T) {
	w, err := Open(t.Context(), demoFixture(t, t.TempDir()), Ports{})
	must(t, err)
	defer w.Close()
	const id = "private-command-id-not-for-journal"
	var held *sql.Conn
	_, err = w.Apply(Command{ID: id, Action: "pause", Actor: "local"}, true, func(r Result) {
		if r.Phase != "accepted" {
			t.Fatalf("phase: %s", r.Phase)
		}
		held, err = w.state.Conn(t.Context())
		must(t, err)
	})
	if held == nil {
		t.Fatal("acceptance not reached")
	}
	defer held.Close()
	if !errors.Is(err, ts.ErrUnknown) || w.Status().Paused || w.Lookup(id).Phase != "unknown" {
		t.Fatalf("late write escaped quarantine: %v", err)
	}
	must(t, held.Close())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err = w.Run(ctx)
	checkRunDeadline(t, err, w.epoch, "control_checkpoint", "applied", id)
}

func checkRunDeadline(t *testing.T, err error, epoch, source, phase, id string) {
	t.Helper()
	var diagnostic *runDeadline
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &diagnostic) {
		t.Fatalf("expected wrapped deadline: %v", err)
	}
	digest := "none"
	if id != "" {
		digest = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
	}
	if diagnostic.epoch != epoch || diagnostic.origin != (checkpointOrigin{source: source, phase: phase, commandSHA: digest}) {
		t.Fatalf("diagnostic: %v", err)
	}
	if id != "" && strings.Contains(err.Error(), id) {
		t.Fatal("raw command ID in diagnostic")
	}
}

func TestRunDeadlineDoesNotAttributePriorCommand(t *testing.T) {
	w := &Worker{epoch: "fixture-generation", faultOrigin: commandCheckpoint("prior-secret-key", "applied")}
	cause := fmt.Errorf("private-source-detail: %w", context.DeadlineExceeded)
	err := w.describeRunDeadline(cause)
	checkRunDeadline(t, err, w.epoch, "tick", "none", "")
	if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "prior-secret-key") || !errors.Is(err, cause) {
		t.Fatal("unsafe deadline wrapper", err)
	}
	w.fault = cause
	w.faultOrigin = checkpointOrigin{source: "checkpoint", phase: "unspecified"}
	checkRunDeadline(t, w.describeRunDeadline(cause), w.epoch, "checkpoint", "unspecified", "")
	unrelated := errors.New("non-deadline")
	if w.describeRunDeadline(unrelated) != unrelated {
		t.Fatal("non-deadline changed")
	}
}

func TestControlWhileStorageBusy(t *testing.T) {
	w, err := Open(t.Context(), demoFixture(t, t.TempDir()), Ports{})
	must(t, err)
	defer w.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	done := make(chan error, 3)
	for _, op := range []string{"pause", "cancelAttempt"} {
		go func() {
			_, err := w.Apply(Command{ID: op, Epoch: w.epoch, Actor: "local", Action: op}, true, nil)
			done <- err
		}()
	}
	go func() {
		result := w.Lookup("operation")
		if result.Phase == "unknown" && result.Intent.Epoch == w.epoch {
			done <- ts.ErrUnknown
		} else {
			done <- fmt.Errorf("unsafe lookup %v", result)
		}
	}()
	deadline := time.After(3 * time.Second)
	for range 3 {
		select {
		case e := <-done:
			if !errors.Is(e, ts.ErrUnknown) {
				t.Fatal(e)
			}
		case <-deadline:
			t.Fatal("command or lookup starved by storage")
		}
	}
}

func TestCheckpointPreservesConfirmedCancel(t *testing.T) {
	f, _ := queuedDelivery(t)
	a := f.open(t, nil)
	c := Command{ID: "first", Actor: "local", Action: "cancelAttempt", AttemptID: a.Claim.AttemptID}
	_, e := f.w.Apply(c, true, nil)
	must(t, e)
	limitCheckpoint(t, f.w, "applied")
	c.ID = "operation"
	_, e = f.w.Apply(c, true, nil)
	if !errors.Is(e, ts.ErrUnknown) || !a.Cancel || f.w.Lookup("first").Phase != "applied" || f.w.Lookup(c.ID).Phase != "unknown" {
		t.Fatal("second request hid prior cancellation")
	}
	for range 2 {
		recovered := f.open(t, nil)
		if !recovered.Cancel || recovered.Status != "unknown" || recovered.Claim.AttemptID != c.AttemptID || f.w.Lookup("first").Phase != "applied" || f.w.Lookup(c.ID).Reason != "interrupted_before_commit" {
			t.Fatal("inferred process outcome from a request")
		}
		f.statuses(t, "running", "blocked")
	}
}
