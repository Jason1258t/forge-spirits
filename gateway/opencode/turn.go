// Package opencode translates native OpenCode messages for the step relay.
// It owns no routes, credentials, call budgets or task state.
package opencode

import (
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strings"
)

type Action uint8

const (
	Deny Action = iota
	Run
	Wait
	Compact
)

// A local, visible yield avoids OpenCode retrying an empty assistant turn.
// Never infer completion from this text. Only the matching native result
// can release the turn, and the child must have finished at the relay.
const WaitText = "[Forge Spirits] Waiting for background result."
const WaitStream = "data: " + `{"choices":[{"index":0,"delta":{"role":"assistant","content":"` + WaitText + `"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"

type Message struct {
	Role    string
	Content json.RawMessage
	ID      string `json:"tool_call_id"`
}

func (m Message) Text() string {
	var text string
	_ = json.Unmarshal(m.Content, &text)
	return text
}

type Turn struct {
	id, name, job string
	waited        bool
	checkpoint    [32]byte
}

var (
	subagentStarted = regexp.MustCompile(`^The subagent is working in the background \(sessionID: (ses_[A-Za-z0-9]{1,128})\)\.`)
	shellStarted    = regexp.MustCompile(`^Command moved to the background \(shell ID: (sh_[A-Za-z0-9]{1,128})\)\.`)
)

func (t *Turn) Request(messages []Message) Action {
	if t.id == "" {
		return Run
	}
	if len(messages) == 0 {
		return Deny
	}
	last := messages[len(messages)-1]
	summary := last.Role == "user" && (strings.HasPrefix(last.Text(), "You MUST summarize the conversation above into a structured summary") || strings.HasPrefix(last.Text(), "Update the existing checkpoint in the conversation above into one consolidated summary."))
	if summary {
		messages = messages[:len(messages)-1]
	}
	if len(messages) == 0 {
		return Deny
	}
	// The native notification may arrive together with the tool receipt,
	// or after OpenCode has yielded the assistant turn.
	result := ""
	if m := messages[len(messages)-1]; m.Role == "user" && strings.HasPrefix(m.Text(), "<background-result ") {
		result = m.Text()
		messages = messages[:len(messages)-1]
	}
	if t.waited {
		if len(messages) == 0 || result == "" {
			return Deny
		}
		if m := messages[len(messages)-1]; m.Role != "assistant" || m.Text() != WaitText {
			return Deny
		}
		messages = messages[:len(messages)-1]
	}
	if len(messages) == 0 {
		return Deny
	}
	receipt := messages[len(messages)-1]
	if t.checkpoint != ([32]byte{}) {
		// A checkpoint replaces the tool history. Only accept the summary we
		// actually delivered for this turn, after checking the original receipt.
		text := receipt.Text()
		_, body, ok := strings.Cut(text, "\n<summary>\n")
		content, _, end := strings.Cut(body, "\n</summary>")
		if receipt.Role != "user" || !strings.HasPrefix(text, "<conversation-checkpoint>\n") || !ok || !end || sha256.Sum256([]byte(strings.TrimSpace(content))) != t.checkpoint {
			return Deny
		}
	} else {
		if receipt.Role != "tool" || receipt.ID != t.id {
			return Deny
		}
		var match []string
		switch t.name {
		case "subagent":
			match = subagentStarted.FindStringSubmatch(receipt.Text())
		case "shell":
			match = shellStarted.FindStringSubmatch(receipt.Text())
		}
		if match != nil {
			if t.job != "" && t.job != match[1] {
				return Deny
			}
			t.job = match[1]
		} else if t.job != "" {
			return Deny
		}
	}
	if result != "" {
		attr := "id"
		if t.name == "subagent" {
			attr = "sessionID"
		}
		if t.job == "" || !strings.HasPrefix(result, `<background-result kind="`+t.name+`" `+attr+`="`+t.job+`" state="completed"`) || !strings.HasSuffix(result, "</background-result>") {
			return Deny
		}
		t.job = ""
	}
	if summary {
		t.waited = false
		return Compact
	}
	if t.job != "" {
		t.waited = true
		return Wait
	}
	return Run
}

// NewTurn binds a single accepted tool call to its receipt.
func NewTurn(id, name string) Turn { return Turn{id: id, name: name} }

// Checkpoint retains only the digest of the summary delivered for this turn.
func (t *Turn) Checkpoint(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	t.checkpoint = sha256.Sum256([]byte(text))
	return true
}
