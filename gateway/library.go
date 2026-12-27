// Package gateway manages operator-approved model connections. Only references
// to credentials are persisted. A harness receives a disposable local token.
package gateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	Chat      = "openai-chat"
	Responses = "openai-responses"
	Messages  = "anthropic-messages"
)

var ErrLibraryNotPrivate = errors.New("library requires private file (0600)")

var (
	ErrInvalid  = errors.New("invalid connection")
	ErrConflict = errors.New("connection revision conflict")
	ErrReuse    = errors.New("idempotency conflict")
	ErrMissing  = errors.New("connection not found")
	ErrKey      = errors.New("missing key or base URL binding")
	idRE        = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$")
	localRef    = regexp.MustCompile("^local:[a-f0-9]{32}$")
	refRE       = regexp.MustCompile("^env:[A-Za-z_][A-Za-z0-9_]{0,95}$")
	modelRE     = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_./:+@~-]{0,199}$")
)

type Fields struct {
	Name     string `json:"name"`
	Format   string `json:"format"`
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	KeyRef   string `json:"keyRef"`
	Enabled  bool   `json:"enabled"`
	Revision int64  `json:"revision"`
}
type Connection struct {
	Tier         string     `json:"tier,omitempty"`
	TierRevision int64      `json:"tierRevision,omitempty"`
	Info         *ModelInfo `json:"info,omitempty"`
	GatewayID    string     `json:"gatewayId,omitempty"`
	keyDir       string
	ID           string `json:"id"`
	Fields
	Harnesses []string `json:"harnesses"`
}

func Supported(format string) []string {
	switch format {
	case Chat:
		return []string{"opencode", "deepseek"}
	case Responses:
		return []string{"opencode", "deepseek", "codex"}
	case Messages:
		return []string{"opencode", "deepseek", "claude-code"}
	}
	return nil
}
func (c Connection) validate() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(c.BaseURL, "?#%\\\r\n\t ") || len(c.BaseURL) > 1024 || strings.Contains(u.Path, "..") {
		return ErrInvalid
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost")) {
		return ErrInvalid
	}
	if (c.Format == Messages) == strings.HasSuffix(u.Path, "/v1") {
		return ErrInvalid
	}
	if !validTier(c.Tier) || c.TierRevision < 0 || !idRE.MatchString(c.ID) || len(c.Name) > 128 || strings.TrimSpace(c.Name) == "" || strings.ContainsAny(c.Name, "\r\n\x00") || len(Supported(c.Format)) == 0 || !(refRE.MatchString(c.KeyRef) || localRef.MatchString(c.KeyRef) && c.GatewayID != "") || !modelRE.MatchString(c.Model) || c.Revision < 0 {
		return ErrInvalid
	}
	return nil
}

// The operator binds credentials to exact endpoints outside the mutable library.
func (c Connection) key() (string, error) {
	if c.validate() != nil {
		return "", ErrInvalid
	}
	if localRef.MatchString(c.KeyRef) {
		k := privateKey(c.keyPath())
		if !validKey(k) {
			return "", ErrKey
		}
		return k, nil
	}
	name := strings.TrimPrefix(c.KeyRef, "env:")
	if strings.TrimRight(os.Getenv(name+"_BASE_URL"), "/") != c.BaseURL {
		return "", ErrKey
	}
	k, direct := os.LookupEnv(name)
	if path, file := os.LookupEnv(name + "_FILE"); file {
		if direct {
			return "", ErrKey
		}
		k = privateKey(path)
	}
	if !validKey(k) {
		return "", ErrKey
	}
	return k, nil
}

