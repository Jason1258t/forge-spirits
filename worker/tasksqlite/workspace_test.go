package tasksqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/taskpg"
	"forge.local/taskpg/pgtest"
	"forge.local/worker/tasksqlite"
	"github.com/jackc/pgx/v5"
)

type fullStore interface {
	ts.TaskService
	ts.WorkspaceEditor
	ts.WorkspaceCreator
	ts.WorkspaceLookup
	ts.FullCreator
	ts.OrderResolver
	RegisterProject(context.Context, ts.Write, string, string) (ts.Project, error)
}

// The same scenario runs against SQLite and the restricted PostgreSQL API.
// The latter uses separate logins; neither process has direct table grants.
func TestWorkspaceConformance(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := tasksqlite.Open(filepath.Join(t.TempDir(), "tasks.db"))
		must(t, err)
		defer db.Close()
		checkWorkspace(t, db, db.ForWorker("owner"))
	})
	t.Run("postgres", func(t *testing.T) {
		if os.Getenv("FS_TEST_INITDB") != "1" {
			t.Skip("set FS_TEST_INITDB=1 for disposable PostgreSQL")
		}
		ctx := t.Context()
		dsn := pgtest.Cluster(t)
		must(t, taskpg.Migrate(ctx, dsn))
		admin, err := pgx.Connect(ctx, dsn)
		must(t, err)
		defer admin.Close(ctx)
		_, err = admin.Exec(ctx, `
CREATE ROLE panel LOGIN;
CREATE ROLE machine LOGIN;
GRANT USAGE ON SCHEMA forge_tasks TO panel,machine;
GRANT EXECUTE ON FUNCTION forge_tasks.read(text,jsonb),forge_tasks.write(text,text,text,jsonb) TO panel,machine;
INSERT INTO forge_tasks.bindings VALUES('panel','site',NULL),('machine','site','owner');`)
		must(t, err)
		panel, err := taskpg.Open(ctx, dsn+" user=panel")
		must(t, err)
		defer panel.Close()
		machine, err := taskpg.Open(ctx, dsn+" user=machine")
		must(t, err)
		defer machine.Close()
		checkWorkspace(t, panel, machine.ForWorker("owner"))
		// Even an unwrapped store opened with the machine login cannot read
		// editor receipts. Authorization is enforced before looking up keys.
		if _, err := machine.LookupWorkspace(ctx, intent("full"), ts.Key{ProjectID: "site"}, 0, ts.Edit{}); !errors.Is(err, ts.ErrState) {
			t.Fatalf("machine read receipt: %v", err)
		}
		_, err = admin.Exec(ctx, "DELETE FROM forge_tasks.bindings WHERE login='panel'")
		must(t, err)
		if _, err := panel.LookupWorkspace(ctx, intent("full"), ts.Key{ProjectID: "site"}, 0, ts.Edit{}); !errors.Is(err, ts.ErrNotFound) {
			t.Fatalf("revoked editor read receipt: %v", err)
		}
		// Once revoked, even the receipt of an earlier write is inaccessible.
		_, err = admin.Exec(ctx, "DELETE FROM forge_tasks.bindings WHERE login='machine'")
		must(t, err)
		_, err = machine.ForWorker("owner").ResolveOrder(ctx, intent("deployA"), ts.Key{ProjectID: "site", TaskID: "absent"}, 0, ts.OrderResult{})
		if !errors.Is(err, ts.ErrNotFound) {
			t.Fatalf("revoked order login: %v", err)
		}
	})
}

