package backend

import (
	"encoding/json"
	"forge.local/backend/demo"
	"testing"
)

func TestProjectPreferences(t *testing.T) {
	cfg := baseConfig(t)
	tasks := demo.NewTasks()
	open := func() *Server { s, err := New(cfg, tasks, tasks); must(t, err); return s }
	s := open()
	p := panel(t, s)
	const path = "/project-preferences"
	data := object{"home": "site", "favorites": []string{"site"}, "order": []string{"site"}, "sort": "recent"}
	empty := object{"home": "", "favorites": []string{}, "order": []string{}, "sort": "manual"}
	if got := p.get("/projects", "ProjectPage"); got["preferenceRevision"] != "1" {
		t.Fatal(got)
	}
	code, _, err := p.call("guest", origin, "PUT", path, "key", `"1"`, data)
	must(t, err)
	if code != 403 {
		t.Fatal(code)
	}
	p.do("PUT", path, "missing", `"1"`, object{"home": "missing", "favorites": []string{}, "order": []string{}, "sort": "recent"}, 404, "")
	p.do("PUT", path, "key", `"1"`, data, 200, "ProjectPreferencesRevision")
	must(t, s.Close())
	s = open()
	defer s.Close()
	p = panel(t, s)
	read := func(actor string) (object, object) {
		code, b, e := p.call(actor, origin, "GET", "/projects", "", "", nil)
		must(t, e)
		if code != 200 {
			t.Fatal(code)
		}
		var o object
		must(t, json.Unmarshal(b, &o))
		return o, o["items"].([]any)[0].(object)
	}
	page, site := read("owner")
	if page["preferenceRevision"] != "2" || page["projectSort"] != "recent" || site["isDefault"] != true || site["favorite"] != true || site["position"] != float64(0) {
		t.Fatal(page)
	}
	other, item := read("observer")
	if other["preferenceRevision"] != "1" || item["favorite"] != nil || item["isDefault"] != nil {
		t.Fatal(other)
	}
	p.do("PUT", path, "stale", `"1"`, empty, 412, "")
	p.do("PUT", path, "key", `"1"`, empty, 409, "")
	p.do("PUT", "/projects/site/archive", "hide", `"1"`, object{"archived": true}, 200, "ArchiveState")
	p.do("PUT", path, "hidden", `"2"`, data, 412, "")
	p.do("PUT", "/projects/site/archive", "show", `"2"`, object{"archived": false}, 200, "ArchiveState")
	if _, site = read("owner"); site["isDefault"] != nil {
		t.Fatal(site)
	}
	p.do("PUT", path, "reset", `"2"`, empty, 200, "ProjectPreferencesRevision")
	if r := p.do("PUT", path, "key", `"1"`, data, 200, "ProjectPreferencesRevision"); r["revision"] != "2" {
		t.Fatal(r)
	}
	if page, site = read("owner"); page["preferenceRevision"] != "3" || site["favorite"] != nil {
		t.Fatal(page)
	}
}
