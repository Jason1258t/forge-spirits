package gateway

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpeedMeter(t *testing.T) {
	for _, tc := range []struct{ format, text, usage, done string }{
		{Chat, `{"choices":[{"delta":{"content":"ёж😀","tool_calls":[],"reasoning_content":""}}]}`, `{"usage":{"completion_tokens":9}}`, "[DONE]"},
		{Messages, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"ёж😀"}}`, `{"type":"message_delta","usage":{"output_tokens":9}}`, `{"type":"message_stop"}`},
		{Responses, `{"type":"response.output_text.delta","delta":"ёж😀"}`, `{"type":"response.completed","response":{"usage":{"output_tokens":9}}}`, ""},
	} {
		t.Run(tc.format, func(t *testing.T) {
			o := Observation{Outcome: "unknown"}
			m := meter{start: time.Now().Add(-10 * time.Second), format: tc.format, obs: &o}
			for i, s := range []string{tc.text, `{"type":"ping"}`, tc.text, tc.usage, tc.done} {
				if s == "" {
					continue
				}
				m.readMs = int64(1000 + i*250)
				m.consume([]byte(s), true)
			}
			m.finish(true)
			c, r := o.timing.Rates(o.OutputTokens)
			if o.Outcome != "success" || o.mixed || *o.TTFTMs != 1000 || *o.timing.MaxGapMs != 500 || *c != 6 || *r != 16 || o.durationMs == nil {
				t.Fatal(o, c, r)
			}
		})
	}
	for _, raw := range []string{
		`{"choices":[{"delta":{"tool_calls":[{}]}}]}`,
		`{"choices":[{"delta":{"reasoning_content":"thinking"}}]}`,
		`{"usage":{"completion_tokens_details":{"reasoning_tokens":17}}}`,
		`{"type":"response.function_call_arguments.delta"}`,
		`{"type":"content_block_start","content_block":{"type":"tool_use"}}`,
	} {
		o := Observation{}
		m := meter{obs: &o}
		m.consume([]byte(raw), true)
		if !o.mixed || o.TTFTMs != nil {
			t.Fatal(raw)
		}
	}
}

func TestLiveSpeedWindow(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "library.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { l.Close() }()
	t.Setenv("FS_EGRESS_FILE", "")
	create := func(id string) Connection {
		name := "FS_SPEED_" + strings.ToUpper(id)
		base := "https://" + id + ".invalid/v1"
		t.Setenv(name+"_BASE_URL", base)
		t.Setenv(name, "fixture-only")
		c, e := l.Change(ctx, "owner", id, id, Fields{Name: id, Format: Chat, BaseURL: base, Model: "shared", KeyRef: "env:" + name, Enabled: true}, false)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	a, b := create("a"), create("b")
	record := func(c Connection, cli string, n int64, outcome string, ttft int64, mixed bool) {
		tokens := n + 1
		duration := ttft + 1200
		o := Observation{Origin: "live", CallID: fmt.Sprint(n), Model: c.Model, ConnectionID: c.ID, Outcome: outcome, TTFTMs: &ttft, OutputTokens: &tokens, durationMs: &duration, mixed: mixed}
		o.complete(c, "")
		o.timing.Content(ttft, 5)
		o.timing.Content(ttft+1000, 4)
		for range 2 {
			if err := l.RecordInference(ctx, cli, o); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := int64(1); i <= 20; i++ {
		record(a, "opencode", i, "success", 1000, false)
	}
	record(a, "opencode", 21, "error", 1, false)
	record(a, "opencode", 22, "unknown", 1, false)
	record(a, "opencode", 23, "success", 1000, true)
	record(a, "deepseek", 1, "success", 3000, false)
	record(b, "opencode", 80, "success", 100, false)
	l.Close()
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := l.ModelMatrix(ctx)
	if err != nil {
		t.Fatal(err)
	}
	x := rows[0].Inference[1].Stats.Speed
	if x.Calls != 23 || x.Successes != 21 || x.Tokens.Samples != 20 || x.Tokens.Median != 10.5 || *x.Tokens.P95 != 19 || x.Chars.Samples != 21 || x.Chars.Median != 4 || x.TTFT.Median != 1000 || x.Duration.Median != 2200 || x.MaxGap.Median != 1000 || x.Tokens.LastAt.IsZero() {
		t.Fatal(x)
	}
	y := rows[1].Inference[0].Stats.Speed
	if y.TTFT.Median != 100 || y.TTFT.P95 != nil || rows[0].Inference[0].Stats.Speed.TTFT.Median != 3000 {
		t.Fatal(rows)
	}
	// The second target starts ten times sooner and generates faster.
	// Neither explicit selection nor route resolution may promote it.
	ids := []string{a.ID, b.ID}
	selected, err := l.Select(ctx, "opencode", ids)
	if err != nil || selected.ID != a.ID {
		t.Fatal(selected.ID, err)
	}
	route := Route{ID: "operator", Harness: "opencode", Connections: ids, FallbackOnLimit: true, MaxCalls: 3, TimeoutSeconds: 30}
	if _, err := l.ChangeRoute(ctx, "owner", "order", route, false); err != nil {
		t.Fatal(err)
	}
	_, plan, err := l.ResolveRoute(ctx, route.ID)
	if err != nil || len(plan) != 2 || plan[0].ID != a.ID {
		t.Fatal(plan, err)
	}
	for i := int64(24); i <= 123; i++ {
		record(a, "opencode", i, "success", 700, false)
	}
	var total int
	if err := l.db.QueryRow("SELECT count(*) FROM fs_pool_speed").Scan(&total); err != nil || total != 102 {
		t.Fatal(total, err)
	}
	a2, err := l.Change(ctx, "owner", "update", "a", a.Fields, false)
	if err != nil {
		t.Fatal(err)
	}
	record(a, "opencode", 124, "success", 600, false)
	record(a2, "opencode", 125, "success", 800, false)
	rows, err = l.ModelMatrix(ctx)
	if err != nil || len(rows[0].Inference) != 1 || rows[0].Inference[0].Stats.Speed.Calls != 1 || rows[0].Inference[0].Stats.Speed.TTFT.Median != 800 {
		t.Fatal(rows, err)
	}
}
