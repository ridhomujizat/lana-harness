package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/gitinfo"
	"github.com/ridhomujizat/lana-harness/internal/workbench/preview"
)

// WorkspaceManager handles real Git worktree isolation, diff inspection,
// verification command execution, optional Git integration, and safe cleanup
// reusing internal/workbench/gitinfo (REQ-OR-12, REQ-OR-15, AC-OR-09).
type WorkspaceManager struct {
	runner *gitinfo.Runner
	rootMu sync.Mutex // one snapshot of a folder with many repositories at a time
}

// NewWorkspaceManager builds a WorkspaceManager backed by gitinfo.Runner.
func NewWorkspaceManager(runner *gitinfo.Runner) *WorkspaceManager {
	if runner == nil {
		home, _ := os.UserHomeDir()
		runner = gitinfo.NewRunner(preview.NewPolicy(home, []string{os.TempDir()}))
	}
	return &WorkspaceManager{runner: runner}
}

// WorktreeAllocation describes a prepared execution workspace for an attempt.
type WorktreeAllocation struct {
	WorkspacePath string
	WorktreePath  string
	IsGit         bool
	Isolated      bool
	Branch        string
	BaseRef       string
	StartRef      string
	TaskOwned     bool
}

// PrepareWorkspace resolves whether workspaceDir is a Git repo and, when
// isolateParallel is true and Git is present, creates a task-owned isolated
// worktree so parallel Git edits never collide (REQ-OR-15, AC-OR-09).
func (m *WorkspaceManager) PrepareWorkspace(ctx context.Context, workspaceDir, taskID, nodeID string, isolateParallel bool) (WorktreeAllocation, error) {
	return m.PrepareWorkspaceWithInputs(ctx, workspaceDir, taskID, nodeID, isolateParallel, nil)
}

// PrepareWorkspaceWithInputs prepares an execution workspace, optionally
// isolating it in a task-owned Git worktree initialized from the combined
// candidate commits of inputRefs (Round 2 Item C). A merge conflict between
// parallel candidates returns ErrControlConflict ("candidate_merge_conflict")
// rather than silently losing changes.
func (m *WorkspaceManager) PrepareWorkspaceWithInputs(ctx context.Context, workspaceDir, taskID, nodeID string, isolateParallel bool, inputRefs []string) (WorktreeAllocation, error) {
	if strings.TrimSpace(workspaceDir) == "" {
		return WorktreeAllocation{}, nil
	}
	absDir, err := filepath.Abs(workspaceDir)
	if err != nil {
		absDir = filepath.Clean(workspaceDir)
	}
	if _, err := os.Stat(absDir); err != nil {
		return WorktreeAllocation{}, fmt.Errorf("workspace %q unavailable: %w", absDir, err)
	}
	info, isRepo, err := m.repo(ctx, absDir)
	if err != nil {
		return WorktreeAllocation{}, err
	}
	var holds []string // the repositories of a folder that is none itself
	if !isRepo && (isolateParallel || len(inputRefs) > 0) {
		if holds, err = m.roots(ctx, absDir); err != nil {
			return WorktreeAllocation{}, err
		}
	}
	root := ""
	var baseSHA string
	if len(holds) > 0 {
		root = absDir
		if baseSHA, _, err = m.snapshotRoot(ctx, root); err != nil {
			return WorktreeAllocation{}, fmt.Errorf("copy the repositories in %s: %w", root, err)
		}
		info, isRepo = gitinfo.Info{Worktree: rootStore(root)}, true
	}
	if !isRepo {
		// Non-Git project is explicitly supported (REQ-OR-15).
		return WorktreeAllocation{
			WorkspacePath: absDir,
			WorktreePath:  absDir,
			IsGit:         false,
			Isolated:      false,
		}, nil
	}
	if root == "" {
		if baseSHA = m.CommitSHA(ctx, info.Worktree); baseSHA == "" {
			baseSHA = m.HeadSHA(ctx, info.Worktree)
		}
		empty, err := m.withoutCommit(ctx, info.Worktree)
		if err != nil {
			return WorktreeAllocation{}, err
		}
		if empty {
			// A new repository has no commit to branch from. Work in the folder
			// itself, as without Git, and leave the first commit to the owner.
			return WorktreeAllocation{WorkspacePath: absDir, WorktreePath: absDir}, nil
		}
	}
	alloc := WorktreeAllocation{
		WorkspacePath: info.Worktree,
		WorktreePath:  info.Worktree,
		IsGit:         true,
		BaseRef:       baseSHA,
		StartRef:      baseSHA,
	}
	if root != "" {
		alloc.WorkspacePath, alloc.WorktreePath = root, root
	}

	// Filter to valid Git commit refs among inputRefs.
	validRefs := make([]string, 0, len(inputRefs))
	seenRef := map[string]bool{}
	for _, ref := range inputRefs {
		ref = strings.TrimSpace(ref)
		if ref == "" || seenRef[ref] || strings.Contains(ref, "-dirty-") || strings.HasPrefix(ref, "nogit-") {
			continue
		}
		if _, rerr := m.gitCmd(ctx, info.Worktree, "rev-parse", "--verify", "-q", ref+"^{commit}"); rerr == nil {
			seenRef[ref] = true
			validRefs = append(validRefs, ref)
		} else if gitBusy(rerr) {
			return WorktreeAllocation{}, fmt.Errorf("git cannot read the work of an earlier step: %w", rerr) // Never go on without it.
		}
	}

	if !isolateParallel && len(validRefs) == 0 {
		return alloc, nil
	}

	safeTask := sanitizeBranchToken(taskID)
	safeNode := sanitizeBranchToken(nodeID)
	suffix := time.Now().UnixNano()
	branch := fmt.Sprintf("lana/%s-%s-%d", safeTask, safeNode, suffix)
	wtRoot := filepath.Join(filepath.Dir(info.Worktree), ".lana-worktrees", filepath.Base(info.Worktree))
	if root != "" {
		wtRoot = filepath.Dir(info.Worktree)
	}
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return alloc, err
	}
	wtPath := filepath.Join(wtRoot, fmt.Sprintf("%s-%s-%d", safeTask, safeNode, suffix))

	startRef := "HEAD"
	if len(validRefs) > 0 {
		startRef = validRefs[0]
	}
	if root != "" {
		if startRef == "HEAD" {
			startRef = baseSHA
		}
		err = m.addRootWorktree(ctx, info.Worktree, baseSHA, branch, wtPath, startRef, validRefs)
	} else {
		_, err = m.gitCmd(ctx, info.Worktree, "worktree", "add", "-b", branch, wtPath, startRef)
	}
	if err != nil {
		return alloc, fmt.Errorf("create isolated worktree: %w", err)
	}

	// Combine any additional parallel prerequisite candidates cleanly.
	// Internal candidate merges disable owner hooks & GPG signing (Round 3 Point 5).
	if len(validRefs) > 1 {
		for _, ref := range validRefs[1:] {
			if _, err := m.gitCmd(ctx, wtPath, "-c", "commit.gpgsign=false", "merge", "--no-ff", "--no-verify", "-m", fmt.Sprintf("Lana combine candidate %s", ref[:min(12, len(ref))]), ref); err != nil {
				conflictsOut, _ := m.gitCmd(ctx, wtPath, "diff", "--name-only", "-z", "--diff-filter=U")
				conflictFiles := strings.Join(parseNullSeparated(conflictsOut), ", ")
				_, _ = m.gitCmd(ctx, wtPath, "merge", "--abort")
				_, _ = m.gitCmd(ctx, info.Worktree, "worktree", "remove", "--force", wtPath)
				_, _ = m.gitCmd(ctx, info.Worktree, "branch", "-D", branch)
				msg := fmt.Sprintf("merge conflict combining parallel candidate %s", ref[:min(12, len(ref))])
				if conflictFiles != "" {
					msg += " in files: " + conflictFiles
				}
				return WorktreeAllocation{}, codedErr(ErrControlConflict, "candidate_merge_conflict", msg, map[string]any{
					"candidates":     validRefs,
					"conflict_files": conflictFiles,
				})
			}
		}
	}

	alloc.WorktreePath = wtPath
	alloc.Isolated = true
	alloc.Branch = branch
	alloc.StartRef = m.CommitSHA(ctx, wtPath)
	alloc.TaskOwned = true
	return alloc, nil
}

