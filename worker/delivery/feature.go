package delivery

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	t "forge.local/contracts/taskservice/v1"
)

// FeatureTarget is an operator authorization for an exact, reviewed Git tip.
// Neither the task's requested branch nor a file from the task selects a target.
type FeatureTarget struct {
	Feature, Tip, Environment, Directory, Worker string
}
type Authority interface {
	t.Catalog
	t.OrderResolver
}

// PublishFeature deploys to immutable version directories. The receiving
// directory creates package.bin with link(2), never replacing an existing file.
// After an ambiguous response a new invocation must inspect that same path.
func (g *Gate) PublishFeature(ctx context.Context, db Authority, target FeatureTarget) ([]t.OrderResult, error) {
	return g.publishFeature(ctx, db, target, Directory{})
}

func (g *Gate) publishFeature(ctx context.Context, db Authority, target FeatureTarget, adapter Adapter) ([]t.OrderResult, error) {
	if !g.ChainEnabled() || !validOID(target.Tip) || !id.MatchString(target.Environment) || !id.MatchString(target.Feature) || !id.MatchString(target.Worker) || directory(target.Directory) != nil {
		return nil, ErrDenied
	}
	project := g.profile.ProjectID
	authority, err := db.AuthorityID(ctx)
	if err != nil {
		return nil, err
	}
	cards := map[string]t.Task{}
	var selected t.Task
	for page := (t.Page{}); ; {
		batch, err := db.List(ctx, project, page)
		if err != nil {
			return nil, err
		}
		for _, v := range batch.Items {
			if v.ProjectID != project {
				return nil, ErrConflict
			}
			cards[v.TaskID] = v
			if f := v.Feature(); f != nil && f.ID == target.Feature {
				selected = v
			}
		}
		if batch.NextPageToken == "" {
			break
		}
		page.PageToken = batch.NextPageToken
	}
	f := selected.Feature()
	if f == nil || f.Branch != g.FeatureBranch() {
		return nil, ErrDenied
	}
	members := t.Members(cards, selected)
	if len(members) == 0 {
		return nil, ErrConflict
	}
	if f.Policy == "immediate" {
		found := false
		for i, v := range members {
			if v.Workspace != nil && v.Workspace.Implementation != nil && v.Workspace.Implementation.Commit == target.Tip {
				members = members[:i+1]
				found = true
				break
			}
		}
		if !found {
			return nil, ErrConflict
		}
	}
	repo, head, err := g.NextBase(ctx, project, g.profile.Chain.BaseCommit)
	if err != nil {
		return nil, err
	}
	if f.Policy != "immediate" && head != target.Tip {
		// A newer legitimate commit forbids new publications of the old batch.
		// Historical intents can still be reconciled against the exact target.
		for _, v := range members {
			if v.Workspace == nil || v.Workspace.Deployment == nil && v.Receipt("deploy") == nil {
				return nil, ErrConflict
			}
		}
	}
	for _, v := range members {
		if (v.Status != "verified" && v.Status != "done") || v.Workspace == nil || v.Workspace.Implementation == nil || !t.Ready(cards, v) {
			return nil, ErrConflict
		}
		p := v.Workspace.Implementation
		if p.Authority != authority || p.WorkerID != target.Worker || p.TaskID != v.TaskID || p.Generation != v.Generation {
			return nil, ErrConflict
		}
		receipts, err := g.Check(ctx, project, v.TaskID, p.AttemptID, p.SHA256)
		proof := PatchProof{BaseCommit: p.Base, Commit: p.Commit, Tree: p.Tree}
		if err != nil || len(receipts) == 0 || receipts[0].OperationID != p.Verification || receipts[0].Evidence != proof.evidence("refs/heads/"+f.Branch, p.SHA256) {
			return nil, ErrConflict
		}
	}
	if members[len(members)-1].Workspace.Implementation.Commit != target.Tip {
		return nil, ErrConflict
	}
	var results []t.OrderResult
	for i, v := range members {
		group := []t.Task{v}
		if f.Policy == "together" {
			group = members
		} else if f.Policy == "immediate" && i < len(members)-1 {
			continue
		}
		r, e := g.publishVersion(ctx, db, repository(repo), target, adapter, group)
		if e != nil {
			return results, e
		}
		results = append(results, r)
		if f.Policy == "together" {
			break
		}
	}
	return results, nil
}

