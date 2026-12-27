package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Catalog metadata is untrusted. Only bounded identifiers and token counts
// may enter the library. Unknown limits stay absent.
type ModelInfo struct {
	serving string // observation only, never persisted in connection data
	Owner   string `json:"owner,omitempty"`
	Context int64  `json:"contextTokens,omitempty"`
	Output  int64  `json:"outputTokens,omitempty"`
	Created int64  `json:"created,omitempty"`
}
type catalogModel struct {
	ID      string `json:"id"`
	Owner   string `json:"owned_by"`
	Context any    `json:"context_length"`
	Window  any    `json:"context_window"`
	MaxLen  any    `json:"max_model_len"`
	Output  any    `json:"max_output_tokens"`
	Created any    `json:"created"`
	Top     struct {
		Output any `json:"max_completion_tokens"`
	} `json:"top_provider"`
}

func (m catalogModel) info(key string) ModelInfo {
	number := func(values ...any) int64 {
		for _, v := range values {
			if n, ok := v.(float64); ok && n > 0 && n <= 1e10 && n == float64(int64(n)) {
				return int64(n)
			}
		}
		return 0
	}
	owner := m.Owner
	if !modelRE.MatchString(owner) || sensitiveModel.MatchString(owner) || strings.Contains(owner, key) {
		owner = ""
	}
	return ModelInfo{Owner: owner, Context: number(m.Context, m.Window, m.MaxLen), Output: number(m.Output, m.Top.Output), Created: number(m.Created)}
}

type Gateway struct {
	ID       string    `json:"id"`
	Revision int64     `json:"revision"`
	Name     string    `json:"name"`
	Format   string    `json:"format"`
	BaseURL  string    `json:"baseUrl"`
	KeyRef   string    `json:"keyRef"`
	Enabled  bool      `json:"enabled"`
	Count    int       `json:"count"`
	Checked  time.Time `json:"checkedAt"`
	Detail   string    `json:"detail"`
}
type GatewayInput struct {
	Name    string           `json:"name"`
	Format  string           `json:"format"`
	BaseURL string           `json:"baseUrl"`
	KeyRef  string           `json:"keyRef,omitempty"`
	APIKey  string           `json:"apiKey,omitempty"`
	Enabled bool             `json:"enabled"`
	Adopt   map[string]int64 `json:"adopt,omitempty"`
}
type GatewayResult struct {
	Detail  string   `json:"detail"`
	Gateway *Gateway `json:"gateway,omitempty"`
}

func (g Gateway) target(dir, model string) Connection {
	return Connection{
		ID:        fmt.Sprintf("pool-%x", sha256.Sum256([]byte(g.ID+"\x00"+model))),
		GatewayID: g.ID, keyDir: dir, Harnesses: Supported(g.Format),
		Fields: Fields{Name: g.Name, Format: g.Format, BaseURL: g.BaseURL, KeyRef: g.KeyRef, Model: model, Enabled: g.Enabled, Revision: 1},
	}
}
func (g Gateway) binding() string {
	return g.Format + "\n" + g.BaseURL + "\n" + g.KeyRef
}