// repo finds the repository of dir. ok is false for a folder without one. Git can
// also fail for a moment on a busy computer. That says nothing about the folder,
// so it is tried again and then returned as an error: a step that lost its own
// worktree would work in the folder of the owner.
func (m *WorkspaceManager) repo(ctx context.Context, dir string) (info gitinfo.Info, ok bool, err error) {
	ok, err = askGit(ctx, dir, func() (err error) { info, err = m.runner.Resolve(ctx, dir); return err })
	return info, ok, err
}

// roots names the repositories in dir when dir is outside any itself.
func (m *WorkspaceManager) roots(ctx context.Context, dir string) (names []string, err error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	_, err = askGit(ctx, dir, func() error {
		info, err := m.runner.DetectRoot(ctx, dir)
		names = info.Repos
		return err
	})
	return names, err
}

// askGit asks up to three times. found is false when the answer is that Lana
// cannot use Git there, which stays so.
func askGit(ctx context.Context, dir string, ask func() error) (found bool, err error) {
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(time.Duration(try) * 200 * time.Millisecond):
			}
		}
		if err = ask(); err == nil {
			return true, nil
		}
		if errors.Is(err, gitinfo.ErrNotARepo) || errors.Is(err, gitinfo.ErrNotARoot) || errors.Is(err, gitinfo.ErrMissingDir) || errors.Is(err, gitinfo.ErrForbiddenPath) || gitUnusable.MatchString(err.Error()) {
			return false, nil
		}
	}
	return false, fmt.Errorf("git cannot read %s: %w", dir, err)
}

// gitUnusable matches a computer without Git, a bare repository, and one of
// another user. A step works in such a folder itself, as without Git.
var gitUnusable = regexp.MustCompile(`(?i)executable file not found|must be run in a work tree|dubious ownership|xcode-select|xcrun: error`)

// withoutCommit tells a new repository from one that Git cannot read right now.
func (m *WorkspaceManager) withoutCommit(ctx context.Context, dir string) (empty bool, err error) {
	if _, err = m.gitCmd(ctx, dir, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		return false, nil
	}
	var ge *gitError
	if errors.As(err, &ge) && ge.code == 1 {
		return true, nil
	}
	return false, fmt.Errorf("git cannot read the commit of %s: %w", dir, err)
}

