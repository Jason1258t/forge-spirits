package gateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	inferenceDelay    = time.Minute
	maxInferenceDelay = 7 * 24 * time.Hour
)

// Inference is the last observed wire outcome for one harness. It says
// nothing about the quality of the answer or the completion of a task.
type Inference struct {
	Stats      *PoolStats `json:"stats,omitempty"`
	Harness    string     `json:"harness"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	ObservedAt time.Time  `json:"observedAt"`
	RetryAfter *time.Time `json:"retryAfter"`
}

func (c Connection) target() []string {
	return []string{c.ID, c.Format, c.BaseURL, c.Model, c.KeyRef}
}

func (c Connection) fingerprint() [32]byte {
	b, _ := json.Marshal(c.target())
	return sha256.Sum256(b)
}

// Use only the provider's bounded delay, never the raw header. A malformed
// value or a past date uses the ordinary short exclusion window.
func retryDelay(now time.Time, header string) time.Duration {
	if seconds, err := strconv.ParseUint(header, 10, 64); err == nil && seconds > 0 {
		return time.Duration(min(seconds, uint64(maxInferenceDelay/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil && at.After(now) {
		return min(at.Sub(now), maxInferenceDelay)
	}
	return inferenceDelay
}

// Capture the immutable, actual target before the next 429 candidate can
// replace it. No provider text, URL, credentials or retry header are retained.
func (o *Observation) complete(c Connection, retryHeader string) {
	o.revision = c.Revision
	o.target = c.fingerprint()
	o.observed = time.Now().UTC()
	o.delay = 0
	if o.HTTPStatus == http.StatusTooManyRequests && o.Outcome == "error" && !limitReason(o.reason) {
		o.reason = "http_429"
	}
	if o.Outcome == "success" {
		return
	}
	switch o.HTTPStatus {
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		o.delay = retryDelay(o.observed, retryHeader)
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusRequestTimeout:
		o.delay = inferenceDelay
	default:
		// Other 4xx responses (e.g. invalid input) are request-specific.
		if o.Outcome == "unknown" || o.HTTPStatus >= 500 || o.HTTPStatus < 400 {
			o.delay = inferenceDelay
		}
	}
}

// RecordInference consumes an observation from StartRoutes. It is independent
// of analytics. Never relabel a late result with a replacement connection.
func (l *Library) RecordInference(ctx context.Context, harness string, o Observation) error {
	if o.observed.IsZero() || o.revision <= 0 || !validOutcome(o.Outcome) {
		return ErrInvalid
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var data []byte
	err = tx.QueryRowContext(ctx, "SELECT data FROM fs_connections WHERE id=? AND revision=? AND data IS NOT NULL", o.ConnectionID, o.revision).Scan(&data)
	if err == sql.ErrNoRows {
		return nil // obsolete launch
	}
	if err != nil {
		return err
	}
	c, err := decode(data)
	if err != nil || c.Revision != o.revision || c.fingerprint() != o.target || c.Model != o.Model || !slices.Contains(c.Harnesses, harness) {
		return ErrInvalid
	}
	if err := recordPoolCall(ctx, tx, c, harness, o); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO fs_inference(id,harness,revision,target,observed,status,delay)
VALUES(?,?,?,?,?,?,?)
ON CONFLICT(id,harness) DO UPDATE SET
 revision=excluded.revision,target=excluded.target,observed=excluded.observed,status=excluded.status,delay=excluded.delay
WHERE revision<>excluded.revision OR target<>excluded.target OR observed<excluded.observed`,
		c.ID, harness, c.Revision, o.target[:], o.observed.UnixNano(), o.Outcome, int64(o.delay))
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 0 {
		_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO fs_inference_reason(id,harness,observed,reason) VALUES(?,?,?,?)",
			c.ID, harness, o.observed.UnixNano(), inferenceReason(o.Outcome, o.reason))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Bound both writes and reads. An older client can update fs_inference
// without writing a reason, so the timestamp must match as well.
func inferenceReason(status, reason string) string {
	if status == "error" && limitReason(reason) ||
		status == "unknown" && (reason == "deadline_exceeded" || reason == "canceled") {
		return reason
	}
	return ""
}

func validOutcome(status string) bool {
	return status == "success" || status == "error" || status == "unknown"
}

// The matrix and selection share the same validation, including a hard
// bound on persisted delays and rejection of future timestamps.
func inferenceStatus(now time.Time, c Connection, harness, status string, observed, delay int64, target []byte) (Inference, bool) {
	at := time.Unix(0, observed).UTC()
	if observed <= 0 || at.After(now) || !validOutcome(status) || !slices.Contains(c.Harnesses, harness) ||
		len(target) != sha256.Size || [32]byte(target) != c.fingerprint() ||
		delay < 0 || delay > int64(maxInferenceDelay) || status == "success" && delay != 0 {
		return Inference{}, false
	}
	item := Inference{Harness: harness, Status: status, ObservedAt: at}
	if until := at.Add(time.Duration(delay)); now.Before(until) {
		item.RetryAfter = &until
	}
	return item, true
}

// Limit contains only local fields. An absent serving confirmation has
// no provider deadline. Neither case authorizes a replay.
type Limit struct {
	Reason     string
	RetryAfter time.Time
	Calls      int64
}

func (l *Limit) Error() string {
	if l.Reason == "sybil_not_live" {
		return "Sybil: no fresh serving=live confirmation. Check the catalog and egress policy."
	}
	return "gateway " + l.Reason + " retryAfter=" + l.RetryAfter.UTC().Format(time.RFC3339Nano) + ". Please verify tool effects before retrying."
}

func limitReason(s string) bool {
	return s == "http_429" || s == "wake_limit" || s == "free_capacity_full"
}

const inferenceQuery = `SELECT i.status,i.observed,i.delay,i.target,coalesce(r.reason,'')
 FROM fs_inference i LEFT JOIN fs_inference_reason r ON r.id=i.id AND r.harness=i.harness AND r.observed=i.observed
 WHERE i.id=? AND i.revision=? AND i.harness=?`

func (o Observation) Limit() *Limit {
	if o.Outcome != "error" || o.HTTPStatus != 429 || !limitReason(o.reason) {
		return nil
	}
	return &Limit{Reason: o.reason, RetryAfter: o.observed.Add(o.delay)}
}

// Inspect only a complete rejection. Never retain arbitrary provider fields.
func rejectionReason(body []byte) string {
	var v struct {
		Message, Code, Type string
		Error               json.RawMessage
	}
	var e struct{ Message, Code, Type string }
	msg := string(body)
	if json.Unmarshal(body, &v) == nil {
		var plain string
		if json.Unmarshal(v.Error, &e) != nil {
			_ = json.Unmarshal(v.Error, &plain)
		}
		msg = strings.Join([]string{v.Message, v.Code, v.Type, e.Message, e.Code, e.Type, plain}, " ")
	}
	msg = strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(msg))
	switch {
	case strings.Contains(msg, "free capacity is full"), strings.Contains(msg, "free capacity full"):
		return "free_capacity_full"
	case (strings.Contains(msg, "wake") || strings.Contains(msg, "waking")) && (strings.Contains(msg, "limit") || strings.Contains(msg, "quota") || strings.Contains(msg, "exhaust")):
		return "wake_limit"
	}
	return "http_429"
}
