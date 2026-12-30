package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func initToolArtifactRepo(t *testing.T) string {
	t.Helper()
	if out, err := exec.Command("git", "--version").CombinedOutput(); err != nil {
		t.Skipf("git binary unavailable: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	run("config", "commit.gpgsign", "false")
	writeToolArtifactFile(t, filepath.Join(dir, "README.md"), "hello\n")
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func runToolArtifactGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func writeToolArtifactFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func showToolArtifactCommitFiles(t *testing.T, dir, sha string) []string {
	t.Helper()
	out := runToolArtifactGit(t, dir, "show", "--name-only", "--format=", sha)
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files
}

func TestGitToolArtifactsAreNotOutOfScopeEdits(t *testing.T) {
	const toolRel = ".commandcode/taste/taste.md"

	t.Run("WorkerAndToolFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "line one\nline two\nline three\n")
		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
		writeToolArtifactFile(t, toolPath, "x\nx\nx\nx\n")

		changed, err := wm.ChangedFiles(ctx, repo, base)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(changed, []string{"src/new.txt"}) {
			t.Fatalf("ChangedFiles = %v, want [src/new.txt]", changed)
		}
		added, deleted, ok := wm.DiffStat(ctx, repo, base)
		if !ok {
			t.Fatal("DiffStat ok = false")
		}
		if added != 3 || deleted != 0 {
			t.Fatalf("DiffStat = +%d -%d, want +3 -0", added, deleted)
		}
		if out := InspectScope(changed, []string{"src"}); len(out) != 0 {
			t.Fatalf("InspectScope = %v, want none", out)
		}
		sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "node")
		if err != nil {
			t.Fatalf("SnapshotTaskWorktree: %v", err)
		}
		if sha == "" || sha == base {
			t.Fatalf("SnapshotTaskWorktree sha=%q base=%q, want new commit", sha, base)
		}
		committed := showToolArtifactCommitFiles(t, repo, sha)
		if slices.Contains(committed, toolRel) {
			t.Fatalf("snapshot committed tool file: %v", committed)
		}
		if !slices.Contains(committed, "src/new.txt") {
			t.Fatalf("snapshot missing src/new.txt: %v", committed)
		}
		data, err := os.ReadFile(toolPath)
		if err != nil || string(data) != "x\nx\nx\nx\n" {
			t.Fatalf("tool file must remain unchanged on disk: data=%q err=%v", string(data), err)
		}
	})

	t.Run("EvidencePath", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "worker\n")
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(toolRel)), "x\nx\n")
		const evidenceRel = "evidence/report.txt"
		evidencePath := filepath.Join(repo, filepath.FromSlash(evidenceRel))
		writeToolArtifactFile(t, evidencePath, "evidence\n")
		resolvedEvidence, err := filepath.EvalSymlinks(evidencePath)
		if err != nil {
			t.Fatal(err)
		}
		evCtx := context.WithValue(ctx, evidencePathsKey{}, map[string]bool{resolvedEvidence: true})

		sha, err := wm.SnapshotTaskWorktree(evCtx, repo, "task", "node")
		if err != nil {
			t.Fatalf("SnapshotTaskWorktree: %v", err)
		}
		if sha == "" || sha == base {
			t.Fatalf("SnapshotTaskWorktree sha=%q base=%q, want new commit", sha, base)
		}
		committed := showToolArtifactCommitFiles(t, repo, sha)
		if slices.Contains(committed, toolRel) {
			t.Fatalf("snapshot committed tool file: %v", committed)
		}
		if slices.Contains(committed, evidenceRel) {
			t.Fatalf("snapshot committed evidence file: %v", committed)
		}
		if !slices.Contains(committed, "src/new.txt") {
			t.Fatalf("snapshot missing src/new.txt: %v", committed)
		}
		again, err := wm.SnapshotTaskWorktree(evCtx, repo, "task", "node")
		if err != nil {
			t.Fatalf("second SnapshotTaskWorktree: %v", err)
		}
		if again != sha {
			t.Fatalf("second SnapshotTaskWorktree = %q, want %q (no empty commit)", again, sha)
		}
	})

	t.Run("OnlyToolFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
		writeToolArtifactFile(t, toolPath, "x\nx\n")

		sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "node")
		if err != nil {
			t.Fatalf("SnapshotTaskWorktree: %v", err)
		}
		if sha != base {
			t.Fatalf("SnapshotTaskWorktree = %q, want base HEAD %q", sha, base)
		}
		clean, err := wm.IsClean(ctx, repo)
		if err != nil || !clean {
			t.Fatalf("IsClean = %v, %v; want true, nil", clean, err)
		}
		if n := wm.CountUncommittedFiles(ctx, repo); n != 0 {
			t.Fatalf("CountUncommittedFiles = %d, want 0", n)
		}
		data, err := os.ReadFile(toolPath)
		if err != nil || string(data) != "x\nx\n" {
			t.Fatalf("tool file must remain on disk: data=%q err=%v", string(data), err)
		}
	})

	t.Run("TrackedToolFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)

		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
		writeToolArtifactFile(t, toolPath, "old\n")
		runToolArtifactGit(t, repo, "add", toolRel)
		runToolArtifactGit(t, repo, "commit", "-m", "track tool file")
		base := wm.CommitSHA(ctx, repo)
		writeToolArtifactFile(t, toolPath, "new1\nnew2\nnew3\n")

		changed, err := wm.ChangedFiles(ctx, repo, base)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(changed, toolRel) {
			t.Fatalf("ChangedFiles = %v, want tracked %s", changed, toolRel)
		}
		added, deleted, ok := wm.DiffStat(ctx, repo, base)
		if !ok {
			t.Fatal("DiffStat ok = false")
		}
		if added != 3 || deleted != 1 {
			t.Fatalf("DiffStat = +%d -%d, want +3 -1", added, deleted)
		}
		if out := InspectScope(changed, []string{"src"}); !slices.Contains(out, toolRel) {
			t.Fatalf("InspectScope = %v, want %s", out, toolRel)
		}
		sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "node")
		if err != nil {
			t.Fatalf("SnapshotTaskWorktree: %v", err)
		}
		if sha == "" || sha == base {
			t.Fatalf("SnapshotTaskWorktree sha=%q base=%q, want new commit", sha, base)
		}
		if committed := showToolArtifactCommitFiles(t, repo, sha); !slices.Contains(committed, toolRel) {
			t.Fatalf("snapshot did not commit tracked tool file: %v", committed)
		}
	})

	t.Run("OtherUntrackedUnderCommandCode", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		const otherRel = ".commandcode/other.txt"
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(otherRel)), "other\n")
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(toolRel)), "x\n")

		changed, err := wm.ChangedFiles(ctx, repo, base)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(changed, []string{otherRel}) {
			t.Fatalf("ChangedFiles = %v, want [%s]", changed, otherRel)
		}
		if out := InspectScope(changed, []string{"src"}); !slices.Contains(out, otherRel) {
			t.Fatalf("InspectScope = %v, want %s", out, otherRel)
		}
		sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "node")
		if err != nil {
			t.Fatalf("SnapshotTaskWorktree: %v", err)
		}
		committed := showToolArtifactCommitFiles(t, repo, sha)
		if slices.Contains(committed, toolRel) {
			t.Fatalf("snapshot committed tool file: %v", committed)
		}
		if !slices.Contains(committed, otherRel) {
			t.Fatalf("snapshot missing %s: %v", otherRel, committed)
		}
	})

	t.Run("CommitChanges", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "worker\n")
		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
		writeToolArtifactFile(t, toolPath, "x\n")

		if _, err := wm.CommitChanges(ctx, repo, "commit worker only"); err != nil {
			t.Fatalf("CommitChanges: %v", err)
		}
		head := wm.CommitSHA(ctx, repo)
		if head == base {
			t.Fatal("CommitChanges did not create a commit")
		}
		committed := showToolArtifactCommitFiles(t, repo, head)
		if slices.Contains(committed, toolRel) {
			t.Fatalf("CommitChanges committed tool file: %v", committed)
		}
		if !slices.Contains(committed, "src/new.txt") {
			t.Fatalf("CommitChanges missing src/new.txt: %v", committed)
		}
		if data, err := os.ReadFile(toolPath); err != nil || string(data) != "x\n" {
			t.Fatalf("tool file must remain on disk unchanged: data=%q err=%v", string(data), err)
		}
	})
}

