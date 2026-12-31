package worker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
)

func TestNativeTranscriptReplay(t *testing.T) {
	f, repo := queuedDelivery(t)
	dir := filepath.Dir(repo)
	profile := filepath.Join(dir, "contractor.yaml")
	data, err := os.ReadFile(profile)
	must(t, err)
	script := filepath.Join(dir, "forge-harness")
	const fixture = `#!/bin/sh
echo '{"type":"text","part":{"id":"m","type":"text","text":"Начало"}}'
echo '{"type":"tool_use","part":{"id":"c","type":"tool","tool":"write","state":{"status":"completed","output":"CANARY"}}}'
echo '{"type":"text","part":{"partID":"m","type":"text","text":"Готово","time":{"end":1}}}'
echo '{"type":"text","part":{"id":"m","type":"text","text":"Готово","time":{"end":1}}}'
echo '{"type":"text","part":{"id":"n","type":"text","text":"password=CANARY","time":{"end":4}}}'
echo '{"type":"reasoning","text":"CANARY"}'
echo '{"type":"text","part":{"id":"e","type":"text","text":"CANARY"}}' >&2
echo ACCEPT >answer.txt
`
	must(t, os.WriteFile(script, []byte(fixture), 0700))
	must(t, os.WriteFile(profile, []byte(strings.Replace(string(data), "argv: [/usr/bin/tee, -a, answer.txt]", "argv: ["+script+"]", 1)), 0600))
	gate := testGate{"gate", func(ctx context.Context, _ [4]string) ([]st.Receipt, error) { <-ctx.Done(); return nil, ctx.Err() }}
	f.open(t, gate)
	a := f.until(t, "delivering")
	lines := sessionProgress(t, f.w, a.SessionID)
	raw, _ := json.Marshal(lines)
	if len(lines) != 9 || lines[3]["text"] != "Готово" || lines[3]["agent"] != "OpenCode" || lines[3]["revision"] != "2" || lines[4]["text"] != "write" || lines[5]["text"] != "[redacted]" || lines[6]["eventId"] != "package" || strings.Contains(string(raw), "CANARY") {
		t.Fatalf("unexpected transcript (%d lines)", len(lines))
	}
	events, _, err := f.w.ports.Logs.Read(t.Context(), "site", a.Claim.AttemptID, "", 100)
	must(t, err)
	if len(events) != 2 {
		t.Fatal("agent content in execution log")
	}
	f.open(t, gate)
	if !reflect.DeepEqual(lines, sessionProgress(t, f.w, a.SessionID)) {
		t.Fatal("history changed after restart")
	}
}

func TestTranscriptBoundaries(t *testing.T) {
	w, err := Open(t.Context(), demoFixture(t, t.TempDir()), Ports{})
	must(t, err)
	defer w.Close()
	a := &attempt{Claim: ts.Claim{Key: ts.Key{ProjectID: "site"}, AttemptID: "a", WorkerID: "home"}, Started: time.Now().UTC(), Git: &gitJob{}}
	a.SessionID = a.sessionID()
	must(t, a.prepare(t.Context(), w))
	t.Setenv("UPSTREAM_FIXTURE", "opaque-canary")
	stream := a.transcript(w.ports.Sessions, []string{"UPSTREAM_FIXTURE"})
	for _, s := range []string{
		strings.Repeat("x", 1<<20) + "!", "{\"type\":\"final\",\"text\":\"opaque-canary\"}\n",
		`{"type":"item.completed","item":{"id":"x","type":"agent_message","text":"one"}}` + "\n",
		`{"type":"assistant","message":{"id":"x","role":"assistant","content":[{"type":"text","text":"two"}]}}` + "\n",
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"opaque-canary"}]}}` + "\n",
		`{"type":"text","text":"opaque-canary"}` + "\n",
		`{"type":"assistant","message":{"id":"a","role":"assistant","content":[{"type":"tool_use","id":"c","name":"Bash","input":"opaque-canary"}]}}` + "\n",
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","is_error":true,"content":"opaque-canary"}]}}` + "\n",
		`{"type":"item.completed","item":{"id":"y","type":"command_execution","exit_code":1,"aggregated_output":"opaque-canary"}}` + "\n",
		`{"type":"final","text":"opaque-`, `canary"}`,
	} {
		n, e := stream.Write([]byte(s))
		if e != nil || n != len(s) {
			t.Fatal(n, e)
		}
	}
	stream.finish()
	_, lines, err := w.ports.Sessions.Tail(t.Context(), "site", a.SessionID, 100)
	must(t, err)
	if !stream.gap.Load() || len(lines) != 6 || lines[1].Text != "one" || lines[2].Text != "two" ||
		lines[3].Text != "bash" || lines[3].Phase != "failed" || lines[3].Revision != 2 ||
		lines[4].Text != "execute" || lines[4].Phase != "failed" || lines[5].Text != "[redacted]" {
		t.Fatal("bad frame handling or disclosure")
	}
	a.Claim.AttemptID = "b"
	a.SessionID = a.sessionID()
	must(t, a.prepare(t.Context(), w))
	adapter := &lostProgress{SessionStorage: w.ports.Sessions}
	stream = a.transcript(adapter, nil)
	stream.put("Codex", "", "x", "message", "one", "complete")
	stream.finish()
	_, lines, err = w.ports.Sessions.Tail(t.Context(), "site", a.SessionID, 100)
	must(t, err)
	if len(lines) != 2 || lines[1].Text != "one" || adapter.calls != 1 || stream.gap.Load() || !stream.updated.Load() {
		t.Fatal("expected lost acknowledgement to be reconciled without a second write")
	}
}

type failedTranscriptWrite struct {
	st.SessionStorage
	calls int
}

func (s *failedTranscriptWrite) Upsert(ctx context.Context, line st.Line) error {
	s.calls++
	if line.EventID == "agent-10" {
		return context.DeadlineExceeded
	}
	return s.SessionStorage.Upsert(ctx, line)
}

func TestTranscriptContinuesAfterDroppedWrite(t *testing.T) {
	w, err := Open(t.Context(), demoFixture(t, t.TempDir()), Ports{})
	must(t, err)
	defer w.Close()
	a := &attempt{Claim: ts.Claim{Key: ts.Key{ProjectID: "site"}, AttemptID: "a", WorkerID: "home"}, Started: time.Now().UTC(), Git: &gitJob{}}
	a.SessionID = a.sessionID()
	must(t, a.prepare(t.Context(), w))
	store := &failedTranscriptWrite{SessionStorage: w.ports.Sessions}
	stream := a.transcript(store, nil)
	stream.put("OpenCode", "s", "a", "tool", "read", "complete")
	stream.put("OpenCode", "s", "b", "message", "continued", "complete")
	stream.finish()
	_, lines, err := store.Tail(t.Context(), "site", a.SessionID, 100)
	must(t, err)
	if !stream.gap.Load() || !stream.updated.Load() || len(lines) != 2 || lines[1].Text != "continued" || lines[1].Position != 11 || store.calls != 2 {
		t.Fatal("missing write must leave a warning and permit subsequent events", store.calls, len(lines))
	}
}
