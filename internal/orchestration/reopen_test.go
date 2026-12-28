package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestReopenDoneTask(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	reg := NewAdapterRegistry()
	var workCalls, reviewCalls atomic.Int32
	var mu sync.Mutex
	var workPrompts []string

	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := workCalls.Add(1)
		mu.Lock()
		workPrompts = append(workPrompts, req.Instructions+"\n"+req.PriorDiagnostic)
		mu.Unlock()
		if n == 2 {
			// The reopened step continues from the earlier result, not from HEAD.
			if prev, err := os.ReadFile(filepath.Join(req.WorktreePath, "out.txt")); err != nil || string(prev) != "run-1\n" {
				return ExecutionStatus{}, fmt.Errorf("earlier result missing: %q %v", prev, err)
			}
		}
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "out.txt"), []byte(fmt.Sprintf("run-%d\n", n)), 0o644); err != nil {
			return ExecutionStatus{}, err
		}
		if err := os.WriteFile(filepath.Join(req.EvidenceDir, fmt.Sprintf("shot-%d.png", n)), proofPNG(), 0o600); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: fmt.Sprintf("work run %d", n)}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := reviewCalls.Add(1)
		if n == 1 {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "round 1 ok", Finding{
				Kind:  "note",
				Title: "old note from rev 1",
			})}, nil
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", fmt.Sprintf("round %d ok", n))}, nil
	}))

	s := proofSvc(t, reg)
	// A Done task of a project gets a follow-up instead (followup_test.go).
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "reopen-done"}
	plan := &Plan{
		Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker", RetryLimit: 1},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
		},
		Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}},
	}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:     "Reopen done task",
		Brief:     "Produce output",
		Workspace: dir,
		Autonomy:  AutonomyAuto,
		DoneWhen: []DoneWhenItem{
			{ID: "dw-cmd", Text: "Output exists", Check: DoneWhenCheck{Kind: "command", Command: "test -s out.txt"}},
			{ID: "dw-rev", Text: "Output looks good", Check: DoneWhenCheck{Kind: "review"}},
		},
		EvidenceRequests: []EvidenceRequest{
			{ID: "shot", Kind: "image", Description: "Result screenshot", NodeID: "w", Required: true},
		},
		Plan: plan,
	})
	if err != nil {
		t.Fatal(err)
	}
	done1 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone })
	if workCalls.Load() != 1 || reviewCalls.Load() != 1 || done1.ReviewRound != 1 || len(done1.Findings) != 1 {
		t.Fatalf("first run: work=%d rev=%d round=%d findings=%+v", workCalls.Load(), reviewCalls.Load(), done1.ReviewRound, done1.Findings)
	}
	oldWorkRef := done1.Plan.Nodes[0].CandidateRef
	oldEvidenceIDs := make([]string, 0, len(done1.Evidence))
	for _, ev := range done1.Evidence {
		oldEvidenceIDs = append(oldEvidenceIDs, ev.ID)
	}

	// Reopen without node_id and with a reason (same shape as web UI + optional reason).
	reopened, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		Action: "reopen",
		Reason: "also handle empty input",
	})
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	if reopened.PlanRevision != done1.PlanRevision+1 {
		t.Fatalf("plan_revision = %d, want %d", reopened.PlanRevision, done1.PlanRevision+1)
	}

	done2 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
		return v.State == TaskDone && v.Revision > reopened.Revision
	})
	if workCalls.Load() != 2 || reviewCalls.Load() != 2 {
		t.Fatalf("expected second run of work & review, got work=%d rev=%d", workCalls.Load(), reviewCalls.Load())
	}
	if done2.Plan.Nodes[0].CandidateRef == "" || done2.Plan.Nodes[0].CandidateRef == oldWorkRef {
		t.Fatalf("expected new candidate ref after reopen, old=%q new=%q", oldWorkRef, done2.Plan.Nodes[0].CandidateRef)
	}
	if done2.ReviewRound != 1 {
		t.Fatalf("expected review_round to start fresh and reach 1, got %d", done2.ReviewRound)
	}
	for _, f := range done2.Findings {
		if f.Title == "old note from rev 1" {
			t.Fatalf("old finding leaked into reopened revision: %+v", done2.Findings)
		}
	}
	// Every old evidence item must now be outdated.
	for _, ev := range done2.Evidence {
		if slices.Contains(oldEvidenceIDs, ev.ID) && ev.Status != "outdated" {
			t.Fatalf("old evidence %s stayed %q, want outdated", ev.ID, ev.Status)
		}
	}
	// Worker prompt on run 2 must receive the reopen reason.
	mu.Lock()
	secondPrompt := workPrompts[1]
	mu.Unlock()
	if !strings.Contains(secondPrompt, "also handle empty input") {
		t.Fatalf("reopen reason missing from worker prompt: %q", secondPrompt)
	}
	// Earlier outcome must stay in history (events & attempts).
	events, _, _, err := s.ListEvents(ctx, scope, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	foundReopenEvent := false
	for _, ev := range events {
		if ev.Type == "task.reopened" && ev.Data["prior_outcome"] == "completed" {
			foundReopenEvent = true
		}
	}
	if !foundReopenEvent {
		t.Fatalf("expected task.reopened event retaining prior_outcome=completed, events=%+v", events)
	}
	if len(done2.Attempts) < 4 {
		t.Fatalf("expected prior attempts retained in history, got %d", len(done2.Attempts))
	}
}

