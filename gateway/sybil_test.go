package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type hubTransport func(*http.Request) (*http.Response, error)

func (h hubTransport) RoundTrip(req *http.Request) (*http.Response, error) { return h(req) }

func TestSybilServing(t *testing.T) {
	ctx := t.Context()
	setRoutes(t, map[string]string{sybilBase: "direct"})
	if sybilServing(ctx) != nil {
		t.Fatal("borrowed /v1 permission")
	}
	client := &http.Client{Transport: hubTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != sybilCatalog || req.Header.Get("Authorization") != "" || req.Header.Get("x-api-key") != "" {
			t.Fatal("wrong public request")
		}
		body := `[{"id":"awake","serving":"live"},{"id":"extra","serving":"live"},{"id":"asleep","serving":"checkpointed"},{"id":"unknown"},{"id":"future","serving":"coming_soon"},{"id":"duplicate","serving":"live"},{"id":"duplicate","serving":"live"}]`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	models := map[string]ModelInfo{"awake": {}, "asleep": {}, "future": {}, "unknown": {}, "absent": {}, "duplicate": {}}
	applyServing(models, readServing(ctx, client))
	if len(models) != 6 || hasModel(models, "extra") || models["asleep"].detail() != "sybil_sleeping" || models["future"].detail() != "sybil_coming_soon" {
		t.Fatal(models)
	}
	db := filepath.Join(t.TempDir(), "library.db")
	l, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("UPSTREAM_BASE_URL", sybilBase)
	t.Setenv("UPSTREAM", "fixture")
	g := Gateway{ID: "pool", Format: Chat, BaseURL: sybilBase, KeyRef: "env:UPSTREAM", Name: "fixture", Enabled: true, Detail: "listed", Checked: time.Now()}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = l.reconcile(ctx, tx, g, models, nil, false, false, true); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, model := range []string{"asleep", "future", "unknown", "absent", "duplicate", "awake"} {
		id := g.target("", model).ID
		ids = append(ids, id)
		c, e := l.Select(ctx, "opencode", ids)
		if model != "awake" && e == nil || model == "awake" && (e != nil || c.Model != "awake") {
			t.Fatal(model, c, e)
		}
	}
	if _, err = l.ChangeRoute(ctx, "owner", "route", Route{ID: "writer", Harness: "opencode", Connections: ids, MaxCalls: 3, TimeoutSeconds: 30}, false); err != nil {
		t.Fatal(err)
	}
	if _, plan, e := l.ResolveRoute(ctx, "writer"); e != nil || len(plan) != 1 || plan[0].Model != "awake" {
		t.Fatal(plan, e)
	}
	if _, err = l.db.Exec("UPDATE fs_health SET observed=observed-65"); err != nil {
		t.Fatal(err)
	}
	var limit *Limit
	if _, _, err = l.ResolveRoute(ctx, "writer"); !errors.As(err, &limit) || limit.Reason != "sybil_not_live" || !limit.RetryAfter.IsZero() {
		t.Fatal("stale live admission")
	}
	// Exercise the real credential check without allowing a network request.
	// A malformed discovery target must not be mistaken for an egress denial.
	setRoutes(t, map[string]string{sybilCatalog: "direct"})
	if err := l.PrepareLaunch(ctx, "writer", nil); err != nil {
		t.Fatal(err)
	}
	var probe []byte
	if err := l.db.QueryRow("SELECT result FROM fs_health WHERE id=?", ids[0]).Scan(&probe); err != nil {
		t.Fatal(err)
	}
	var p Probe
	if err := json.Unmarshal(probe, &p); err != nil || p.Detail != "egress_denied" {
		t.Fatalf("expected valid catalog credentials before egress check, got %s", probe)
	}
	setRoutes(t, map[string]string{sybilBase: "direct"})
	// A new snapshot can admit a previously sleeping candidate before
	// ranking. A public entry cannot admit an unlisted private model.
	reads := 0
	err = l.prepareLaunch(ctx, "writer", nil, func(_ context.Context, source Gateway, _ string) (map[string]ModelInfo, string) {
		reads++
		if source.ID != g.ID || source.KeyRef != g.KeyRef || source.BaseURL != g.BaseURL {
			t.Fatal("wrong subscription")
		}
		updated := map[string]ModelInfo{"asleep": {}}
		applyServing(updated, map[string]string{"asleep": "sybil_live", "awake": "sybil_live"})
		return updated, ""
	})
	if err != nil || reads != 1 {
		t.Fatal(err, reads)
	}
	route, _, err := l.ResolveRoute(ctx, "writer")
	if err != nil {
		t.Fatal(err)
	}
	if plan, e := l.ListedPlan(ctx, route); e != nil || len(plan) != 1 || plan[0].Model != "asleep" {
		t.Fatal(plan, e)
	}
	if _, e := l.Select(ctx, "opencode", ids[len(ids)-1:]); e == nil {
		t.Fatal("missing private membership")
	}
	applyServing(models, nil)
	if models["awake"].detail() != "sybil_unknown" {
		t.Fatal("stale fallback")
	}
}

func TestSybilRejectionAndExpiry(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":{"message":"Free capacity is full. Try again later."}}`: "free_capacity_full",
		`{"error":"Daily model wake-ups limit exhausted"}`:                "wake_limit",
		`{"error":{"code":"wake_quota_exceeded"}}`:                        "wake_limit",
		`{"error":{"message":"Rate limit exceeded"}}`:                     "http_429",
		`{"other":"wake_limit"}`:                                          "http_429",
	} {
		if got := rejectionReason([]byte(body)); got != want {
			t.Fatal(body, got)
		}
	}
	ctx := t.Context()
	setRoutes(t, map[string]string{"https://fixture.invalid/v1": "direct"})
	path := filepath.Join(t.TempDir(), "cooldown.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c := egressConnection(t, "demo", "https://fixture.invalid/v1")
	c, err = l.Change(ctx, "owner", "add", c.ID, c.Fields, false)
	if err != nil {
		t.Fatal(err)
	}
	record := func(outcome string, code int, at time.Time) {
		o := Observation{Origin: "live", Model: c.Model, ConnectionID: c.ID, CallID: outcome, Outcome: outcome, HTTPStatus: code}
		if code == 429 {
			o.reason = "wake_limit"
		}
		o.complete(c, "75600")
		o.observed = at
		if e := l.RecordInference(ctx, "opencode", o); e != nil {
			t.Fatal(e)
		}
	}
	now := time.Now().UTC()
	record("success", 200, now.Add(-time.Hour))
	record("error", 429, now.Add(-30*time.Minute))
	l.Close()
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, err = l.Select(ctx, "opencode", []string{c.ID})
	var limit *Limit
	if !errors.As(err, &limit) || limit.Reason != "wake_limit" || !limit.RetryAfter.Equal(now.Add(20*time.Hour+30*time.Minute)) {
		t.Fatal(err)
	}
	rows, err := l.ModelMatrix(ctx)
	raw, _ := json.Marshal(rows)
	if err != nil || !strings.Contains(string(raw), "wake_limit") {
		t.Fatal(string(raw), err)
	}
	if _, err = l.db.Exec("UPDATE fs_inference SET delay=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Select(ctx, "opencode", []string{c.ID}); err != nil {
		t.Fatal(err)
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if ok, real, err := confirmed(ctx, tx, c, "opencode"); err != nil || !ok || !real {
		t.Fatal("lost prior protocol success", err)
	}
}
