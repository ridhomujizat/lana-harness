package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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

func TestGitCacheArtifactsNeverBecomeWork(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	const trackedRel = "node_modules/keep/index.js"
	trackedPath := filepath.Join(repo, filepath.FromSlash(trackedRel))
	writeToolArtifactFile(t, trackedPath, "old\n")
	runToolArtifactGit(t, repo, "add", trackedRel)
	runToolArtifactGit(t, repo, "commit", "-m", "track a node_modules file")
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	caches := []string{
		"web/ui/.npm-cache/index.bin",
		"web/ui/.npm-cache/nested/data.bin",
		".npm-cache/root.bin",
		".gocache/pkg/a",
		"apps/api/__pycache__/mod.pyc",
	}
	for _, rel := range caches {
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "cache\n")
	}
	pkgDir := filepath.Join(repo, "node_modules", "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3000; i++ {
		if err := os.WriteFile(filepath.Join(pkgDir, fmt.Sprintf("file%04d.js", i)), []byte("cache\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const notesRel = ".npm-cache-notes.md"
	notesPath := filepath.Join(repo, notesRel)
	writeToolArtifactFile(t, notesPath, "notes\n")
	writeToolArtifactFile(t, trackedPath, "new\n")

	changed, err := wm.ChangedFiles(ctx, repo, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 || !slices.Contains(changed, trackedRel) || !slices.Contains(changed, notesRel) {
		t.Fatalf("ChangedFiles = %v, want [%s %s]", changed, notesRel, trackedRel)
	}
	added, deleted, ok := wm.DiffStat(ctx, repo, base)
	if !ok || added != 2 || deleted != 1 {
		t.Fatalf("DiffStat = +%d -%d ok=%v, want +2 -1 true", added, deleted, ok)
	}
	if n := wm.CountUncommittedFiles(ctx, repo); n != 2 {
		t.Fatalf("CountUncommittedFiles = %d, want 2", n)
	}

	sha, err := wm.SnapshotTaskWorktree(ctx, repo, "task", "node")
	if err != nil {
		t.Fatalf("SnapshotTaskWorktree: %v", err)
	}
	if sha == "" || sha == base {
		t.Fatalf("SnapshotTaskWorktree sha=%q base=%q, want new commit", sha, base)
	}
	committed := showToolArtifactCommitFiles(t, repo, sha)
	if len(committed) != 2 || !slices.Contains(committed, trackedRel) || !slices.Contains(committed, notesRel) {
		t.Fatalf("snapshot committed %d files: %v, want only [%s %s]", len(committed), committed, notesRel, trackedRel)
	}
	if clean, err := wm.IsClean(ctx, repo); err != nil || !clean {
		t.Fatalf("IsClean after snapshot = %v, %v, want true, nil", clean, err)
	}
	for _, rel := range append(caches, filepath.ToSlash(filepath.Join("node_modules", "pkg", "file0000.js"))) {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("cache file %s must stay on disk: %v", rel, err)
		}
	}
}

func TestGitCacheArtifactsCommitChanges(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	const trackedRel = "node_modules/keep/index.js"
	trackedPath := filepath.Join(repo, filepath.FromSlash(trackedRel))
	writeToolArtifactFile(t, trackedPath, "old\n")
	runToolArtifactGit(t, repo, "add", trackedRel)
	runToolArtifactGit(t, repo, "commit", "-m", "track a node_modules file")
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	writeToolArtifactFile(t, trackedPath, "new\n")
	writeToolArtifactFile(t, filepath.Join(repo, "web/ui/.npm-cache/one.bin"), "cache\n")
	writeToolArtifactFile(t, filepath.Join(repo, "node_modules/untracked.js"), "cache\n")

	head, err := wm.CommitChanges(ctx, repo, "commit tracked only")
	if err != nil {
		t.Fatalf("CommitChanges: %v", err)
	}
	if head == base {
		t.Fatal("CommitChanges did not create a commit")
	}
	committed := showToolArtifactCommitFiles(t, repo, head)
	if !slices.Equal(committed, []string{trackedRel}) {
		t.Fatalf("CommitChanges committed %v, want [%s]", committed, trackedRel)
	}
	if _, err := os.Stat(filepath.Join(repo, "web/ui/.npm-cache/one.bin")); err != nil {
		t.Fatalf("cache file must stay on disk: %v", err)
	}
}

func TestGitCacheArtifactsRemovalWithEvidenceExclusions(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	caches := []string{"web/ui/.npm-cache/pkg.bin", "web/ui/.npm-cache/nested/data.bin"}
	for _, rel := range caches {
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "cached bytes\n")
	}
	runToolArtifactGit(t, repo, "add", "web/ui/.npm-cache")
	runToolArtifactGit(t, repo, "commit", "-m", "start commit with npm cache")

	writeToolArtifactFile(t, filepath.Join(repo, "web/ui/src/app.js"), "export const ready = true;\n")
	const evidenceRel = "evidence/shot.png"
	evidencePath := filepath.Join(repo, filepath.FromSlash(evidenceRel))
	writeToolArtifactFile(t, evidencePath, "png bytes\n")
	runToolArtifactGit(t, repo, "add", evidenceRel)
	resolvedEvidence, err := filepath.EvalSymlinks(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	evCtx := context.WithValue(ctx, evidencePathsKey{}, map[string]bool{resolvedEvidence: true})

	if _, err := wm.SnapshotTaskWorktree(evCtx, repo, "task", "node"); err != nil {
		t.Fatalf("first SnapshotTaskWorktree: %v", err)
	}
	sha, changed, err := wm.removeNewCacheArtifacts(evCtx, repo, base, "task", "node")
	if err != nil {
		t.Fatalf("removeNewCacheArtifacts: %v", err)
	}
	if sha == "" {
		t.Fatal("removeNewCacheArtifacts returned empty commit")
	}
	if head := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD")); head != sha {
		t.Fatalf("HEAD = %q, want %q", head, sha)
	}
	tree := runToolArtifactGit(t, repo, "ls-tree", "-r", "--name-only", sha)
	if strings.Contains(tree, ".npm-cache") {
		t.Fatalf("candidate tree still holds cache files:\n%s", tree)
	}
	if strings.Contains(tree, evidenceRel) {
		t.Fatalf("candidate tree holds the evidence image:\n%s", tree)
	}
	if !strings.Contains(tree, "web/ui/src/app.js") {
		t.Fatalf("candidate tree missing web/ui/src/app.js:\n%s", tree)
	}
	for _, rel := range append(caches, evidenceRel) {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s must stay on disk: %v", rel, err)
		}
	}
	if indexed := runToolArtifactGit(t, repo, "ls-files"); strings.Contains(indexed, ".npm-cache") {
		t.Fatalf("real index still holds cache files:\n%s", indexed)
	}
	if staged := runToolArtifactGit(t, repo, "diff", "--cached", "--name-only"); !strings.Contains(staged, evidenceRel) {
		t.Fatalf("staged evidence was dropped: %q", staged)
	}
	if !slices.Equal(changed, []string{"web/ui/src/app.js"}) {
		t.Fatalf("ChangedFiles = %v, want [web/ui/src/app.js]", changed)
	}

	writeToolArtifactFile(t, filepath.Join(repo, "web/ui/src/edit.js"), "export const edited = true;\n")
	again, err := wm.SnapshotTaskWorktree(evCtx, repo, "task", "node")
	if err != nil {
		t.Fatalf("second SnapshotTaskWorktree: %v", err)
	}
	if again == "" || again == sha {
		t.Fatalf("second SnapshotTaskWorktree = %q, want new commit after %q", again, sha)
	}
	tree = runToolArtifactGit(t, repo, "ls-tree", "-r", "--name-only", again)
	if strings.Contains(tree, ".npm-cache") || strings.Contains(tree, evidenceRel) {
		t.Fatalf("second candidate tree holds cache or evidence:\n%s", tree)
	}
	if !strings.Contains(tree, "web/ui/src/edit.js") {
		t.Fatalf("second candidate tree missing the edit:\n%s", tree)
	}
	changed, err = wm.ChangedFiles(evCtx, repo, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changed, "web/ui/src/app.js") || !slices.Contains(changed, "web/ui/src/edit.js") || slices.Contains(changed, "web/ui/.npm-cache/pkg.bin") {
		t.Fatalf("ChangedFiles after second snapshot = %v", changed)
	}
	for _, rel := range caches {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("cache file %s must still be on disk: %v", rel, err)
		}
	}
}

