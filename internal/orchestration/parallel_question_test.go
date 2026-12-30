package orchestration

import (
	"context"
	"strings"
	"testing"
)

// A question about one step stays in front of the owner while the steps beside
// it, and the steps that need only those, finish.
func TestQuestionStaysWhenAnotherStepEnds(t *testing.T) {
	asked := make(chan struct{})
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("breaks", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "failed", Summary: "no"}, nil
	}))
	reg.Register(newFakeAdapter("slow", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		<-asked
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	svc := NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { svc.Close() })
	scope := Scope{Kind: ScopeProject, ProjectID: "beside"}
	node := func(id, who string, deps ...string) PlanNode {
		return PlanNode{ID: id, Title: id, Kind: "work", Role: RoleWorker, Assignee: who, Pinned: who == "breaks", StageID: StageInProgress, DependsOn: deps, ScopePaths: []string{id}}
	}
	task, err := svc.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		Title: "Beside", Brief: "x", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, DoneWhen: []DoneWhenItem{goalItem("ok")},
		Plan: &Plan{Nodes: []PlanNode{node("a", "breaks"), node("b", "slow"), node("after-b", "slow", "b"), node("c", "slow", "a", "after-b")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return hasPendingDecision(tk.Decisions, "") })
	close(asked)
	got := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.Plan.Nodes[2].State == NodePassed })
	if got.State != TaskNeedsInput || got.Reason != got.Decisions[0].Reason || len(got.Decisions) != 1 || got.Decisions[0].Status != "pending" {
		t.Fatalf("state %s reason %q decisions %+v", got.State, got.Reason, got.Decisions)
	}
	list, _, _, err := svc.store.ListEvents(t.Context(), scope.Key(), 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if strings.HasPrefix(e.Type, "question.") {
			t.Fatalf("a taken-back question left events behind: %q", e.Type)
		}
	}
}
