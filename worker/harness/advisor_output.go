package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"time"

	"forge.local/gateway/opencode"
)

// A short job can finish between OpenCode's last projection and its job
// check. In that case the CLI exits at background_wait without printing
// the final text. Track only the last event, never retain a transcript.
type advisorOutput struct {
	io.Writer
	partial           []byte
	waiting, oversize bool
}

func (w *advisorOutput) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		return n, err
	}
	for len(p) > 0 {
		line, rest, end := bytes.Cut(p, []byte{'\n'})
		p = rest
		if len(w.partial)+len(line) > 1<<20 {
			w.oversize = true
		}
		if !w.oversize {
			w.partial = append(w.partial, line...)
		}
		if !end {
			break
		}
		var event struct {
			Type string
			Part struct{ Text string }
		}
		if !w.oversize && json.Unmarshal(w.partial, &event) == nil {
			switch event.Type {
			case "background_wait":
				w.waiting = true
			case "text":
				w.waiting = event.Part.Text == opencode.WaitText
			}
		} else {
			w.waiting = false
		}
		w.partial = w.partial[:0]
		w.oversize = false
	}
	return n, nil
}

func (w *advisorOutput) reconcile(text, key string) error {
	if !w.waiting || text == "" || len(w.partial) != 0 || w.oversize {
		return nil
	}
	if key != "" {
		text = strings.ReplaceAll(text, key, "[REDACTED]")
	}
	return json.NewEncoder(w.Writer).Encode(map[string]any{
		"type": "text", "source": "forge-relay", "part": map[string]any{"type": "text", "id": "forge-advisor-final", "text": text, "time": map[string]int64{"end": time.Now().UnixMilli()}},
	})
}