func TestGitToolArtifactsAdoptedSessionCandidate(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)
	baseline, err := wm.CaptureDirtyBaseline(ctx, repo)
	if err != nil {
		t.Fatalf("CaptureDirtyBaseline: %v", err)
	}

	const toolRel = ".commandcode/taste/taste.md"
	writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "worker\n")
	toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
	writeToolArtifactFile(t, toolPath, "x\n")

	alloc, sha, changed, err := wm.CaptureAdoptedSessionCandidate(ctx, repo, "task-adopt", "node-adopt", base, baseline)
	if err != nil {
		t.Fatalf("CaptureAdoptedSessionCandidate: %v", err)
	}
	if sha == "" {
		t.Fatal("CaptureAdoptedSessionCandidate returned empty commit")
	}
	if !slices.Equal(changed, []string{"src/new.txt"}) {
		t.Fatalf("changed = %v, want [src/new.txt]", changed)
	}
	if _, err := os.Stat(filepath.Join(alloc.WorktreePath, filepath.FromSlash(toolRel))); !os.IsNotExist(err) {
		t.Fatalf("candidate worktree contains tool file (stat err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(alloc.WorktreePath, "src", "new.txt")); err != nil {
		t.Fatalf("candidate worktree missing src/new.txt: %v", err)
	}
	committed := showToolArtifactCommitFiles(t, alloc.WorktreePath, sha)
	if slices.Contains(committed, toolRel) {
		t.Fatalf("candidate commit contains tool file: %v", committed)
	}
	if !slices.Contains(committed, "src/new.txt") {
		t.Fatalf("candidate commit missing src/new.txt: %v", committed)
	}
	if _, err := os.Stat(toolPath); err != nil {
		t.Fatalf("owner tool file must remain on disk: %v", err)
	}
}

