package orchestration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Linked laptops share no folder and no Git remote (REQ-OR-18). The laptop that
// owns a task sends the exact commit that a step starts from as a Git bundle,
// and gets the step's commit back the same way. The other laptop keeps those
// commits in a repository of Lana's own, one for each owner laptop and project,
// next to one worktree for each attempt. It never touches the user's folders.

const (
	maxBundleBytes = 1 << 30
	keptCommits    = 20
	// An attempt that its owner laptop never collected is removed after this.
	keepUncollected = 7 * 24 * time.Hour
)

var commitName = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// CommitBundle names one commit on its way to another laptop.
type CommitBundle struct {
	Project string
	Attempt string
	Commit  string
	Part    FilePart
}

func (b CommitBundle) valid() bool {
	return safeComponent(b.Project) && safeComponent(b.Attempt) && !strings.HasPrefix(b.Attempt, "-") && commitName.MatchString(b.Commit)
}

func bundleRef(attempt string) string { return "refs/lana/send/" + attempt }

// linkedProject names the project of a scope on another laptop.
func linkedProject(scope Scope) string {
	if scope.Kind == ScopeWorkbench {
		return "space-" + scope.SpaceID
	}
	return "project-" + scope.ProjectID
}

// peerGit runs git on commits of another laptop: no hook of this laptop runs,
// and a file kept in Git LFS stays a pointer, because no server is there to ask.
func (m *WorkspaceManager) peerGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return m.gitRun(ctx, dir, nil, []string{"GIT_LFS_SKIP_SMUDGE=1", "GIT_TERMINAL_PROMPT=0"}, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
}

// cappedFile fails a write that would make the file larger than allowed.
type cappedFile struct {
	f    *os.File
	left int64
	full bool
}

func (c *cappedFile) Write(p []byte) (int, error) {
	if int64(len(p)) > c.left {
		c.full = true
		return 0, errors.New("the file is too large")
	}
	c.left -= int64(len(p))
	return c.f.Write(p)
}

func bundleTooLarge(limit int64) error {
	return codedErr(ErrInvalidInput, "commits_too_large", fmt.Sprintf("The Git history to send to the other laptop is larger than %d MB. Run this step on this laptop.", limit>>20), nil)
}

// writeBundle packs commit, without the commits that the reader has, into a
// temporary file. The path is empty when the reader needs nothing.
func (m *WorkspaceManager) writeBundle(ctx context.Context, repo, attempt, commit string, have []string, limit int64) (string, error) {
	args := []string{"rev-list", "--max-count=1", commit}
	var known []string
	for _, h := range have {
		if commitName.MatchString(h) && m.CommitRef(ctx, repo, h) != "" {
			known = append(known, "^"+h)
		}
	}
	out, err := m.gitCmd(ctx, repo, append(args, known...)...)
	if err != nil {
		return "", err
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return "", nil
	}
	if out, err := m.gitCmd(ctx, repo, "rev-parse", "--is-shallow-repository"); err != nil {
		return "", err
	} else if strings.TrimSpace(string(out)) == "true" {
		return "", codedErr(ErrInvalidInput, "shallow_repository", "This repository is a shallow copy, so its history cannot go to another laptop. Run git fetch --unshallow in it, then try again.", nil)
	}
	ref := bundleRef(attempt)
	if _, err := m.gitCmd(ctx, repo, "update-ref", ref, commit); err != nil {
		return "", err
	}
	defer func() { _, _ = m.gitCmd(context.WithoutCancel(ctx), repo, "update-ref", "-d", ref) }()
	f, err := os.CreateTemp("", "lana-commits-")
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	capped := &cappedFile{f: f, left: limit}
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "bundle", "create", "--quiet", "-", ref}, known...)...)
	cmd.Stdout, cmd.Stderr = capped, &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(f.Name())
		if capped.full {
			return "", bundleTooLarge(limit)
		}
		return "", fmt.Errorf("pack the commits: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return f.Name(), nil
}

