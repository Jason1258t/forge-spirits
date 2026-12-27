package office

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	st "forge.local/contracts/storage/v1"
	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/localstore"
	"forge.local/worker/tasksqlite"
)

func TestMinecraftTaskJournal(t *testing.T) {
	ctx := t.Context()
	s := fixture(t, filepath.Join(t.TempDir(), "office"), roster(t))
	db, e := tasksqlite.Open(":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	w := func(k string) ts.Write { return ts.Write{ActorID: "owner", IdempotencyKey: k} }
	_, e = db.RegisterProject(ctx, w("new"), "site", "")
	if e != nil {
		t.Fatal(e)
	}
	v, e := db.Create(ctx, w("task"), "site", ts.Fields{Title: "Minecraft stand"})
	if e != nil {
		t.Fatal(e)
	}
	log := "minecraft: datapacks loaded after 45s"
	a := ts.Attachment{ID: "stand-log", Name: "stand.log", Purpose: "diagnostic", MediaType: "text/plain", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(log))), SizeBytes: int64(len(log))}
	blobs := localstore.Blobs{Directory: t.TempDir()}
	if e = blobs.PutIfAbsent(ctx, st.Object{ProjectID: "site", ArtifactID: a.ID, SHA256: a.SHA256, SizeBytes: a.SizeBytes}, strings.NewReader(log)); e != nil {
		t.Fatal(e)
	}
	v, e = db.Amend(ctx, w("log"), v.Key, v.Revision, ts.Edit{Attachment: &a, Note: &ts.Note{Kind: "observation", Text: "Minecraft stand starts before packs load", AttachmentID: a.ID}})
	if e != nil {
		t.Fatal(e)
	}
	req := issue("verify", "acceptance", "qa", strings.Repeat("a", 64))
	req.Task = v.TaskID
	req.Attempt = "attempt-42"
	ok(t, s, "coder", req)
	ok(t, s, "qa", edit("verify", "start"))
	j := TaskJournal{Office: s, Tasks: db, Writer: db, Blobs: blobs}
	q := JournalQuery{Project: "site", Order: "verify", Query: "minecraft", Brief: true}
	if _, e = j.Read(ctx, "qa", q); !errors.Is(e, ErrDenied) {
		t.Fatal("order expanded rights", e)
	}
	j.Access = JournalAccess{Authority: "wrong", Project: "site", Task: v.TaskID, Actor: "qa", Order: "verify", Kind: "acceptance", Attempt: req.Attempt}
	if _, e = j.Read(ctx, "qa", q); !errors.Is(e, ErrDenied) {
		t.Fatal("wrong dataset", e)
	}
	j.Access.Authority, e = db.AuthorityID(ctx)
	if e != nil {
		t.Fatal(e)
	}
	page, e := j.Read(ctx, "qa", q)
	if e != nil || len(page.Entries) != 1 {
		t.Fatal(e, page)
	}
	if _, e = j.Evidence(ctx, "alice", "site", "verify", page.After); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if _, e = j.Read(ctx, "qa", JournalQuery{Project: "other", Order: "verify"}); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if _, e = j.Evidence(ctx, "qa", "site", "verify", page.After); !errors.Is(e, ErrDenied) {
		t.Fatal("read expanded to file access", e)
	}
	j.Access.Diagnostics = []string{a.ID}
	f, e := j.Evidence(ctx, "qa", "site", "verify", page.After)
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(f)
	f.Close()
	if e != nil || !strings.Contains(string(data), "after 45s") {
		t.Fatal(e)
	}
	note := ts.Note{Kind: "decision", Text: "Wait for datapacks loaded before running the probe", Evidence: a.SHA256, AttachmentID: a.ID}
	if e = j.Append(ctx, "qa", "site", "verify", "decision", page.Revision, page.Version, note); !errors.Is(e, ErrDenied) {
		t.Fatal("read expanded to append", e)
	}
	j.Access.Append = true
	for range 2 {
		if e = j.Append(ctx, "qa", "site", "verify", "decision", page.Revision, page.Version, note); e != nil {
			t.Fatal(e)
		}
	}
	q.Query = ""
	q.After = page.After
	page, e = j.Read(ctx, "qa", q)
	if e != nil || len(page.Entries) != 1 || page.Entries[0].OrderID != "verify" || page.Entries[0].Actor != "office-qa" {
		t.Fatal(e, page)
	}
	_, e = db.Amend(ctx, w("cancel"), v.Key, v.Revision, ts.Edit{Version: page.Version, Cancel: true})
	if e != nil {
		t.Fatal(e)
	}
	if e = j.Append(ctx, "qa", "site", "verify", "late", page.Revision+1, page.Version+1, note); !errors.Is(e, ts.ErrState) {
		t.Fatal(e)
	}
	page, e = j.Read(ctx, "qa", q)
	if e != nil || !page.Archived {
		t.Fatal(e)
	}
}