func TestGitCacheArtifactsScopeCheckWithEvidenceExclusions(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	const cacheRel = "web/ui/.npm-cache/pkg.bin"
	writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(cacheRel)), "cached bytes\n")
	writeToolArtifactFile(t, filepath.Join(repo, "web/ui/.npm-cache/nested/data.bin"), "more bytes\n")
	runToolArtifactGit(t, repo, "add", "web/ui/.npm-cache")
	runToolArtifactGit(t, repo, "commit", "-m", "checkpoint with npm cache")
	checkpoint := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD"))
	runToolArtifactGit(t, repo, "branch", "checkpoint")
	runToolArtifactGit(t, repo, "reset", "--hard", base)

	const evidenceRel = "evidence/report.txt"
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		evidencePath := filepath.Join(r.WorktreePath, filepath.FromSlash(evidenceRel))
		write(t, evidencePath, "evidence text\n")
		write(t, filepath.Join(r.WorktreePath, "web/ui/src/app.js"), "export const ready = true;\n")
		return ExecutionStatus{State: "completed", Summary: "All done.", Evidence: []EvidenceInput{{Path: evidencePath}}}, nil
	})
	node := workStep("a")
	node.ResumeRef = checkpoint
	node.ScopePaths = []string{"web/ui/src"}
	g.startIn(t, repo, []PlanNode{node})
	done := g.wait(t, over)
	if done.State != TaskDone {
		t.Fatalf("state=%s reason=%s attempts=%+v", done.State, done.Reason, done.Attempts)
	}
	passed := findPlanNode(done.Plan.Nodes, "a")
	if passed.State != NodePassed || passed.CandidateRef == "" {
		t.Fatalf("node = %+v, want passed with a candidate", passed)
	}
	var last Attempt
	for _, a := range done.Attempts {
		if a.NodeID == "a" {
			last = a
		}
	}
	if last.WorktreePath == "" || last.WorktreePath == repo {
		t.Fatalf("attempt worktree = %q, want a task-owned worktree", last.WorktreePath)
	}
	if len(last.ChangedFiles) != 1 || last.ChangedFiles[0] != "web/ui/src/app.js" {
		t.Fatalf("ChangedFiles = %v, want [web/ui/src/app.js]", last.ChangedFiles)
	}
	tree := runToolArtifactGit(t, last.WorktreePath, "ls-tree", "-r", "--name-only", passed.CandidateRef)
	if strings.Contains(tree, ".npm-cache") {
		t.Fatalf("candidate tree still holds cache files:\n%s", tree)
	}
	if strings.Contains(tree, evidenceRel) {
		t.Fatalf("candidate tree holds the evidence file:\n%s", tree)
	}
	if !strings.Contains(tree, "web/ui/src/app.js") {
		t.Fatalf("candidate tree missing web/ui/src/app.js:\n%s", tree)
	}
	for _, rel := range []string{cacheRel, "web/ui/.npm-cache/nested/data.bin", evidenceRel} {
		if _, err := os.Stat(filepath.Join(last.WorktreePath, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s must stay on disk in the worktree: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(cacheRel))); !os.IsNotExist(err) {
		t.Fatalf("owner folder must not receive the cache file (stat err=%v)", err)
	}
}

