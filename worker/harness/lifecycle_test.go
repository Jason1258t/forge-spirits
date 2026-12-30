package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"forge.local/gateway"
)

func TestOpenCodeLifecycle(t *testing.T) {
	bin := os.Getenv("FORGE_TEST_OPENCODE_270")
	if bin == "" {
		t.Skip("requires OpenCode 2.7.0")
	}
	for _, scenario := range []string{"shell", "compact", "both", "advisor", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
			defer cancel()
			dir := t.TempDir()
			var calls atomic.Int32
			var compacted, childStarted atomic.Bool
			want := 4
			if scenario == "both" || scenario == "compact" || scenario == "advisor" {
				want++
			}
			if scenario == "cancel" {
				want = 2
			}
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Model    string
					Tools    json.RawMessage
					Messages []struct {
						Role    string
						Content json.RawMessage
					}
				}
				if json.NewDecoder(r.Body).Decode(&in) != nil || r.Header.Get("Authorization") != "Bearer fixture-secret" {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				n := calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(delta, reason string) {
					fmt.Fprintf(w, `data: {"id":"chatcmpl-demo%d","object":"chat.completion.chunk","created":1,"model":"%s","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`+"\n\n", n, in.Model, delta, reason)
				}
				tool := func(id, name, args string) {
					raw, _ := json.Marshal(args)
					send(fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"%s","type":"function","function":{"name":"%s","arguments":%s}}]}`, id, name, raw), "null")
					send("{}", `"tool_calls"`)
				}
				text := func(msg string) {
					raw, _ := json.Marshal(msg)
					send(fmt.Sprintf(`{"role":"assistant","content":%s}`, raw), "null")
					send("{}", `"stop"`)
				}
				prompt := 10
				var last string
				if len(in.Messages) == 0 || json.Unmarshal(in.Messages[len(in.Messages)-1].Content, &last) != nil {
					t.Error("expected text")
					w.WriteHeader(400)
					return
				}
				history, _ := json.Marshal(in.Messages)
				contains := func(marker string) bool { return strings.Contains(string(history), marker) }
				switch {
				case n == 1:
					if scenario == "advisor" {
						prompt = 119000
					}
					tool("step", "subagent", `{"agent":"forge-tier-b","description":"Test step","prompt":"Run the fixture."}`)
				case strings.HasPrefix(last, "You MUST summarize the conversation"):
					if compacted.Swap(true) || len(in.Tools) > 0 || (in.Model == "lead") != (scenario == "advisor") {
						t.Error("unexpected summary request")
					}
					text("## Decisions\nCHECKPOINT_OK")
				case in.Model == "child" && !childStarted.Swap(true):
					if scenario == "compact" || scenario == "both" {
						prompt = 119000
					}
					switch scenario {
					case "compact":
						tool("write", "write", `{"path":"receipt","content":"once"}`)
					case "cancel":
						tool("job", "shell", `{"command":"echo $$ > pid && sleep 4 && echo leaked > receipt","background":true}`)
					default:
						tool("job", "shell", `{"command":"sleep 1 && echo once >> receipt && echo JOB_DONE","background":true}`)
					}
				case in.Model == "child":
					if scenario != "compact" && (!strings.HasPrefix(last, `<background-result kind="shell"`) || !strings.Contains(last, "JOB_DONE")) {
						t.Error("missing shell completion")
					}
					if scenario == "both" && !contains("background-work") {
						t.Error("missing active job in checkpoint")
					}
					if (scenario == "both" || scenario == "compact") && !contains("CHECKPOINT_OK") {
						t.Error("missing child checkpoint")
					}
					text("CHILD_OK")
				default:
					if !strings.HasPrefix(last, `<background-result kind="subagent"`) || !strings.Contains(last, "CHILD_OK") {
						t.Error("advisor resumed without child result")
					}
					if scenario == "advisor" && (!contains("CHECKPOINT_OK") || !contains("subagents")) {
						t.Error("missing subagent checkpoint")
					}
					text("LEAD_OK")
				}
				fmt.Fprintf(w, `data: {"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`+"\n\ndata: [DONE]\n\n", prompt, n+1, prompt+int(n)+1)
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
			var obs []gateway.Observation
			r, err := gateway.StartStepRelay(ctx, []gateway.Connection{lead}, gateway.StepPlan{"B": child}, int64(want), func(o gateway.Observation) { obs = append(obs, o) }, nil)
			if err != nil {
				t.Fatal(err)
			}
			cfg := Config{AdvisorReply: r.AdvisorReply, ContextTokens: 128000, StepContextTokens: map[string]int64{"B": 128000}, Isolate: true, ID: "opencode", Model: lead.Model, BaseURL: r.BaseURL, APIKey: r.Token, Format: chat, Dir: dir, Binary: bin, StepTiers: map[string]string{"B": "B"}}
			var out, diag strings.Builder
			pid := make(chan int, 1)
			if scenario == "cancel" {
				go func() {
					for ctx.Err() == nil {
						data, _ := os.ReadFile(filepath.Join(dir, "pid"))
						if n, e := strconv.Atoi(strings.TrimSpace(string(data))); e == nil && n > 1 {
							pid <- n
							cancel()
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
					close(pid)
				}()
			}
			err = Run(ctx, cfg, "Run the fixture.", &out, &diag)
			r.Close()
			data, _ := os.ReadFile(filepath.Join(dir, "receipt"))
			if scenario == "cancel" {
				n := <-pid
				if n < 2 || !errors.Is(err, context.Canceled) || r.StepsComplete() || len(obs) != want {
					t.Fatalf("pid=%d err=%v calls=%d", n, err, len(obs))
				}
				if runtime.GOOS == "linux" {
					// Guest PIDs do not identify host processes. A surviving command
					// writes a marker after its bounded sleep.
					time.Sleep(4200 * time.Millisecond)
					if _, err := os.Stat(filepath.Join(dir, "receipt")); !os.IsNotExist(err) {
						t.Error("surviving job wrote after cancellation")
					}
					return
				}
				for i := 0; i < 50 && syscall.Kill(n, 0) == nil; i++ {
					time.Sleep(10 * time.Millisecond)
				}
				if !errors.Is(syscall.Kill(n, 0), syscall.ESRCH) {
					t.Error("background process survived cancellation")
				}
				return
			}
			if len(obs) != want || compacted.Load() != (want == 5) || !strings.Contains(out.String(), "LEAD_OK") {
				t.Errorf("calls=%d want %d compacted=%v", len(obs), want, compacted.Load())
			}
			for i, o := range obs {
				if o.Outcome != "success" || o.OutputTokens == nil || *o.OutputTokens != int64(i+2) {
					t.Errorf("usage mismatch on POST %d", i+1)
				}
			}
			var total int
			for _, line := range strings.Split(out.String(), "\n") {
				var ev struct {
					Type string
					Part struct{ Tokens struct{ Output int } }
				}
				if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "step_finish" {
					total += ev.Part.Tokens.Output
				}
			}
			// The CLI prints advisor turns only. Its local yield has no provider usage.
			if scenario != "advisor" && total != 2+want+1 && !(total == 2 && strings.Contains(out.String(), `"source":"forge-relay"`)) {
				t.Errorf("advisor output tokens=%d", total)
			}
			if err != nil || !r.StepsComplete() || strings.TrimSpace(string(data)) != "once" {
				t.Fatalf("calls=%d err=%v file=%q %s", calls.Load(), err, data, diag.String()[:min(400, diag.Len())])
			}
		})
	}
}
