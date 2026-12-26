package orchestration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func checkedService(t *testing.T) (*Service, Scope) {
	t.Helper()
	r := newResultRun(t, t.TempDir(), func(string, ExecutionRequest) {})
	r.svc.SetCatalog(staticCatalog{})
	return r.svc, r.scope
}

func TestPlanStepsThatCannotRunAreRefused(t *testing.T) {
	s, scope := checkedService(t)
	good := PlanNode{ID: "a", Title: "a", Kind: "work", Role: RoleWorker, StageID: StageInProgress, ProfileID: "worker", ScopePaths: []string{"src/", "..notes", "*"}}
	create := func(n PlanNode) (Task, error) {
		return s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "x", Autonomy: AutonomyAskFirst, Plan: &Plan{Nodes: []PlanNode{n}}})
	}
	task, err := create(good)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*PlanNode){
		"kind":  func(n *PlanNode) { n.Kind = "magic" },
		"role":  func(n *PlanNode) { n.Role = "king" },
		"stage": func(n *PlanNode) { n.StageID = "moon" },
		"agent": func(n *PlanNode) { n.ProfileID = "ghost" },
		"up":    func(n *PlanNode) { n.ScopePaths = []string{"src/../../etc"} },
		"root":  func(n *PlanNode) { n.WritePaths = []string{"/etc/passwd"} },
	} {
		n := cloneJSON(good)
		change(&n)
		if _, err := create(n); !errors.Is(err, ErrInvalidGraph) {
			t.Errorf("%s: create gave %v", name, err)
		}
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", Plan: &Plan{Nodes: []PlanNode{n}}}); !errors.Is(err, ErrInvalidGraph) {
			t.Errorf("%s: revise gave %v", name, err)
		}
	}
}

func TestSettingsRefuseUnknownAgents(t *testing.T) {
	s, scope := checkedService(t)
	name := func(v string) *string { return &v }
	profiles := func(p ...Profile) *[]Profile { return &p }
	mine := Profile{ID: "mine", Name: "Mine", Executor: "worker"}
	if _, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Coordinator: name("reviewer"), Reviewer: name("mine"), Profiles: profiles(mine)}); err != nil {
		t.Fatal(err)
	}
	for label, patch := range map[string]SettingsPatch{
		"coordinator": {Coordinator: name("ghost")},
		"reviewer":    {Reviewer: name("ghost")},
		"tool":        {Profiles: profiles(Profile{ID: "q", Executor: "ghost"})},
		"same ID":     {Profiles: profiles(mine, mine)},
		"path":        {Profiles: profiles(Profile{ID: "../q", Executor: "worker"})},
	} {
		if _, err := s.PatchSettings(t.Context(), scope, "owner", patch); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", label, err)
		}
	}
	if got, err := s.GetSettings(t.Context(), scope); err != nil || got.Coordinator != "reviewer" || len(got.Profiles) != 1 {
		t.Errorf("settings changed: %+v %v", got, err)
	}
}

func TestBoardNeedsAStageForFinishedTasks(t *testing.T) {
	s, scope := checkedService(t)
	_, err := s.CreateBoard(t.Context(), scope.ProjectID, "owner", CreateBoardRequest{Name: "x", Stages: []Stage{{ID: "a", Name: "A", Kind: StageTodo}}})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
}

func TestNoStepStartsWhileTheDaemonStops(t *testing.T) {
	r := newResultRun(t, t.TempDir(), func(string, ExecutionRequest) {})
	r.svc.SetPaused(func() bool { return true })
	task, err := r.svc.CreateTask(t.Context(), r.scope, "owner", CreateTaskRequest{Title: "x", Workspace: r.dir, Autonomy: AutonomyAuto, Plan: &Plan{Nodes: []PlanNode{{ID: "w", Kind: "work", Role: RoleWorker, Assignee: "worker", ProfileID: "worker", StageID: StageInProgress}}}})
	if err != nil {
		t.Fatal(err)
	}
	r.svc.PumpQueuedTasks(t.Context())
	if got, _ := r.svc.GetTask(t.Context(), r.scope, task.ID); len(got.Attempts) != 0 {
		t.Fatalf("started %+v", got.Attempts)
	}
	r.svc.SetPaused(func() bool { return false })
	r.svc.PumpQueuedTasks(t.Context())
	if got := r.settle(task); len(got.Attempts) == 0 {
		t.Fatal("never started")
	}
}

func TestTaskAsksWhenItsDependencyIsGone(t *testing.T) {
	r := newResultRun(t, t.TempDir(), func(string, ExecutionRequest) {})
	create := func(title string, deps ...string) Task {
		task, err := r.svc.CreateTask(t.Context(), r.scope, "owner", CreateTaskRequest{Title: title, Workspace: r.dir, Autonomy: AutonomyAuto, DependsOnTasks: deps, Plan: &Plan{Nodes: []PlanNode{{ID: "w", Kind: "work", Role: RoleWorker, Assignee: "worker", ProfileID: "worker", StageID: StageInProgress}}}})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	r.svc.SetPaused(func() bool { return true })
	first := create("First")
	second := create("Second", first.ID)
	if _, err := r.svc.PerformTaskAction(t.Context(), r.scope, first.ID, "owner", TaskActionRequest{Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	r.svc.SetPaused(nil)
	r.svc.PumpQueuedTasks(t.Context())
	asked := r.settle(second)
	if d := r.pending(asked); d.Kind != dependencyLost || len(asked.Attempts) != 0 {
		t.Fatalf("%+v", asked.Decisions)
	}
	if got := r.settle(r.answer(asked, "continue", "")); len(got.Attempts) == 0 || len(got.DependsOnTasks) != 0 {
		t.Fatalf("did not start: %s %v", got.State, got.DependsOnTasks)
	}
}

func TestTaskInARepositoryWithoutACommit(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	r := newResultRun(t, dir, func(at string, _ ExecutionRequest) {
		if err := os.WriteFile(filepath.Join(at, "made.txt"), []byte("made\n"), 0o600); err != nil {
			t.Error(err)
		}
	})
	task := r.task(AutonomyAuto, nil)
	if task.State != TaskDone || readFile(t, filepath.Join(dir, "made.txt")) != "made\n" {
		t.Fatalf("%s: %s %+v", task.State, task.Reason, task.Decisions)
	}
}

func TestHangingCheckEndsWithAllItsProcesses(t *testing.T) {
	m := NewWorkspaceManager(nil)
	mark := filepath.Join(t.TempDir(), "still-alive")
	start := time.Now()
	res := m.RunVerificationCommand(t.Context(), "", "echo begin; (sleep 3; touch '"+mark+"') ; echo never", 300*time.Millisecond)
	if time.Since(start) > 2*time.Second || res.Passed || !res.TimedOut {
		t.Fatalf("took %s: %+v", time.Since(start), res)
	}
	time.Sleep(3500*time.Millisecond - time.Since(start))
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a process of the check went on")
	}
}
