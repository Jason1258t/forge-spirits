package tasksqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
)

func TestProjectRootRemainingBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lock, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err = lock.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer lock.ExecContext(context.Background(), "ROLLBACK")
	// Simulate the second catalog lookup with most of the request budget spent.
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = s.ProjectRoot(ctx, "demo")
	elapsed := time.Since(start)
	if elapsed > time.Second || (!errors.Is(err, ts.ErrUnavailable) && !errors.Is(err, context.DeadlineExceeded)) {
		t.Fatalf("locked read after %v: %v", elapsed, err)
	}
	var timeout int
	if err = s.db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 3000 {
		t.Fatalf("connection policy after read: %d %v", timeout, err)
	}
	t.Logf("locked read after %v", elapsed)
}