// The credential is outside SQLite. The exact upstream and format are bound
// in the filename so editing the database cannot redirect a stored key.
func (c Connection) keyPath() string {
	return filepath.Join(c.keyDir, fmt.Sprintf("%x", sha256.Sum256([]byte(c.GatewayID+"\n"+c.Format+"\n"+c.BaseURL+"\n"+c.KeyRef))))
}
func (c Connection) storeKey(k string) error {
	if err := os.Mkdir(c.keyDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return ErrKey
	}
	st, err := os.Lstat(c.keyDir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return ErrKey
	}
	path := c.keyPath()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrKey
	}
	_, err = f.WriteString(k)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err != nil || e != nil || privateKey(path) != k {
		os.Remove(path)
		return ErrKey
	}
	return nil
}
func (l *Library) Gateways(ctx context.Context) ([]Gateway, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT data FROM fs_gateways WHERE length(data)>0 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Gateway{}
	for rows.Next() {
		var raw []byte
		var g Gateway
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &g) != nil || g.target(l.keyDir, "catalog").validate() != nil {
			return nil, ErrInvalid
		}
		items = append(items, g)
	}
	return items, rows.Err()
}
func gatewayAt(ctx context.Context, q querier, id string, revision int64) (Gateway, error) {
	var raw []byte
	var g Gateway
	err := q.QueryRowContext(ctx, "SELECT data FROM fs_gateways WHERE id=?", id).Scan(&raw)
	if err == sql.ErrNoRows {
		if revision == 0 {
			return g, nil
		}
		return g, ErrMissing
	}
	if err != nil {
		return g, err
	}
	if len(raw) == 0 {
		return g, ErrConflict
	} // Retired gateway IDs cannot be reused.
	if json.Unmarshal(raw, &g) != nil || g.ID != id {
		return g, ErrInvalid
	}
	if g.Revision != revision {
		return g, ErrConflict
	}
	return g, nil
}

func (l *Library) discover(ctx context.Context, g Gateway, key string) (map[string]ModelInfo, string) {
	c := g.target(l.keyDir, "catalog")
	if key == "" {
		var err error
		if key, err = c.key(); err != nil {
			return nil, "missing_key_or_binding"
		}
	}
	cl, err := NewEgressClient(c.BaseURL)
	if err != nil {
		return nil, "egress_denied"
	}
	defer cl.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.catalog(ctx, key, cl)
}

// ChangeGateway uses nil input for a refresh. Only the authenticated catalog
// can supply model IDs. A failed edit leaves the previous binding untouched.
func (l *Library) ChangeGateway(ctx context.Context, actor, key, id string, rev int64, in *GatewayInput, del bool) (GatewayResult, error) {
	return l.ChangeGatewayAuthorized(ctx, actor, key, id, rev, in, del, func(string) error { return nil })
}

