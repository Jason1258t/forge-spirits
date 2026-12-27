package backend

import (
	"forge.local/backend/demo"
	"testing"
)

func TestPanelArchive(t *testing.T) {
	cfg := baseConfig(t)
	tasks := demo.NewTasks()
	open := func() *Server {
		s, err := New(cfg, tasks, tasks)
		must(t, err)
		return s
	}
	s := open()
	p := panel(t, s)
	const path = "/projects/site/archive"
	hide := object{"archived": true}
	show := object{"archived": false}
	code, _, err := p.call("guest", origin, "PUT", path, "hide", `"1"`, hide)
	must(t, err)
	if code != 403 {
		t.Fatalf("guest got %d", code)
	}
	p.do("PUT", "/projects/missing/archive", "hide", `"1"`, hide, 404, "")
	p.do("PUT", path, "hide", `"1"`, object{}, 400, "")
	p.do("PUT", path, "hide", `"1"`, hide, 200, "ArchiveState")
	must(t, s.Close())
	s = open()
	defer s.Close()
	p = panel(t, s)
	check := func(hidden bool, rev string) {
		t.Helper()
		a := p.get("/projects", "ProjectPage")["items"].([]any)[0].(map[string]any)["archive"].(map[string]any)
		if a["archived"] != hidden || a["revision"] != rev {
			t.Fatal(a)
		}
	}
	check(true, "2")
	p.get("/projects/site/tasks", "TaskPage")
	p.do("PUT", path, "hide", `"1"`, show, 409, "")
	p.do("PUT", path, "restore", `"1"`, show, 412, "")
	p.do("PUT", path, "restore", `"2"`, show, 200, "ArchiveState")
	replay := p.do("PUT", path, "hide", `"1"`, hide, 200, "ArchiveState")
	if replay["archived"] != true || replay["revision"] != "2" {
		t.Fatal(replay)
	}
	check(false, "3")
}
