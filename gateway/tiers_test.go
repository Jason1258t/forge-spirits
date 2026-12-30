package gateway

import (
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
	var limited, denyFirst atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			if denyFirst.Load() && r.Header.Get("Authorization") == "Bearer test-key-one" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if limited.Load() {
				io.WriteString(w, `{"data":[{"id":"lead"}]}`)
				return
			}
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
		t.Setenv(g, "test-key-"+g)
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
	// Enabling delegation expands step selection to the saved pool,
	// independent of the advisor's gateway and minimum tier.
	cloud := Route{ID: "cloud", Gateways: []string{"one", "two"}, Connections: []string{}, MinTier: "S", Harness: "opencode", MaxCalls: 6, TimeoutSeconds: 60}
	if _, err := l.ChangeRoute(ctx, "op", "cloud", cloud, false); err != nil {
		t.Fatal(err)
	}
	cloud, selected, err := l.ResolveRoute(ctx, "cloud")
	if err != nil || len(selected) != 1 || selected[0].ID != other.ID {
		t.Fatal(selected, err)
	}
	if slots, err := l.LaunchSteps(ctx, cloud, selected, true); err != nil || slots != nil {
		t.Fatal(slots, err)
	}
	cloud.Delegate = true
	cloud, err = l.ChangeRoute(ctx, "op", "cloud-delegate", cloud, false)
	if err != nil {
		t.Fatal(err)
	}
	combined, err := l.LaunchSteps(ctx, cloud, selected, true)
	if err != nil || combined["S"].ID != other.ID || combined["B"].ID != lead.ID || combined["C"].ID != small.ID {
		t.Fatal(combined, err)
	}
	// Losing one catalog must not borrow a matching ID from the other one.
	denyFirst.Store(true)
	reduced, err := l.LaunchSteps(ctx, cloud, selected, true)
	if err != nil || reduced["C"].GatewayID != "two" || reduced["C"].Model != "small" {
		t.Fatal(reduced, err)
	}
	denyFirst.Store(false)
	// The public single-subscription relay cannot be used to smuggle in a pool.
	if relay, err := StartStepRelay(ctx, selected, combined, 3, nil, nil); err == nil {
		relay.Close()
		t.Fatal("unapproved mixed steps accepted")
	}
	forged := cloud
	forged.Gateways = []string{"two"}
	if _, err := l.LaunchSteps(ctx, forged, selected, true); !errors.Is(err, ErrChanged) {
		t.Fatal("altered scope accepted", err)
	}
	stale := lead
	stale.TierRevision++
	if _, err := l.Steps(ctx, r, stale); !errors.Is(err, ErrChanged) {
		t.Fatal("stale tier revision accepted", err)
	}
	foreign := other
	foreign.GatewayID = lead.GatewayID
	if relay, err := StartStepRelay(ctx, []Connection{lead, foreign}, steps, 3, nil, nil); err == nil {
		relay.Close()
		t.Fatal("foreign credential accepted for backup")
	}
	limited.Store(true)
	listed, e := l.LaunchSteps(ctx, r, []Connection{lead}, true)
	if e != nil || listed["C"].ID != lead.ID {
		t.Fatal(listed, e)
	}
	limited.Store(false)
	if _, e := l.LaunchSteps(ctx, r, []Connection{lead, other}, false); !errors.Is(e, ErrRoute) {
		t.Fatal(e)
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

const stepStart = `data: {"choices":[{"delta":{"tool_calls":[{"id":"step1","type":"function","index":0,"function":{"name":"subagent","arguments":"{\"agent\":\"forge-tier-b\","}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"description\":\"small\",\"prompt\":\"test\"}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
const stepEnd = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"

func TestStepRelayBudgetAndOverride(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	for _, test := range []string{"complete", "budget", "lost", "rejection", "fallback", "nested", "override", "repeat"} {
		t.Run(test, func(t *testing.T) {
			var calls atomic.Int32
			var stopped atomic.Int32
			var observations []Observation
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct{ Model string }
				if json.NewDecoder(r.Body).Decode(&in) != nil {
					t.Error("bad request")
					return
				}
				n := calls.Add(1)
				advisor := "lead"
				if test == "fallback" {
					if n == 1 {
						w.WriteHeader(429)
						return
					}
					n--
					advisor = "backup"
				}
				want := advisor
				if n == 2 {
					want = "child"
				}
				if in.Model != want || n > 3 {
					t.Errorf("call %d got %s want %s", n, in.Model, want)
				}
				if n == 2 && test == "rejection" {
					w.WriteHeader(429)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					if test == "override" {
						io.WriteString(w, strings.Replace(stepStart, `\"description\"`, `\"model\":\"forge/lead\",\"description\"`, 1))
						return
					}
					io.WriteString(w, stepStart)
					return
				}
				if n == 2 && test == "lost" {
					io.WriteString(w, strings.Split(stepStart, "data: [DONE]")[0])
					return
				}
				if n == 2 && test == "nested" {
					io.WriteString(w, strings.ReplaceAll(stepStart, "step1", "step2"))
					return
				}
				if n == 3 && test == "repeat" {
					io.WriteString(w, stepStart)
					return
				}
				io.WriteString(w, stepEnd)
			}))
			defer mock.Close()
			t.Setenv("K", "fixture")
			t.Setenv("K_BASE_URL", mock.URL+"/v1")
			lead := Connection{ID: "a", GatewayID: "one", Tier: "A", Fields: Fields{Name: "lead", Model: "lead", Format: Chat, BaseURL: mock.URL + "/v1", KeyRef: "env:K", Enabled: true}}
			backup, child := lead, lead
			backup.ID, backup.Model = "b", "backup"
			child.ID, child.Model, child.Tier = "c", "child", "B"
			limit := int64(5)
			if test == "budget" {
				limit = 2
			}
			r, e := StartStepRelay(t.Context(), []Connection{lead, backup}, StepPlan{"B": child, "C": child}, limit, func(o Observation) { observations = append(observations, o) }, func() { stopped.Add(1) })
			if e != nil {
				t.Fatal(e)
			}
			defer r.Close()
			post := func(profile, model, result string, status int) {
				t.Helper()
				tools := `[{"type":"function","function":{"name":"subagent"}}]`
				if profile != "forge-advisor" {
					tools = "[]"
				}
				if result != "" {
					result = fmt.Sprintf(`,{"role":"tool","tool_call_id":%q,"content":"ok"}`, result)
				}
				body := fmt.Sprintf(`{"model":"%s","tools":%s,"messages":[{"role":"system","content":"Forge Spirits / %s\nfixture"}%s]}`, model, tools, profile, result)
				req, _ := http.NewRequest("POST", r.BaseURL+"/chat/completions", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+r.Token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != status || status != 200 && strings.Contains(string(b), "tool_calls") {
					t.Fatalf("%s %s: got %d want %d", profile, model, resp.StatusCode, status)
				}
			}
			const advisor = "forge-advisor"
			const step = "forge-tier-b"
			post("forge-tier-s", step, "", 403)
			post(step, "lead", "", 403)
			post(advisor, "child", "", 400)
			post(step, step, "", 403)
			count := int32(3)
			outcome := "success"
			if test == "override" {
				post(advisor, "lead", "", 403)
				count, outcome = 1, "error"
			} else {
				post(advisor, "lead", "", 200)
				post(advisor, "lead", "", 403)
				post("forge-tier-c", "forge-tier-c", "", 403)
				switch test {
				case "lost":
					post(step, step, "", 502)
					count, outcome = 2, "unknown"
				case "rejection":
					post(step, step, "", 429)
					count, outcome = 2, "error"
				case "nested":
					post(step, step, "", 403)
					count, outcome = 2, "error"
				default:
					post(step, step, "", 200)
					post(advisor, "lead", "wrong", 403)
					switch test {
					case "repeat":
						post(advisor, "lead", "step1", 403)
						outcome = "error"
					case "budget":
						post(advisor, "lead", "step1", 429)
						count = 2
						if stopped.Load() != 1 {
							t.Fatal("missing budget stop")
						}
					default:
						post(advisor, "lead", "step1", 200)
						if test == "fallback" {
							count++
						}
					}
				}
			}
			post(step, step, "", 409)
			post(advisor, "lead", "step1", 409)
			r.Close()
			if calls.Load() != count || len(observations) != int(count) || observations[count-1].Outcome != outcome || r.StepsComplete() != (test == "complete" || test == "fallback") {
				t.Fatal(calls.Load(), observations, r.StepsComplete())
			}
			if test == "fallback" && (observations[0].RequestID != observations[1].RequestID || observations[0].CallID == observations[1].CallID || observations[2].RequestModel != "child") {
				t.Fatal(observations)
			}
		})
	}
}

func TestStepRefusesPersistentShellAndSummaryTools(t *testing.T) {
	for _, summary := range []bool{false, true} {
		s := stepSession{seen: map[string]bool{}}
		r := stepReply{summary: summary, id: "call", name: "shell", finish: "tool_calls"}
		if summary {
			r.args.WriteString(`{"command":"echo 1"}`)
		} else {
			r.args.WriteString(`{"command":"sleep 1","persistent":true}`)
		}
		if s.accept(&r, false) {
			t.Error("unowned shell accepted")
		}
	}
}
