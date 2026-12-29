package orchestration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Owner", "GIT_AUTHOR_EMAIL=o@example.com", "GIT_COMMITTER_NAME=Owner", "GIT_COMMITTER_EMAIL=o@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "(missing)"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type resultRun struct {
	t     *testing.T
	svc   *Service
	scope Scope
	dir   string
	// work changes the files of one attempt.
	work func(dir string, req ExecutionRequest)
	// seen holds the prompts and files of every worker attempt.
	prompts []string
	// doneWhen adds items to the one that every task has.
	doneWhen []DoneWhenItem
}

func newResultRun(t *testing.T, dir string, work func(dir string, req ExecutionRequest)) *resultRun {
	r := &resultRun{t: t, dir: dir, work: work, scope: Scope{Kind: ScopeProject, ProjectID: "result"}}
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		r.prompts = append(r.prompts, formatScopedPrompt(req))
		if req.NodeID != planNodeID {
			r.work(req.WorktreePath, req)
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
	}))
	r.svc = NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { r.svc.Close() })
	return r
}

func (r *resultRun) task(autonomy AutonomyMode, scopePaths []string, checks ...StageGate) Task {
	r.t.Helper()
	task, err := r.svc.CreateTask(r.t.Context(), r.scope, "owner", CreateTaskRequest{
		Title: "Result", Brief: "Make it", Workspace: r.dir, Autonomy: autonomy, Coordinator: "worker", Reviewer: "reviewer", DoneWhen: append([]DoneWhenItem{goalItem("ok")}, r.doneWhen...),
		Plan: &Plan{Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress, ScopePaths: scopePaths, Checks: checks},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
		}},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return r.settle(task)
}

func (r *resultRun) settle(task Task) Task {
	r.t.Helper()
	return waitForTaskState(r.t, r.svc, r.scope, task.ID, func(tk Task) bool { return tk.State == TaskNeedsInput || tk.State.IsTerminal() })
}

func (r *resultRun) answer(task Task, response, comment string) Task {
	r.t.Helper()
	got, err := r.svc.ResolveDecision(r.t.Context(), r.scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: r.pending(task).ID, Response: response, Comment: comment})
	if err != nil {
		r.t.Fatal(err)
	}
	return r.settle(got)
}

func (r *resultRun) pending(task Task) Decision {
	r.t.Helper()
	for _, d := range task.Decisions {
		if d.Status == "pending" {
			return d
		}
	}
	r.t.Fatalf("no pending decision: %s %q", task.State, task.Reason)
	return Decision{}
}

func (r *resultRun) act(task Task, action string) Task {
	r.t.Helper()
	got, err := r.svc.PerformTaskAction(r.t.Context(), r.scope, task.ID, "owner", TaskActionRequest{Action: action})
	if err != nil {
		r.t.Fatal(err)
	}
	return r.settle(got)
}

func (r *resultRun) wantDone(task Task, place string) {
	r.t.Helper()
	if task.State != TaskDone || task.ResultPlace != place {
		r.t.Fatalf("state=%s place=%q reason=%q decisions=%+v", task.State, task.ResultPlace, task.Reason, task.Decisions)
	}
}

func addsPage(dir string, _ ExecutionRequest) {
	_ = os.WriteFile(filepath.Join(dir, "page.html"), []byte("<h1>hi</h1>\n"), 0o644)
}