// CommitSHA returns the clean HEAD commit SHA of dir, or "" if not a Git repo.
func (m *WorkspaceManager) CommitSHA(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	out, err := m.gitCmd(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CommitRef resolves ref to a commit in dir, or "" when it is unknown there.
func (m *WorkspaceManager) CommitRef(ctx context.Context, dir, ref string) string {
	sha, _ := m.findCommit(ctx, dir, ref)
	return sha
}

// findCommit is CommitRef that tells an unknown commit from a Git that cannot
// answer right now.
func (m *WorkspaceManager) findCommit(ctx context.Context, dir, ref string) (string, error) {
	out, err := m.gitCmd(ctx, dir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if gitBusy(err) {
		return "", fmt.Errorf("git cannot read the commit of the result: %w", err)
	}
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

// restoreFiles puts files of a worktree back to what the step started from.
func (m *WorkspaceManager) restoreFiles(ctx context.Context, dir, start string, files []string) error {
	_, err := m.gitCmd(ctx, dir, append([]string{"--literal-pathspecs", "restore", "--source=" + start, "--staged", "--worktree", "--"}, files...)...)
	return err
}

// SnapshotTaskWorktree commits any uncommitted/untracked worker changes inside
// a task-owned isolated worktree so downstream steps and independent review
// see an exact Git commit candidate without touching the owner's main tree.
// Internal candidate snapshots bypass owner git hooks and GPG signing (Round 3 Point 5).
func (m *WorkspaceManager) SnapshotTaskWorktree(ctx context.Context, wtPath, taskID, nodeID string) (string, error) {
	if wtPath == "" {
		return "", nil
	}
	if _, ok, err := m.repo(ctx, wtPath); err != nil {
		return "", err
	} else if !ok {
		return m.HeadSHA(ctx, wtPath), nil
	}
	clean, err := m.IsClean(ctx, wtPath)
	if err != nil {
		return "", err
	}
	if clean {
		if sha := m.CommitSHA(ctx, wtPath); sha != "" {
			return sha, nil
		}
		_, err := m.withoutCommit(ctx, wtPath)
		return "", err
	}
	if sha, handled, err := m.commitWithoutEvidence(ctx, wtPath, fmt.Sprintf("Lana candidate: %s/%s", taskID, nodeID)); handled {
		return sha, err
	}
	// Tracked files, including ones inside cache folders, are normal project
	// files, so they are staged without the directory excludes.
	if _, err := m.gitCmd(ctx, wtPath, "add", "--sparse", "-u"); err != nil {
		return "", fmt.Errorf("snapshot git add: %w", err)
	}
	if _, err := m.gitCmd(ctx, wtPath, append([]string{"add", "--sparse", "-A"}, codingToolArtifactPathspec()...)...); err != nil {
		return "", fmt.Errorf("snapshot git add: %w", err)
	}
	msg := fmt.Sprintf("Lana candidate: %s/%s", taskID, nodeID)
	if _, err := m.gitCmd(ctx, wtPath, "-c", "commit.gpgsign=false", "commit", "--no-verify", "-m", msg); err != nil {
		return "", fmt.Errorf("snapshot git commit: %w", err)
	}
	sha := m.CommitSHA(ctx, wtPath)
	if sha == "" {
		return "", errors.New("snapshot: git cannot read the new commit")
	}
	return sha, nil
}

// CountUncommittedFiles returns the number of uncommitted/untracked files in a
// Git workspace without modifying or copying any of them (Round 3 Point 7).
func (m *WorkspaceManager) CountUncommittedFiles(ctx context.Context, dir string) int {
	if strings.TrimSpace(dir) == "" {
		return 0
	}
	info, err := m.runner.Resolve(ctx, dir)
	if err != nil {
		return 0
	}
	out, err := m.gitCmd(ctx, info.Worktree, "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return 0
	}
	excluded := map[string]bool{}
	for _, rel := range codingToolArtifactStatusPaths(out) {
		excluded[rel] = true
	}
	count := 0
	for _, rel := range parseGitStatusZ(out) {
		if !excluded[rel] {
			count++
		}
	}
	return count
}

// CaptureDirtyBaseline records a content hash of every currently modified or
// untracked file in dir using NUL-delimited `-z` output so filenames with
// spaces, quotes or non-ASCII characters are handled accurately, and any
// unreadable file returns an error rather than being skipped silently (Round 3 Points 3 & 4).
func (m *WorkspaceManager) CaptureDirtyBaseline(ctx context.Context, dir string) (map[string]string, error) {
	baseline := map[string]string{}
	if dir == "" {
		return baseline, nil
	}
	info, ok, err := m.repo(ctx, dir)
	if err != nil {
		return nil, err
	}
	if !ok {
		return baseline, nil
	}
	out, err := m.gitCmd(ctx, info.Worktree, "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	for _, rel := range parseGitStatusZ(out) {
		h, herr := hashFileState(filepath.Join(info.Worktree, rel))
		if herr != nil {
			return nil, herr
		}
		baseline[rel] = h
	}
	return baseline, nil
}

// CaptureAdoptedSessionCandidate extracts ONLY files created, modified or
// deleted in mainRepoDir since baseline into a fresh task-owned candidate
// worktree & commit, while ALSO capturing files committed directly on HEAD
// since origBaseRef so ChangedFiles and scope enforcement cover both (Round 3 Points 4 & 6).
// Unrelated dirty edits of the owner are never touched or copied.
func (m *WorkspaceManager) CaptureAdoptedSessionCandidate(ctx context.Context, mainRepoDir, taskID, nodeID, origBaseRef string, baseline map[string]string) (WorktreeAllocation, string, []string, error) {
	if mainRepoDir == "" {
		return WorktreeAllocation{}, "", nil, nil
	}
	info, ok, err := m.repo(ctx, mainRepoDir)
	if err != nil {
		return WorktreeAllocation{}, "", nil, err
	}
	if !ok {
		return WorktreeAllocation{}, m.HeadSHA(ctx, mainRepoDir), nil, nil
	}
	headSHA := m.CommitSHA(ctx, info.Worktree)
	effectiveBase := strings.TrimSpace(origBaseRef)
	if effectiveBase == "" {
		effectiveBase = headSHA
	}

	// 1. Collect files committed directly on HEAD by the adopted session since origBaseRef.
	var committedFiles []string
	if effectiveBase != "" && headSHA != "" && effectiveBase != headSHA && !strings.Contains(effectiveBase, "-dirty-") && !strings.HasPrefix(effectiveBase, "nogit-") {
		diffOut, derr := m.gitCmd(ctx, info.Worktree, "diff", "--name-only", "-z", effectiveBase, headSHA)
		if derr != nil {
			return WorktreeAllocation{}, "", nil, fmt.Errorf("diff adopted commits from %s: %w", effectiveBase, derr)
		}
		committedFiles = parseNullSeparated(diffOut)
	}

	// 2. Collect uncommitted edits made since baseline using `-z` (exact raw filenames).
	out, err := m.gitCmd(ctx, info.Worktree, "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return WorktreeAllocation{}, "", nil, err
	}
	var stepFiles []string
	var deletedFiles []string
	toolArtifacts := map[string]bool{}
	for _, rel := range codingToolArtifactStatusPaths(out) {
		toolArtifacts[rel] = true
	}
	for _, rel := range parseGitStatusZ(out) {
		if toolArtifacts[rel] || evidenceExcluded(ctx, filepath.Join(info.Worktree, rel)) {
			continue
		}
		curHash, herr := hashFileState(filepath.Join(info.Worktree, rel))
		if herr != nil {
			return WorktreeAllocation{}, "", nil, herr
		}
		if prevHash, existed := baseline[rel]; existed && prevHash == curHash {
			// Unrelated pre-existing owner edit — DO NOT touch or include!
			continue
		}
		if curHash == "DELETED" {
			deletedFiles = append(deletedFiles, rel)
		} else {
			stepFiles = append(stepFiles, rel)
		}
	}

	// Combine committed + uncommitted + deleted files without duplicates.
	seen := map[string]bool{}
	var allChanged []string
	for _, list := range [][]string{committedFiles, stepFiles, deletedFiles} {
		for _, f := range list {
			if f != "" && !seen[f] {
				seen[f] = true
				allChanged = append(allChanged, f)
			}
		}
	}

	if len(stepFiles) == 0 && len(deletedFiles) == 0 {
		// No new uncommitted edits (either nothing changed or adopted session committed on HEAD).
		return WorktreeAllocation{
			WorkspacePath: info.Worktree,
			WorktreePath:  info.Worktree,
			IsGit:         true,
			BaseRef:       effectiveBase,
		}, headSHA, allChanged, nil
	}

	alloc, err := m.PrepareWorkspaceWithInputs(ctx, info.Worktree, taskID, nodeID+"-adopted", true, nil)
	if err != nil {
		return WorktreeAllocation{}, "", nil, err
	}
	// Preserve original base so downstream diff/scope checks cover BOTH committed
	// HEAD changes and uncommitted edits captured here!
	alloc.BaseRef = effectiveBase

	root, err := os.OpenRoot(alloc.WorktreePath)
	if err != nil {
		return WorktreeAllocation{}, "", nil, err
	}
	defer func() { _ = root.Close() }()
	for _, rel := range deletedFiles {
		if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
			return WorktreeAllocation{}, "", nil, err
		}
	}
	for _, rel := range stepFiles {
		src := filepath.Join(info.Worktree, rel)
		st, err := os.Lstat(src)
		if err != nil {
			return WorktreeAllocation{}, "", nil, err
		}
		if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
			return WorktreeAllocation{}, "", nil, err
		}
		// Unlink the checked-out entry so replacing a link never writes its target.
		if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
			return WorktreeAllocation{}, "", nil, err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(src)
			if err != nil {
				return WorktreeAllocation{}, "", nil, err
			}
			if err := root.Symlink(target, rel); err != nil {
				return WorktreeAllocation{}, "", nil, err
			}
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return WorktreeAllocation{}, "", nil, err
		}
		if err := root.WriteFile(rel, data, st.Mode().Perm()); err != nil {
			return WorktreeAllocation{}, "", nil, err
		}
	}
	sha, err := m.SnapshotTaskWorktree(ctx, alloc.WorktreePath, taskID, nodeID)
	if err != nil {
		return WorktreeAllocation{}, "", nil, err
	}
	return alloc, sha, allChanged, nil
}

// codingToolArtifactDirs lists directories that coding CLI tools write into a
// worktree on their own when a session ends. The list must stay short and hold
// only directories a tool is known to write; files under them are never
// modified, only ignored while untracked (`??`).
var codingToolArtifactDirs = []string{".commandcode/taste/"}

// cacheDirs lists dependency and tool cache directories. Untracked files below
// one of them, at any depth, are never part of a step's work; a tracked file
// inside one still counts as a normal project file.
var cacheDirs = []string{
	".npm-cache",
	".npm",
	".pnpm-store",
	"node_modules",
	".gocache",
	".gomodcache",
	".nix-cache",
	"__pycache__",
	".pytest_cache",
	".mypy_cache",
	".ruff_cache",
}

func isCodingToolArtifact(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	for _, dir := range codingToolArtifactDirs {
		if strings.HasPrefix(rel, filepath.ToSlash(dir)) {
			return true
		}
	}
	for _, part := range strings.Split(rel, "/") {
		if slices.Contains(cacheDirs, part) {
			return true
		}
	}
	return false
}

// codingToolArtifactStatusPaths returns the relative paths of untracked (`??`)
// coding-tool artifact files from a `git status --porcelain -z -uall` output.
func codingToolArtifactStatusPaths(out []byte) []string {
	var paths []string
	for _, rel := range parseUntrackedGitStatusZ(out) {
		if isCodingToolArtifact(rel) {
			paths = append(paths, rel)
		}
	}
	return paths
}

// stripCodingToolArtifactStatusZ removes untracked coding-tool artifact records
// from `git status --porcelain -z -uall` output while keeping every other
// record, including rename/copy source paths, intact.
func stripCodingToolArtifactStatusZ(out []byte) []byte {
	parts := bytes.Split(out, []byte{0})
	kept := make([][]byte, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		hasSecond := false
		var second []byte
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(parts) {
				i++
				second = parts[i]
				hasSecond = true
			}
		}
		if x == '?' && y == '?' && isCodingToolArtifact(string(rec[3:])) {
			continue
		}
		kept = append(kept, rec)
		if hasSecond {
			kept = append(kept, second)
		}
	}
	var b bytes.Buffer
	for _, rec := range kept {
		b.Write(rec)
		b.WriteByte(0)
	}
	return b.Bytes()
}

