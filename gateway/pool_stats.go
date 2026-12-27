package gateway

import (
	"context"
	"database/sql"
	"time"
)

// Per-target window of real wire calls. A shared model name is insufficient
// to attribute usage to a subscription. No task or quality claims here.
type PoolStats struct {
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	Unknown      int64  `json:"unknown"`
	OutputTokens *int64 `json:"outputTokens"`
	TTFTP95      *int64 `json:"ttftP95Ms"`
}

const poolStatsSchema = `
 CREATE TABLE IF NOT EXISTS fs_pool_calls(
 id TEXT NOT NULL, harness TEXT NOT NULL, revision INTEGER NOT NULL,
 call TEXT NOT NULL, observed INTEGER NOT NULL, status TEXT NOT NULL,
 tokens INTEGER, ttft INTEGER, PRIMARY KEY(id,harness,call));
 CREATE INDEX IF NOT EXISTS pool_recent ON fs_pool_calls(id,harness,observed DESC);`

func recordPoolCall(ctx context.Context, tx *sql.Tx, c Connection, harness string, o Observation) error {
	if c.GatewayID == "" || o.CallID == "" || o.observed.After(time.Now()) {
		return nil
	}
	if o.OutputTokens != nil && (*o.OutputTokens < 0 || *o.OutputTokens > 2147483647) {
		o.OutputTokens = nil
	}
	if o.TTFTMs != nil && (*o.TTFTMs < 0 || *o.TTFTMs > 2147483647) {
		o.TTFTMs = nil
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO fs_pool_calls VALUES(?,?,?,?,?,?,?,?)", c.ID, harness, c.Revision, o.CallID, o.observed.UnixNano(), o.Outcome, o.OutputTokens, o.TTFTMs); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM fs_pool_calls WHERE rowid IN
 (SELECT rowid FROM fs_pool_calls WHERE id=? AND harness=? ORDER BY observed DESC,call LIMIT -1 OFFSET 100)`, c.ID, harness)
	return err
}

// Nearest-rank p95 needs at least 20 known first-token timings. SQL NULL
// distinguishes an incomplete output-token total from zero tokens.
const poolStatsQuery = `WITH ranked AS (
 SELECT id,harness,revision,status,tokens,ttft,
 row_number() OVER (PARTITION BY id,harness,revision ORDER BY ttft NULLS LAST) AS rank,
 count(ttft) OVER (PARTITION BY id,harness,revision) AS n
 FROM fs_pool_calls
), stats AS (
 SELECT id,harness,revision,count(*) calls,sum(status='error') errors,sum(status='unknown') unknowns,
 CASE WHEN count(tokens)=count(*) THEN sum(tokens) END AS tokens,
 max(CASE WHEN n>=20 AND rank=(n*95+99)/100 THEN ttft END) AS p95
 FROM ranked GROUP BY id,harness,revision
) `
