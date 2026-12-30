package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"forge.local/gateway/opencode"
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
		c.keyDir = l.keyDir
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
	return l.LaunchSteps(ctx, r, []Connection{lead}, false)
}

// stepTargets verifies the saved operator scope before catalog I/O and again
// in the launch snapshot. Pool membership can change, its bindings cannot.
func (l *Library) stepTargets(ctx context.Context, tx *sql.Tx, r Route, plan []Connection) ([]Connection, error) {
	var data, pins []byte
	var saved Route
	if tx.QueryRowContext(ctx, "SELECT data,pins FROM fs_routes WHERE id=? AND data IS NOT NULL", r.ID).Scan(&data, &pins) != nil ||
		json.Unmarshal(data, &saved) != nil || !saved.valid() || !saved.Delegate || saved.ID != r.ID || saved.Revision != r.Revision ||
		saved.Harness != r.Harness || saved.MinTier != r.MinTier || saved.MaxCalls != r.MaxCalls || saved.TimeoutSeconds != r.TimeoutSeconds ||
		!slices.Equal(saved.Gateways, r.Gateways) || !slices.Equal(saved.Connections, r.Connections) || saved.FallbackOnLimit != r.FallbackOnLimit {
		return nil, ErrChanged
	}
	targets, currentPins, err := saved.targets(ctx, tx, l)
	if err != nil || !bytes.Equal(pins, currentPins) {
		return nil, ErrChanged
	}
	remaining := targets
	for _, advisor := range plan {
		index := slices.IndexFunc(remaining, func(c Connection) bool { return c.ID == advisor.ID })
		if index < 0 || !sameStepTarget(remaining[index], advisor) || !matchesTier(advisor.Tier, saved.MinTier) || !matchesTier(advisor.Tier, "A") {
			return nil, ErrChanged
		}
		remaining = remaining[index+1:]
	}
	if len(saved.Gateways) > 0 {
		return targets, nil
	}
	all, err := l.list(ctx, tx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(c Connection) bool { return !sameSubscription(c, plan[0]) }), nil
}

type stepCatalogs map[string]map[string]ModelInfo

func (listed stepCatalogs) includes(c Connection) bool {
	if listed == nil {
		return true
	}
	m, ok := listed[c.GatewayID][c.Model]
	return ok && listedDetail(m.detail())
}

