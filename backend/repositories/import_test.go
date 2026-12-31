package repositories

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"forge.local/backend"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/gateway"
	"forge.local/worker/config"
	"forge.local/worker/tasksqlite"
)

type importRegistry struct {
	*lostReply
	before func()
}

func (r *importRegistry) WhileIdle(ctx context.Context, id string, publish func() error) error {
	if r.before != nil {
		r.before()
	}
	return r.lostReply.WhileIdle(ctx, id, publish)
}

func TestAttachRegisteredRoot(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(err)
	root := filepath.Join(base, "projects")
	must(os.Mkdir(root, 0700))
	db := filepath.Join(base, "gateway.db")
	library, err := gateway.Open(db)
	must(err)
	defer library.Close()
	_, err = library.Change(ctx, "operator", "conn", "a", gateway.Fields{Name: "Fixture", BaseURL: "https://example.org/v1", Model: "demo", Format: gateway.Chat, Enabled: true, KeyRef: "env:FS_DUMMY"}, false)
	must(err)
	_, err = library.ChangeRoute(ctx, "operator", "save", gateway.Route{ID: "coding", Harness: "opencode", Connections: []string{"a"}, TimeoutSeconds: 600, MaxCalls: 3}, false)
	must(err)
	tasks, err := tasksqlite.Open(filepath.Join(base, "tasks.db"))
	must(err)
	defer tasks.Close()
	reg := &importRegistry{lostReply: &lostReply{Store: tasks}}
	git := func(dir string, args ...string) string {
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + base, "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	src := filepath.Join(base, "source")
	git(base, "init", "-b", "main", "--template=", src)
	must(put(src, "a.json", []byte("{}")))
	commit := func() string {
		git(src, "add", ".")
		git(src, "-c", "user.name=test", "-c", "user.email=test@invalid", "commit", "-m", "fixture")
		return git(src, "rev-parse", "HEAD")
	}
	sha := commit()
	p := policy{Harness: "/usr/bin/true", Verify: "/usr/bin/true", Aliases: map[string]string{"fixture": src}, Environments: []preset{{environment: environment{"linux", "Linux", []string{"json"}, []string{"coding"}}, Binary: "/usr/bin/true"}}}
	for _, name := range []string{"lost", "unapproved", "busy", "wrongroot", "wronghead", "dirty", "staged", "extra", "link", "work", "alternate", "swapped", "pending", "wrongsource", "latechange", "headchange", "sparse"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, name)
			repo := filepath.Join(dir, "repo")
			must(os.Mkdir(dir, 0700))
			pin := sha
			if name == "sparse" {
				must(os.Mkdir(filepath.Join(src, ".agents"), 0700))
				must(os.Symlink("../a.json", filepath.Join(src, ".agents", "skills")))
				pin = commit()
			}
			git(dir, "clone", "--no-local", "--template=", src, repo)
			git(repo, "checkout", "--detach", pin)
			registered := repo
			if name == "wrongroot" {
				registered = src
			}
			write := func(key string) ts.Write { return ts.Write{ActorID: "operator", IdempotencyKey: name + "-" + key} }
			_, err := tasks.RegisterProject(ctx, write("init"), name, registered)
			must(err)
			draft, err := tasks.Create(ctx, write("draft"), name, ts.Fields{Title: "preserve"})
			must(err)
			reg.before = nil
			switch name {
			case "latechange":
				reg.before = func() { must(put(repo, "a.json", []byte("changed"))) }
			case "headchange":
				git(repo, "checkout", "main")
			case "busy":
				_, err = tasks.Enqueue(ctx, write("queue"), draft.Key, draft.Revision)
				must(err)
			case "wronghead":
				pin = strings.Repeat("a", 40)
			case "dirty":
				must(put(repo, "a.json", []byte("[]")))
			case "staged":
				must(put(repo, "a.json", []byte("[]")))
				git(repo, "add", "a.json")
				must(put(repo, "a.json", []byte("{}")))
			case "alternate":
				must(put(filepath.Join(repo, ".git", "objects", "info"), "alternates", []byte(filepath.Join(src, ".git", "objects")+"\n")))
			case "swapped":
				must(os.Rename(repo, repo+"-backup"))
				must(os.Symlink(repo+"-backup", repo))
			case "pending":
				must(put(dir, "PENDING", []byte("unconfirmed")))
			case "extra":
				must(put(repo, "ignored", []byte("x")))
			case "link":
				must(os.Symlink("a.json", filepath.Join(repo, "other")))
			case "work":
				must(os.Mkdir(filepath.Join(dir, "work.git"), 0700))
			case "sparse":
				git(repo, "sparse-checkout", "set", "--no-cone", "/*", "!/.agents/skills")
			}
			p.Imports = nil
			if name != "unapproved" {
				p.Imports = map[string]importPin{name: {"local:fixture", "main", pin}}
			}
			if name == "wrongsource" {
				p.Imports[name] = importPin{"local:other", "main", pin}
			}
			settings := filepath.Join(base, "policy")
			must(put(base, "policy", p))
			open := func() *Store { s, e := Open(root, settings, db, reg, library); must(e); return s }
			body := map[string]any{"projectId": name, "repository": "local:fixture", "branch": "main", "environment": "linux", "check": "json", "paths": []string{"a.json"}, "route": "coding", "timeoutSeconds": 120}
			connect := func() (any, error) { return open().Connect(ctx, "operator", "attach-"+name, body) }
			before, err := os.Stat(repo)
			must(err)
			reg.losePublish = name == "lost"
			if name != "lost" {
				got, err := connect()
				if name == "sparse" && !errors.Is(err, ts.ErrInvalidRequest) {
					t.Fatal("hidden link did not reach full tree validation", err)
				}
				if err == nil || ready(dir) || reg.writes != 0 {
					t.Fatalf("unsafe attachment: %v %v", got, err)
				}
				if name != "work" {
					if _, e := os.Lstat(filepath.Join(dir, "work.git")); !os.IsNotExist(e) {
						t.Fatal("unexpected work.git")
					}
				}
				return
			}
			post := func(status int, code, commit string) {
				t.Helper()
				// Reach the real adapter through the HTTP permissions and schema checks.
				cfg := backend.Config{Database: filepath.Join(base, "panel.db"), Origin: "https://panel.test", Authenticate: func(*http.Request) string { return "operator" }, Allow: func(string, backend.Access) bool { return true }}
				cfg.Modules.RepositoryProfiles = open()
				app, e := backend.New(cfg, tasks, tasks)
				must(e)
				srv := httptest.NewServer(app.Panel())
				data, e := json.Marshal(body)
				must(e)
				req, e := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/repository-profiles", bytes.NewReader(data))
				must(e)
				req.Header.Set("Origin", cfg.Origin)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", "attach-"+name)
				resp, e := srv.Client().Do(req)
				must(e)
				var problem struct{ Code, Commit string }
				must(json.NewDecoder(resp.Body).Decode(&problem))
				resp.Body.Close()
				srv.Close()
				must(app.Close())
				if resp.StatusCode != status || problem.Code != code || problem.Commit != commit || !ready(dir) {
					t.Fatalf("activation reply: %d %s", resp.StatusCode, problem.Code)
				}
			}
			post(503, "outcome_unknown", "")
			git(src, "branch", "-m", "moved")
			defer git(src, "branch", "-m", "main")
			post(200, "", sha)
			got, err := connect()
			must(err)
			after, err := os.Stat(repo)
			must(err)
			if !os.SameFile(before, after) || got.(profile).Commit != sha || reg.publications != 1 || reg.writes != 0 || git(filepath.Join(dir, "work.git"), "rev-parse", "work") != sha {
				t.Fatal("replaced checkout, repeated registration or moved base")
			}
			card, err := tasks.Get(ctx, draft.Key)
			must(err)
			if card.Status != "pending" || card.Revision != draft.Revision || card.Generation != draft.Generation {
				t.Fatal("draft changed")
			}
			var runtime config.Config
			runtime.Worker.DataDir = base
			_, err = runtime.Project(root, name)
			must(err)
			if _, e := open().Connect(ctx, "other", "attach-"+name, body); !errors.Is(e, ts.ErrState) {
				t.Fatal("different actor got receipt", e)
			}
			body["timeoutSeconds"] = 200
			if _, e := connect(); !errors.Is(e, ts.ErrKeyReuse) {
				t.Fatal("reused key", e)
			}
			body["timeoutSeconds"] = 120
			must(os.Remove(filepath.Join(dir, "READY")))
			if _, e := connect(); !errors.Is(e, ts.ErrState) || ready(dir) {
				t.Fatal("damaged selector reactivated", e)
			}
		})
	}
}
