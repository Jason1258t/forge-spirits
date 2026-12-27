package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
	"github.com/google/uuid"
)

const maxUpload = 8 << 20
const stagingTTL = 24 * time.Hour

func attachmentObject(project string, a ts.Attachment) st.Object {
	return st.Object{ProjectID: project, ArtifactID: a.ID, SizeBytes: a.SizeBytes, SHA256: a.SHA256}
}

// Store only the transport intent and a fingerprint. The task authority owns
// metadata, links and evidence retention. Never keep a database lock over I/O.
func (q *request) reserveUpload(authority string, a *ts.Attachment) (bool, error) {
	tx, err := q.db.BeginTx(q, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var project string
	var digest []byte
	err = tx.QueryRowContext(q, "SELECT project,artifact,fingerprint FROM panel_uploads WHERE authority=? AND actor=? AND intent=?", authority, q.actor, q.key).Scan(&project, &a.ID, &digest)
	if err == nil {
		hash := sha256.Sum256(encode(a))
		if project != q.Project || !bytes.Equal(digest, hash[:]) {
			return false, ts.ErrKeyReuse
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	now := time.Now()
	var count, size int64
	if err := tx.QueryRowContext(q, "SELECT count(*),coalesce(sum(size),0) FROM panel_uploads WHERE authority=? AND project=? AND started>?", authority, q.Project, now.Add(-stagingTTL).Unix()).Scan(&count, &size); err != nil {
		return false, err
	}
	if count >= 512 || size+a.SizeBytes > 128<<20 {
		return false, problem{413, "project_upload_quota"}
	}
	a.ID = "upload-" + uuid.NewString()
	hash := sha256.Sum256(encode(a))
	if _, err := tx.ExecContext(q, "INSERT INTO panel_uploads(authority,project,actor,intent,artifact,fingerprint,size,started) VALUES(?,?,?,?,?,?,?,?)", authority, q.Project, q.actor, q.key, a.ID, hash[:], a.SizeBytes, now.Unix()); err != nil {
		return false, err
	}
	if tx.Commit() != nil {
		return false, ts.ErrUnknown
	}
	return true, nil
}

type attachmentEditor interface {
	ts.WorkspaceEditor
	ts.WorkspaceLookup
	AuthorityID(context.Context) (string, error)
}

func (q *request) uploadAuthority(editor attachmentEditor) (string, error) {
	if !q.allowed(Access{Operation: "listTasks", Project: q.Project}) {
		return "", denied
	}
	if _, err := q.catalog.List(q, q.Project, ts.Page{Limit: 1}); err != nil {
		return "", err
	}
	authority, err := q.catalog.AuthorityID(q)
	if err != nil || authority == "" {
		return "", ts.ErrUnavailable
	}
	if id, err := editor.AuthorityID(q); err != nil || id != authority {
		return "", ts.ErrUnavailable
	}
	return authority, nil
}

func (q *request) uploadTaskAttachment(r *http.Request) (ts.Attachment, error) {
	var a ts.Attachment
	editor, ok := q.editor.(attachmentEditor)
	if !ok || q.cfg.Blobs == nil {
		return a, unsupportedWorkspace
	}
	authority, err := q.uploadAuthority(editor)
	if err != nil {
		return a, err
	}
	for _, h := range []string{"X-File-Name", "X-File-Purpose", "X-File-SHA256"} {
		if len(r.Header.Values(h)) != 1 {
			return a, invalid
		}
	}
	a.Name, err = url.PathUnescape(r.Header.Get("X-File-Name"))
	a.Purpose = q.Action
	if err != nil || !utf8.ValidString(a.Name) || strings.TrimSpace(a.Name) == "" || utf8.RuneCountInString(a.Name) > 255 ||
		strings.ContainsAny(a.Name, "/\\") || a.Name == "." || a.Name == ".." || strings.IndexFunc(a.Name, unicode.IsControl) >= 0 ||
		(a.Purpose != "input" && a.Purpose != "diagnostic") {
		return a, invalid
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxUpload+1))
	if err != nil || len(data) == 0 || len(data) > maxUpload {
		return a, invalid
	}
	digest := sha256.Sum256(data)
	a.SHA256, a.SizeBytes = hex.EncodeToString(digest[:]), int64(len(data))
	if a.SHA256 != r.Header.Get("X-File-SHA256") {
		return a, invalid
	}
	// Only recognized inert types are eligible for preview. Keep arbitrary
	// patches, archives, SVG, HTML and executables as download-only bytes.
	switch typ, _, _ := mime.ParseMediaType(http.DetectContentType(data)); typ {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		a.MediaType = typ
	case "text/plain":
		a.MediaType = "text/plain"
		if !utf8.Valid(data) {
			a.MediaType = "application/octet-stream"
		}
	default:
		a.MediaType = "application/octet-stream"
	}
	first, err := q.reserveUpload(authority, &a)
	if err != nil {
		return a, err
	}
	expected := attachmentObject(q.Project, a)
	if first {
		// Both supported stores read back and verify the bytes before success.
		if q.cfg.Blobs.PutIfAbsent(q, expected, bytes.NewReader(data)) == nil {
			return a, nil
		}
	}
	// A duplicate, a restart or a lost response must never produce a second POST.
	actual, err := q.cfg.Blobs.Stat(q, q.Project, a.ID)
	if err != nil || actual != expected {
		return a, ts.ErrUnknown
	}
	return a, nil
}

func (q *request) checkUpload(authority string, a ts.Attachment) error {
	if q.cfg.Blobs == nil {
		return unsupportedWorkspace
	}
	var digest []byte
	var started int64
	err := q.db.QueryRowContext(q, "SELECT fingerprint,started FROM panel_uploads WHERE authority=? AND project=? AND actor=? AND artifact=?", authority, q.Project, q.actor, a.ID).Scan(&digest, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return denied
	}
	if err != nil {
		return ts.ErrUnavailable
	}
	hash := sha256.Sum256(encode(a))
	if !bytes.Equal(digest, hash[:]) {
		return denied
	}
	if time.Since(time.Unix(started, 0)) >= stagingTTL {
		return problem{410, "upload_expired"}
	}
	actual, err := q.cfg.Blobs.Stat(q, q.Project, a.ID)
	if err != nil || actual != attachmentObject(q.Project, a) {
		return ts.ErrUnavailable
	}
	return nil
}

func (q *request) downloadTaskAttachment(dst http.ResponseWriter) error {
	if !q.allowed(Access{Operation: "getTask", Project: q.Project, Task: q.Task}) {
		return denied
	}
	if q.cfg.Blobs == nil {
		return unsupportedWorkspace
	}
	key := ts.Key{ProjectID: q.Project, TaskID: q.Task}
	t, err := q.catalog.Get(q, key)
	if err != nil {
		return err
	}
	if t.Key != key || t.Workspace == nil {
		return ts.ErrNotFound
	}
	for _, a := range t.Workspace.Attachments {
		if a.ID != q.Artifact {
			continue
		}
		access := q.Access
		access.Action = a.Purpose
		if !q.allowed(access) || (a.Purpose != "input" && a.Purpose != "diagnostic") || a.SizeBytes < 1 || a.SizeBytes > maxUpload {
			return denied
		}
		f, err := q.cfg.Blobs.Open(q, attachmentObject(q.Project, a))
		if err != nil {
			return ts.ErrUnavailable
		}
		defer f.Close()
		dst.Header().Set("Content-Type", "application/octet-stream")
		dst.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		dst.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
		dst.Header().Set("Content-Length", strconv.FormatInt(a.SizeBytes, 10))
		dst.WriteHeader(200)
		_, _ = io.CopyN(dst, f, a.SizeBytes)
		return nil
	}
	return ts.ErrNotFound
}
