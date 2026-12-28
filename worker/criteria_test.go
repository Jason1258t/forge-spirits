package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/internal/runner"
)

type alteredCriteria struct{ ts.TaskService }

func (s alteredCriteria) Get(ctx context.Context, key ts.Key) (ts.Task, error) {
	card, err := s.TaskService.Get(ctx, key)
	card.Fields.Criteria = nil
	return card, err
}

// The fixture echoes the human brief. Its independent grep accepts all
// three outputs, so only the task criteria can block these two regressions.
func TestCriteriaBeforeDelivery(t *testing.T) {
	for _, tc := range []struct{ name, header, row, failure string }{
		{"cumulative volume", "ACCEPT\ttrigger", "10\t250", "row 2 column 2"},
		{"typo", "ACCEPT\ttigger", "10\t2500", "row 1 column 2"},
		{"accepted", "ACCEPT\ttrigger", "10\t2500", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, gate := newChain(t)
			ctx := t.Context()
			rule := `@check/v1 {"path":"answer.txt","new":true,"tsv":[["ACCEPT","trigger"],["10","2500"]]}`
			fields := ts.Fields{Title: tc.header, Description: tc.row, Criteria: []string{rule}}
			_, err := f.remote.Replace(ctx, ts.Write{ActorID: "owner", IdempotencyKey: "edit"}, f.parent, 2, fields)
			must(t, err)
			a := f.open(t, gate)
			pending := func() []DeliveryCandidate {
				got, err := f.w.Local(ctx, Request{Version: 1, WorkerID: "home", Op: "delivery pending", Args: []string{"site"}})
				must(t, err)
				return got.([]DeliveryCandidate)
			}
			if tc.failure != "" {
				f.until(t, "finishing")
				if a.Git.Result.Reason != "criteria_failed" || a.Git.PreliminaryID != "" || len(pending()) != 0 {
					t.Fatal("failed package offered for delivery", a.Git.Result)
				}
				report, err := f.w.ports.Reports.Get(ctx, "site", a.ReportID)
				must(t, err)
				if report.Verification != "failed" || !strings.Contains(report.Summary, tc.failure) || len(report.Receipts) != 2 || report.Receipts[1].Status != "failed" || strings.Contains(report.Summary, "trigger") {
					t.Fatal(report)
				}
				// Finish committed but the reply was lost. Reopening must not retry
				// the Contractor, publish the patch or admit the child.
				a = f.open(t, gate)
				a.NextCheck = time.Time{}
				must(t, f.w.tick(ctx))
				f.statuses(t, "failed", "blocked")
				if f.remote.calls != 1 || len(f.w.durable.Attempts) != 1 || len(pending()) != 0 || chainGit(t, gate.repo, "rev-parse", "work") != gate.initial {
					t.Fatal("unexpected effect after restart")
				}
				return
			}
			f.until(t, "delivering")
			data, err := os.ReadFile(filepath.Join(a.Workspace, "work", "answer.txt"))
			must(t, err)
			if string(data) != tc.header+"\n"+tc.row+"\n" {
				t.Fatal("acceptance data leaked into prompt")
			}
			a = f.open(t, gate)
			if len(pending()) != 1 || a.Git.Result.ChecksSHA256 != runner.CriteriaDigest(fields.Criteria) {
				t.Fatal("missing proof after restart")
			}
			f.w.ports.Tasks = alteredCriteria{f.remote}
			if len(pending()) != 0 {
				t.Fatal("changed criteria allowed publication")
			}
		})
	}
}
