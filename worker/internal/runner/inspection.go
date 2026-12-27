package runner

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// Inspection never authorizes cleanup. Keep the content digest compatible
// with Fingerprint for recovery intents saved by older workers.
type Inspection struct {
	SHA256, Identity string
	Files            int
	Bytes            int64
}

var ErrInspectionLimit = errors.New("workspace entry or depth limit")
var errChanged = errors.New("unsafe or changed workspace")

func sameEntry(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) &&
		changeTime(a.Sys().(*syscall.Stat_t)) == changeTime(b.Sys().(*syscall.Stat_t)) && ownedEntry(b)
}

func ownedEntry(info os.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	return st.Uid == uint32(os.Geteuid()) && (info.IsDir() || info.Mode().IsRegular() && st.Nlink == 1)
}

// InspectWorkspace streams one bounded chunk at a time under a caller deadline.
// Pin the root, reject links and check each opened descriptor against Lstat.
// Recheck the namespace after hashing, including files read early in the scan.
func InspectWorkspace(ctx context.Context, path string) (Inspection, error) {
	var out Inspection
	initial, err := os.Lstat(path)
	if err != nil || !initial.IsDir() || !ownedEntry(initial) {
		return Inspection{}, errChanged
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return Inspection{}, err
	}
	defer root.Close()
	h, identity := sha256.New(), sha256.New()
	buf := make([]byte, 128<<10)
	const maxEntries = 100000
	remaining := maxEntries
	type entry struct {
		name string
		info os.FileInfo
	}
	var seen []entry
	var walk func(string, int) error
	walk = func(name string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > 128 {
			return ErrInspectionLimit
		}
		info, err := root.Lstat(name)
		if err != nil || !ownedEntry(info) || depth == 0 && !sameEntry(initial, info) {
			return errChanged
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !sameEntry(info, actual) {
			return errChanged
		}
		seen = append(seen, entry{name, info})
		st := info.Sys().(*syscall.Stat_t)
		fmt.Fprintf(identity, "%d %d %d %d %d\n", st.Dev, st.Ino, st.Gid, info.ModTime().UnixNano(), changeTime(st))
		fmt.Fprintf(h, "%q %d %d\n", filepath.Join(path, name), info.Mode(), info.Size())
		if info.IsDir() {
			names, err := f.Readdirnames(remaining + 1)
			if err != nil && err != io.EOF {
				return err
			}
			remaining -= len(names)
			if remaining < 0 {
				return ErrInspectionLimit
			}
			slices.Sort(names)
			for _, child := range names {
				if err := walk(filepath.Join(name, child), depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		for left := info.Size(); left > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := io.ReadFull(f, buf[:min(left, int64(len(buf)))])
			if err != nil {
				return err
			}
			h.Write(buf[:n])
			left -= int64(n)
		}
		out.Files++
		out.Bytes += info.Size()
		return nil
	}
	if err := walk(".", 0); err != nil {
		return Inspection{}, err
	}
	for _, item := range seen {
		if err := ctx.Err(); err != nil {
			return Inspection{}, err
		}
		info, err := root.Lstat(item.name)
		if err != nil || !sameEntry(item.info, info) {
			return Inspection{}, errChanged
		}
	}
	last, err := os.Lstat(path)
	if err != nil || !sameEntry(initial, last) {
		return Inspection{}, errChanged
	}
	out.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
	out.Identity = fmt.Sprintf("%x", identity.Sum(nil))
	return out, nil
}
