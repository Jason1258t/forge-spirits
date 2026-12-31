package preflight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReceiptBoundToInvocation(t *testing.T) {
	home := t.TempDir()
	token := strings.Repeat("a", 32)
	t.Setenv(TokenEnv, token)
	t.Setenv("HOME", home)
	Record()
	if !Matches(home, token) || Matches(home, strings.Repeat("b", 32)) {
		t.Fatal("receipt mismatch")
	}
	path := filepath.Join(home, file)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if Matches(home, token) {
		t.Fatal("public receipt")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, "other")
	if err := os.Link(path, other); err != nil {
		t.Fatal(err)
	}
	if Matches(home, token) {
		t.Fatal("hard link")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if Matches(home, token) {
		t.Fatal("symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"", token[:31], token + "\n", token + "private"} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		Record()
		if Matches(home, token) {
			t.Fatal("accepted or overwrote malformed receipt")
		}
	}
}

func TestDeadlineReceiptBoundToInvocation(t *testing.T) {
	home := t.TempDir()
	token := strings.Repeat("d", 32)
	t.Setenv(TokenEnv, token)
	t.Setenv("HOME", home)
	RecordDeadline()
	if !MatchesDeadline(home, token) || Matches(home, token) || MatchesDeadline(home, strings.Repeat("e", 32)) {
		t.Fatal("incorrect invocation or category")
	}
	path := filepath.Join(home, deadlineFile)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if MatchesDeadline(home, token) {
		t.Fatal("public receipt accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, file), path); err != nil {
		t.Fatal(err)
	}
	Record()
	if MatchesDeadline(home, token) {
		t.Fatal("symlink receipt accepted")
	}
}

func TestGatewayCallDeadlineReceiptBoundToInvocation(t *testing.T) {
	home := t.TempDir()
	token := strings.Repeat("c", 32)
	t.Setenv(TokenEnv, token)
	t.Setenv("HOME", home)
	RecordGatewayCallDeadline()
	if !MatchesGatewayCallDeadline(home, token) || Matches(home, token) || MatchesDeadline(home, token) || MatchesGatewayCallDeadline(home, strings.Repeat("d", 32)) {
		t.Fatal("incorrect invocation or category")
	}
	path := filepath.Join(home, gatewayDeadlineFile)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if MatchesGatewayCallDeadline(home, token) {
		t.Fatal("public receipt accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(home, "alias")); err != nil {
		t.Fatal(err)
	}
	if MatchesGatewayCallDeadline(home, token) {
		t.Fatal("hardlinked receipt accepted")
	}
}
