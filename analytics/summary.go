package analytics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"forge.local/analytics/snapshot"
)

type Item struct {
	Model             string `json:"model"`
	Harness           string `json:"harness"`
	Origin            string `json:"origin"`
	Requests          int64  `json:"requests"`
	Calls             int64  `json:"calls"`
	Errors            int64  `json:"errors"`
	ReroutedCalls     int64  `json:"reroutedCalls"`
	UnmatchedCalls    int64  `json:"unmatchedCalls"`
	UnknownCalls      int64  `json:"unknownCalls"`
	TTFTSamples       int64  `json:"ttftSamples"`
	TokenSamples      int64  `json:"tokenSamples"`
	KnownOutputTokens *int64 `json:"knownOutputTokens"`
	TTFTP95Ms         *int64 `json:"ttftP95Ms"`
	OutputTokens      *int64 `json:"outputTokens"`
	Passed            int64  `json:"passed"`
	Failed            int64  `json:"failed"`
}
type Summary struct {
	ExportedAt string `json:"exportedAt,omitempty"`
	Items      []Item `json:"items"`
}

// table is one of two internal constants. Both engines use identical aggregates.
func summaryQuery(table string) string {
	producer := "'local'"
	if table == "forge_analytics.events" {
		producer = "producer"
	}
	return `
 WITH observations AS (
   SELECT ` + producer + ` AS source, payload->>'requestId' AS request_id,
          payload->>'model' AS model, payload->>'harness' AS harness,
          payload->>'origin' AS origin, payload->>'kind' AS kind,
          payload->>'outcome' AS outcome, CAST(payload->>'ttftMs' AS INTEGER) AS ttft,
          CAST(payload->>'outputTokens' AS INTEGER) AS tokens FROM ` + table + `
 ), ranked AS (
   SELECT *, max(CASE WHEN kind='request' THEN model END) OVER
             (PARTITION BY source,harness,origin,request_id) AS requested_model,
          count(ttft) OVER (PARTITION BY model,harness,origin) AS n,
          row_number() OVER (PARTITION BY model,harness,origin ORDER BY ttft NULLS LAST) AS pos
   FROM observations
 )
 SELECT model,harness,origin,
  count(*) FILTER(WHERE kind='request'), count(*) FILTER(WHERE kind='call'),
  count(*) FILTER(WHERE outcome='error'),
  count(*) FILTER(WHERE kind='call' AND requested_model<>model),
  count(*) FILTER(WHERE kind='call' AND requested_model IS NULL),
  count(*) FILTER(WHERE kind='call' AND outcome='unknown'), count(ttft), count(tokens), sum(tokens),
  max(ttft) FILTER(WHERE n>=20 AND pos=(95*n+99)/100),
  CASE WHEN count(tokens)=count(*) FILTER(WHERE kind='call') THEN sum(tokens) END,
  count(*) FILTER(WHERE outcome='passed'), count(*) FILTER(WHERE outcome='failed')
 FROM ranked GROUP BY model,harness,origin ORDER BY model,harness,origin`
}

type summaryRows interface {
	Next() bool
	Scan(...any) error
	Err() error
}

// Summary uses nearest rank on known TTFTs. Any missing usage makes the total unknown.
func (s *Store) Summary(ctx context.Context) (Summary, error) {
	out := Summary{Items: []Item{}}
	rows, err := s.db.QueryContext(ctx, summaryQuery("events"))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	return readSummary(rows)
}

func readSummary(rows summaryRows) (Summary, error) {
	out := Summary{Items: []Item{}}
	for rows.Next() {
		var i Item
		if err := rows.Scan(&i.Model, &i.Harness, &i.Origin, &i.Requests, &i.Calls, &i.Errors, &i.ReroutedCalls, &i.UnmatchedCalls, &i.UnknownCalls, &i.TTFTSamples, &i.TokenSamples, &i.KnownOutputTokens, &i.TTFTP95Ms, &i.OutputTokens, &i.Passed, &i.Failed); err != nil {
			return out, err
		}
		out.Items = append(out.Items, i)
	}
	return out, rows.Err()
}

// Export publishes a complete snapshot atomically for a local panel reader.
func (s *Store) Export(ctx context.Context, path string) error {
	// Do not let an export replace the local outbox or a live journal.
	if info, err := os.Stat(path); err == nil {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if db, err := os.Stat(s.path + suffix); err == nil && os.SameFile(info, db) {
				return ErrInvalid
			}
		}
	}
	sum, err := s.Summary(ctx)
	if err != nil {
		return err
	}
	// A rejected admission may have been retried. Warn conservatively
	// without treating the cumulative counter as a number of lost calls.
	var rejected bool
	if err := s.db.QueryRowContext(ctx, "SELECT rejected>0 FROM queue_state WHERE singleton=1").Scan(&rejected); err != nil {
		return err
	}
	if rejected {
		if err := snapshot.MarkIncomplete(path); err != nil {
			return err
		}
	}
	return sum.Export(path)
}

func (sum Summary) Export(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".fs-summary-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	sum.ExportedAt = time.Now().UTC().Format(time.RFC3339Nano)
	err = json.NewEncoder(f).Encode(sum)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
