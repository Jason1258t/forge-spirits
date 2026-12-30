package opencode

import (
	"encoding/json"
	"strings"
	"testing"
)

func message(role, id, text string) Message {
	b, _ := json.Marshal(text)
	return Message{Role: role, ID: id, Content: b}
}

func TestBackgroundReceipt(t *testing.T) {
	start := message("tool", "step", "The subagent is working in the background (sessionID: ses_A1).")
	wait := message("assistant", "", WaitText)
	const completed = `<background-result kind="subagent" sessionID="ses_A1" state="completed" description="test">done</background-result>`
	end := message("user", "", completed)
	turn := NewTurn("step", "subagent")
	if turn.Request([]Message{start}) != Wait {
		t.Fatal("launch is not completion")
	}
	for _, bad := range [][]Message{
		{start}, {start, end}, {start, wait, message("user", "", strings.ReplaceAll(completed, "ses_A1", "ses_B2"))},
		{start, wait, message("user", "", strings.ReplaceAll(completed, "completed", "error"))},
		{message("tool", "wrong", start.Text()), wait, end},
		{message("tool", "step", "done"), wait, end},
	} {
		copy := turn
		if copy.Request(bad) != Deny {
			t.Error("wrong receipt accepted")
		}
	}
	if turn.Request([]Message{start, wait, end}) != Run {
		t.Fatal("lost completion")
	}
	fast := NewTurn("step", "subagent")
	if fast.Request([]Message{start, end}) != Run {
		t.Fatal("fast completion lost")
	}
}

func TestCheckpointKeepsShell(t *testing.T) {
	turn := NewTurn("job", "shell")
	start := message("tool", "job", "Command moved to the background (shell ID: sh_A).")
	prompt := message("user", "", "You MUST summarize the conversation above into a structured summary")
	if turn.Request([]Message{start, prompt}) != Compact || !turn.Checkpoint("## Decisions\nOK") {
		t.Fatal("summary failed")
	}
	const cp = "<conversation-checkpoint>\n<summary>\n## Decisions\nOK\n</summary>\n</conversation-checkpoint>"
	checkpoint := message("user", "", cp)
	if turn.Request([]Message{message("user", "", strings.ReplaceAll(cp, "OK", "other"))}) != Deny {
		t.Fatal("unrelated summary")
	}
	if turn.Request([]Message{checkpoint}) != Wait {
		t.Fatal("lost pending job")
	}
	end := message("user", "", `<background-result kind="shell" id="sh_A" state="completed">done</background-result>`)
	if turn.Request([]Message{checkpoint, message("assistant", "", WaitText), end}) != Run {
		t.Fatal("job never resumed")
	}
}