func validKey(k string) bool {
	return k != "" && len(k) <= 8192 && strings.IndexFunc(k, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

type Library struct {
	db     *sql.DB
	keyDir string
}

func Open(path string) (*Library, error) {
	p, e := filepath.Abs(path)
	if e != nil || path == "" {
		return nil, ErrInvalid
	}
	f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e == nil {
		f.Close()
	} else if !os.IsExist(e) {
		return nil, e
	}
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, ErrLibraryNotPrivate
	}
	u := url.URL{Scheme: "file", Path: p}
	db, e := sql.Open("sqlite", u.String()+"?_txlock=immediate&_pragma=busy_timeout(3000)")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(poolStatsSchema + `create table if not exists fs_connections (id text primary key, revision integer not null, data blob);
 create table if not exists fs_diagnostics(id text primary key, revision integer not null,op text not null,result blob not null);
 create table if not exists fs_gateways (id text primary key, binding text unique not null, data blob not null);
 create table if not exists fs_model_exclusions (gateway text not null, model text not null, primary key(gateway,model));
 create table if not exists fs_default_routes (gateway text primary key, route text unique);
 create table if not exists fs_routes (id text primary key, revision integer not null, data blob, pins blob);
 create table if not exists fs_changes (actor text, key text, intent text not null,result blob not null, primary key(actor,key));
 create table if not exists fs_inference (
   id text not null, harness text not null, revision integer not null, target blob not null,
   observed integer not null, status text not null, delay integer not null, primary key(id,harness));
 create table if not exists fs_inference_reason (
   id text not null, harness text not null, observed integer not null, reason text not null, primary key(id,harness));
 create table if not exists fs_health (id text primary key, revision integer, observed integer, result blob);`)
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Library{db, p + ".keys"}, nil
}
func (l *Library) Close() error { return l.db.Close() }
func decode(b []byte) (Connection, error) {
	var c Connection
	if json.Unmarshal(b, &c) != nil || c.validate() != nil {
		return c, ErrInvalid
	}
	c.Harnesses = Supported(c.Format)
	return c, nil
}
func (l *Library) List(ctx context.Context) ([]Connection, error) {
	return l.list(ctx, l.db)
}
func (l *Library) list(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]Connection, error) {
	rows, e := db.QueryContext(ctx, "SELECT data FROM fs_connections WHERE data IS NOT NULL ORDER BY id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	items := []Connection{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		c, e := decode(b)
		if e != nil {
			return nil, e
		}
		c.keyDir = l.keyDir
		items = append(items, c)
	}
	return items, rows.Err()
}
func (l *Library) Get(ctx context.Context, id string) (Connection, error) {
	return l.getConnection(ctx, l.db, id)
}

func (l *Library) getConnection(ctx context.Context, db querier, id string) (Connection, error) {
	var data []byte
	e := db.QueryRowContext(ctx, "SELECT data FROM fs_connections WHERE id=? AND data IS NOT NULL", id).Scan(&data)
	if e == sql.ErrNoRows {
		return Connection{}, ErrMissing
	}
	if e != nil {
		return Connection{}, e
	}
	c, e := decode(data)
	c.keyDir = l.keyDir
	return c, e
}

// Change applies a compare-and-swap. Deleted IDs retain their revision to fence stale clients.
func (l *Library) Change(ctx context.Context, actor, key, id string, in Fields, del bool) (Connection, error) {
	c := Connection{ID: id, Fields: in, Harnesses: Supported(in.Format)}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if actor == "" || key == "" || len(key) > 160 || !idRE.MatchString(id) {
		return c, ErrInvalid
	}
	b, _ := json.Marshal([]any{id, in, del})
	hash := fmt.Sprintf("%x", sha256.Sum256(b))
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return c, e
	}
	defer tx.Rollback()
	var old string
	var result []byte
	e = tx.QueryRowContext(ctx, "SELECT intent,result FROM fs_changes WHERE actor=? AND key=?", actor, key).Scan(&old, &result)
	if e == nil {
		if old != hash {
			return c, ErrReuse
		}
		var out Connection
		e = json.Unmarshal(result, &out)
		return out, e
	}
	if e != sql.ErrNoRows {
		return c, e
	}
	var rev int64
	var exists bool
	e = tx.QueryRowContext(ctx, "SELECT revision,data IS NOT NULL FROM fs_connections WHERE id=?", id).Scan(&rev, &exists)
	if e != nil && e != sql.ErrNoRows {
		return c, e
	}
	if exists {
		current, err := l.getConnection(ctx, tx, id)
		if err != nil {
			return c, err
		}
		if current.GatewayID != "" {
			// A pool member may only change its individual admission. Never
			// allow an editor to redirect the provider's shared credential.
			current.Enabled = in.Enabled
			if del || current.Fields != c.Fields {
				return c, ErrConflict
			}
			var data []byte
			var g Gateway
			if err = tx.QueryRowContext(ctx, "SELECT data FROM fs_gateways WHERE id=?", current.GatewayID).Scan(&data); err != nil {
				return c, err
			}
			if json.Unmarshal(data, &g) != nil || c.Enabled && !g.Enabled {
				return c, ErrConflict
			}
			if c.Enabled {
				_, err = tx.ExecContext(ctx, "DELETE FROM fs_model_exclusions WHERE gateway=? AND model=?", current.GatewayID, c.Model)
			} else {
				_, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO fs_model_exclusions VALUES(?,?)", current.GatewayID, c.Model)
			}
			if err != nil {
				return c, err
			}
			c = current
		}
	}
	if !del && c.validate() != nil {
		return c, ErrInvalid
	}
	if !exists && del {
		return c, ErrMissing
	}
	if exists && rev != in.Revision || !exists && in.Revision != 0 {
		return c, ErrConflict
	}
	c.Revision = rev + 1
	result, _ = json.Marshal(c)
	var save any = result
	if del {
		save = nil
	}
	_, e = tx.ExecContext(ctx, "INSERT OR REPLACE INTO fs_connections VALUES(?,?,?)", id, c.Revision, save)
	if e != nil {
		return c, e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO fs_changes VALUES(?,?,?,?)", actor, key, hash, result)
	if e != nil {
		return c, e
	}
	return c, tx.Commit()
}

