package orchestration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gitFails lets calls of Git fail, times in a row from the nth matching one on.
func gitFails(t *testing.T, call string, nth, times int) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin := t.TempDir()
	fakePrintClient(t, bin, "git", `
case "$*" in *`+strings.ReplaceAll(call, " ", "\\ ")+`*)
  i=1; while ! mkdir "`+bin+`/call$i" 2>/dev/null; do i=$((i+1)); done
  [ $i -ge `+fmt.Sprint(nth)+` ] && [ $i -lt `+fmt.Sprint(nth+times)+` ] && { echo 'fatal: cannot fork' >&2; exit 128; };;
esac
exec '`+git+`' "$@"`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestFolderOfRepositoriesSurvivesAGitHiccup(t *testing.T) {
	for _, c := range []struct{ nth, times int }{{1, 1}, {1, 2}, {2, 1}, {2, 2}, {3, 1}} {
		t.Run(fmt.Sprintf("from call %d %d times", c.nth, c.times), func(t *testing.T) {
			root := newRoot(t)
			gitFails(t, "--show-toplevel", c.nth, c.times)
			a, err := NewWorkspaceManager(nil).PrepareWorkspaceWithInputs(t.Context(), root, "t", "n", true, nil)
			if err != nil || a.WorktreePath == root || !a.TaskOwned {
				t.Fatalf("the step works in %q: %v", a.WorktreePath, err)
			}
		})
	}
	t.Run("Git stays away", func(t *testing.T) {
		root := newRoot(t)
		gitFails(t, "--show-toplevel", 1, 1000)
		if a, err := NewWorkspaceManager(nil).PrepareWorkspaceWithInputs(t.Context(), root, "t", "n", true, nil); err == nil {
			t.Fatalf("the step works in %q", a.WorktreePath)
		}
	})
	t.Run("one repository cannot be read", func(t *testing.T) {
		root := newRoot(t)
		gitFails(t, filepath.Join(root, "web")+" rev-parse", 1, 1000)
		if _, repos, err := NewWorkspaceManager(nil).snapshotRoot(t.Context(), root); err == nil {
			t.Fatalf("the snapshot holds only %d repositories, and nobody knows", len(repos))
		}
	})
}

// A result that Git cannot read now is not the same as one on another laptop.
func TestDeliverySaysThatGitFailed(t *testing.T) {
	dir := initTempGitRepo(t)
	m := NewWorkspaceManager(nil)
	head := m.CommitSHA(t.Context(), dir)
	if sha, err := m.findCandidate(t.Context(), dir, strings.Repeat("1", 40)); sha != "" || err != nil {
		t.Fatalf("an unknown commit gives %q, %v", sha, err)
	}
	s := &Service{workspace: m}
	for name, call := range map[string]string{"folder": "--show-toplevel", "commit": "rev-parse --verify"} {
		t.Run(name, func(t *testing.T) {
			gitFails(t, call, 1, 1000)
			task := Task{Scope: Scope{Kind: ScopeProject}, Workspace: dir, CandidateBranch: "b", CandidateRef: head}
			s.workspace = NewWorkspaceManager(nil)
			var events []Event
			if err := s.deliverResult(t.Context(), &task, GitPolicy{}, nil, &events, time.Now()); err == nil {
				t.Fatalf("nobody hears of it, the result is %q", task.ResultPlace)
			}
		})
	}
}

// Without a usable Git the steps work in the folder itself, at once.
func TestStepsRunWithoutAUsableGit(t *testing.T) {
	for _, how := range []string{"no git", "other owner", "bare"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			switch how {
			case "no git":
				t.Setenv("PATH", t.TempDir())
			case "other owner":
				dir = initTempGitRepo(t)
				t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
			case "bare":
				runGit(t, dir, "init", "-q", "--bare")
			}
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
			g.startIn(t, dir, []PlanNode{workStep("a"), allowedStep("publish", "a")})
			if v := g.wait(t, over); v.State != TaskDone || g.count("a") != 1 || g.count("publish") != 1 {
				t.Fatalf("%s %q, a ran %d times, published %d times", v.State, v.Reason, g.count("a"), g.count("publish"))
			}
		})
	}
}

// An external step whose worktree could not be made did not act, so nobody is
// asked whether it did.
func TestExternalStepThatNeverStartedIsNotReconciled(t *testing.T) {
	dir := initTempGitRepo(t)
	gitFails(t, "worktree add", 1, 1)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	publish := allowedStep("publish")
	publish.RetryLimit = 1
	g.startIn(t, dir, []PlanNode{publish, workStep("report", "publish")})
	v := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	if v.State != TaskDone || g.count("publish") != 1 || len(attemptsOf(v, "publish")) != 2 || pendingOf(v, "reconcile_uncertain") != nil {
		t.Fatalf("%s %q, published %d times, decisions %+v", v.State, v.Reason, g.count("publish"), v.Decisions)
	}
}
