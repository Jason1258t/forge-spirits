package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

const sybilBase = "https://api.hub.sybil.com/v1"
const sybilCatalog = "https://api.hub.sybil.com/hub/catalog"

// Public serving metadata can only narrow the authenticated model list.
// Never forward a key, follow a redirect or borrow the /v1 egress permission.
func sybilServing(ctx context.Context) map[string]string {
	cl, err := NewEgressClient(sybilCatalog)
	if err != nil {
		return nil
	}
	defer cl.CloseIdleConnections()
	return readServing(ctx, cl)
}

func readServing(ctx context.Context, cl *http.Client) map[string]string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sybilCatalog, nil)
	if err != nil {
		return nil
	}
	res, err := cl.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	var entries []struct{ ID, Serving string }
	if err != nil || len(b) > 8<<20 || json.Unmarshal(b, &entries) != nil || len(entries) > 5000 {
		return nil
	}
	out := make(map[string]string, len(entries))
	for _, m := range entries {
		if m.ID == "" {
			continue
		}
		if _, duplicate := out[m.ID]; duplicate {
			out[m.ID] = "sybil_unknown"
			continue
		}
		switch m.Serving {
		case "live":
			out[m.ID] = "sybil_live"
		case "checkpointed", "sleeping":
			out[m.ID] = "sybil_sleeping"
		case "coming_soon":
			out[m.ID] = "sybil_coming_soon"
		default:
			out[m.ID] = "sybil_unknown"
		}
	}
	return out
}

func applyServing(models map[string]ModelInfo, serving map[string]string) {
	for id, m := range models {
		m.serving = serving[id]
		if m.serving == "" {
			m.serving = "sybil_unknown"
		}
		models[id] = m
	}
}

func (m ModelInfo) detail() string {
	if m.serving != "" {
		return m.serving
	}
	return "model_listed"
}

func listedDetail(detail string) bool { return detail == "model_listed" || detail == "sybil_live" }

// PrepareLaunch refreshes Sybil before ranking, including previously sleeping
// candidates. Select and ResolveRoute remain passive. No transaction spans I/O.
func (l *Library) PrepareLaunch(ctx context.Context, route string, ids []string) error {
	return l.prepareLaunch(ctx, route, ids, l.discover)
}

func (l *Library) prepareLaunch(ctx context.Context, route string, ids []string, discover func(context.Context, Gateway, string) (map[string]ModelInfo, string)) error {
	var targets []Connection
	if route != "" {
		tx, err := l.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		_, targets, err = l.routeTargets(ctx, tx, route)
		tx.Rollback()
		if err != nil {
			return err
		}
	} else {
		for _, id := range ids {
			c, err := l.Get(ctx, id)
			if err != nil {
				return err
			}
			targets = append(targets, c)
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	type snapshot struct {
		models map[string]ModelInfo
		detail string
	}
	catalogs := map[Gateway]snapshot{}
	source := func(c Connection) Gateway {
		// discover validates a synthetic catalog connection before reading the
		// key. Keep its required name stable across models sharing a binding.
		return Gateway{ID: c.GatewayID, Name: "Sybil", BaseURL: c.BaseURL, Format: c.Format, KeyRef: c.KeyRef}
	}
	for _, c := range targets {
		if c.BaseURL != sybilBase || !c.Enabled {
			continue
		}
		if _, ok := catalogs[source(c)]; ok {
			continue
		}
		models, detail := discover(probeCtx, source(c), "")
		catalogs[source(c)] = snapshot{models, detail}
	}
	if len(catalogs) == 0 {
		return nil
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, c := range targets {
		s, ok := catalogs[source(c)]
		if !ok || c.BaseURL != sybilBase || !c.Enabled {
			continue
		}
		detail := s.detail
		if detail == "" {
			detail = "model_not_listed"
			if m, ok := s.models[c.Model]; ok {
				detail = m.detail()
			}
		}
		raw, _ := json.Marshal(Probe{OK: listedDetail(detail), Detail: detail})
		if _, err = tx.ExecContext(ctx, saveHealth, now, raw, c.ID, c.Revision); err != nil {
			return err
		}
	}
	return tx.Commit()
}
