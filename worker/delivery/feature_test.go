package delivery

import (
	"encoding/json"
	"path/filepath"
	"testing"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

func TestFeatureLostPublicationReply(t *testing.T) {
	ctx := t.Context()
	f, g, _, _ := chainFixture(t)
	path := filepath.Join(t.TempDir(), "tasks")
	db, e := tasksqlite.Open(path)
	must(t, e)
	defer db.Close()
	w := func(k string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: k} }
	_, e = db.RegisterProject(ctx, w("register"), "site", "")
	must(t, e)
	v, e := db.CreateWithWorkspace(ctx, w("new"), "site", ts.Fields{Title: "feature"})
	must(t, e)
	d := ts.Details{Feature: &ts.Feature{ID: "feature", Title: "Feature", Branch: "main", Policy: "together", Position: 1, Size: 1}}
	v, e = db.Amend(ctx, w("amend"), v.Key, v.Revision, ts.Edit{Details: &d})
	must(t, e)
	v, e = db.Enqueue(ctx, w("queue"), v.Key, v.Revision)
	must(t, e)
	worker := db.ForWorker("owner")
	grant, e := worker.Acquire(ctx, w("acquire"), ts.Claim{Key: v.Key, WorkerID: "owner", AttemptID: "one", Generation: v.Generation, ExpectedRevision: v.Revision})
	must(t, e)
	first := chainCandidate(t, f, f.profile.Chain.BaseCommit, "one")
	first.review.TaskID = v.TaskID
	first.accept(t)
	r, e := first.deliver()
	must(t, e)
	proof := r.Decision.Proof
	source, e := db.AuthorityID(ctx)
	must(t, e)
	p := ts.Implementation{Authority: source, ProjectID: "site", TaskID: v.TaskID, WorkerID: "owner", AttemptID: "one", Generation: v.Generation, Revision: v.Revision, Base: proof.BaseCommit, Commit: proof.Commit, Tree: proof.Tree, SHA256: first.order.SHA256, ReportID: "report", Verification: r.Receipts[0].OperationID}
	raw, e := json.Marshal(p)
	must(t, e)
	_, e = worker.Finish(ctx, w("finish"), grant, ts.Outcome{Status: "verified", Proof: string(raw), ReportID: "report"})
	must(t, e)
	target := FeatureTarget{Worker: "owner", Tip: proof.Commit, Feature: "feature", Environment: "staging", Directory: t.TempDir()}
	adapter := &lost{Adapter: Directory{}}
	_, e = g.publishFeature(ctx, worker, target, adapter)
	want(t, e, ErrUnknown)
	v, e = db.Get(ctx, v.Key)
	must(t, e)
	if v.Status != "verified" || v.Workspace.Deployment == nil || v.Workspace.Archived {
		t.Fatal("unconfirmed deployment closed the task")
	}
	// Re-open both services. A later confirmed branch advance does not
	// change the operation, deployment destination or checked-out version.
	second := chainCandidate(t, f, proof.Commit, "two")
	second.accept(t)
	_, e = second.deliver()
	must(t, e)
	restarted, e := tasksqlite.Open(path)
	must(t, e)
	defer restarted.Close()
	adapter.hide = false
	result, e := f.gate(t).publishFeature(ctx, restarted.ForWorker("owner"), target, adapter)
	must(t, e)
	v, e = restarted.Get(ctx, v.Key)
	must(t, e)
	if adapter.calls != 1 || len(result) != 1 || result[0].Tip != proof.Commit || v.Status != "done" || !v.Workspace.Archived {
		t.Fatal("did not reconcile exact receipt")
	}
}

// The second commit descends from the first but replaces all its content.
func TestFeatureRejectsOverwrittenMember(t *testing.T) {
	f, _, repo, _ := chainFixture(t)
	base := f.profile.Chain.BaseCommit
	var group []ts.Task
	for _, id := range []string{"one", "two"} {
		step := chainCandidate(t, f, base, id)
		step.accept(t)
		r, e := step.deliver()
		must(t, e)
		p := ts.Implementation{Base: base, Commit: r.Decision.Proof.Commit}
		base = p.Commit
		group = append(group, ts.Task{Workspace: &ts.Workspace{Implementation: &p}})
		_, e = featureArchive(t.Context(), repository(repo), group[len(group)-1:])
		must(t, e)
	}
	_, e := featureArchive(t.Context(), repository(repo), group)
	want(t, e, ErrConflict)
}