func checkWorkspace(t *testing.T, editor, worker fullStore) {
	t.Helper()
	ctx := t.Context()
	_, err := editor.RegisterProject(ctx, intent("init"), "site", "")
	must(t, err)
	checkAtomicCreate(t, editor, worker)
	checkFeaturePrerequisites(t, editor, worker)
	authority, err := worker.AuthorityID(ctx)
	must(t, err)
	get := func(v ts.Task) ts.Task {
		t.Helper()
		x, e := editor.Get(ctx, v.Key)
		must(t, e)
		return x
	}
	create := func(name string, deps ...string) ts.Task {
		t.Helper()
		x, e := editor.Create(ctx, intent("create"+name), "site", ts.Fields{Title: name, DependsOn: deps})
		must(t, e)
		return x
	}
	queue := func(v ts.Task, key string) ts.Task {
		t.Helper()
		x, e := editor.Enqueue(ctx, intent(key), v.Key, v.Revision)
		must(t, e)
		return x
	}
	member := func(name string, pos int) ts.Task {
		t.Helper()
		v := create(name)
		details := ts.Details{Feature: &ts.Feature{ID: "feature", Title: "Addon", Position: pos, Size: 2, Branch: "work", Policy: "together"},
			PlanID: "plan", Documents: []ts.Document{{ID: "plan", Title: "Plan", Kind: "plan", Body: "Check format"}},
			Checklist: []ts.Item{{ID: "one", Text: "Run tests"}}}
		if pos == 2 {
			details.Orders = []string{"smoke"}
		}
		e := ts.Edit{Details: &details}
		x, err := editor.Amend(ctx, intent("edit"+name), v.Key, v.Revision, e)
		must(t, err)
		y, err := editor.Amend(ctx, intent("edit"+name), v.Key, v.Revision, e)
		must(t, err)
		if !reflect.DeepEqual(x, y) || len(x.Workspace.History) != 1 || len(x.Workspace.Marks) != 1 {
			t.Fatal("duplicate amendment")
		}
		if _, err := worker.Amend(ctx, intent("spoof"+name), v.Key, x.Revision, e); !errors.Is(err, ts.ErrState) {
			t.Fatalf("worker edited fields: %v", err)
		}
		return x
	}
	// Both versions address the same creation intent, including lost responses
	// across an upgrade. Only a genuinely new creation starts an empty journal.
	legacy := create("legacy")
	replayed, err := editor.CreateWithWorkspace(ctx, intent("createlegacy"), "site", legacy.Fields)
	must(t, err)
	if !reflect.DeepEqual(replayed, legacy) {
		t.Fatal("pre-upgrade receipt changed")
	}
	blank, err := editor.CreateWithWorkspace(ctx, intent("blank"), "site", ts.Fields{Title: "Draft"})
	must(t, err)
	if blank.Workspace == nil || blank.Workspace.CreatedAt.IsZero() || !reflect.DeepEqual(blank.Workspace, ts.NewWorkspace(blank.Key, "owner", blank.Workspace.CreatedAt)) {
		t.Fatal("incorrect initial author, number or journal")
	}
	replayed, err = editor.Create(ctx, intent("blank"), "site", blank.Fields)
	must(t, err)
	if !reflect.DeepEqual(blank, replayed) {
		t.Fatal("legacy client duplicated a workspace creation")
	}
	must(t, editor.Delete(ctx, intent("delete-draft"), blank.Key, blank.Revision))
	for _, status := range []string{"done", "cancelled", "failed"} {
		v, err := editor.CreateWithWorkspace(ctx, intent("start-"+status), "site", ts.Fields{Title: status})
		must(t, err)
		v = queue(v, "queue-"+status)
		g, err := worker.Acquire(ctx, intent("claim-"+status), ts.Claim{Key: v.Key, WorkerID: "owner", AttemptID: "legacy-" + status, Generation: v.Generation, ExpectedRevision: v.Revision})
		must(t, err)
		v, err = worker.Finish(ctx, intent("end-"+status), g, ts.Outcome{Status: status, ReportID: "report"})
		must(t, err)
		if v.Workspace.Archived != (status != "failed") || len(v.Workspace.Journal) != 1 || v.Workspace.Journal[0].Text != status {
			t.Fatalf("journal state after %s", status)
		}
		if err := editor.Delete(ctx, intent("delete-"+status), v.Key, v.Revision); !errors.Is(err, ts.ErrState) {
			t.Fatalf("deleted journal: %v", err)
		}
		_, err = editor.Amend(ctx, intent("late-"+status), v.Key, v.Revision, ts.Edit{Version: v.Workspace.Version, Note: &ts.Note{Kind: "note", Text: "Recheck"}})
		if status == "failed" {
			must(t, err)
		} else if !errors.Is(err, ts.ErrState) {
			t.Fatalf("archived journal mutated: %v", err)
		}
	}
	a, b := member("A", 1), member("B", 2)
	if _, err := editor.Replace(ctx, intent("cycle"), b.Key, b.Revision, ts.Fields{Title: "B", DependsOn: []string{a.TaskID}}); !errors.Is(err, ts.ErrInvalidDependency) {
		t.Fatalf("batch cycle: %v", err)
	}
	b, err = editor.Replace(ctx, intent("legacy"), b.Key, b.Revision, ts.Fields{Title: "B2"})
	must(t, err)
	if b.Feature() == nil || b.Feature().Position != 2 {
		t.Fatal("legacy Replace lost the workspace")
	}
	d := queue(create("D", b.TaskID), "queueD")
	a, b = queue(a, "queueA"), queue(b, "queueB")
	if a.Status != "queued" || b.Status != "blocked" || d.Status != "blocked" {
		t.Fatalf("initial phases %s %s %s", a.Status, b.Status, d.Status)
	}
	claim := func(v ts.Task, key string) ts.Claim {
		return ts.Claim{Key: v.Key, WorkerID: "owner", AttemptID: key, Generation: v.Generation, ExpectedRevision: v.Revision}
	}
	verify := func(v ts.Task, key, base, commit string) ts.Task {
		t.Helper()
		g, e := worker.Acquire(ctx, intent("acquire"+key), claim(v, key))
		must(t, e)
		note := ts.Edit{Version: v.Workspace.Version, Note: &ts.Note{Kind: "observation", Text: "Stand warms up", AttemptID: key}}
		saved, e := worker.Amend(ctx, intent("note"+key), v.Key, v.Revision+1, note)
		must(t, e)
		if saved.Revision != g.ExpectedRevision+1 || saved.Workspace.Version != note.Version+1 {
			t.Fatal("note invalidated grant")
		}
		if _, err := editor.Amend(ctx, intent("stale"+key), v.Key, saved.Revision, note); !errors.Is(err, ts.ErrConflict) {
			t.Fatalf("stale edit: %v", err)
		}
		if _, err := worker.Finish(ctx, intent("bypass"+key), g, ts.Outcome{Status: "done", ReportID: "report"}); !errors.Is(err, ts.ErrState) {
			t.Fatalf("bypassed orders: %v", err)
		}
		p := ts.Implementation{Authority: authority, ProjectID: "site", TaskID: v.TaskID, Generation: v.Generation, Revision: v.Revision, AttemptID: key, WorkerID: "owner", Base: base, Commit: commit, Tree: strings.Repeat("c", 40), SHA256: strings.Repeat("d", 64), Verification: "passed", ReportID: "report" + key, PlanID: "plan", PlanVersion: 1}
		if v.Key == b.Key {
			parent := a.Workspace.Implementation
			p.InputAttemptID, p.InputGeneration, p.InputRevision = parent.AttemptID, parent.Generation, parent.Revision
			stale := p
			stale.InputAttemptID = "first"
			bad, err := json.Marshal(stale)
			must(t, err)
			if _, err := worker.Finish(ctx, intent("stale-input"), g, ts.Outcome{Status: "verified", Proof: string(bad), ReportID: p.ReportID}); !errors.Is(err, ts.ErrState) {
				t.Fatalf("accepted stale attempt on identical commit: %v", err)
			}
		}
		raw, err := json.Marshal(p)
		must(t, err)
		o := ts.Outcome{Status: "verified", Proof: string(raw), ReportID: p.ReportID}
		x, e := worker.Finish(ctx, intent("finish"+key), g, o)
		must(t, e)
		y, e := worker.Finish(ctx, intent("finish"+key), g, o)
		must(t, e)
		if !reflect.DeepEqual(x, y) || x.Status != "verified" || x.Workspace.Archived || *x.Workspace.Implementation != p {
			t.Fatal("incorrect verified result")
		}
		r, e := worker.Lookup(ctx, v.Key, v.Generation, key)
		must(t, e)
		if r.Grant != nil || r.Outcome == nil || *r.Outcome != o {
			t.Fatal("grant still active or missing outcome")
		}
		return x
	}
	base, ca, cb := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("3", 40)
	a = verify(a, "first", base, ca)
	b = get(b)
	if b.Status != "queued" || get(d).Status != "blocked" {
		t.Fatal("prerequisites not distinguished")
	}
	a, err = editor.Amend(ctx, intent("revoke"), a.Key, a.Revision, ts.Edit{Version: a.Workspace.Version, Revoke: true})
	must(t, err)
	if get(b).Status != "blocked" {
		t.Fatal("revocation not propagated")
	}
	if _, err := worker.Acquire(ctx, intent("staleB"), claim(b, "stale")); !errors.Is(err, ts.ErrConflict) {
		t.Fatalf("stale child: %v", err)
	}
	a = verify(queue(a, "retryA"), "second", base, ca)
	b = verify(get(b), "third", ca, cb)
	if _, err := editor.Replace(ctx, intent("changeB"), b.Key, b.Revision, b.Fields); !errors.Is(err, ts.ErrState) {
		t.Fatalf("changed verified card: %v", err)
	}
	deploy := func(v ts.Task, key string) ts.Task {
		t.Helper()
		p := v.Workspace.Implementation
		r := ts.OrderResult{ID: "deploy", OperationID: "release1", Environment: "test", ArtifactSHA256: strings.Repeat("a", 64), Commit: p.Commit, AttemptID: p.AttemptID, Tip: cb}
		if _, err := editor.ResolveOrder(ctx, intent("spoofOrder"+key), v.Key, v.Revision, r); !errors.Is(err, ts.ErrState) {
			t.Fatalf("editor supplied proof: %v", err)
		}
		x, e := worker.ResolveOrder(ctx, intent("prepare"+key), v.Key, v.Revision, r)
		must(t, e)
		if x.Workspace.Deployment == nil || x.Status != "verified" {
			t.Fatal("intent is not confirmation")
		}
		if _, err := editor.Amend(ctx, intent("late"+key), v.Key, x.Revision, ts.Edit{Version: x.Workspace.Version, Cancel: true}); !errors.Is(err, ts.ErrState) {
			t.Fatalf("cancelled pending delivery: %v", err)
		}
		r.Evidence = "read-back"
		y, e := worker.ResolveOrder(ctx, intent("deploy"+key), x.Key, x.Revision, r)
		must(t, e)
		z, e := worker.ResolveOrder(ctx, intent("deploy"+key), x.Key, x.Revision, r)
		must(t, e)
		if !reflect.DeepEqual(y, z) || len(y.Workspace.Receipts) != 1 {
			t.Fatal("duplicate receipt")
		}
		return y
	}
	a, b = deploy(a, "A"), deploy(b, "B")
	if a.Status != "done" || !a.Workspace.Archived || b.Status != "verified" || b.Workspace.Archived || get(d).Status != "blocked" {
		t.Fatal("premature closure")
	}
	b, err = worker.ResolveOrder(ctx, intent("smoke"), b.Key, b.Revision, ts.OrderResult{ID: "smoke", OperationID: "check", AttemptID: "third", Commit: cb, Evidence: "passed"})
	must(t, err)
	if b.Status != "done" || !b.Workspace.Archived || get(d).Status != "queued" {
		t.Fatal("completion did not release dependent")
	}
	done := create("cancel")
	done, err = editor.Amend(ctx, intent("cancel"), done.Key, done.Revision, ts.Edit{Cancel: true})
	must(t, err)
	if done.Status != "cancelled" || !done.Workspace.Archived {
		t.Fatal("cancel is not archived")
	}
}

