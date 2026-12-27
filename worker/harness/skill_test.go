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
)

func TestNativeSkill(t *testing.T) {
	bin := os.Getenv("FORGE_TEST_OPENCODE")
	if bin == "" {
		t.Skip("requires OpenCode")
	}
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []struct {
				Function struct {
					Name string
				}
			}
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("wrong request")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := calls.Add(1)
		if n == 1 {
			found := false
			for _, tool := range req.Tools {
				if tool.Function.Name == "skill" {
					found = true
				}
			}
			if !found {
				t.Error("skill tool missing")
			}
			fmt.Fprint(w, `data: {"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"lead","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"load","type":"function","function":{"name":"skill","arguments":"{\"id\":\"fixture\"}"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1,"model":"lead","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != "tool" || !strings.Contains(string(last.Content), "TRUSTED_SKILL_RECEIPT") {
			t.Errorf("skill not loaded: %.400s", last.Content)
		}
		for _, chunk := range strings.Split(sse[chat], "\n") {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
	}))
	defer s.Close()
	cfg := Config{Isolate: true, ID: "opencode", Model: "lead", Format: chat, APIKey: "local-test", Dir: t.TempDir(), BaseURL: s.URL + "/v1", Binary: bin, Skills: map[string]string{"fixture": "---\nname: fixture\ndescription: Check local tools\n---\nTRUSTED_SKILL_RECEIPT\n"}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var diag strings.Builder
	if err := Run(ctx, cfg, "Use skill.", io.Discard, &diag); err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load(), diag.String()[:min(400, diag.Len())])
	}
}

func TestSkillProfileScope(t *testing.T) {
	c := fixture(t, "exit 0")
	for _, id := range []string{"../outside", "a/b", "", "..", "a\n"} {
		c.Skills = map[string]string{id: "fixture"}
		if _, err := c.prepare(t.TempDir()); err == nil {
			t.Fatalf("invalid skill name accepted: %q", id)
		}
	}
	c.Skills = map[string]string{"fixture": "fixture"}
	c.ID = "deepseek"
	if err := c.validate(); err == nil {
		t.Fatal("ignored skill on unsupported CLI")
	}
}