// codingToolArtifactExcludes returns Git pathspecs that leave coding-tool
// artifact and cache directories out of a worktree-wide add. The directory
// globs keep the argument list short even when a cache holds thousands of files.
func codingToolArtifactExcludes() []string {
	excludes := make([]string, 0, len(cacheDirs)+1)
	excludes = append(excludes, ":(exclude,glob)**/.commandcode/taste/**")
	for _, dir := range cacheDirs {
		excludes = append(excludes, ":(exclude,glob)**/"+dir+"/**")
	}
	return excludes
}

// codingToolArtifactPathspec returns a worktree-wide Git pathspec covering the
// worktree while staying out of coding-tool artifact and cache directories.
func codingToolArtifactPathspec() []string {
	return append([]string{"--", "."}, codingToolArtifactExcludes()...)
}

// parseGitStatusZ parses `git status --porcelain -z` output without quoting or
// octal escaping, properly advancing past the second NUL-delimited path on
// rename/copy records (`XY NEWPATH\0OLDPATH\0`).
func parseGitStatusZ(out []byte) []string {
	parts := bytes.Split(out, []byte{0})
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		add(string(rec[3:]))
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(parts) {
				i++
				add(string(parts[i]))
			}
		}
	}
	return paths
}

func parseNullSeparated(out []byte) []string {
	parts := bytes.Split(out, []byte{0})
	var files []string
	seen := map[string]bool{}
	for _, p := range parts {
		s := string(p)
		if s != "" && !seen[s] {
			seen[s] = true
			files = append(files, s)
		}
	}
	return files
}

