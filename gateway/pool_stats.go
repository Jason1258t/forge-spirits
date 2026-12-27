package gateway

import (
	"context"
	"database/sql"
	"time"
)

// Per-target window of real wire calls. A shared model name is insufficient
// to attribute usage to a subscription. No task or quality claims here.
type PoolStats struct {
	Speed        *SpeedStats `json:"speed,omitempty"`
	Calls        int64       `json:"calls"`
	Errors       int64       `json:"errors"`
	Unknown      int64       `json:"unknown"`
	OutputTokens *int64      `json:"outputTokens"`
	TTFTP95      *int64      `json:"ttftP95Ms"`
}

const poolStatsSchema = `
 CREATE TABLE IF NOT EXISTS fs_pool_calls(
 id TEXT NOT NULL, harness TEXT NOT NULL, revision INTEGER NOT NULL,
 call TEXT NOT NULL, observed INTEGER NOT NULL, status TEXT NOT NULL,
 tokens INTEGER, ttft INTEGER, PRIMARY KEY(id,harness,call));
 CREATE INDEX IF NOT EXISTS pool_recent ON fs_pool_calls(id,harness,observed DESC);
 -- Keep the old insert layout usable during rolling upgrades. A row here
 -- attests live origin. Older calls have no reliable origin.
 CREATE TABLE IF NOT EXISTS fs_pool_speed(
 id TEXT NOT NULL, harness TEXT NOT NULL, call TEXT NOT NULL,
 duration INTEGER, gap INTEGER, chars REAL, rate REAL,
 PRIMARY KEY(id,harness,call));
 CREATE TRIGGER IF NOT EXISTS pool_speed_expire AFTER DELETE ON fs_pool_calls
 BEGIN DELETE FROM fs_pool_speed WHERE id=OLD.id AND harness=OLD.harness AND call=OLD.call; END;`

func recordPoolCall(ctx context.Context, tx *sql.Tx, c Connection, harness string, o Observation) error {
	if c.GatewayID == "" && o.Origin != "live" || o.CallID == "" || o.observed.After(time.Now()) {
		return nil
	}
	if o.OutputTokens != nil && (*o.OutputTokens < 0 || *o.OutputTokens > 2147483647) {
		o.OutputTokens = nil
	}
	if o.TTFTMs != nil && (*o.TTFTMs < 0 || *o.TTFTMs > 2147483647) {
		o.TTFTMs = nil
	}
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO fs_pool_calls VALUES(?,?,?,?,?,?,?,?)", c.ID, harness, c.Revision, o.CallID, o.observed.UnixNano(), o.Outcome, o.OutputTokens, o.TTFTMs)
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err != nil || added == 0 {
		return err
	}
	if o.Origin == "live" {
		tokens := o.OutputTokens
		if o.mixed {
			tokens = nil
		}
		chars, rate := o.timing.Rates(tokens)
		if _, err = tx.ExecContext(ctx, "INSERT INTO fs_pool_speed VALUES(?,?,?,?,?,?,?)", c.ID, harness, o.CallID, o.durationMs, o.timing.MaxGapMs, chars, rate); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM fs_pool_calls WHERE rowid IN
 (SELECT rowid FROM fs_pool_calls WHERE id=? AND harness=? ORDER BY observed DESC,call LIMIT -1 OFFSET 100)`, c.ID, harness)
	return err
}

// Nearest-rank p95 needs at least 20 known first-token timings. SQL NULL
// distinguishes an incomplete output-token total from zero tokens.
const poolStatsQuery = `WITH ranked AS (
 SELECT id,harness,revision,call,observed,status,tokens,ttft,
 row_number() OVER (PARTITION BY id,harness,revision ORDER BY ttft NULLS LAST) AS rank,
 count(ttft) OVER (PARTITION BY id,harness,revision) AS n
 FROM fs_pool_calls
), stats AS (
 SELECT id,harness,revision,count(*) calls,sum(status='error') errors,sum(status='unknown') unknowns,
 CASE WHEN count(tokens)=count(*) THEN sum(tokens) END AS tokens,
 max(CASE WHEN n>=20 AND rank=(n*95+99)/100 THEN ttft END) AS p95,
 json_group_array(json_object('At',observed,'Status',status,'TTFT',ttft,'Duration',duration,
 'MaxGap',gap,'Chars',chars,'Tokens',rate)) FILTER (WHERE speed.call IS NOT NULL) AS samples
 FROM ranked LEFT JOIN fs_pool_speed speed USING(id,harness,call)
 GROUP BY id,harness,revision
) `
