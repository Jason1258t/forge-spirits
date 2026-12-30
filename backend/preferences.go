package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	ts "forge.local/contracts/taskservice/v1"
)

type projectPreferences struct {
	Home             string
	Favorites, Order []string
	Sort             string
}

type preferenceReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (q *request) preferences(db preferenceReader, authority string) (p projectPreferences, rev, homeRev uint64, err error) {
	var data []byte
	err = db.QueryRowContext(q, `SELECT revision,body,home_revision FROM project_preferences
 WHERE authority=? AND actor=? ORDER BY revision DESC LIMIT 1`, authority, q.actor).Scan(&rev, &data, &homeRev)
	if errors.Is(err, sql.ErrNoRows) {
		return projectPreferences{Sort: "manual"}, 1, 0, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &p)
	}
	return
}

// Only expose preferences for the projects on this authorized page, never a list of hidden IDs.
func (q *request) projectItems(authority string, projects []ts.Project, out object) ([]object, error) {
	pref, rev, homeRev, err := q.preferences(q.db, authority)
	if err != nil {
		return nil, err
	}
	out["preferenceRevision"] = decimal(rev)
	out["projectSort"] = pref.Sort
	items := make([]object, 0, len(projects))
	for _, v := range projects {
		if !q.allowed(Access{Operation: "listTasks", Project: v.ProjectID}) {
			continue
		}
		archived, ar, e := archiveState(q, q.db, authority, v.ProjectID)
		if e != nil {
			return nil, e
		}
		item := object{"projectId": v.ProjectID, "name": v.Name, "archive": archiveResult(archived, ar)}
		if !v.LastActivityAt.IsZero() {
			item["lastActivityAt"] = v.LastActivityAt.UTC().Format(time.RFC3339Nano)
		}
		if slices.Contains(pref.Favorites, v.ProjectID) {
			item["favorite"] = true
		}
		if pos := slices.Index(pref.Order, v.ProjectID); pos >= 0 {
			item["position"] = pos
		}
		if !archived && pref.Home == v.ProjectID && homeRev == ar {
			item["isDefault"] = true
		}
		items = append(items, item)
	}
	return items, nil
}

func (q *request) checkProjects(p projectPreferences) error {
	ids := map[string]bool{}
	for _, id := range p.Order {
		ids[id] = true
	}
	for _, id := range p.Favorites {
		ids[id] = true
	}
	if p.Home != "" {
		ids[p.Home] = true
	}
	for id := range ids {
		if !q.allowed(Access{Operation: "listTasks", Project: id}) {
			return denied
		}
	}
	page := ts.Page{Limit: 100}
	for len(ids) > 0 {
		result, e := q.catalog.Projects(q, page)
		if e != nil {
			return e
		}
		for _, item := range result.Items {
			delete(ids, item.ProjectID)
		}
		if result.NextPageToken == "" {
			break
		}
		if page.PageToken == result.NextPageToken {
			return ts.ErrUnavailable
		}
		page.PageToken = result.NextPageToken
	}
	if len(ids) > 0 {
		return ts.ErrNotFound
	}
	return nil
}

func (q *request) saveProjectPreferences() (object, error) {
	if !q.allowed(Access{Operation: "listProjects"}) {
		return nil, denied
	}
	authority, err := q.catalog.AuthorityID(q)
	if err != nil || authority == "" {
		return nil, ts.ErrUnavailable
	}
	data := encode(q.body)
	var p projectPreferences
	if json.Unmarshal(data, &p) != nil {
		return nil, invalid
	}
	if err = q.checkProjects(p); err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	tx, err := q.db.BeginTx(q, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var rev uint64
	var fingerprint []byte
	err = tx.QueryRowContext(q, "SELECT revision,fingerprint FROM project_preferences WHERE authority=? AND actor=? AND intent=?", authority, q.actor, q.key).Scan(&rev, &fingerprint)
	if err == nil {
		if rev-1 != q.rev || !bytes.Equal(fingerprint, digest[:]) {
			return nil, ts.ErrKeyReuse
		}
		return object{"revision": decimal(rev)}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	_, rev, _, err = q.preferences(tx, authority)
	if err != nil {
		return nil, err
	}
	if rev != q.rev {
		return nil, ts.ErrConflict
	}
	var homeRev uint64
	if p.Home != "" {
		var archived bool
		archived, homeRev, err = archiveState(q, tx, authority, p.Home)
		if err != nil {
			return nil, err
		}
		if archived {
			return nil, ts.ErrConflict
		}
	}
	// Preserve a small idempotency receipt, not a history of every full list.
	if _, err = tx.ExecContext(q, "UPDATE project_preferences SET body=NULL WHERE authority=? AND actor=? AND revision=?", authority, q.actor, rev); err != nil {
		return nil, err
	}
	rev++
	if _, err = tx.ExecContext(q, `INSERT INTO project_preferences(authority,actor,revision,intent,fingerprint,body,home_revision)
 VALUES(?,?,?,?,?,?,?)`, authority, q.actor, rev, q.key, digest[:], data, homeRev); err != nil {
		return nil, err
	}
	if tx.Commit() != nil {
		return nil, ts.ErrUnknown
	}
	return object{"revision": decimal(rev)}, nil
}