func TestSQLiteDowngradeRejectsWorkspaceLoss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	db, err := tasksqlite.Open(path)
	must(t, err)
	defer db.Close()
	ctx := t.Context()
	_, err = db.RegisterProject(ctx, intent("init"), "site", "")
	must(t, err)
	card, err := db.Create(ctx, intent("new"), "site", ts.Fields{Title: "migration"})
	must(t, err)
	legacy, _ := json.Marshal(map[string]ts.Task{card.TaskID: card})
	other, err := sql.Open("sqlite", path)
	must(t, err)
	defer other.Close()
	_, err = other.Exec("UPDATE projects SET cards=? WHERE id='site'", legacy)
	must(t, err)
	_, err = db.Amend(ctx, intent("edit"), card.Key, card.Revision, ts.Edit{Note: &ts.Note{Kind: "note", Text: "saved"}})
	must(t, err)
	if _, err = other.Exec("UPDATE projects SET cards=? WHERE id='site'", legacy); err == nil {
		t.Fatal("old binary dropped workspace")
	}
	x, err := db.Get(ctx, card.Key)
	must(t, err)
	if len(x.Workspace.Journal) != 1 {
		t.Fatal("journal lost")
	}
}

// Validate the observable transaction boundary through the public v1 API:
// no intermediate task event and no way to acquire through a legacy editor.
func checkAtomicCreate(t *testing.T, editor, worker fullStore) {
	t.Helper()
	ctx := t.Context()
	before, err := editor.List(ctx, "site", ts.Page{})
	must(t, err)
	disabled := false
	edit := ts.Edit{
		Fields:  &ts.Fields{Title: "Full"},
		Details: &ts.Details{Autonomous: &disabled, PlanID: "plan", Documents: []ts.Document{{ID: "plan", Title: "Spec", Kind: "plan", Body: "Do not run"}}},
		Attachments: []ts.Attachment{
			{ID: "first", Name: "format.txt", Purpose: "input", SizeBytes: 8, SHA256: strings.Repeat("a", 64)},
			{ID: "second", Name: "stand.txt", Purpose: "diagnostic", SizeBytes: 4, SHA256: "invalid"},
		},
	}
	if _, err := editor.CreateFull(ctx, intent("invalid-full"), "site", edit); !errors.Is(err, ts.ErrInvalidRequest) {
		t.Fatalf("invalid material accepted: %v", err)
	}
	after, err := editor.List(ctx, "site", ts.Page{})
	must(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed create exposed partial fields or an event")
	}
	edit.Attachments[1].SHA256 = strings.Repeat("b", 64)
	if _, err := worker.CreateFull(ctx, intent("spoof-full"), "site", edit); !errors.Is(err, ts.ErrState) {
		t.Fatalf("worker created task: %v", err)
	}
	project := ts.Key{ProjectID: "site"}
	if _, err := editor.LookupWorkspace(ctx, intent("full"), project, 0, edit); !errors.Is(err, ts.ErrNotFound) {
		t.Fatalf("missing receipt: %v", err)
	}
	card, err := editor.CreateFull(ctx, intent("full"), "site", edit)
	must(t, err)
	replay, err := editor.CreateFull(ctx, intent("full"), "site", edit)
	must(t, err)
	if !reflect.DeepEqual(card, replay) || card.Status != "pending" || card.Revision != 1 || card.Workspace.Version != 1 || len(card.Workspace.History) != 1 || !reflect.DeepEqual(card.Workspace.Attachments, edit.Attachments) {
		t.Fatal("incomplete or duplicated create")
	}
	if _, err := editor.Create(ctx, intent("full"), "site", *edit.Fields); !errors.Is(err, ts.ErrKeyReuse) {
		t.Fatal("legacy creation silently reused full intent", err)
	}
	after, err = editor.List(ctx, "site", ts.Page{})
	must(t, err)
	sub, err := editor.Watch(ctx, "site", before.Cursor)
	must(t, err)
	defer sub.Close()
	event, err := sub.Next(ctx)
	must(t, err)
	if event.Key != card.Key || event.Revision != 1 || event.Cursor != after.Cursor {
		t.Fatal("intermediate event exposed")
	}
	for _, e := range []ts.Edit{{Attachments: edit.Attachments}, {DetachIDs: []string{"second"}}} {
		e.Version, e.Note = card.Workspace.Version, &ts.Note{Kind: "note", Text: "Observation"}
		if _, err := worker.Amend(ctx, intent("illegal-batch"), card.Key, card.Revision, e); !errors.Is(err, ts.ErrState) {
			t.Fatal("worker altered attachments", err)
		}
	}
	initial := card
	amend := ts.Edit{Version: card.Workspace.Version, Note: &ts.Note{Kind: "note", Text: "before edit"}}
	amended, err := editor.Amend(ctx, intent("note-full"), card.Key, card.Revision, amend)
	must(t, err)
	card, err = editor.Replace(ctx, intent("legacy-full"), card.Key, card.Revision, ts.Fields{Title: "Editing from v1"})
	must(t, err)
	card, err = editor.Enqueue(ctx, intent("queue-full"), card.Key, card.Revision)
	must(t, err)
	if card.Status != "blocked" || len(card.Workspace.Attachments) != 2 {
		t.Fatal("legacy write lost execution limits")
	}
	beforeLookup, err := editor.List(ctx, "site", ts.Page{})
	must(t, err)
	for _, tc := range []struct {
		id      string
		key     ts.Key
		rev     uint64
		edit    ts.Edit
		receipt ts.Task
	}{{"full", project, 0, edit, initial}, {"note-full", initial.Key, initial.Revision, amend, amended}} {
		got, err := editor.LookupWorkspace(ctx, intent(tc.id), tc.key, tc.rev, tc.edit)
		must(t, err)
		if !reflect.DeepEqual(got, tc.receipt) {
			t.Fatalf("incorrect historical receipt %s", tc.id)
		}
		if _, err := worker.LookupWorkspace(ctx, intent(tc.id), tc.key, tc.rev, tc.edit); !errors.Is(err, ts.ErrState) {
			t.Fatalf("worker read receipt: %v", err)
		}
		if _, err := editor.LookupWorkspace(ctx, ts.Write{ActorID: "stranger", IdempotencyKey: tc.id}, tc.key, tc.rev, tc.edit); !errors.Is(err, ts.ErrNotFound) {
			t.Fatalf("wrong actor: %v", err)
		}
		tc.edit.Version++
		if _, err := editor.LookupWorkspace(ctx, intent(tc.id), tc.key, tc.rev, tc.edit); !errors.Is(err, ts.ErrKeyReuse) {
			t.Fatalf("wrong fingerprint: %v", err)
		}
	}
	afterLookup, err := editor.List(ctx, "site", ts.Page{})
	must(t, err)
	if !reflect.DeepEqual(beforeLookup, afterLookup) {
		t.Fatal("lookup changed task snapshot")
	}
	g := ts.Claim{Key: card.Key, WorkerID: "owner", AttemptID: "forbidden", Generation: card.Generation, ExpectedRevision: card.Revision}
	if _, err := worker.Acquire(ctx, intent("acquire-full"), g); !errors.Is(err, ts.ErrState) {
		t.Fatal("worker acquired restricted card", err)
	}
}