// ChangeGatewayAuthorized checks permission for the exact implicit route ID
// before reserving an operation or contacting the provider.
func (l *Library) ChangeGatewayAuthorized(ctx context.Context, actor, key, id string, rev int64, in *GatewayInput, del bool, authorize func(string) error) (GatewayResult, error) {
	var result GatewayResult
	if !idRE.MatchString(id) || actor == "" || key == "" || len(key) > 160 || rev < 0 || rev == 0 && (del || in == nil) {
		return result, ErrInvalid
	}
	intent, _ := json.Marshal([]any{"gateway/v1", id, rev, in, del})
	hash := fmt.Sprintf("%x", sha256.Sum256(intent))
	var prior string
	var receipt []byte
	reserve, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer reserve.Rollback()
	err = reserve.QueryRowContext(ctx, "SELECT intent,result FROM fs_changes WHERE actor=? AND key=?", actor, key).Scan(&prior, &receipt)
	if err == nil {
		if prior != hash {
			return result, ErrReuse
		}
		if json.Unmarshal(receipt, &result) != nil {
			return result, ErrProbeUnknown
		}
		return result, nil
	}
	if err != sql.ErrNoRows {
		return result, err
	}
	old, err := gatewayAt(ctx, reserve, id, rev)
	if err != nil {
		return result, err
	}
	g := old
	var secret string
	if in != nil {
		g.ID = id
		g.Name = strings.TrimSpace(in.Name)
		g.BaseURL = strings.TrimRight(in.BaseURL, "/")
		g.Format, g.Enabled = in.Format, in.Enabled
		secret = in.APIKey
		switch {
		case secret != "":
			if !validKey(secret) || in.KeyRef != "" || strings.Contains(g.BaseURL, secret) || strings.Contains(g.Name, secret) {
				return result, ErrInvalid
			}
			var token [16]byte
			rand.Read(token[:])
			g.KeyRef = fmt.Sprintf("local:%x", token)
		case in.KeyRef != "":
			if !refRE.MatchString(in.KeyRef) {
				return result, ErrInvalid
			}
			g.KeyRef = in.KeyRef
		case rev == 0 || g.BaseURL != old.BaseURL || g.Format != old.Format:
			return result, ErrInvalid
		}
		if g.target(l.keyDir, "catalog").validate() != nil || len(in.Adopt) > 0 && (rev != 0 || secret != "") {
			return result, ErrInvalid
		}
	}
	if !del {
		var duplicate bool
		if err = reserve.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM fs_gateways WHERE id<>? AND binding=?)", id, g.binding()).Scan(&duplicate); err != nil {
			return result, err
		}
		if duplicate {
			return result, ErrConflict
		}
	}
	var automatic string
	if rev == 0 || del {
		automatic, err = defaultRouteID(ctx, reserve, g, del)
		if err != nil {
			return result, err
		}
		if automatic != "" {
			if authorize == nil {
				return result, ErrInvalid
			}
			if err = authorize(automatic); err != nil {
				return result, err
			}
		}
	}
	if _, err = reserve.ExecContext(ctx, "INSERT INTO fs_changes VALUES(?,?,?,x'')", actor, key, hash); err != nil {
		return result, err
	}
	if reserve.Commit() != nil {
		return result, ErrProbeUnknown
	}
	var models map[string]ModelInfo
	settingsOnly := !del && in != nil && rev > 0 && old.binding() == g.binding()
	if settingsOnly {
		result.Detail = "saved"
	} else if !del {
		models, result.Detail = l.discover(ctx, g, secret)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		g.Checked = time.Now().UTC()
		g.Detail = result.Detail
		if result.Detail == "" {
			g.Count = len(models)
			g.Detail = "listed"
		}
		result.Detail = g.Detail
	} else {
		result.Detail = "deleted"
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if _, err = gatewayAt(ctx, tx, id, rev); err != nil {
		return result, err
	}
	g.Revision++
	apply := del || models != nil || in == nil || settingsOnly
	if apply {
		if err = l.reconcile(ctx, tx, g, models, in, del, settingsOnly, old.Enabled); err != nil {
			return result, err
		}
		if del {
			// Retire untouched, automatically created single-provider routes only.
			if _, err = tx.ExecContext(ctx, `UPDATE fs_routes SET revision=revision+1,data=NULL,pins=NULL
     WHERE revision=1 AND id=?`, automatic); err != nil {
				return GatewayResult{}, err
			}
			_, err = tx.ExecContext(ctx, "UPDATE fs_gateways SET binding=id,data=x'' WHERE id=?", id)
		} else {
			raw, _ := json.Marshal(g)
			_, err = tx.ExecContext(ctx, "INSERT INTO fs_gateways VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data,binding=excluded.binding", id, g.binding(), raw)
			if err == nil && rev == 0 {
				err = l.defaultRoute(ctx, tx, g, automatic)
			}
			result.Gateway = &g
		}
		if err != nil {
			return GatewayResult{}, err
		}
	}
	receipt, _ = json.Marshal(result)
	if _, err = tx.ExecContext(ctx, "UPDATE fs_changes SET result=? WHERE actor=? AND key=? AND intent=? AND result=x''", receipt, actor, key, hash); err != nil {
		return GatewayResult{}, err
	}
	if apply && secret != "" {
		if err = g.target(l.keyDir, "catalog").storeKey(secret); err != nil {
			return GatewayResult{}, err
		}
	}
	if tx.Commit() != nil {
		return GatewayResult{}, ErrProbeUnknown
	}
	if apply && localRef.MatchString(old.KeyRef) && (del || old.KeyRef != g.KeyRef) {
		os.Remove(old.target(l.keyDir, "catalog").keyPath())
	}
	return result, nil
}

