package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"forge.local/gateway/opencode"

	"forge.local/analytics/stream"
)

type Probe struct {
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	LatencyMS int64  `json:"latencyMs"`
}

func auth(r *http.Request, c Connection, k string) {
	if c.Format == Messages {
		r.Header.Set("x-api-key", k)
		r.Header.Set("anthropic-version", "2023-06-01")
	} else {
		r.Header.Set("Authorization", "Bearer "+k)
	}
}
func (c Connection) checkCatalog(ctx context.Context) Probe {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p := Probe{Detail: "missing_key_or_binding"}
	if key, e := c.key(); e == nil {
		p.Detail = c.probe(ctx, key)
		p.OK = listedDetail(p.Detail)
	}
	p.LatencyMS = time.Since(start).Milliseconds()
	return p
}
func (c Connection) probe(ctx context.Context, key string) string {
	cl, err := NewEgressClient(c.BaseURL)
	if err != nil {
		return "egress_denied"
	}
	defer cl.CloseIdleConnections()
	return c.probeCatalog(ctx, key, cl)
}

func (c Connection) probeCatalog(ctx context.Context, key string, cl *http.Client) string {
	models, detail := c.catalog(ctx, key, cl)
	if detail != "" {
		return detail
	}
	if m, ok := models[c.Model]; ok {
		return m.detail()
	}
	return "model_not_listed"
}

var sensitiveModel = regexp.MustCompile(`(?i)^(sk-|nvapi-|sb_secret_|gh[pousr]_|github_pat_|AKIA|eyJ[A-Za-z0-9_-]+\.)`)

// Never follow provider-supplied URLs. A partial response must not replace a pool.
func (c Connection) catalog(ctx context.Context, key string, cl *http.Client) (map[string]ModelInfo, string) {
	path := "/models"
	if c.Format == Messages {
		path = "/v1/models"
	}
	models := map[string]ModelInfo{}
	cursor := ""
	for page := 0; page < 32; page++ {
		endpoint := c.BaseURL + path
		if cursor != "" {
			endpoint += "?after_id=" + url.QueryEscape(cursor)
		}
		body, detail := c.catalogPage(ctx, key, cl, endpoint)
		if detail != "" {
			return nil, detail
		}
		for _, m := range body.Data {
			if !modelRE.MatchString(m.ID) || sensitiveModel.MatchString(m.ID) || m.ID == key || len(key) >= 8 && strings.Contains(m.ID, key) {
				return nil, "invalid_catalog"
			}
			models[m.ID] = m.info(key)
			if len(models) > 5000 {
				return nil, "invalid_catalog"
			}
		}
		if !body.HasMore {
			if c.BaseURL == sybilBase {
				applyServing(models, sybilServing(ctx))
			}
			return models, ""
		}
		if c.Format != Messages || body.LastID == cursor || len(body.Data) == 0 || body.LastID != body.Data[len(body.Data)-1].ID {
			return nil, "invalid_catalog"
		}
		cursor = body.LastID
	}
	return nil, "invalid_catalog"
}

type catalogPage struct {
	Data    []catalogModel `json:"data"`
	HasMore bool           `json:"has_more"`
	LastID  string         `json:"last_id"`
}

