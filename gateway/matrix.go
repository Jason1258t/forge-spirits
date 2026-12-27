package gateway

import (
	"context"
	"encoding/json"
	"time"
)

const catalogFreshness = time.Minute

// ModelMatrixItem describes one configured connection, not a successful inference.
type ModelMatrixItem struct {
	Tier         string      `json:"tier,omitempty"`
	TierRevision int64       `json:"tierRevision,omitempty"`
	Diagnostic   *Diagnostic `json:"diagnostic,omitempty"`
	ConnectionID string      `json:"connectionId"`
	Model        string      `json:"model"`
	Harnesses    []string    `json:"harnesses"`
	Enabled      bool        `json:"enabled"`
	Status       string      `json:"status"`
	Serving      string      `json:"serving,omitempty"`
	Detail       string      `json:"detail"`
	ObservedAt   *time.Time  `json:"observedAt"`
	Inference    []Inference `json:"inference,omitempty"`
}

// ModelMatrix reads a single SQLite snapshot. Never resolve credentials or
// probe a provider when a panel refreshes the matrix.
func (l *Library) ModelMatrix(ctx context.Context) ([]ModelMatrixItem, error) {
	rows, err := l.db.QueryContext(ctx, poolStatsQuery+`
SELECT c.data, CAST(coalesce(h.observed, 0) AS INTEGER), h.result,
       coalesce(i.harness,''),coalesce(i.status,''),coalesce(i.observed,0),coalesce(i.delay,0),i.target,coalesce(r.reason,''),d.result,coalesce(s.calls,0),coalesce(s.errors,0),coalesce(s.unknowns,0),s.tokens,s.p95,s.samples
FROM fs_connections c LEFT JOIN fs_health h ON h.id=c.id AND h.revision=c.revision
LEFT JOIN fs_diagnostics d ON d.id=c.id AND d.revision=c.revision
LEFT JOIN fs_inference i ON i.id=c.id AND i.revision=c.revision
LEFT JOIN fs_inference_reason r ON r.id=i.id AND r.harness=i.harness AND r.observed=i.observed
LEFT JOIN stats s ON s.id=i.id AND s.harness=i.harness AND s.revision=i.revision
WHERE c.data IS NOT NULL ORDER BY c.id,i.harness`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ModelMatrixItem{}
	now := time.Now()
	for rows.Next() {
		var data, result, target, diagnostic, samples []byte
		var observed, atNS, delay int64
		var harness, outcome, reason string
		var stats PoolStats
		if err := rows.Scan(&data, &observed, &result, &harness, &outcome, &atNS, &delay, &target, &reason, &diagnostic, &stats.Calls, &stats.Errors, &stats.Unknown, &stats.OutputTokens, &stats.TTFTP95, &samples); err != nil {
			return nil, err
		}
		c, err := decode(data)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 || items[len(items)-1].ConnectionID != c.ID {
			status, detail, at := catalogStatus(now, observed, result)
			if !c.Enabled {
				status, detail = "disabled", "disabled"
			}
			var last *Diagnostic
			var d Diagnostic
			if json.Unmarshal(diagnostic, &d) == nil && validOutcome(d.Status) && d.LatencyMS >= 0 && d.HTTP >= 0 && d.HTTP <= 999 && !d.ObservedAt.IsZero() {
				last = &d
			}
			// Keep serving separate from the human-readable detail translated
			// by Backend. Stale and legacy observations cannot establish live.
			var serving string
			if c.BaseURL == sybilBase {
				serving = "unknown"
				if status != "stale" {
					switch detail {
					case "sybil_live":
						serving = "live"
					case "sybil_sleeping":
						serving = "sleeping"
					case "sybil_coming_soon":
						serving = "coming_soon"
					}
				}
			}
			items = append(items, ModelMatrixItem{Tier: c.Tier, TierRevision: c.TierRevision, Diagnostic: last,
				ConnectionID: c.ID, Model: c.Model, Harnesses: c.Harnesses, Enabled: c.Enabled,
				Status: status, Serving: serving, Detail: detail, ObservedAt: at,
			})
		}
		if item, ok := inferenceStatus(now, c, harness, outcome, atNS, delay, target); ok {
			if stats.Calls > 0 {
				stats.Speed, err = summarizeSpeed(samples, now)
				if err != nil {
					return nil, err
				}
				item.Stats = &stats
			}
			item.Reason = inferenceReason(outcome, reason)
			row := &items[len(items)-1]
			row.Inference = append(row.Inference, item)
		}
	}
	return items, rows.Err()
}

// Share the exclusion rule between the panel, explicit selection and pinned
// routes. Only known reason codes may cross the API boundary.
func catalogStatus(now time.Time, observed int64, data []byte) (string, string, *time.Time) {
	if observed == 0 && len(data) == 0 {
		return "unknown", "not_checked", nil
	}
	p, status, ok := decodeCatalog(data)
	if observed <= 0 || observed > now.Unix() || !ok {
		return "unknown", "invalid_observation", nil
	}
	at := time.Unix(observed, 0).UTC()
	if now.Sub(at) >= catalogFreshness {
		status = "stale"
	}
	return status, p.Detail, &at
}

// Accept only recognized catalog results, including when returning a receipt.
func decodeCatalog(data []byte) (Probe, string, bool) {
	var p Probe
	if json.Unmarshal(data, &p) != nil || p.LatencyMS < 0 || p.OK != listedDetail(p.Detail) {
		return Probe{}, "", false
	}
	status := "unknown"
	switch p.Detail {
	case "model_listed", "sybil_live":
		status = "listed"
	case "sybil_sleeping", "sybil_coming_soon", "model_not_listed", "denied", "egress_denied", "rate_limited", "unreachable":
		status = "unavailable"
	case "sybil_unknown", "catalog_unsupported", "catalog_error", "invalid_catalog", "missing_key_or_binding", "invalid_url":
		// Inconclusive catalog or local probe setup. The execution process
		// independently checks its own credential binding before dispatch.
	default:
		return Probe{}, "", false
	}
	return p, status, true
}
