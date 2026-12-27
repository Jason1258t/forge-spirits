package gateway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestSubscriptionRoutes(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	ctx := t.Context()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			io.WriteString(w, `{"data":[{"id":"small"},{"id":"large"},{"id":"silent"}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	defer s.Close()
	db := filepath.Join(t.TempDir(), "routes.db")
	l, e := Open(db)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { l.Close() }()
	in := GatewayInput{Name: "Test pool", Format: Chat, BaseURL: s.URL + "/v1", Enabled: true}
	for _, g := range []string{"one", "two"} {
		in.KeyRef = "env:" + g
		t.Setenv(g, "fixture-only")
		t.Setenv(g+"_BASE_URL", in.BaseURL)
		denied := errors.New("route permission denied")
		if _, e = l.ChangeGatewayAuthorized(ctx, "owner", g, g, 0, &in, false, func(id string) error {
			if id != map[string]string{"one": "test-pool", "two": "test-pool-2"}[g] {
				t.Fatal(id)
			}
			return denied
		}); !errors.Is(e, denied) {
			t.Fatal(e)
		}
		for range 2 {
			if _, e = l.ChangeGateway(ctx, "owner", g, g, 0, &in, false); e != nil {
				t.Fatal(e)
			}
			if g == "one" {
				l.Close()
				l, e = Open(db)
				if e != nil {
					t.Fatal(e)
				}
			}
		}
	}
	routes, e := l.Routes(ctx)
	if e != nil || len(routes) != 2 || routes[0].ID != "test-pool" || routes[1].ID != "test-pool-2" || routes[0].MinTier != "A" {
		t.Fatal(routes, e)
	}
	if _, _, e = l.ResolveRoute(ctx, "test-pool"); e == nil {
		t.Fatal("unrated launch")
	}
	all, e := l.List(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range all {
		tier := "S"
		if c.Model == "small" {
			tier = "C"
		}
		if c.Model == "large" && c.GatewayID == "one" {
			tier = "A"
		}
		if _, e = l.SetTier(ctx, "owner", "tier"+c.ID, c.ID, c.Revision, TierChange{Tier: tier}); e != nil {
			t.Fatal(e)
		}
		if c.Model != "silent" {
			if _, e = l.Diagnose(ctx, "owner", "test"+c.ID, c.ID, c.Revision); e != nil {
				t.Fatal(e)
			}
		}
	}
	cloud := Route{ID: "cloud", Gateways: []string{"one", "two"}, Connections: []string{}, MinTier: "A", Harness: "opencode", MaxCalls: 8, TimeoutSeconds: 900}
	for _, bad := range []Route{
		func() Route { r := cloud; r.Connections = []string{all[0].ID}; return r }(),
		func() Route { r := cloud; r.FallbackOnLimit = true; return r }(),
		func() Route { r := cloud; r.MinTier = ""; return r }(),
		func() Route { r := cloud; r.Gateways = []string{"one", "one"}; return r }(),
	} {
		if _, e = l.ChangeRoute(ctx, "owner", "bad", bad, false); !errors.Is(e, ErrRoute) {
			t.Fatal(bad, e)
		}
	}
	check := func(id, g, model string) {
		t.Helper()
		r, plan, e := l.ResolveRoute(ctx, id)
		if e != nil || len(plan) != 1 || plan[0].GatewayID != g || plan[0].Model != model {
			t.Fatal(id, plan, e)
		}
		plan, e = l.ListedPlan(ctx, r)
		if e != nil || len(plan) != 1 || plan[0].GatewayID != g || plan[0].Model != model {
			t.Fatal(id, plan, e)
		}
	}
	for _, tier := range []string{"A", "S", "C"} {
		cloud.MinTier = tier
		cloud, e = l.ChangeRoute(ctx, "owner", "cloud-"+tier, cloud, false)
		if e != nil {
			t.Fatal(e)
		}
		switch tier {
		case "A":
			check("cloud", "one", "large")
		case "S":
			check("cloud", "two", "large")
		case "C":
			check("cloud", "one", "small")
		}
	}
	check("test-pool-2", "two", "large")
	in.Enabled = false
	in.KeyRef = "env:one"
	if _, e = l.ChangeGateway(ctx, "owner", "off", "one", 1, &in, false); e != nil {
		t.Fatal(e)
	}
	check("cloud", "two", "small")
	if _, _, e = l.ResolveRoute(ctx, "test-pool"); e == nil {
		t.Fatal("disabled gateway used")
	}
	in.KeyRef = ""
	in.APIKey = "new-fixture"
	in.Enabled = true
	if _, e = l.ChangeGateway(ctx, "owner", "new", "one", 2, &in, false); e != nil {
		t.Fatal(e)
	}
	if _, _, e = l.ResolveRoute(ctx, "cloud"); !errors.Is(e, ErrChanged) {
		t.Fatal("credential switch", e)
	}
	if _, e = l.ChangeGateway(ctx, "owner", "del", "one", 3, nil, true); e != nil {
		t.Fatal(e)
	}
	if _, _, e = l.ResolveRoute(ctx, "test-pool"); !errors.Is(e, ErrRouteMissing) {
		t.Fatal("orphan route", e)
	}
	if _, e = l.ChangeRoute(ctx, "owner", "remove", routes[1], true); e != nil {
		t.Fatal(e)
	}
	if _, e = l.ChangeGateway(ctx, "owner", "sync", "two", 1, nil, false); e != nil {
		t.Fatal(e)
	}
	routes, e = l.Routes(ctx)
	if e != nil || len(routes) != 1 || routes[0].ID != "cloud" {
		t.Fatal(routes, e)
	}
}
