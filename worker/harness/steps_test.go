package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forge.local/gateway"
)

// Opt-in: native OpenCode, loopback-only model fixtures, no project or key.
func TestOpenCodeSteps(t *testing.T) {
	bin := os.Getenv("FORGE_TEST_OPENCODE")
	if bin == "" {
		t.Skip("set FORGE_TEST_OPENCODE to the absolute binary path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string
			Tools []struct{ Function struct{ Name string } }
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("wrong request")
			w.WriteHeader(400)
			return
		}
		n := calls.Add(1)
		canDelegate := false
		for _, tool := range in.Tools {
			if tool.Function.Name == "subagent" {
				canDelegate = true
			}
		}
		if n > 3 || n == 2 && (in.Model != "child" || canDelegate) || n != 2 && (in.Model != "lead" || !canDelegate) {
			t.Errorf("call %d model=%s subagent=%v", n, in.Model, canDelegate)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, `data: {"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"lead","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"subagent","arguments":"{\"agent\":\"forge-tier-b\",\"description\":\"Test step\",\"prompt\":\"Reply LOCAL_OK.\"}"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"lead","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
			return
		}
		for _, chunk := range strings.Split(sse[chat], "\n") {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
	}))
	defer mock.Close()
	t.Setenv("FS_EGRESS_FILE", "")
	t.Setenv("STUB", "fixture-secret")
	t.Setenv("STUB_BASE_URL", mock.URL+"/v1")
	lead := gateway.Connection{ID: "lead", GatewayID: "one", Tier: "A", Fields: gateway.Fields{Name: "Lead", Model: "lead", Format: chat, BaseURL: mock.URL + "/v1", KeyRef: "env:STUB", Enabled: true}}
	child := lead
	child.ID = "child"
	child.Model = "child"
	child.Tier = "B"
	r, e := gateway.StartStepRelay(ctx, []gateway.Connection{lead}, gateway.StepPlan{"B": child}, 3, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	cfg := Config{ID: "opencode", Model: lead.Model, BaseURL: r.BaseURL, APIKey: r.Token, Format: chat, Dir: t.TempDir(), Binary: bin, StepTiers: map[string]string{"B": "B"}}
	var diag strings.Builder
	if e := Run(ctx, cfg, "Use the local fixture.", io.Discard, &diag); e != nil || calls.Load() != 3 {
		t.Fatalf("calls=%d err=%v %s", calls.Load(), e, diag.String()[:min(400, diag.Len())])
	}
}