func gitToolArtifactOutput(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v failed: %v", args, err)
	}
	return out
}

func expectedLegacyDirtyHeadSHA(t *testing.T, dir string) string {
	t.Helper()
	sha := strings.TrimSpace(string(gitToolArtifactOutput(t, dir, "rev-parse", "HEAD")))
	statusOut := gitToolArtifactOutput(t, dir, "status", "--porcelain")
	patchOut := gitToolArtifactOutput(t, dir, "diff", "HEAD")
	h := sha256.New()
	h.Write([]byte(sha))
	h.Write(statusOut)
	h.Write(patchOut)
	return sha[:min(12, len(sha))] + "-dirty-" + hex.EncodeToString(h.Sum(nil))[:12]
}

func TestGitToolArtifactsHeadSHA(t *testing.T) {
	const toolRel = ".commandcode/taste/taste.md"

	t.Run("OnlyToolFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		base := wm.CommitSHA(ctx, repo)

		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(toolRel)), "")
		if got := wm.HeadSHA(ctx, repo); got != base {
			t.Fatalf("HeadSHA = %q, want clean commit %q", got, base)
		}
	})

	t.Run("ToolFileAndModifiedFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))
		readmePath := filepath.Join(repo, "README.md")

		writeToolArtifactFile(t, toolPath, "one\n")
		writeToolArtifactFile(t, readmePath, "changed once\n")
		h1 := wm.HeadSHA(ctx, repo)
		if !strings.Contains(h1, "-dirty-") {
			t.Fatalf("HeadSHA = %q, want dirty ref", h1)
		}

		writeToolArtifactFile(t, readmePath, "changed twice\n")
		h2 := wm.HeadSHA(ctx, repo)
		if h2 == h1 {
			t.Fatalf("HeadSHA did not change after real file edit: %q", h2)
		}

		writeToolArtifactFile(t, toolPath, "two\nthree\n")
		if h3 := wm.HeadSHA(ctx, repo); h3 != h2 {
			t.Fatalf("HeadSHA changed after tool file edit: got %q want %q", h3, h2)
		}
	})

	t.Run("ToolFileAndNewFile", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		toolPath := filepath.Join(repo, filepath.FromSlash(toolRel))

		writeToolArtifactFile(t, toolPath, "one\n")
		writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "worker\n")
		h1 := wm.HeadSHA(ctx, repo)
		if !strings.Contains(h1, "-dirty-") {
			t.Fatalf("HeadSHA = %q, want dirty ref with real new file", h1)
		}
		writeToolArtifactFile(t, toolPath, "changed\n")
		if h2 := wm.HeadSHA(ctx, repo); h2 != h1 {
			t.Fatalf("HeadSHA changed after tool file edit: got %q want %q", h2, h1)
		}
	})

	t.Run("NoToolFileByteForByte", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		writeToolArtifactFile(t, filepath.Join(repo, "src", "new.txt"), "worker\n")
		writeToolArtifactFile(t, filepath.Join(repo, "README.md"), "edited\n")

		want := expectedLegacyDirtyHeadSHA(t, repo)
		if got := wm.HeadSHA(ctx, repo); got != want {
			t.Fatalf("HeadSHA = %q, want legacy value %q", got, want)
		}
	})
}

