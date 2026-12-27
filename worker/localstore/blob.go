package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	st "forge.local/contracts/storage/v1"
	"io"
	"os"
	"path/filepath"
)

type Blobs struct {
	Directory string
	pinned    os.FileInfo
}

// ExistingBlobs refuses to recreate a missing private volume or silently
// switch to a different directory after a mount change.
func ExistingBlobs(dir string) (Blobs, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return Blobs{}, errors.New("attachment directory must exist and be private (0700)")
	}
	return Blobs{Directory: dir, pinned: info}, nil
}

func (b Blobs) checkVolume() error {
	if b.pinned == nil {
		return nil
	}
	current, err := os.Lstat(b.Directory)
	if err != nil || !os.SameFile(b.pinned, current) || !current.IsDir() || current.Mode().Perm() != 0700 {
		return errors.New("private attachment directory unavailable")
	}
	return nil
}

var _ st.BlobStore = Blobs{}

func (b Blobs) path(p, id string) string {
	return filepath.Join(b.Directory, fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s%s", len(p), p, id)))))
}
func digest(ctx context.Context, r io.Reader) (int64, string, error) {
	h := sha256.New()
	n, e := io.Copy(h, r)
	if e == nil {
		e = ctx.Err()
	}
	return n, hex.EncodeToString(h.Sum(nil)), e
}
func (b Blobs) PutIfAbsent(ctx context.Context, o st.Object, r io.Reader) error {
	if o.SizeBytes < 0 || o.ProjectID == "" || o.ArtifactID == "" {
		return ErrMismatch
	}
	if b.pinned == nil {
		if e := os.MkdirAll(b.Directory, 0700); e != nil {
			return e
		}
	} else if e := b.checkVolume(); e != nil {
		return e
	}
	f, e := os.CreateTemp(b.Directory, ".part-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, sum, e := digest(ctx, io.TeeReader(io.LimitReader(r, o.SizeBytes+1), f))
	if e != nil {
		return e
	}
	if n != o.SizeBytes || sum != o.SHA256 {
		return ErrMismatch
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = os.Link(f.Name(), b.path(o.ProjectID, o.ArtifactID)); e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	dir, e := os.Open(b.Directory)
	if e != nil {
		return e
	}
	defer dir.Close()
	if e = dir.Sync(); e != nil {
		return e
	}
	actual, e := b.Stat(ctx, o.ProjectID, o.ArtifactID)
	if e != nil {
		return e
	}
	if actual != o {
		return ErrMismatch
	}
	return nil
}
func (b Blobs) Stat(ctx context.Context, p, id string) (o st.Object, e error) {
	if e = b.checkVolume(); e != nil {
		return
	}
	f, e := os.Open(b.path(p, id))
	if e != nil {
		return
	}
	defer f.Close()
	o.ProjectID = p
	o.ArtifactID = id
	o.SizeBytes, o.SHA256, e = digest(ctx, f)
	return
}
func (b Blobs) Open(ctx context.Context, o st.Object) (io.ReadCloser, error) {
	if e := b.checkVolume(); e != nil {
		return nil, e
	}
	f, e := os.Open(b.path(o.ProjectID, o.ArtifactID))
	if e != nil {
		return nil, e
	}
	n, sum, e := digest(ctx, f)
	if e == nil && (n != o.SizeBytes || sum != o.SHA256) {
		e = ErrMismatch
	}
	if e == nil {
		_, e = f.Seek(0, 0)
	}
	if e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}

// Volume resolves an existing private directory at operation time. The
// worker may deploy it after the backend has started. Never create it here.
type Volume struct{ Directory string }

func (v Volume) PutIfAbsent(ctx context.Context, o st.Object, r io.Reader) error {
	b, e := ExistingBlobs(v.Directory)
	if e != nil {
		return e
	}
	return b.PutIfAbsent(ctx, o, r)
}
func (v Volume) Stat(ctx context.Context, p, id string) (st.Object, error) {
	b, e := ExistingBlobs(v.Directory)
	if e != nil {
		return st.Object{}, e
	}
	return b.Stat(ctx, p, id)
}
func (v Volume) Open(ctx context.Context, o st.Object) (io.ReadCloser, error) {
	b, e := ExistingBlobs(v.Directory)
	if e != nil {
		return nil, e
	}
	return b.Open(ctx, o)
}
