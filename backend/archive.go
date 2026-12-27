package backend

import (
	"context"
	"database/sql"
	"errors"

	ts "forge.local/contracts/taskservice/v1"
)

// The panel owns visibility. TaskService retains the project and its complete history.
func archiveState(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, authority, project string) (bool, uint64, error) {
	var archived bool
	var rev uint64
	err := db.QueryRowContext(ctx, "SELECT archived,revision FROM panel_archive WHERE authority=? AND project=? ORDER BY revision DESC LIMIT 1", authority, project).Scan(&archived, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 1, nil
	}
	return archived, rev, err
}

func archiveResult(archived bool, rev uint64) object {
	return object{"archived": archived, "revision": decimal(rev)}
}

func (q *request) setProjectArchive() (object, error) {
	if !q.allowed(Access{Operation: "listProjects"}) || !q.allowed(Access{Operation: "listTasks", Project: q.Project}) {
		return nil, denied
	}
	authority, err := q.catalog.AuthorityID(q)
	if err != nil || authority == "" {
		return nil, ts.ErrUnavailable
	}
	if _, err = q.catalog.List(q, q.Project, ts.Page{Limit: 1}); err != nil {
		return nil, err
	}
	want := q.body["archived"].(bool)
	tx, err := q.db.BeginTx(q, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Keep the original result even after a later restore or a lost response.
	var project string
	var archived bool
	var revision uint64
	err = tx.QueryRowContext(q, "SELECT project,archived,revision FROM panel_archive WHERE authority=? AND actor=? AND intent=?", authority, q.actor, q.key).Scan(&project, &archived, &revision)
	if err == nil {
		if project != q.Project || archived != want || revision-1 != q.rev {
			return nil, ts.ErrKeyReuse
		}
		return archiveResult(archived, revision), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	_, revision, err = archiveState(q, tx, authority, q.Project)
	if err != nil {
		return nil, err
	}
	if revision != q.rev {
		return nil, ts.ErrConflict
	}
	revision++
	if _, err = tx.ExecContext(q, "INSERT INTO panel_archive(authority,project,revision,archived,actor,intent) VALUES(?,?,?,?,?,?)", authority, q.Project, revision, want, q.actor, q.key); err != nil {
		return nil, err
	}
	if tx.Commit() != nil {
		return nil, ts.ErrUnknown
	}
	return archiveResult(want, revision), nil
}
