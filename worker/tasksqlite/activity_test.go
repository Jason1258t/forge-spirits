package tasksqlite

import (
	ts "forge.local/contracts/taskservice/v1"
	"testing"
	"time"
)

func TestProjectActivity(t *testing.T) {
	ctx := t.Context()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	write := func(key string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: key} }
	if _, err = s.RegisterProject(ctx, write("register"), "site", ""); err != nil {
		t.Fatal(err)
	}
	last := func() time.Time {
		p, e := s.Projects(ctx, ts.Page{})
		if e != nil || len(p.Items) != 1 {
			t.Fatal(p, e)
		}
		return p.Items[0].LastActivityAt
	}
	if !last().IsZero() {
		t.Fatal("empty project has activity")
	}
	v, err := s.Create(ctx, write("add"), "site", ts.Fields{Title: "issue"})
	if err != nil {
		t.Fatal(err)
	}
	first := last()
	if first.IsZero() {
		t.Fatal("missing creation time")
	}
	if _, err = s.List(ctx, "site", ts.Page{}); err != nil || last() != first {
		t.Fatal("read changed activity", err)
	}
	time.Sleep(3 * time.Millisecond)
	if err = s.Delete(ctx, write("delete"), v.Key, v.Revision); err != nil {
		t.Fatal(err)
	}
	deleted := last()
	if !deleted.After(first) {
		t.Fatal(first, deleted)
	}
	if err = s.Delete(ctx, write("delete"), v.Key, v.Revision); err != nil || last() != deleted {
		t.Fatal("replay changed activity", err)
	}
}