func TestGitCacheArtifactsCommittedInStartCommitAreTakenOut(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	const cacheRel = "web/ui/.npm-cache/pkg.bin"
	writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(cacheRel)), "cached bytes\n")
	writeToolArtifactFile(t, filepath.Join(repo, "web/ui/.npm-cache/nested/data.bin"), "more bytes\n")
	runToolArtifactGit(t, repo, "add", "web/ui/.npm-cache")
	runToolArtifactGit(t, repo, "commit", "-m", "checkpoint with npm cache")
	checkpoint := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD"))
	runToolArtifactGit(t, repo, "branch", "checkpoint")
	runToolArtifactGit(t, repo, "reset", "--hard", base)

	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, "web/ui/src/app.js"), "export const ready = true;\n")
		return ExecutionStatus{State: "completed", Summary: "All done."}, nil
	})
	node := workStep("a")
	node.ResumeRef = checkpoint
	node.ScopePaths = []string{"web/ui/src"}
	g.startIn(t, repo, []PlanNode{node})
	done := g.wait(t, over)
	if done.State != TaskDone {
		t.Fatalf("state=%s reason=%s attempts=%+v", done.State, done.Reason, done.Attempts)
	}
	passed := findPlanNode(done.Plan.Nodes, "a")
	if passed.State != NodePassed || passed.CandidateRef == "" {
		t.Fatalf("node = %+v, want passed with a candidate", passed)
	}
	var last Attempt
	for _, a := range done.Attempts {
		if a.NodeID == "a" {
			last = a
		}
	}
	if last.WorktreePath == "" || last.WorktreePath == repo {
		t.Fatalf("attempt worktree = %q, want a task-owned worktree", last.WorktreePath)
	}
	if len(last.ChangedFiles) != 1 || last.ChangedFiles[0] != "web/ui/src/app.js" {
		t.Fatalf("ChangedFiles = %v, want [web/ui/src/app.js]", last.ChangedFiles)
	}
	tree := runToolArtifactGit(t, last.WorktreePath, "ls-tree", "-r", "--name-only", passed.CandidateRef)
	if strings.Contains(tree, ".npm-cache") {
		t.Fatalf("candidate tree still holds cache files:\n%s", tree)
	}
	if !strings.Contains(tree, "web/ui/src/app.js") {
		t.Fatalf("candidate tree missing web/ui/src/app.js:\n%s", tree)
	}
	if _, err := os.Stat(filepath.Join(last.WorktreePath, filepath.FromSlash(cacheRel))); err != nil {
		t.Fatalf("cache file must stay on disk in the worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(cacheRel))); !os.IsNotExist(err) {
		t.Fatalf("owner folder must not receive the cache file (stat err=%v)", err)
	}
}

