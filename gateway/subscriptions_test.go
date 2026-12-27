package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubscriptionMigrationAndStatistics(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("wrong request")
		}
		reads.Add(1)
		io.WriteString(w, `{"data":[{"id":"shared"},{"id":"new-model"}]}`)
	}))
	defer server.Close()
	base := server.URL + "/v1"
	t.Setenv("EXISTING", "fixture-secret")
	t.Setenv("EXISTING_BASE_URL", base)
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "library.db")
	l, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	old, err := l.Change(ctx, "cli", "add", "pinned", Fields{Name: "Old", BaseURL: base, KeyRef: "env:EXISTING", Format: Chat, Model: "shared", Enabled: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	route, err := l.ChangeRoute(ctx, "cli", "save", Route{ID: "operator", Connections: []string{old.ID}, Harness: "opencode", MaxCalls: 1, TimeoutSeconds: 20}, false)
	if err != nil {
		t.Fatal(err)
	}
	in := GatewayInput{Name: "First", Format: Chat, BaseURL: base, KeyRef: old.KeyRef, Enabled: true, Adopt: map[string]int64{old.ID: 1}}
	first, err := l.ChangeGateway(ctx, "owner", "one", "first", 0, &in, false)
	if err != nil || first.Gateway == nil || first.Gateway.Count != 2 {
		t.Fatal(first, err)
	}
	in.APIKey, in.KeyRef, in.Adopt, in.Name = "fixture-secret", "", nil, "Second"
	second, err := l.ChangeGateway(ctx, "owner", "two", "second", 0, &in, false)
	if err != nil || second.Gateway == nil {
		t.Fatal(second, err)
	}
	_, plan, err := l.ResolveRoute(ctx, route.ID)
	if err != nil || len(plan) != 1 || plan[0].ID != old.ID || plan[0].Revision != old.Revision {
		t.Fatal(plan, err)
	}
	other := second.Gateway.target(l.keyDir, old.Model)
	mixed := route
	mixed.Connections = []string{old.ID, other.ID}
	for _, reserve := range []bool{false, true} {
		mixed.FallbackOnLimit = reserve
		if _, err := l.ChangeRoute(ctx, "cli", "mixed", mixed, false); !errors.Is(err, ErrRoute) {
			t.Fatal("mixed subscriptions accepted", err)
		}
	}
	if _, err := l.Select(ctx, mixed.Harness, mixed.Connections); !errors.Is(err, ErrRoute) {
		t.Fatal("mixed CLI selection accepted", err)
	}
	if _, err := StartRoutes(ctx, []Connection{plan[0], other}, 1, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("mixed relay accepted", err)
	}
	// Each physical call contributes once. A missing usage sample poisons only
	// the token sum, not latency or counts. Same model via another key is isolated.
	for i := int64(1); i <= 20; i++ {
		o := Observation{CallID: fmt.Sprint(i), ConnectionID: old.ID, Model: old.Model, Outcome: "success", OutputTokens: &i, TTFTMs: &i}
		if i == 1 {
			o.Outcome = "unknown"
			o.OutputTokens = nil
		}
		o.complete(plan[0], "")
		for range 2 {
			if err = l.RecordInference(ctx, "opencode", o); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, origin := range []string{"demo", "benchmark", "", "live"} {
		value := int64(i + 1)
		o := Observation{Origin: origin, CallID: fmt.Sprint(i + 21), ConnectionID: old.ID, Model: old.Model, Outcome: "success", TTFTMs: &value}
		o.complete(plan[0], "")
		if err = l.RecordInference(ctx, "opencode", o); err != nil {
			t.Fatal(err)
		}
		o.Origin = "live"
		if err = l.RecordInference(ctx, "opencode", o); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = l.ChangeGateway(ctx, "owner", "sync", "first", 1, nil, false); err != nil {
		t.Fatal(err)
	}
	rows, err := l.ModelMatrix(ctx)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.ConnectionID == old.ID {
			stats := row.Inference[0].Stats
			if stats == nil || stats.Calls != 24 || stats.Speed == nil || stats.Speed.Calls != 1 || stats.Speed.TTFT.Median != 4 || stats.Speed.Tokens != nil || stats.Unknown != 1 || stats.OutputTokens != nil || stats.TTFTP95 == nil || *stats.TTFTP95 != 19 {
				t.Fatal(stats)
			}
		} else if len(row.Inference) > 0 {
			t.Fatal("cross-provider leak")
		}
	}
	in.APIKey = ""
	in.BaseURL = "https://invalid.invalid/v1"
	if _, err = l.ChangeGateway(ctx, "owner", "moved", "second", 1, &in, false); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	in.BaseURL = base
	in.Enabled = false
	if _, err = l.ChangeGateway(ctx, "owner", "disable", "second", 1, &in, false); err != nil || reads.Load() != 3 {
		t.Fatal(err, reads.Load())
	}
	in.Enabled = true
	in.APIKey = "fixture-secret"
	if _, err = l.ChangeGateway(ctx, "owner", "rotate", "first", 2, &in, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = l.ResolveRoute(ctx, route.ID); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
}

func TestSubscriptionPaginationAndLostDiagnostic(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	var calls atomic.Int32
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key-only" {
			t.Error("wrong binding")
		}
		if r.Method == "POST" {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {}\n\n")
			return
		}
		if r.URL.Path != "/v1/models" {
			t.Error("bad path")
		}
		if r.URL.Query().Get("after_id") == "first" {
			if broken.Load() {
				io.WriteString(w, `{"data":[{"id":"test-key-only"}]}`)
				return
			}
			io.WriteString(w, `{"data":[{"id":"second"}]}`)
			return
		}
		io.WriteString(w, `{"data":[{"id":"first"}],"has_more":true,"last_id":"first"}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "pool.db")
	ctx := t.Context()
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	in := GatewayInput{Name: "Subscription", Format: Messages, BaseURL: srv.URL, APIKey: "test-key-only", Enabled: true}
	result, err := l.ChangeGateway(ctx, "operator", "add", "g", 0, &in, false)
	if err != nil || result.Gateway == nil || result.Gateway.Count != 2 {
		t.Fatal(result, err)
	}
	items, err := l.List(ctx)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	c := items[0]
	d, err := l.Diagnose(ctx, "op", "call", c.ID, c.Revision)
	if err != nil || d.Status != "unknown" || d.HTTP != 200 {
		t.Fatal(d, err)
	}
	l.Close()
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d2, err := l.Diagnose(ctx, "op", "call", c.ID, c.Revision)
	if err != nil || d2 != d || calls.Load() != 1 {
		t.Fatal(d2, err)
	}
	broken.Store(true)
	result, err = l.ChangeGateway(ctx, "op", "sync", "g", 1, nil, false)
	if err != nil || result.Detail != "invalid_catalog" || result.Gateway.Count != 2 {
		t.Fatal(result, err)
	}
	if _, err = l.Select(ctx, "claude-code", []string{c.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionConcurrentRefresh(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	var n atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 2 {
			close(started)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
		}
		io.WriteString(w, `{"data":[{"id":"test"}]}`)
	}))
	defer srv.Close()
	ctx := t.Context()
	l, err := Open(filepath.Join(t.TempDir(), "pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	in := GatewayInput{Name: "Test", Format: Chat, BaseURL: srv.URL + "/v1", APIKey: "key-only", Enabled: true}
	if _, err = l.ChangeGateway(ctx, "op", "add", "g", 0, &in, false); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, e := l.ChangeGateway(ctx, "op", "sync", "g", 1, nil, false); done <- e }()
	<-started
	if _, err = l.ChangeGateway(ctx, "op", "sync", "g", 1, nil, false); !errors.Is(err, ErrProbeUnknown) {
		t.Fatal(err)
	}
	if _, err = l.ChangeGateway(ctx, "op", "del", "g", 1, nil, true); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = l.ChangeGateway(ctx, "op", "again", "g", 0, &in, false); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Fatal(n.Load())
	}
}

func TestModelExclusionSurvivesToggleAndCatalogChurn(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	var hidden atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hidden.Load() {
			io.WriteString(w, `{"data":[{"id":"other"}]}`)
			return
		}
		io.WriteString(w, `{"data":[{"id":"blocked"},{"id":"other"}]}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "subscriptions.db")
	ctx := t.Context()
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { l.Close() }()
	in := GatewayInput{Name: "Pool", Format: Chat, BaseURL: srv.URL + "/v1", APIKey: "fictional", Enabled: true}
	change := func(rev int64, edit *GatewayInput) {
		t.Helper()
		if _, e := l.ChangeGateway(ctx, "owner", fmt.Sprint("update-", rev), "pool", rev, edit, false); e != nil {
			t.Fatal(e)
		}
	}
	change(0, &in)
	in.APIKey = ""
	check := func(enabled, excluded bool) Connection {
		t.Helper()
		items, e := l.List(ctx)
		if e != nil || len(items) != 2 {
			t.Fatal(items, e)
		}
		var blocked Connection
		for _, c := range items {
			want := enabled
			if c.Model == "blocked" {
				blocked = c
				want = enabled && !excluded
			}
			if c.Enabled != want {
				t.Fatalf("model %s: got enabled=%v, want %v", c.Model, c.Enabled, want)
			}
		}
		return blocked
	}
	c := check(true, false)
	c.Enabled = false
	if _, e := l.Change(ctx, "owner", "exclude", c.ID, c.Fields, false); e != nil {
		t.Fatal(e)
	}
	in.Enabled = false
	change(1, &in)
	check(false, true)
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	in.Enabled = true
	change(2, &in)
	check(true, true)
	hidden.Store(true)
	change(3, nil)
	hidden.Store(false)
	change(4, nil)
	c = check(true, true)
	c.Enabled = true
	if _, err = l.Change(ctx, "owner", "restore", c.ID, c.Fields, false); err != nil {
		t.Fatal(err)
	}
	change(5, nil)
	check(true, false)
}
