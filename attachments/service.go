// Package attachments stores immutable private files. A caller supplies the
// authenticated worker, dataset, project and principal, never a storage URL.
package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	st "forge.local/contracts/storage/v1"
	"github.com/google/uuid"
)

const MaxBytes = 8 << 20
const lease = 24 * time.Hour

var (
	ErrUnknown     = errors.New("upload unconfirmed")
	ErrInvalid     = errors.New("invalid file")
	ErrDenied      = errors.New("file outside scope")
	ErrReuse       = errors.New("upload intent conflict")
	ErrQuota       = errors.New("upload quota exceeded")
	ErrExpired     = errors.New("staging lease expired")
	ErrUnavailable = errors.New("storage unavailable")
	sourceName     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

type File struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Purpose   string `json:"purpose"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

type Scope struct{ Worker, Authority, Project string }

type Service struct {
	db     *sql.DB
	stores map[string]st.BlobStore
}

// New borrows a SQLite handle. Only receipts and quota counters go to SQL.
func New(db *sql.DB, stores map[string]st.BlobStore) (*Service, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	for name, store := range stores {
		if !sourceName.MatchString(name) || store == nil {
			return nil, ErrInvalid
		}
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS attachment_uploads(
 worker TEXT NOT NULL,authority TEXT NOT NULL, project TEXT NOT NULL, actor TEXT NOT NULL, intent TEXT NOT NULL,
 artifact TEXT PRIMARY KEY, fingerprint BLOB NOT NULL, size INTEGER NOT NULL, started INTEGER NOT NULL,
 UNIQUE(worker,authority,actor,intent));
 CREATE INDEX IF NOT EXISTS attachment_quota ON attachment_uploads(worker,authority,project,started);`)
	if err != nil {
		return nil, err
	}
	return &Service{db, maps.Clone(stores)}, nil
}

func (f File) object(project string) st.Object {
	return st.Object{ProjectID: project, ArtifactID: f.ID, SizeBytes: f.SizeBytes, SHA256: f.SHA256}
}
func (f File) fingerprint() []byte { b, _ := json.Marshal(f); h := sha256.Sum256(b); return h[:] }
func (s *Service) source(id string) st.BlobStore {
	rest, ok := strings.CutPrefix(id, "upload.")
	name, _, found := strings.Cut(rest, ".")
	if !ok || !found {
		return nil
	}
	return s.stores[name]
}

func (s *Service) reserve(ctx context.Context, scope Scope, actor, key, target string, f *File) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var project string
	var digest []byte
	err = tx.QueryRowContext(ctx, "SELECT project,artifact,fingerprint FROM attachment_uploads WHERE worker=? AND authority=? AND actor=? AND intent=?", scope.Worker, scope.Authority, actor, key).Scan(&project, &f.ID, &digest)
	if err == nil {
		if project != scope.Project || !bytes.Equal(digest, f.fingerprint()) {
			return false, ErrReuse
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if s.stores[target] == nil {
		return false, ErrUnavailable
	}
	now := time.Now()
	var count, size int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0) FROM attachment_uploads WHERE worker=? AND authority=? AND project=? AND started>?", scope.Worker, scope.Authority, scope.Project, now.Add(-lease).Unix()).Scan(&count, &size); err != nil {
		return false, err
	}
	if count >= 512 || size+f.SizeBytes > 128<<20 {
		return false, ErrQuota
	}
	f.ID = "upload." + target + "." + uuid.NewString()
	if _, err = tx.ExecContext(ctx, "INSERT INTO attachment_uploads(worker,authority,project,actor,intent,artifact,fingerprint,size,started) VALUES(?,?,?,?,?,?,?,?,?)", scope.Worker, scope.Authority, scope.Project, actor, key, f.ID, f.fingerprint(), f.SizeBytes, now.Unix()); err != nil {
		return false, err
	}
	if tx.Commit() != nil {
		return false, ErrUnknown
	}
	return true, nil
}

// Put records intent before I/O. Only a fresh reservation may issue a write.
// A retry, including after a source change, only reads the original target.
func (s *Service) Put(ctx context.Context, scope Scope, actor, key, target string, f File, data []byte) (File, error) {
	h := sha256.Sum256(data)
	if scope.Worker == "" || scope.Authority == "" || scope.Project == "" || actor == "" || key == "" || f.ID != "" ||
		len(data) < 1 || len(data) > MaxBytes || f.SizeBytes != int64(len(data)) || f.SHA256 != hex.EncodeToString(h[:]) ||
		!utf8.ValidString(f.Name) || strings.TrimSpace(f.Name) == "" || utf8.RuneCountInString(f.Name) > 255 ||
		strings.ContainsAny(f.Name, "/\\") || f.Name == "." || f.Name == ".." || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 ||
		f.Purpose == "" || len(f.Purpose) > 64 || len(f.MediaType) > 128 {
		return File{}, ErrInvalid
	}
	first, err := s.reserve(ctx, scope, actor, key, target, &f)
	if err != nil {
		return File{}, err
	}
	store := s.source(f.ID)
	if store == nil {
		return File{}, ErrUnknown
	}
	expected := f.object(scope.Project)
	if first && store.PutIfAbsent(ctx, expected, bytes.NewReader(data)) == nil {
		return f, nil
	}
	actual, err := store.Stat(ctx, scope.Project, f.ID)
	if err != nil || actual != expected {
		return File{}, ErrUnknown
	}
	return f, nil
}

func (s *Service) receipt(ctx context.Context, scope Scope, actor string, f File) (st.BlobStore, error) {
	var owner string
	var digest []byte
	var started int64
	err := s.db.QueryRowContext(ctx, "SELECT actor,fingerprint,started FROM attachment_uploads WHERE worker=? AND authority=? AND project=? AND artifact=?", scope.Worker, scope.Authority, scope.Project, f.ID).Scan(&owner, &digest, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDenied
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if !bytes.Equal(digest, f.fingerprint()) || actor != "" && owner != actor {
		return nil, ErrDenied
	}
	if actor != "" && time.Since(time.Unix(started, 0)) >= lease {
		return nil, ErrExpired
	}
	store := s.source(f.ID)
	if store == nil {
		return nil, ErrUnavailable
	}
	return store, nil
}

// Verify checks an unexpired lease owned by the actor before a new link.
func (s *Service) Verify(ctx context.Context, scope Scope, actor string, f File) error {
	if actor == "" {
		return ErrDenied
	}
	store, err := s.receipt(ctx, scope, actor, f)
	if err != nil {
		return err
	}
	actual, err := store.Stat(ctx, scope.Project, f.ID)
	if err != nil || actual != f.object(scope.Project) {
		return ErrUnavailable
	}
	return nil
}

// Open requires the host to authorize the committed reference for this reader.
// A committed reference remains readable after the staging lease expires.
func (s *Service) Open(ctx context.Context, scope Scope, f File) (io.ReadCloser, error) {
	store, err := s.receipt(ctx, scope, "", f)
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, f.object(scope.Project))
}