func TestGitCacheArtifactsRemovalKeepsUncommittedWork(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	const editRel = "web/ui/src/x.ts"
	editPath := filepath.Join(repo, filepath.FromSlash(editRel))
	writeToolArtifactFile(t, editPath, "export const x = 1;\n")
	runToolArtifactGit(t, repo, "add", editRel)
	runToolArtifactGit(t, repo, "commit", "-m", "add x")
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	caches := []string{"web/ui/.npm-cache/pkg.bin", "web/ui/.npm-cache/nested/data.bin"}
	for _, rel := range caches {
		writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(rel)), "cached bytes\n")
	}
	runToolArtifactGit(t, repo, "add", "web/ui/.npm-cache")
	runToolArtifactGit(t, repo, "commit", "-m", "start commit with npm cache")

	const evidenceRel = "evidence/shot.png"
	evidencePath := filepath.Join(repo, filepath.FromSlash(evidenceRel))
	writeToolArtifactFile(t, evidencePath, "png bytes\n")
	resolvedEvidence, err := filepath.EvalSymlinks(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	evCtx := context.WithValue(ctx, evidencePathsKey{}, map[string]bool{resolvedEvidence: true})

	writeToolArtifactFile(t, editPath, "export const x = 2;\n")

	sha, changed, err := wm.removeNewCacheArtifacts(evCtx, repo, base, "task", "node")
	if err != nil {
		t.Fatalf("removeNewCacheArtifacts: %v", err)
	}
	if sha == "" {
		t.Fatal("removeNewCacheArtifacts returned empty commit")
	}
	if head := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD")); head != sha {
		t.Fatalf("HEAD = %q, want %q", head, sha)
	}
	tree := runToolArtifactGit(t, repo, "ls-tree", "-r", "--name-only", sha)
	if strings.Contains(tree, ".npm-cache") {
		t.Fatalf("candidate tree still holds cache files:\n%s", tree)
	}
	if strings.Contains(tree, evidenceRel) {
		t.Fatalf("candidate tree holds the evidence image:\n%s", tree)
	}
	if !strings.Contains(tree, editRel) {
		t.Fatalf("candidate tree missing the uncommitted edit:\n%s", tree)
	}
	if got := runToolArtifactGit(t, repo, "show", sha+":"+editRel); got != "export const x = 2;\n" {
		t.Fatalf("candidate edit content = %q, want the uncommitted worktree content", got)
	}
	if !slices.Equal(changed, []string{editRel}) {
		t.Fatalf("ChangedFiles = %v, want [%s]", changed, editRel)
	}
	for _, rel := range append(caches, evidenceRel) {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s must stay on disk: %v", rel, err)
		}
	}
}

func TestGitCacheArtifactsRemovalRollsBackOnFailure(t *testing.T) {
	ctx := context.Background()
	repo := initToolArtifactRepo(t)
	wm := NewWorkspaceManager(nil)
	base := wm.CommitSHA(ctx, repo)

	const cacheRel = "web/ui/.npm-cache/pkg.bin"
	writeToolArtifactFile(t, filepath.Join(repo, filepath.FromSlash(cacheRel)), "cached bytes\n")
	runToolArtifactGit(t, repo, "add", "web/ui/.npm-cache")
	runToolArtifactGit(t, repo, "commit", "-m", "start commit with npm cache")
	headBefore := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD"))

	indexPath := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "--path-format=absolute", "--git-path", "index"))
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}

	// Hold the branch ref lock so update-ref fails after the real index has
	// already been changed.
	branch := strings.TrimSpace(runToolArtifactGit(t, repo, "symbolic-ref", "--short", "HEAD"))
	lockPath := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "--path-format=absolute", "--git-path", "refs/heads/"+branch+".lock"))
	writeToolArtifactFile(t, lockPath, "locked\n")

	sha, changed, err := wm.removeNewCacheArtifacts(ctx, repo, base, "task", "node")
	if err == nil {
		t.Fatalf("removeNewCacheArtifacts succeeded with sha=%q changed=%v, want failure", sha, changed)
	}
	if headAfter := strings.TrimSpace(runToolArtifactGit(t, repo, "rev-parse", "HEAD")); headAfter != headBefore {
		t.Fatalf("HEAD = %q after failed removal, want unchanged %q", headAfter, headBefore)
	}
	indexAfter, rerr := os.ReadFile(indexPath)
	if rerr != nil {
		t.Fatalf("read index after failure: %v", rerr)
	}
	if !slices.Equal(indexAfter, indexBefore) {
		t.Fatal("real index changed after failed removal")
	}
	if indexed := runToolArtifactGit(t, repo, "ls-files"); !strings.Contains(indexed, cacheRel) {
		t.Fatalf("real index lost the cache path after failure:\n%s", indexed)
	}
}