func TestGitToolArtifactsHeadSHANonGit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	wm := NewWorkspaceManager(nil)
	writeToolArtifactFile(t, filepath.Join(dir, "base.txt"), "base\n")
	base := wm.HeadSHA(ctx, dir)
	if !strings.HasPrefix(base, "nogit-") {
		t.Fatalf("HeadSHA = %q, want nogit- fingerprint", base)
	}

	toolPath := filepath.Join(dir, filepath.FromSlash(".commandcode/taste/taste.md"))
	writeToolArtifactFile(t, toolPath, "")
	if got := wm.HeadSHA(ctx, dir); got != base {
		t.Fatalf("HeadSHA changed after creating tool file: got %q want %q", got, base)
	}
	writeToolArtifactFile(t, toolPath, "different\n")
	if got := wm.HeadSHA(ctx, dir); got != base {
		t.Fatalf("HeadSHA changed after editing tool file: got %q want %q", got, base)
	}
	writeToolArtifactFile(t, filepath.Join(dir, "base.txt"), "changed\n")
	if got := wm.HeadSHA(ctx, dir); got == base {
		t.Fatalf("HeadSHA unchanged after real file edit: %q", got)
	}
}

func TestGitToolArtifactsCleanupWorktree(t *testing.T) {
	const toolRel = ".commandcode/taste/taste.md"

	t.Run("ToolFileOnly", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		wtPath := filepath.Join(t.TempDir(), "lana-tool-wt")
		runToolArtifactGit(t, repo, "worktree", "add", "-b", "lana/tools-test", wtPath, "HEAD")
		listBefore := runToolArtifactGit(t, repo, "worktree", "list")
		if !strings.Contains(listBefore, filepath.Base(wtPath)) {
			t.Fatalf("worktree not registered before cleanup:\n%s", listBefore)
		}
		writeToolArtifactFile(t, filepath.Join(wtPath, filepath.FromSlash(toolRel)), "")

		if err := wm.CleanupWorktree(ctx, repo, wtPath, true, true); err != nil {
			t.Fatalf("CleanupWorktree: %v", err)
		}
		if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
			t.Fatalf("worktree dir still exists (stat err=%v)", err)
		}
		if _, err := os.Stat(filepath.Join(wtPath, ".commandcode")); !os.IsNotExist(err) {
			t.Fatalf(".commandcode still exists (stat err=%v)", err)
		}
		listAfter := runToolArtifactGit(t, repo, "worktree", "list")
		if strings.Contains(listAfter, filepath.Base(wtPath)) {
			t.Fatalf("worktree still registered after cleanup:\n%s", listAfter)
		}
	})

	t.Run("ToolAndRealUntracked", func(t *testing.T) {
		ctx := context.Background()
		repo := initToolArtifactRepo(t)
		wm := NewWorkspaceManager(nil)
		wtPath := filepath.Join(t.TempDir(), "lana-tool-wt-dirty")
		runToolArtifactGit(t, repo, "worktree", "add", "-b", "lana/tools-dirty-test", wtPath, "HEAD")
		toolPath := filepath.Join(wtPath, filepath.FromSlash(toolRel))
		writeToolArtifactFile(t, toolPath, "tool\n")
		realPath := filepath.Join(wtPath, "real.txt")
		writeToolArtifactFile(t, realPath, "real\n")

		err := wm.CleanupWorktree(ctx, repo, wtPath, true, true)
		if !errors.Is(err, ErrControlConflict) {
			t.Fatalf("CleanupWorktree error = %v, want ErrControlConflict", err)
		}
		if data, rerr := os.ReadFile(realPath); rerr != nil || string(data) != "real\n" {
			t.Fatalf("real.txt must remain unchanged: data=%q err=%v", string(data), rerr)
		}
		if data, rerr := os.ReadFile(toolPath); rerr != nil || string(data) != "tool\n" {
			t.Fatalf("tool file must remain unchanged: data=%q err=%v", string(data), rerr)
		}
	})
}

