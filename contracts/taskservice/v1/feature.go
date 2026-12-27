package taskservice

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	token  = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
	oid    = regexp.MustCompile("^[a-f0-9]{40}$")
	digest = regexp.MustCompile("^[a-f0-9]{64}$")
)

func (v Task) Feature() *Feature {
	if v.Workspace == nil {
		return nil
	}
	return v.Workspace.Details.Feature
}

// A Feature is project-scoped. Its immutable definition is repeated on members
// so that restoring a catalog snapshot also restores the exact membership.
func Members(cards map[string]Task, v Task) []Task {
	f := v.Feature()
	if f == nil || f.Size < 1 || f.Size > 256 {
		return nil
	}
	out := make([]Task, f.Size)
	for _, other := range cards {
		g := other.Feature()
		if g == nil || g.ID != f.ID || other.ProjectID != v.ProjectID {
			continue
		}
		if g.Size != f.Size || g.Policy != f.Policy || g.Title != f.Title || g.Branch != f.Branch || g.Position < 1 || g.Position > f.Size || out[g.Position-1].TaskID != "" {
			return nil
		}
		out[g.Position-1] = other
	}
	return out
}

func References(other, v Task) bool {
	return slices.Contains(other.Fields.DependsOn, v.TaskID) || other.Workspace != nil && slices.Contains(other.Workspace.Details.Related, v.TaskID)
}

type DependencyCycle struct{ Path []string }

func (e *DependencyCycle) Error() string {
	return ErrInvalidDependency.Error() + ": " + strings.Join(e.Path, " -> ")
}
func (e *DependencyCycle) Unwrap() error { return ErrInvalidDependency }

// A project has one writable chain. Running a later step's ordinary
// prerequisite in the middle would change its base. Resolve those barriers
// before the first step takes the branch. Explicit edges inside the feature
// retain their own completion semantics (notably for immediate delivery).
func externalPrerequisites(cards map[string]Task, members []Task) []string {
	ids := make(map[string]bool, len(members))
	for _, m := range members {
		if m.TaskID != "" {
			ids[m.TaskID] = true
		}
	}
	var external []string
	for _, m := range members {
		for _, id := range m.Fields.DependsOn {
			if !ids[id] && cards[id].Status != "done" {
				external = append(external, id)
			}
		}
	}
	return external
}