// UnifiedDiff returns a bounded, redacted git diff for dir relative to baseRef
// so independent reviewers see the exact candidate changes (Round 2 Item C).
func (m *WorkspaceManager) UnifiedDiff(ctx context.Context, dir, baseRef string, maxBytes int) string {
	if dir == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 12000
	}
	if _, ok, _ := m.repo(ctx, dir); !ok {
		return ""
	}
	var out []byte
	var err error
	if baseRef != "" && !strings.Contains(baseRef, "-dirty-") && !strings.HasPrefix(baseRef, "nogit-") {
		out, err = m.gitCmd(ctx, dir, append([]string{"diff", "--stat", "--patch", baseRef}, evidencePathspec(ctx, dir)...)...)
	} else {
		out, err = m.gitCmd(ctx, dir, append([]string{"diff", "--stat", "--patch", "HEAD"}, evidencePathspec(ctx, dir)...)...)
	}
	if err != nil {
		return ""
	}
	text := RedactSensitive(strings.TrimSpace(string(out)))
	if len(text) > maxBytes {
		text = text[:maxBytes] + "\n... (diff truncated)"
	}
	return text
}

func hashFileState(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "DELETED", nil
		}
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// HeadSHA returns the current HEAD commit SHA or a deterministic workspace
// fingerprint for non-Git directories.
func (m *WorkspaceManager) HeadSHA(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	out, err := m.gitCmd(ctx, dir, "rev-parse", "HEAD")
	if err == nil {
		sha := strings.TrimSpace(string(out))
		toolOut, toolErr := m.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall")
		if toolErr == nil && len(codingToolArtifactStatusPaths(toolOut)) > 0 {
			filtered := stripCodingToolArtifactStatusZ(toolOut)
			if len(bytes.TrimSpace(filtered)) == 0 {
				return sha
			}
			h := sha256.New()
			h.Write([]byte(sha))
			h.Write(filtered)
			// Also include actual diff bytes for content sensitivity.
			patch, _ := m.gitCmd(ctx, dir, "diff", "HEAD")
			h.Write(patch)
			return sha[:min(12, len(sha))] + "-dirty-" + hex.EncodeToString(h.Sum(nil))[:12]
		}
		// Include dirty tree hash so candidate ref changes whenever files change!
		diffOut, _ := m.gitCmd(ctx, dir, "status", "--porcelain")
		if len(bytes.TrimSpace(diffOut)) == 0 {
			return sha
		}
		h := sha256.New()
		h.Write([]byte(sha))
		h.Write(diffOut)
		// Also include actual diff bytes for content sensitivity.
		patch, _ := m.gitCmd(ctx, dir, "diff", "HEAD")
		h.Write(patch)
		return sha[:min(12, len(sha))] + "-dirty-" + hex.EncodeToString(h.Sum(nil))[:12]
	}
	// Non-Git directory: hash filenames + mtimes/sizes.
	h := sha256.New()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if isCodingToolArtifact(filepath.ToSlash(rel)) {
			return nil
		}
		info, ierr := d.Info()
		if ierr == nil {
			_, _ = fmt.Fprintf(h, "%s:%d:%d\n", rel, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return "nogit-" + hex.EncodeToString(h.Sum(nil))[:16]
}

// ChangedFiles returns the list of modified/untracked/committed files relative
// to baseRef (or HEAD) in dir using NUL-delimited `-z` output so special
// characters, spaces, quotes and non-ASCII filenames are preserved accurately.
func (m *WorkspaceManager) ChangedFiles(ctx context.Context, dir, baseRef string) ([]string, error) {
	if dir == "" {
		return nil, nil
	}
	if _, ok, err := m.repo(ctx, dir); err != nil || !ok {
		return nil, err
	}
	seen := map[string]bool{}
	var files []string
	add := func(list []string) {
		for _, f := range list {
			if f == "" || seen[f] || evidenceExcluded(ctx, filepath.Join(dir, f)) {
				continue
			}
			seen[f] = true
			files = append(files, f)
		}
	}
	if baseRef != "" && !strings.Contains(baseRef, "-dirty-") && !strings.HasPrefix(baseRef, "nogit-") {
		if out, err := m.gitCmd(ctx, dir, "diff", "--name-only", "-z", baseRef); err == nil {
			add(parseNullSeparated(out))
		}
	}
	if out, err := m.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall"); err == nil {
		excluded := map[string]bool{}
		for _, rel := range codingToolArtifactStatusPaths(out) {
			excluded[rel] = true
		}
		var statusFiles []string
		for _, rel := range parseGitStatusZ(out) {
			if !excluded[rel] {
				statusFiles = append(statusFiles, rel)
			}
		}
		add(statusFiles)
	}
	return files, nil
}

// DiffStat returns total added and deleted lines across tracked changes since
// baseRef plus untracked text files. Returns ok=false for non-Git workspaces.
func (m *WorkspaceManager) DiffStat(ctx context.Context, dir, baseRef string) (added, deleted int, ok bool) {
	if dir == "" {
		return 0, 0, false
	}
	if _, ok, _ := m.repo(ctx, dir); !ok {
		return 0, 0, false
	}
	if baseRef != "" && !strings.Contains(baseRef, "-dirty-") && !strings.HasPrefix(baseRef, "nogit-") {
		if out, err := m.gitCmd(ctx, dir, "diff", "--numstat", "-z", baseRef); err == nil {
			a, d := parseNumstatZ(ctx, dir, out)
			added += a
			deleted += d
			ok = true
		}
	}
	if out, err := m.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall"); err == nil {
		ok = true
		for _, f := range parseUntrackedGitStatusZ(out) {
			if f == "" || isCodingToolArtifact(f) || evidenceExcluded(ctx, filepath.Join(dir, f)) {
				continue
			}
			added += countFileLines(filepath.Join(dir, f))
		}
	}
	return added, deleted, ok
}

