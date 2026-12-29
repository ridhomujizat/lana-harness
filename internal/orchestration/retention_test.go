package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// retentionRun is a finished task with worktrees and a clock that the test moves.
func retentionRun(t *testing.T) (g *graphRun, dir string, task Task, at func(time.Duration)) {
	t.Helper()
	dir = initTempGitRepo(t)
	g = newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), r.NodeID)
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	g.startIn(t, dir, []PlanNode{workStep("a"), workStep("b")})
	task = g.wait(t, over)
	g.wg.Wait()
	if task.State != TaskDone || task.DoneAt == nil || len(trees(t, dir)) < 2 {
		t.Fatalf("state=%s done_at=%v worktrees=%v", task.State, task.DoneAt, trees(t, dir))
	}
	done := *task.DoneAt
	return g, dir, task, func(d time.Duration) { g.now = func() time.Time { return done.Add(d) } }
}

func trees(t *testing.T, dir string) (out []string) {
	t.Helper()
	out, err := filepath.Glob(filepath.Join(filepath.Dir(dir), ".lana-worktrees", filepath.Base(dir), "*"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (g *graphRun) change(t *testing.T, f func(*Task)) {
	t.Helper()
	task, err := g.store.GetTask(t.Context(), g.scope.Key(), "task")
	if err != nil {
		t.Fatal(err)
	}
	f(&task)
	task.Revision++
	if _, err := g.store.SaveTask(t.Context(), task, task.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
}

const (
	justBefore = 6*24*time.Hour + 23*time.Hour
	justAfter  = 7*24*time.Hour + time.Hour
)

func TestCleanupAfterSevenDays(t *testing.T) {
	g, dir, before, at := retentionRun(t)
	mine := filepath.Join(filepath.Dir(trees(t, dir)[0]), "my-folder")
	write(t, filepath.Join(mine, "keep.txt"), "mine")
	runGit(t, dir, "worktree", "add", "-q", "-b", "mine", filepath.Join(filepath.Dir(dir), "own-tree"))
	n := len(trees(t, dir))

	at(justBefore)
	g.CleanupFinishedTasks(t.Context())
	if len(trees(t, dir)) != n {
		t.Fatal("cleaned too early")
	}
	at(justAfter)
	g.CleanupFinishedTasks(t.Context())
	if left := trees(t, dir); !slices.Equal(left, []string{mine}) {
		t.Fatalf("left %v", left)
	}
	if readFile(t, filepath.Join(mine, "keep.txt")) != "mine" || readFile(t, filepath.Join(filepath.Dir(dir), "own-tree", "a.txt")) == "" || readFile(t, filepath.Join(dir, "a.txt")) != "a" {
		t.Fatal("a file of the owner or the result is gone")
	}
	got, _ := g.GetTask(t.Context(), g.scope, "task")
	if got.CleanedAt == nil || got.State != TaskDone || len(got.Attempts) != len(before.Attempts) || len(got.Artifacts) != len(before.Artifacts) || slices.Contains(got.AllowedActions, "keep_workspace") {
		t.Fatalf("cleaned=%v actions=%v", got.CleanedAt, got.AllowedActions)
	}
	for _, a := range got.Attempts {
		if a.TaskOwnedWorktree && a.ReleasedAt == nil {
			t.Fatalf("attempt %s is not released", a.ID)
		}
	}
	rev := got.Revision
	g.CleanupFinishedTasks(t.Context())
	if got, _ = g.GetTask(t.Context(), g.scope, "task"); got.Revision != rev || events(t, g, "task.cleaned") != 1 {
		t.Fatal("cleaned twice")
	}
	g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
	if readFile(t, filepath.Join(dir, "a.txt")) != "(missing)" {
		t.Fatal("undo needs the removed worktrees")
	}
}

func TestCleanupLeavesUnfinishedWork(t *testing.T) {
	for name, change := range map[string]func(*Task){
		"kept":     func(v *Task) { v.KeepWorkspace = true },
		"failed":   func(v *Task) { v.State = TaskFailed },
		"active":   func(v *Task) { v.State = TaskRunning },
		"paused":   func(v *Task) { v.Pause = &TaskPause{State: PausePaused} },
		"question": func(v *Task) { v.Decisions = append(v.Decisions, Decision{ID: "d", Status: "pending"}) },
		"no branch holds the result": func(v *Task) {
			v.IntegratedRef, v.ResultPlace, v.CandidateBranch = "", resultOnBranch, "lana/gone"
		},
		"the commit is elsewhere": func(v *Task) {
			v.IntegratedRef, v.ResultPlace, v.CandidateRef = "", resultOnBranch, strings.Repeat("a", 40)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g, dir, _, at := retentionRun(t)
			n := len(trees(t, dir))
			g.change(t, change)
			at(30 * 24 * time.Hour)
			g.CleanupFinishedTasks(t.Context())
			if got, _ := g.GetTask(t.Context(), g.scope, "task"); got.CleanedAt != nil || len(trees(t, dir)) != n {
				t.Fatalf("cleaned at %v, %d of %d worktrees left", got.CleanedAt, len(trees(t, dir)), n)
			}
		})
	}
}

func TestKeepWorkspaceAction(t *testing.T) {
	g, dir, _, at := retentionRun(t)
	n := len(trees(t, dir))
	if got := g.mustAct(t, "task", TaskActionRequest{Action: "keep_workspace"}); !got.KeepWorkspace || got.State != TaskDone {
		t.Fatalf("keep=%v state=%s", got.KeepWorkspace, got.State)
	}
	at(justAfter)
	g.CleanupFinishedTasks(t.Context())
	if len(trees(t, dir)) != n {
		t.Fatal("cleaned a kept workspace")
	}
	no := false
	g.mustAct(t, "task", TaskActionRequest{Action: "keep_workspace", Keep: &no})
	g.CleanupFinishedTasks(t.Context())
	if len(trees(t, dir)) != 0 {
		t.Fatal("not cleaned after the owner let go")
	}
}

// A worktree with work that no commit holds stays, and the next run tries again.
func TestFailedCleanupIsTriedAgain(t *testing.T) {
	g, dir, _, at := retentionRun(t)
	edited := trees(t, dir)[0]
	write(t, filepath.Join(edited, "new.txt"), "not committed")
	g.change(t, func(v *Task) { v.DoneAt = nil }) // As in a task from before DoneAt: UpdatedAt counts.
	at(justAfter)
	g.CleanupFinishedTasks(t.Context())
	got, _ := g.GetTask(t.Context(), g.scope, "task")
	if got.CleanedAt != nil || !slices.Equal(trees(t, dir), []string{edited}) || readFile(t, filepath.Join(edited, "new.txt")) != "not committed" {
		t.Fatalf("cleaned=%v left=%v", got.CleanedAt, trees(t, dir))
	}
	if err := os.Remove(filepath.Join(edited, "new.txt")); err != nil {
		t.Fatal(err)
	}
	g.CleanupFinishedTasks(t.Context())
	if got, _ = g.GetTask(t.Context(), g.scope, "task"); got.CleanedAt == nil || len(trees(t, dir)) != 0 {
		t.Fatalf("cleaned=%v left=%v", got.CleanedAt, trees(t, dir))
	}
}

func TestCleanupRunsAtStartAndDaily(t *testing.T) {
	g, dir, _, at := retentionRun(t)
	at(justBefore)
	g.Tick(context.Background())
	at(justBefore + 2*time.Hour)
	g.Tick(context.Background())
	if len(trees(t, dir)) == 0 {
		t.Fatal("the cleanup ran twice within a day")
	}
	at(justBefore + cleanupEvery)
	g.Tick(context.Background())
	if len(trees(t, dir)) != 0 {
		t.Fatal("no daily cleanup")
	}
}

// In a plain folder the replaced versions go, and the result, the owner's
// earlier files and the proof stay.
func TestCleanupOfAPlainFolder(t *testing.T) {
	g, dir, task := oneFile(t, "mine")
	next := g.mustAct(t, "task", TaskActionRequest{Action: "restore_artifact", Artifact: &Artifact{ID: task.Artifacts[slices.IndexFunc(task.Artifacts, func(a Artifact) bool { return a.Kind == KindOriginal })].ID}})
	v := versionsOf(next, "notes.md")
	g.now = func() time.Time { return task.DoneAt.Add(justAfter) }
	g.CleanupFinishedTasks(t.Context())
	if _, err := g.OpenArtifact(t.Context(), g.scope, "task", v[0].ID); codeOf(err) != "no_copy" {
		t.Fatalf("the replaced version is still stored: %v", err)
	}
	if g.open(t, "task", v[1].ID) != "mine" || readFile(t, filepath.Join(dir, "notes.md")) != "mine" || readFile(t, filepath.Join(dir, "extra.md")) != "extra" {
		t.Fatal("the result is gone")
	}
}

// A result that stays on its branch does not need the work folders. The branch
// stays, and the result can go into the project later.
func TestCleanupKeepsTheBranchOfAResult(t *testing.T) {
	g, dir, _, at := retentionRun(t)
	task := g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
	if task.ResultPlace != resultOnBranch || task.CandidateBranch == "" {
		t.Fatalf("place=%s branch=%s", task.ResultPlace, task.CandidateBranch)
	}
	at(justAfter)
	g.CleanupFinishedTasks(t.Context())
	got, _ := g.GetTask(t.Context(), g.scope, "task")
	if left := trees(t, dir); got.CleanedAt == nil || len(left) != 0 {
		t.Fatalf("cleaned=%v left=%v", got.CleanedAt, left)
	}
	if runGit(t, dir, "show", task.CandidateBranch+":a.txt") != "a" {
		t.Fatal("the result is lost")
	}
	// The project went on, so the result must be combined with newer files.
	write(t, filepath.Join(dir, "later.txt"), "later")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "later")
	got = g.mustAct(t, "task", TaskActionRequest{Action: "use_result"})
	if got.State != TaskDone || got.ResultPlace != resultInProject || readFile(t, filepath.Join(dir, "a.txt")) != "a" || readFile(t, filepath.Join(dir, "later.txt")) != "later" {
		t.Fatalf("state=%s place=%s reason=%s", got.State, got.ResultPlace, got.Reason)
	}
	g.CleanupFinishedTasks(t.Context())
	if left := trees(t, dir); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

func TestCleanupOfAPlainResultThatIsKeptApart(t *testing.T) {
	g, dir, task := oneFile(t, "mine")
	g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
	g.now = func() time.Time { return task.DoneAt.Add(justAfter) }
	g.CleanupFinishedTasks(t.Context())
	if got, _ := g.GetTask(t.Context(), g.scope, "task"); got.CleanedAt == nil {
		t.Fatal("not cleaned")
	}
	g.mustAct(t, "task", TaskActionRequest{Action: "use_result"})
	if readFile(t, filepath.Join(dir, "notes.md")) != "result" {
		t.Fatal("the result is lost")
	}
}

// The chat acts for the owner under this name.
func TestKeepWorkspaceFromChat(t *testing.T) {
	g, _, _, _ := retentionRun(t)
	for actor, want := range map[string]bool{"owner:chat": true, "lana": false} {
		_, err := g.PerformTaskAction(t.Context(), g.scope, "task", actor, TaskActionRequest{Action: "keep_workspace"})
		if (err == nil) != want {
			t.Errorf("%s: %v", actor, err)
		}
	}
}
