package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	st "forge.local/contracts/storage/v1"
)

// Native identifiers are local deduplication keys, never public IDs.
// stdout is untrusted NDJSON, not a log. The writer never blocks the CLI
// on a storage adapter and never forwards an unrecognized payload.
type transcript struct {
	base         st.Line
	secrets      []string
	buf          []byte
	dropping     bool
	written      int
	seen         map[partKey]st.Line
	queue        chan st.Line
	done         chan struct{}
	stop         context.CancelFunc
	updated, gap atomic.Bool
}

func (a *attempt) transcript(store st.SessionStorage, env []string) *transcript {
	c := a.Claim
	t := &transcript{
		base: st.Line{Event: st.Event{WorkerID: c.WorkerID, ProjectID: c.ProjectID, AttemptID: c.AttemptID}, SessionID: a.SessionID},
		seen: make(map[partKey]st.Line), queue: make(chan st.Line, 64), done: make(chan struct{}),
	}
	for _, key := range env {
		if v := os.Getenv(key); v != "" {
			t.secrets = append(t.secrets, v)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	t.stop = stop
	go func() {
		defer close(t.done)
		for line := range t.queue {
			if ctx.Err() != nil {
				t.gap.Store(true)
				return
			}
			op, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := store.Upsert(op, line)
			cancel()
			if err != nil && !transcriptSaved(ctx, store, line) {
				// Later events have independent identities. Keep consuming even
				// if this line could not be confirmed, without replaying it.
				t.gap.Store(true)
				continue
			}
			t.updated.Store(true)
		}
	}()
	return t
}

// A timeout may race a committed Upsert. The transcript has at most 500
// rows, so one bounded tail covers it and the contractor progress events.
func transcriptSaved(parent context.Context, store st.SessionStorage, want st.Line) bool {
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	session, lines, err := store.Tail(ctx, want.ProjectID, want.SessionID, 1001)
	if err != nil || session.SessionID != want.SessionID || session.ProjectID != want.ProjectID ||
		session.WorkerID != want.WorkerID || session.AttemptID != want.AttemptID {
		return false
	}
	for _, line := range lines {
		if line.EventID != want.EventID {
			continue
		}
		// Storage timestamps may be decoded in a different location.
		if !line.At.Equal(want.At) {
			return false
		}
		line.At = want.At
		return line == want
	}
	return false
}

func (t *transcript) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		head, tail, end := bytes.Cut(p, []byte{'\n'})
		if len(t.buf)+len(head) > 1<<20 {
			t.dropping = true
			t.gap.Store(true)
		}
		if !t.dropping {
			t.buf = append(t.buf, head...)
		}
		if end {
			if !t.dropping && len(t.buf) > 0 {
				t.parse(t.buf)
			}
			t.buf = t.buf[:0]
			t.dropping = false
		}
		p = tail
	}
	return n, nil
}

func (t *transcript) finish() {
	if len(t.buf) > 0 && !t.dropping {
		t.parse(t.buf)
	}
	close(t.queue)
	// Bound the entire drain as well as each write. A slow sink must
	// not consume a lease interval per queued event after the CLI exits.
	timer := time.AfterFunc(time.Second, t.stop)
	<-t.done
	timer.Stop()
	t.stop()
}

type nativeEvent struct {
	Type, Text string
	Part       struct {
		ID, PartID, Type, Text, Tool, SessionID string
		State                                   struct{ Status string }
		Time                                    struct{ End int64 }
	}
	Item struct {
		ID, Type, Text, Status string
		ExitCode               *int `json:"exit_code"`
	}
	Message struct {
		ID, Role string
		Content  []struct {
			Type, Text, Name, ID string
			ToolUseID            string `json:"tool_use_id"`
			IsError              bool   `json:"is_error"`
		}
	}
}

