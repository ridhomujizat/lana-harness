package orchestration

import (
	"context"
	"testing"
	"time"
)

// "Cancel the task" on a question must also stop the steps that still run.
func TestCancelOnAQuestionStopsRunningSteps(t *testing.T) {
	stopped := make(chan struct{})
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if req.NodeID == "bad" {
			return ExecutionStatus{State: "failed", Error: "no"}, nil
		}
		<-ctx.Done()
		close(stopped)
		return ExecutionStatus{State: "canceled"}, nil
	}))
	svc := NewService(ServiceOptions{Adapters: reg, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { svc.Close() })
	scope := Scope{Kind: ScopeProject, ProjectID: "cancel"}
	step := func(id string) PlanNode {
		return PlanNode{ID: id, Title: id, Kind: "work", Role: RoleWorker, Assignee: "worker", ProfileID: "worker", Pinned: true, StageID: StageInProgress}
	}
	task, err := svc.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Two", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Plan: &Plan{Nodes: []PlanNode{step("bad"), step("long")}}})
	if err != nil {
		t.Fatal(err)
	}
	asked := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return pendingDecisionID(tk) != "" })
	var id string
	for _, d := range asked.Decisions {
		if d.Status == "pending" {
			id = d.ID
		}
	}
	got, err := svc.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: id, Response: "cancel"})
	if err != nil || got.State != TaskCanceled || got.Reason != "canceled by owner" {
		t.Fatalf("%v %s %q", err, got.State, got.Reason)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the other step went on")
	}
	for _, a := range got.Attempts {
		if a.State == "running" {
			t.Fatalf("attempt of %s still runs", a.NodeID)
		}
	}
}
