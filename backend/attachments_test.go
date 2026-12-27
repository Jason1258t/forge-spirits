package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"forge.local/blobhttp"
	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/taskpg"
	"forge.local/taskpg/pgtest"
	"forge.local/worker/localstore"
	"forge.local/worker/tasksqlite"
	"github.com/jackc/pgx/v5"
)

const capabilities = "/projects/site/task-capabilities"
const uploads = "/projects/site/task-uploads"

func TestTaskCapabilitiesMinimal(t *testing.T) {
	p := standalone(t)
	c := p.get(capabilities, "TaskCapabilities")
	if c["workspace"] != false || c["attachments"] != false || c["fullCreate"] != false {
		t.Fatal(c)
	}
	p.post(tasks+"/full", "unsupported", object{"version": 0, "fields": fields("full"), "details": ts.Details{}}, 501, "Problem")
	id := p.create("minimal")
	p.do("PUT", tasks+"/"+id+"/workspace", "not-supported", `"1"`, object{"version": 0, "cancel": true}, 501, "Problem")
	p.do("GET", "/projects/absent/task-capabilities", "", "", nil, 404, "Problem")
	if p.get(tasks+"/"+id, "Task")["status"] != "pending" {
		t.Fatal("unsupported write changed the task")
	}
}

// A real BlobStore over the private HTTP protocol, with no external bucket.
// Drop visibility after writing the first object to force recovery via Stat.
type bucketFixture struct {
	mu      sync.Mutex
	objects map[string][]byte
	gets    atomic.Int32
	posts   atomic.Int32
	offline atomic.Bool
}

func (b *bucketFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("apikey") != "sb_secret_fixture" || r.Header.Get("Authorization") != "" {
		w.WriteHeader(403)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	const path = "/storage/v1/object/"
	switch {
	case r.Method == "POST" && strings.HasPrefix(r.URL.Path, path+"private/site/") && r.Header.Get("x-upsert") == "false":
		b.posts.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, path)
		if _, found := b.objects[key]; found {
			w.WriteHeader(409)
			return
		}
		b.objects[key] = data
		if b.offline.Load() {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(201)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, path+"authenticated/private/site/"):
		b.gets.Add(1)
		if b.offline.Load() {
			w.WriteHeader(503)
			return
		}
		data, found := b.objects[strings.TrimPrefix(r.URL.Path, path+"authenticated/")]
		if !found {
			w.WriteHeader(404)
			return
		}
		w.Write(data)
	default:
		w.WriteHeader(403)
	}
}

