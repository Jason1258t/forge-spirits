package main

import (
	"context"
	"encoding/json"
	t "forge.local/contracts/taskservice/v1"
	"forge.local/worker/localstore"
	"forge.local/worker/office"
	"forge.local/worker/tasksqlite"
	"io"
	"os"
)

type journalRequest struct {
	office.JournalQuery
	Action, Key                 string
	Version, Revision, Sequence uint64
	Note                        t.Note
}

// Only the operator chooses the local dataset, attachment store and worker.
// Untrusted messages can refer only to a currently visible office order.
func taskJournal(ctx context.Context, s *office.Store, actor, dbPath, blobDir, worker string, scope office.JournalAccess, r journalRequest, out io.Writer) error {
	info, err := os.Lstat(dbPath)
	if err != nil || !info.Mode().IsRegular() {
		return office.ErrInvalid
	}
	db, err := tasksqlite.Open(dbPath)
	if err != nil {
		return office.ErrUnavailable
	}
	defer db.Close()
	j := office.TaskJournal{Access: scope, Office: s, Tasks: db, Writer: db}
	if blobDir != "" {
		j.Blobs = localstore.Blobs{Directory: blobDir}
	}
	switch r.Action {
	case "read":
		page, e := j.Read(ctx, actor, r.JournalQuery)
		if e != nil {
			return e
		}
		return json.NewEncoder(out).Encode(page)
	case "evidence":
		f, e := j.Evidence(ctx, actor, r.Project, r.Order, r.Sequence)
		if e != nil {
			return e
		}
		defer f.Close()
		_, e = io.Copy(out, f)
		return e
	case "append":
		return j.Append(ctx, actor, r.Project, r.Order, r.Key, r.Revision, r.Version, r.Note)
	case "confirm":
		if worker != "" {
			return j.ConfirmCheck(ctx, db.ForWorker(worker), actor, r.Project, r.Order)
		}
	}
	return office.ErrInvalid
}