func TestResultGoesIntoProject(t *testing.T) {
	dir := initTempGitRepo(t)
	r := newResultRun(t, dir, addsPage)
	putFile(t, filepath.Join(dir, "README.md"), "my unsaved note\n") // Not in the way.
	putFile(t, filepath.Join(dir, "notes.txt"), "mine\n")
	start := runGit(t, dir, "rev-parse", "HEAD")

	task := r.task(AutonomyAuto, nil)
	r.wantDone(task, resultInProject)
	if readFile(t, filepath.Join(dir, "page.html")) != "<h1>hi</h1>\n" || readFile(t, filepath.Join(dir, "README.md")) != "my unsaved note\n" {
		t.Fatal("the result is missing or the owner's edit is gone")
	}
	if runGit(t, dir, "rev-parse", "HEAD") != task.IntegratedRef || runGit(t, dir, "rev-parse", "HEAD^1") != start || !strings.Contains(runGit(t, dir, "log", "-1", "--format=%s"), "Result") {
		t.Fatal("the result is not one commit on top of the project")
	}
	if got := task.AllowedActions; !slices.Contains(got, "undo_result") || slices.Contains(got, "use_result") {
		t.Fatalf("actions %v", got)
	}

	task = r.act(task, "undo_result")
	r.wantDone(task, resultOnBranch)
	if runGit(t, dir, "rev-parse", "HEAD") != start || readFile(t, filepath.Join(dir, "page.html")) != "(missing)" || readFile(t, filepath.Join(dir, "README.md")) != "my unsaved note\n" {
		t.Fatal("undo did not restore the project, or touched the owner's edit")
	}
	task = r.act(task, "use_result")
	r.wantDone(task, resultInProject)

	// A later commit stays when the result is taken out, and it can come back.
	runGit(t, dir, "add", "notes.txt")
	runGit(t, dir, "commit", "-m", "notes")
	task = r.act(task, "undo_result")
	if readFile(t, filepath.Join(dir, "page.html")) != "(missing)" || readFile(t, filepath.Join(dir, "notes.txt")) != "mine\n" {
		t.Fatal("undo of an older result")
	}
	task = r.act(task, "use_result")
	r.wantDone(task, resultInProject)
	if readFile(t, filepath.Join(dir, "page.html")) != "<h1>hi</h1>\n" || readFile(t, filepath.Join(dir, "notes.txt")) != "mine\n" {
		t.Fatal("the result did not come back")
	}
}

func TestResultAsksFirst(t *testing.T) {
	for _, why := range []string{"remote", "setting"} {
		t.Run(why, func(t *testing.T) {
			dir := initTempGitRepo(t)
			r := newResultRun(t, dir, addsPage)
			if why == "remote" {
				runGit(t, dir, "remote", "add", "origin", t.TempDir())
			} else if _, err := r.svc.PatchSettings(t.Context(), r.scope, "owner", SettingsPatch{Git: &GitPolicy{IsolateWorktrees: true, Deliver: deliverAsk}}); err != nil {
				t.Fatal(err)
			}
			start := runGit(t, dir, "rev-parse", "HEAD")
			task := r.task(AutonomyAuto, nil)
			if d := r.pending(task); d.Kind != resultApproval || runGit(t, dir, "rev-parse", "HEAD") != start {
				t.Fatalf("decision %+v", d)
			}
			// An agent may not answer for the owner.
			if _, err := r.svc.ResolveDecision(t.Context(), r.scope, task.ID, "agent:lana", ResolveDecisionRequest{DecisionID: r.pending(task).ID, Response: "approve"}); err == nil {
				t.Fatal("an agent added the result")
			}

			r.work = func(dir string, _ ExecutionRequest) { putFile(t, filepath.Join(dir, "page.html"), "<h1>blue</h1>\n") }
			task = r.answer(task, "reject", "Make it blue")
			if d := r.pending(task); d.Kind != resultApproval || !strings.Contains(strings.Join(r.prompts, "\n"), "Make it blue") {
				t.Fatalf("the request did not reach the worker: %+v", d)
			}
			kept := r.answer(task, "keep", "")
			r.wantDone(kept, resultOnBranch)
			if runGit(t, dir, "rev-parse", "HEAD") != start {
				t.Fatal("keep changed the project")
			}
			r.wantDone(r.act(kept, "use_result"), resultInProject)
			if readFile(t, filepath.Join(dir, "page.html")) != "<h1>blue</h1>\n" {
				t.Fatal("wrong result")
			}
		})
	}
}

