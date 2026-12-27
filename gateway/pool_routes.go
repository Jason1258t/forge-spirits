package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

var routeSlug = regexp.MustCompile("[^a-z0-9]+")

// Never claim a retired name: an older project may still reference it.
func defaultRouteID(ctx context.Context, tx *sql.Tx, g Gateway, del bool) (string, error) {
	var id string
	if del {
		err := tx.QueryRowContext(ctx, `SELECT r.id FROM fs_routes r JOIN fs_default_routes d ON r.id=d.route
 WHERE d.gateway=? AND r.revision=1 AND r.data IS NOT NULL`, g.ID).Scan(&id)
		if err == sql.ErrNoRows {
			return "", nil
		}
		return id, err
	}
	name := strings.Trim(routeSlug.ReplaceAllString(strings.ToLower(g.Name), "-"), "-")
	if name == "" {
		name = g.ID
	}
	name = name[:min(86, len(name))]
	id = name
	for i := 2; ; i++ {
		var exists bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM fs_routes WHERE id=?)", id).Scan(&exists)
		if err != nil || !exists {
			return id, err
		}
		id = fmt.Sprintf("%s-%d", name, i)
	}
}

func (l *Library) defaultRoute(ctx context.Context, tx *sql.Tx, g Gateway, id string) error {
	r := Route{ID: id, Revision: 1, Harness: "opencode", Connections: []string{}, Gateways: []string{g.ID}, MinTier: "A", MaxCalls: 8, TimeoutSeconds: 900}
	_, pins, err := r.targets(ctx, tx, l)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(r)
	result, err := tx.ExecContext(ctx, "INSERT INTO fs_routes (id,revision,data,pins) VALUES(?,1,?,?) ON CONFLICT(id) DO NOTHING", r.ID, raw, pins)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO fs_default_routes(gateway,route) VALUES(?,?)", g.ID, r.ID)
	return err
}

// Freeze the ordered scope (including credential references), not a catalog
// snapshot. A sync may change membership but cannot grant a new destination.
func (r Route) poolTargets(ctx context.Context, tx *sql.Tx, l *Library, h io.Writer) ([]Connection, error) {
	all, err := l.list(ctx, tx)
	if err != nil {
		return nil, err
	}
	var out []Connection
	for _, id := range r.Gateways {
		var raw []byte
		var g Gateway
		err = tx.QueryRowContext(ctx, "SELECT data FROM fs_gateways WHERE id=?", id).Scan(&raw)
		if err == sql.ErrNoRows {
			return nil, ErrMissing
		}
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &g) != nil || g.ID != id || !slices.Contains(Supported(g.Format), r.Harness) {
			return nil, ErrRoute
		}
		_ = json.NewEncoder(h).Encode([]string{id, g.binding()})
		if !g.Enabled {
			continue
		}
		for _, c := range all {
			if c.GatewayID == id && c.BaseURL == g.BaseURL && c.KeyRef == g.KeyRef && c.Format == g.Format && matchesTier(c.Tier, r.MinTier) {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

func matchesTier(tier, minimum string) bool {
	rank := slices.Index(tiers, tier)
	return minimum == "" || rank >= 0 && rank <= slices.Index(tiers, minimum)
}

// Resolve one candidate per subscription. The catalog guard may try the next
// subscription before a launch. No relay ever receives a mixed plan.
func (r Route) ranked(ctx context.Context, tx *sql.Tx, plan []Connection) ([]Connection, error) {
	best := map[string]Connection{}
	actual := map[string]bool{}
	for _, c := range plan {
		ok, real, err := confirmed(ctx, tx, c, r.Harness)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		id := c.GatewayID
		prev, exists := best[id]
		if !exists || slices.Index(tiers, c.Tier) > slices.Index(tiers, prev.Tier) || c.Tier == prev.Tier && (real && !actual[id] || real == actual[id] && c.Model < prev.Model) {
			best[id] = c
			actual[id] = real
		}
	}
	out := []Connection{}
	for _, id := range r.Gateways {
		if c, ok := best[id]; ok {
			out = append(out, c)
		}
	}
	return out, nil
}
