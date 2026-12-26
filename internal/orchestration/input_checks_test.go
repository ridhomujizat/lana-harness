package orchestration

import (
	"errors"
	"testing"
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
