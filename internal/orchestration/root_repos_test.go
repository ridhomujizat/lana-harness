package orchestration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newRoot makes a folder with the repositories api, web and big, and no
// repository of its own.
func newRoot(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "suite")
	for _, name := range []string{"api", "web", "big"} {
		dir := filepath.Join(root, name)
		putFile(t, filepath.Join(dir, "main.txt"), name+"\n")
		runGit(t, dir, "init", "-q", "-b", name+"-branch")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "start "+name)
	}
	putFile(t, filepath.Join(root, "CLAUDE.md"), "rules\n")
	putFile(t, filepath.Join(root, ".env"), "SECRET=1\n")
	return root
}

func changesBoth(t *testing.T) func(string, ExecutionRequest) {
	return func(wt string, _ ExecutionRequest) {
		putFile(t, filepath.Join(wt, "api", "main.txt"), "api\nnew route\n")
		putFile(t, filepath.Join(wt, "web", "pages", "home.txt"), "home\n")
	}
}

func TestRootResultGoesIntoEachRepo(t *testing.T) {
	root := newRoot(t)
	var seen []string
	r := newResultRun(t, root, nil)
	r.work = func(wt string, req ExecutionRequest) {
		if strings.HasPrefix(wt, root+string(filepath.Separator)) || wt == root {
			t.Errorf("the step works in the owner's folder %s", wt)
			return
		}
		entries, _ := os.ReadDir(wt)
		for _, e := range entries {
			seen = append(seen, e.Name())
		}
		changesBoth(t)(wt, req)
		putFile(t, filepath.Join(wt, "PLAN.md"), "plan\n")
	}
	heads := map[string]string{}
	for _, name := range []string{"api", "web", "big"} {
		heads[name] = runGit(t, filepath.Join(root, name), "rev-parse", "HEAD")
	}
	putFile(t, filepath.Join(root, "api", "mine.txt"), "mine\n")

	task := r.task(AutonomyAuto, []string{"api/", "web/", "PLAN.md"})
	r.wantDone(task, resultInProject)
	if got := strings.Join(seen, " "); strings.Contains(got, "big") || strings.Contains(got, ".env") || !strings.Contains(got, "CLAUDE.md") {
		t.Fatalf("the step sees %s", got)
	}
	if !strings.Contains(r.prompts[0], "copies of these Git repositories") || !strings.Contains(r.prompts[0], "api, web") {
		t.Fatalf("prompt %s", r.prompts[0])
	}
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "api\nnew route\n" || readFile(t, filepath.Join(root, "web", "pages", "home.txt")) != "home\n" || readFile(t, filepath.Join(root, "PLAN.md")) != "plan\n" {
		t.Fatal("the result is not in the folder")
	}
	for name, head := range heads {
		dir, want := filepath.Join(root, name), "1"
		if name == "big" {
			want = "0"
		}
		if got := runGit(t, dir, "rev-list", "--count", head+"..HEAD"); got != want || runGit(t, dir, "symbolic-ref", "--short", "HEAD") != name+"-branch" {
			t.Fatalf("%s has %s new commits", name, got)
		}
		runGit(t, dir, "fsck", "--strict", "--no-dangling")
	}
	if got := runGit(t, filepath.Join(root, "api"), "status", "--porcelain"); got != "?? mine.txt" {
		t.Fatalf("api status %q", got)
	}
	if len(task.ResultRepos) != 3 || len(task.ChangedFiles) != 3 {
		t.Fatalf("repos %+v files %v", task.ResultRepos, task.ChangedFiles)
	}

	// Continuing the task after it went in must not conflict with itself.
	r.work = func(wt string, _ ExecutionRequest) {
		putFile(t, filepath.Join(wt, "api", "main.txt"), "api\nbetter route\n")
	}
	again, err := r.svc.PerformTaskAction(t.Context(), r.scope, task.ID, "owner", TaskActionRequest{Action: "reopen", Reason: "better"})
	if err != nil {
		t.Fatal(err)
	}
	answerStages(t, r.svc, r.scope, again.ID, "worker")
	task = r.settle(again)
	r.wantDone(task, resultInProject)
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "api\nbetter route\n" {
		t.Fatal("the second result is missing")
	}
}

