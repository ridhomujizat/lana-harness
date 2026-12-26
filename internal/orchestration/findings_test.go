package orchestration

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestDoneWhenFindingIdentityAndCaps(t *testing.T) {
	dir := initTempGitRepo(t)
	s := NewService(ServiceOptions{})
	defer s.Close()
	ref := s.workspace.CommitSHA(context.Background(), dir)
	task := Task{ReviewRound: 1, Plan: Plan{Nodes: []PlanNode{{Kind: "work", ScopePaths: []string{"csv"}}}}}
	var findings []Finding
	for i := 0; i < 9; i++ {
		findings = append(findings, Finding{Kind: "bug", Title: fmt.Sprintf("Bug %d", i), Trigger: "click", File: "csv"}, Finding{Kind: "note", Title: fmt.Sprintf("Note %d", i)})
	}
	findings = append(findings, Finding{Kind: "bug", Title: "Severe", Trigger: "click", File: "csv", Severity: "critical"})
	s.mergeFindings(&task, findings, dir, ref)
	if len(task.blockers()) != 6 || len(task.Findings) != 12 || task.Findings[0].Title != "Severe" {
		t.Fatal(task.Findings)
	}
	id := task.Findings[0].ID
	task.PreviousCandidate = ref
	task.ReviewRound++
	s.mergeFindings(&task, []Finding{
		{Kind: "bug", Title: "  SEVERE ", File: "csv", Trigger: "other"},
		{Kind: "bug", Title: "Loss", File: "csv", Trigger: "click", Severity: "critical", Category: "data_loss"},
		{Kind: "bug", Title: "Leak", File: "csv", Trigger: "click", Severity: "critical", Category: "security"},
		{Kind: "bug", Title: "Old", File: "csv", Trigger: "click", Severity: "critical", Category: "behavior"},
	}, dir, ref)
	if len(task.blockers()) != 3 || task.Findings[0].ID != id || task.Findings[0].Trigger != "click" || task.Findings[0].Title != "Severe" {
		t.Fatal(task.Findings)
	}
	task.ReviewRound++
	s.mergeFindings(&task, []Finding{{ID: id, Kind: "bug", Title: "different", Status: "dismissed"}}, dir, ref)
	task.ReviewRound++
	s.mergeFindings(&task, []Finding{{ID: id, Kind: "bug", Title: "different", File: "csv", Trigger: "click"}}, dir, ref)
	if len(task.blockers()) != 0 || task.Findings[0].Status != "dismissed" {
		t.Fatal(task.Findings)
	}
	if !outsideAssignment(task, "other") || outsideAssignment(task, "csv/x") {
		t.Fatal("scope mismatch")
	}
}

func TestDoneWhenBoardAndStage(t *testing.T) {
	dir := initTempGitRepo(t)
	ctx := context.Background()
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	scope := Scope{Kind: ScopeProject, ProjectID: "board"}
	stages := DefaultBoardStages()
	stages[1].DoneWhen = []DoneWhenItem{goalItem("stage")}
	board, err := s.CreateBoard(ctx, scope.ProjectID, "owner", CreateBoardRequest{Name: "defaults", Stages: stages, DoneWhen: []DoneWhenItem{goalItem("board")}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.GetBoardVersion(ctx, scope.ProjectID, board.ID, board.Version)
	if err != nil || len(v.DoneWhen) != 1 {
		t.Fatal(v, err)
	}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{Title: "CSV", Workspace: dir, BoardID: board.ID})
	if err != nil || len(task.DoneWhen) != 2 || task.DoneWhen[1].NodeID != StageInProgress || task.DoneWhen[1].Source != "default" {
		t.Fatal(err, task.DoneWhen)
	}
}

func TestDoneWhenLinkedReview(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	makeService := func(id string) *Service {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("lana", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
			if id == "peer" {
				if r.Role != RoleReviewer || !strings.Contains(r.Instructions, "lana-review") || !strings.Contains(r.Instructions, "exit 0") {
					t.Error(r.Instructions)
				}
				return ExecutionStatus{State: "completed", Summary: reviewText("met", Finding{Kind: "note", Title: "remark"})}, nil
			}
			return ExecutionStatus{State: "completed", Summary: "checked files"}, nil
		}))
		s := NewService(ServiceOptions{LocalDeviceID: id, Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}})})
		t.Cleanup(s.Close)
		return s
	}
	peer, authority := makeService("peer"), makeService("authority")
	authority.SetPeerTransport(&inProcessPeerBridge{peers: map[string]*Service{"peer": peer}, offline: map[string]bool{}}, "authority")
	scope := Scope{Kind: ScopeProject, ProjectID: "linked"}
	_, err := authority.PatchSettings(ctx, scope, "owner", SettingsPatch{DeviceMappings: &[]DeviceWorkspaceMapping{{DeviceID: "peer", WorkspacePath: dir, AllowedExecutors: []string{"lana"}, AllowTransfer: true}}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := authority.CreateTask(ctx, scope, "owner", CreateTaskRequest{Title: "CSV", Workspace: dir, DoneWhen: []DoneWhenItem{goalItem("csv"), {ID: "test", Text: "Readme exists", Check: DoneWhenCheck{Kind: "command", Command: "test -f README.md"}}}, Plan: &Plan{Nodes: []PlanNode{
		{ID: "work", Kind: "work", Title: "Export", Assignee: "lana", DeviceID: "authority", StageID: StageInProgress},
		{ID: "review", Kind: "review", Title: "Review", Assignee: "lana", DeviceID: "peer", StageID: StageReview, DependsOn: []string{"work"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForTaskState(t, authority, scope, task.ID, func(t Task) bool { return t.State.IsTerminal() || t.State == TaskNeedsInput })
	if got.State != TaskDone || got.ReviewRound != 1 || len(got.Findings) != 1 {
		t.Fatal(got.State, got.Reason, got.Decisions)
	}
	a := got.Attempts[len(got.Attempts)-1]
	again, err := authority.ReconcileRemoteAttempt(ctx, scope, task.ID, a.ID)
	if err != nil || again.ReviewRound != 1 || len(again.Findings) != 1 {
		t.Fatal(err, again.ReviewRound)
	}
}