// A worker removes a tool file that an earlier commit holds, and its tool
// writes the file again on exit. The removal still counts.
func TestGitToolArtifactsRemovalOfTrackedFileIsKept(t *testing.T) {
	dir := initToolArtifactRepo(t)
	rel := ".commandcode/taste/taste.md"
	writeToolArtifactFile(t, filepath.Join(dir, rel), "")
	runToolArtifactGit(t, dir, "add", "-A")
	runToolArtifactGit(t, dir, "commit", "-m", "holds a tool file")
	runToolArtifactGit(t, dir, "rm", "-q", rel)
	writeToolArtifactFile(t, filepath.Join(dir, rel), "")

	m := NewWorkspaceManager(nil)
	if clean, err := m.IsClean(t.Context(), dir); err != nil || clean {
		t.Fatalf("IsClean = %v, %v, want a pending removal", clean, err)
	}
	sha, err := m.SnapshotTaskWorktree(t.Context(), dir, "t", "n")
	if err != nil {
		t.Fatal(err)
	}
	if files := runToolArtifactGit(t, dir, "ls-tree", "-r", "--name-only", sha); strings.TrimSpace(files) != "README.md" {
		t.Fatalf("candidate files = %q, want README.md only", files)
	}
	if clean, err := m.IsClean(t.Context(), dir); err != nil || !clean {
		t.Fatalf("IsClean after the snapshot = %v, %v, want clean", clean, err)
	}
}

func TestNpmCacheCheckpoint(t *testing.T) {
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	ctx := t.Context()
	const prefix = "web/ui/.npm-cache/"
	const tracked = prefix + "_logs/tracked.log"
	writeToolArtifactFile(t, filepath.Join(repo, tracked), "old")
	runToolArtifactGit(t, repo, "add", tracked)
	runToolArtifactGit(t, repo, "commit", "-m", "tracked fixture")
	writeToolArtifactFile(t, filepath.Join(repo, tracked), "new")
	cache := []string{prefix + "_cacache/content-v2/a", prefix + "_cacache/index-v5/b", prefix + "_logs/new.log", prefix + "_update-notifier-last-checked"}
	for _, p := range cache {
		writeToolArtifactFile(t, filepath.Join(repo, p), "temporary")
	}
	const source = "web/ui/src/index.ts"
	const stray = prefix + "other.ts"
	for _, p := range []string{source, stray} {
		writeToolArtifactFile(t, filepath.Join(repo, p), "code")
	}
	sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "front")
	if err != nil {
		t.Fatal(err)
	}
	got := showToolArtifactCommitFiles(t, repo, sha)
	slices.Sort(got)
	if !slices.Equal(got, []string{tracked, stray, source}) {
		t.Fatalf("snapshot files: %v", got)
	}
	diag := scopeDiagnostic(append(cache, stray))
	if !strings.Contains(diag, stray) || !strings.Contains(diag, "2 npm cache files") || strings.Contains(diag, "content-v2") {
		t.Fatal(diag)
	}
}