// Conservative inclusion check for the local target. A later commit may add
// files or append content. An overwrite/deletion of a member's result requires
// a new reviewed plan rather than crediting ancestry alone.
func featureArchive(ctx context.Context, repo repository, group []t.Task) ([]byte, error) {
	tip := group[len(group)-1].Workspace.Implementation.Commit
	data, err := repo.git(ctx, nil, "archive", "--format=tar", tip)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	tr := tar.NewReader(strings.NewReader(data))
	for {
		h, e := tr.Next()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return nil, ErrConflict
		}
		if h.Typeflag == tar.TypeXGlobalHeader && h.PAXRecords["comment"] == tip {
			continue
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Typeflag != tar.TypeReg || !filepath.IsLocal(h.Name) || h.Size > MaxBytes {
			return nil, ErrConflict
		}
		b, e := io.ReadAll(io.LimitReader(tr, MaxBytes+1))
		if e != nil || int64(len(b)) != h.Size {
			return nil, ErrConflict
		}
		files[h.Name] = b
	}
	for _, v := range group {
		p := v.Workspace.Implementation
		names, e := repo.git(ctx, nil, "diff-tree", "--no-commit-id", "-r", "--no-renames", "--name-only", "-z", p.Base, p.Commit)
		if e != nil || names == "" {
			return nil, ErrConflict
		}
		for _, name := range strings.Split(strings.TrimSuffix(names, "\x00"), "\x00") {
			item, e := repo.git(ctx, nil, "ls-tree", "-z", p.Commit, "--", ":(literal)"+name)
			if e != nil {
				return nil, ErrConflict
			}
			final, e := repo.git(ctx, nil, "ls-tree", "-z", tip, "--", ":(literal)"+name)
			if e != nil {
				return nil, ErrConflict
			}
			if item != final {
				base, e := repo.git(ctx, nil, "ls-tree", "-z", p.Base, "--", ":(literal)"+name)
				if e != nil || base == final || len(item) < 6 || len(final) < 6 || item[:6] != final[:6] {
					return nil, ErrConflict
				}
			}
			b, exists := files[name]
			if item == "" {
				if exists {
					return nil, ErrConflict
				}
				continue
			}
			old, e := repo.git(ctx, nil, "cat-file", "blob", p.Commit+":"+name)
			if e != nil || !exists || !bytes.HasPrefix(b, []byte(old)) {
				return nil, ErrConflict
			}
		}
	}
	return []byte(data), nil
}

func (g *Gate) publishVersion(ctx context.Context, db Authority, repo repository, target FeatureTarget, adapter Adapter, group []t.Task) (t.OrderResult, error) {
	var zero t.OrderResult
	data, err := featureArchive(ctx, repo, group)
	if err != nil {
		return zero, err
	}
	tip := group[len(group)-1].Workspace.Implementation.Commit
	sha := sum(data)
	key, _ := json.Marshal([]string{g.identity, target.Feature, target.Environment, target.Directory, tip, sha})
	op := "deploy-" + sum(key)
	req := Request{Step: Step{Kind: "deploy", Target: filepath.Join(target.Directory, op)}, ProjectID: g.profile.ProjectID, OperationID: op, SHA256: sha}
	results := make([]t.OrderResult, len(group))
	already := false
	for i, v := range group {
		p := v.Workspace.Implementation
		r := t.OrderResult{ID: "deploy", OperationID: op, Commit: p.Commit, AttemptID: p.AttemptID, Environment: target.Environment, ArtifactSHA256: sha, Tip: tip}
		results[i] = r
		if receipt := v.Receipt("deploy"); receipt != nil {
			got := *receipt
			got.Evidence = ""
			if got != r {
				return zero, ErrConflict
			}
			already = true
			continue
		}
		if intent := v.Workspace.Deployment; intent != nil {
			if *intent != r {
				return zero, ErrConflict
			}
			continue
		}
		v, err = db.ResolveOrder(ctx, t.Write{ActorID: target.Worker, IdempotencyKey: "begin-" + sum([]byte(op+v.TaskID))}, v.Key, v.Revision, r)
		if err != nil {
			return zero, err
		}
		group[i] = v
	}
	if !already {
		if e := os.Mkdir(req.Target, 0700); e != nil && !os.IsExist(e) {
			return zero, e
		}
	}
	if directory(req.Target) != nil {
		return zero, ErrConflict
	}
	evidence, err := adapter.Inspect(ctx, req)
	if err != nil {
		return zero, err
	}
	if evidence == "" {
		if already {
			return zero, ErrConflict
		}
		// Recheck the trusted branch after freezing all member intents.
		_, head, e := g.NextBase(ctx, g.profile.ProjectID, g.profile.Chain.BaseCommit)
		if e != nil || group[0].Feature().Policy != "immediate" && head != target.Tip {
			return zero, ErrConflict
		}
		if err = adapter.Apply(ctx, req, data); err != nil {
			return zero, ErrUnknown
		}
		evidence, err = adapter.Inspect(ctx, req)
		if err != nil || evidence == "" {
			return zero, ErrUnknown
		}
	}
	if evidence != "package.bin sha256 "+sha {
		return zero, ErrConflict
	}
	for i, v := range group {
		results[i].Evidence = evidence
		if old := v.Receipt("deploy"); old != nil {
			if *old != results[i] {
				return zero, ErrConflict
			}
			continue
		}
		_, err = db.ResolveOrder(ctx, t.Write{ActorID: target.Worker, IdempotencyKey: "receipt-" + sum([]byte(op+v.TaskID))}, v.Key, v.Revision, results[i])
		if err != nil {
			return zero, err
		}
	}
	return results[len(results)-1], nil
}
