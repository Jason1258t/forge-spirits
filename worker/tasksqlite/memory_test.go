package tasksqlite

import (
	"testing"

	ts "forge.local/contracts/taskservice/v1"
)

// database/sql can discard a physical connection on context cancellation.
// Force replacement deterministically, without racing a WebSocket close.
func TestMemorySurvivesConnectionReplacement(t *testing.T) {
	ctx := t.Context()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w := ts.Write{ActorID: "owner", IdempotencyKey: "p"}
	if _, err = s.RegisterProject(ctx, w, "project", ""); err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxIdleConns(0)
	list, err := s.Projects(ctx, ts.Page{})
	if err != nil || len(list.Items) != 1 {
		t.Fatal(list, err)
	}
	other, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	list, err = other.Projects(ctx, ts.Page{})
	if err != nil || len(list.Items) != 0 || s.authority == other.authority {
		t.Fatal(list, err)
	}
}