func (c Connection) catalogPage(ctx context.Context, key string, cl *http.Client, endpoint string) (catalogPage, string) {
	var body catalogPage
	for i := 0; i < 2; i++ {
		if i > 0 {
			select {
			case <-time.After(150 * time.Millisecond):
			case <-ctx.Done():
				return body, "unreachable"
			}
		}
		r, e := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		if e != nil {
			return body, "invalid_url"
		}
		auth(r, c, key)
		resp, e := cl.Do(r)
		if e != nil {
			continue
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		resp.Body.Close()
		switch resp.StatusCode {
		case 401, 403:
			return body, "denied"
		case 429:
			return body, "rate_limited"
		case 404, 405:
			return body, "catalog_unsupported"
		case 502, 503, 504:
			continue
		case 200:
			if e != nil || len(b) > 8<<20 || json.Unmarshal(b, &body) != nil || body.Data == nil {
				return body, "invalid_catalog"
			}
			return body, ""
		default:
			return body, "catalog_error"
		}
	}
	return body, "unreachable"
}

// Observation intentionally contains no prompts, output, headers or URLs.
type Observation struct {
	Fallback                                        bool   // relay will advance to an approved first-request alternative
	Origin                                          string // Set by the harness. Only explicit live observations enter speed statistics.
	RequestModel                                    string // Logical model, including the selected step before advisor failover.
	HTTPStatus                                      int    // Zero when no upstream response was observed.
	RequestID, CallID, Outcome, Model, ConnectionID string
	TTFTMs, OutputTokens                            *int64
	durationMs                                      *int64
	timing                                          stream.Timing
	mixed                                           bool
	revision                                        int64
	target                                          [32]byte
	observed                                        time.Time
	reason                                          string
	relayDeadline                                   bool
	delay                                           time.Duration
}

// OwnCallDeadline reports confirmed expiry of the relay's own per-call
// deadline on an unresolved upstream effect. Parent cancellation/deadlines,
// response text and elapsed time cannot set it.
func (o Observation) OwnCallDeadline() bool { return o.relayDeadline }

var errRelayCallDeadline = errors.New("relay call deadline")

const relayCallTimeout = 5 * time.Minute

type Relay struct {
	BaseURL, Token string
	server         *http.Server
	clients        []*http.Client
	advisorReply   *atomic.Pointer[string]
}

// StepsComplete reports a delivered final advisor response, never task quality.
// Check it after Close: OpenCode can exit cleanly after a failed subagent.
func (r *Relay) StepsComplete() bool { return r.advisorReply != nil && r.advisorReply.Load() != nil }

// AdvisorReply returns only the final text flushed to the CLI. This is
// transient session data, never an analytics sample or a new model call.
func (r *Relay) AdvisorReply() string {
	if !r.StepsComplete() {
		return ""
	}
	return *r.advisorReply.Load()
}

func (r *Relay) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if r.server.Shutdown(ctx) != nil {
		r.server.Close()
	}
	for _, client := range r.clients {
		client.CloseIdleConnections()
	}
}

// Start opens one short-lived loopback endpoint for a single model. The real
// credential never enters the executable's argv, config, or child environment.
func Start(ctx context.Context, c Connection, limit int64, observe func(Observation)) (*Relay, error) {
	return StartRoutes(ctx, []Connection{c}, limit, observe)
}

// StartRoutes pins the first successful route for the lifetime of the CLI.
// Only an explicit rejection (HTTP 429) of its first stateless request can move
// to the next operator-approved route. Never retry transport failures, tool
// continuations, partial streams or a request that may have taken effect.
func StartRoutes(ctx context.Context, routes []Connection, limit int64, observe func(Observation)) (*Relay, error) {
	return StartRoutesWithBudgetStop(ctx, routes, limit, observe, nil)
}

// StartRoutesWithBudgetStop also signals the first valid request refused by
// the local call limit. The final permitted call can still complete normally.
// stop runs under the relay lock and must not block or close the relay.
func StartRoutesWithBudgetStop(ctx context.Context, routes []Connection, limit int64, observe func(Observation), stop func()) (*Relay, error) {
	return StartStepRelay(ctx, routes, nil, limit, observe, stop)
}

// StartStepRelay pins the advisor and each native OpenCode profile to a single
// target. All profiles share the deadline, first-request guard and POST budget.
func StartStepRelay(ctx context.Context, routes []Connection, steps StepPlan, limit int64, observe func(Observation), stop func()) (*Relay, error) {
	return startRelay(ctx, routes, steps, nil, limit, observe, stop)
}