// Cycles involve milestones: starting B needs A's implementation, while
// closing a batch member needs every implementation, including B's.
func ValidateGraph(cards map[string]Task, v Task) error {
	all := make(map[string]Task, len(cards)+1)
	for id, c := range cards {
		all[id] = c
	}
	all[v.TaskID] = v
	graph := map[string][]string{}
	for id, c := range all {
		if c.ProjectID != v.ProjectID {
			return ErrInvalidDependency
		}
		end := "done/" + id
		graph[end] = []string{id}
		for _, dep := range c.Fields.DependsOn {
			if all[dep].TaskID == "" {
				return ErrInvalidDependency
			}
			graph[id] = append(graph[id], "done/"+dep)
		}
		if c.Workspace == nil {
			continue
		}
		for _, dep := range c.Workspace.Details.Related {
			if dep == id || all[dep].TaskID == "" {
				return ErrInvalidDependency
			}
		}
		f := c.Feature()
		if f == nil {
			continue
		}
		members := Members(all, c)
		if !token.MatchString(f.ID) || strings.TrimSpace(f.Title) == "" || len(f.Title) > 512 || len(f.Branch) > 200 || strings.TrimSpace(f.Branch) == "" || strings.ContainsAny(f.Branch, " \r\n\t") || len(members) == 0 || (f.Policy != "together" && f.Policy != "sequential" && f.Policy != "immediate") {
			return ErrInvalidDependency
		}
		if f.Position == 1 {
			for _, dep := range externalPrerequisites(all, members) {
				if c.Status == "running" || c.Status == "verified" || c.Status == "done" {
					return ErrInvalidDependency
				}
				graph[id] = append(graph[id], "done/"+dep)
			}
		}
		if f.Position > 1 {
			if prev := members[f.Position-2].TaskID; prev != "" {
				graph[id] = append(graph[id], prev)
			}
		}
		if f.Policy != "immediate" {
			for _, m := range members {
				if m.TaskID != "" {
					graph[end] = append(graph[end], m.TaskID)
				}
			}
		}
	}
	state := map[string]int{}
	var visit func(string, []string) error
	visit = func(id string, path []string) error {
		switch state[id] {
		case 1:
			return &DependencyCycle{Path: append(path, id)}
		case 2:
			return nil
		}
		state[id] = 1
		for _, next := range graph[id] {
			if err := visit(next, append(path, id)); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for id := range graph {
		if err := visit(id, nil); err != nil {
			return err
		}
	}
	return nil
}

func validPackage(v Task) bool {
	if v.Workspace == nil || (v.Status != "verified" && v.Status != "done") {
		return false
	}
	p := v.Workspace.Implementation
	return p != nil && p.TaskID == v.TaskID && p.ProjectID == v.ProjectID && p.Generation == v.Generation && p.Revision > 0 && p.Authority != "" && token.MatchString(p.AttemptID) && token.MatchString(p.ReportID) && token.MatchString(p.WorkerID) && oid.MatchString(p.Base) && oid.MatchString(p.Commit) && p.Commit != p.Base && oid.MatchString(p.Tree) && digest.MatchString(p.SHA256) && p.Verification != ""
}

func (p Implementation) uses(prev *Implementation) bool {
	if prev == nil {
		return p.InputAttemptID == "" && p.InputGeneration == 0 && p.InputRevision == 0
	}
	return p.Base == prev.Commit && p.Authority == prev.Authority && p.InputAttemptID == prev.AttemptID && p.InputGeneration == prev.Generation && p.InputRevision == prev.Revision
}

// FeatureBase returns the only admissible predecessor. An incomplete,
// revoked or incompatible prefix stays waiting through subsequent scans.
func FeatureBase(cards map[string]Task, v Task) (*Implementation, bool) {
	f := v.Feature()
	if f == nil {
		return nil, true
	}
	members := Members(cards, v)
	if f.Position < 1 || f.Position > len(members) || members[f.Position-1].Key != v.Key {
		return nil, false
	}
	var prev *Implementation
	for _, m := range members[:f.Position-1] {
		if !validPackage(m) {
			return nil, false
		}
		p := m.Workspace.Implementation
		if !p.uses(prev) {
			return nil, false
		}
		prev = p
	}
	return prev, true
}

func Ready(cards map[string]Task, v Task) bool {
	for _, id := range v.Fields.DependsOn {
		if dep := cards[id]; dep.ProjectID != v.ProjectID || dep.Status != "done" {
			return false
		}
	}
	if v.Workspace != nil {
		if a := v.Workspace.Details.Autonomous; a != nil && !*a {
			return false
		}
	}
	if f := v.Feature(); f != nil && f.Position == 1 && len(externalPrerequisites(cards, Members(cards, v))) > 0 {
		return false
	}
	prev, ok := FeatureBase(cards, v)
	if !ok {
		return false
	}
	if prev != nil && (v.Status == "verified" || v.Status == "done") {
		return validPackage(v) && v.Workspace.Implementation.uses(prev)
	}
	return true
}

func (v Task) NeedsVerification() bool {
	return v.Feature() != nil || v.Workspace != nil && len(v.Workspace.Details.Orders) > 0
}

func (v Task) SelectedPlan() (string, uint64) {
	if v.Workspace != nil {
		id := v.Workspace.Details.PlanID
		for i := len(v.Workspace.History) - 1; i >= 0; i-- {
			if e := v.Workspace.History[i]; e.ID == id {
				return id, e.Version
			}
		}
	}
	return "", 0
}

// ApplyFinish is called only after the store has fenced the running grant.
// It consumes the attempt, without giving the editor any way to issue proof.
func ApplyFinish(cards map[string]Task, v Task, g Grant, o Outcome, authority string) (Task, error) {
	if v.Key != g.Key || v.Generation != g.Generation || v.Revision != g.ExpectedRevision+1 || v.Status != "running" {
		return v, ErrState
	}
	switch o.Status {
	case "done":
		if v.NeedsVerification() {
			return v, ErrState
		}
	case "verified":
		if !v.NeedsVerification() || !Ready(cards, v) {
			return v, ErrState
		}
		var p Implementation
		if json.Unmarshal([]byte(o.Proof), &p) != nil {
			return v, ErrInvalidRequest
		}
		v = copyWorkspace(v)
		v.Workspace.Implementation = &p
		v.Workspace.Receipts = nil
		v.Status = "verified"
		plan, version := v.SelectedPlan()
		prev, ok := FeatureBase(cards, v)
		if !ok || !validPackage(v) || p.Authority != authority || p.Revision != g.ExpectedRevision || p.WorkerID != g.WorkerID || p.AttemptID != g.AttemptID || p.ReportID != o.ReportID || p.PlanID != plan || p.PlanVersion != version || !p.uses(prev) {
			return v, ErrState
		}
	case "failed", "review", "cancelled":
	default:
		return v, ErrState
	}
	if o.Status != "verified" && o.Proof != "" {
		return v, ErrState
	}
	v.Status = o.Status
	if v.Workspace != nil {
		v = copyWorkspace(v)
		v.Workspace.log(g.WorkerID, time.Now().UTC(), Note{Kind: "attempt", Text: o.Status, AttemptID: g.AttemptID, Evidence: o.ReportID})
		v.Workspace.Archived = o.Status == "done" || o.Status == "cancelled"
	}
	return v, nil
}

func (v Task) RequiredOrders() []string {
	if v.Workspace == nil {
		return nil
	}
	ids := slices.Clone(v.Workspace.Details.Orders)
	if v.Feature() != nil && !slices.Contains(ids, "deploy") {
		ids = append(ids, "deploy")
	}
	return ids
}

func (v Task) Receipt(id string) *OrderResult {
	if v.Workspace != nil {
		for _, r := range v.Workspace.Receipts {
			if r.ID == id {
				return &r
			}
		}
	}
	return nil
}

func ApplyOrder(cards map[string]Task, k Key, rev uint64, r OrderResult, actor string, now time.Time) (Task, error) {
	v := cards[k.TaskID]
	if v.Key != k {
		return v, ErrNotFound
	}
	if v.Revision != rev {
		return v, ErrConflict
	}
	if v.Status != "verified" || !validPackage(v) || !Ready(cards, v) {
		return v, ErrState
	}
	p := v.Workspace.Implementation
	if p.WorkerID != actor || p.AttemptID != r.AttemptID || p.Commit != r.Commit || !token.MatchString(r.OperationID) || !slices.Contains(v.RequiredOrders(), r.ID) || v.Receipt(r.ID) != nil {
		return v, ErrState
	}
	if r.ID == "deploy" {
		if !digest.MatchString(r.ArtifactSHA256) || !token.MatchString(r.Environment) {
			return v, ErrInvalidRequest
		}
		tip := p.Commit
		if f := v.Feature(); f != nil && f.Policy != "immediate" {
			var prev *Implementation
			for _, m := range Members(cards, v) {
				if !validPackage(m) {
					return v, ErrState
				}
				next := m.Workspace.Implementation
				if next.Authority != p.Authority || !next.uses(prev) {
					return v, ErrState
				}
				if f.Policy == "sequential" && m.Feature().Position < f.Position && m.Receipt("deploy") == nil {
					return v, ErrState
				}
				prev = next
			}
			if f.Policy == "together" {
				if prev == nil {
					return v, ErrState
				}
				tip = prev.Commit
			}
		}
		if r.Tip != tip {
			return v, ErrState
		}
	}
	v = copyWorkspace(v)
	w := v.Workspace
	if r.ID == "deploy" && r.Evidence == "" {
		if w.Deployment != nil {
			return v, ErrState
		}
		w.Deployment = &r
		w.log(actor, now, Note{Kind: "intent", OrderID: r.ID, AttemptID: r.AttemptID, Text: r.OperationID})
	} else {
		if strings.TrimSpace(r.Evidence) == "" || len(r.Evidence) > 1024 {
			return v, ErrInvalidRequest
		}
		if r.ID == "deploy" {
			intent := r
			intent.Evidence = ""
			if w.Deployment == nil || *w.Deployment != intent {
				return v, ErrState
			}
			w.Deployment = nil
		}
		w.Receipts = append(w.Receipts, r)
		w.log(actor, now, Note{Kind: "confirmed", OrderID: r.ID, AttemptID: r.AttemptID, Text: r.OperationID, Evidence: r.Evidence})
		if len(w.Receipts) == len(v.RequiredOrders()) {
			v.Status = "done"
			w.Archived = true
		}
	}
	v.Revision++
	return v, nil
}
