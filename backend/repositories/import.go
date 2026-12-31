package repositories

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	ts "forge.local/contracts/taskservice/v1"
	"forge.local/worker/config"
	"forge.local/worker/projectprofile"
)

// Only the operator can opt a CLI registration into attachment. The client
// never supplies a local path, a replacement root or a publication target.
type importPin struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
}

// Hash the materialized files, including untracked and ignored files. Git
// status alone can hide a sparse checkout or an assume-unchanged entry.
func treeDigest(ctx context.Context, root string, checkout bool) (string, error) {
	h := sha256.New()
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil || (path == root && !info.IsDir()) || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return ts.ErrState
		}
		if checkout && rel == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			fmt.Fprintf(h, "d%q\n", rel)
			return nil
		}
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > 128<<20-total {
			return ts.ErrState
		}
		total += info.Size()
		fmt.Fprintf(h, "f%q %t %d\n", rel, info.Mode()&0100 != 0, info.Size())
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
		if err != nil || n != info.Size() {
			return ts.ErrState
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func verifyImport(ctx context.Context, repo, stage, sha string) (string, error) {
	gitDir := filepath.Join(repo, ".git")
	for _, path := range []string{repo, gitDir} {
		if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
			return "", ts.ErrState
		}
	}
	sum, err := treeDigest(ctx, gitDir, false)
	if err != nil {
		return "", ts.ErrState
	}
	for _, name := range []string{"objects/info/alternates", "objects/info/http-alternates", "commondir", "info/grafts", "refs/replace"} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); !os.IsNotExist(err) {
			return "", ts.ErrState
		}
	}
	head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil || string(head) != sha+"\n" {
		return "", ts.ErrState
	}
	// Use plumbing only. Do not execute checkout filters or update the index
	// in the operator's copy. Disallow lazy fetching and replacement objects.
	if _, err = runGit(ctx, repo, "", "--no-replace-objects", "fsck", "--strict", "--no-reflogs", "--no-dangling", sha); err != nil {
		return "", ts.ErrState
	}
	// Reject staged changes even when the working files have been restored.
	index := func(dir string) (string, error) {
		return runGit(ctx, dir, "", "--no-replace-objects", "ls-files", "--stage", "-v", "-z")
	}
	expected, err := index(filepath.Join(stage, "repo"))
	if err != nil {
		return "", err
	}
	if got, e := index(repo); e != nil || got != expected {
		return "", ts.ErrState
	}
	return sum, nil
}

func importKey(token string) string    { return digest([]string{"import-pin", token}) }
func importDone(project string) string { return digest([]string{"import-complete", project}) }