func (l *Library) reconcile(ctx context.Context, tx *sql.Tx, g Gateway, models map[string]ModelInfo, in *GatewayInput, del, settingsOnly, wasEnabled bool) error {
	items, err := l.list(ctx, tx)
	if err != nil {
		return err
	}
	var adopt map[string]int64
	if in != nil {
		adopt = in.Adopt
	}
	adopted := 0
	existing := map[string]Connection{}
	if settingsOnly {
		models = map[string]ModelInfo{}
	}
	for _, c := range items {
		if rev, ok := adopt[c.ID]; ok {
			if c.GatewayID != "" || c.Revision != rev || c.BaseURL != g.BaseURL || c.KeyRef != g.KeyRef || c.Format != g.Format {
				return ErrConflict
			}
			adopted++
			// A partial catalog must never destroy an operator's manual target.
			if _, listed := models[c.Model]; !listed {
				continue
			}
			if _, duplicate := existing[c.Model]; duplicate {
				continue
			}
		} else if c.GatewayID != g.ID {
			continue
		}
		if _, ok := existing[c.Model]; ok {
			return ErrConflict
		}
		// Preserve legacy individual exclusions, including adopted manual
		// records, before a catalog refresh can remove the model.
		if !del && !c.Enabled && (wasEnabled || c.GatewayID == "") {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO fs_model_exclusions VALUES(?,?)", g.ID, c.Model); err != nil {
				return err
			}
		}
		existing[c.Model] = c
		if settingsOnly {
			if c.Info == nil {
				return ErrInvalid
			}
			models[c.Model] = *c.Info
		}
		if del || models != nil && !hasModel(models, c.Model) {
			if _, err = tx.ExecContext(ctx, "UPDATE fs_connections SET data=NULL,revision=revision+1 WHERE id=?", c.ID); err != nil {
				return err
			}
		} else if models == nil {
			if err = health(ctx, tx, c, g); err != nil {
				return err
			}
		}
	}
	if adopted != len(adopt) {
		return ErrConflict
	}
	if del {
		_, err = tx.ExecContext(ctx, "DELETE FROM fs_model_exclusions WHERE gateway=?", g.ID)
		return err
	}
	if len(models) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT model FROM fs_model_exclusions WHERE gateway=?", g.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	excluded := make(map[string]bool)
	for rows.Next() {
		var model string
		if err = rows.Scan(&model); err != nil {
			return err
		}
		excluded[model] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for model, info := range models {
		c := g.target(l.keyDir, model)
		c.Enabled = g.Enabled && !excluded[model]
		c.Info = &info
		if prev, exists := existing[model]; exists {
			c.ID, c.Revision = prev.ID, prev.Revision
			if c.fingerprint() == prev.fingerprint() {
				c.Tier, c.TierRevision = prev.Tier, prev.TierRevision
			}
			if c.fingerprint() != prev.fingerprint() || c.Enabled != prev.Enabled {
				c.Revision++
			}
		} else {
			var rev int64
			var active bool
			err = tx.QueryRowContext(ctx, "SELECT revision,data IS NOT NULL FROM fs_connections WHERE id=?", c.ID).Scan(&rev, &active)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if active {
				return ErrConflict
			}
			c.Revision = rev + 1
		}
		raw, _ := json.Marshal(c)
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO fs_connections VALUES(?,?,?)", c.ID, c.Revision, raw); err != nil {
			return err
		}
		if settingsOnly {
			continue
		}
		if err = health(ctx, tx, c, g); err != nil {
			return err
		}
	}
	return nil
}
func hasModel(models map[string]ModelInfo, id string) bool { _, ok := models[id]; return ok }
func health(ctx context.Context, tx *sql.Tx, c Connection, g Gateway) error {
	p := Probe{Detail: g.Detail}
	if g.Detail == "listed" {
		p.Detail = c.Info.detail()
		p.OK = listedDetail(p.Detail)
	}
	raw, _ := json.Marshal(p)
	_, err := tx.ExecContext(ctx, saveHealth, g.Checked.Unix(), raw, c.ID, c.Revision)
	return err
}