func (t *transcript) parse(b []byte) {
	var e nativeEvent
	if json.Unmarshal(b, &e) != nil {
		t.gap.Store(true)
		return
	}
	p := e.Part
	switch e.Type {
	case "text":
		if p.Type == "text" {
			phase := "complete"
			if p.Time.End == 0 {
				phase = "streaming"
			}
			id := p.ID
			if id == "" {
				id = p.PartID
			}
			t.put("OpenCode", p.SessionID, id, "message", p.Text, phase)
		}
	case "final":
		// DeepSeek repeats fragments in the final snapshot. Only expose
		// the complete message so split credentials cannot leak.
		t.put("DeepSeek", "", "final", "message", e.Text, "complete")
	case "tool_use":
		if p.Type != "tool" {
			return
		}
		phase := "streaming"
		switch p.State.Status {
		case "completed":
			phase = "complete"
		case "error", "failed":
			phase = "failed"
		}
		id := p.PartID
		if id == "" {
			id = p.ID
		}
		t.put("OpenCode", p.SessionID, id, "tool", p.Tool, phase)
	case "item.started", "item.completed", "item.failed":
		phase := "complete"
		if e.Type == "item.started" {
			phase = "streaming"
		}
		if e.Type == "item.failed" || e.Item.Status == "failed" || (e.Item.ExitCode != nil && *e.Item.ExitCode != 0) {
			phase = "failed"
		}
		switch e.Item.Type {
		case "agent_message":
			t.put("Codex", "", e.Item.ID, "message", e.Item.Text, phase)
		case "command_execution":
			t.put("Codex", "", e.Item.ID, "tool", "execute", phase)
		}
	case "user":
		// Claude Code wraps tool receipts in user events. Only the
		// outcome of a known call is eligible. Ignore all user text.
		if e.Message.Role != "user" {
			return
		}
		for _, block := range e.Message.Content {
			if block.Type != "tool_result" || block.ToolUseID == "" {
				continue
			}
			prior, ok := t.seen[partKey{"Claude Code", "", "tool", block.ToolUseID}]
			if !ok {
				continue
			}
			phase := "complete"
			if block.IsError {
				phase = "failed"
			}
			t.put("Claude Code", "", block.ToolUseID, "tool", prior.Text, phase)
		}
	case "assistant":
		if e.Message.Role != "assistant" {
			return
		}
		for i, block := range e.Message.Content {
			id := fmt.Sprintf("%s-%d", e.Message.ID, i)
			switch block.Type {
			case "text":
				t.put("Claude Code", "", id, "message", block.Text, "complete")
			case "tool_use":
				t.put("Claude Code", "", block.ID, "tool", strings.ToLower(block.Name), "streaming")
			}
		}
	}
}

type partKey struct{ agent, session, kind, id string }

func (t *transcript) put(agent, session, id, kind, text, phase string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if len(id) > 256 || len(session) > 256 || id == "" {
		t.gap.Store(true)
		return
	}
	if kind == "tool" {
		text = st.ToolLabel(text)
	} else {
		for _, secret := range t.secrets {
			if strings.Contains(text, secret) {
				text = "[redacted]"
				break
			}
		}
		if st.Sensitive(text) {
			text = "[redacted]"
		}
		if len(text) > 8192 {
			end := 8189
			for !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end] + "…"
		}
	}
	key := partKey{agent, session, kind, id}
	line, known := t.seen[key]
	if !known {
		if len(t.seen) >= 500 {
			t.gap.Store(true)
			return
		}
		line = t.base
		line.Position = 10 + uint64(len(t.seen))
		line.EventID = fmt.Sprintf("agent-%d", line.Position)
		line.At = time.Now().UTC()
		line.Kind, line.Agent = kind, agent
	} else if (line.Text == text && line.Phase == phase) || (line.Phase != "streaming" && phase == "streaming") {
		return
	}
	// Bound the entire snapshot even with six-byte JSON escaping.
	if t.written+len(text)-len(line.Text) > 1<<20 {
		t.gap.Store(true)
		return
	}
	t.written += len(text) - len(line.Text)
	line.Text, line.Phase = text, phase
	line.Revision++
	t.seen[key] = line
	select {
	case t.queue <- line:
	default:
		t.gap.Store(true)
	}
}
