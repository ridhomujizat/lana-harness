package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// workersOf lets an agent work in a stage.
func workersOf(stage, agent string) map[string]*RolePolicy {
	return map[string]*RolePolicy{RoleWorker: {StageID: stage, Role: RoleWorker, Mode: StagePolicyLeadChooses, Choices: []StageChoice{{ID: agent, ProfileID: agent}}}}
}

func TestDesignApprovalHoldsTheNextStep(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	notes := map[string]string{}
	fake := newFakeAdapter("maker", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		ran = append(ran, r.NodeID)
		notes[r.NodeID] = r.PriorDiagnostic
		n := len(ran)
		mu.Unlock()
		if r.Role == RoleReviewer {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "looks right")}, nil
		}
		err := os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte(strings.Repeat("x", n)), 0o600)
		return ExecutionStatus{State: "completed", Summary: "done"}, err
	})
	reg := NewAdapterRegistry()
	reg.Register(fake)
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	board, err := s.CreateBoard(t.Context(), scope.ProjectID, "owner", CreateBoardRequest{Name: "Design first", Mode: "draft", Stages: []Stage{
		{ID: "todo", Name: "Todo", Kind: StageTodo},
		{ID: "design", Name: "Design", Kind: "custom", Order: 1, RolePolicies: workersOf("design", "maker"), Gates: []StageGate{{ID: "look", Kind: "human_approval", Name: "Owner likes the design", Required: true}}},
		{ID: "code", Name: "Code", Kind: StageInProgress, Order: 2, RolePolicies: workersOf("code", "maker")},
		{ID: "need_you", Name: "Need You", Kind: StageNeedYou, Order: 3},
		{ID: "done", Name: "Done", Kind: StageDone, Order: 4},
	}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		BoardID: board.ID, Title: "Page", Brief: "Design and build a page", Coordinator: "maker", Autonomy: AutonomyAuto, Workspace: initTempGitRepo(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	pending := func(v Task) *Decision {
		for i, d := range v.Decisions {
			if d.Status == "pending" && d.Kind == "gate_approval" {
				return &v.Decisions[i]
			}
		}
		return nil
	}
	answer := func(v Task, response, comment string) {
		t.Helper()
		if _, err := s.ResolveDecision(t.Context(), scope, v.ID, "owner", ResolveDecisionRequest{DecisionID: pending(v).ID, Response: response, Comment: comment}); err != nil {
			t.Fatal(err)
		}
	}
	first := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return pending(v) != nil })
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if strings.Join(ran, ",") != "design" || first.State != TaskNeedsInput || first.StageID != "need_you" {
		t.Fatalf("ran %v, state %s, stage %s", ran, first.State, first.StageID)
	}
	mu.Unlock()

	answer(first, "reject", "Use a larger title")
	second := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { d := pending(v); return d != nil && d.ID != pending(first).ID })
	mu.Lock()
	if strings.Join(ran, ",") != "design,design" || !strings.Contains(notes["design"], "Use a larger title") {
		t.Fatalf("ran %v, note %q", ran, notes["design"])
	}
	mu.Unlock()

	answer(second, "approve", "")
	done := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone || v.State == TaskFailed || pending(v) != nil })
	if done.State != TaskDone {
		t.Fatalf("state %s: %s", done.State, done.Reason)
	}
}