func TestReopenWaivedEvidenceAndAcceptedDoneWhenOpenAgain(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	var workCalls, reviewCalls atomic.Int32
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := workCalls.Add(1)
		if n >= 3 {
			// After reopen, produce real proof so the task can finish.
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0o600); err != nil {
				return ExecutionStatus{}, err
			}
		}
		return ExecutionStatus{State: "completed", CandidateRef: fmt.Sprintf("cand-%d", n), Summary: "work"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		reviewCalls.Add(1)
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
	}))

	s := proofSvc(t, reg)
	// A Done task of a project gets a follow-up instead (followup_test.go).
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "reopen-waive"}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:    "Waived proof",
		Brief:    "Work",
		Autonomy: AutonomyAuto,
		DoneWhen: []DoneWhenItem{
			{ID: "dw-proof", Text: "Proof attached", Check: DoneWhenCheck{Kind: "evidence", RequestID: "shot"}},
			{ID: "dw-rev", Text: "Reviewed", Check: DoneWhenCheck{Kind: "review"}},
		},
		EvidenceRequests: []EvidenceRequest{
			{ID: "shot", Kind: "image", Description: "Screenshot", NodeID: "w", Required: true},
		},
		Plan: proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	needs := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	dec := needs.Decisions[len(needs.Decisions)-1]
	if dec.Kind != "evidence_missing" {
		t.Fatalf("expected evidence_missing, got %+v", dec)
	}
	if _, err := s.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: dec.ID, Response: "waive", Comment: "skip once"}); err != nil {
		t.Fatal(err)
	}
	done1 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone })

	// Stop auto-exec right before reopen so we can inspect the exact reopened state
	// and prove it cannot finish on the old waived evidence or old Done when results.
	s.wg.Wait()
	s.disableAutoExec = true
	reopened, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "reopen"})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	for _, ev := range reopened.Evidence {
		if ev.Status != "outdated" {
			t.Fatalf("expected waived evidence %s to become outdated, got %s", ev.ID, ev.Status)
		}
	}
	for _, dw := range reopened.DoneWhen {
		if dw.Status != "open" || dw.CandidateRef != "" {
			t.Fatalf("expected DoneWhen %s to be open again, got %+v", dw.ID, dw)
		}
	}
	if _, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "move", StageID: StageDone}); !errors.Is(err, ErrGatePending) {
		t.Fatalf("expected move to done to fail on reopened task, got %v", err)
	}

	// Re-enable execution and let the reopened task run to done on fresh proof.
	s.disableAutoExec = false
	s.DispatchReadyNodes(ctx, scope, task.ID)
	done2 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone && v.Revision > done1.Revision })
	if workCalls.Load() < 3 || reviewCalls.Load() != 2 || !done2.EvidenceSatisfied("shot", done2.Plan.Nodes[0].CandidateRef) {
		t.Fatalf("expected fresh evidence & review: work=%d rev=%d ev=%+v", workCalls.Load(), reviewCalls.Load(), done2.Evidence)
	}
}

