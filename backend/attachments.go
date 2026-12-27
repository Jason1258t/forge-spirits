package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"forge.local/attachments"
	ts "forge.local/contracts/taskservice/v1"
)

const maxUpload = attachments.MaxBytes

// Attachment deployment is owned by the enrolled Worker. Never infer it
// from a project, a configured artifact store, or a stale offline snapshot.
func (q *request) attachmentScope(authority string) (attachments.Scope, string, error) {
	id := q.cfg.AttachmentWorker
	scope := attachments.Scope{Worker: id, Authority: authority, Project: q.Project}
	if q.files == nil || id == "" {
		return scope, "", unsupportedWorkspace
	}
	w, err := load(q.db, id)
	if err != nil || !w.Control || w.Authority != authority || q.cfg.Workers[id].AuthorityID != authority {
		return scope, "", ts.ErrUnavailable
	}
	if !slices.Contains(w.Capabilities, "configureAttachments") || w.AttachmentRevision == 0 {
		return scope, "", unsupportedWorkspace
	}
	if w.AttachmentSource == "off" {
		return scope, "", problem{409, "attachments_disabled"}
	}
	if q.cfg.AttachmentStores[w.AttachmentSource] == nil {
		return scope, "", ts.ErrUnavailable
	}
	return scope, w.AttachmentSource, nil
}

func fileError(err error) error {
	switch {
	case errors.Is(err, attachments.ErrDenied):
		return denied
	case errors.Is(err, attachments.ErrInvalid):
		return invalid
	case errors.Is(err, attachments.ErrReuse):
		return ts.ErrKeyReuse
	case errors.Is(err, attachments.ErrQuota):
		return problem{413, "project_upload_quota"}
	case errors.Is(err, attachments.ErrExpired):
		return problem{410, "upload_expired"}
	case errors.Is(err, attachments.ErrUnknown):
		return ts.ErrUnknown
	case err != nil:
		return ts.ErrUnavailable
	default:
		return nil
	}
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
	if !ok || q.files == nil {
		return a, unsupportedWorkspace
	}
	authority, err := q.uploadAuthority(editor)
	if err != nil {
		return a, err
	}
	scope, source, err := q.attachmentScope(authority)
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
	f, err := q.files.Put(q, scope, q.actor, q.key, source, attachments.File(a), data)
	return ts.Attachment(f), fileError(err)
}

func (q *request) checkUpload(authority string, a ts.Attachment) error {
	scope, _, err := q.attachmentScope(authority)
	if err != nil {
		return err
	}
	return fileError(q.files.Verify(q, scope, q.actor, attachments.File(a)))
}

func (q *request) downloadTaskAttachment(dst http.ResponseWriter) error {
	if !q.allowed(Access{Operation: "getTask", Project: q.Project, Task: q.Task}) {
		return denied
	}
	if q.files == nil {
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
		authority, err := q.catalog.AuthorityID(q)
		if err != nil || authority == "" {
			return ts.ErrUnavailable
		}
		scope, _, err := q.attachmentScope(authority)
		if err != nil {
			return err
		}
		f, err := q.files.Open(q, scope, attachments.File(a))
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
