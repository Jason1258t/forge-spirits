package runner

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forge.local/gateway"
)

// Real forge-harness, a disposable CLI and a loopback provider. A successful
// first response triggers one workspace effect, then a refusal on continuation.
func TestHarnessLimitAfterEffect(t *testing.T) {
	if _, err := os.Stat("/usr/bin/curl"); err != nil {
		t.Skip("requires curl")
	}
	p := fixture(t)
	root := t.TempDir()
	harness := filepath.Join(root, "forge-harness")
	cmd := exec.Command("go", "build", "-o", harness, "../../cmd/forge-harness")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-secret" {
			t.Error("wrong request")
		}
		if posts.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"type\":\"message_stop\"}\n\n"))
			return
		}
		w.Header().Set("Retry-After", "75600")
		w.WriteHeader(429)
		w.Write([]byte(`{"error":{"message":"Free capacity is full. fixture-private"}}`))
	}))
	defer server.Close()
	t.Setenv("UPSTREAM_BASE_URL", server.URL)
	t.Setenv("UPSTREAM", "fixture-secret")
	db := filepath.Join(root, "library.db")
	l, err := gateway.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Change(t.Context(), "owner", "add", "local", gateway.Fields{Name: "local", Format: gateway.Messages, BaseURL: server.URL, KeyRef: "env:UPSTREAM", Model: "demo", Enabled: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	cli := filepath.Join(root, "cli")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
set -eu
echo launched > "$PWD/../home/cli-started"
test -z "${FS_LIMIT_RECEIPT-}${FS_PREFLIGHT_TOKEN-}"
call() {
 /usr/bin/curl -q -fsS --max-time 4 -o /dev/null -H "x-api-key: $ANTHROPIC_API_KEY" --data '{"model":"demo"}' "$ANTHROPIC_BASE_URL/v1/messages"
}
call
echo preserved >> file.txt
call
`), 0700); err != nil {
		t.Fatal(err)
	}
	p.Argv = []string{harness, "-binary", cli, "-db", db, "-connection", "local", "-harness", "claude-code", "-timeout", "10s", "-max-calls", "3"}
	p.EnvAllow = []string{"UPSTREAM", "UPSTREAM_BASE_URL"}
	t.Run("private library", func(t *testing.T) {
		if err := os.Chmod(db, 0644); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Chmod(db, 0600); err != nil {
				t.Fatal(err)
			}
		}()
		root := t.TempDir()
		result := p.Execute(t.Context(), root, []byte("fixture"))
		if posts.Load() != 0 || result.SHA256 != "" || result.Limit != nil {
			t.Fatal(result, posts.Load())
		}
		if _, err := os.Stat(filepath.Join(root, "home", "cli-started")); !os.IsNotExist(err) {
			t.Fatal("CLI launched", err)
		}
		if result.Reason != "library_not_private" {
			t.Fatal(result.Reason)
		}
	})
	t.Run("forged refusal", func(t *testing.T) {
		fake := filepath.Join(root, "fake")
		if err := os.WriteFile(fake, []byte(`#!/bin/sh
set -eu
printf %032d 0 > "$PWD/../home/library-not-private"
echo 'library requires private file (0600) fixture-secret' >&2
exit 1
`), 0700); err != nil {
			t.Fatal(err)
		}
		forged := p
		forged.Argv = append([]string{}, p.Argv...)
		forged.Argv[2] = fake
		root := t.TempDir()
		result := forged.Execute(t.Context(), root, []byte("fixture"))
		if _, err := os.Stat(filepath.Join(root, "home", "library-not-private")); err != nil {
			t.Fatal(err)
		}
		if result.Reason != "contractor_failed" || posts.Load() != 0 {
			t.Fatal(result, posts.Load())
		}
	})
	t.Run("inner deadline versus ordinary exit", func(t *testing.T) {
		for _, tc := range []struct {
			name, command, timeout string
			want                   Diagnostic
		}{
			{"inner deadline", "exec /bin/sleep 10", "700ms", HarnessDeadline},
			{"ordinary exit", "exit 7", "10s", ContractorExit},
			{"output validation", "exit 0", "10s", OutputValidation},
			{"forged deadline", `printf %032d 0 > "$PWD/../home/harness-deadline"; exit 1`, "10s", ContractorExit},
		} {
			t.Run(tc.name, func(t *testing.T) {
				script := filepath.Join(t.TempDir(), "cli")
				if err := os.WriteFile(script, []byte("#!/bin/sh\n"+tc.command+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
				q := p
				q.Argv = append([]string{}, p.Argv...)
				q.Argv[2], q.Argv[len(q.Argv)-3] = script, tc.timeout
				got := q.Execute(t.Context(), t.TempDir(), []byte("fixture"))
				reason := "contractor_failed"
				if tc.want == OutputValidation {
					reason = "unsafe_changes"
				}
				if got.Reason != reason || got.Diagnostic != tc.want || got.Limit != nil || got.SHA256 != "" || posts.Load() != 0 {
					t.Fatal(got, posts.Load())
				}
			})
		}
	})
	work := t.TempDir()
	start := time.Now()
	result := p.Execute(t.Context(), work, []byte("fixture"))
	if result.Reason != "gateway_limit" || result.Limit == nil || result.Limit.Calls != 2 || result.Limit.Reason != "free_capacity_full" || result.Limit.RetryAfter.Before(start.Add(21*time.Hour)) || posts.Load() != 2 || result.SHA256 != "" {
		t.Fatal(result, result.Limit, posts.Load())
	}
	next := p.Execute(t.Context(), t.TempDir(), []byte("fixture"))
	if next.Reason != "gateway_limit" || next.Limit == nil || next.Limit.Calls != 0 || !next.Limit.RetryAfter.Equal(result.Limit.RetryAfter) || posts.Load() != 2 {
		t.Fatal("early retry", next, posts.Load())
	}
	b, err := os.ReadFile(filepath.Join(work, "work", "file.txt"))
	if err != nil || strings.Count(string(b), "preserved") != 1 {
		t.Fatal("lost or replayed effect", err)
	}
	l, err = gateway.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, err = l.Select(t.Context(), "claude-code", []string{"local"})
	var limit *gateway.Limit
	if !errors.As(err, &limit) || limit.Reason != "free_capacity_full" || !limit.RetryAfter.Equal(result.Limit.RetryAfter) {
		t.Fatal("lost cooldown", err)
	}
	if raw, err := os.ReadFile(db); err != nil || strings.Contains(string(raw), "fixture-private") {
		t.Fatal("raw response persisted", err)
	}
}

func TestInvalidLimitReceipt(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "gateway-limit.json")
	for _, body := range []string{`{"Reason":"wake_limit"}`, `{"Reason":"private","RetryAfter":"2026-01-01T00:00:00Z"}`, `{"Reason":"sybil_not_live","Calls":2}`, strings.Repeat("x", 513)} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if ReadLimit(root) != nil {
			t.Fatal("invalid receipt accepted")
		}
	}
	if err := os.WriteFile(path, []byte(`{"Reason":"sybil_not_live","Calls":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if l := ReadLimit(root); l == nil || l.Reason != "sybil_not_live" {
		t.Fatal("lost preflight refusal")
	}
}

// A trusted harness fixture writes the invocation's token. A counterfeit CLI
// receipt with no token cannot claim a relay timeout, nor can a non-harness.
func TestGatewayCallDeadlineDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, binary, body string
		want               Diagnostic
	}{
		{"matched receipt", "forge-harness", `umask 077; printf '%s' "$FS_PREFLIGHT_TOKEN" > "$HOME/relay-call-deadline"; exit 1`, GatewayCallDeadline},
		{"forged receipt", "forge-harness", `umask 077; printf '%032d' 0 > "$HOME/relay-call-deadline"; exit 1`, ContractorExit},
		{"other executable", "other", `umask 077; printf '%032d' 0 > "$HOME/relay-call-deadline"; exit 1`, ContractorExit},
		{"ordinary text", "forge-harness", `echo gateway_call_deadline >&2; exit 1`, ContractorExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture(t)
			bin := filepath.Join(t.TempDir(), tc.binary)
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+tc.body+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			p.Argv = []string{bin}
			r := p.Execute(t.Context(), t.TempDir(), []byte("fixture"))
			if r.Reason != "contractor_failed" || r.Diagnostic != tc.want || r.Limit != nil || r.SHA256 != "" || r.Seal != "" {
				t.Fatal(r)
			}
		})
	}
}
