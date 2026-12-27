package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOperatorTiers(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	ctx := t.Context()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			io.WriteString(w, `{"data":[{"id":"lead"},{"id":"small"},{"id":"other"},{"id":"special"},{"id":"missing"}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	defer s.Close()
	l, e := Open(filepath.Join(t.TempDir(), "tiers.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	var lead, small, other Connection
	for _, g := range []string{"one", "two"} {
		t.Setenv(g, "test-key")
		t.Setenv(g+"_BASE_URL", s.URL+"/v1")
		in := GatewayInput{BaseURL: s.URL + "/v1", Name: g, Format: Chat, KeyRef: "env:" + g, Enabled: true}
		if r, e := l.ChangeGateway(ctx, "owner", g, g, 0, &in, false); e != nil || r.Detail != "listed" {
			t.Fatal(e, r)
		}
	}
	all, e := l.List(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range all {
		tier := map[string]string{"lead": "A", "small": "C", "other": "S", "special": "specialist", "missing": "S"}[c.Model]
		if c.Model == "other" && c.GatewayID == "one" {
			continue
		}
		if c.Model != "missing" {
			if d, e := l.Diagnose(ctx, "op", "call"+c.ID, c.ID, c.Revision); e != nil || d.Status != "success" {
				t.Fatal(d, e)
			}
		}
		for range 2 {
			updated, e := l.SetTier(ctx, "op", c.ID, c.ID, 1, TierChange{Tier: tier})
			if e != nil || updated.Tier != tier || updated.TierRevision != 1 || updated.Revision != 1 {
				t.Fatal(updated, e)
			}
			if c.GatewayID == "one" && c.Model == "lead" {
				lead = updated
			}
			if c.GatewayID == "one" && c.Model == "small" {
				small = updated
			}
			if c.GatewayID == "two" && c.Model == "other" {
				other = updated
			}
		}
	}
	if _, e = l.SetTier(ctx, "op", "stale", lead.ID, 1, TierChange{Tier: "B"}); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if _, e = l.SetTier(ctx, "op", lead.ID, lead.ID, 1, TierChange{Tier: "B"}); !errors.Is(e, ErrReuse) {
		t.Fatal(e)
	}
	if _, e = l.SetTier(ctx, "op", "bad", lead.ID, 1, TierChange{Tier: "D", TierRevision: 1}); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	if _, e = l.ChangeGateway(ctx, "owner", "sync", "one", 1, nil, false); e != nil {
		t.Fatal(e)
	}
	r := Route{ID: "actor", Harness: "opencode", Connections: []string{lead.ID, small.ID}, MaxCalls: 6, TimeoutSeconds: 60, Delegate: true}
	if _, e = l.ChangeRoute(ctx, "op", "route-bad", r, false); !errors.Is(e, ErrRoute) {
		t.Fatal("weak backup", e)
	}
	r.Connections = r.Connections[:1]
	r, e = l.ChangeRoute(ctx, "op", "route", r, false)
	if e != nil {
		t.Fatal(e)
	}
	steps, e := l.Steps(ctx, r, lead)
	if e != nil || len(steps) != 3 || steps["S"].ID != "" || steps["A"].ID != lead.ID || steps["B"].ID != lead.ID || steps["C"].ID != small.ID {
		t.Fatal(steps, e)
	}
	for _, bad := range []StepPlan{{"S": small}, {"C": other}, {"S": lead}} {
		if relay, e := StartStepRelay(ctx, []Connection{lead}, bad, 3, nil, nil); e == nil {
			relay.Close()
			t.Fatal("invalid binding accepted")
		}
	}
	if _, e = l.SetTier(ctx, "op", "downgrade", lead.ID, 1, TierChange{Tier: "B", TierRevision: 1}); e != nil {
		t.Fatal(e)
	}
	if _, _, e = l.ResolveRoute(ctx, r.ID); !errors.Is(e, ErrChanged) {
		t.Fatal("stale advisor accepted", e)
	}
	if _, e = l.Steps(ctx, r, lead); !errors.Is(e, ErrChanged) {
		t.Fatal("stale lead accepted", e)
	}
}

func TestStepRelayBudgetAndOverride(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		json.NewDecoder(r.Body).Decode(&in)
		if want := []string{"lead", "child", "lead"}[calls.Add(1)-1]; in.Model != want {
			t.Errorf("want %s got %s", want, in.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	defer mock.Close()
	t.Setenv("K", "fixture")
	t.Setenv("K_BASE_URL", mock.URL+"/v1")
	lead := Connection{ID: "a", GatewayID: "one", Tier: "A", Fields: Fields{Name: "lead", Model: "lead", Format: Chat, BaseURL: mock.URL + "/v1", KeyRef: "env:K", Enabled: true}}
	child := lead
	child.ID = "b"
	child.Model = "child"
	child.Tier = "B"
	r, e := StartStepRelay(context.Background(), []Connection{lead}, StepPlan{"B": child}, 3, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	for _, tc := range []struct {
		profile, model string
		http           int
	}{
		{"forge-tier-s", "forge-tier-b", 403}, {"forge-tier-b", "lead", 403}, {"forge-advisor", "child", 400},
		{"forge-advisor", "lead", 200}, {"forge-tier-b", "forge-tier-b", 200}, {"forge-advisor", "lead", 200}, {"forge-tier-b", "forge-tier-b", 429},
	} {
		body := fmt.Sprintf(`{"model":"%s","messages":[{"role":"system","content":"Forge Spirits / %s\nfixture"}]}`, tc.model, tc.profile)
		req, _ := http.NewRequest("POST", r.BaseURL+"/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+r.Token)
		req.Header.Set("Content-Type", "application/json")
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.http {
			t.Fatalf("%v got %d", tc, res.StatusCode)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