// Read at most one catalog per enabled gateway outside the transaction.
// Missing catalogs exclude only their own models, even for equal model IDs.
func (l *Library) stepCatalogs(ctx context.Context, r Route, plan []Connection, policy *Egress) (stepCatalogs, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	targets, err := l.stepTargets(ctx, tx, r, plan)
	tx.Rollback()
	if err != nil {
		return nil, err
	}
	var sources []Connection
	for _, c := range targets {
		if !c.Enabled || !slices.Contains(tiers, c.Tier) || slices.ContainsFunc(sources, func(p Connection) bool { return p.GatewayID == c.GatewayID }) {
			continue
		}
		sources = append(sources, c)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	end, _ := ctx.Deadline()
	listed := stepCatalogs{}
	for i, c := range sources {
		key, e := c.key()
		if e != nil {
			continue
		}
		client, e := policy.client(c.BaseURL, true)
		if e != nil {
			continue
		}
		check, stop := context.WithTimeout(ctx, time.Until(end)/time.Duration(len(sources)-i))
		models, detail := c.catalog(check, key, client)
		stop()
		client.CloseIdleConnections()
		if detail == "" {
			listed[c.GatewayID] = models
		}
	}
	return listed, nil
}

// LaunchSteps builds a single tier matrix across the approved route. The
// advisor minimum does not restrict which tiers can perform smaller steps.
func (l *Library) LaunchSteps(ctx context.Context, r Route, plan []Connection, requireCatalog bool) (StepPlan, error) {
	if !r.Delegate {
		return nil, nil
	}
	if len(plan) == 0 || r.Harness != "opencode" || plan[0].GatewayID == "" || plan[0].Format != Chat || len(plan) > 1 && !r.FallbackOnLimit {
		return nil, ErrRoute
	}
	lead := plan[0]
	policy, err := LoadEgress()
	if err != nil {
		return nil, err
	}
	var listed stepCatalogs
	if requireCatalog {
		listed, err = l.stepCatalogs(ctx, r, plan, policy)
		if err != nil {
			return nil, err
		}
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	all, err := l.stepTargets(ctx, tx, r, plan)
	if err != nil {
		return nil, err
	}
	var wait Limit
	for _, advisor := range plan {
		ok, err := wait.eligible(ctx, tx, advisor, r.Harness, policy)
		if err != nil {
			return nil, err
		}
		if !ok || !listed.includes(advisor) {
			return nil, ErrChanged
		}
		if len(r.Gateways) > 0 {
			ok, _, err := confirmed(ctx, tx, advisor, r.Harness)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrChanged
			}
		}
	}
	options := StepPlan{}
	live := map[string]bool{}
	for _, c := range all {
		if !slices.Contains(tiers, c.Tier) || !c.Enabled || !listed.includes(c) {
			continue
		}
		ok, e := wait.eligible(ctx, tx, c, r.Harness, policy)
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
		// poolTargets visits subscriptions in route order. Within a tier
		// and subscription, prefer observed CLI use, the lead, then model ID.
		if !exists || c.GatewayID == prev.GatewayID && (real && !live[c.Tier] || real == live[c.Tier] && (c.ID == lead.ID || prev.ID != lead.ID && c.Model < prev.Model)) {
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
		return nil, fmt.Errorf("no confirmed step model for route %s", r.ID)
	}
	return options, tx.Commit()
}

func sameSubscription(a, b Connection) bool {
	return a.GatewayID == b.GatewayID && a.BaseURL == b.BaseURL && a.KeyRef == b.KeyRef && a.keyDir == b.keyDir && a.Format == b.Format
}

func sameStepTarget(a, b Connection) bool {
	return sameSubscription(a, b) && a.Enabled && b.Enabled && a.ID == b.ID && a.Model == b.Model && a.Revision == b.Revision && a.Tier == b.Tier && a.TierRevision == b.TierRevision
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
	var status, reason string
	var at, delay int64
	var target []byte
	err = tx.QueryRowContext(ctx, inferenceQuery, c.ID, c.Revision, harness).Scan(&status, &at, &delay, &target, &reason)
	if err != nil && err != sql.ErrNoRows {
		return false, false, err
	}
	if err == nil {
		item, ok := inferenceStatus(time.Now(), c, harness, status, at, delay, target)
		if ok && !item.ObservedAt.Before(d.ObservedAt) {
			if item.Status != "error" || !limitReason(reason) || item.RetryAfter != nil {
				return item.Status == "success", true, nil
			}
			// A temporary refusal cannot establish protocol compatibility.
			// Recover a prior success only for this exact revision and CLI.
			var success int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(observed),0) FROM fs_pool_calls WHERE id=? AND revision=? AND harness=? AND status='success' AND observed<?`, c.ID, c.Revision, harness, at).Scan(&success); err != nil {
				return false, false, err
			}
			if success > 0 && time.Unix(0, success).After(d.ObservedAt) {
				return true, true, nil
			}
		}
	}
	return d.Status == "success" && d.HTTP == 200 && !d.ObservedAt.IsZero(), false, nil
}

// stepSession is owned by the serialized relay. A system marker alone is
// insufficient: only an accepted advisor tool call opens a child turn.
type stepSession struct {
	slots           map[string]int
	seen            map[string]bool
	child           string
	advisor, worker opencode.Turn
}

func (s *stepSession) turn(child bool) *opencode.Turn {
	if child {
		return &s.worker
	}
	return &s.advisor
}

func (s *stepSession) authorize(payload map[string]json.RawMessage, model string, child bool) opencode.Action {
	profile := "forge-advisor"
	if child {
		if s.child != model {
			return opencode.Deny
		}
		profile = model
	}
	var messages []opencode.Message
	if json.Unmarshal(payload["messages"], &messages) != nil || len(messages) < 1 || messages[0].Role != "system" || !strings.HasPrefix(messages[0].Text(), "Forge Spirits / "+profile+"\n") {
		return opencode.Deny
	}
	turn := s.turn(child)
	next := *turn
	action := next.Request(messages[1:])
	// The advisor may acknowledge a launch or compact its own history while
	// its child runs. Neither path authorizes another advisor step.
	if action == opencode.Deny || !child && s.child != "" && action == opencode.Run {
		return opencode.Deny
	}
	if action == opencode.Compact {
		delete(payload, "tools")
		delete(payload, "tool_choice")
	} else if !s.restrictTools(payload, child) {
		return opencode.Deny
	}
	*turn = next
	return action
}

func (s *stepSession) restrictTools(payload map[string]json.RawMessage, child bool) bool {
	// The native schema advertises model overrides, background execution and
	// session reuse. Offer only the sequential, launch-scoped subset.
	var tools []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	if json.Unmarshal(payload["tools"], &tools) != nil {
		return false
	}
	hasDelegate := false
	allowed := tools[:0]
	for _, tool := range tools {
		switch tool.Function.Name {
		case "read", "grep", "glob", "edit", "write", "shell", "skill", "subagent":
			allowed = append(allowed, tool)
		default:
			continue
		}
		fn := &allowed[len(allowed)-1].Function
		if fn.Name != "subagent" {
			continue
		}
		if child || hasDelegate {
			return false
		}
		hasDelegate = true
		var names []string
		for name := range s.slots {
			names = append(names, name)
		}
		slices.Sort(names)
		fn.Description = "Delegate one step to the profile for its minimum tier. Wait for its result before the next step."
		fn.Parameters, _ = json.Marshal(map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"agent", "description", "prompt"},
			"properties": map[string]any{"agent": map[string]any{"type": "string", "enum": names},
				"description": map[string]string{"type": "string"}, "prompt": map[string]string{"type": "string"}},
		})
	}
	if !child && !hasDelegate {
		return false
	}
	payload["tools"], _ = json.Marshal(allowed)
	return true
}

// Only delegated OpenCode Chat streams pass this barrier. Keep at most one
// bounded response in memory until a clean EOF and [DONE]. Never release a
// partial or unapproved tool call to the CLI, even when arguments span events.
type stepReply struct {
	wire             []byte
	id, name, finish string
	args             strings.Builder
	content          strings.Builder
	summary          bool
}

func (r *stepReply) read(ctx context.Context, body io.Reader, m *meter) bool {
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if ctx.Err() != nil || n > 0 && !m.feed(buf[:n], true) {
			return false
		}
		if err != nil {
			if err == io.EOF {
				m.finish(true)
			}
			return m.obs.Outcome == "success"
		}
	}
}

func (r *stepReply) event(raw []byte) bool {
	if len(r.wire)+len(raw) > 8<<20 {
		return false
	}
	r.wire = append(r.wire, raw...)
	var data []byte
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(data, value...)
			data = append(data, '\n')
		}
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return true
	}
	var chunk struct {
		Choices []struct {
			Index  int
			Finish string `json:"finish_reason"`
			Delta  struct {
				Content string
				Legacy  json.RawMessage `json:"function_call"`
				Calls   []struct {
					Index    int
					ID, Type string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
		}
	}
	if json.Unmarshal(data, &chunk) != nil || len(chunk.Choices) > 1 {
		return false
	}
	if len(chunk.Choices) == 0 {
		return true
	} // usage
	c := chunk.Choices[0]
	if c.Index != 0 || r.finish != "" || len(c.Delta.Calls) > 1 || len(c.Delta.Legacy) > 0 && string(c.Delta.Legacy) != "null" {
		return false
	}
	r.finish = c.Finish
	r.content.WriteString(c.Delta.Content)
	if len(c.Delta.Calls) == 1 {
		call := c.Delta.Calls[0]
		if call.Index != 0 || call.Type != "" && call.Type != "function" || call.ID != "" && r.id != "" || call.Function.Name != "" && r.name != "" {
			return false
		}
		r.id += call.ID
		r.name += call.Function.Name
		r.args.WriteString(call.Function.Arguments)
	}
	return true
}

func (s *stepSession) accept(r *stepReply, child bool) bool {
	turn := s.turn(child)
	if r.finish == "stop" && r.id == "" && r.name == "" && r.args.Len() == 0 {
		if r.summary {
			return turn.Checkpoint(r.content.String())
		}
		*turn = opencode.Turn{}
		if child {
			s.child = ""
		}
		return true
	}
	if r.summary || r.finish != "tool_calls" || r.id == "" || len(r.id) > 256 || s.seen[r.id] {
		return false
	}
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(r.args.String()), &args) != nil || args == nil {
		return false
	}
	switch r.name {
	case "subagent":
		if s.child != "" || len(args) != 3 {
			return false
		}
		var task map[string]string
		if json.Unmarshal([]byte(r.args.String()), &task) != nil || strings.TrimSpace(task["description"]) == "" || strings.TrimSpace(task["prompt"]) == "" {
			return false
		}
		agent := task["agent"]
		if _, ok := s.slots[agent]; !ok {
			return false
		}
		s.child = agent
	case "shell":
		// Persistent services outlive a step and have no owner in this sandbox.
		if value, ok := args["persistent"]; ok && string(value) != "false" {
			return false
		}
	case "read", "grep", "glob", "edit", "write", "skill":
	default:
		return false
	}
	*turn = opencode.NewTurn(r.id, r.name)
	s.seen[r.id] = true
	return true
}