// attach runs under the same registrar flock as Connect. The existing repo
// is never moved. Only the final selector grants execution authority.
func (s *Store) attach(ctx context.Context, dir string, in input, token, intent string) (any, error) {
	// A lost READY on an already confirmed project is damage, not an
	// interrupted first installation. Do not select an old snapshot again.
	if done, err := projectprofile.Intent(s.root, importDone(in.ProjectID)); err != nil || done != "" {
		return nil, ts.ErrState
	}
	pin := s.cfg.Imports[in.ProjectID]
	repo := filepath.Join(dir, "repo")
	root, err := s.tasks.ProjectRoot(ctx, in.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ts.ErrState
	}
	if err != nil {
		return nil, err
	}
	if root != repo || pin.Repository != in.Repository || pin.Branch != in.Branch || !commitID.MatchString(pin.Commit) || in.AccessID != "" || in.RemoteBranch != "" {
		return nil, ts.ErrState
	}
	source, protocol, err := s.cfg.source(in.Repository)
	if err != nil || protocol != "file" || source == dir || strings.HasPrefix(source, dir+"/") || strings.HasPrefix(dir, source+"/") {
		return nil, ts.ErrState
	}
	p, err := s.selectPreset(ctx, in)
	if err != nil {
		return nil, err
	}
	if err = projectprofile.RecordIntent(s.root, token, intent); err != nil {
		return nil, err
	}
	// Do not let a changed server policy retarget a retry before READY.
	if err = projectprofile.RecordIntent(s.root, importKey(token), digest(pin)); err != nil {
		return nil, ts.ErrState
	}
	stage, err := os.MkdirTemp(s.root, ".import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	sha, err := snapshot(ctx, stage, source, protocol, in.Branch, nil)
	if err != nil {
		return nil, err
	}
	if sha != pin.Commit {
		return nil, ts.ErrState
	}
	want, err := treeDigest(ctx, filepath.Join(stage, "repo"), true)
	if err != nil {
		return nil, ts.ErrState
	}
	original, err := os.Lstat(repo)
	if err != nil {
		return nil, ts.ErrState
	}
	gitSum, err := verifyImport(ctx, repo, stage, sha)
	if err != nil {
		return nil, ts.ErrState
	}
	rec := registration{profile{1, in, sha, "work", "ready"}, token, intent}
	if err = s.writeProfiles(stage, dir, p, rec); err != nil {
		return nil, err
	}
	pending, err := projectprofile.Pending(stage)
	if err != nil {
		return nil, ts.ErrState
	}
	raw, err := pending.Read("contractor.json")
	if err != nil || config.ValidateContractorJSON(raw, dir) != nil {
		return nil, ts.ErrState
	}
	root, err = s.tasks.ProjectRoot(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if root != repo {
		return nil, ts.ErrState
	}
	err = s.tasks.WhileIdle(ctx, in.ProjectID, func() error {
		// Recheck after acquiring the idle fence without running Git in the transaction.
		now, e := os.Lstat(repo)
		if e != nil || !os.SameFile(original, now) || !privateDirectory(dir) {
			return ts.ErrState
		}
		if sum, e := treeDigest(ctx, filepath.Join(repo, ".git"), false); e != nil || sum != gitSum {
			return ts.ErrState
		}
		if sum, e := treeDigest(ctx, repo, true); e != nil || sum != want {
			return ts.ErrState
		}
		return s.publishImport(ctx, stage, dir, pending, token)
	})
	if err != nil {
		return nil, err
	}
	return rec.Profile, nil
}

// A crash between renames leaves no READY. Resume only this request's exact
// directories, never a pre-existing work branch or an unselected revision.
func (s *Store) publishImport(ctx context.Context, stage, dir string, pending projectprofile.Snapshot, token string) error {
	name := filepath.Base(pending.Directory())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ts.ErrState
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() != "repo" && entry.Name() != "work.git" && entry.Name() != name {
			return ts.ErrState
		}
	}
	// The receipt binds the entire bare repository, including Git config
	// and refs, to this request and the prepared profile, not just HEAD.
	key := digest([]string{"import-work", token, name})
	dst := filepath.Join(dir, "work.git")
	_, err = os.Lstat(dst)
	resume := err == nil
	if resume {
		prior, e := projectprofile.Intent(s.root, key)
		if e != nil || prior == "" {
			return ts.ErrState
		}
		if got, e := treeDigest(ctx, dst, false); e != nil || got != prior {
			return ts.ErrState
		}
	} else if os.IsNotExist(err) {
		if len(entries) != 1 {
			return ts.ErrState
		}
		sum, e := treeDigest(ctx, filepath.Join(stage, "work.git"), false)
		if e != nil || projectprofile.RecordIntent(s.root, key, sum) != nil {
			return ts.ErrState
		}
	} else {
		return ts.ErrState
	}
	if ctx.Err() != nil {
		return ts.ErrUnavailable
	}
	if err = pending.Attach(dir, resume); err != nil {
		return ts.ErrUnknown
	}
	selected, err := projectprofile.Open(dir)
	if err != nil || selected.Directory() != filepath.Join(dir, name) || !selected.Current() {
		return ts.ErrUnknown
	}
	if err = projectprofile.RecordIntent(s.root, importDone(filepath.Base(dir)), token); err != nil {
		return ts.ErrUnknown
	}
	return nil
}
