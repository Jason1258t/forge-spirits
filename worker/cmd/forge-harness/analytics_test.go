package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"forge.local/analytics"
	"forge.local/gateway"
)

func TestAnalyticsDrain(t *testing.T) {
	dir := t.TempDir()
	summary := filepath.Join(dir, "snapshot.json")
	stats := startAnalytics(filepath.Join(dir, "stats.db"), summary, "demo", "opencode", "primary")
	stats.enqueue(gateway.Observation{RequestID: "r1", CallID: "a", Model: "primary", Outcome: "error"})
	stats.enqueue(gateway.Observation{RequestID: "r1", CallID: "b", Model: "secondary", Outcome: "success"})
	stats.finish()
	data, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	var out analytics.Summary
	if json.Unmarshal(data, &out) != nil || len(out.Items) != 2 {
		t.Fatal(string(data))
	}
	if _, err := os.Stat(summary + ".incomplete"); !os.IsNotExist(err) {
		t.Fatal("unexpected warning", err)
	}
	a, b := out.Items[0], out.Items[1]
	if a.Requests != 1 || a.Calls != 1 || a.Errors != 1 || b.Requests != 0 || b.Calls != 1 || b.OutputTokens != nil {
		t.Fatal(out)
	}
}

func TestBlockedAnalytics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newObservations("")
		s.queue = make(chan gateway.Observation, 1)
		start := time.Now()
		s.enqueue(gateway.Observation{})
		s.enqueue(gateway.Observation{})
		if time.Since(start) != 0 || !s.missed.Load() {
			t.Fatal("relay blocked")
		}
		s.finish()
		if time.Since(start) != 2*time.Second {
			t.Fatal("drain exceeded deadline")
		}
		s.enqueue(gateway.Observation{})
	})
}

func TestAnalyticsFlushTimeout(t *testing.T) {
	// The sink never finishes. Exercise the real marker with a virtual
	// deadline so host scheduling cannot consume its entire 100 ms budget.
	summary := filepath.Join(t.TempDir(), "snapshot.json")
	synctest.Test(t, func(t *testing.T) {
		s := newObservations(summary)
		start := time.Now()
		s.finish()
		elapsed := time.Since(start)
		if elapsed < 1900*time.Millisecond || elapsed > 2*time.Second || !s.missed.Load() {
			t.Fatal("unexpected flush deadline", elapsed)
		}
		if st, err := os.Stat(summary + ".incomplete"); err != nil || st.Mode() != 0600 {
			t.Fatal("missing private warning at shutdown", err)
		}
	})
}

func TestAnalyticsWarning(t *testing.T) {
	for _, reason := range []string{"unavailable", "rejected", "full", "export"} {
		t.Run(reason, func(t *testing.T) {
			dir := t.TempDir()
			summary := filepath.Join(dir, "snapshot.json")
			path := filepath.Join(dir, "stats.db")
			if reason == "unavailable" {
				path = dir
			}
			if reason == "export" {
				if err := os.Mkdir(summary, 0700); err != nil {
					t.Fatal(err)
				}
			}
			o := gateway.Observation{RequestID: "r", CallID: "a", Model: "primary", Outcome: "success"}
			var s *observations
			switch reason {
			case "full":
				s = newObservations(summary)
				for range cap(s.queue) + 1 {
					s.enqueue(o)
				}
				close(s.done)
			default:
				s = startAnalytics(path, summary, "demo", "opencode", "primary")
				if reason == "rejected" {
					o.CallID = ""
				}
				s.enqueue(o)
			}
			s.finish()
			code := map[string]string{"unavailable": "open", "rejected": "invalid", "full": "buffer", "export": "export"}[reason]
			if st, err := os.Stat(summary + "." + code + ".incomplete"); err != nil || st.Mode() != 0600 || st.Size() != 0 {
				t.Fatal("missing private reason", code, err)
			}
			if _, err := os.Stat(summary + ".incomplete"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestObservationLostAcknowledgement(t *testing.T) {
	db, err := analytics.Open(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	req := analytics.Event{ID: "req-r", RequestID: "r", Origin: "live", Kind: "request", Model: "model", Harness: "opencode"}
	call := req
	call.Kind, call.ID, call.CallID, call.Outcome = "call", "call-c", "c", "success"
	tries := 0
	code := recordObservation(func(ctx context.Context, events ...analytics.Event) error {
		tries++
		if err := db.RecordBatch(ctx, events...); err != nil {
			return err
		}
		if tries == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}, req, call)
	if n, err := db.Pending(t.Context()); err != nil || n != 2 || code != "" || tries != 2 {
		t.Fatal(n, err, code, tries)
	}
	for _, test := range []struct {
		err      error
		code     string
		attempts int
	}{{context.DeadlineExceeded, "deadline", 2}, {analytics.ErrFull, "rejected", 1}, {analytics.ErrConflict, "conflict", 1}, {os.ErrPermission, "write", 1}} {
		tries = 0
		code = recordObservation(func(context.Context, ...analytics.Event) error { tries++; return test.err }, req, call)
		if code != test.code || tries != test.attempts {
			t.Fatal(code, tries)
		}
	}
}
