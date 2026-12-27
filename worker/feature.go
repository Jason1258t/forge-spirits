package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	t "forge.local/contracts/taskservice/v1"
)

type branchGate interface{ FeatureBranch() string }

// Ordinary dependencies remain completion barriers. A missing review,
// receipt or canonical member never consumes an attempt for the next step.
func (w *Worker) featureInput(ctx context.Context, v t.Task, b projectBinding) (string, bool) {
	gate, ok := b.gate.(branchGate)
	if !ok || b.contractor == nil || !chainEnabled(b.gate) {
		return "", !v.NeedsVerification()
	}
	if f := v.Feature(); f != nil && f.Branch != gate.FeatureBranch() {
		return "", false
	}
	list, _, err := tasks(ctx, w.ports.Tasks, v.ProjectID)
	if err != nil {
		return "", false
	}
	cards := map[string]t.Task{}
	for _, c := range list {
		cards[c.TaskID] = c
	}
	if !branchAvailable(cards, v, gate.FeatureBranch()) {
		return "", false
	}
	if !v.NeedsVerification() {
		return "", true
	}
	prev, ok := t.FeatureBase(cards, v)
	if !ok || !t.Ready(cards, v) {
		return "", false
	}
	profile, ok := chainProfile(ctx, b.gate, *b.contractor, "")
	if !ok || prev != nil && (prev.Authority != w.durable.Authority || prev.Commit != profile.Commit) {
		return "", false
	}
	if prior := v.Workspace.Implementation; prior != nil && prev == nil && prior.Base != profile.Commit {
		// A replacement root must start at the clean original base. A
		// successor instead uses the reverified parent's exact new commit.
		return "", false
	}
	return profile.Commit, true
}

func (a *attempt) verifiedOutcome(ctx context.Context, w *Worker) error {
	card, err := w.ports.Tasks.Get(ctx, a.Claim.Key)
	if err != nil {
		return err
	}
	if !card.NeedsVerification() {
		return nil
	}
	if card.Generation != a.Claim.Generation || card.Revision != a.Claim.ExpectedRevision+1 || card.Status != "running" || a.Git == nil || !a.Git.Chain || a.Git.Result.Reason != "passed" || a.Git.Commit != a.FeatureBase {
		return t.ErrState
	}
	plan, version := card.SelectedPlan()
	for _, r := range a.Git.Receipts {
		if r.Kind != "merge" {
			continue
		}
		parts := strings.Split(r.Evidence, " ")
		if len(parts) != 6 || !gitOID.MatchString(parts[1]) || parts[2] != "tree" || parts[3] != a.Git.Result.Tree || parts[4] != "sha256" || parts[5] != a.Git.Result.SHA256 {
			return t.ErrState
		}
		if f := card.Feature(); f != nil && parts[0] != "refs/heads/"+f.Branch {
			return t.ErrState
		}
		p := t.Implementation{Authority: w.durable.Authority, ProjectID: card.ProjectID, TaskID: card.TaskID, Generation: card.Generation, Revision: a.Claim.ExpectedRevision, WorkerID: a.Claim.WorkerID, AttemptID: a.Claim.AttemptID, Base: a.Git.Commit, Tree: a.Git.Result.Tree, Commit: parts[1], SHA256: a.Git.Result.SHA256, Verification: r.OperationID, ReportID: a.Outcome.ReportID, PlanID: plan, PlanVersion: version}
		if f := card.Feature(); f != nil && f.Position > 1 {
			list, _, err := tasks(ctx, w.ports.Tasks, card.ProjectID)
			if err != nil {
				return err
			}
			cards := map[string]t.Task{}
			for _, member := range list {
				cards[member.TaskID] = member
			}
			prev, ok := t.FeatureBase(cards, card)
			if !ok || prev == nil || prev.Commit != p.Base {
				return t.ErrState
			}
			p.InputAttemptID, p.InputGeneration, p.InputRevision = prev.AttemptID, prev.Generation, prev.Revision
		}
		encoded, err := json.Marshal(p)
		if err != nil {
			return err
		}
		a.Outcome.Status = "verified"
		a.Outcome.Proof = string(encoded)
		return nil
	}
	return t.ErrState
}

func executionBrief(card t.Task) string {
	if card.Workspace == nil {
		return ""
	}
	d := card.Workspace.Details
	var s strings.Builder
	if d.Constraints != "" {
		fmt.Fprintf(&s, "\nОграничения задачи\n%s\n", d.Constraints)
	}
	for _, item := range d.Checklist {
		if !item.Checked {
			fmt.Fprintf(&s, "- [ ] %s\n", item.Text)
		}
	}
	id, version := card.SelectedPlan()
	for _, doc := range d.Documents {
		if doc.ID == id {
			fmt.Fprintf(&s, "\nПлан %s, редакция %d\n%s\n%s\n", doc.Title, version, doc.Body, strings.Join(doc.Stages, "\n"))
		}
	}
	for _, file := range card.Workspace.Attachments {
		if file.Purpose == "input" {
			fmt.Fprintf(&s, "\nМатериал %s (%s), SHA-256 %s\n", file.Name, file.ID, file.SHA256)
		}
	}
	return s.String()
}

// A chain has a single writable ref. Never interleave a foreign commit
// between steps, including after a revocation or while the batch is pending.
func branchAvailable(cards map[string]t.Task, v t.Task, branch string) bool {
	if f := v.Feature(); f != nil && f.Position == 1 {
		steps := t.Members(cards, v)
		if len(steps) != f.Size {
			return false
		}
		for _, m := range steps {
			if m.TaskID == "" || m.Status == "cancelled" {
				return false
			}
		}
	}
	for _, other := range cards {
		f := other.Feature()
		if f == nil || f.Branch != branch || other.Workspace.Implementation == nil {
			continue
		}
		if current := v.Feature(); current != nil && f.ID == current.ID {
			continue
		}
		if other.Receipt("deploy") == nil {
			return false
		}
		if f.Policy == "immediate" && f.Position < f.Size {
			members := t.Members(cards, other)
			if len(members) != f.Size || members[f.Size-1].Workspace == nil || members[f.Size-1].Workspace.Implementation == nil {
				return false
			}
		}
	}
	return true
}
