package worker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
)

// A command ID belongs to an external caller and need not be a random ID.
// Keep only its digest for correlation. No raw intent, body, paths or source
// credentials enter the process exit diagnostic. The phase describes the
// attempted write, not proof that its effect has committed.
type checkpointOrigin struct{ source, phase, commandSHA string }

func commandCheckpoint(id, phase string) checkpointOrigin {
	return checkpointOrigin{source: "control_checkpoint", phase: phase, commandSHA: fmt.Sprintf("%x", sha256.Sum256([]byte(id)))}
}

// This wrapper is for the process exit only. The original error remains
// available to errors.Is/As; Local, Lookup, fault state and receipts retain
// their prior behavior. Do not copy an arbitrary nested error's string into
// a new diagnostic (it might contain private source details).
type runDeadline struct {
	cause  error
	epoch  string
	origin checkpointOrigin
}

func (e *runDeadline) Error() string {
	return fmt.Sprintf("worker run deadline: epoch=%s source=%s checkpoint_phase=%s command_sha256=%s: %s", e.epoch, e.origin.source, e.origin.phase, e.origin.commandSHA, context.DeadlineExceeded)
}

func (e *runDeadline) Unwrap() error { return e.cause }

// Called while the supervisor owns mu. A checkpoint fault forces tick to
// stop; do not attribute an unrelated tick deadline to a previous command.
func (w *Worker) describeRunDeadline(err error) error {
	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	origin := checkpointOrigin{source: "tick", phase: "none"}
	if w.fault != nil {
		origin = w.faultOrigin
		if origin.source == "" {
			origin = checkpointOrigin{source: "checkpoint", phase: "unspecified"}
		}
	}
	if origin.commandSHA == "" {
		origin.commandSHA = "none"
	}
	return &runDeadline{cause: err, epoch: w.epoch, origin: origin}
}