func TestReopenFailedTask(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	var workCalls, reviewCalls atomic.Int32
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		n := workCalls.Add(1)
		return ExecutionStatus{State: "completed", CandidateRef: fmt.Sprintf("cand-%d", n), Summary: "work"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := reviewCalls.Add(1)
		if n == 1 {
			return ExecutionStatus{State: "completed", Summary: "not clear at all"}, nil
		}
		if n == 2 {
			return ExecutionStatus{State: "completed", Summary: "still unclear"}, nil
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "looks good now")}, nil
	}))

	s := proofSvc(t, reg)
	scope := Scope{Kind: ScopeProject, ProjectID: "reopen-failed"}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:    "Failed review",
		Brief:    "Work",
		Autonomy: AutonomyAuto,
		Plan:     proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Make it fail by rejecting the review_unclear decision (which sets review node to NodeFailed and task to TaskFailed).
	needs := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	dec := needs.Decisions[len(needs.Decisions)-1]
	// Legacy unclear review has reject choice; structured review_unclear has retry/cancel.
	// Force a failed task directly through ResolveDecision if reject is available, else mark task failed with a failed review node.
	if slices.Contains(dec.Choices, "reject") {
		if _, err := s.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: dec.ID, Response: "reject", Comment: "broken"}); err != nil {
			t.Fatal(err)
		}
	} else {
		needs.Plan.Nodes[1].State = NodeFailed
		needs.Plan.Nodes[1].Reason = "failed review"
		needs.State = TaskFailed
		needs.Outcome = "failed"
		needs.Revision++
		if _, err := s.store.SaveTask(ctx, needs, needs.Revision-1, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	failedTask, err := s.GetTask(ctx, scope, task.ID)
	if err != nil || failedTask.State != TaskFailed {
		t.Fatalf("expected failed task, got state=%s err=%v", failedTask.State, err)
	}
	if _, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "reopen", Reason: "try again cleanly"}); err != nil {
		t.Fatalf("reopen failed task: %v", err)
	}
	done := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone })
	if workCalls.Load() < 2 || reviewCalls.Load() < 3 {
		t.Fatalf("expected failed task to rerun work and review, work=%d rev=%d state=%s", workCalls.Load(), reviewCalls.Load(), done.State)
	}
	if done.Plan.Nodes[0].State != NodePassed || done.Plan.Nodes[1].State != NodePassed {
		t.Fatalf("expected both nodes passed after reopen, got %+v", done.Plan.Nodes)
	}
}

