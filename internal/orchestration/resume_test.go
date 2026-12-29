package orchestration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestReadProgress(t *testing.T) {
	now := time.Now()
	for text, want := range map[string]string{
		"lana-progress: 12/40 scenes\n":                      "12/40 scenes",
		"x\n lana-progress: 1/40\nlana-progress: 2/40 a b\n": "2/40 a b",
		"lana-progress: 3/4 ok\nlana-progress: 9/4 ok\n":     "3/4 ok",
		"say lana-progress: 1/2":                             "",
		"lana-progress: 0/0":                                 "",
		"lana-progress: about half":                          "",
	} {
		got := ""
		if p := readProgress(text, now); p != nil {
			got = strings.TrimSpace(fmt.Sprintf("%d/%d %s", p.Done, p.Total, p.Unit))
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestLoopWatchStopsOnlyTheSameFailure(t *testing.T) {
	stopped := ""
	w := &loopWatch{stop: func(call string) { stopped = call }}
	for i := range 3 * maxSameFailure {
		w.call = "Bash make"
		w.result("error", i%maxSameFailure != 0) // A success now and then.
		w.result("line "+string(rune('a'+i%26)), true)
	}
	if stopped != "" {
		t.Fatal("different answers are progress")
	}
	for range maxSameFailure {
		w.result("error", true)
	}
	if stopped != "Bash make" {
		t.Fatalf("stopped %q", stopped)
	}
	(*loopWatch)(nil).result("x", true)
}

// claudeRun runs a Project task with a fake claude program.
func claudeRun(t *testing.T, script string) (*graphRun, string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("T", base)
	t.Setenv("PATH", filepath.Join(base, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, d := range []string{"bin", "home"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fakePrintClient(t, filepath.Join(base, "bin"), "claude", script)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	g.adapters.Register(NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(false), nil))
	return g, base
}

func claudeStep(id string) PlanNode {
	n := workStep(id)
	n.Assignee, n.ProfileID, n.Pinned = "claude-code", "claude-code", true
	return n
}

// The fake notes its arguments in its work folder, because the sandbox lets it
// write only there.
const noteArgs = `
n=1; while [ -e "args$n" ]; do n=$((n+1)); done
for a in "$@"; do printf '%s\n' "$a"; done > "args$n"
done_ok() { printf '%s\n' 'Report.' '` + "```" + `lana-result' '{"outcome":"done"}' '` + "```" + `'; exit 0; }
`

func lastDir(t *testing.T, v Task, id string) string {
	t.Helper()
	tries := attemptsOf(v, id)
	return tries[len(tries)-1].WorktreePath
}

func readArgs(t *testing.T, dir string, n int) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("args%d", n)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func settled(v Task) bool { return over(v) || v.State == TaskNeedsInput }

func TestRepairContinuesTheClaudeConversation(t *testing.T) {
	g, _ := claudeRun(t, noteArgs+`
[ $n = 1 ] && { echo 'tests fail' >&2; exit 1; }
done_ok`)
	g.start(t, []PlanNode{claudeStep("a"), workStep("other")})
	done := g.wait(t, settled)
	tries := attemptsOf(done, "a")
	if done.State != TaskDone || len(tries) != 2 || tries[0].WorktreePath != tries[1].WorktreePath {
		t.Fatalf("%s %q %+v", done.State, done.Reason, tries)
	}
	dir := lastDir(t, done, "a")
	id := regexp.MustCompile(`--session-id\n([0-9a-f-]{36})\n`).FindStringSubmatch(readArgs(t, dir, 1))
	if id == nil || !strings.Contains(readArgs(t, dir, 2), "--resume\n"+id[1]+"\n") {
		t.Fatalf("not the same conversation:\n%s\n%s", readArgs(t, dir, 1), readArgs(t, dir, 2))
	}
	if second := readArgs(t, dir, 2); !strings.Contains(second, "Go on with your step") || !strings.Contains(second, "tests fail") || strings.Contains(second, "--session-id") {
		t.Fatalf("second prompt: %s", second)
	}
}

// Git can fail for a moment on a busy computer. The step keeps its own worktree
// and its conversation, and never works in the folder of the owner instead.
func TestResumeSurvivesAGitHiccup(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	for name, call := range map[string]string{"find the repository": "--show-toplevel", "read the commit": "rev-parse*HEAD", "find a commit": "rev-parse --verify", "read the changes": "status --porcelain"} {
		for nth := 1; nth <= 40; nth++ { // Each place that asks Git gets its turn.
			failed := false
			t.Run(fmt.Sprint(name, " ", nth), func(t *testing.T) {
				g, base := claudeRun(t, noteArgs+`
echo work > made$n.txt
[ $n = 1 ] && { echo 'tests fail' >&2; exit 1; }
done_ok`)
				dir := initTempGitRepo(t)
				fakePrintClient(t, filepath.Join(base, "bin"), "git", `
case "$*" in *`+strings.ReplaceAll(call, " ", "\\ ")+`*)
  i=1; while ! mkdir "$T/call$i" 2>/dev/null; do i=$((i+1)); done
  [ $i = `+fmt.Sprint(nth)+` ] && { touch "$T/failed"; echo 'fatal: cannot fork' >&2; exit 128; };;
esac
exec '`+git+`' "$@"`)
				g.startIn(t, dir, []PlanNode{claudeStep("a"), workStep("b", "a")})
				done := g.wait(t, settled)
				_, err := os.Stat(filepath.Join(base, "failed"))
				failed = err == nil
				tries := attemptsOf(done, "a")
				for _, a := range done.Attempts {
					if a.WorktreePath == dir || !a.TaskOwnedWorktree {
						t.Errorf("the step %s worked in the folder of the owner", a.NodeID)
					}
				}
				if done.State != TaskDone || len(tries) != 2 || tries[0].WorktreePath != tries[1].WorktreePath || tries[0].ConversationID != tries[1].ConversationID {
					t.Fatalf("%s %q %+v", done.State, done.Reason, tries)
				}
				b := attemptsOf(done, "b")
				if _, err := os.Stat(filepath.Join(b[len(b)-1].WorktreePath, "made1.txt")); err != nil {
					t.Error("the next step did not get the files")
				}
			})
			if !failed || t.Failed() {
				break
			}
		}
	}
}

func TestLostConversationStartsAgain(t *testing.T) {
	g, _ := claudeRun(t, noteArgs+`
[ $n = 1 ] && { echo 'tests fail' >&2; exit 1; }
case "$*" in *--resume*) echo 'No conversation found with session ID' >&2; exit 1;; esac
done_ok`)
	g.start(t, []PlanNode{claudeStep("a"), workStep("other")})
	done := g.wait(t, settled)
	if done.State != TaskDone || len(attemptsOf(done, "a")) != 2 {
		t.Fatalf("%s %q %+v", done.State, done.Reason, done.Attempts)
	}
	if third := readArgs(t, lastDir(t, done, "a"), 3); !strings.Contains(third, "--session-id") || strings.Contains(third, "Go on with your step") {
		t.Fatalf("not a new conversation: %s", third)
	}
}

func TestChangedAssignmentStartsANewConversation(t *testing.T) {
	g, _ := claudeRun(t, noteArgs+`echo 'cannot' >&2; exit 1`)
	g.start(t, []PlanNode{claudeStep("a"), workStep("other")})
	asked := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput })
	if nodeState(asked, "other") != NodePassed {
		t.Fatal("the other step must be done")
	}
	node, last := asked.Plan.Nodes[0], attemptsOf(asked, "a")
	next := last[len(last)-1]
	next.ID = "next"
	ad, _ := g.adapters.Get("claude-code")
	if g.resumable(t.Context(), asked, node, next, ad) == nil {
		t.Fatal("an unchanged step must continue")
	}
	for name, change := range map[string]func(*PlanNode, *Attempt){
		"goal":    func(n *PlanNode, a *Attempt) { n.Goal = "other"; a.StepKey = stepKey(*n) },
		"model":   func(_ *PlanNode, a *Attempt) { a.ModelID = "other" },
		"account": func(_ *PlanNode, a *Attempt) { a.AccountRef = "other" },
		"files":   func(n *PlanNode, _ *Attempt) { n.ResumeRef = "0000000" },
	} {
		n, a := node, next
		change(&n, &a)
		if g.resumable(t.Context(), asked, n, a, ad) != nil {
			t.Errorf("continued although the %s changed", name)
		}
	}
	write(t, filepath.Join(next.WorktreePath, "own.txt"), "x")
	if g.resumable(t.Context(), asked, node, next, ad) != nil {
		t.Error("continued on top of files that nobody saved")
	}
}

// A long render that prints progress keeps running and shows it. A tool call
// that fails the same way again and again is stopped.
func TestProgressShowsAndALoopStops(t *testing.T) {
	g, base := claudeRun(t, noteArgs+`
case "$*" in
*"do render"*)
  echo 'lana-progress: 12/40 scenes'
  while [ ! -e "$T/go" ]; do sleep 0.05; done
  done_ok;;
esac
while :; do
  echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"make"}}]}}'
  echo '{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"no rule"}]}}'
  sleep 0.01
done`)
	g.start(t, []PlanNode{claudeStep("render"), claudeStep("loop")})
	got := g.wait(t, func(v Task) bool {
		a := attemptsOf(v, "render")
		return len(a) == 1 && a[0].Progress != nil && hasPendingDecision(v.Decisions, "escalation")
	})
	if p := attemptsOf(got, "render")[0].Progress; p.Done != 12 || p.Total != 40 || p.Unit != "scenes" {
		t.Fatalf("progress %+v", p)
	}
	loops := attemptsOf(got, "loop")
	if loops[0].ErrorCode != CodeNoProgress || len(loops) != 1 || !strings.Contains(loops[0].Error, "make") {
		t.Fatalf("a loop is not repaired by the same try again: %+v", loops)
	}
	write(t, filepath.Join(base, "go"), "")
	g.wait(t, func(v Task) bool { return nodeState(v, "render") == NodePassed })
}
