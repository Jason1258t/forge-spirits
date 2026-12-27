package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Diagnostic is an explicitly budgeted synthetic probe, never a harness call.
type Diagnostic struct {
	Status     string    `json:"status"`
	HTTP       int       `json:"http"`
	LatencyMS  int64     `json:"latencyMs"`
	ObservedAt time.Time `json:"observedAt"`
}

// Diagnose reserves one immutable target before its only possible POST. On
// lost acknowledgement the caller can read the matrix or replay the receipt.
func (l *Library) Diagnose(ctx context.Context, actor, key, id string, revision int64) (Diagnostic, error) {
	var d Diagnostic
	if actor == "" || key == "" || len(key) > 160 || !idRE.MatchString(id) || revision <= 0 {
		return d, ErrInvalid
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "diagnose/v1:%s:%d", id, revision)))
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	var old string
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT intent,result FROM fs_changes WHERE actor=? AND key=?", actor, key).Scan(&old, &raw)
	if err == nil {
		if old != hash {
			return d, ErrReuse
		}
		if json.Unmarshal(raw, &d) != nil {
			return d, ErrProbeUnknown
		}
		return d, nil
	}
	if err != sql.ErrNoRows {
		return d, err
	}
	c, err := l.getConnection(ctx, tx, id)
	if err != nil {
		return d, err
	}
	if c.Revision != revision || c.GatewayID == "" || !c.Enabled {
		return d, ErrConflict
	}
	client, err := NewEgressClient(c.BaseURL)
	if err != nil {
		return d, ErrInvalid
	}
	defer client.CloseIdleConnections()
	secret, err := c.key()
	if err != nil {
		return d, ErrKey
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO fs_changes VALUES(?,?,?,x'')", actor, key, hash); err != nil {
		return d, err
	}
	op := rand.Text()
	d = Diagnostic{Status: "unknown", ObservedAt: time.Now().UTC()}
	raw, _ = json.Marshal(d)
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO fs_diagnostics VALUES(?,?,?,?)", id, revision, op, raw); err != nil {
		return d, err
	}
	if tx.Commit() != nil {
		return d, ErrProbeUnknown
	}
	d = c.diagnose(ctx, client, secret)
	raw, _ = json.Marshal(d)
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	write, err := l.db.BeginTx(save, nil)
	if err != nil {
		return d, ErrProbeUnknown
	}
	defer write.Rollback()
	if _, err = write.ExecContext(save, "UPDATE fs_changes SET result=? WHERE actor=? AND key=? AND intent=? AND result=x''", raw, actor, key, hash); err != nil {
		return d, ErrProbeUnknown
	}
	if _, err = write.ExecContext(save, "UPDATE fs_diagnostics SET result=? WHERE id=? AND op=?", raw, id, op); err != nil || write.Commit() != nil {
		return d, ErrProbeUnknown
	}
	return d, nil
}

func (c Connection) diagnose(ctx context.Context, cl *http.Client, secret string) (d Diagnostic) {
	start := time.Now()
	defer func() { d.ObservedAt = time.Now().UTC(); d.LatencyMS = time.Since(start).Milliseconds() }()
	d.Status = "unknown"
	ctx, stop := context.WithTimeout(ctx, 18*time.Second)
	defer stop()
	const prompt = "Reply OK."
	body := map[string]any{"model": c.Model, "max_tokens": 16, "messages": []any{map[string]string{"role": "user", "content": prompt}}}
	path := "/chat/completions"
	switch c.Format {
	case Messages:
		path = "/v1/messages"
	case Responses:
		path = "/responses"
		body = map[string]any{"model": c.Model, "max_output_tokens": 16, "input": prompt, "store": false}
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", c.BaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.GetBody = nil
	auth(req, c, secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := cl.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	d.HTTP = res.StatusCode
	if res.StatusCode >= 300 {
		d.Status = "error"
		return
	}
	if res.StatusCode != 200 {
		return
	}
	stream := strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream")
	if !stream && !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxEventBytes+1))
	if err != nil || len(data) > maxEventBytes {
		return
	}
	obs := Observation{Outcome: "unknown"}
	m := meter{start: start, obs: &obs, format: c.Format}
	if m.feed(data, stream) {
		m.finish(stream)
		d.Status = obs.Outcome
	}
	return
}