func TestReopenParallelWorkersAndWithNodeID(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	counts := map[string]*atomic.Int32{
		"setup": {},
		"w1":    {},
		"w2":    {},
		"chk":   {},
		"rev":   {},
	}
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := counts[req.NodeID].Add(1)
		if err := os.WriteFile(filepath.Join(req.EvidenceDir, fmt.Sprintf("%s-%d.log", req.NodeID, n)), []byte("proof "+req.NodeID), 0o600); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", CandidateRef: fmt.Sprintf("%s-c%d", req.NodeID, n), Summary: "done " + req.NodeID}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := counts[req.NodeID].Add(1)
		if req.NodeID == "chk" {
			return ExecutionStatus{State: "completed", CandidateRef: fmt.Sprintf("chk-c%d", n), Summary: "check ok"}, nil
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "reviewed parallel")}, nil
	}))

	s := proofSvc(t, reg)
	// A Done task of a project gets a follow-up instead (followup_test.go).
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "reopen-parallel"}
	plan := &Plan{
		Nodes: []PlanNode{
			{ID: "setup", Title: "Setup", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker"},
			{ID: "w1", Title: "Worker 1", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker", DependsOn: []string{"setup"}},
			{ID: "w2", Title: "Worker 2", Kind: "work", Role: RoleWorker, StageID: StageInProgress, State: NodePending, Assignee: "worker", DependsOn: []string{"setup"}},
			{ID: "chk", Title: "Check", Kind: "check", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w1", "w2"}},
			{ID: "rev", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"chk"}},
		},
		Edges: []PlanEdge{
			{From: "setup", To: "w1", Kind: EdgeOrder},
			{From: "setup", To: "w2", Kind: EdgeOrder},
			{From: "w1", To: "chk", Kind: EdgeOrder},
			{From: "w2", To: "chk", Kind: EdgeOrder},
			{From: "chk", To: "rev", Kind: EdgeOrder},
		},
	}
	task, err := s.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:    "Parallel workers",
		Brief:    "Run w1 and w2",
		Autonomy: AutonomyAuto,
		DoneWhen: []DoneWhenItem{
			{ID: "dw-setup", Text: "Setup ok", NodeID: "setup", Check: DoneWhenCheck{Kind: "review"}},
			{ID: "dw-w1", Text: "W1 ok", NodeID: "w1", Check: DoneWhenCheck{Kind: "review"}},
			{ID: "dw-w2", Text: "W2 ok", NodeID: "w2", Check: DoneWhenCheck{Kind: "review"}},
		},
		Plan: plan,
	})
	if err != nil {
		t.Fatal(err)
	}
	done1 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone })
	if counts["setup"].Load() != 1 || counts["w1"].Load() != 1 || counts["w2"].Load() != 1 || counts["chk"].Load() != 1 || counts["rev"].Load() != 1 {
		t.Fatalf("unexpected initial counts: setup=%d w1=%d w2=%d chk=%d rev=%d",
			counts["setup"].Load(), counts["w1"].Load(), counts["w2"].Load(), counts["chk"].Load(), counts["rev"].Load())
	}

	// Reopen without node_id: setup stays passed (w1 & w2 depend on it); w1, w2, chk, rev rerun.
	s.wg.Wait()
	s.disableAutoExec = true
	reopened, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "reopen"})
	if err != nil {
		t.Fatalf("reopen parallel: %v", err)
	}
	stateByID := map[string]NodeState{}
	for _, n := range reopened.Plan.Nodes {
		stateByID[n.ID] = n.State
	}
	if stateByID["setup"] != NodePassed || stateByID["w1"] != NodePending || stateByID["w2"] != NodePending || stateByID["chk"] != NodePending || stateByID["rev"] != NodePending {
		t.Fatalf("unexpected reopened node states: %+v", stateByID)
	}
	// setup's evidence & DoneWhen stay valid/met; w1 and w2 become outdated/open.
	for _, ev := range reopened.Evidence {
		if ev.NodeID == "setup" && ev.Status != "valid" {
			t.Fatalf("setup evidence should stay valid, got %+v", ev)
		}
		if (ev.NodeID == "w1" || ev.NodeID == "w2") && ev.Status != "outdated" {
			t.Fatalf("leaf work evidence %s should be outdated, got %+v", ev.NodeID, ev)
		}
	}
	dwStatus := map[string]string{}
	for _, dw := range reopened.DoneWhen {
		dwStatus[dw.ID] = dw.Status
	}
	if dwStatus["dw-setup"] != "met" || dwStatus["dw-w1"] != "open" || dwStatus["dw-w2"] != "open" {
		t.Fatalf("unexpected DoneWhen statuses after reopen: %+v", dwStatus)
	}

	s.disableAutoExec = false
	s.DispatchReadyNodes(ctx, scope, task.ID)
	done2 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone && v.Revision > done1.Revision })
	if counts["setup"].Load() != 1 || counts["w1"].Load() != 2 || counts["w2"].Load() != 2 || counts["chk"].Load() != 2 || counts["rev"].Load() != 2 {
		t.Fatalf("unexpected counts after reopen without node_id: setup=%d w1=%d w2=%d chk=%d rev=%d",
			counts["setup"].Load(), counts["w1"].Load(), counts["w2"].Load(), counts["chk"].Load(), counts["rev"].Load())
	}

	// Reopen WITH node_id="w1": only w1 and its dependents (chk, rev) rerun; setup and w2 stay passed.
	if _, err := s.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "reopen", NodeID: "w1"}); err != nil {
		t.Fatalf("reopen node w1: %v", err)
	}
	done3 := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone && v.Revision > done2.Revision })
	if done3.PlanRevision != done2.PlanRevision+1 {
		t.Fatalf("plan_revision = %d, want %d", done3.PlanRevision, done2.PlanRevision+1)
	}
	if counts["setup"].Load() != 1 || counts["w1"].Load() != 3 || counts["w2"].Load() != 2 || counts["chk"].Load() != 3 || counts["rev"].Load() != 3 {
		t.Fatalf("unexpected counts after reopen with node_id=w1: setup=%d w1=%d w2=%d chk=%d rev=%d",
			counts["setup"].Load(), counts["w1"].Load(), counts["w2"].Load(), counts["chk"].Load(), counts["rev"].Load())
	}
}