// Select resolves explicit priority order before dispatch. It never replays a generation.
func (l *Library) Select(ctx context.Context, harness string, ids []string) (Connection, error) {
	policy, err := LoadEgress()
	if err != nil {
		return Connection{}, err
	}
	var wait Limit
	var selected Connection
	var scope string
	for i, id := range ids {
		c, e := l.Get(ctx, id)
		if e != nil {
			return Connection{}, e
		}
		if i == 0 {
			scope = c.GatewayID
		} else if c.GatewayID != scope {
			return Connection{}, ErrRoute
		}
		if selected.ID != "" {
			continue
		}
		ok, e := wait.eligible(ctx, l.db, c, harness, policy)
		if e != nil {
			return Connection{}, e
		}
		if !ok {
			continue
		}
		selected = c
	}
	if selected.ID != "" {
		return selected, nil
	}
	if wait.Reason != "" {
		return Connection{}, &wait
	}
	return Connection{}, errors.New("no enabled compatible route with bound credential and available endpoint")
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (wait *Limit) eligible(ctx context.Context, db querier, c Connection, harness string, policy *Egress) (bool, error) {
	if !c.Enabled || !slices.Contains(c.Harnesses, harness) {
		return false, nil
	}
	if u, _ := policy.destination(c.BaseURL); u == nil {
		return false, nil
	}
	if _, e := c.key(); e != nil {
		return false, nil
	}
	var observed int64
	var data []byte
	err := db.QueryRowContext(ctx, "SELECT CAST(coalesce(observed, 0) AS INTEGER), result FROM fs_health WHERE id=? AND revision=?", c.ID, c.Revision).Scan(&observed, &data)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	status, detail, _ := catalogStatus(time.Now(), observed, data)
	catalogOK := status != "unavailable"
	if c.BaseURL == sybilBase && (status != "listed" || detail != "sybil_live") {
		catalogOK = false
		if wait.Reason == "" && (strings.HasPrefix(detail, "sybil_") || detail == "model_listed" || detail == "not_checked") {
			wait.Reason = "sybil_not_live"
		}
	}
	var delay int64
	var target []byte
	var reason string
	err = db.QueryRowContext(ctx, inferenceQuery, c.ID, c.Revision, harness).Scan(&status, &observed, &delay, &target, &reason)
	if err == sql.ErrNoRows {
		return catalogOK, nil
	}
	if err != nil {
		return false, err
	}
	item, ok := inferenceStatus(time.Now(), c, harness, status, observed, delay, target)
	if ok && item.RetryAfter != nil {
		if status == "error" && limitReason(reason) && (wait.RetryAfter.IsZero() || item.RetryAfter.Before(wait.RetryAfter)) {
			*wait = Limit{Reason: reason, RetryAfter: *item.RetryAfter}
		}
		return false, nil
	}
	return catalogOK, nil
}
