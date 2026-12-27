package runner

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestInspectionBoundary(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "data")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{0, 128 << 20, (128 << 20) + 1} {
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		old, err := Fingerprint(dir)
		if (err == nil) != (size <= 128<<20) {
			t.Fatal("cleanup cap changed")
		}
		got, err := InspectWorkspace(t.Context(), dir)
		if err != nil || got.Files != 1 || got.Bytes != size || got.SHA256 == "" || old != "" && old != got.SHA256 {
			t.Fatal(size, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := InspectWorkspace(ctx, dir); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestInspectionIdentity(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	write := func() {
		if err := os.WriteFile(p, []byte("same"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	before, err := InspectWorkspace(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(p, moved); err != nil {
		t.Fatal(err)
	}
	write()
	after, err := InspectWorkspace(t.Context(), dir)
	if err != nil || before.Identity == after.Identity {
		t.Fatal("file replacement", err)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := link(moved, p); err != nil {
			t.Fatal(err)
		}
		if _, err := InspectWorkspace(t.Context(), dir); err == nil {
			t.Fatal("accepted link")
		}
	}
}

func TestInspectionOwner(t *testing.T) {
	info, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !ownedEntry(info) {
		t.Fatal("own directory refused")
	}
	info.Sys().(*syscall.Stat_t).Uid++
	if ownedEntry(info) {
		t.Fatal("foreign owner accepted")
	}
}