func (p panelClient) upload(key, name, payload, hash string, want int) object {
	p.t.Helper()
	req, err := http.NewRequest("POST", p.url+uploads, strings.NewReader(payload))
	must(p.t, err)
	req.Header.Set("X-Test-Actor", "owner")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-Name", url.PathEscape(name))
	req.Header.Set("X-File-Purpose", "diagnostic")
	digest := sha256.Sum256([]byte(payload))
	if hash == "" {
		hash = hex.EncodeToString(digest[:])
	}
	req.Header.Set("X-File-SHA256", hash)
	req.Header.Set("Idempotency-Key", key)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	must(p.t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	must(p.t, err)
	if resp.StatusCode != want || bytes.Contains(b, []byte("sb_secret")) {
		p.t.Fatalf("upload: got %d want %d %s", resp.StatusCode, want, b)
	}
	var v object
	must(p.t, json.Unmarshal(b, &v))
	return v
}

type panelStore interface {
	ts.TaskService
	RegisterProject(context.Context, ts.Write, string, string) (ts.Project, error)
	Close() error
}

func workspaceFixture(t *testing.T, pg bool) panelStore {
	ctx := t.Context()
	if !pg {
		s, err := tasksqlite.Open(":memory:")
		must(t, err)
		return s
	}
	dsn := pgtest.Cluster(t)
	must(t, taskpg.Migrate(ctx, dsn))
	admin, err := pgx.Connect(ctx, dsn)
	must(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `
		CREATE ROLE editor LOGIN;
		GRANT USAGE ON SCHEMA forge_tasks TO editor;
		GRANT EXECUTE ON FUNCTION forge_tasks.read(text,jsonb),forge_tasks.write(text,text,text,jsonb) TO editor;
		INSERT INTO forge_tasks.bindings VALUES ('editor','site',NULL),('editor','elsewhere',NULL);
	`)
	must(t, err)
	s, err := taskpg.Open(ctx, dsn+" user=editor")
	must(t, err)
	return s
}

func TestWorkspaceHTTP(t *testing.T) {
	for _, name := range []string{"SQLite-local", "PostgreSQL-privateHTTP"} {
		t.Run(name, func(t *testing.T) {
			pg := name == "PostgreSQL-privateHTTP"
			store := workspaceFixture(t, pg)
			defer store.Close()
			for _, project := range []string{"site", "elsewhere"} {
				_, err := store.RegisterProject(t.Context(), ts.Write{ActorID: "owner", IdempotencyKey: "register-" + project}, project, "")
				must(t, err)
			}
			cfg := baseConfig(t)
			cfg.Allow = func(actor string, a Access) bool {
				return actor == "owner" || actor == "observer" && a.Operation != "downloadTaskAttachment" ||
					actor == "writer" && a.Operation == "replaceTaskFields"
			}
			cfg.Blobs = localstore.Blobs{Directory: t.TempDir()}
			bucket := &bucketFixture{objects: map[string][]byte{}}
			if pg {
				srv := httptest.NewServer(http.HandlerFunc(bucket.serve))
				defer srv.Close()
				var err error
				cfg.Blobs, err = blobhttp.New(srv.URL, "private", "sb_secret_fixture")
				must(t, err)
			}
			s, err := attachmentServer(t, cfg, store, store, "artifacts")
			must(t, err)
			p := panel(t, s)
			c := p.get(capabilities, "TaskCapabilities")
			if c["workspace"] != true || c["attachments"] != true || c["fullCreate"] != true {
				t.Fatal(c)
			}
			const data = "stand warmup: wait for ready beacon\n"
			const filename = "Лог запуска.txt"
			p.upload("bad", "../test", data, "", 400)
			p.upload("bad", filename, data, strings.Repeat("0", 64), 400)
			if pg {
				bucket.offline.Store(true)
				if p.upload("stage", filename, data, "", 503)["code"] != "outcome_unknown" {
					t.Fatal("expected uncertain write")
				}
				bucket.offline.Store(false)
			}
			must(t, s.Close())
			s, err = attachmentServer(t, cfg, store, store, "artifacts")
			must(t, err)
			defer s.Close()
			p = panel(t, s)
			a := p.upload("stage", filename, data, "", 200)
			if a["name"] != filename || a["mediaType"] != "text/plain" || p.upload("stage", filename, data, "", 200)["id"] != a["id"] || pg && bucket.posts.Load() != 1 {
				t.Fatal("upload did not reconcile", a, bucket.posts.Load())
			}
			p.upload("stage", "changed.txt", data, "", 409)
			draft := p.create("unused")
			p.do("DELETE", tasks+"/"+draft, "drop", `"1"`, nil, 204, "")
			taskID := p.create("working")
			base := tasks + "/" + taskID
			start, ok := p.get(base, "Task")["workspace"].(object)
			if !ok || start["version"] != float64(0) || start["author"] != "owner" || start["number"] == "" || p.create("working") != taskID {
				t.Fatal("incomplete or duplicated workspace creation", start)
			}
			edit := base + "/workspace"
			get := base + "/attachments/" + field(a, "id") + "/content"
			p.do("GET", get, "", "", nil, 404, "Problem")
			bad := object{"version": 0, "attachment": a}
			a["name"] = "changed.txt"
			p.do("PUT", edit, "tamper", `"1"`, bad, 403, "Problem")
			a["name"] = filename
			status, _, err := p.call("observer", origin, "PUT", edit, "other", `"1"`, bad)
			must(t, err)
			if status != 403 {
				t.Fatal("other actor attached staged file", status)
			}
			other := p.post("/projects/elsewhere/tasks", "else", fields("other"), 201, "Task")
			p.do("PUT", "/projects/elsewhere/tasks/"+field(other, "taskId")+"/workspace", "other-project", `"1"`, bad, 403, "Problem")
			details := ts.Details{Priority: 2, Kind: "fix", PlanID: "plan", Documents: []ts.Document{
				{ID: "plan", Kind: "plan", Title: "Check", Body: "wait for boot", Stages: []string{"start", "verify"}},
				{ID: "doc", Kind: "document", Title: "Manual", Body: "Minecraft stand"},
			}, Checklist: []ts.Item{{ID: "first", Text: "check log"}}, Feature: &ts.Feature{ID: "stand", Title: "Stand", Branch: "work", Policy: "together", Position: 1, Size: 2}}
			changed := object{"version": 0, "attachment": a, "details": details, "fields": fields("Ready probe"), "note": object{
				"kind": "observation", "text": "stand starts slowly", "attachmentId": a["id"], "orderId": "stand-test", "documentId": "plan",
			}}
			for i := 0; i < 2; i++ {
				out := p.do("PUT", edit, "amend", `"1"`, changed, 200, "Task")
				if out["revision"] != "2" || out["status"] != "pending" || out["fields"].(object)["title"] != "Ready probe" || out["workspace"].(object)["version"] != float64(1) {
					t.Fatal(out)
				}
			}
			// A full-completion edge between two members of a deferred feature
			// would block the shared deployment. Surface the exact milestones.
			second := p.create("second")
			step := *details.Feature
			step.Position = 2
			cycle := p.do("PUT", tasks+"/"+second+"/workspace", "cycle", `"1"`,
				object{"version": 0, "details": ts.Details{Feature: &step}, "fields": fields("step", taskID)}, 422, "Problem")
			if msg := field(cycle, "message"); !strings.HasPrefix(msg, "Цикл ожидания ") || !strings.Contains(msg, "завершение "+taskID) || !strings.Contains(msg, second) {
				t.Fatal(cycle)
			}
			p.do("PUT", edit, "stale", `"2"`, changed, 412, "Problem")
			p.do("PUT", edit, "fake", `"2"`, object{"version": 1, "implementation": object{"commit": "abc"}}, 400, "Problem")
			p.do("PUT", edit, "fake-note", `"2"`, object{"version": 1, "note": object{"kind": "confirmed", "text": "spoof"}}, 400, "Problem")
			status, _, err = p.call("observer", origin, "GET", get, "", "", nil)
			must(t, err)
			if status != 403 {
				t.Fatal("forbidden download", status)
			}
			status, raw, err := p.call("owner", origin, "GET", get, "", "", nil)
			must(t, err)
			if status != 200 || string(raw) != data {
				t.Fatal(status, string(raw))
			}
			if pg {
				bucket.offline.Store(true)
				p.do("GET", get, "", "", nil, 503, "Problem")
				bucket.offline.Store(false)
			}
			details.Documents[0].Body = "wait for ready beacon"
			details.Checklist[0].Checked = true
			p.do("PUT", edit, "update", `"2"`, object{"version": 1, "details": details}, 200, "Task")
			p.do("PUT", edit, "evidence", `"3"`, object{"version": 2, "detach": a["id"]}, 409, "Problem")
			cursor := field(p.get(tasks, "TaskPage"), "cursor")
			p.do("PUT", edit, "note", `"3"`, object{"version": 2, "note": object{"kind": "decision", "text": "Use ready beacon", "orderId": "stand-test"}}, 200, "Task")
			conn := p.subscribe("owner", object{"projectId": "site"}, cursor)
			readFrame(t, conn, "server", "ready")
			event := readFrame(t, conn, "server", "task.changed")
			if event["taskId"] != taskID || event["revision"] != "3" || event["cursor"] == cursor {
				t.Fatal("journal update was lost on reconnect", event)
			}
			conn.CloseNow()
			got := p.get(base, "Task")
			ws := got["workspace"].(object)
			if got["revision"] != "3" || len(ws["marks"].([]any)) != 2 || len(ws["history"].([]any)) != 3 || len(ws["journal"].([]any)) != 3 {
				t.Fatal(got)
			}
			for _, row := range p.get(tasks, "TaskPage")["items"].([]any) {
				summary, _ := row.(object)["workspace"].(object)
				if summary["journal"] != nil || summary["history"] != nil || summary["marks"] != nil {
					t.Fatal("history leaked to list")
				}
			}
			status, raw, err = p.call("writer", origin, "PUT", base, "legacy", `"3"`, fields("New title"))
			must(t, err)
			if status != 200 || bytes.Contains(raw, []byte("workspace")) || bytes.Contains(raw, []byte("Use ready beacon")) {
				t.Fatalf("legacy write-only role: %d %s", status, raw)
			}
			if !bytes.Contains(encode(p.get(base, "Task")), []byte("Use ready beacon")) {
				t.Fatal("legacy edit lost journal")
			}
			t.Log("verified task", taskID, "attachment", a["sha256"], "receiver POSTs", bucket.posts.Load())
			checkAtomicTask(t, p, s, bucket)
		})
	}
}

func TestUploadLimits(t *testing.T) {
	store := workspaceFixture(t, false)
	defer store.Close()
	_, err := store.RegisterProject(t.Context(), ts.Write{ActorID: "owner", IdempotencyKey: "register"}, "site", "")
	must(t, err)
	cfg := baseConfig(t)
	cfg.Blobs = localstore.Blobs{Directory: t.TempDir()}
	s, err := attachmentServer(t, cfg, store, store, "artifacts")
	must(t, err)
	defer s.Close()
	p := panel(t, s)
	a := p.upload("incoming", "test.html", "<script>alert(1)</script>", "", 200)
	if a["mediaType"] != "application/octet-stream" {
		t.Fatal("active media in preview")
	}
	path := tasks + "/" + p.create("limits")
	file := path + "/attachments/" + field(a, "id") + "/content"
	edit := path + "/workspace"
	p.do("PUT", edit, "add", `"1"`, object{"version": 0, "attachment": a}, 200, "Task")
	p.do("PUT", edit, "remove", `"1"`, object{"version": 1, "detach": a["id"]}, 200, "Task")
	p.do("GET", file, "", "", nil, 404, "Problem")
	_, err = s.db.Exec("UPDATE attachment_uploads SET size=?", 128<<20)
	must(t, err)
	p.upload("extra", "extra.txt", "test", "", 413)
	_, err = s.db.Exec("UPDATE attachment_uploads SET started=?", time.Now().Add(-25*time.Hour).Unix())
	must(t, err)
	p.do("PUT", edit, "expired", `"1"`, object{"version": 2, "attachment": a}, 410, "Problem")
	p.upload("extra", "extra.txt", "test", "", 200)
}

func checkAtomicTask(t *testing.T, p panelClient, server *Server, bucket *bucketFixture) {
	t.Helper()
	const path = tasks + "/full"
	locked := false
	details := ts.Details{Autonomous: &locked, PlanID: "plan", Documents: []ts.Document{{ID: "plan", Kind: "plan", Title: "Review", Body: "Inspect startup logs"}}}
	before := p.get(tasks, "TaskPage")
	a := p.upload("file-a", "a.log", "alpha", "", 200)
	b := p.upload("file-b", "b.log", "beta", "", 200)
	body := object{"version": 0, "fields": fields("Full"), "details": details, "attachments": []object{a, b}}
	b["purpose"] = "input"
	p.post(path, "bad-auth", body, 403, "Problem")
	b["purpose"] = "diagnostic"
	body["fields"] = fields("Full", "missing")
	p.post(path, "bad-graph", body, 422, "Problem")
	if p.get(tasks, "TaskPage")["cursor"] != before["cursor"] {
		t.Fatal("invalid batch published a partial task or change event")
	}
	body["fields"] = fields("Full")
	v := p.post(path, "atomic", body, 201, "Task")
	created := encode(v)
	id := field(v, "taskId")
	ws := v["workspace"].(object)
	if v["revision"] != "1" || v["status"] != "pending" || ws["version"] != float64(1) ||
		len(ws["attachments"].([]any)) != 2 || ws["details"].(object)["autonomous"] != false ||
		ws["details"].(object)["planId"] != "plan" || len(ws["journal"].([]any)) != 1 {
		t.Fatal("not fully initialized", v)
	}
	first := p.get(tasks, "TaskPage")
	if id == "" || len(first["items"].([]any)) != len(before["items"].([]any))+1 ||
		field(p.post(path, "atomic", body, 201, "Task"), "taskId") != id || p.get(tasks, "TaskPage")["cursor"] != first["cursor"] {
		t.Fatal("creation replay changed the catalog")
	}
	conn := p.subscribe("owner", object{"projectId": "site"}, field(before, "cursor"))
	readFrame(t, conn, "server", "ready")
	event := readFrame(t, conn, "server", "task.changed")
	conn.CloseNow()
	if event["taskId"] != id || event["cursor"] != first["cursor"] || event["revision"] != "1" {
		t.Fatal("creation was not a single visible change", event)
	}
	c := p.upload("file-c", "c.log", "gamma", "", 200)
	base := tasks + "/" + id
	edit := object{"version": 1, "fields": fields("Update"), "detachIds": []any{a["id"], b["id"]}, "attachments": []object{c}}
	c["name"] = "tampered"
	p.do("PUT", base+"/workspace", "bad-file", `"1"`, edit, 403, "Problem")
	if p.get(tasks, "TaskPage")["cursor"] != first["cursor"] {
		t.Fatal("rejected update detached original files")
	}
	c["name"] = "c.log"
	for range 2 {
		v = p.do("PUT", base+"/workspace", "update-all", `"1"`, edit, 200, "Task")
		ws = v["workspace"].(object)
		files := ws["attachments"].([]any)
		if len(files) != 1 || files[0].(object)["id"] != c["id"] || ws["version"] != float64(2) || v["revision"] != "2" {
			t.Fatal("incomplete or duplicated batch update", v)
		}
	}
	if queued := p.post(base+"/queue", "check-locked", object{"expectedRevision": "2"}, 200, "Task"); queued["status"] != "blocked" {
		t.Fatal("admission constraint lost", queued)
	}
	// The catalog has advanced and the original attachments are detached.
	// Only the original task receipts can reproduce these two responses.
	cursor := p.get(tasks, "TaskPage")["cursor"]
	gets, posts := bucket.gets.Load(), bucket.posts.Load()
	replay := func() {
		t.Helper()
		if !bytes.Equal(created, encode(p.post(path, "atomic", body, 201, "Task"))) ||
			!bytes.Equal(encode(v), encode(p.do("PUT", base+"/workspace", "update-all", `"1"`, edit, 200, "Task"))) {
			t.Fatal("replay did not return the original task receipts")
		}
		body["fields"] = fields("Changed")
		p.post(path, "atomic", body, 409, "Problem")
		body["fields"] = fields("Full")
		p.do("PUT", base+"/workspace", "update-all", `"2"`, edit, 409, "Problem")
		if p.get(tasks, "TaskPage")["cursor"] != cursor || bucket.gets.Load() != gets || bucket.posts.Load() != posts {
			t.Fatal("receipt replay changed tasks or contacted the object store")
		}
	}
	bucket.offline.Store(true)
	replay()
	bucket.offline.Store(false)
	_, err := server.db.Exec("UPDATE attachment_uploads SET started=?", time.Now().Add(-25*time.Hour).Unix())
	must(t, err)
	replay()
	p.post(path, "expired-create", body, 410, "Problem")
	p.do("PUT", base+"/workspace", "expired-update", `"1"`, edit, 410, "Problem")
	if posts > 0 {
		bucket.mu.Lock()
		delete(bucket.objects, "private/site/"+field(a, "id"))
		bucket.mu.Unlock()
		if p.upload("file-a", "a.log", "alpha", "", 503)["code"] != "outcome_unknown" || bucket.posts.Load() != posts || bucket.gets.Load() == gets {
			t.Fatal("missing object during reconciliation must not trigger another POST")
		}
	}
}

func TestFullTaskPermissions(t *testing.T) {
	store := workspaceFixture(t, false)
	defer store.Close()
	_, err := store.RegisterProject(t.Context(), ts.Write{ActorID: "owner", IdempotencyKey: "register"}, "site", "")
	must(t, err)
	cfg := baseConfig(t)
	cfg.Blobs = localstore.Blobs{Directory: t.TempDir()}
	var restricted atomic.Value
	restricted.Store("")
	cfg.Allow = func(actor string, a Access) bool {
		if actor != "owner" {
			return false
		}
		return restricted.Load().(string) != a.Operation && (a.Artifact == "" || restricted.Load().(string) != a.Artifact)
	}
	s, err := attachmentServer(t, cfg, store, store, "artifacts")
	must(t, err)
	defer s.Close()
	p := panel(t, s)
	a := p.upload("a", "first.log", "first", "", 200)
	b := p.upload("b", "second.log", "second", "", 200)
	body := object{"version": 0, "fields": fields("Full"), "details": ts.Details{}, "attachments": []object{a, b}}
	for _, block := range []string{"createTask", "createFullTask", "uploadTaskAttachment", field(b, "id")} {
		restricted.Store(block)
		p.post(tasks+"/full", "atomic", body, 403, "Problem")
	}
	if len(p.get(tasks, "TaskPage")["items"].([]any)) != 0 {
		t.Fatal("denied batch created a task")
	}
	restricted.Store("")
	v := p.post(tasks+"/full", "atomic", body, 201, "Task")
	for _, block := range []string{"createTask", "createFullTask", "uploadTaskAttachment", "listTasks", field(b, "id")} {
		restricted.Store(block)
		p.post(tasks+"/full", "atomic", body, 403, "Problem")
	}
	path := tasks + "/" + field(v, "taskId")
	p.do("PUT", path+"/workspace", "detach", `"1"`, object{"version": 1, "detachIds": []any{a["id"], b["id"]}}, 403, "Problem")
	if len(p.get(path, "Task")["workspace"].(object)["attachments"].([]any)) != 2 {
		t.Fatal("denied batch removed a file")
	}
}

func TestAttachmentAuthority(t *testing.T) {
	store, other := workspaceFixture(t, false), workspaceFixture(t, false)
	defer store.Close()
	defer other.Close()
	for _, db := range []panelStore{store, other} {
		_, err := db.RegisterProject(t.Context(), ts.Write{ActorID: "owner", IdempotencyKey: "register"}, "site", "")
		must(t, err)
	}
	cfg := baseConfig(t)
	cfg.Blobs = localstore.Blobs{Directory: t.TempDir()}
	s, err := attachmentServer(t, cfg, store, store, "artifacts")
	must(t, err)
	p := panel(t, s)
	a := p.upload("file", "first.log", "first", "", 200)
	body := object{"version": 0, "fields": fields("Full"), "details": ts.Details{}, "attachments": []object{a}}
	created := p.post(tasks+"/full", "save", body, 201, "Task")
	must(t, s.Close())

	// The editor has the original receipt, but the catalog now points at another dataset.
	s, err = attachmentServer(t, cfg, other, store, "artifacts")
	must(t, err)
	p = panel(t, s)
	p.upload("file", "first.log", "first", "", 503)
	p.upload("new", "new.log", "new", "", 503)
	p.post(tasks+"/full", "save", body, 503, "Problem")
	p.post(tasks+"/full", "save-new", body, 503, "Problem")
	must(t, s.Close())

	cfg.Blobs = nil
	s, err = attachmentServer(t, cfg, store, store, "artifacts")
	must(t, err)
	defer s.Close()
	p = panel(t, s)
	if !bytes.Equal(encode(created), encode(p.post(tasks+"/full", "save", body, 201, "Task"))) {
		t.Fatal("lost original receipt after restart without BlobStore")
	}
	p.post(tasks+"/full", "save-new", body, 501, "Problem")
}

// Simulate the confirmed gRPC state of one enrolled worker. The browser
// suite exercises the same command with the actual daemon and mTLS.
func attachmentServer(t *testing.T, cfg Config, catalog, editor panelStore, source string) (*Server, error) {
	t.Helper()
	authority, err := catalog.AuthorityID(t.Context())
	if err != nil {
		return nil, err
	}
	if cfg.Blobs == nil && cfg.AttachmentStores == nil {
		return New(cfg, catalog, editor)
	}
	cfg.AttachmentWorker = "home"
	cfg.Workers = map[string]Enrollment{"home": {Name: "home", AuthorityID: authority, CertificateSHA256: [32]byte{1}, Capabilities: []string{"configureAttachments"}}}
	if cfg.AttachmentStores == nil {
		cfg.AttachmentStores = map[string]st.BlobStore{"artifacts": cfg.Blobs}
	}
	s, err := New(cfg, catalog, editor)
	if err != nil {
		return nil, err
	}
	err = s.update("home", func(_ *sql.Tx, w *worker) error {
		w.ID, w.Authority, w.Control = "home", authority, true
		w.Capabilities = []string{"configureAttachments"}
		w.AttachmentSource = source
		w.AttachmentRevision++
		return nil
	})
	return s, err
}

func TestAttachmentSourcesSurviveRetargetAndLostReply(t *testing.T) {
	store := workspaceFixture(t, false)
	defer store.Close()
	_, err := store.RegisterProject(t.Context(), ts.Write{ActorID: "owner", IdempotencyKey: "register"}, "site", "")
	must(t, err)
	cfg := baseConfig(t)
	cfg.Blobs = localstore.Blobs{Directory: t.TempDir()}
	bucket := &bucketFixture{objects: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(bucket.serve))
	defer srv.Close()
	cloud, err := blobhttp.New(srv.URL, "private", "sb_secret_fixture")
	must(t, err)
	cfg.AttachmentStores = map[string]st.BlobStore{"artifacts": cloud, "local": cfg.Blobs}
	var s *Server
	reopen := func(target string) panelClient {
		if s != nil {
			must(t, s.Close())
		}

		s, err = attachmentServer(t, cfg, store, store, target)
		must(t, err)
		return panel(t, s)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	p := reopen("off")
	if p.get(capabilities, "TaskCapabilities")["attachments"] != false || p.upload("pending", "test.txt", "pending", "", 409)["code"] != "attachments_disabled" {
		t.Fatal("disabled module allowed upload")
	}
	p = reopen("local")
	old := p.upload("old", "old.txt", "before", "", 200)
	p = reopen("artifacts")
	bucket.offline.Store(true)
	p.upload("pending", "test.txt", "pending", "", 503)
	bucket.offline.Store(false)
	p = reopen("local")
	recovered := p.upload("pending", "test.txt", "pending", "", 200)
	recent := p.upload("recent", "next.txt", "after", "", 200)
	if !strings.HasPrefix(field(recovered, "id"), "upload.artifacts.") || !strings.HasPrefix(field(recent, "id"), "upload.local.") || bucket.posts.Load() != 1 {
		t.Fatal("wrong recovery target or duplicate POST")
	}
	card := p.post(tasks+"/full", "mix", object{"version": 0, "fields": fields("mix"), "details": ts.Details{}, "attachments": []object{old, recovered, recent}}, 201, "Task")
	path := func(a object) string {
		return tasks + "/" + field(card, "taskId") + "/attachments/" + field(a, "id") + "/content"
	}
	read := func(a object, want string) {
		t.Helper()
		code, raw, e := p.call("owner", origin, "GET", path(a), "", "", nil)
		must(t, e)
		if code != 200 || string(raw) != want {
			t.Fatal(code, string(raw))
		}
	}
	read(old, "before")
	read(recovered, "pending")
	read(recent, "after")
	p = reopen("off")
	p.do("GET", path(recovered), "", "", nil, 409, "Problem")
	p.do("PUT", tasks+"/"+field(card, "taskId")+"/workspace", "detach", `"1"`, object{"version": 1, "detach": recent["id"]}, 409, "Problem")
	p = reopen("local")
	read(recovered, "pending")
	// Even an identical copy in the legacy store cannot mask a missing source.
	o, e := cloud.Stat(t.Context(), "site", field(recovered, "id"))
	must(t, e)
	must(t, cfg.Blobs.PutIfAbsent(t.Context(), o, strings.NewReader("pending")))
	delete(cfg.AttachmentStores, "artifacts")
	p = reopen("local")
	p.do("GET", path(recovered), "", "", nil, 503, "Problem")
	p.upload("pending", "test.txt", "pending", "", 503)
	read(old, "before")
	read(recent, "after")
	if bucket.posts.Load() != 1 {
		t.Fatal("replayed upload")
	}
}
