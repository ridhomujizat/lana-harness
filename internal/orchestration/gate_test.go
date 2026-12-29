package orchestration

import (
	"testing"
	"time"
)

func approvalStage() []Stage {
	return []Stage{{ID: "design", Name: "Design", Gates: []StageGate{{ID: "sign_off", Kind: "human_approval", Name: "Design sign-off", Required: true}}}}
}

func approved(node, gate, stage, ref string) Decision {
	return Decision{ID: "d-" + node + gate + ref, NodeID: node, GateID: gate, StageID: stage, Kind: "gate_approval", Status: "resolved", Resolution: "approve", CandidateRef: ref}
}

// A skipped sibling must not drop the gates of a stage that still has work.
func TestSkippedSiblingKeepsTheStageGate(t *testing.T) {
	task := Task{Plan: Plan{Nodes: []PlanNode{
		{ID: "layout", Title: "Layout", Kind: "work", StageID: "design", State: NodePassed, CandidateRef: "c1"},
	}}}
	if ok, _, _ := CheckRequiredGates(task, approvalStage()); ok {
		t.Fatal("the stage approval is missing")
	}
	task.Plan.Nodes = append(task.Plan.Nodes, PlanNode{ID: "icons", Title: "Icons", Kind: "work", StageID: "design", State: NodeSkipped})
	ok, _, details := CheckRequiredGates(task, approvalStage())
	if ok || details["gate_id"] != "sign_off" {
		t.Fatalf("a skipped sibling dropped the gate: ok=%v details=%v", ok, details)
	}
	task.Decisions = []Decision{approved("layout", "sign_off", "design", "c1")}
	if ok, reason, _ := CheckRequiredGates(task, approvalStage()); !ok {
		t.Fatalf("the matching approval must complete the task: %s", reason)
	}
	// A stage without any work left does not apply.
	task.Decisions = nil
	task.Plan.Nodes[0].State = NodeSkipped
	task.Plan.Nodes = append(task.Plan.Nodes, PlanNode{ID: "code", Title: "Code", Kind: "work", StageID: "in_progress", State: NodePassed})
	if ok, reason, _ := CheckRequiredGates(task, approvalStage()); !ok {
		t.Fatalf("a fully skipped stage has no gate: %s", reason)
	}
}

func TestStaleOrUnrelatedApprovalDoesNotPassAGate(t *testing.T) {
	task := Task{Plan: Plan{Nodes: []PlanNode{
		{ID: "layout", Title: "Layout", Kind: "work", StageID: "design", State: NodePassed, CandidateRef: "c2"},
		{ID: "code", Title: "Code", Kind: "work", StageID: "in_progress", State: NodePassed, CandidateRef: "c3"},
	}}}
	for name, d := range map[string]Decision{
		"an older candidate": approved("layout", "sign_off", "design", "c1"),
		"no candidate":       approved("layout", "sign_off", "design", ""),
		"another gate":       approved("layout", "brand", "design", "c2"),
		"another stage":      approved("code", "sign_off", "in_progress", "c3"),
	} {
		task.Decisions = []Decision{d}
		if ok, _, _ := CheckRequiredGates(task, approvalStage()); ok {
			t.Errorf("an approval of %s passed the gate", name)
		}
	}
}

// A worker that passed its own step is not an independent review.
func TestPassedWorkIsNoReview(t *testing.T) {
	stages := []Stage{{ID: "in_progress", Name: "In Progress", Gates: []StageGate{{ID: "code_review", Kind: "agent_review", Name: "Code review", Required: true}}}}
	task := Task{Plan: Plan{Nodes: []PlanNode{{ID: "code", Title: "Code", Kind: "work", StageID: "in_progress", State: NodePassed, Assignee: "a"}}}}
	if ok, _, _ := CheckRequiredGates(task, stages); ok {
		t.Fatal("the work itself counted as its review")
	}
	task.Plan.Nodes = append(task.Plan.Nodes, PlanNode{ID: "review", Title: "Review", Kind: "review", StageID: "review", State: NodePassed, Assignee: "b", DependsOn: []string{"code"}})
	task.Plan.Edges = []PlanEdge{{From: "code", To: "review"}}
	if ok, reason, _ := CheckRequiredGates(task, stages); !ok {
		t.Fatalf("a review of all the work of the stage counts: %s", reason)
	}
}

func TestStageApprovalOnTheRealCompletionPath(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), nil))
	s := newTaskActionService(t, reg, false)
	scope := taskActionScope(t, s)
	board, err := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	board.Stages[1].Gates = []StageGate{{ID: "sign_off", Kind: "human_approval", Name: "Sign-off", Required: true}}
	board.Stages[2].Gates = nil
	if err := s.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: scope.ProjectID, Version: board.Version, Stages: board.Stages}, nil); err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, BoardID: board.ID, State: TaskRunning, StageID: StageInProgress,
		Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w", Kind: "work", Title: "work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning},
			{ID: "x", Kind: "work", Title: "extra", StageID: StageInProgress, State: NodeSkipped},
		}},
		Attempts: []Attempt{{ID: "a1", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", StartedAt: time.Now()}},
	}
	saveReviewB(t, s, task)
	for range 3 { // The same result can arrive more than once.
		s.completeAttempt(scope, "task", "a1", "w", ExecutionStatus{State: "completed", Summary: "done", CandidateRef: "c1"}, "", "")
	}
	got, _ := s.GetTask(t.Context(), scope, "task")
	if got.State != TaskNeedsInput || len(got.Decisions) != 1 {
		t.Fatalf("state=%s decisions=%d", got.State, len(got.Decisions))
	}
	d := got.Decisions[0]
	if d.GateID != "sign_off" || d.StageID != StageInProgress || d.CandidateRef != "c1" {
		t.Fatalf("the decision is not bound to its gate: %+v", d)
	}
	done, err := s.ResolveDecision(t.Context(), scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"})
	if err != nil || done.State != TaskDone {
		t.Fatalf("err=%v state=%s reason=%s", err, done.State, done.Reason)
	}
}