func parseNumstatZ(ctx context.Context, dir string, out []byte) (added, deleted int) {
	parts := bytes.Split(out, []byte{0})
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) == 0 {
			continue
		}
		tab1 := bytes.IndexByte(rec, '\t')
		if tab1 < 0 {
			continue
		}
		rest := rec[tab1+1:]
		tab2 := bytes.IndexByte(rest, '\t')
		if tab2 < 0 {
			continue
		}
		addRaw := string(rec[:tab1])
		delRaw := string(rest[:tab2])
		path := string(rest[tab2+1:])
		if path == "" && i+2 < len(parts) {
			// Rename record: "\0old\0new"
			path = string(parts[i+2])
			i += 2
		}
		if path != "" && evidenceExcluded(ctx, filepath.Join(dir, path)) {
			continue
		}
		if a, err := strconv.Atoi(addRaw); err == nil {
			added += a
		}
		if d, err := strconv.Atoi(delRaw); err == nil {
			deleted += d
		}
	}
	return added, deleted
}

func parseUntrackedGitStatusZ(out []byte) []string {
	parts := bytes.Split(out, []byte{0})
	var paths []string
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		x, y := rec[0], rec[1]
		if x == '?' && y == '?' {
			paths = append(paths, string(rec[3:]))
		}
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
	return paths
}

