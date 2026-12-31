package worker

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

type alteredReports struct{ st.TaskReports }

func (s alteredReports) Get(ctx context.Context, project, id string) (st.Report, error) {
	r, err := s.TaskReports.Get(ctx, project, id)
	if err == nil {
		r.Artifacts[0].ArtifactID = "unrelated"
	}
	return r, err
}

type alteredBlob struct{ st.BlobStore }

func (s alteredBlob) Stat(ctx context.Context, project, id string) (st.Object, error) {
	o, err := s.BlobStore.Stat(ctx, project, id)
	o.SHA256 = "unrelated"
	return o, err
}

func TestDeliveryPending(t *testing.T) {
	ctx := t.Context()
	var delivered atomic.Bool
	type slowRead struct{}
	entered, resume := make(chan struct{}), make(chan struct{})
	gate := testGate{"pinned", func(ctx context.Context, _ [4]string) ([]st.Receipt, error) {
		if ctx.Value(slowRead{}) != nil {
			close(entered)
			select {
			case <-resume:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if delivered.Load() {
			return []st.Receipt{{Kind: "branch", OperationID: "one", Status: "confirmed"}}, nil
		}
		return nil, nil
	}}
	f := pendingDelivery(t, gate)
	a := f.w.durable.Attempts[0]
	q := Request{Version: 1, WorkerID: "home", Op: "delivery pending", Args: []string{"site"}}
	want := DeliveryCandidate{
		ProjectID: "site", TaskID: f.parent.TaskID, AttemptID: a.Claim.AttemptID, SHA256: a.Git.Result.SHA256,
		ArtifactID: "patch-" + a.Claim.AttemptID, ProfileID: a.Git.ProfileID, BaseCommit: a.Git.Commit, Tree: a.Git.Result.Tree, DeliveryID: gate.id, Due: a.Due,
	}
	check := func(t *testing.T, expected ...DeliveryCandidate) {
		t.Helper()
		before := f.w.Status()
		v, err := f.w.Local(ctx, q)
		must(t, err)
		got, ok := v.([]DeliveryCandidate)
		if !ok || got == nil || !slices.Equal(got, expected) || f.w.Status() != before || f.remote.calls != 0 {
			t.Fatalf("unexpected result or side effect: %v", v)
		}
	}
	check(t, want)
	for _, args := range [][]string{nil, {""}, {"site", "extra"}, {"another"}} {
		bad := q
		bad.Args = args
		wantErr := ErrInvalid
		if len(args) == 1 && args[0] == "another" {
			wantErr = ErrForbidden
		}
		if _, err := f.w.Local(ctx, bad); !errors.Is(err, wantErr) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	current, err := f.remote.Lookup(ctx, a.Claim.Key, a.Claim.Generation, a.Claim.AttemptID)
	must(t, err)
	for _, mode := range []string{"owner", "generation", "fence", "lease", "finished", "due", "profile", "verification", "report", "blob", "gate error", "already delivered"} {
		t.Run(mode, func(t *testing.T) {
			ports, execution, original, git := f.w.ports, f.w.provisioner.execution, *a, *a.Git
			defer func() {
				f.w.ports, f.w.provisioner.execution, *a = ports, execution, original
				*a.Git = git
				delivered.Store(false)
			}()
			grant := *current.Grant
			resolution := ts.Resolution{Status: "active", Grant: &grant}
			switch mode {
			case "owner":
				grant.WorkerID = "another"
			case "generation":
				grant.Generation++
			case "fence":
				grant.Fence = "another"
			case "lease":
				grant.ValidUntil = time.Now()
			case "finished":
				resolution.Status = "finished"
			case "due":
				a.Due = time.Now()
			case "profile":
				a.Git.DeliveryID = "changed"
			case "verification":
				a.Git.Result.Reason = "failed"
			case "report":
				f.w.ports.Reports = alteredReports{ports.Reports}
			case "blob":
				f.w.ports.Blobs = alteredBlob{ports.Blobs}
			case "gate error":
				f.w.ports.Delivery = testGate{gate.id, func(context.Context, [4]string) ([]st.Receipt, error) { return nil, ts.ErrUnknown }}
			case "already delivered":
				delivered.Store(true)
			}
			f.w.provisioner.execution = &leasePort{Execution: execution, reply: func(int) (ts.Resolution, error) { return resolution, nil }}
			check(t)
		})
	}
	f.statuses(t, "running", "blocked")
	f.open(t, gate)
	check(t, want)
	f.statuses(t, "running", "blocked")
	// Hold a stale pending response while the independent supervisor reads
	// confirmation. The local reader must neither block nor undo that advance.
	result := make(chan error, 1)
	go func() {
		v, err := f.w.Local(context.WithValue(ctx, slowRead{}, true), q)
		if err == nil && len(v.([]DeliveryCandidate)) != 0 {
			err = errors.New("returned an already confirmed candidate")
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("delivery reader did not inspect the gate")
	}
	delivered.Store(true)
	func() {
		f.w.mu.Lock()
		defer f.w.mu.Unlock()
		f.until(t, "confirmed")
	}()
	close(resume)
	must(t, <-result)
	check(t)
	f.until(t, "finishing")
	f.statuses(t, "done", "queued")
}

type transientRoot struct {
	ts.TaskService
	nth, calls int
	root       string
	failure    error
}

func (s *transientRoot) ProjectRoot(context.Context, string) (string, error) {
	s.calls++
	if s.calls == s.nth {
		return "", s.failure
	}
	return s.root, nil
}

func TestDeliveryPendingCatalog(t *testing.T) {
	f := pendingDelivery(t, testGate{"pinned", func(context.Context, [4]string) ([]st.Receipt, error) { return nil, nil }})
	q := Request{Version: 1, WorkerID: "home", Op: "delivery pending", Args: []string{"site"}}
	tasks := f.w.ports.Tasks
	defer func() { f.w.ports.Tasks = tasks }()
	want, err := f.w.Local(t.Context(), q)
	must(t, err)
	if len(want.([]DeliveryCandidate)) != 1 {
		t.Fatal("missing initial candidate")
	}
	before := f.w.Status()
	for _, nth := range []int{1, 2} {
		for _, failure := range []error{context.DeadlineExceeded, context.Canceled, ts.ErrUnavailable, ts.ErrNotFound} {
			catalog := &transientRoot{TaskService: tasks, nth: nth, root: f.w.supervisor.contractor.Repository, failure: failure}
			f.w.ports.Tasks = catalog
			got, err := f.w.Local(t.Context(), q)
			expected := ts.ErrUnavailable
			if failure == ts.ErrNotFound {
				expected = ErrForbidden
			}
			if !errors.Is(err, expected) || catalog.calls != nth || got != nil && len(got.([]DeliveryCandidate)) != 0 {
				t.Errorf("root read %d, failure %v: %v, candidates %v", nth, failure, err, got)
			}
			got, err = f.w.Local(t.Context(), q)
			if err != nil || !slices.Equal(got.([]DeliveryCandidate), want.([]DeliveryCandidate)) || f.remote.calls != 0 || f.w.Status() != before {
				t.Fatal("readback", err, got)
			}
		}
	}
	f.w.ports.Tasks = &transientRoot{TaskService: tasks, root: t.TempDir()}
	if _, err := f.w.Local(t.Context(), q); !errors.Is(err, ErrForbidden) {
		t.Fatal("wrong root", err)
	}
}

// Exercise the actual SQLite adapter on both sides of the external evidence check.
type lockedProjectRoot struct {
	ts.TaskService
	source  *tasksqlite.Store
	tx      *sql.Conn
	step    int
	entered chan error
	busy    error
}

func (s *lockedProjectRoot) ProjectRoot(ctx context.Context, id string) (string, error) {
	s.step--
	if s.step == 0 {
		_, err := s.tx.ExecContext(ctx, "BEGIN EXCLUSIVE")
		s.entered <- err
		if err != nil {
			return "", err
		}
	}
	root, err := s.source.ProjectRoot(ctx, id)
	if s.step == 0 {
		s.busy = err
	}
	return root, err
}

func TestDeliveryPendingSQLiteContention(t *testing.T) {
	for i, phase := range []string{"beforeEvidence", "afterEvidence"} {
		t.Run(phase, func(t *testing.T) {
			f := pendingDelivery(t, testGate{"pinned", func(context.Context, [4]string) ([]st.Receipt, error) { return nil, nil }})
			path := filepath.Join(filepath.Dir(f.w.supervisor.contractor.Repository), "tasks")
			db, err := tasksqlite.Open(path)
			must(t, err)
			defer db.Close()
			other, err := sql.Open("sqlite", path)
			must(t, err)
			defer other.Close()
			ctx := t.Context()
			lock, err := other.Conn(ctx)
			must(t, err)
			defer lock.Close()
			q := Request{Version: 1, WorkerID: "home", Op: "delivery pending", Args: []string{"site"}}
			initial, err := f.w.Local(ctx, q)
			must(t, err)
			expected := initial.([]DeliveryCandidate)
			if len(expected) != 1 {
				t.Fatal("missing initial candidate")
			}
			original := f.w.ports.Tasks
			roots := &lockedProjectRoot{TaskService: original, source: db, tx: lock, step: i + 1, entered: make(chan error, 1)}
			f.w.ports.Tasks = roots
			defer func() { f.w.ports.Tasks = original }()
			start := f.w.Status()
			done := make(chan struct{})
			var reply any
			var failed error
			go func() { defer close(done); reply, failed = f.w.Local(ctx, q) }()
			select {
			case err := <-roots.entered:
				must(t, err)
			case <-done:
				t.Fatal("root read skipped", failed)
			case <-time.After(5 * time.Second):
				t.Fatal("lock timing")
			}
			now := time.Now()
			current := f.w.Status()
			elapsed := time.Since(now)
			<-done
			if current != start || elapsed > time.Second {
				t.Errorf("status blocked or changed during root read: %s", elapsed)
			}
			if !errors.Is(roots.busy, ts.ErrUnavailable) || !errors.Is(failed, ts.ErrUnavailable) || reply != nil && len(reply.([]DeliveryCandidate)) != 0 {
				t.Errorf("locked project: root=%v delivery=%v want unavailable with no candidates", roots.busy, failed)
			}
			_, err = lock.ExecContext(ctx, "ROLLBACK")
			must(t, err)
			restored, err := f.w.Local(ctx, q)
			must(t, err)
			if !slices.Equal(restored.([]DeliveryCandidate), expected) || f.w.Status() != start || f.remote.calls != 0 {
				t.Fatal("side effect during contention")
			}
		})
	}
}
