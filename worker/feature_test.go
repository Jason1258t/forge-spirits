package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/config"
	"forge.local/worker/delivery"
	"forge.local/worker/office"
	"forge.local/worker/tasksqlite"
)

type lostClose struct {
	delivery.Authority
	lost bool
}

func (db *lostClose) ResolveOrder(ctx context.Context, w ts.Write, k ts.Key, rev uint64, r ts.OrderResult) (ts.Task, error) {
	v, err := db.Authority.ResolveOrder(ctx, w, k, rev, r)
	if err == nil && r.Evidence != "" && !db.lost {
		db.lost = true
		return ts.Task{}, ts.ErrUnknown
	}
	return v, err
}

type unavailableOrder struct {
	delivery.Authority
	key ts.Key
}

func (db unavailableOrder) ResolveOrder(ctx context.Context, w ts.Write, k ts.Key, rev uint64, r ts.OrderResult) (ts.Task, error) {
	if k == db.key && r.Evidence == "" {
		return ts.Task{}, ts.ErrState
	}
	return db.Authority.ResolveOrder(ctx, w, k, rev, r)
}

type delayedIntent struct {
	delivery.Authority
	started, resume chan struct{}
}

func (db *delayedIntent) ResolveOrder(ctx context.Context, w ts.Write, k ts.Key, rev uint64, r ts.OrderResult) (ts.Task, error) {
	if r.Evidence != "" {
		close(db.started)
		select {
		case <-db.resume:
		case <-ctx.Done():
			return ts.Task{}, ctx.Err()
		}
	}
	return db.Authority.ResolveOrder(ctx, w, k, rev, r)
}

func TestFeatureOneSlot(t *testing.T) {
	for _, policy := range []string{"together", "sequential", "immediate"} {
		t.Run(policy, func(t *testing.T) { featureScenario(t, policy, false) })
	}
}

func TestFeatureReplan(t *testing.T) { featureScenario(t, "together", true) }

