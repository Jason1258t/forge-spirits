package taskservice

import (
	"errors"
	"testing"
	"time"
)

func TestFeatureExternalBarrier(t *testing.T) {
	cards := map[string]Task{}
	for i, id := range []string{"a", "b", "x"} {
		k := Key{ProjectID: "site", TaskID: id}
		v := Task{Key: k, Status: "queued", Workspace: NewWorkspace(k, "owner", time.Now())}
		if i < 2 {
			v.Workspace.Details.Feature = &Feature{ID: "addon", Title: "Addon", Branch: "work", Policy: "together", Size: 2, Position: i + 1}
		}
		if i == 1 {
			v.Fields.DependsOn = []string{"x"}
		}
		cards[id] = v
	}
	a, b, x := cards["a"], cards["b"], cards["x"]
	if Ready(cards, a) || !Ready(cards, x) || ValidateGraph(cards, b) != nil {
		t.Fatal("the ordinary task must run before the branch is reserved")
	}
	x.Fields.DependsOn = []string{"a"}
	var cycle *DependencyCycle
	if !errors.As(ValidateGraph(cards, x), &cycle) || len(cycle.Path) < 3 {
		t.Fatal("missing external cycle path")
	}
	x.Fields.DependsOn = nil
	x.Status = "done"
	cards["x"] = x
	if !Ready(cards, a) || Ready(cards, b) {
		t.Fatal("waiting for implementation")
	}
	a.Status = "running"
	cards["a"] = a
	if _, err := ApplyEdit(cards, b.Key, 0, Edit{Cancel: true}, "owner", time.Now()); !errors.Is(err, ErrState) {
		t.Fatal("cancelled a member during execution", err)
	}
	a.Status = "verified"
	a.Workspace.Implementation = &Implementation{}
	cards["a"] = a
	if _, err := ApplyEdit(cards, b.Key, 0, Edit{Cancel: true}, "owner", time.Now()); !errors.Is(err, ErrState) {
		t.Fatal("orphaned committed work", err)
	}
	if _, err := ApplyEdit(cards, b.Key, 0, Edit{Details: &Details{}}, "owner", time.Now()); !errors.Is(err, ErrState) {
		t.Fatal("lost membership", err)
	}
}