func TestResultMeetsUnsavedChanges(t *testing.T) {
	dir := initTempGitRepo(t)
	r := newResultRun(t, dir, func(dir string, _ ExecutionRequest) {
		putFile(t, filepath.Join(dir, "README.md"), "hello\n\n\n\n\nfrom the agent\n")
	})
	putFile(t, filepath.Join(dir, "README.md"), "hello\n")
	putFile(t, filepath.Join(dir, "other.txt"), "leave me\n")
	runGit(t, dir, "commit", "--allow-empty", "-m", "x")
	putFile(t, filepath.Join(dir, "README.md"), "from me\nhello\n")
	task := r.task(AutonomyAuto, nil)
	d := r.pending(task)
	if d.Action != "save_owner_changes" || !strings.Contains(d.Reason, "README.md") || strings.Contains(d.Reason, "other.txt") {
		t.Fatalf("decision %+v", d)
	}
	r.work = func(dir string, _ ExecutionRequest) {
		if strings.Contains(readFile(t, filepath.Join(dir, "README.md")), "<<<<<<<") {
			putFile(t, filepath.Join(dir, "README.md"), "from me\nhello\nfrom the agent\n")
		}
	}
	task = r.answer(task, "save", "")
	r.wantDone(task, resultInProject)
	if got := readFile(t, filepath.Join(dir, "README.md")); !strings.HasPrefix(got, "from me\nhello\n") || !strings.Contains(got, "from the agent") {
		t.Fatalf("README %q", got)
	}
	if got := runGit(t, dir, "status", "--porcelain"); got != "?? other.txt" {
		t.Fatalf("saved more than the files in the way: %q", got)
	}
}

func TestResultConflictGoesToAgent(t *testing.T) {
	for _, repaired := range []bool{true, false} {
		dir := initTempGitRepo(t)
		r := newResultRun(t, dir, nil)
		r.work = func(wt string, _ ExecutionRequest) {
			switch now := readFile(t, filepath.Join(wt, "README.md")); {
			case !strings.Contains(now, "<<<<<<<"):
				putFile(t, filepath.Join(wt, "README.md"), "agent\n")
				putFile(t, filepath.Join(dir, "README.md"), "owner\n")
				runGit(t, dir, "commit", "-am", "owner edit")
			case repaired:
				putFile(t, filepath.Join(wt, "README.md"), "owner and agent\n")
			default: // The owner commits again in the same place.
				putFile(t, filepath.Join(wt, "README.md"), "owner and agent\n")
				putFile(t, filepath.Join(dir, "README.md"), "owner again\n")
				runGit(t, dir, "commit", "-am", "owner edit 2")
			}
		}
		task := r.task(AutonomyAuto, nil)
		if !strings.Contains(strings.Join(r.prompts, "\n"), "conflict marks") {
			t.Fatal("no agent was asked to combine the files")
		}
		if repaired {
			r.wantDone(task, resultInProject)
			if readFile(t, filepath.Join(dir, "README.md")) != "owner and agent\n" {
				t.Fatal("wrong files")
			}
			continue
		}
		if d := r.pending(task); d.Action != "resolve_result_conflict" || readFile(t, filepath.Join(dir, "README.md")) != "owner again\n" {
			t.Fatalf("decision %+v", d)
		}
		repaired = true
		r.wantDone(r.answer(task, "repair", ""), resultInProject)
		if readFile(t, filepath.Join(dir, "README.md")) != "owner and agent\n" {
			t.Fatal("wrong files after the second repair")
		}
	}
}

