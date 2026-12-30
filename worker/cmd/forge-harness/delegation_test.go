package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forge.local/analytics"
	"forge.local/gateway"
)

// Exercise the actual entry point, sandbox and native tool loop. No real
// account, provider, project or user OpenCode configuration is involved.
func TestDelegation(t *testing.T) {
	bin, cli := os.Getenv("FORGE_TEST_HARNESS_BIN"), os.Getenv("FORGE_TEST_OPENCODE")
	if bin == "" || cli == "" {
		t.Skip("set FORGE_TEST_HARNESS_BIN and FORGE_TEST_OPENCODE")
	}
	if !filepath.IsAbs(bin) || !filepath.IsAbs(cli) {
		t.Fatal("absolute paths required")
	}
	for _, tc := range []struct {
		name    string
		calls   int32
		outcome string
	}{
		{"complete", 4, "success"}, {"single", 4, "success"}, {"manual", 4, "success"}, {"skill", 4, "success"}, {"override", 1, "error"}, {"background", 1, "error"}, {"resume", 1, "error"},
		{"absent", 1, "error"}, {"nested", 2, "error"}, {"budget", 3, "success"}, {"rejected", 3, "error"},
		{"lost", 3, "unknown"}, {"replay", 3, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, project := t.TempDir(), t.TempDir()
			// Exercise the live ingestion path only in disposable fixture databases.
			origin := "demo"
			if tc.name == "complete" {
				origin = "live"
			}
			file := filepath.Join(project, "answer.txt")
			var calls atomic.Int32
			const key = "fixture-delegation"
			const secondKey = "fixture-secondary"
			pooled := tc.name != "single" && tc.name != "manual"
			useSkill := tc.name == "skill"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				second := strings.HasPrefix(r.URL.Path, "/second/")
				expected := key
				if second {
					expected = secondKey
				}
				if r.Header.Get("Authorization") != "Bearer "+expected {
					t.Error("wrong credential")
					w.WriteHeader(403)
					return
				}
				if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/v1/models") {
					io.WriteString(w, `{"data":[{"id":"lead"},{"id":"child"}]}`)
					return
				}
				var req struct {
					Model  string
					Stream bool
					Tools  []struct {
						Function struct {
							Name       string
							Parameters struct{ Properties map[string]json.RawMessage }
						}
					}
					Messages []struct {
						Role    string
						ID      string `json:"tool_call_id"`
						Content json.RawMessage
					}
				}
				if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/v1/chat/completions") || json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				if !req.Stream { // Library.Diagnose during setup
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"choices":[{"message":{"content":"OK"}}]}`)
					return
				}
				n := calls.Add(1)
				child := n == 2 || n == 3
				if second != (pooled && child) {
					t.Errorf("call %d sent to wrong subscription", n)
				}
				if n > tc.calls || child && req.Model != "child" || !child && req.Model != "lead" {
					t.Errorf("unexpected call %d to %q", n, req.Model)
					w.WriteHeader(400)
					return
				}
				delegate, hasSkill := false, false
				for _, tool := range req.Tools {
					switch tool.Function.Name {
					case "subagent":
						delegate = true
						props := tool.Function.Parameters.Properties
						if len(props) != 3 || !bytes.Contains(props["agent"], []byte("forge-tier-c")) || bytes.Contains(props["agent"], []byte("forge-tier-s")) {
							t.Error("wrong delegation schema")
						}
					case "skill":
						hasSkill = true
					case "shell", "read", "write", "glob", "grep", "edit":
					default:
						t.Errorf("unexpected capability %q", tool.Function.Name)
					}
				}
				if !hasSkill {
					t.Error("missing skill tool")
				}
				if delegate == child {
					t.Errorf("call %d subagent=%v", n, delegate)
				}
				if n == 3 && useSkill {
					last := req.Messages[len(req.Messages)-1]
					if last.Role != "tool" || last.ID != "load" || !bytes.Contains(last.Content, []byte("CHILD_SKILL_RECEIPT")) {
						t.Errorf("no child skill result: %.250s", last.Content)
					}
				}
				if n == 3 && !useSkill {
					last := req.Messages[len(req.Messages)-1]
					data, err := os.ReadFile(file)
					if last.Role != "tool" || last.ID != "change" || err != nil || string(data) != "ONCE\n" {
						t.Errorf("missing tool receipt or file: %q, %v", data, err)
					}
					if err := os.WriteFile(file, []byte("observed\n"), 0600); err != nil {
						t.Error(err)
					}
					if tc.name == "rejected" {
						w.WriteHeader(429)
						return
					}
				}
				if n == 4 {
					last := req.Messages[len(req.Messages)-1]
					// OpenCode 2.1 returns the result in the tool receipt. 2.7
					// delivers it separately after acknowledging the launch.
					syncResult := last.Role == "tool" && last.ID == "step"
					var result string
					asyncResult := last.Role == "user" && json.Unmarshal(last.Content, &result) == nil && strings.HasPrefix(result, `<background-result kind="subagent"`) && strings.Contains(result, `state="completed"`)
					if (!syncResult && !asyncResult) || !bytes.Contains(last.Content, []byte("CHILD_OK")) {
						t.Error("missing native subagent result")
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(delta, reason string) {
					fmt.Fprintf(w, `data: {"id":"chatcmpl-demo%d","object":"chat.completion.chunk","created":1,"model":"%s","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`+"\n\n", n, req.Model, delta, reason)
				}
				tool := func(id, name, args string) {
					raw, _ := json.Marshal(args)
					send(fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"%s","type":"function","function":{"name":"%s","arguments":%s}}]}`, id, name, raw), "null")
					send("{}", `"tool_calls"`)
				}
				switch {
				case n == 1 || n == 2 && tc.name == "nested":
					args := map[string]any{"agent": "forge-tier-c", "description": "one step", "prompt": "Write answer.txt."}
					switch tc.name {
					case "override":
						args["model"] = "forge/lead"
					case "background":
						args["background"] = true
					case "resume":
						args["sessionID"] = "ses_previous"
					case "absent":
						args["agent"] = "forge-tier-s"
					}
					raw, _ := json.Marshal(args)
					id := "step"
					if n == 2 {
						id = "nested"
					}
					tool(id, "subagent", string(raw))
				case n == 2 && useSkill:
					tool("load", "skill", `{"id":"fixture"}`)
				case n == 2 || n == 3 && tc.name == "replay":
					tool("change", "write", `{"path":"answer.txt","content":"ONCE\n"}`)
				case n == 3 && tc.name == "lost":
					tool("another", "write", `{"path":"answer.txt","content":"TWICE\n"}`)
					return // an actionable tool delta but no terminal marker
				case n == 3 && origin == "live":
					send(`{"role":"assistant","content":"CHILD_"}`, "null")
					w.(http.Flusher).Flush()
					time.Sleep(60 * time.Millisecond)
					send(`{"content":"OK"}`, "null")
					send("{}", `"stop"`)
					fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`+"\n\n")
				case n == 3:
					send(`{"role":"assistant","content":"CHILD_OK"}`, "null")
					send("{}", `"stop"`)
				default:
					send(`{"role":"assistant","content":"LEAD_OK"}`, "null")
					send("{}", `"stop"`)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			url := server.URL + "/v1"
			t.Setenv("FS_EGRESS_FILE", "")
			t.Setenv("DEMO", key)
			t.Setenv("DEMO_BASE_URL", url)
			db, summary := filepath.Join(root, "routes.db"), filepath.Join(root, "summary.json")
			lib, err := gateway.Open(db)
			if err != nil {
				t.Fatal(err)
			}
			g := gateway.GatewayInput{BaseURL: url, Name: "test", Format: gateway.Chat, KeyRef: "env:DEMO", Enabled: true}
			if _, err := lib.ChangeGateway(t.Context(), "owner", "add", "one", 0, &g, false); err != nil {
				t.Fatal(err)
			}
			secondURL := server.URL + "/second/v1"
			t.Setenv("SECOND", secondKey)
			t.Setenv("SECOND_BASE_URL", secondURL)
			if pooled {
				g.BaseURL, g.KeyRef, g.Name = secondURL, "env:SECOND", "second"
				if _, err := lib.ChangeGateway(t.Context(), "owner", "add-two", "two", 0, &g, false); err != nil {
					t.Fatal(err)
				}
			}
			all, err := lib.List(t.Context())
			if err != nil || !pooled && len(all) != 2 || pooled && len(all) != 4 {
				t.Fatal(err, len(all))
			}
			var lead string
			for _, c := range all {
				if pooled && (c.GatewayID == "two") != (c.Model == "child") {
					continue
				}
				tier := "B"
				if c.Model == "lead" {
					tier = "A"
					lead = c.ID
				}
				if _, err := lib.SetTier(t.Context(), "owner", "tier"+c.ID, c.ID, c.Revision, gateway.TierChange{Tier: tier}); err != nil {
					t.Fatal(err)
				}
				if d, err := lib.Diagnose(t.Context(), "owner", "probe"+c.ID, c.ID, c.Revision); err != nil || d.Status != "success" {
					t.Fatal(d, err)
				}
			}
			limit := int64(4)
			if tc.name == "budget" {
				limit = 3
			}
			route := gateway.Route{ID: "steps", Harness: "opencode", Gateways: []string{"one"}, MinTier: "A", Connections: []string{}, Delegate: true, MaxCalls: limit, TimeoutSeconds: 30}
			if pooled {
				route.Gateways = append(route.Gateways, "two")
			}
			if tc.name == "manual" {
				route.Gateways = nil
				route.Connections = []string{lead}
			}
			if _, err := lib.ChangeRoute(t.Context(), "owner", "save", route, false); err != nil {
				t.Fatal(err)
			}
			lib.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "-isolate", "-binary", cli, "-db", db, "-route", "steps", "-require-catalog", "-dir", project, "-origin", origin, "-analytics", filepath.Join(root, "stats.db"), "-summary", summary)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "DEMO=" + key, "DEMO_BASE_URL=" + url, "SECOND=" + secondKey, "SECOND_BASE_URL=" + secondURL}
			if useSkill {
				path := filepath.Join(root, "SKILL.md")
				if err := os.WriteFile(path, []byte("---\nname: fixture\ndescription: Check local tools\n---\nCHILD_SKILL_RECEIPT\n"), 0600); err != nil {
					t.Fatal(err)
				}
				cmd.Args = append(cmd.Args, "-skill", path)
			}
			cmd.Stdin = strings.NewReader("Use the fixture.")
			out, err := cmd.CombinedOutput()
			if bytes.Contains(out, []byte(key)) || bytes.Contains(out, []byte(secondKey)) {
				t.Fatal("leaked credential")
			}
			if ctx.Err() != nil || (err == nil) != (tc.calls == 4) || calls.Load() != tc.calls || err != nil && !bytes.Contains(out, []byte("verify tool effects")) || err == nil && !bytes.Contains(out, []byte("LEAD_OK")) {
				t.Fatalf("exit=%v calls=%d output=%q", err, calls.Load(), out[max(0, len(out)-600):])
			}
			if tc.name == "budget" && !bytes.Contains(out, []byte("budget exhausted (calls=3/3)")) {
				t.Error("missing budget diagnostic")
			}
			data, err := os.ReadFile(file)
			if (tc.calls < 3 || useSkill) && !os.IsNotExist(err) || tc.calls >= 3 && !useSkill && string(data) != "observed\n" {
				t.Errorf("unexpected or repeated effect: %q, %v", data, err)
			}
			lib, err = gateway.Open(db)
			if err != nil {
				t.Fatal(err)
			}
			defer lib.Close()
			rows, err := lib.ModelMatrix(t.Context())
			if err != nil || len(rows) != len(all) {
				t.Fatal(err, len(rows))
			}
			for _, row := range rows {
				if row.Tier == "" || row.Model == "child" && tc.calls == 1 {
					if len(row.Inference) != 0 {
						t.Error("phantom child observation")
					}
					continue
				}
				want := tc.outcome
				if row.Model == "lead" && tc.calls > 1 {
					want = "success"
				}
				if len(row.Inference) != 1 || row.Inference[0].Status != want {
					t.Fatalf("wrong persisted outcome %s: %+v", row.Model, row.Inference)
				}
				speed := row.Inference[0].Stats.Speed
				if origin == "demo" {
					if speed != nil {
						t.Fatal("demo entered live distribution")
					}
				} else if speed == nil || speed.Calls != 2 || speed.Duration.Samples != 2 || speed.TTFT.Samples != 1 {
					t.Fatal("lost tool or text timing", row.Model, speed)
				} else if row.Model == "child" && (speed.Chars == nil || speed.Tokens == nil || speed.Tokens.Median != speed.Chars.Median || speed.Tokens.Samples != 1) {
					t.Fatal("buffered step lost provider speed", speed)
				}
			}
			var report analytics.Summary
			data, err = os.ReadFile(summary)
			if err != nil || json.Unmarshal(data, &report) != nil || len(report.Items) != min(2, int(tc.calls)) {
				t.Fatal("summary missing", err)
			}
			for _, item := range report.Items {
				want := int64(1)
				if item.Model == "child" && tc.calls >= 3 || item.Model == "lead" && tc.calls == 4 {
					want = 2
				}
				if item.Requests != want || item.Calls != want {
					t.Fatalf("wrong attribution %+v", item)
				}
			}
		})
	}
}
