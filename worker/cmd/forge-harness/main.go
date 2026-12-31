// Run one trusted agent CLI through a disposable, connection-bound local relay.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"forge.local/gateway"
	"forge.local/worker/cmd/internal/sandboxchildren"
	"forge.local/worker/harness"
	"forge.local/worker/internal/preflight"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var errSessionDeadline = errors.New("harness session deadline")
var errGatewayCallDeadline = errors.New("gateway call deadline")

func main() {
	if e := run(); e != nil {
		var limit *gateway.Limit
		if errors.As(e, &limit) && os.Getenv("FS_LIMIT_RECEIPT") == "1" {
			// Only the trusted parent has this HOME. The CLI has its own home.
			path := filepath.Join(os.Getenv("HOME"), "gateway-limit.json")
			if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
				_ = json.NewEncoder(f).Encode(limit)
				_ = f.Sync()
				_ = f.Close()
			}
		}
		recordDeadlineDiagnostic(e, limit)
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

// Only fixed, trusted error identities reach the nonce-bound parent receipt.
func recordDeadlineDiagnostic(err error, limit *gateway.Limit) {
	if limit != nil {
		return
	}
	if errors.Is(err, errGatewayCallDeadline) {
		preflight.RecordGatewayCallDeadline()
	} else if errors.Is(err, errSessionDeadline) {
		preflight.RecordDeadline()
	}
}

func run() error {
	path := flag.String("db", "", "connection library path")
	catalog := flag.Bool("require-catalog", false, "require catalog confirmation for saved route before launch")
	profile := flag.String("route", "", "saved operator route ID")
	routes := flag.String("connection", "", "ordered comma-separated connection IDs")
	id := flag.String("harness", "", "opencode | deepseek | claude-code | codex")
	fallback := flag.Bool("fallback-on-limit", false, "allow the first request to move to a compatible route after HTTP 429")
	isolate := flag.Bool("isolate", false, "require OS isolation for the CLI (Linux with bubblewrap or macOS, supported executables only)")
	binary := flag.String("binary", "", "absolute CLI path override")
	dir := flag.String("dir", ".", "trusted workspace")
	analyticsPath := flag.String("analytics", "", "optional local analytics database")
	summary := flag.String("summary", "", "optional atomic panel summary path")
	origin := flag.String("origin", "live", "live | demo | benchmark")
	timeout := flag.Duration("timeout", 10*time.Minute, "whole session deadline")
	budget := flag.Int64("max-calls", 20, "maximum upstream POST requests")
	skill := flag.String("instructions", "", "trusted instructions file outside project")
	var files []string
	flag.Func("skill", "trusted SKILL.md for OpenCode (repeatable)", func(path string) error {
		files = append(files, path)
		return nil
	})
	flag.Parse()
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if *catalog && *profile == "" {
		return errors.New("-require-catalog requires -route")
	}
	if set["route"] && (*profile == "" || set["connection"] || set["harness"] || set["fallback-on-limit"]) {
		return errors.New("-route requires a saved ID and excludes -connection, -harness and -fallback-on-limit")
	}
	if *path == "" || (*profile == "" && (*routes == "" || *id == "")) || flag.NArg() != 0 || *timeout <= 0 || *budget < 1 || (*origin != "live" && *origin != "demo" && *origin != "benchmark") || *summary != "" && *analyticsPath == "" {
		return errors.New("usage: forge-harness -db PATH (-route ID | -connection ID -harness NAME) [options] < task.txt")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	started := time.Now()
	lib, err := gateway.Open(*path)
	if errors.Is(err, gateway.ErrLibraryNotPrivate) {
		preflight.Record()
	}
	if err != nil {
		return err
	}
	defer lib.Close()
	prepareCtx, finishPrepare := context.WithDeadline(ctx, started.Add(*timeout))
	err = lib.PrepareLaunch(prepareCtx, *profile, strings.Split(*routes, ","))
	err = ownDeadline(prepareCtx, err)
	finishPrepare()
	if err != nil {
		return err
	}
	var plan []gateway.Connection
	var saved gateway.Route
	if *profile != "" {
		route, selected, e := lib.ResolveRoute(ctx, *profile)
		if e != nil {
			return e
		}
		deadline := time.Duration(route.TimeoutSeconds) * time.Second
		if set["timeout"] && *timeout > deadline || set["max-calls"] && *budget > route.MaxCalls {
			return errors.New("cannot exceed saved route limits")
		}
		if !set["timeout"] {
			*timeout = deadline
		}
		if !set["max-calls"] {
			*budget = route.MaxCalls
		}
		*id = route.Harness
		plan = selected
		if *catalog {
			probeCtx, cancel := context.WithDeadline(ctx, started.Add(*timeout))
			plan, e = lib.ListedPlan(probeCtx, route)
			e = ownDeadline(probeCtx, e)
			cancel()
			if e != nil {
				return e
			}
		}
		saved = route
	} else {
		c, err := lib.Select(ctx, *id, strings.Split(*routes, ","))
		if err != nil {
			return err
		}
		plan = []gateway.Connection{c}
		if *fallback {
			found := false
			for _, candidate := range strings.Split(*routes, ",") {
				if candidate == c.ID {
					found = true
					continue
				}
				if !found {
					continue
				}
				next, e := lib.Get(ctx, candidate)
				if e != nil {
					return e
				}
				if !next.Enabled || next.Format != c.Format {
					continue
				}
				if next, e = lib.Select(ctx, *id, []string{candidate}); e == nil {
					plan = append(plan, next)
				}
			}
		}

	}
	c := plan[0]
	ctx, cancel := context.WithDeadline(ctx, started.Add(*timeout))
	defer cancel()
	if err := ctx.Err(); err != nil {
		return ownDeadline(ctx, err)
	}
	if *analyticsPath != "" && (*analyticsPath == *summary || *path == *summary || *analyticsPath == *path) {
		return errors.New("separate library, analytics and summary paths required")
	}
	read := func(r io.Reader) (string, error) {
		type result struct {
			data []byte
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			b, e := io.ReadAll(io.LimitReader(r, (1<<20)+1))
			ch <- result{b, e}
		}()
		var b []byte
		var e error
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case res := <-ch:
			b, e = res.data, res.err
		}
		if e != nil || len(b) > 1<<20 || strings.TrimSpace(string(b)) == "" {
			return "", errors.New("expected nonempty input of at most 1 MiB")
		}
		return string(b), nil
	}
	prompt, err := read(os.Stdin)
	if err != nil {
		return ownDeadline(ctx, err)
	}
	skills := map[string]string{}
	if *skill != "" {
		f, e := os.Open(*skill)
		if e != nil {
			return e
		}
		instructions, e := read(f)
		f.Close()
		if e != nil {
			return e
		}
		prompt = instructions + "\n\n--- TASK ---\n" + prompt
		if *id == "opencode" && filepath.Base(*skill) == "SKILL.md" && strings.HasPrefix(instructions, "---") {
			if err := registerSkill(skills, instructions); err != nil {
				return err
			}
		}
	}
	if len(files) > 0 && *id != "opencode" {
		return errors.New("-skill requires OpenCode")
	}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		body, err := read(f)
		f.Close()
		if err != nil {
			return err
		}
		if err := registerSkill(skills, body); err != nil {
			return err
		}
	}
	stats := startAnalytics(*analyticsPath, *summary, *origin, *id, c.Model)
	defer stats.finish()
	// The relay serializes observations across all routes, including failover.
	var calls int64
	var refusal atomic.Pointer[gateway.Limit]
	var callDeadline atomic.Bool
	observe := func(o gateway.Observation) {
		o.Origin = *origin
		calls++
		if o.Outcome != "success" {
			// Only a complete initial 429 can still have an approved fallback.
			// Stop the CLI before a slow observation write allows it to carry on
			// after a truncated response or a provider error inside HTTP 200.
			terminal := !o.Fallback
			if terminal {
				if o.OwnCallDeadline() {
					callDeadline.Store(true)
				}
				if limit := o.Limit(); limit != nil {
					limit.Calls = calls
					refusal.Store(limit)
				}
				cancel()
			}
			fmt.Fprintf(os.Stderr, "gateway call %s outcome=%s http=%d calls=%d/%d\n", o.CallID, o.Outcome, o.HTTPStatus, calls, *budget)
			if terminal {
				fmt.Fprintln(os.Stderr, "gateway session stopped. Please verify tool effects before retrying.")
			}
		}
		// Record even a cancelled or truncated call, independently of analytics.
		saveCtx, cancelSave := context.WithTimeout(context.Background(), 2*time.Second)
		if e := lib.RecordInference(saveCtx, *id, o); e != nil {
			fmt.Fprintln(os.Stderr, "gateway observation not saved")
		}
		cancelSave()
		stats.enqueue(o)
	}
	// Local 429 and subsequent 409 responses may trigger CLI retries.
	// Cancel only on an actual refusal, never on a successful final call.
	session, stopSession := context.WithCancelCause(ctx)
	defer stopSession(nil)
	budgetErr := fmt.Errorf("gateway call budget exhausted (calls=%d/%d). Please verify tool effects before retrying.", *budget, *budget)
	// Input can block. Freeze the step profiles only after reading it.
	relay, steps, err := lib.StartRouteRelay(ctx, saved, plan, *catalog, *budget, observe, func() { stopSession(budgetErr) })
	if err != nil {
		return err
	}
	cfg := harness.Config{Skills: skills, Isolate: *isolate, ID: *id, Binary: *binary, Dir: *dir, Model: c.Model, Format: c.Format, BaseURL: relay.BaseURL, APIKey: relay.Token}
	// The relay may choose a fallback on the first request. The CLI
	// profile must fit every eligible advisor before that choice is made.
	for i, target := range plan {
		if target.Info == nil || target.Info.Context <= 0 {
			cfg.ContextTokens = 0
			break
		}
		if i == 0 || target.Info.Context < cfg.ContextTokens {
			cfg.ContextTokens = target.Info.Context
		}
	}
	if len(steps) > 0 {
		cfg.AdvisorReply = relay.AdvisorReply
		cfg.StepContextTokens = map[string]int64{}
		cfg.StepTiers = map[string]string{}
		for tier, target := range steps {
			cfg.StepTiers[tier] = target.Tier
			if target.Info != nil && target.Info.Context > 0 {
				cfg.StepContextTokens[tier] = target.Info.Context
			}
		}
	}
	if cfg.Isolate {
		if err := sandboxchildren.Adopt(); err != nil {
			relay.Close()
			return err
		}
	}
	adapter := harness.NewAdapter(cfg)
	err = adapter.Run(session, prompt, os.Stdout, os.Stderr)
	// Capture the state at adapter return, not after relay/analytics cleanup.
	// An unrelated subordinate deadline is not the whole-session deadline.
	err = ownDeadline(ctx, err)
	if cfg.Isolate {
		err = errors.Join(err, sandboxchildren.Collect())
	}
	relay.Close()
	if limit := refusal.Load(); limit != nil {
		return limit
	}
	if callDeadline.Load() {
		return errors.Join(errGatewayCallDeadline, err)
	}
	if context.Cause(session) == budgetErr {
		return errors.Join(budgetErr, err)
	}
	if len(steps) > 0 && !relay.StepsComplete() {
		return errors.Join(errors.New("delegation incomplete. Please verify tool effects before retrying."), err, ctx.Err())
	}
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// ownDeadline preserves the original error and only annotates an expired
// harness-owned context when the failure itself contains that deadline.
func ownDeadline(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(err, errSessionDeadline)
	}
	return err
}