// B cannot interleave its ordinary prerequisite with a feature already using
// the only writable branch. Test membership, legacy writes and admission.
func checkFeaturePrerequisites(t *testing.T, editor, worker fullStore) {
	t.Helper()
	ctx := t.Context()
	makeStep := func(position int, deps ...string) ts.Task {
		t.Helper()
		f := ts.Feature{ID: "external", Title: "Feature", Branch: "work", Position: position, Size: 2, Policy: "immediate"}
		v, err := editor.CreateFull(ctx, intent(fmt.Sprintf("member%d", position)), "site", ts.Edit{Fields: &ts.Fields{Title: "Step", DependsOn: deps}, Details: &ts.Details{Feature: &f}})
		must(t, err)
		return v
	}
	phase := func(v ts.Task, status string) ts.Task {
		t.Helper()
		current, err := editor.Get(ctx, v.Key)
		must(t, err)
		if current.Status != status {
			t.Fatalf("expected %s, got %s", status, current.Status)
		}
		return current
	}
	claim := func(v ts.Task, id string) ts.Claim {
		return ts.Claim{Key: v.Key, WorkerID: "owner", AttemptID: id, Generation: v.Generation, ExpectedRevision: v.Revision}
	}
	x, err := editor.Create(ctx, intent("external"), "site", ts.Fields{Title: "External"})
	must(t, err)
	a := makeStep(1)
	a, err = editor.Enqueue(ctx, intent("external-A"), a.Key, a.Revision)
	must(t, err)
	phase(a, "queued")
	b := makeStep(2, x.TaskID)
	blocked := phase(a, "blocked")
	if blocked.Revision <= a.Revision {
		t.Fatal("A kept stale revision")
	}
	if _, err := worker.Acquire(ctx, intent("stale-A"), claim(a, "stale-A")); !errors.Is(err, ts.ErrConflict) {
		t.Fatalf("admitted stale A: %v", err)
	}
	if _, err := worker.Acquire(ctx, intent("blocked-A"), claim(blocked, "blocked-A")); !errors.Is(err, ts.ErrState) {
		t.Fatalf("admitted blocked A: %v", err)
	}
	b, err = editor.Replace(ctx, intent("remove-dependency"), b.Key, b.Revision, ts.Fields{Title: "B"})
	must(t, err)
	phase(a, "queued")
	cycle, err := editor.Create(ctx, intent("cycle-target"), "site", ts.Fields{Title: "Cycle", DependsOn: []string{a.TaskID}})
	must(t, err)
	if _, err := editor.Replace(ctx, intent("add-cycle"), b.Key, b.Revision, ts.Fields{Title: "B", DependsOn: []string{cycle.TaskID}}); !errors.Is(err, ts.ErrInvalidDependency) {
		t.Fatalf("admitted cycle through first step: %v", err)
	}
	b, err = editor.Replace(ctx, intent("restore-dependency"), b.Key, b.Revision, ts.Fields{Title: "B", DependsOn: []string{x.TaskID}})
	must(t, err)
	phase(a, "blocked")
	x, err = editor.Enqueue(ctx, intent("queue-X"), x.Key, x.Revision)
	must(t, err)
	grant, err := worker.Acquire(ctx, intent("claim-X"), claim(x, "x-attempt"))
	must(t, err)
	_, err = worker.Finish(ctx, intent("finish-X"), grant, ts.Outcome{Status: "done", ReportID: "report-x"})
	must(t, err)
	a = phase(a, "queued")
	_, err = worker.Acquire(ctx, intent("claim-A"), claim(a, "a-started"))
	must(t, err)
	y, err := editor.Create(ctx, intent("late-external"), "site", ts.Fields{Title: "Too late"})
	must(t, err)
	if _, err := editor.Replace(ctx, intent("late-condition"), b.Key, b.Revision, ts.Fields{Title: "B", DependsOn: []string{y.TaskID}}); !errors.Is(err, ts.ErrInvalidDependency) {
		t.Fatalf("admitted new condition after branch claimed: %v", err)
	}
	for i, edit := range []ts.Edit{{Cancel: true}, {Details: &ts.Details{}}} {
		edit.Version = b.Workspace.Version
		if _, err := editor.Amend(ctx, intent(fmt.Sprintf("late-member%d", i)), b.Key, b.Revision, edit); !errors.Is(err, ts.ErrState) {
			t.Fatalf("changed active feature membership: %v", err)
		}
	}
}
