package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"forge.local/backend"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/tasksqlite"
)

// Recreate the original pending cards in a fresh authority, translating only
// the randomly assigned IDs. No worker, provider or original server is opened.
func TestEnrichmentRehearsal(t *testing.T) {
	source := os.Getenv("FS_TEST_TFC_SNAPSHOT")
	if source == "" {
		t.Skip("set FS_TEST_TFC_SNAPSHOT to the private first import")
	}
	ctx := t.Context()
	tmp := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte { b, e := os.ReadFile(filepath.Join(source, name)); must(e); return b }
	write := func(name string, data any) {
		b, e := json.Marshal(data)
		must(e)
		must(os.WriteFile(filepath.Join(tmp, name), b, 0600))
	}
	mapping := map[string][2]string{}
	must(json.Unmarshal(read("mapping.json"), &mapping))
	for n := range mapping {
		if _, err := strconv.ParseUint(n, 10, 64); err != nil {
			t.Fatal("bad source id")
		}
	}
	must(os.WriteFile(filepath.Join(tmp, "updated.json"), read("updated.json"), 0600))
	db, err := tasksqlite.Open(filepath.Join(tmp, "tasks.db"))
	must(err)
	defer db.Close()
	ids := map[string]string{}
	intent := func(s string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: s} }
	for len(ids) < len(mapping) {
		previous := len(ids)
		for n, m := range mapping {
			if ids[m[1]] != "" {
				continue
			}
			var old struct{ Fields ts.Fields }
			must(json.Unmarshal(read("task-"+n+".response"), &old))
			ready := true
			for i, id := range old.Fields.DependsOn {
				if ids[id] == "" {
					ready = false
					break
				}
				old.Fields.DependsOn[i] = ids[id]
			}
			if !ready {
				continue
			}
			_, err = db.RegisterProject(ctx, intent("p"+n), m[0], "")
			must(err)
			v, err := db.Create(ctx, intent("c"+n), m[0], old.Fields)
			must(err)
			ids[m[1]] = v.TaskID
		}
		if len(ids) == previous {
			t.Fatal("unresolved import graph")
		}
	}
	app, err := backend.New(backend.Config{Database: filepath.Join(tmp, "panel.db"), Origin: "http://127.0.0.1:5187", Authenticate: func(r *http.Request) string { return "operator" }, Allow: func(_ string, _ backend.Access) bool { return true }}, db, db)
	must(err)
	defer app.Close()
	srv := httptest.NewServer(app.Panel())
	defer srv.Close()
	port := strings.Split(srv.URL, ":")[2]
	for n, m := range mapping {
		m[1] = ids[m[1]]
		mapping[n] = m
		res, err := http.Get(srv.URL + "/api/v1/projects/" + m[0] + "/tasks/" + m[1])
		must(err)
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
		var old json.RawMessage
		must(json.NewDecoder(res.Body).Decode(&old))
		res.Body.Close()
		write("task-"+n+".response", old)
	}
	write("mapping.json", mapping)
	for _, expected := range []string{"enrich", "confirmed", "unchanged"} {
		args := []string{"-I", "-B", "../scripts/tfc-enrich.py", tmp, "--port", port}
		if expected != "enrich" {
			args = append(args, "--apply")
		}
		out, e := exec.CommandContext(ctx, "python3", args...).CombinedOutput()
		if e != nil || !strings.Contains(string(out), fmt.Sprintf("%q: %d", expected, len(mapping))) {
			t.Fatalf("enrichment failed at %s: %v", expected, e)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		t.Log(lines[len(lines)-1])
	}
	for _, m := range mapping {
		v, e := db.Get(ctx, ts.Key{ProjectID: m[0], TaskID: m[1]})
		must(e)
		if v.Status != "pending" || v.Generation != 0 || v.Workspace.Version != 1 || *v.Workspace.Details.Autonomous {
			t.Fatal("unexpected mutation")
		}
	}

	// A user edit after enrichment must survive even an explicit repeat.
	for _, m := range mapping {
		k := ts.Key{ProjectID: m[0], TaskID: m[1]}
		v, e := db.Get(ctx, k)
		must(e)
		v.Fields.Title = "Manual change"
		edited, e := db.Replace(ctx, intent("manual"), k, v.Revision, v.Fields)
		must(e)
		out, e := exec.CommandContext(ctx, "python3", "-I", "-B", "../scripts/tfc-enrich.py", tmp, "--port", port, "--apply").CombinedOutput()
		must(e)
		got, e := db.Get(ctx, k)
		must(e)
		if !strings.Contains(string(out), `"manual": 1`) || got.Revision != edited.Revision || got.Fields.Title != edited.Fields.Title {
			t.Fatal("manual edit lost")
		}
		break
	}
}