func countFileLines(path string) int {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > 2<<20 {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// InspectScope verifies that changed files stay within allowed scope paths
// (REQ-OR-12, AC-OR-08). Empty scopePaths permits any file inside workspace.
func InspectScope(changedFiles, scopePaths []string) (outOfScope []string) {
	if len(scopePaths) == 0 {
		return nil
	}
	for _, f := range changedFiles {
		f = filepath.ToSlash(strings.TrimPrefix(filepath.Clean(f), "./"))
		ok := false
		for _, allowed := range scopePaths {
			allowed = filepath.ToSlash(strings.TrimPrefix(filepath.Clean(allowed), "./"))
			allowed = strings.TrimSuffix(allowed, "/")
			if allowed == "." || allowed == "*" || f == allowed || strings.HasPrefix(f, allowed+"/") {
				ok = true
				break
			}
		}
		if !ok {
			outOfScope = append(outOfScope, f)
		}
	}
	return outOfScope
}

// CheckExecutionResult holds the outcome of running an independent verification command.
type CheckExecutionResult struct {
	evidenceOutput string
	Passed         bool
	ExitCode       int
	TimedOut       bool
	Output         string
}

// RunVerificationCommand runs a real verification command (tests/build/lint) in
// dir with a timeout and redacted output capture (REQ-OR-12, REQ-OR-14).
func (m *WorkspaceManager) RunVerificationCommand(ctx context.Context, dir, command string, timeout time.Duration) CheckExecutionResult {
	if strings.TrimSpace(command) == "" {
		return CheckExecutionResult{Passed: true}
	}
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	if dir != "" {
		cmd.Dir = dir
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := runWithTree(cmd, time.Second)
	text := RedactSensitive(strings.TrimSpace(out.String()))
	fullOutput := text
	if len(text) > 4000 {
		text = text[:4000] + "\n... (truncated)"
	}
	if err != nil {
		code := -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		return CheckExecutionResult{ExitCode: code, TimedOut: timedOut, Output: text, evidenceOutput: fullOutput}
	}
	return CheckExecutionResult{Passed: true, ExitCode: 0, Output: text, evidenceOutput: fullOutput}
}

// IsClean reports whether a Git worktree has zero uncommitted/untracked files,
// ignoring untracked coding-tool artifact files.
func (m *WorkspaceManager) IsClean(ctx context.Context, dir string) (bool, error) {
	out, err := m.gitCmd(ctx, dir, "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return false, err
	}
	return len(stripCodingToolArtifactStatusZ(out)) == 0, nil
}

// CommitChanges creates a direct commit in dir when authorized by GitPolicy
// (REQ-OR-15, AC-OR-09). Never pushes or creates a PR unless explicitly enabled.
func (m *WorkspaceManager) CommitChanges(ctx context.Context, dir, message string) (string, error) {
	if sha, handled, err := m.commitWithoutEvidence(ctx, dir, message); handled {
		return sha, err
	}
	if _, err := m.gitCmd(ctx, dir, "add", "--sparse", "-u"); err != nil {
		return "", fmt.Errorf("git add: %w", err)
	}
	if _, err := m.gitCmd(ctx, dir, append([]string{"add", "--sparse", "-A"}, codingToolArtifactPathspec()...)...); err != nil {
		return "", fmt.Errorf("git add: %w", err)
	}
	clean, err := m.IsClean(ctx, dir)
	if err != nil {
		return "", err
	}
	if clean {
		return m.HeadSHA(ctx, dir), nil
	}
	if _, err := m.gitCmd(ctx, dir, "commit", "-m", message); err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	return m.HeadSHA(ctx, dir), nil
}

// IntegrateWorktree merges a task-owned branch into targetDir while preserving
// existing owner edits (refuses integration if targetDir has conflicting dirty
// edits) and optionally tests the combined result first (REQ-OR-15, AC-OR-09).
func (m *WorkspaceManager) IntegrateWorktree(ctx context.Context, targetDir, branch string, verifyCommands ...string) (string, error) {
	if targetDir == "" || branch == "" {
		return "", fmt.Errorf("%w: targetDir and branch are required", ErrInvalidInput)
	}
	clean, err := m.IsClean(ctx, targetDir)
	if err != nil {
		return "", err
	}
	if !clean {
		return "", codedErr(ErrControlConflict, "owner_edits_present", "target workspace has uncommitted owner edits; preserving edits and refusing automatic integration", nil)
	}
	if _, err := m.gitCmd(ctx, targetDir, "merge", "--no-ff", "--no-commit", branch); err != nil {
		_, _ = m.gitCmd(ctx, targetDir, "merge", "--abort")
		return "", codedErr(ErrControlConflict, "integration_conflict", fmt.Sprintf("merging branch %s failed: %v", branch, err), nil)
	}
	for _, verifyCmd := range verifyCommands {
		if strings.TrimSpace(verifyCmd) == "" {
			continue
		}
		res := m.RunVerificationCommand(ctx, targetDir, verifyCmd, 2*time.Minute)
		if !res.Passed {
			_, _ = m.gitCmd(ctx, targetDir, "merge", "--abort")
			return "", codedErr(ErrGatePending, "integration_verification_failed", "combined candidate failed verification: "+res.Output, nil)
		}
	}
	if _, err := m.gitCmd(ctx, targetDir, "commit", "-m", "Integrate verified Lana task branch "+branch); err != nil {
		return "", err
	}
	return m.HeadSHA(ctx, targetDir), nil
}

// CleanupWorktree removes a task-owned worktree ONLY if it is confirmed
// integrated and completely clean (REQ-OR-15, AC-OR-09).
func (m *WorkspaceManager) CleanupWorktree(ctx context.Context, mainRepoDir, wtPath string, taskOwned, integrated bool) error {
	if !taskOwned {
		return codedErr(ErrForbidden, "not_task_owned", "refusing to clean up worktree that is not task-owned", nil)
	}
	if !integrated {
		return codedErr(ErrControlConflict, "not_integrated", "refusing to clean up worktree before confirmed integration", nil)
	}
	clean, err := m.IsClean(ctx, wtPath)
	if err != nil {
		return err
	}
	if !clean {
		return codedErr(ErrControlConflict, "dirty_worktree", "refusing to clean up dirty worktree; uncommitted changes preserved", nil)
	}
	if err := m.removeCodingToolArtifacts(ctx, wtPath); err != nil {
		return err
	}
	if _, err := m.gitCmd(ctx, mainRepoDir, "worktree", "remove", wtPath); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	return nil
}

// removeCodingToolArtifacts deletes the untracked coding-tool artifact files in
// a worktree that passed the clean check, then removes empty parent directories
// upward until the worktree root or a non-empty directory.
func (m *WorkspaceManager) removeCodingToolArtifacts(ctx context.Context, wtPath string) error {
	out, err := m.gitCmd(ctx, wtPath, "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return err
	}
	paths := codingToolArtifactStatusPaths(out)
	if len(paths) == 0 {
		return nil
	}
	root, err := os.OpenRoot(wtPath)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, rel := range paths {
		rel = filepath.FromSlash(rel)
		if !isCodingToolArtifact(rel) || !filepath.IsLocal(rel) {
			continue
		}
		if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
			return err
		}
		for dir := filepath.Dir(rel); dir != "." && filepath.IsLocal(dir); dir = filepath.Dir(dir) {
			if err := root.Remove(dir); err != nil {
				break
			}
		}
	}
	return nil
}

// removeNewCacheArtifacts takes cache files that the candidate added since
// baseRef out of the candidate commit, keeping the files on disk. Tracked
// cache files that already existed in baseRef stay as they are. The commit is
// built in a temporary index from HEAD plus the real worktree changes, so
// uncommitted work is kept while cache files cannot come back. HEAD and the
// real index stay unchanged when any step fails. It returns the new commit SHA
// and the recomputed changed files, or an empty SHA when there was nothing to
// remove.
func (m *WorkspaceManager) removeNewCacheArtifacts(ctx context.Context, dir, baseRef, taskID, nodeID string) (string, []string, error) {
	if dir == "" || baseRef == "" || strings.Contains(baseRef, "-dirty-") || strings.HasPrefix(baseRef, "nogit-") {
		return "", nil, nil
	}
	out, err := m.gitCmd(ctx, dir, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", baseRef)
	if err != nil {
		return "", nil, err
	}
	var paths []string
	for _, rel := range parseNullSeparated(out) {
		if isCodingToolArtifact(rel) {
			paths = append(paths, rel)
		}
	}
	if len(paths) == 0 {
		return "", nil, nil
	}
	const chunk = 500
	old, err := m.gitCmd(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", nil, err
	}
	oldSHA := strings.TrimSpace(string(old))
	oldTree, err := m.gitCmd(ctx, dir, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", nil, err
	}
	oldTreeSHA := strings.TrimSpace(string(oldTree))
	tmpDir, err := os.MkdirTemp("", "lana-index-")
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmpDir, "index")}
	if _, err := m.gitRun(ctx, dir, nil, env, "read-tree", "HEAD"); err != nil {
		return "", nil, err
	}
	// Stage the real worktree changes into the temporary index so uncommitted
	// work stays in the commit, leaving evidence and cache files out.
	evSpec := evidencePathspec(ctx, dir)
	if _, err := m.gitRun(ctx, dir, nil, env, append([]string{"add", "--sparse", "-u"}, evSpec...)...); err != nil {
		return "", nil, err
	}
	addSpec := append([]string{}, evSpec...)
	if len(addSpec) == 0 {
		addSpec = []string{"--", "."}
	}
	addSpec = append(addSpec, codingToolArtifactExcludes()...)
	if _, err := m.gitRun(ctx, dir, nil, env, append([]string{"add", "--sparse", "-A"}, addSpec...)...); err != nil {
		return "", nil, err
	}
	for start := 0; start < len(paths); start += chunk {
		args := append([]string{"--literal-pathspecs", "update-index", "--force-remove", "--"}, paths[start:min(start+chunk, len(paths))]...)
		if _, err := m.gitRun(ctx, dir, nil, env, args...); err != nil {
			return "", nil, err
		}
	}
	treeOut, err := m.gitRun(ctx, dir, nil, env, "write-tree")
	if err != nil {
		return "", nil, err
	}
	newTreeSHA := strings.TrimSpace(string(treeOut))
	if newTreeSHA == oldTreeSHA {
		return "", nil, nil
	}
	msg := fmt.Sprintf("Lana candidate: %s/%s", taskID, nodeID)
	shaOut, err := m.gitRun(ctx, dir, nil, env, "-c", "commit.gpgsign=false", "commit-tree", newTreeSHA, "-p", oldSHA, "-m", msg)
	if err != nil {
		return "", nil, err
	}
	sha := strings.TrimSpace(string(shaOut))

	// Snapshot the real index so a failure while changing it leaves the index
	// exactly as it was.
	indexOut, err := m.gitCmd(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", nil, err
	}
	realIndex := strings.TrimSpace(string(indexOut))
	indexBackup := filepath.Join(tmpDir, "real-index")
	indexExisted := true
	if err := copyFile(realIndex, indexBackup); err != nil {
		if !os.IsNotExist(err) {
			return "", nil, err
		}
		indexExisted = false
	}
	restoreIndex := func() {
		if indexExisted {
			_ = copyFile(indexBackup, realIndex)
			return
		}
		_ = os.Remove(realIndex)
	}
	for start := 0; start < len(paths); start += chunk {
		args := append([]string{"--literal-pathspecs", "rm", "-r", "--cached", "--ignore-unmatch", "--"}, paths[start:min(start+chunk, len(paths))]...)
		if _, err := m.gitCmd(ctx, dir, args...); err != nil {
			restoreIndex()
			return "", nil, err
		}
	}
	if _, err := m.gitCmd(ctx, dir, "update-ref", "HEAD", sha, oldSHA); err != nil {
		restoreIndex()
		return "", nil, err
	}
	changed, err := m.ChangedFiles(ctx, dir, baseRef)
	if err != nil {
		_, _ = m.gitCmd(ctx, dir, "update-ref", "HEAD", oldSHA, sha)
		restoreIndex()
		return "", nil, err
	}
	return sha, changed, nil
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}

func (m *WorkspaceManager) gitCmd(ctx context.Context, dir string, args ...string) (out []byte, err error) {
	for try := range 3 {
		if out, err = m.gitRun(ctx, dir, nil, nil, args...); err == nil || !gitReads[args[0]] || !gitBusy(err) || try == 2 {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(time.Duration(try+1) * 100 * time.Millisecond):
		}
	}
	return out, err
}

// gitReads are the commands that change nothing, so they can run again.
var gitReads = map[string]bool{"rev-parse": true, "status": true, "diff": true, "ls-files": true, "cat-file": true, "show": true, "log": true, "merge-base": true, "rev-list": true, "diff-tree": true, "ls-tree": true}

var gitAnswers = regexp.MustCompile(`(?i)unknown revision|invalid object name|single revision|bad revision|ambiguous argument|not a git repository|not a valid object|bad object|does not exist|exists on disk|no such ref|outside repository|cannot change to|does not have any commits|usage:`)

// gitBusy tells a failure of the moment, such as a computer without a free
// process, from an answer of Git about the repository.
func gitBusy(err error) bool {
	var ge *gitError
	return errors.As(err, &ge) && (ge.code < 0 || ge.code >= 128) && !gitAnswers.MatchString(ge.text) && !gitUnusable.MatchString(ge.text)
}

func (m *WorkspaceManager) gitRun(ctx context.Context, dir string, stdin []byte, extraEnv []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	env := append(append(os.Environ(), "LC_ALL=C"), extraEnv...) // gitAnswers reads the English messages.
	hasEnv := func(key string) bool {
		prefix := key + "="
		for _, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				return true
			}
		}
		return false
	}
	for _, kv := range [][2]string{
		{"GIT_AUTHOR_NAME", "Lana"},
		{"GIT_AUTHOR_EMAIL", "lana@local"},
		{"GIT_COMMITTER_NAME", "Lana"},
		{"GIT_COMMITTER_EMAIL", "lana@local"},
	} {
		if !hasEnv(kv[0]) {
			env = append(env, kv[0]+"="+kv[1])
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		return nil, &gitError{text: fmt.Sprintf("git %s: %s", strings.Join(args, " "), msg), code: code, stdout: stdout.Bytes()}
	}
	return stdout.Bytes(), nil
}

// gitError is a failed git command. Some commands use the exit code and the
// output as their answer.
type gitError struct {
	text   string
	code   int
	stdout []byte
}

func (e *gitError) Error() string { return e.text }

func sanitizeBranchToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "task"
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

// The value ends where a quote does, so that JSON around it stays readable.
var (
	secretValue = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[opsur]_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{20,}|xox[a-z]-[A-Za-z0-9-]{8,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,})`)
	secretField = regexp.MustCompile(`(?i)((?:api_?key|secret|token|password)=\\?["']?|authorization:\s*(?:basic|bearer|lana-peer)\s+)[^\s"'\\,;&]+`)
)

// RedactSensitive replaces credentials in diagnostics and logs (REQ-OR-14,
// REQ-OR-20, REQ-OR-34). Only the credential goes: a plan or a review is one
// long line, and must survive a word such as "task-list".
func RedactSensitive(text string) string {
	return secretValue.ReplaceAllString(secretField.ReplaceAllString(text, "${1}[REDACTED]"), "[REDACTED]")
}
