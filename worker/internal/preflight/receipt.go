// Package preflight carries a single diagnostic from the trusted harness.
// A receipt is bound to this invocation and never authorizes a retry.
package preflight

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const TokenEnv = "FS_PREFLIGHT_TOKEN"
const LibraryNotPrivate = "library_not_private"
const file = "library-not-private"
const deadlineFile = "harness-deadline"
const gatewayDeadlineFile = "relay-call-deadline"

var ErrLibraryNotPrivate = errors.New(LibraryNotPrivate)

// Record is called only on failure of the initial library open, before
// launching any agent CLI. Missing or partial evidence stays generic.
func Record() { record(file) }

// RecordDeadline confirms the trusted harness observed its own deadline.
// It carries no stderr, model guess, prompt or authorization to retry.
func RecordDeadline() { record(deadlineFile) }

// RecordGatewayCallDeadline carries only a confirmed relay-owned call expiry.
// It cannot authorize retry, failover or infer a provider-side outcome.
func RecordGatewayCallDeadline() { record(gatewayDeadlineFile) }

func record(name string) {
	token := os.Getenv(TokenEnv)
	home := os.Getenv("HOME")
	if len(token) != 32 || !filepath.IsAbs(home) {
		return
	}
	f, err := os.OpenFile(filepath.Join(home, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err = f.WriteString(token); err == nil {
		_ = f.Sync()
	}
}

func Matches(home, token string) bool { return matches(home, token, file) }

func MatchesDeadline(home, token string) bool { return matches(home, token, deadlineFile) }
func MatchesGatewayCallDeadline(home, token string) bool {
	return matches(home, token, gatewayDeadlineFile)
}

func matches(home, token, name string) bool {
	if len(token) != 32 {
		return false
	}
	f, err := os.OpenFile(filepath.Join(home, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode() != 0600 || st.Size() != int64(len(token)) {
		return false
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(token)+1)))
	return err == nil && string(got) == token
}
