package gateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// An operator classifies one exact target, independently of its wire revision.
// Relabeling never clears diagnostics or gives a new endpoint the old tier.
type TierChange struct {
	Tier         string `json:"tier"`
	TierRevision int64  `json:"tierRevision"`
}

var tiers = []string{"S", "A", "B", "C"}

func validTier(t string) bool { return t == "" || t == "specialist" || slices.Contains(tiers, t) }
func (l *Library) SetTier(ctx context.Context, actor, key, id string, revision int64, in TierChange) (Connection, error) {
	var c Connection
	if actor == "" || key == "" || len(key) > 160 || !idRE.MatchString(id) || revision < 1 || in.TierRevision < 0 || !validTier(in.Tier) {
		return c, ErrInvalid
	}
	b, _ := json.Marshal([]any{"tier/v1", id, revision, in})
	hash := fmt.Sprintf("%x", sha256.Sum256(b))
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	var old string
	var result []byte
	err = tx.QueryRowContext(ctx, "SELECT intent,result FROM fs_changes WHERE actor=? AND key=?", actor, key).Scan(&old, &result)
	if err == nil {
		if old != hash {
			return c, ErrReuse
		}
		err = json.Unmarshal(result, &c)
		return c, err
	}
	if err != sql.ErrNoRows {
		return c, err
	}
	c, err = l.getConnection(ctx, tx, id)
	if err != nil {
		return c, err
	}
	if c.GatewayID == "" || c.Revision != revision || c.TierRevision != in.TierRevision {
		return c, ErrConflict
	}
	c.Tier = in.Tier
	c.TierRevision++
	result, _ = json.Marshal(c)
	if _, err = tx.ExecContext(ctx, "UPDATE fs_connections SET data=? WHERE id=?", result, id); err != nil {
		return c, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO fs_changes VALUES(?,?,?,?)", actor, key, hash, result); err != nil {
		return c, err
	}
	return c, tx.Commit()
}

// StepPlan is a launch snapshot. Exact tiers take precedence. A slot may
// borrow the nearest stronger model, never a weaker or unclassified one.
type StepPlan map[string]Connection

func (l *Library) Steps(ctx context.Context, r Route, lead Connection) (StepPlan, error) {
	if !r.Delegate {
		return nil, nil
	}
	if r.Harness != "opencode" || lead.GatewayID == "" {
		return nil, ErrRoute
	}
	policy, err := LoadEgress()
	if err != nil {
		return nil, err
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var data []byte
	var saved Route
	if tx.QueryRowContext(ctx, "SELECT data FROM fs_routes WHERE id=? AND data IS NOT NULL", r.ID).Scan(&data) != nil ||
		json.Unmarshal(data, &saved) != nil || saved.Revision != r.Revision || saved.Harness != r.Harness || !saved.Delegate || !slices.Contains(saved.Connections, lead.ID) {
		return nil, ErrChanged
	}
	current, err := l.getConnection(ctx, tx, lead.ID)
	if err != nil || current.Revision != lead.Revision || current.fingerprint() != lead.fingerprint() || current.GatewayID != lead.GatewayID || current.TierRevision != lead.TierRevision || current.Tier != lead.Tier || !current.Enabled {
		return nil, ErrChanged
	}
	all, err := l.list(ctx, tx)
	if err != nil {
		return nil, err
	}
	options := StepPlan{}
	live := map[string]bool{}
	for _, c := range all {
		if c.GatewayID != lead.GatewayID || c.Format != lead.Format || c.KeyRef != lead.KeyRef || c.BaseURL != lead.BaseURL || !slices.Contains(tiers, c.Tier) || !c.Enabled {
			continue
		}
		ok, e := eligible(ctx, tx, c, r.Harness, policy)
		if e != nil {
			return nil, e
		}
		if !ok {
			continue
		}
		ok, real, e := confirmed(ctx, tx, c, r.Harness)
		if e != nil {
			return nil, e
		}
		if !ok {
			continue
		}
		prev, exists := options[c.Tier]
		// Prefer actual CLI observations, then the pinned lead, then stable ID order.
		if !exists || real && !live[c.Tier] || real == live[c.Tier] && (c.ID == lead.ID || prev.ID != lead.ID && c.Model < prev.Model) {
			options[c.Tier] = c
			live[c.Tier] = real
		}
	}
	var best Connection
	for _, tier := range tiers {
		if c, ok := options[tier]; ok {
			best = c
		}
		if best.ID != "" {
			options[tier] = best
		}
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("no confirmed step model for gateway %s", lead.GatewayID)
	}
	return options, tx.Commit()
}

// Prefer the most recent protocol outcome. Neither a catalog read nor a
// successful test assigns quality. Only the operator's tier does that.
func confirmed(ctx context.Context, tx *sql.Tx, c Connection, harness string) (bool, bool, error) {
	var data []byte
	var d Diagnostic
	err := tx.QueryRowContext(ctx, "SELECT result FROM fs_diagnostics WHERE id=? AND revision=?", c.ID, c.Revision).Scan(&data)
	if err != nil && err != sql.ErrNoRows {
		return false, false, err
	}
	if err == nil && json.Unmarshal(data, &d) != nil {
		return false, false, nil
	}
	var status string
	var at, delay int64
	var target []byte
	err = tx.QueryRowContext(ctx, "SELECT status,observed,delay,target FROM fs_inference WHERE id=? AND revision=? AND harness=?", c.ID, c.Revision, harness).Scan(&status, &at, &delay, &target)
	if err != nil && err != sql.ErrNoRows {
		return false, false, err
	}
	if err == nil {
		item, ok := inferenceStatus(time.Now(), c, harness, status, at, delay, target)
		if ok && !item.ObservedAt.Before(d.ObservedAt) {
			return item.Status == "success", true, nil
		}
	}
	return d.Status == "success" && d.HTTP == 200 && !d.ObservedAt.IsZero(), false, nil
}
