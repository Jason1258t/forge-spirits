package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	fs "forge.local/worker"
	"forge.local/worker/config"
)

// A socket peer may lose the response on either side of the durable effect.
// Exercise the real Local/response/call paths and the real checkpoint, using
// a one-request peer solely to inject the loss (no external services/model).
func TestPauseUnknownReconciliation(t *testing.T) {
	for _, commit := range []bool{false, true} {
		name := "before_commit"
		if commit {
			name = "after_commit"
		}
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "forge-pause-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			path := filepath.Join(dir, "worker.yaml")
			if err := config.Init(path); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			w, err := fs.Open(t.Context(), cfg, fs.Ports{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if w != nil {
					w.Close()
				}
			}()
			initial := w.Status()
			if initial.Paused {
				t.Fatal("fixture starts paused")
			}
			dropped := func(req fs.Request, lose bool, apply bool) reply {
				t.Helper()
				l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket(cfg), Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				if err := l.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(socket(cfg), 0600); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() {
					c, err := l.AcceptUnix()
					if err != nil {
						done <- err
						return
					}
					defer c.Close()
					if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
						done <- err
						return
					}
					var q fs.Request
					if err = json.NewDecoder(c).Decode(&q); err != nil {
						done <- err
						return
					}
					if !apply {
						done <- nil
						return
					}
					v, err := w.Local(t.Context(), q)
					if lose {
						done <- err
						return
					}
					done <- json.NewEncoder(c).Encode(response(q, v, err))
				}()
				r := call(t.Context(), cfg, req)
				if e := <-done; e != nil {
					t.Fatal(e)
				}
				return r
			}
			q := func(op, key string, args ...string) fs.Request {
				return fs.Request{Version: 1, WorkerID: cfg.Worker.ID, Op: op, Key: key, Args: args}
			}
			r := dropped(q("pause", "operation"), true, commit)
			if r.exit() != 6 || r.CommandID != "operation" || r.Error == nil || r.Error.Code != "outcome_unknown" || r.Error.Retryable {
				t.Fatalf("unsafe unknown response: %+v", r)
			}
			w.Close()
			w = nil
			w, err = fs.Open(t.Context(), cfg, fs.Ports{})
			if err != nil {
				t.Fatal(err)
			}
			snapshot := w.Status()
			if snapshot.Epoch == initial.Epoch || snapshot.Paused != commit || snapshot.Active != initial.Active || snapshot.Reserved != initial.Reserved || snapshot.Queued != initial.Queued {
				t.Fatalf("incorrect recovered state: %+v", snapshot)
			}
			// Always use the original ID. Lookup is read-only; it must not apply
			// or enqueue a second operation in the new generation.
			r = dropped(q("command show", "", "operation"), false, true)
			if commit {
				var receipt fs.Result
				if r.exit() != 0 || json.Unmarshal(r.Data, &receipt) != nil || receipt.Phase != "applied" || receipt.Intent.Epoch != initial.Epoch || receipt.State == nil || !receipt.State.Paused {
					t.Fatalf("lost receipt: %+v", r)
				}
			} else if r.exit() != 6 || r.Error == nil || r.Error.Code != "outcome_unknown" {
				t.Fatalf("invented receipt: %+v", r)
			}
			r = dropped(q("status", ""), false, true)
			var state fs.State
			if r.exit() != 0 || json.Unmarshal(r.Data, &state) != nil || state != snapshot {
				t.Fatalf("lookup changed state: %+v", r)
			}
			if commit {
				r = dropped(q("resume", "resume-after-confirmed-pause"), false, true)
				if r.exit() != 0 || w.Status().Paused {
					t.Fatalf("confirmed resume: %+v", r)
				}
				resumed := w.Status()
				// Query the resume receipt; no second resume is sent.
				r = dropped(q("command show", "", "resume-after-confirmed-pause"), false, true)
				var receipt fs.Result
				if r.exit() != 0 || json.Unmarshal(r.Data, &receipt) != nil || receipt.Phase != "applied" || receipt.Intent.Epoch != snapshot.Epoch || receipt.State == nil || receipt.State.Paused || resumed != w.Status() {
					t.Fatalf("resume receipt: %+v", r)
				}
			}
		})
	}
}