// Newer commits in other files are combined and checked before the result goes in.
func TestResultCombinedIsChecked(t *testing.T) {
	dir := initTempGitRepo(t)
	r := newResultRun(t, dir, func(wt string, req ExecutionRequest) {
		addsPage(wt, req)
		putFile(t, filepath.Join(dir, "bad"), "x")
		runGit(t, dir, "add", "bad")
		runGit(t, dir, "commit", "-m", "bad")
	})
	task := r.task(AutonomyAuto, nil, StageGate{Kind: "automated_check", Name: "no bad", Command: "test ! -f bad"})
	if d := r.pending(task); !strings.Contains(d.Reason, "test ! -f bad") || readFile(t, filepath.Join(dir, "page.html")) != "(missing)" {
		t.Fatalf("decision %+v", d)
	}
	runGit(t, dir, "rm", "-q", "bad")
	runGit(t, dir, "commit", "-m", "good")
	r.wantDone(r.answer(task, "retry", ""), resultInProject)
}

// The combined commit was made and checked before the owner's edit stopped it.
func TestResultCombinedThenUnsavedChanges(t *testing.T) {
	dir := initTempGitRepo(t)
	attempts := 0
	r := newResultRun(t, dir, func(wt string, req ExecutionRequest) {
		attempts++
		addsPage(wt, req)
		putFile(t, filepath.Join(dir, "other.txt"), "x")
		runGit(t, dir, "add", "other.txt")
		runGit(t, dir, "commit", "-m", "other")
		putFile(t, filepath.Join(dir, "page.html"), "mine\n")
	})
	task := r.task(AutonomyAuto, nil)
	if d := r.pending(task); d.Action != "save_owner_changes" {
		t.Fatalf("decision %+v", d)
	}
	if err := os.Remove(filepath.Join(dir, "page.html")); err != nil {
		t.Fatal(err)
	}
	r.wantDone(r.answer(task, "save", ""), resultInProject)
	if attempts != 1 || readFile(t, filepath.Join(dir, "page.html")) != "<h1>hi</h1>\n" {
		t.Fatalf("%d attempts", attempts)
	}
}

// A second review of a changed result keeps its own fresh command checks.
func TestReworkKeepsCommandChecks(t *testing.T) {
	dir := initTempGitRepo(t)
	r := newResultRun(t, dir, func(dir string, req ExecutionRequest) {
		addsPage(dir, req)
		if strings.Contains(formatScopedPrompt(req), "Make it blue") {
			putFile(t, filepath.Join(dir, "page.html"), "<h1>blue</h1>\n")
		}
	})
	runGit(t, dir, "remote", "add", "origin", t.TempDir())
	r.doneWhen = []DoneWhenItem{{ID: "page", Text: "The page exists", Check: DoneWhenCheck{Kind: "command", Command: "test -f page.html"}}}
	task := r.answer(r.task(AutonomyAuto, nil), "reject", "Make it blue")
	if d := r.pending(task); d.Kind != resultApproval {
		t.Fatalf("decision %+v", d)
	}
	r.wantDone(r.answer(task, "approve", ""), resultInProject)
	if readFile(t, filepath.Join(dir, "page.html")) != "<h1>blue</h1>\n" {
		t.Fatal("wrong files")
	}
}

func TestReworkTarget(t *testing.T) {
	plan := Plan{Nodes: []PlanNode{
		{ID: "api", Kind: "work", ScopePaths: []string{"api/"}},
		{ID: "web", Kind: "work", ScopePaths: []string{"web/"}},
		{ID: "docs", Kind: "work", ScopePaths: []string{"docs/"}},
		{ID: "review", Kind: "review", DependsOn: []string{"api", "web", "docs"}},
	}}
	for _, c := range []struct {
		want  string
		files []string
	}{
		{"docs", nil},
		{"web", []string{"web/app.js"}},
		{"api", []string{"api/a.js", "api/b.js", "web/app.js"}},
		{"docs", []string{"README.md"}},
	} {
		if n := reworkTarget(plan, c.files); n == nil || n.ID != c.want {
			t.Errorf("%v: got %+v, want %s", c.files, n, c.want)
		}
	}
	if reworkTarget(Plan{Nodes: []PlanNode{{ID: "review", Kind: "review"}}}, nil) != nil {
		t.Error("a plan without work has no step to send back")
	}
}
