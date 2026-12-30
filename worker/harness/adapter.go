package harness

import (
	"context"
	"errors"
	"io"
)

// Adapter describes one configured launch. Capabilities are properties of
// the configured route, not a probe of the binary or a grant of permissions.
type Adapter interface {
	Capabilities() Capabilities
	Run(context.Context, string, io.Writer, io.Writer) error
}

type Capabilities struct {
	Skills, Delegation, BackgroundJobs, Compaction bool
}

type cliAdapter struct{ config Config }
type openCodeAdapter struct{ config Config }

func NewAdapter(c Config) Adapter {
	if c.ID == "opencode" {
		return openCodeAdapter{c}
	}
	return cliAdapter{c}
}

func (a cliAdapter) Capabilities() Capabilities { return Capabilities{} }

func (a cliAdapter) Run(ctx context.Context, prompt string, out, diag io.Writer) error {
	return runCLI(ctx, a.config, prompt, out, diag)
}

func (c Config) checkCapabilities(have Capabilities) error {
	need := c.Require
	if (need.Skills || len(c.Skills) > 0) && !have.Skills ||
		(need.Delegation || len(c.StepTiers) > 0) && !have.Delegation ||
		need.BackgroundJobs && !have.BackgroundJobs ||
		need.Compaction && !have.Compaction {
		return errors.New("required harness capability unavailable on this route")
	}
	return nil
}