func TestReopenAfterServiceRestart(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	evHome := t.TempDir()
	dir := initTempGitRepo(t)
	var workCalls, reviewCalls atomic.Int32
	var mu sync.Mutex
	var prompts []string

	makeReg := func() *AdapterRegistry {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := workCalls.Add(1)
			mu.Lock()
			prompts = append(prompts, req.PriorDiagnostic)
			mu.Unlock()
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "restart.txt"), []byte(fmt.Sprintf("v%d", n)), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: fmt.Sprintf("v%d", n)}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			reviewCalls.Add(1)
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "verified")}, nil
		}))
		return reg
	}

	svc1 := NewService(ServiceOptions{
		Store:        store,
		EvidenceHome: evHome,
		Adapters:     makeReg(),
		Admission:    NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	// A Done task of a project gets a follow-up instead (followup_test.go).
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "reopen-restart"}
	task, err := svc1.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:     "Restart reopen",
		Brief:     "Write restart.txt",
		Workspace: dir,
		Autonomy:  AutonomyAuto,
		Plan:      proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	done1 := waitForTaskState(t, svc1, scope, task.ID, func(v Task) bool { return v.State == TaskDone })
	svc1.Close()

	// Fresh service instance backed by the same persisted store.
	svc2 := NewService(ServiceOptions{
		Store:        store,
		EvidenceHome: evHome,
		Adapters:     makeReg(),
		Admission:    NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc2.Close()
	if err := svc2.ReconcileOnStartup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		Action: "reopen",
		Reason: "re-verify after restart",
	}); err != nil {
		t.Fatalf("reopen after restart: %v", err)
	}
	done2 := waitForTaskState(t, svc2, scope, task.ID, func(v Task) bool { return v.State == TaskDone && v.Revision > done1.Revision })
	if workCalls.Load() != 2 || reviewCalls.Load() != 2 || done2.PlanRevision != 2 {
		t.Fatalf("work=%d rev=%d plan_rev=%d", workCalls.Load(), reviewCalls.Load(), done2.PlanRevision)
	}
	mu.Lock()
	gotPrompt := prompts[1]
	mu.Unlock()
	if !strings.Contains(gotPrompt, "re-verify after restart") {
		t.Fatalf("expected reopen reason after restart, got %q", gotPrompt)
	}
}

