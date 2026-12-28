package orchestration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pushRun is a project with a remote that has its first commit.
func pushRun(t *testing.T, git GitPolicy, autonomy AutonomyMode) (r *resultRun, dir, remote string) {
	t.Helper()
	dir, remote = initTempGitRepo(t), t.TempDir()
	runGit(t, remote, "init", "-q", "--bare")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "push", "-q", "-u", "origin", "HEAD")
	r = newResultRun(t, dir, addsPage)
	r.settings(git, autonomy)
	return r, dir, remote
}

func (r *resultRun) settings(git GitPolicy, autonomy AutonomyMode) {
	r.t.Helper()
	git.IsolateWorktrees = true
	if _, err := r.svc.PatchSettings(r.t.Context(), r.scope, "owner", SettingsPatch{Git: &git, Autonomy: &autonomy}); err != nil {
		r.t.Fatal(err)
	}
}

func lanaBranches(t *testing.T, remote string) []string {
	return strings.Fields(runGit(t, remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/lana"))
}

func TestPushAsksFirstInAuto(t *testing.T) {
	r, dir, remote := pushRun(t, GitPolicy{AutoPush: true}, AutonomyAuto)
	start, mainRef := runGit(t, dir, "rev-parse", "HEAD"), runGit(t, dir, "symbolic-ref", "HEAD")
	task := r.task(AutonomyAuto, nil)
	d := r.pending(task)
	if d.Kind != pushApproval || d.Action != "push_result" || !strings.Contains(d.Reason, "lana/res-1-result") || strings.Contains(d.Reason, "pull request") {
		t.Fatalf("decision %+v", d)
	}
	if got := lanaBranches(t, remote); len(got) != 0 {
		t.Fatalf("pushed before the answer: %v", got)
	}
	for _, actor := range []string{"agent:lana", "peer:laptop", "owner:workbench-pane:1"} {
		if _, err := r.svc.ResolveDecision(t.Context(), r.scope, task.ID, actor, ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err == nil {
			t.Fatalf("%s approved a push", actor)
		}
	}

	task = r.answer(task, "approve", "")
	r.wantDone(task, resultOnBranch)
	branch := task.Pushed[0].Branch
	if got := lanaBranches(t, remote); !slices.Equal(got, []string{branch}) {
		t.Fatalf("branches %v", got)
	}
	if runGit(t, remote, "show", branch+":page.html") != "<h1>hi</h1>" || runGit(t, remote, "rev-list", "--count", start+".."+branch) != "1" {
		t.Fatal("the branch is not one commit with the result")
	}
	if runGit(t, remote, "rev-parse", mainRef) != start || runGit(t, dir, "rev-parse", "HEAD") != start {
		t.Fatal("the main branch moved")
	}
	if got := task.AllowedActions; slices.Contains(got, "push_result") || !slices.Contains(got, "use_result") {
		t.Fatalf("actions %v", got)
	}

	// More work is a follow-up with a branch of its own. The first one stays.
	first := task.Pushed[0].Ref
	r.work = func(wt string, _ ExecutionRequest) { putFile(t, filepath.Join(wt, "page.html"), "<h1>blue</h1>\n") }
	again, err := r.svc.PerformTaskAction(t.Context(), r.scope, task.ID, "owner", TaskActionRequest{Action: "reopen", Reason: "blue"})
	if err != nil {
		t.Fatal(err)
	}
	answerStages(t, r.svc, r.scope, again.ID, "worker")
	next := r.answer(r.settle(again), "approve", "")
	r.wantDone(next, resultOnBranch)
	if len(next.Pushed) != 1 || next.Pushed[0].Branch == branch || runGit(t, remote, "rev-parse", branch) != first || runGit(t, remote, "show", next.Pushed[0].Branch+":page.html") != "<h1>blue</h1>" {
		t.Fatalf("pushed %+v", next.Pushed)
	}
}

func TestPushNotNowThenPush(t *testing.T) {
	r, _, remote := pushRun(t, GitPolicy{AutoPush: true}, AutonomyAuto)
	task := r.answer(r.task(AutonomyAuto, nil), "keep", "")
	r.wantDone(task, resultOnBranch)
	if len(lanaBranches(t, remote)) != 0 || !slices.Contains(task.AllowedActions, "push_result") {
		t.Fatalf("actions %v", task.AllowedActions)
	}
	if _, err := r.svc.PerformTaskAction(t.Context(), r.scope, task.ID, "agent:lana", TaskActionRequest{Action: "push_result"}); err == nil {
		t.Fatal("an agent pushed")
	}
	task = r.act(task, "push_result")
	r.wantDone(task, resultOnBranch)
	if len(lanaBranches(t, remote)) != 1 {
		t.Fatal("not pushed")
	}
}

func TestPushOffNeverPushes(t *testing.T) {
	r, _, remote := pushRun(t, GitPolicy{}, AutonomyFullAuto)
	task := r.task(AutonomyFullAuto, nil)
	if d := r.pending(task); d.Kind != resultApproval {
		t.Fatalf("decision %+v", d)
	}
	r.wantDone(r.answer(task, "approve", ""), resultInProject)
	if got := lanaBranches(t, remote); len(got) != 0 {
		t.Fatalf("pushed %v", got)
	}
}

func TestPushFullAuto(t *testing.T) {
	r, _, remote := pushRun(t, GitPolicy{AutoPush: true}, AutonomyFullAuto)
	task := r.task(AutonomyFullAuto, nil)
	r.wantDone(task, resultOnBranch)
	if len(lanaBranches(t, remote)) != 1 || len(task.Pushed) != 1 {
		t.Fatalf("pushed %+v", task.Pushed)
	}
}

// The task alone, a secret, or the owner's own commits bring the question back.
func TestPushFullAutoStillAsks(t *testing.T) {
	for name, c := range map[string]struct {
		setting AutonomyMode
		prepare func(r *resultRun, dir string)
		want    string
	}{
		"only the task": {AutonomyAuto, func(*resultRun, string) {}, "Lana pushes it"},
		"secret file": {AutonomyFullAuto, func(r *resultRun, _ string) {
			r.work = func(wt string, _ ExecutionRequest) { putFile(r.t, filepath.Join(wt, "conf", ".env"), "A=1\n") }
		}, "conf/.env"},
		"secret text": {AutonomyFullAuto, func(r *resultRun, _ string) {
			r.work = func(wt string, _ ExecutionRequest) {
				putFile(r.t, filepath.Join(wt, "a.js"), "const k = 'ghp_"+strings.Repeat("a1", 18)+"'\n")
			}
		}, "a.js"},
		"own commit": {AutonomyFullAuto, func(r *resultRun, dir string) {
			runGit(r.t, dir, "commit", "-q", "--allow-empty", "-m", "private")
		}, "1 commit of yours"},
	} {
		t.Run(name, func(t *testing.T) {
			r, dir, remote := pushRun(t, GitPolicy{AutoPush: true}, c.setting)
			c.prepare(r, dir)
			d := r.pending(r.task(AutonomyFullAuto, nil))
			if d.Kind != pushApproval || !strings.Contains(d.Reason, c.want) || len(lanaBranches(t, remote)) != 0 {
				t.Fatalf("decision %+v", d)
			}
		})
	}
}

func TestPushFailsAndIsRepeated(t *testing.T) {
	r, dir, remote := pushRun(t, GitPolicy{AutoPush: true}, AutonomyFullAuto)
	runGit(t, dir, "remote", "set-url", "--push", "origin", "file://user:hunter2@localhost/nowhere")
	task := r.task(AutonomyFullAuto, nil)
	if d := r.pending(task); d.Action != "push_failed" || strings.Contains(d.Reason, "hunter2") || !slices.Equal(d.Choices, []string{"retry", "keep"}) {
		t.Fatalf("decision %+v", d)
	}
	runGit(t, dir, "remote", "set-url", "--push", "origin", remote)
	r.wantDone(r.answer(task, "retry", ""), resultOnBranch)
	if len(lanaBranches(t, remote)) != 1 {
		t.Fatal("not pushed")
	}
}

func TestPushKeepsForeignBranch(t *testing.T) {
	r, dir, remote := pushRun(t, GitPolicy{AutoPush: true}, AutonomyFullAuto)
	other := runGit(t, dir, "commit-tree", "HEAD^{tree}", "-m", "someone else")
	runGit(t, dir, "push", "-q", "origin", other+":refs/heads/lana/res-1-result")
	task := r.task(AutonomyFullAuto, nil)
	r.wantDone(task, resultOnBranch)
	if runGit(t, remote, "rev-parse", "lana/res-1-result") != other || !strings.HasPrefix(task.Pushed[0].Branch, "lana/res-1-result-") {
		t.Fatalf("pushed %+v", task.Pushed)
	}
}

// With "Always add it", the result goes into the folder and to the remote.
func TestPushAfterAddingToTheFolder(t *testing.T) {
	r, dir, remote := pushRun(t, GitPolicy{AutoPush: true, DirectIntegrate: true}, AutonomyFullAuto)
	start := runGit(t, dir, "rev-parse", "HEAD")
	task := r.task(AutonomyFullAuto, nil)
	r.wantDone(task, resultInProject)
	if got := runGit(t, remote, "rev-list", "--count", start+".."+task.Pushed[0].Branch); got != "1" {
		t.Fatalf("%s commits", got)
	}
}

func TestPushOpensPullRequest(t *testing.T) {
	r, dir, remote := pushRun(t, GitPolicy{CreatePR: true}, AutonomyAuto)
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	fail := filepath.Join(bin, "fail")
	putFile(t, filepath.Join(bin, "gh"), "#!/bin/sh\necho \"$@\" >> '"+log+"'\n[ -e '"+fail+"' ] && { echo 'not signed in' >&2; exit 4; }\ncase \"$2\" in create) echo https://github.com/me/app/pull/7 ;; esac\n")
	putFile(t, fail, "")
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Git itself goes to the local folder; Lana sees a GitHub address.
	runGit(t, dir, "remote", "set-url", "origin", "git@github.com-work:me/app.git")
	runGit(t, dir, "config", "core.sshCommand", "false")
	runGit(t, dir, "config", "url."+remote+".insteadOf", "none:")
	r.doneWhen = []DoneWhenItem{{ID: "page", Text: "The page exists", Check: DoneWhenCheck{Kind: "command", Command: "test -f page.html"}}}

	task := r.task(AutonomyAuto, nil)
	d := r.pending(task)
	if !strings.Contains(d.Reason, "github.com-work/me/app") || !strings.Contains(d.Reason, "opens a pull request into "+runGit(t, dir, "symbolic-ref", "--short", "HEAD")) {
		t.Fatalf("reason %q", d.Reason)
	}
	task = r.answer(task, "approve", "")
	if d := r.pending(task); d.Action != "push_failed" {
		t.Fatalf("decision %+v", d)
	}
	// The test can only reach the folder, so the address keeps "github" in it.
	hub := filepath.Join(t.TempDir(), "github", "app")
	if err := os.MkdirAll(filepath.Dir(hub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(remote, hub); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "remote", "set-url", "origin", hub)
	task = r.answer(task, "retry", "")
	if d := r.pending(task); d.Action != "push_failed" || !strings.Contains(d.Reason, "is pushed, but the pull request is not open") || !strings.Contains(d.Reason, "not signed in") {
		t.Fatalf("decision %+v", d)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	task = r.answer(task, "retry", "")
	r.wantDone(task, resultOnBranch)
	if p := task.Pushed[0]; !p.PullRequest || p.URL != "https://github.com/me/app/pull/7" || len(task.Pushed) != 1 {
		t.Fatalf("pushed %+v", task.Pushed)
	}
	calls := readFile(t, log)
	if !strings.Contains(calls, "The page exists") || strings.Contains(calls, "Make it") {
		t.Fatalf("gh calls %s", calls)
	}
}

func TestPushManyRepos(t *testing.T) {
	root := newRoot(t)
	remotes := map[string]string{}
	for _, name := range []string{"api", "web"} {
		dir, remote := filepath.Join(root, name), t.TempDir()
		runGit(t, remote, "init", "-q", "--bare")
		runGit(t, dir, "remote", "add", "origin", remote)
		runGit(t, dir, "push", "-q", "-u", "origin", "HEAD")
		remotes[name] = remote
	}
	head := runGit(t, filepath.Join(root, "api"), "rev-parse", "HEAD")
	r := newResultRun(t, root, changesBoth(t))
	r.settings(GitPolicy{AutoPush: true}, AutonomyAuto)
	task := r.task(AutonomyAuto, []string{"api", "web"})
	if d := r.pending(task); d.Kind != pushApproval || !strings.Contains(d.Reason, "api (") || !strings.Contains(d.Reason, "web (") {
		t.Fatalf("decision %+v", d)
	}
	// A new commit of the owner in between is combined, and asked about only once.
	task = r.answer(task, "approve", "")
	r.wantDone(task, resultOnBranch)
	if len(task.Pushed) != 2 || runGit(t, filepath.Join(root, "api"), "rev-parse", "HEAD") != head {
		t.Fatalf("pushed %+v", task.Pushed)
	}
	if runGit(t, remotes["api"], "show", task.pushedTo("api").Branch+":main.txt") != "api\nnew route" || runGit(t, remotes["web"], "show", task.pushedTo("web").Branch+":pages/home.txt") != "home" {
		t.Fatal("wrong files")
	}
}

// A chat may not turn on pushing without a question.
func TestChatCannotTurnOnSilentPush(t *testing.T) {
	r, _, _ := pushRun(t, GitPolicy{AutoPush: true}, AutonomyAuto)
	chat := SettingsPatch{ChatInstruction: "full auto please", CallerPermissions: []string{"settings.chat"}}
	if _, err := r.svc.PatchSettings(t.Context(), r.scope, "owner", chat); err == nil {
		t.Fatal("a chat turned on Full auto with push")
	}
	full := AutonomyFullAuto
	if _, err := r.svc.PatchSettings(t.Context(), r.scope, "agent:lana", SettingsPatch{Autonomy: &full}); err == nil {
		t.Fatal("an agent turned on Full auto with push")
	}
	r.settings(GitPolicy{}, AutonomyAuto)
	if got, err := r.svc.PatchSettings(t.Context(), r.scope, "owner", chat); err != nil || got.Autonomy != AutonomyFullAuto {
		t.Fatalf("without push it is allowed: %v", err)
	}
	git := got(t, r)
	git.AutoPush = true
	if _, err := r.svc.PatchSettings(t.Context(), r.scope, "peer:laptop", SettingsPatch{Git: &git}); err == nil {
		t.Fatal("a linked laptop turned on push")
	}
	if _, err := r.svc.PatchSettings(t.Context(), r.scope, "owner", SettingsPatch{Git: &git, CallerPermissions: []string{"settings.chat"}}); err == nil {
		t.Fatal("a chat turned on push")
	}
}

func got(t *testing.T, r *resultRun) GitPolicy {
	s, err := r.svc.GetSettings(t.Context(), r.scope)
	if err != nil {
		t.Fatal(err)
	}
	return s.Git
}

func TestShownURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://me:secret@github.com/a/b.git": "github.com/a/b",
		"git@github.com:a/b.git":               "github.com/a/b",
		"ssh://git@host.example:22/a/b.git":    "host.example/a/b",
		"/srv/git/app":                         "/srv/git/app",
	} {
		if got := shownURL(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