// Real runner, verification, bare Git, local acceptance, ledger, SQLite
// and directory target. Only loss/delay of the task receipt is injected.
func featureScenario(t *testing.T, policy string, replan bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	f, repo := queuedDelivery(t)
	harness, e := os.Executable()
	must(t, e)
	cfgFile := filepath.Join(filepath.Dir(repo), "contractor.yaml")
	original, e := os.ReadFile(cfgFile)
	must(t, e)
	yaml, _, _ := strings.Cut(string(original), "paths:")
	yaml += fmt.Sprintf(`paths: [format.json, mechanic.txt, check.txt, revision.txt]
argv: [%q, "-test.run=^TestFeatureHarness$", "--", "build-step"]
verifyArgv: [%q, "-test.run=^TestFeatureHarness$", "--", "verify-step"]
envAllow: []
`, harness, harness)
	must(t, os.WriteFile(cfgFile, []byte(yaml), 0600))
	initial := chainGit(t, repo, "rev-parse", "HEAD")
	bare := filepath.Join(t.TempDir(), "feature.git")
	chainGit(t, repo, "clone", "--bare", "--local", "--no-hardlinks", "--template=", "--", repo, bare)
	chainGit(t, bare, "update-ref", "refs/heads/work", initial)
	profile := delivery.Profile{Version: 1, ProjectID: "site", Reviewer: "qa", Publisher: "ops", Chain: &delivery.ChainPolicy{BaseCommit: initial}, Steps: []delivery.Step{{Kind: "merge", Target: bare, Ref: "work"}}}
	service := delivery.Service{StateDir: filepath.Join(t.TempDir(), "ledger"), Adapters: delivery.LocalAdapters()}
	gate, err := delivery.NewGate(service.StateDir, profile)
	must(t, err)
	file := filepath.Join(t.TempDir(), "tasks.db")
	db, err := tasksqlite.Open(file)
	must(t, err)
	defer db.Close()
	write := func(key string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: key} }
	_, err = db.RegisterProject(ctx, write("register"), "site", repo)
	must(t, err)
	var keys []ts.Key
	for i, title := range featureTitles {
		fields := ts.Fields{Title: title, Description: []string{"Добавить поле **heat** в описание рецепта для наковальни.", "Удвоить значение из файла `format.json` и сохранить силу удара.", "Сверить результат механики с рецептом и записать итог проверки.", "Дождаться всех ордеров по механике, включая проверку стенда."}[i]}
		if i == 3 {
			fields.DependsOn = []string{keys[1].TaskID}
		}
		v, e := db.CreateWithWorkspace(ctx, write(fmt.Sprint("create", i)), "site", fields)
		must(t, e)
		keys = append(keys, v.Key)
		if i < 3 {
			d := ts.Details{Priority: 2, Kind: "feature", Feature: &ts.Feature{ID: "addon", Title: "Рецепты ковки", Branch: "work", Position: i + 1, Size: 3, Policy: policy}}
			if i == 1 {
				d.Orders = []string{"stand"}
			}
			v, e = db.Amend(ctx, write(fmt.Sprint("amend", i)), v.Key, v.Revision, ts.Edit{Details: &d})
			must(t, e)
		}
		v, e = db.Enqueue(ctx, write(fmt.Sprint("queue", i)), v.Key, v.Revision)
		must(t, e)
		if i > 0 && v.Status != "blocked" {
			t.Fatal("not waiting", v.Status)
		}
	}
	read := func(i int) ts.Task { v, err := db.Get(ctx, keys[i]); must(t, err); return v }
	w, err := Open(ctx, f.cfg, Ports{Tasks: db, Delivery: gate})
	must(t, err)
	defer func() { w.Close() }()
	if w.supervisor.limit != 1 {
		t.Fatal("expected one slot")
	}
	tick := func() {
		t.Helper()
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		must(t, w.tick(ctx))
		if w.Status().Reserved > 1 {
			t.Fatal("second reservation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	target := delivery.FeatureTarget{Feature: "addon", Directory: t.TempDir(), Environment: "stand", Worker: "home"}
	worker := db.ForWorker("home")
	wait := &delayedIntent{Authority: worker, started: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	base := initial
	count := 3
	if replan {
		count = 6
	}
	var oldTip string
	for index := 0; index < count; index++ {
		i := index % 3
		if index == 3 {
			oldTip = base
			for _, j := range []int{0, 2, 1} {
				v := read(j)
				_, e = db.Amend(ctx, write(fmt.Sprint("revoke", j)), v.Key, v.Revision, ts.Edit{Version: v.Workspace.Version, Revoke: true})
				must(t, e)
				if j == 0 {
					if _, e = gate.PublishFeature(ctx, worker, target); !errors.Is(e, delivery.ErrConflict) {
						t.Fatal("published revoked prefix", e)
					}
					if entries, e := os.ReadDir(target.Directory); e != nil || len(entries) != 0 {
						t.Fatal("unexpected effect")
					}
				}
			}
			root := read(0)
			root.Fields.Description += "\nrevision-2"
			_, e = db.Amend(ctx, write("corrected"), root.Key, root.Revision, ts.Edit{Version: root.Workspace.Version, Fields: &root.Fields})
			must(t, e)
			for j := range 3 {
				v := read(j)
				_, e = db.Enqueue(ctx, write(fmt.Sprint("retry", j)), v.Key, v.Revision)
				must(t, e)
			}
			w.provisioner.next = time.Time{}
			tick()
			if len(w.durable.Attempts) != 3 {
				t.Fatal("started over revoked commits")
			}
			w.Close()
			// The operator keeps the old branch and journal for audit.
			// A fresh private chain starts from the original trusted base.
			next := filepath.Join(t.TempDir(), "replan.git")
			chainGit(t, repo, "clone", "--bare", "--local", "--no-hardlinks", "--template=", "--", repo, next)
			chainGit(t, next, "update-ref", "refs/heads/work", initial)
			profile.Steps[0].Target = next
			service.StateDir = filepath.Join(t.TempDir(), "replan-ledger")
			gate, e = delivery.NewGate(service.StateDir, profile)
			must(t, e)
			w, e = Open(ctx, f.cfg, Ports{Tasks: db, Delivery: gate})
			must(t, e)
			base = initial
		}
		for len(w.durable.Attempts) <= index || w.durable.Attempts[index].Stage != "delivering" {
			tick()
			if len(w.durable.Attempts) > index {
				a := w.durable.Attempts[index]
				if a.Stage == "closed" || a.Stage == "interrupted" {
					t.Fatal(i, a.Stage, a.Git.Result.Reason, a.Status)
				}
			}
		}
		a := w.durable.Attempts[index]
		if a.Claim.Key != keys[i] || a.Git.Commit != base {
			t.Fatal("wrong base", i, base, a.Git.Commit)
		}
		if w.Status().Reserved != 0 {
			t.Fatal("review still occupies a contractor slot")
		}
		for j, name := range featureFiles[:i+1] {
			data, e := os.ReadFile(filepath.Join(a.Workspace, "work", name))
			must(t, e)
			if string(data) != featureValues[j] {
				t.Fatal("wrong cumulative content", name)
			}
		}
		if i == 1 {
			unrelated := ts.Task{Key: ts.Key{ProjectID: "site", TaskID: "other"}}
			cards := map[string]ts.Task{keys[0].TaskID: read(0)}
			if branchAvailable(cards, unrelated, "work") || !branchAvailable(cards, unrelated, "another") {
				t.Fatal("branch reservation crossed feature boundary")
			}
		}
		if policy == "immediate" && i == 1 {
			if read(0).Status != "verified" || read(0).Workspace.Deployment.Tip != base {
				t.Fatal("advanced pinned version")
			}
			t.Log("B finished execution before A received deployment acknowledgement")
		}
		plan, e := profile.ForVerified(a.Claim.AttemptID, base, a.Git.Result.Tree)
		must(t, e)
		packagePath := filepath.Join(a.Workspace, "result.patch")
		order := delivery.Order{ID: a.Claim.AttemptID, ProjectID: "site", Owner: "qa", ExpiresAt: a.Due, SHA256: a.Git.Result.SHA256}
		_, e = service.Review(plan, delivery.AcceptanceOrder{Order: order, TaskID: a.Claim.TaskID, AttemptID: a.Claim.AttemptID}, "qa", packagePath, true, "passed")
		must(t, e)
		for range 3 {
			w.provisioner.next = time.Time{}
			tick()
		}
		if len(w.durable.Attempts) != index+1 || read(i+1).Status != "blocked" {
			t.Fatal("premature successor")
		}
		order.ID = "ship-" + order.ID
		order.Owner = "ops"
		res, e := service.Deliver(ctx, plan, delivery.DeliveryOrder{Order: order, AcceptanceID: a.Claim.AttemptID, Actions: []string{"merge"}}, "ops", packagePath)
		must(t, e)
		base = res.Decision.Proof.Commit
		for a.Stage != "closed" {
			tick()
			if a.Stage == "interrupted" {
				t.Fatal("interrupted")
			}
		}
		v := read(i)
		if v.Status != "verified" || v.Workspace.Archived || v.Workspace.Implementation.Commit != base {
			t.Fatal(i, v.Status)
		}
		t.Logf("step %d base %s commit %s tree %s", i+1, a.Git.Commit, base, a.Git.Result.Tree)
		target.Tip = base
		if index >= 3 {
			updated := chainGit(t, profile.Steps[0].Target, "show", base+":revision.txt")
			if updated != "2" || v.Generation != 2 || chainGit(t, bare, "rev-parse", "work") != oldTip {
				t.Fatal("invalid rebuild", updated, v.Generation)
			}
		}
		if !replan && policy == "together" && i == 2 {
			if dir := os.Getenv("FS_TEST_FEATURE_PREVIEW"); dir != "" {
				// Export only this synthetic catalog for a separate, read-only UI demonstration.
				must(t, os.Mkdir(dir, 0700))
				data, e := os.ReadFile(file)
				must(t, e)
				must(t, os.WriteFile(filepath.Join(dir, "tasks.db"), data, 0600))
			}
		}
		if policy == "immediate" {
			switch i {
			case 0:
				go func(pin delivery.FeatureTarget) { _, e := gate.PublishFeature(ctx, wait, pin); done <- e }(target)
				select {
				case <-wait.started:
				case err := <-done:
					t.Fatal(err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			case 1:
				close(wait.resume)
				must(t, <-done)
				fallthrough
			case 2:
				_, e = gate.PublishFeature(ctx, worker, target)
				must(t, e)
			}
		}
	}
	if w.Status().Reserved != 0 || read(3).Status != "blocked" {
		t.Fatal(w.Status())
	}
	if policy != "immediate" {
		before, e := os.ReadDir(target.Directory)
		must(t, e)
		if len(before) != 0 || read(0).Status != "verified" || read(1).Status != "verified" {
			t.Fatal("intermediate deployment")
		}
		dbLost := &lostClose{Authority: worker}
		_, e = gate.PublishFeature(ctx, dbLost, target)
		if !errors.Is(e, ts.ErrUnknown) || read(0).Status != "done" {
			t.Fatal("lost close", e)
		}
		w.Close()
		w, err = Open(ctx, f.cfg, Ports{Tasks: db, Delivery: gate})
		must(t, err)
		gate, e = delivery.NewGate(service.StateDir, profile)
		must(t, e)
		var first os.FileInfo
		var path string
		if policy == "sequential" {
			path = filepath.Join(target.Directory, read(0).Receipt("deploy").OperationID, "package.bin")
			first, e = os.Stat(path)
			must(t, e)
			_, e = gate.PublishFeature(ctx, unavailableOrder{worker, keys[1]}, target)
			if !errors.Is(e, ts.ErrState) || read(1).Receipt("deploy") != nil || read(2).Receipt("deploy") != nil {
				t.Fatal("failed second operation did not stop sequence", e)
			}
		}
		_, e = gate.PublishFeature(ctx, worker, target)
		must(t, e)
		if first != nil {
			after, e := os.Stat(path)
			must(t, e)
			if !os.SameFile(first, after) || !first.ModTime().Equal(after.ModTime()) {
				t.Fatal("first deployment was rewritten")
			}
		}
	}
	files, err := os.ReadDir(target.Directory)
	must(t, err)
	want := 3
	if policy == "together" {
		want = 1
	}
	if len(files) != want || read(0).Status != "done" || read(2).Status != "done" || read(1).Status != "verified" || read(1).Workspace.Archived || read(3).Status != "blocked" {
		t.Fatal("wrong closure", len(files), read(0).Status, read(1).Status, read(2).Status, read(3).Status)
	}
	b := read(1)
	proof := b.Workspace.Implementation
	ledger, err := office.Open(filepath.Join(t.TempDir(), "office"), office.Config{Projects: map[string]map[string]office.Member{"site": {
		"contractor": {Department: "dev", Role: "contractor"}, "qa": {Department: "acceptance", Role: "acceptance"},
	}}})
	must(t, err)
	defer ledger.Close()
	order := func(actor string, r office.Request) {
		r.ID, r.Project, r.Key = "stand", "site", "stand-"+r.Action
		_, err := ledger.Do(ctx, actor, r)
		must(t, err)
	}
	order("contractor", office.Request{Action: "issue", Kind: "acceptance", Target: "qa", Task: b.TaskID, Attempt: proof.AttemptID, Subject: proof.SHA256, Deadline: time.Now().UTC().Add(time.Hour), Expected: "Check stand"})
	order("qa", office.Request{Action: "start"})
	journal := office.TaskJournal{Access: office.JournalAccess{Authority: proof.Authority, Project: "site", Task: b.TaskID, Actor: "qa", Order: "stand", Kind: "acceptance", Attempt: proof.AttemptID, Confirm: true}, Office: ledger, Tasks: db, Writer: db}
	if err = journal.ConfirmCheck(ctx, worker, "qa", "site", "stand"); !errors.Is(err, office.ErrDenied) {
		t.Fatal("unapproved check accepted", err)
	}
	order("qa", office.Request{Action: "submit", Verdict: "pass", Evidence: "check-1", Text: "Stand confirmed the expected result"})
	order("contractor", office.Request{Action: "approve"})
	for range 2 {
		must(t, journal.ConfirmCheck(ctx, worker, "qa", "site", "stand"))
	}
	if !read(1).Workspace.Archived || read(3).Status != "queued" {
		t.Fatal("D not released")
	}
	t.Logf("%d deployments; D released only after stand receipt", len(files))
}

var featureTitles = []string{"Описать формат рецепта", "Рассчитать силу удара", "Проверить механику ковки", "Обновить справочник игрока"}
var featureFiles = []string{"format.json", "mechanic.txt", "check.txt"}
var featureValues = []string{`{"heat":21}`, "42", "passed"}

// A deterministic local Contractor fixture. B computes from A, C compares
// both files. The verifier is a separate process on a fresh checkout.
func TestFeatureHarness(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case "build-step":
		input, err := io.ReadAll(os.Stdin)
		must(t, err)
		title, _, _ := strings.Cut(string(input), "\n")
		if title == featureTitles[0] {
			if strings.Contains(string(input), "revision-2") {
				must(t, os.WriteFile("revision.txt", []byte("2"), 0600))
			}
			must(t, os.WriteFile(featureFiles[0], []byte(featureValues[0]), 0600))
			return
		}
		b, err := os.ReadFile(featureFiles[0])
		must(t, err)
		var recipe struct{ Heat int }
		must(t, json.Unmarshal(b, &recipe))
		force := fmt.Sprint(recipe.Heat * 2)
		if title == featureTitles[1] {
			must(t, os.WriteFile(featureFiles[1], []byte(force), 0600))
			return
		}
		b, err = os.ReadFile(featureFiles[1])
		must(t, err)
		if title != featureTitles[2] || string(b) != force {
			t.Fatal("mechanic mismatch")
		}
		must(t, os.WriteFile(featureFiles[2], []byte("passed"), 0600))
	case "verify-step":
		for i, name := range featureFiles {
			data, err := os.ReadFile(name)
			if i > 0 && os.IsNotExist(err) {
				return
			}
			must(t, err)
			if string(data) != featureValues[i] {
				t.Fatal("bad result", name)
			}
		}
	default:
		t.Skip("only used as a child process")
	}
}

// Both projects use a ref named work. They must not share a reservation.
func TestFeatureWaitingAllowsIndependentProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := newProjectDir(t)
	path := filepath.Join(t.TempDir(), "worker.yaml")
	must(t, config.Init(path))
	cfg, err := config.Load(path)
	must(t, err)
	cfg.Worker.MaxContractors = 1
	db, err := tasksqlite.Open(filepath.Join(t.TempDir(), "tasks.db"))
	must(t, err)
	defer db.Close()
	w, err := Open(ctx, cfg, Ports{Tasks: db})
	must(t, err)
	defer w.Close()
	if w.supervisor.limit != 1 {
		t.Fatal("one slot required")
	}
	write := func(k string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: k} }
	for i, project := range []string{"alpha", "beta"} {
		p, _ := makeProject(t, dir, project)
		_, err = db.RegisterProject(ctx, write("register-"+project), project, p.Repository)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(dir, project, "READY"), []byte("v1\n"), 0600))
		v, e := db.CreateWithWorkspace(ctx, write("new-"+project), project, ts.Fields{Title: project})
		must(t, e)
		if i == 0 {
			d := ts.Details{Feature: &ts.Feature{ID: "first", Title: "Alpha", Position: 1, Size: 1, Policy: "together", Branch: "work"}}
			v, e = db.Amend(ctx, write("amend"), v.Key, v.Revision, ts.Edit{Details: &d})
			must(t, e)
		}
		_, e = db.Enqueue(ctx, write("enqueue-"+project), v.Key, v.Revision)
		must(t, e)
		w.provisioner.next = time.Time{}
		for {
			must(t, ctx.Err())
			must(t, w.tick(ctx))
			if w.Status().Reserved > 1 {
				t.Fatal("overbooked")
			}
			if len(w.durable.Attempts) > i {
				a := w.durable.Attempts[i]
				if a.Claim.Key != v.Key || a.Stage == "interrupted" {
					t.Fatal("wrong attempt", a.Stage)
				}
				if a.Stage == "delivering" {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if w.durable.Attempts[0].Stage != "delivering" || w.durable.Attempts[1].Git.Result.Reason != "passed" {
		t.Fatal("expected beta to finish execution while alpha awaits review")
	}
}