func TestReopenManualAskFirstTask(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	evHome := t.TempDir()
	var workCalls, reviewCalls atomic.Int32
	var mu sync.Mutex
	var prompts []string

	makeReg := func() *AdapterRegistry {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			n := workCalls.Add(1)
			mu.Lock()
			prompts = append(prompts, req.PriorDiagnostic)
			mu.Unlock()
			return ExecutionStatus{State: "completed", CandidateRef: fmt.Sprintf("manual-%d", n), Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			reviewCalls.Add(1)
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
		}))
		return reg
	}

	svc1 := NewService(ServiceOptions{
		Store:        store,
		EvidenceHome: evHome,
		Adapters:     makeReg(),
		Admission:    NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	// A Done task of a project gets a follow-up instead (followup_test.go).
	scope := Scope{Kind: ScopeWorkbench, SpaceID: "reopen-manual"}
	task, err := svc1.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:    "Manual task",
		Brief:    "Do manual work",
		Autonomy: AutonomyAskFirst,
		Plan:     proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.State != TaskNeedsInput || len(task.Decisions) == 0 {
		t.Fatalf("expected ask_first plan_approval, got state=%s decisions=%+v", task.State, task.Decisions)
	}
	if _, err := svc1.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
		DecisionID: task.Decisions[0].ID,
		Response:   "approve",
	}); err != nil {
		t.Fatal(err)
	}
	done1 := waitForTaskState(t, svc1, scope, task.ID, func(v Task) bool { return v.State == TaskDone })
	if workCalls.Load() != 1 || reviewCalls.Load() != 1 {
		t.Fatalf("first run: work=%d rev=%d", workCalls.Load(), reviewCalls.Load())
	}

	// Reopen the manual (Ask first) task: must NOT auto-start; must wait in todo with steps pending.
	reopened, err := svc1.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		Action: "reopen",
		Reason: "manual follow-up",
	})
	if err != nil {
		t.Fatalf("reopen ask_first: %v", err)
	}
	if reopened.State != TaskTodo || reopened.StageID != StageTodo {
		t.Fatalf("ask_first reopen should wait in todo, got state=%s stage=%s", reopened.State, reopened.StageID)
	}
	if !slices.Contains(reopened.AllowedActions, "start") {
		t.Fatalf("expected start in allowed_actions, got %+v", reopened.AllowedActions)
	}
	if reopened.Plan.Nodes[0].State != NodePending || reopened.Plan.Nodes[1].State != NodePending {
		t.Fatalf("expected nodes pending after reopen, got %+v", reopened.Plan.Nodes)
	}
	// Pumping queued tasks must NOT start a manual task in todo.
	svc1.PumpQueuedTasks(ctx)
	svc1.wg.Wait()
	if workCalls.Load() != 1 || reviewCalls.Load() != 1 {
		t.Fatalf("ask_first reopened task must not start automatically: work=%d rev=%d", workCalls.Load(), reviewCalls.Load())
	}
	// Moving directly to done on the old result must be rejected.
	if _, err := svc1.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "move", StageID: StageDone}); !errors.Is(err, ErrGatePending) {
		t.Fatalf("expected ErrGatePending moving reopened task to done, got %v", err)
	}
	svc1.Close()

	// Restart service before clicking Start to prove the reopen state & reason survive restart.
	svc2 := NewService(ServiceOptions{
		Store:        store,
		EvidenceHome: evHome,
		Adapters:     makeReg(),
		Admission:    NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc2.Close()
	if err := svc2.ReconcileOnStartup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{Action: "start"}); err != nil {
		t.Fatalf("start reopened manual task: %v", err)
	}
	done2 := waitForTaskState(t, svc2, scope, task.ID, func(v Task) bool { return v.State == TaskDone && v.Revision > done1.Revision })
	if workCalls.Load() != 2 || reviewCalls.Load() != 2 || done2.PlanRevision != 2 {
		t.Fatalf("expected manual task to finish after start: work=%d rev=%d plan_rev=%d", workCalls.Load(), reviewCalls.Load(), done2.PlanRevision)
	}
	mu.Lock()
	gotPrompt := prompts[1]
	mu.Unlock()
	if !strings.Contains(gotPrompt, "manual follow-up") {
		t.Fatalf("expected reopen reason to survive restart before start, got %q", gotPrompt)
	}
}