func TestRootResultUndoAndUse(t *testing.T) {
	root := newRoot(t)
	r := newResultRun(t, root, nil)
	r.work = func(wt string, req ExecutionRequest) {
		changesBoth(t)(wt, req)
		putFile(t, filepath.Join(wt, "PLAN.md"), "plan\n")
	}
	task := r.task(AutonomyAuto, nil)
	r.wantDone(task, resultInProject)
	runGit(t, filepath.Join(root, "web"), "commit", "--allow-empty", "-qm", "later")

	task = r.act(task, "undo_result")
	r.wantDone(task, resultOnBranch)
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "api\n" || readFile(t, filepath.Join(root, "web", "pages", "home.txt")) != "(missing)" || readFile(t, filepath.Join(root, "PLAN.md")) != "(missing)" {
		t.Fatal("undo left files")
	}
	r.wantDone(r.act(task, "use_result"), resultInProject)
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "api\nnew route\n" || readFile(t, filepath.Join(root, "web", "pages", "home.txt")) != "home\n" || readFile(t, filepath.Join(root, "PLAN.md")) != "plan\n" {
		t.Fatal("the result did not come back")
	}
}

func TestRootResultAsks(t *testing.T) {
	root := newRoot(t)
	api, web := filepath.Join(root, "api"), filepath.Join(root, "web")
	runGit(t, api, "remote", "add", "origin", t.TempDir())
	r := newResultRun(t, root, changesBoth(t))
	apiHead, webHead := runGit(t, api, "rev-parse", "HEAD"), runGit(t, web, "rev-parse", "HEAD")

	task := r.task(AutonomyAuto, []string{"api", "web"})
	if d := r.pending(task); d.Kind != resultApproval || !strings.Contains(d.Reason, "api (api-branch), web (web-branch)") || !strings.Contains(d.Reason, "Nothing is pushed") {
		t.Fatalf("decision %+v", d)
	}
	// An edit of the owner in one repository holds back the whole result.
	putFile(t, filepath.Join(web, "pages", "home.txt"), "my home\n")
	task = r.answer(task, "approve", "")
	if d := r.pending(task); d.Action != "save_owner_changes" || !strings.Contains(d.Reason, "web/pages/home.txt") {
		t.Fatalf("decision %+v", d)
	}
	if runGit(t, api, "rev-parse", "HEAD") != apiHead || runGit(t, web, "rev-parse", "HEAD") != webHead {
		t.Fatal("half of the result went in")
	}
	// Someone else commits meanwhile, in a file that the result leaves alone.
	putFile(t, filepath.Join(api, "other.txt"), "other\n")
	runGit(t, api, "add", ".")
	runGit(t, api, "commit", "-qm", "other")
	if err := os.Remove(filepath.Join(web, "pages", "home.txt")); err != nil {
		t.Fatal(err)
	}
	r.wantDone(r.answer(task, "save", ""), resultInProject)
	if readFile(t, filepath.Join(api, "main.txt")) != "api\nnew route\n" || readFile(t, filepath.Join(api, "other.txt")) != "other\n" || readFile(t, filepath.Join(web, "pages", "home.txt")) != "home\n" {
		t.Fatal("wrong files")
	}
}

func TestRootConflictGoesToAgent(t *testing.T) {
	root := newRoot(t)
	r := newResultRun(t, root, nil)
	r.work = func(wt string, _ ExecutionRequest) {
		file := filepath.Join(wt, "api", "main.txt")
		if strings.Contains(readFile(t, file), "<<<<<<<") {
			putFile(t, file, "both\n")
			return
		}
		putFile(t, file, "agent\n")
		putFile(t, filepath.Join(root, "api", "main.txt"), "owner\n")
		runGit(t, filepath.Join(root, "api"), "commit", "-qam", "owner")
	}
	r.wantDone(r.task(AutonomyAuto, []string{"api"}), resultInProject)
	if readFile(t, filepath.Join(root, "api", "main.txt")) != "both\n" {
		t.Fatal("wrong files")
	}
}

func TestRootDetachedRepo(t *testing.T) {
	root := newRoot(t)
	runGit(t, filepath.Join(root, "api"), "checkout", "-q", "--detach")
	r := newResultRun(t, root, changesBoth(t))
	task := r.task(AutonomyAuto, nil)
	if d := r.pending(task); !strings.Contains(d.Reason, "api has no branch checked out") {
		t.Fatalf("decision %+v", d)
	}
	runGit(t, filepath.Join(root, "api"), "checkout", "-q", "api-branch")
	r.wantDone(r.answer(task, "retry", ""), resultInProject)
}