// saveBundle copies a bundle of another laptop into a temporary file.
func saveBundle(r io.Reader, limit int64) (string, error) {
	f, err := os.CreateTemp("", "lana-commits-")
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	err = errors.Join(err, f.Close())
	if err == nil && n > limit {
		err = bundleTooLarge(limit)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// readBundle takes the commit of attempt out of a bundle, under the ref into.
// Git checks each object and that the history is complete. Nothing else in the
// bundle gets a name here, and no submodule is followed.
func (m *WorkspaceManager) readBundle(ctx context.Context, repo, path, attempt, commit, into string) error {
	bad := func(err error) error {
		return codedErr(ErrInvalidInput, "invalid_commits", "The commits from the other laptop could not be read: "+err.Error(), nil)
	}
	if _, err := m.peerGit(ctx, repo, "bundle", "verify", "--quiet", path); err != nil {
		return bad(err)
	}
	if _, err := m.peerGit(ctx, repo, "fetch", "--quiet", "--no-tags", "--no-prune", "--no-recurse-submodules", "--no-write-fetch-head", "--no-auto-gc", path, "+"+bundleRef(attempt)+":"+into); err != nil {
		return bad(err)
	}
	if got := m.CommitRef(ctx, repo, into); got != commit {
		_, _ = m.gitCmd(ctx, repo, "update-ref", "-d", into)
		return bad(fmt.Errorf("they hold %s, expected %s", got, commit))
	}
	return nil
}

// linkedArea is the folder for the work of one owner laptop on one project.
func (r *RemoteExecutor) linkedArea(peer, project string) (string, error) {
	if r.svc.evidence.root == "" || !safeComponent(peer) || !safeComponent(project) {
		return "", codedErr(ErrInvalidInput, "invalid_request", "invalid laptop or project", nil)
	}
	return filepath.Join(r.linkedRoot(), peer, project), nil
}

func (r *RemoteExecutor) linkedRoot() string {
	return filepath.Join(r.svc.evidence.root, "orchestration", "linked")
}

func (r *RemoteExecutor) ownsWorktree(rec RemoteAttemptReceipt) bool {
	return contained(r.linkedRoot(), rec.WorkspacePath)
}

func linkedRepo(area string) string { return filepath.Join(area, "repo.git") }

// HaveCommits lists commits that this laptop still has of a peer's project, so
// that the peer sends only newer ones.
func (r *RemoteExecutor) HaveCommits(ctx context.Context, peer, project string, allowInbound bool) ([]string, error) {
	if !allowInbound {
		return nil, errInboundOff()
	}
	area, err := r.linkedArea(peer, project)
	if err != nil {
		return nil, err
	}
	have := []string{}
	if _, err := os.Stat(linkedRepo(area)); err != nil {
		return have, nil
	}
	out, err := r.svc.workspace.gitCmd(ctx, linkedRepo(area), "for-each-ref", "--format=%(objectname)", "refs/lana/commits/")
	if err != nil {
		return nil, err
	}
	return append(have, strings.Fields(string(out))...), nil
}

// ImportCommits stores the commit that a peer's next attempt starts from.
func (r *RemoteExecutor) ImportCommits(ctx context.Context, peer string, b CommitBundle, allowInbound bool, body io.Reader) error {
	if !allowInbound {
		return errInboundOff()
	}
	area, err := r.linkedArea(peer, b.Project)
	if err != nil {
		return err
	}
	if !b.valid() {
		return codedErr(ErrInvalidInput, "invalid_request", "invalid commit or attempt", nil)
	}
	path, err := r.savePart(area, b.Attempt, b.Part, body, r.svc.maxBundle)
	if err != nil {
		return err
	}
	defer dropPart(path)

	r.commits.Lock()
	defer r.commits.Unlock()
	m, repo := r.svc.workspace, linkedRepo(area)
	if _, err := os.Stat(filepath.Join(repo, "HEAD")); err != nil {
		if err := privateDir(area); err != nil {
			return err
		}
		format := "sha1"
		if len(b.Commit) == 64 {
			format = "sha256"
		}
		if _, err := m.gitCmd(ctx, area, "init", "--quiet", "--bare", "--template=", "--initial-branch=main", "--object-format="+format, repo); err != nil {
			return err
		}
	}
	if err := m.readBundle(ctx, repo, path, b.Attempt, b.Commit, "refs/lana/commits/"+b.Commit); err != nil {
		return err
	}
	r.tidyLinkedArea(ctx, area, b.Commit)
	return nil
}

// ProofFile names one file for a reviewer on another laptop.
type ProofFile struct {
	Project string
	Attempt string
	ID      string
	Part    FilePart
}

const (
	proofSuffix   = "-proof"
	maxProofBytes = 200 << 20
	maxProofFiles = 200
)

// ImportProof stores a file for the review that a peer is about to start. The
// linked laptop sends it, because this laptop may have no way to call back. The
// review compares it with the checksum in its request.
func (r *RemoteExecutor) ImportProof(ctx context.Context, peer string, p ProofFile, allowInbound bool, body io.Reader) error {
	if !allowInbound {
		return errInboundOff()
	}
	area, err := r.linkedArea(peer, p.Project)
	if err != nil {
		return err
	}
	if !safeComponent(p.Attempt) || !safeComponent(p.ID) {
		return codedErr(ErrInvalidInput, "invalid_request", "invalid attempt or proof", nil)
	}
	if _, found, err := r.svc.store.GetRemoteReceipt(ctx, p.Attempt); err != nil || found {
		return errors.Join(err, codedErr(ErrControlConflict, "attempt_started", "this step already started", nil))
	}
	dir := filepath.Join(area, p.Attempt+proofSuffix)
	if err := privateDir(dir); err != nil {
		return err
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) >= maxProofFiles {
		return errors.Join(err, codedErr(ErrInvalidInput, "too_much_proof", "too many files for one review", nil))
	}
	path, err := r.savePart(area, p.Attempt, p.Part, body, maxProofBytes)
	if err != nil {
		return err
	}
	defer dropPart(path)
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(filepath.Join(dir, p.ID), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

// tidyLinkedArea forgets old commits, and worktrees that nobody collects.
func (r *RemoteExecutor) tidyLinkedArea(ctx context.Context, area, current string) {
	repo := linkedRepo(area)
	if out, err := r.svc.workspace.gitCmd(ctx, repo, "for-each-ref", "--sort=-creatordate", "--format=%(refname)", "refs/lana/commits/"); err == nil {
		for i, ref := range strings.Fields(string(out)) {
			if i >= keptCommits && !strings.HasSuffix(ref, "/"+current) {
				_, _ = r.svc.workspace.gitCmd(ctx, repo, "update-ref", "-d", ref)
			}
		}
	}
	entries, _ := os.ReadDir(area)
	for _, e := range entries {
		i := strings.LastIndexByte(e.Name(), '-')
		if i <= 0 {
			continue
		}
		id := e.Name()[:i]
		rec, found, err := r.svc.store.GetRemoteReceipt(ctx, id)
		r.mu.Lock()
		live := r.activeRuns[id] != nil
		r.mu.Unlock()
		if info, statErr := e.Info(); !found && (strings.HasSuffix(e.Name(), proofSuffix) || strings.HasSuffix(e.Name(), partSuffix)) && statErr == nil && r.svc.now().Sub(info.ModTime()) < keepUncollected {
			continue // Its step has not started yet.
		}
		if err == nil && !live && (!found || r.svc.now().Sub(rec.UpdatedAt) > keepUncollected) {
			r.removeWorktree(ctx, filepath.Join(area, e.Name()))
		}
	}
}

func (r *RemoteExecutor) addWorktree(ctx context.Context, path, commit string, repos []string) error {
	r.commits.Lock()
	defer r.commits.Unlock()
	m, repo := r.svc.workspace, linkedRepo(filepath.Dir(path))
	if _, err := m.peerGit(ctx, repo, "worktree", "add", "--quiet", "--detach", "--no-checkout", path, commit); err != nil {
		return err
	}
	if len(repos) > 0 {
		if _, err := m.peerGit(ctx, path, append([]string{"sparse-checkout", "set", "--cone", "--end-of-options"}, repos...)...); err != nil {
			return err
		}
	}
	_, err := m.peerGit(ctx, path, "reset", "--hard", "--quiet")
	return err
}

func (r *RemoteExecutor) removeWorktree(ctx context.Context, path string) {
	if !contained(r.linkedRoot(), path) || filepath.Base(path) == "repo.git" {
		return
	}
	repo := linkedRepo(filepath.Dir(path))
	_, _ = r.svc.workspace.gitCmd(ctx, repo, "worktree", "remove", "--force", "--force", path)
	_ = os.RemoveAll(path)
	_, _ = r.svc.workspace.gitCmd(ctx, repo, "worktree", "prune")
}

// ExportCommits packs the result of a finished attempt for the laptop that owns
// it. The file stays until the owner releases the attempt, so that a transfer
// that broke off goes on with the same bytes.
func (r *RemoteExecutor) ExportCommits(ctx context.Context, peer, attempt string) (string, error) {
	rec, ok, err := r.svc.store.GetRemoteReceipt(ctx, attempt)
	if err != nil {
		return "", err
	}
	if !ok || peer == "" || rec.AuthorityDevice != peer || rec.State != "completed" || !r.ownsWorktree(rec) || !commitName.MatchString(rec.CandidateRef) {
		return "", ErrNotFound
	}
	area := filepath.Dir(rec.WorkspacePath)
	kept := filepath.Join(area, attempt+bundleSuffix)
	r.commits.Lock()
	defer r.commits.Unlock()
	if _, err := os.Stat(kept); err == nil {
		return kept, nil
	}
	path, err := r.svc.workspace.writeBundle(ctx, linkedRepo(area), attempt, rec.CandidateRef, []string{rec.BaseRef}, r.svc.maxBundle)
	if err == nil && path == "" {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(path) }()
	return kept, moveFile(path, kept)
}

func validRepoNames(names []string) bool {
	return !slices.ContainsFunc(names, func(n string) bool { return n == "" || !filepath.IsLocal(n) || strings.ContainsAny(n, "\n\x00") })
}

func errInboundOff() error {
	return codedErr(ErrForbidden, "inbound_off", "this laptop does not accept work from linked laptops", nil)
}
