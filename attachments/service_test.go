package attachments

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	st "forge.local/contracts/storage/v1"
	_ "modernc.org/sqlite"
)

type memory struct {
	obj     st.Object
	payload string
	posts   int
	missing bool
}

func (m *memory) PutIfAbsent(_ context.Context, o st.Object, r io.Reader) error {
	m.posts++
	b, _ := io.ReadAll(r)
	m.obj, m.payload = o, string(b)
	return io.ErrUnexpectedEOF
}
func (m *memory) Stat(_ context.Context, _, _ string) (st.Object, error) {
	if m.missing {
		return st.Object{}, io.EOF
	}
	return m.obj, nil
}
func (m *memory) Open(_ context.Context, o st.Object) (io.ReadCloser, error) {
	if o != m.obj {
		return nil, io.EOF
	}
	return io.NopCloser(strings.NewReader(m.payload)), nil
}

func TestIndependentService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "attachments.db")
	a, b := &memory{missing: true}, &memory{}
	var db *sql.DB
	open := func() *Service {
		var err error
		db, err = sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(db, map[string]st.BlobStore{"disk": a, "archive": b})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	ctx := t.Context()
	scope := Scope{"w", "dataset", "project"}
	upload := func(source string) (File, error) {
		data := []byte("standalone")
		return s.Put(ctx, scope, "u", "key", source, File{Name: "file.txt", Purpose: "notes", MediaType: "text/plain", SizeBytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, data)
	}
	if _, err := upload("disk"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	db.Close()
	s = open()
	defer db.Close()
	a.missing = false
	f, err := upload("archive")
	if err != nil || a.posts != 1 || b.posts != 0 || s.Verify(ctx, scope, "u", f) != nil {
		t.Fatal(f, err)
	}
	for _, other := range []Scope{{"w2", "dataset", "project"}, {"w", "d2", "project"}, {"w", "dataset", "p2"}} {
		if _, err := s.Open(ctx, other, f); !errors.Is(err, ErrDenied) {
			t.Fatal(other, err)
		}
	}
	if !errors.Is(s.Verify(ctx, scope, "other", f), ErrDenied) {
		t.Fatal("borrowed upload")
	}
	r, err := s.Open(ctx, scope, f)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "standalone" {
		t.Fatal(string(got), err)
	}
}
