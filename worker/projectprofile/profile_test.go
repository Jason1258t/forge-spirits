package projectprofile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func initial(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	check(t, os.Chmod(d, 0700))
	base := []byte(`{"revision":1}`)
	check(t, Prepare(d, Bundle{Receipt: base, Contractor: base, Delivery: base, Dispatch: base, Roster: base, Github: base}))
	if _, err := Open(d); err == nil {
		t.Fatal("unconfirmed registration exposed")
	}
	s, err := Pending(d)
	check(t, err)
	check(t, s.Activate())
	return d
}

func TestRevisionCrash(t *testing.T) {
	if phase := os.Getenv("FS_TEST_PROFILE_CHILD"); phase != "" {
		s, err := Open(".")
		check(t, err)
		if string(s.data.Receipt) != `{"revision":1}` {
			t.Fatal("missing crash-test fixture")
		}
		next := []byte(`{"revision":2}`)
		publish, err := s.Revision(next, next, next)
		check(t, err)
		if phase == "sealed" {
			check(t, publish.seal())
		}
		if phase == "published" {
			check(t, publish.Activate())
		}
		os.Exit(37)
	}
	dir := initial(t)
	for _, phase := range []string{"staged", "sealed", "published"} {
		binary, err := os.Executable()
		check(t, err)
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestRevisionCrash$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "FS_TEST_PROFILE_CHILD="+phase)
		var exit *exec.ExitError
		if data, err := cmd.CombinedOutput(); !errors.As(err, &exit) || exit.ExitCode() != 37 {
			t.Fatalf("%v %s", err, data)
		}
		selected, err := Open(dir)
		check(t, err)
		expected := []byte(`{"revision":1}`)
		if phase == "published" {
			expected = []byte(`{"revision":2}`)
		}
		for _, name := range []string{"receipt.json", "contractor.json", "dispatch.json"} {
			b, err := selected.Read(name)
			check(t, err)
			if string(b) != string(expected) {
				t.Fatalf("%s after %s: %s", name, phase, b)
			}
		}
		if !selected.Current() {
			t.Fatal("changed selector")
		}
		previous, err := selected.Previous()
		if phase != "published" && !os.IsNotExist(err) || phase == "published" && (err != nil || previous.Current() || string(previous.data.Receipt) != `{"revision":1}`) {
			t.Fatal("incorrect activated ancestry")
		}
	}
}

func TestCompetingRevisions(t *testing.T) {
	dir := initial(t)
	s, err := Open(dir)
	check(t, err)
	a, b := []byte(`{"candidate":"a"}`), []byte(`{"candidate":"b"}`)
	one, err := s.Revision(a, a, a)
	check(t, err)
	two, err := s.Revision(b, b, b)
	check(t, err)
	defer one.Close()
	defer two.Close()
	start := make(chan struct{})
	result := make(chan error, 2)
	for _, fn := range []func() error{one.Activate, two.Activate} {
		go func() { <-start; result <- fn() }()
	}
	close(start)
	if (<-result == nil) == (<-result == nil) || s.Current() {
		t.Fatal("expected exactly one winner")
	}
	if !errors.Is(one.Activate(), ErrInvalid) || !errors.Is(two.Activate(), ErrInvalid) {
		t.Fatal("published from a stale revision")
	}
	current, err := Open(dir)
	check(t, err)
	if string(current.data.Contractor) != string(current.data.Receipt) || string(current.data.Dispatch) != string(current.data.Receipt) {
		t.Fatal("mixed settings")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "READY"))
	check(t, err)
	if string(raw) == "v1\n" || len(raw) != 68 {
		t.Fatal("selector accepted by v1 reader")
	}
}

func TestRejectTampering(t *testing.T) {
	for _, name := range []string{"receipt.json", "contractor.json", "delivery.json", "dispatch.json", "roster.json", "github.json", "previous"} {
		t.Run(name, func(t *testing.T) {
			d := initial(t)
			s, err := Open(d)
			check(t, err)
			path := filepath.Join(s.Directory(), name)
			check(t, os.WriteFile(filepath.Join(d, name), []byte("{}"), 0600))
			reject := func() {
				t.Helper()
				if _, err := Open(d); !errors.Is(err, ErrInvalid) {
					t.Fatal("invalid revision or fallback accepted")
				}
			}
			check(t, os.Link(path, path+".hard"))
			reject()
			check(t, os.Remove(path+".hard"))
			check(t, os.Rename(path, path+".bak"))
			reject()
			check(t, os.Symlink(path+".bak", path))
			reject()
			check(t, os.Remove(path))
			check(t, os.WriteFile(path, []byte("{}"), 0600))
			reject()
		})
	}
}

func TestAttachInterrupted(t *testing.T) {
	for _, step := range []string{"work", "profile", "tampered", "collision"} {
		t.Run(step, func(t *testing.T) {
			dir, stage := t.TempDir(), t.TempDir()
			check(t, os.Chmod(dir, 0700))
			check(t, os.Chmod(stage, 0700))
			raw := []byte(`{"revision":1}`)
			b := Bundle{Receipt: raw, Contractor: raw, Delivery: raw, Dispatch: raw, Roster: raw}
			check(t, Prepare(stage, b))
			first, err := Pending(stage)
			check(t, err)
			work := filepath.Join(dir, "work.git")
			check(t, os.Mkdir(work, 0700))
			if step == "collision" {
				check(t, os.Mkdir(filepath.Join(stage, "work.git"), 0700))
				if err = first.Attach(dir, false); err == nil {
					t.Fatal("overwrote existing bare directory")
				}
				if _, err = Open(dir); !os.IsNotExist(err) {
					t.Fatal(err)
				}
				return
			}
			if step != "work" {
				dest := filepath.Join(dir, filepath.Base(first.Directory()))
				check(t, installNew(first.Directory(), dest))
				if step == "tampered" {
					check(t, os.WriteFile(filepath.Join(dest, "roster.json"), []byte("{}"), 0600))
				}
			}
			if _, err = Open(dir); !os.IsNotExist(err) {
				t.Fatal(err)
			}
			retry := t.TempDir()
			check(t, os.Chmod(retry, 0700))
			check(t, Prepare(retry, b))
			pending, err := Pending(retry)
			check(t, err)
			err = pending.Attach(dir, true)
			if step == "tampered" {
				if !errors.Is(err, ErrInvalid) {
					t.Fatal("corrupt snapshot accepted", err)
				}
				if _, err = Open(dir); !os.IsNotExist(err) {
					t.Fatal(err)
				}
				return
			}
			check(t, err)
			ready, err := Open(dir)
			check(t, err)
			if ready.id != first.id || !ready.Current() {
				t.Fatal("wrong snapshot")
			}
			if err = pending.Attach(dir, true); err == nil {
				t.Fatal("replaced READY")
			}
		})
	}
}
