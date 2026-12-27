package tasksqlite

import (
	t "forge.local/contracts/taskservice/v1"
	"testing"
)

// database/sql can discard a physical connection on context cancellation.
// Force replacement deterministically, without racing a WebSocket close.
func TestMemorySurvivesConnectionReplacement(tst *testing.T) {
	ctx := tst.Context()
	s, err := Open(":memory:")
	if err != nil {
		tst.Fatal(err)
	}
	defer s.Close()
	w := t.Write{ActorID: "owner", IdempotencyKey: "p"}
	if _, err = s.RegisterProject(ctx, w, "project", ""); err != nil {
		tst.Fatal(err)
	}
	s.db.SetMaxIdleConns(0)
	list, err := s.Projects(ctx, t.Page{})
	if err != nil || len(list.Items) != 1 {
		tst.Fatal(list, err)
	}
	other, err := Open(":memory:")
	if err != nil {
		tst.Fatal(err)
	}
	defer other.Close()
	list, err = other.Projects(ctx, t.Page{})
	if err != nil || len(list.Items) != 0 || s.authority == other.authority {
		tst.Fatal(list, err)
	}
}