// StartRouteRelay is the only multi-subscription entry point. Construct the
// step map here so no caller can replace a checked target or add a gateway
// between resolution and creation of the local endpoint.
func (l *Library) StartRouteRelay(ctx context.Context, r Route, plan []Connection, requireCatalog bool, limit int64, observe func(Observation), stop func()) (*Relay, StepPlan, error) {
	if r.ID != "" && limit > r.MaxCalls {
		return nil, nil, ErrInvalid
	}
	steps, err := l.LaunchSteps(ctx, r, plan, requireCatalog)
	if err != nil {
		return nil, nil, err
	}
	var pool []string
	if len(steps) > 0 {
		pool = r.Gateways
	}
	relay, err := startRelay(ctx, plan, steps, pool, limit, observe, stop)
	return relay, steps, err
}

func startRelay(ctx context.Context, routes []Connection, steps StepPlan, pool []string, limit int64, observe func(Observation), stop func()) (*Relay, error) {
	return startRelayWithCallTimeout(ctx, routes, steps, pool, limit, observe, stop, relayCallTimeout)
}

// Keep the production deadline fixed; tests use a short local fixture budget.
func startRelayWithCallTimeout(ctx context.Context, routes []Connection, steps StepPlan, pool []string, limit int64, observe func(Observation), stop func(), callTimeout time.Duration) (*Relay, error) {
	if len(routes) == 0 || limit < 1 {
		return nil, ErrInvalid
	}
	routes = append([]Connection(nil), routes...)
	c := routes[0]
	advisorCount := len(routes)
	slots := map[string]int{}
	var done *atomic.Pointer[string]
	if len(steps) > 0 {
		done = new(atomic.Pointer[string])
		if c.GatewayID == "" || c.Format != Chat {
			return nil, ErrInvalid
		}
		for _, lead := range routes {
			if !sameSubscription(lead, c) || !matchesTier(lead.Tier, "A") {
				return nil, ErrInvalid
			}
		}
		for tier, step := range steps {
			name := "forge-tier-" + strings.ToLower(tier)
			if name == c.Model || !slices.Contains(tiers, tier) || !matchesTier(step.Tier, tier) || (!sameSubscription(step, c) && !slices.Contains(pool, step.GatewayID)) || !step.Enabled {
				return nil, ErrInvalid
			}
			i := slices.IndexFunc(routes, func(r Connection) bool { return r.ID == step.ID })
			if i < 0 {
				i = len(routes)
				routes = append(routes, step)
			} else if !sameStepTarget(routes[i], step) {
				return nil, ErrInvalid
			}
			slots[name] = i
		}
	}
	policy, err := LoadEgress()
	if err != nil {
		return nil, err
	}
	clients := make([]*http.Client, len(routes))
	keys := make([]string, len(routes))
	seen := map[string]bool{}
	for i, route := range routes {
		// Advisors stay pinned. Only step aliases may span the approved pool.
		if !route.Enabled || route.Format != c.Format || seen[route.ID] || (i < advisorCount && route.GatewayID != c.GatewayID) {
			return nil, ErrInvalid
		}
		seen[route.ID] = true
		k, e := route.key()
		if e != nil {
			return nil, e
		}
		clients[i], e = policy.client(route.BaseURL, true)
		if e != nil {
			return nil, e
		}
		keys[i] = k
	}
	state := stepSession{slots: slots, seen: map[string]bool{}}
	var serial sync.Mutex
	advisor := 0
	first := true
	blocked := false
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	base := "http://" + ln.Addr().String()
	route := map[string]string{Chat: "/chat/completions", Responses: "/responses", Messages: "/v1/messages"}[c.Format]
	localPath := route
	if c.Format != Messages {
		base += "/v1"
		localPath = "/v1" + route
	}
	token := rand.Text()
	var budget atomic.Int64
	budget.Store(limit)
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		deny := func(code int) { http.Error(w, http.StatusText(code), code) }
		if r.Host != ln.Addr().String() || r.Method != "POST" || r.URL.Path != localPath || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" && !(c.Format == Messages && r.URL.RawQuery == "beta=true") {
			deny(403)
			return
		}
		supplied := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if c.Format == Messages && r.Header.Get("x-api-key") != "" {
			supplied = r.Header.Get("x-api-key")
		}
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) != 1 {
			deny(401)
			return
		}
		if r.Header.Get("Content-Encoding") != "" {
			deny(415)
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if e != nil {
			deny(413)
			return
		}
		var payload map[string]json.RawMessage
		var model string
		if json.Unmarshal(b, &payload) != nil || json.Unmarshal(payload["model"], &model) != nil {
			deny(400)
			return
		}
		slot, child := slots[model]
		if !child && model != c.Model {
			deny(400)
			return
		}
		// A second request is never allowed to race the initial route choice.
		serial.Lock()
		defer serial.Unlock()
		if r.Context().Err() != nil {
			return
		}
		// A CLI may automatically retry errors, even after truncated streams.
		// Stop this session at the gateway boundary. Only an explicit first
		// request 429 failover below may advance to another provider.
		if blocked || done != nil && done.Load() != nil {
			deny(http.StatusConflict)
			return
		}
		current := advisor
		requestModel := c.Model
		if child {
			current = slot
			requestModel = routes[slot].Model
		}
		action := opencode.Run
		if done != nil {
			action = state.authorize(payload, model, child)
			switch action {
			case opencode.Deny:
				deny(http.StatusForbidden)
				return
			case opencode.Wait:
				// OpenCode 2.7 resumes on a job notification. Yield locally without
				// spending provider budget, emitting inference stats or closing a step.
				w.Header().Set("Content-Type", "text/event-stream")
				if _, err := io.WriteString(w, opencode.WaitStream); err != nil || http.NewResponseController(w).Flush() != nil {
					blocked = true
				}
				return
			}
		}
		portable := !child && first && advisorCount > 1 && statelessRequest(b)
		first = false
		logical := rand.Text()
		callCtx, cancel := context.WithTimeoutCause(r.Context(), callTimeout, errRelayCallDeadline)
		defer cancel()
		var res *http.Response
		var obs Observation
		report := func(target Connection, retryHeader string) {
			obs.complete(target, retryHeader)
			if observe == nil {
				return
			}
			// Only the relay's own context establishes timeout or cancellation.
			// No diagnosis from status text, provider bodies or elapsed time.
			if obs.Outcome == "unknown" {
				switch callCtx.Err() {
				case context.DeadlineExceeded:
					obs.reason = "deadline_exceeded"
					obs.relayDeadline = context.Cause(callCtx) == errRelayCallDeadline
				case context.Canceled:
					obs.reason = "canceled"
				}
			}
			observe(obs)
		}
		defer func() { blocked = obs.Outcome != "success" }()
		var started time.Time
		for {
			if budget.Add(-1) < 0 {
				// No upstream POST, so no inference observation or provider cooldown.
				if stop != nil {
					stop()
				}
				deny(429)
				return
			}
			target := routes[current]
			payload["model"], _ = json.Marshal(target.Model)
			b, e = json.Marshal(payload)
			if e != nil {
				deny(400)
				return
			}
			upstream := target.BaseURL + route
			if r.URL.RawQuery != "" {
				upstream += "?beta=true"
			}
			req, e := http.NewRequestWithContext(callCtx, "POST", upstream, bytes.NewReader(b))
			if e != nil {
				deny(400)
				return
			}
			auth(req, target, keys[current])
			req.Header.Set("Content-Type", "application/json")
			for _, h := range []string{"Accept", "Anthropic-Beta", "Anthropic-Version"} {
				if v := r.Header.Get(h); v != "" {
					req.Header.Set(h, v)
				}
			}
			obs = Observation{RequestModel: requestModel, RequestID: logical, CallID: rand.Text(), Outcome: "unknown", Model: target.Model, ConnectionID: target.ID}
			started = time.Now()
			req.GetBody = nil // Never replay an inference body on a stale connection.
			res, e = clients[current].Do(req)
			if e != nil {
				report(target, "")
				deny(502)
				return
			}
			obs.HTTPStatus = res.StatusCode
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				break
			}
			obs.Outcome = "error"
			if res.StatusCode == http.StatusTooManyRequests {
				// A truncated or streaming rejection isn't a safe replay point.
				body, readErr := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
				if readErr != nil || len(body) > 1<<20 || strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
					obs.Outcome = "unknown"
				} else {
					obs.reason = rejectionReason(body)
				}
			}
			res.Body.Close()
			obs.Fallback = res.StatusCode == 429 && obs.Outcome == "error" && portable && current+1 < advisorCount && budget.Load() > 0 && callCtx.Err() == nil
			report(target, res.Header.Get("Retry-After"))
			if obs.Fallback && callCtx.Err() == nil {
				current++
				advisor = current
				continue
			}
			if limit := obs.Limit(); limit != nil {
				w.Header().Set("Retry-After", strconv.FormatInt(int64((obs.delay+time.Second-1)/time.Second), 10))
			}
			code := res.StatusCode
			if code < 400 {
				code = 502
			}
			deny(code)
			return
		}
		defer res.Body.Close()
		defer report(routes[current], "")
		if res.StatusCode == http.StatusPartialContent {
			deny(502)
			return
		}
		ct := res.Header.Get("Content-Type")
		stream := strings.HasPrefix(ct, "text/event-stream")
		if !stream && !strings.HasPrefix(ct, "application/json") {
			deny(502)
			return
		}
		if done != nil {
			reply := stepReply{summary: action == opencode.Compact}
			meter := meter{start: started, obs: &obs, format: Chat, dispatch: reply.event}
			if !stream || !reply.read(callCtx, res.Body, &meter) {
				deny(http.StatusBadGateway)
				return
			}
			if !state.accept(&reply, child) {
				obs.Outcome = "error"
				deny(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", ct)
			n, err := w.Write(reply.wire)
			if err != nil || n != len(reply.wire) || http.NewResponseController(w).Flush() != nil || callCtx.Err() != nil {
				obs.Outcome = "unknown"
				return
			}
			if action == opencode.Run && !child && reply.finish == "stop" {
				text := reply.content.String()
				for _, key := range keys {
					if key != "" {
						text = strings.ReplaceAll(text, key, "[REDACTED]")
					}
				}
				done.Store(&text)
			}
			return
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(res.StatusCode)
		meter := meter{start: started, obs: &obs, format: c.Format}
		controller := http.NewResponseController(w)
		meter.dispatch = func(event []byte) bool {
			if callCtx.Err() != nil {
				return false
			}
			n, err := w.Write(event)
			return err == nil && n == len(event) && controller.Flush() == nil && callCtx.Err() == nil
		}
		buf := make([]byte, 32<<10)
		for {
			n, err := res.Body.Read(buf)
			if n > 0 {
				if !stream {
					if written, e := w.Write(buf[:n]); e != nil || written != n {
						return
					}
				}
				if !meter.feed(buf[:n], stream) {
					return
				}
			}
			if err != nil {
				if err == io.EOF && callCtx.Err() == nil && (stream || controller.Flush() == nil) {
					meter.finish(stream)
				}
				return
			}
		}
	}
	srv := &http.Server{Handler: http.HandlerFunc(handle), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go srv.Serve(ln)
	return &Relay{base, token, srv, clients, done}, nil
}

// Decode strings so JSON escapes cannot hide tool results. The first request
// of a fresh CLI may itself be a continuation of an earlier conversation.
func statelessRequest(body []byte) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	var previous string
	for {
		token, err := d.Token()
		if err != nil {
			return err == io.EOF
		}
		value, _ := token.(string)
		switch value {
		case "previous_response_id", "conversation", "tool_result", "tool_use", "tool_call_id", "tool_calls", "call_id", "function_call":
			return false
		}
		if strings.HasSuffix(value, "_call_output") || previous == "role" && (value == "tool" || value == "function") {
			return false
		}
		previous = value
	}
}
