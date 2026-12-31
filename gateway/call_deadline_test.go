package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A loopback fixture exercises actual relay forwarding and cancellation. The
// configured production timeout is never changed by an operator or CLI flag.
func TestOwnRelayCallDeadlineNoReplay(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	for _, kind := range []string{"own deadline", "parent deadline", "parent cancellation", "response claim"} {
		t.Run(kind, func(t *testing.T) {
			var posts atomic.Int32
			entered := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if posts.Add(1) != 1 {
					t.Error("unexpected replay")
					return
				}
				close(entered)
				if kind == "response claim" {
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, "relay call deadline context deadline exceeded")
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			plan := []Connection{egressConnection(t, "primary", server.URL+"/v1"), egressConnection(t, "backup", server.URL+"/v1")}
			duration := 2 * time.Second
			if kind == "own deadline" {
				duration = 100 * time.Millisecond
			}
			var events []Observation
			relay, err := startRelayWithCallTimeout(t.Context(), plan, nil, nil, 3, func(o Observation) { events = append(events, o) }, nil, duration)
			if err != nil {
				t.Fatal(err)
			}
			defer relay.Close()
			parent := t.Context()
			switch kind {
			case "parent deadline":
				var cancel context.CancelFunc
				parent, cancel = context.WithTimeout(parent, 100*time.Millisecond)
				defer cancel()
			case "parent cancellation":
				var cancel context.CancelFunc
				parent, cancel = context.WithCancel(parent)
				defer cancel()
				go func() {
					select {
					case <-entered:
						cancel()
					case <-parent.Done():
					}
				}()
			}
			post := func(ctx context.Context) int {
				req := httptest.NewRequest("POST", relay.BaseURL+"/chat/completions", strings.NewReader(`{"model":"primary"}`)).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer "+relay.Token)
				w := httptest.NewRecorder()
				relay.server.Handler.ServeHTTP(w, req)
				return w.Code
			}
			if code := post(parent); code != 502 {
				t.Fatal(code)
			}
			if code := post(t.Context()); code != 409 || posts.Load() != 1 || len(events) != 1 {
				t.Fatal("replayed unresolved call", code, posts.Load(), len(events))
			}
			o := events[0]
			if o.OwnCallDeadline() != (kind == "own deadline") || o.Fallback || o.Limit() != nil || o.Model != "primary" || o.ConnectionID != "primary" {
				t.Fatal("incorrect diagnostic", kind, o)
			}
			if kind == "own deadline" && (o.Outcome != "unknown" || o.reason != "deadline_exceeded") {
				t.Fatal(o)
			}
		})
	}
}
