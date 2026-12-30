package harness

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAdapterRequirements(t *testing.T) {
	c := fixture(t, "exit 0")
	c.Require = Capabilities{Delegation: true, BackgroundJobs: true, Compaction: true}
	for _, id := range []string{"opencode", "deepseek", "claude-code", "codex"} {
		c.ID = id
		if err := NewAdapter(c).Run(t.Context(), "test", nil, nil); err == nil {
			t.Errorf("%s silently ignored requirements", id)
		}
	}
	c.ID, c.Format = "opencode", chat
	c.StepTiers = map[string]string{"C": "B"}
	c.ContextTokens = 128000
	c.StepContextTokens = map[string]int64{"C": 64000}
	if caps := NewAdapter(c).Capabilities(); !caps.Delegation || !caps.Skills || !caps.BackgroundJobs || !caps.Compaction {
		t.Fatal(caps)
	}
	cmd, err := c.prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range cmd.Env {
		if raw, ok := strings.CutPrefix(entry, "OPENCODE_CONFIG_CONTENT="); ok {
			var config struct {
				Providers map[string]struct {
					Models map[string]struct{ Limit struct{ Context int64 } }
				}
				Compaction struct{ Background *bool }
			}
			if json.Unmarshal([]byte(raw), &config) != nil {
				t.Fatal("invalid configuration")
			}
			models := config.Providers["forge"].Models
			if models[c.Model].Limit.Context != 128000 || models["forge-tier-c"].Limit.Context != 64000 || config.Compaction.Background == nil || *config.Compaction.Background {
				t.Fatal("incorrect context windows or speculative compaction")
			}
			return
		}
	}
	t.Fatal("missing OpenCode configuration")
}

func TestAdvisorReconcile(t *testing.T) {
	for _, complete := range []bool{false, true} {
		var out bytes.Buffer
		events := advisorOutput{Writer: &out}
		for _, part := range []string{`{"type":"back`, `ground_wait"}` + "\n"} {
			_, _ = events.Write([]byte(part))
		}
		if complete {
			_, _ = events.Write([]byte(`{"type":"text","part":{"text":"actual"}}` + "\n"))
		}
		if err := events.reconcile("actual private-key", "private-key"); err != nil {
			t.Fatal(err)
		}
		if strings.Count(out.String(), "actual") != 1 || strings.Contains(out.String(), "private-key") || strings.Contains(out.String(), "forge-relay") == complete {
			t.Fatal("lost, duplicated or unredacted final answer")
		}
	}
}
