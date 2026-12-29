package orchestration

import (
	"testing"
	"time"
)

// saveOver writes a task state that a test set up by hand.
func saveOver(t *testing.T, s *Service, task *Task) {
	t.Helper()
	old := task.Revision
	task.Revision++
	if _, err := s.store.SaveTask(t.Context(), *task, old, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRetryStartsNoSecondWriter(t *testing.T) {
	g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) { select {} })
	g.start(t, []PlanNode{workStep("a")})
	g.wait(t, func(Task) bool { return g.count("a") == 1 })
	for _, actor := range []string{"lana", "owner"} {
		if _, err := g.PerformTaskAction(t.Context(), g.scope, "task", actor, TaskActionRequest{Action: "retry", NodeID: "a"}); codeOf(err) != "attempt_active" {
			t.Errorf("%s: %v", actor, err)
		}
	}
	if g.count("a") != 1 {
		t.Fatalf("a ran %d times", g.count("a"))
	}
}

// What only the owner may answer cannot be passed with a retry.
func TestAgentRetryDoesNotAnswerForTheOwner(t *testing.T) {
	for _, kind := range []string{"review_not_converging", stepStopped} {
		s, scope, task := diamond(t)
		node := "review"
		if kind == stepStopped {
			node = "c"
		}
		task.ReviewRound = maxAutoReviews
		task.Attempts[1].State = "completed"
		task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, node)].State = NodeNeedsInput
		task.State = TaskNeedsInput
		task.Decisions = []Decision{{ID: "q", TaskID: task.ID, NodeID: node, Kind: kind, Status: "pending", Choices: []string{"retry"}}}
		saveOver(t, s, &task)
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "retry", NodeID: node}); codeOf(err) != "owner_decides" {
			t.Errorf("%s: an agent retried: %v", kind, err)
		}
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "retry", NodeID: node})
		if err != nil || nodeState(got, node) != NodePending {
			t.Fatalf("%s: the owner's retry: %v", kind, err)
		}
		if kind == "review_not_converging" && got.reviewsUsed() {
			t.Error("the owner's retry allows one more review")
		}
	}
}

// The last result can come while the task is paused. Resume then ends the task.
func TestResumeEndsATaskThatFinishedInThePause(t *testing.T) {
	g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) { select {} })
	g.start(t, []PlanNode{workStep("a")})
	g.wait(t, func(Task) bool { return g.count("a") == 1 })
	cur, _ := g.store.GetTask(t.Context(), g.scope.Key(), "task")
	rev := cur.Revision
	var evs []Event
	if _, err := cur.pause("owner", "", &evs, time.Now()); err != nil {
		t.Fatal(err)
	}
	cur.Revision++
	if _, err := g.store.SaveTask(t.Context(), cur, rev, evs, nil); err != nil {
		t.Fatal(err)
	}
	g.completeAttempt(g.scope, "task", cur.Attempts[0].ID, "a", ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`), CandidateRef: "c"}, "", "")
	paused, _ := g.GetTask(t.Context(), g.scope, "task")
	if nodeState(paused, "a") != NodePassed || paused.State == TaskDone {
		t.Fatalf("a=%s task=%s", nodeState(paused, "a"), paused.State)
	}
	if _, err := g.PerformTaskAction(t.Context(), g.scope, "task", "owner", TaskActionRequest{Action: "move", StageID: StageDone}); codeOf(err) != "not_finished" {
		t.Errorf("a paused task moved to Done: %v", err)
	}
	if got := g.do(t, "resume"); got.State != TaskDone {
		t.Fatalf("after resume: %s %q", got.State, got.Reason)
	}
}

// An agent cannot end a task that still has work, and a move by the owner takes
// the same way out as the last step does.
func TestMoveToDoneEndsLikeTheLastStep(t *testing.T) {
	s, scope, task := diamond(t)
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	for i := range board.Stages {
		board.Stages[i].Gates = nil
	}
	if err := s.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: scope.ProjectID, Version: board.Version, Stages: board.Stages}, nil); err != nil {
		t.Fatal(err)
	}
	move := TaskActionRequest{Action: "move", StageID: StageDone}
	if got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", move); err == nil {
		t.Fatalf("an agent ended the task: %s", got.State)
	}
	for i := range task.Plan.Nodes {
		task.Plan.Nodes[i].State = NodePassed
	}
	for i := range task.Attempts {
		task.Attempts[i].State = "completed"
	}
	saveOver(t, s, &task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", move)
	if err != nil {
		t.Fatal(err)
	}
	if got.State == TaskDone && got.DoneAt == nil {
		t.Fatal("the end was not recorded")
	}
}

func TestRestartAsksAboutEveryUncertainAction(t *testing.T) {
	s, scope, task := diamond(t)
	for _, id := range []string{"b", "c"} {
		n := &task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, id)]
		n.SideEffectRisk, n.State = true, NodeRunning
	}
	task.Attempts = append(task.Attempts, Attempt{ID: "att-b", NodeID: "b", TaskID: task.ID, PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID()})
	saveOver(t, s, &task)
	if err := s.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(t.Context(), scope, task.ID)
	for _, id := range []string{"b", "c"} {
		if d := got.ownerQuestionAbout(id); nodeState(got, id) == NodeNeedsInput && (d == nil || d.Kind != "reconcile_uncertain") {
			t.Errorf("%s waits without a question: %+v", id, got.Decisions)
		}
	}
}

func TestRejectedTaskStaysEnded(t *testing.T) {
	hold := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "long" {
			<-hold
		}
		return passed(r)
	})
	g.start(t, []PlanNode{workStep("x"), workStep("long"), workStep("next", "long")})
	g.wait(t, func(v Task) bool { return nodeState(v, "x") == NodePassed && g.count("long") == 1 })
	time.Sleep(50 * time.Millisecond)
	cur, _ := g.store.GetTask(t.Context(), g.scope.Key(), "task")
	cur.Decisions = append(cur.Decisions, Decision{ID: "q", TaskID: "task", NodeID: "x", Kind: "review_unclear", Status: "pending", Choices: []string{"retry", "reject"}})
	cur.Plan.Nodes[0].State = NodeNeedsInput
	saveOver(t, g.Service, &cur)
	if got, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: "q", Response: "reject"}); err != nil || got.State != TaskFailed {
		t.Fatalf("%s %v", got.State, err)
	}
	close(hold)
	g.wait(t, func(v Task) bool { return nodeState(v, "long") == NodePassed })
	g.Tick(t.Context())
	time.Sleep(50 * time.Millisecond)
	if got, _ := g.GetTask(t.Context(), g.scope, "task"); got.State != TaskFailed || g.count("next") != 0 {
		t.Fatalf("%s, next ran %d times", got.State, g.count("next"))
	}
}

// A review that lost its connection is tried again. It uses up no review round.
func TestLostReviewIsTriedAgain(t *testing.T) {
	quickTransport(t, time.Millisecond)
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.Role == RoleReviewer {
			if try < maxTransportTries {
				return ExecutionStatus{State: "failed", Error: "connection reset by peer"}, nil
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok") + "\nVERDICT: APPROVED"}, nil
		}
		return passed(r)
	})
	g.tick(t, g.Service)
	review := workStep("look", "a")
	review.Kind, review.Role, review.StageID = "review", RoleReviewer, StageReview
	g.start(t, []PlanNode{workStep("a"), review})
	got := g.wait(t, over)
	if got.State != TaskDone || g.count("look") != maxTransportTries || got.ReviewRound > 1 {
		t.Fatalf("%s %q: %d reviews, round %d", got.State, got.Reason, g.count("look"), got.ReviewRound)
	}
}
