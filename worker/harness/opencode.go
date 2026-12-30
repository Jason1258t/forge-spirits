package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func openCodeModel(name string, window int64) map[string]any {
	model := map[string]any{"name": name}
	if window > 0 {
		model["limit"] = map[string]int64{"context": window}
	}
	return model
}

func (c Config) openCodeCommand(profile string, env []string) ([]string, []string, error) {
	for name, body := range c.Skills {
		if !skillName.MatchString(name) || len(body) > 1<<20 || strings.TrimSpace(body) == "" {
			return nil, nil, errors.New("invalid OpenCode skill")
		}
		dir := filepath.Join(profile, "config", "opencode", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			return nil, nil, err
		}
	}
	provider := map[string]string{chat: "openai-compatible", responses: "openai-compatible/responses", messages: "anthropic-compatible"}[c.Format]
	endpoint := c.BaseURL
	if c.Format == messages {
		endpoint += "/v1"
	}
	agents := map[string]any{"title": map[string]bool{"disabled": true}}
	models := map[string]any{c.Model: openCodeModel(c.Model, c.ContextTokens)}
	if len(c.StepTiers) > 0 {
		if err := profiles(c.StepTiers, c.StepContextTokens, agents, models); err != nil {
			return nil, nil, err
		}
	}
	config := map[string]any{
		"agents": agents,
		"providers": map[string]any{"forge": map[string]any{
			"name": "Forge Spirits", "env": []string{"FS_HARNESS_KEY"}, "package": "@opencode/ai/providers/" + provider,
			"settings": map[string]string{"baseURL": endpoint},
			"models":   models,
		}},
	}
	// Do not race a speculative summary against a pending tool receipt.
	// Foreground compaction still runs when the known window fills.
	if c.ContextTokens > 0 || len(c.StepContextTokens) > 0 {
		config["compaction"] = map[string]bool{"background": false}
	}
	// OpenCode exposes its built-in subagents even with no custom agents.
	if len(c.StepTiers) == 0 {
		config["permissions"] = []map[string]string{{"action": "subagent", "resource": "*", "effect": "deny"}}
	}
	data, err := json.Marshal(config)
	if err != nil {
		return nil, nil, err
	}
	env = append(env, "FS_HARNESS_KEY="+c.APIKey, "OPENCODE_CONFIG_CONTENT="+string(data), "OPENCODE_DISABLE_MODELS_FETCH=true", "OPENCODE_DISABLE_PROJECT_CONFIG=true", "OPENCODE_DISABLE_AUTOUPDATE=true")
	args := []string{"run", "--standalone", "--format", "json", "--title", "Forge Spirits", "--model", "forge/" + c.Model}
	if len(c.StepTiers) > 0 {
		args = append(args, "--agent", "forge-advisor")
	}
	return args, env, nil
}

func (a openCodeAdapter) Capabilities() Capabilities {
	c := a.config
	steps := c.Format == chat && len(c.StepTiers) > 0
	// Required automatic compaction needs a known window on every profile.
	compact := c.ContextTokens > 0
	for tier := range c.StepTiers {
		compact = compact && c.StepContextTokens[tier] > 0
	}
	return Capabilities{Skills: true, Delegation: steps, BackgroundJobs: steps, Compaction: compact}
}

func (a openCodeAdapter) Run(ctx context.Context, prompt string, out, diag io.Writer) error {
	c := a.config
	if len(c.StepTiers) == 0 || out == nil || c.AdvisorReply == nil {
		return runCLI(ctx, c, prompt, out, diag)
	}
	events := advisorOutput{Writer: out}
	if err := runCLI(ctx, c, prompt, &events, diag); err != nil {
		return err
	}
	if events.waiting && ctx.Err() == nil {
		return events.reconcile(c.AdvisorReply(), c.APIKey)
	}
	return nil
}
