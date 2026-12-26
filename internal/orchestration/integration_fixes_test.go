package orchestration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOwnerAcceptanceAndTaskEnding(t *testing.T) {
	t.Run("accept_runs_git_finalization_and_idempotent", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("w1", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "a.txt"), []byte("from w1\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "w1 done"}, nil
		}))
		reg.Register(newFakeAdapter("w2", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "b.txt"), []byte("from w2\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "w2 done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "still open", Finding{
				Kind:    "bug",
				Title:   "open blocker",
				File:    "a.txt",
				Line:    1,
				Trigger: "read a.txt",
			})}, nil
		}))
		svc := NewService(ServiceOptions{
			Adapters:  reg,
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
		})
		defer svc.Close()

		scope := Scope{Kind: ScopeProject, ProjectID: "accept-git"}
		if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
			Git: &GitPolicy{IsolateWorktrees: true, AutoCommit: true, DirectIntegrate: true, RequireAuthority: true},
		}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Parallel accept git",
			Brief:     "Deliver both files",
			Workspace: dir,
			Autonomy:  AutonomyAuto,
			DoneWhen:  []DoneWhenItem{goalItem("both")},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w1", Title: "W1", Kind: "work", Role: RoleWorker, Assignee: "w1", StageID: StageInProgress, RetryLimit: 1},
					{ID: "w2", Title: "W2", Kind: "work", Role: RoleWorker, Assignee: "w2", StageID: StageInProgress, RetryLimit: 1},
					{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w1", "w2"}, Checks: []StageGate{{ID: "code_review", Kind: "agent_review", Name: "Code review", Required: true}}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "review_not_converging")
		})
		dec := needs.Decisions[len(needs.Decisions)-1]
		got, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			CommandID:  "accept-once",
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil {
			t.Fatalf("ResolveDecision accept: %v", err)
		}
		if got.State != TaskDone || got.Outcome != "accepted" {
			t.Fatalf("expected TaskDone accepted, got state=%s outcome=%s reason=%q", got.State, got.Outcome, got.Reason)
		}
		if got.DoneWhen[0].Status != "accepted" {
			t.Fatalf("expected DoneWhen accepted, got %+v", got.DoneWhen)
		}
		if len(got.Findings) == 0 || got.Findings[0].Status != "dismissed" {
			t.Fatalf("expected blocker dismissed, got %+v", got.Findings)
		}
		// Verify owner satisfied the review step's agent_review gate for that candidate.
		if !gateSatisfied(got, "r", dec.CandidateRef, StageGate{ID: "code_review", Kind: "agent_review", Required: true}) {
			t.Fatalf("expected agent_review gate on r to be satisfied by owner, checks=%+v", got.Checks)
		}
		// Verify Git finalization integrated both parallel files into main repo.
		if _, err := os.Stat(filepath.Join(dir, "a.txt")); err != nil {
			t.Fatalf("expected a.txt integrated into repo: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
			t.Fatalf("expected b.txt integrated into repo: %v", err)
		}
		// Second identical response must not run Git again.
		again, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			CommandID:  "accept-once",
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil || again.State != TaskDone {
			t.Fatalf("idempotent replay failed: %v %s", err, again.State)
		}
		if _, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		}); !errors.Is(err, ErrAlreadyResolved) {
			t.Fatalf("expected ErrAlreadyResolved on second resolve, got %v", err)
		}
		evs, _, _, err := svc.ListEvents(ctx, scope, 0, 200)
		if err != nil {
			t.Fatal(err)
		}
		var integratedCount, completedCount int
		for _, ev := range evs {
			if ev.TaskID != task.ID {
				continue
			}
			if ev.Type == "git.integrated" {
				integratedCount++
			}
			if ev.Type == "task.completed" {
				completedCount++
			}
		}
		if integratedCount != 1 || completedCount != 1 {
			t.Fatalf("expected exactly 1 git.integrated and 1 task.completed event, got integrated=%d completed=%d", integratedCount, completedCount)
		}
	})

	t.Run("accept_advances_pending_step", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		var w2Calls, r2Calls atomic.Int32
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("w1", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: writeCandidate(req, 1)}, nil
		}))
		reg.Register(newFakeAdapter("w2", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			w2Calls.Add(1)
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "step2.txt"), []byte("step2\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "step2 done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if req.NodeID == "r2" {
				r2Calls.Add(1)
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "r2 ok")}, nil
			}
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "r1 rejected")}, nil
		}))
		svc := NewService(ServiceOptions{
			Adapters:  reg,
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
		})
		defer svc.Close()

		scope := Scope{Kind: ScopeProject, ProjectID: "accept-advance"}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Multi stage accept",
			Brief:     "Two stages",
			Workspace: dir,
			Autonomy:  AutonomyAuto,
			DoneWhen:  []DoneWhenItem{goalItem("g1")},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w1", Title: "W1", Kind: "work", Role: RoleWorker, Assignee: "w1", StageID: StageInProgress, RetryLimit: 1},
					{ID: "r1", Title: "Review 1", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w1"}},
					{ID: "w2", Title: "W2", Kind: "work", Role: RoleWorker, Assignee: "w2", StageID: StageInProgress, DependsOn: []string{"r1"}},
					{ID: "r2", Title: "Review 2", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w2"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "review_not_converging")
		})
		dec := needs.Decisions[len(needs.Decisions)-1]
		if _, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		}); err != nil {
			t.Fatal(err)
		}
		done := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskDone })
		if w2Calls.Load() != 1 || r2Calls.Load() != 1 || done.Outcome != "accepted" {
			t.Fatalf("expected pending steps w2/r2 to run after accepting r1, got w2=%d r2=%d outcome=%s", w2Calls.Load(), r2Calls.Load(), done.Outcome)
		}
	})

	t.Run("accept_enforces_human_gate_then_runs_git", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "gated.txt"), []byte("ok\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "not met")}, nil
		}))
		svc := NewService(ServiceOptions{
			Adapters:  reg,
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
		})
		defer svc.Close()

		scope := Scope{Kind: ScopeProject, ProjectID: "accept-gate"}
		board, err := svc.CreateBoard(ctx, scope.ProjectID, "owner", CreateBoardRequest{
			Name: "Gated",
			Stages: []Stage{
				{ID: StageTodo, Name: "Todo", Kind: StageTodo, Order: 0},
				{ID: StageInProgress, Name: "In Progress", Kind: StageInProgress, Order: 1},
				{ID: StageReview, Name: "Review", Kind: StageReview, Order: 2, Gates: []StageGate{{ID: "independent_review", Kind: "agent_review", Name: "Independent review", Required: true}}},
				{ID: StageNeedYou, Name: "Need You", Kind: StageNeedYou, Order: 3, Gates: []StageGate{{ID: "owner_signoff", Kind: "human_approval", Name: "Owner signoff", Required: true}}},
				{ID: StageDone, Name: "Done", Kind: StageDone, Order: 4},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
			Git: &GitPolicy{IsolateWorktrees: true, AutoCommit: true, DirectIntegrate: true, RequireAuthority: true},
		}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Gated accept",
			Brief:     "Require signoff",
			BoardID:   board.ID,
			Workspace: dir,
			Autonomy:  AutonomyAuto,
			DoneWhen:  []DoneWhenItem{goalItem("g")},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress, RetryLimit: 1},
					{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "review_not_converging")
		})
		dec := needs.Decisions[len(needs.Decisions)-1]
		afterAccept, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil {
			t.Fatal(err)
		}
		if afterAccept.State != TaskNeedsInput || !hasPendingDecision(afterAccept.Decisions, "gate_approval") {
			t.Fatalf("expected human_approval gate to block TaskDone after accept, got state=%s decs=%+v", afterAccept.State, afterAccept.Decisions)
		}
		if _, err := os.Stat(filepath.Join(dir, "gated.txt")); !os.IsNotExist(err) {
			t.Fatalf("git integration must not run before human_approval gate passes")
		}
		gateDec := afterAccept.Decisions[len(afterAccept.Decisions)-1]
		done, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: gateDec.ID,
			Response:   "approve",
		})
		if err != nil {
			t.Fatal(err)
		}
		if done.State != TaskDone || done.Outcome != "accepted" {
			t.Fatalf("expected TaskDone accepted after gate_approval, got state=%s outcome=%s", done.State, done.Outcome)
		}
		if _, err := os.Stat(filepath.Join(dir, "gated.txt")); err != nil {
			t.Fatalf("expected gated.txt integrated after gate_approval: %v", err)
		}
	})

	t.Run("accept_git_error_creates_git_integration_decision", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("worker change\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "not met")}, nil
		}))
		svc := NewService(ServiceOptions{
			Adapters:  reg,
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
		})
		defer svc.Close()

		scope := Scope{Kind: ScopeProject, ProjectID: "accept-git-err"}
		if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
			Git: &GitPolicy{IsolateWorktrees: true, DirectIntegrate: true, RequireAuthority: true},
		}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Accept git failure",
			Brief:     "Conflict blocks merge",
			Workspace: dir,
			Autonomy:  AutonomyAuto,
			DoneWhen:  []DoneWhenItem{goalItem("g")},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress, RetryLimit: 1},
					{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "review_not_converging")
		})
		// Introduce a conflicting change in the main workspace so DirectIntegrate fails.
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("owner conflicting edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dec := needs.Decisions[len(needs.Decisions)-1]
		got, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil {
			t.Fatalf("ResolveDecision should record git_integration decision instead of returning error: %v", err)
		}
		if got.State != TaskNeedsInput || !hasPendingDecision(got.Decisions, "git_integration") {
			t.Fatalf("expected git_integration decision, got state=%s decs=%+v", got.State, got.Decisions)
		}

		// Once the conflict is gone, "retry" repeats only the Git step: the owner
		// already accepted the result, so no agent runs again.
		if err := os.WriteFile(filepath.Join(dir, "README.md"), mustGitShow(t, dir, "HEAD:README.md"), 0o644); err != nil {
			t.Fatal(err)
		}
		attempts := len(got.Attempts)
		got, err = svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: got.Decisions[len(got.Decisions)-1].ID,
			Response:   "retry",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.State != TaskDone || len(got.Attempts) != attempts || got.Outcome != "accepted" {
			t.Fatalf("retry of the Git step: state=%s attempts=%d (was %d) outcome=%q", got.State, len(got.Attempts), attempts, got.Outcome)
		}
	})

	t.Run("gate_approval_runs_git_finalization", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "approved.txt"), []byte("hello\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
		}))
		svc := NewService(ServiceOptions{
			Adapters:  reg,
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
		})
		defer svc.Close()

		scope := Scope{Kind: ScopeProject, ProjectID: "gate-git"}
		board, err := svc.CreateBoard(ctx, scope.ProjectID, "owner", CreateBoardRequest{
			Name: "Gated",
			Stages: []Stage{
				{ID: StageTodo, Name: "Todo", Kind: StageTodo, Order: 0},
				{ID: StageInProgress, Name: "In Progress", Kind: StageInProgress, Order: 1},
				{ID: StageReview, Name: "Review", Kind: StageReview, Order: 2, Gates: []StageGate{{ID: "independent_review", Kind: "agent_review", Name: "Independent review", Required: true}}},
				{ID: StageNeedYou, Name: "Need You", Kind: StageNeedYou, Order: 3, Gates: []StageGate{{ID: "owner_signoff", Kind: "human_approval", Name: "Owner signoff", Required: true}}},
				{ID: StageDone, Name: "Done", Kind: StageDone, Order: 4},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
			Git: &GitPolicy{IsolateWorktrees: true, AutoCommit: true, DirectIntegrate: true, RequireAuthority: true},
		}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Gate git",
			Brief:     "Integrate after gate",
			BoardID:   board.ID,
			Workspace: dir,
			Autonomy:  AutonomyAuto,
			DoneWhen:  []DoneWhenItem{goalItem("g")},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress},
					{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "gate_approval")
		})
		dec := needs.Decisions[len(needs.Decisions)-1]
		done, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "approve",
		})
		if err != nil || done.State != TaskDone {
			t.Fatalf("expected TaskDone, got err=%v state=%s", err, done.State)
		}
		if _, err := os.Stat(filepath.Join(dir, "approved.txt")); err != nil {
			t.Fatalf("expected approved.txt integrated into repo after gate_approval: %v", err)
		}
	})
}

func TestDoneWhenEvidenceCheckParallelAndStale(t *testing.T) {
	t.Run("parallel_workers_evidence_from_one", func(t *testing.T) {
		ctx := context.Background()
		dir := initTempGitRepo(t)
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("w1", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "a.txt"), []byte("w1\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			if err := os.WriteFile(filepath.Join(req.EvidenceDir, "shot.png"), proofPNG(), 0o600); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "w1 done"}, nil
		}))
		reg.Register(newFakeAdapter("w2", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if err := os.WriteFile(filepath.Join(req.WorktreePath, "b.txt"), []byte("w2\n"), 0o644); err != nil {
				return ExecutionStatus{}, err
			}
			return ExecutionStatus{State: "completed", Summary: "w2 done"}, nil
		}))
		var revCalls atomic.Int32
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			revCalls.Add(1)
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "both verified")}, nil
		}))
		svc := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "parallel-ev"}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:            "Parallel proof",
			Brief:            "Two workers, one screenshot",
			Workspace:        dir,
			Autonomy:         AutonomyAuto,
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "UI screenshot", NodeID: "w1", Required: true}},
			DoneWhen: []DoneWhenItem{
				{ID: "proof", Text: "Screenshot captured", Check: DoneWhenCheck{Kind: "evidence", RequestID: "shot"}},
				goalItem("review_ok"),
			},
			Plan: &Plan{
				Nodes: []PlanNode{
					{ID: "w1", Title: "W1", Kind: "work", Role: RoleWorker, Assignee: "w1", StageID: StageInProgress},
					{ID: "w2", Title: "W2", Kind: "work", Role: RoleWorker, Assignee: "w2", StageID: StageInProgress},
					{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w1", "w2"}},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		got := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskDone || tk.State == TaskNeedsInput
		})
		if got.State != TaskDone || revCalls.Load() != 1 || got.DoneWhen[0].Status != "met" {
			t.Fatalf("expected TaskDone with evidence DoneWhen met on merged review commit, got state=%s rev=%d done_when=%+v reason=%q", got.State, revCalls.Load(), got.DoneWhen, got.Reason)
		}
		// Sanity check: review commit was indeed a merge distinct from w1's candidate.
		if got.Plan.Nodes[2].CandidateRef == got.Plan.Nodes[0].CandidateRef {
			t.Fatalf("expected review merge commit %q to differ from w1 commit %q", got.Plan.Nodes[2].CandidateRef, got.Plan.Nodes[0].CandidateRef)
		}
	})

	t.Run("older_candidate_proof_does_not_count", func(t *testing.T) {
		svc := NewService(ServiceOptions{DisableAutoExec: true})
		defer svc.Close()
		task := Task{
			ID: "t-stale-ev",
			Plan: Plan{Nodes: []PlanNode{
				{ID: "w1", Kind: "work", State: NodePassed, CandidateRef: "sha-w1-new"},
				{ID: "w2", Kind: "work", State: NodePassed, CandidateRef: "sha-w2"},
				{ID: "r", Kind: "review", State: NodeReviewing, DependsOn: []string{"w1", "w2"}},
			}},
			Evidence: []Evidence{{
				ID: "ev1", RequestID: "shot", NodeID: "w1", CandidateRef: "sha-w1-old", Status: "valid",
			}},
			DoneWhen: []DoneWhenItem{{
				ID: "proof", Text: "Screenshot captured", Check: DoneWhenCheck{Kind: "evidence", RequestID: "shot"},
			}},
		}
		if svc.checkItems(context.Background(), &task, task.Plan.Nodes[2], Attempt{ID: "a1"}, "", "sha-merge") {
			t.Fatalf("expected proof from older candidate sha-w1-old not to satisfy DoneWhen item")
		}
		if task.DoneWhen[0].Status != "not_met" {
			t.Fatalf("expected not_met for stale proof, got %+v", task.DoneWhen[0])
		}
		task.Evidence[0].CandidateRef = "sha-w1-new"
		if !svc.checkItems(context.Background(), &task, task.Plan.Nodes[2], Attempt{ID: "a2"}, "", "sha-merge") {
			t.Fatalf("expected proof for w1 current candidate sha-w1-new to satisfy DoneWhen item on merge commit sha-merge")
		}
		if task.DoneWhen[0].Status != "met" {
			t.Fatalf("expected met for current candidate proof, got %+v", task.DoneWhen[0])
		}
	})
}

func TestPlanApprovalDoesNotSatisfyHumanGate(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "work.txt"), []byte("done\n"), 0o644); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: "work done"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "looks good")}, nil
	}))
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "ask-human-gate"}
	board, err := svc.CreateBoard(ctx, scope.ProjectID, "owner", CreateBoardRequest{
		Name: "AskFirstHumanGate",
		Stages: []Stage{
			{ID: StageTodo, Name: "Todo", Kind: StageTodo, Order: 0},
			{ID: StageInProgress, Name: "In Progress", Kind: StageInProgress, Order: 1},
			{ID: StageReview, Name: "Review", Kind: StageReview, Order: 2, Gates: []StageGate{{ID: "independent_review", Kind: "agent_review", Name: "Independent review", Required: true}}},
			{ID: StageNeedYou, Name: "Need You", Kind: StageNeedYou, Order: 3, Gates: []StageGate{{ID: "owner_approval", Kind: "human_approval", Name: "Owner approval", Required: true}}},
			{ID: StageDone, Name: "Done", Kind: StageDone, Order: 4},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title:     "Ask first plus human gate",
		Brief:     "Approve plan then approve gate after work",
		BoardID:   board.ID,
		Workspace: dir,
		Autonomy:  AutonomyAskFirst,
		DoneWhen:  []DoneWhenItem{goalItem("ok")},
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress},
				{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.State != TaskNeedsInput || len(task.Decisions) != 1 || task.Decisions[0].Kind != "plan_approval" {
		t.Fatalf("expected initial plan_approval decision, got state=%s decs=%+v", task.State, task.Decisions)
	}
	if _, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
		DecisionID: task.Decisions[0].ID,
		Response:   "approve",
	}); err != nil {
		t.Fatal(err)
	}
	afterWork := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskNeedsInput || tk.State.IsTerminal()
	})
	if afterWork.State != TaskNeedsInput || !hasPendingDecision(afterWork.Decisions, "gate_approval") {
		t.Fatalf("approved plan must not satisfy human_approval gate; expected TaskNeedsInput + gate_approval, got state=%s decs=%+v", afterWork.State, afterWork.Decisions)
	}
	// Approving the actual gate_approval decision now finishes the task.
	gateDec := afterWork.Decisions[len(afterWork.Decisions)-1]
	done, err := svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
		DecisionID: gateDec.ID,
		Response:   "approve",
	})
	if err != nil || done.State != TaskDone {
		t.Fatalf("expected TaskDone after gate_approval, got err=%v state=%s", err, done.State)
	}

	// Unit verification: neither plan_approval nor done_when_owner counts for node or stage human_approval gates.
	gate := StageGate{ID: "owner_approval", Kind: "human_approval", Required: true}
	for _, kind := range []string{"plan_approval", "done_when_owner"} {
		tk := Task{
			Plan:      Plan{Nodes: []PlanNode{{ID: "w", State: NodePassed, CandidateRef: "c1"}}},
			Decisions: []Decision{{ID: "d1", Kind: kind, Status: "resolved", Resolution: "approve"}},
		}
		if gateSatisfied(tk, "w", "c1", gate) {
			t.Fatalf("gateSatisfied must reject %s decision for human_approval gate", kind)
		}
		if stageGateSatisfied(tk, StageNeedYou, gate) {
			t.Fatalf("stageGateSatisfied must reject %s decision for human_approval gate", kind)
		}
	}
	for _, kind := range []string{"gate_approval", "publish_approval"} {
		tk := Task{
			Plan:      Plan{Nodes: []PlanNode{{ID: "w", State: NodePassed, CandidateRef: "c1"}}},
			Decisions: []Decision{{ID: "d1", Kind: kind, NodeID: "w", CandidateRef: "c1", Status: "resolved", Resolution: "approve"}},
		}
		if !gateSatisfied(tk, "w", "c1", gate) || !stageGateSatisfied(tk, StageNeedYou, gate) {
			t.Fatalf("expected %s decision to satisfy human_approval gate", kind)
		}
	}
}

func TestOnlyOwnerMayWaiveOrAccept(t *testing.T) {
	ctx := context.Background()
	nonOwners := []string{"worker", "reviewer", "agent:rina", "owner:workbench-pane:pane-1"}

	t.Run("waive_proof_refused_for_non_owners", func(t *testing.T) {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: "no proof"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
		}))
		svc := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "owner-waive"}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:            "Require proof",
			Brief:            "Capture shot",
			EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Screenshot", NodeID: "w", Required: true}},
			Plan:             proofPlan(),
		})
		if err != nil {
			t.Fatal(err)
		}
		needs := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
			return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "evidence_missing")
		})
		dec := needs.Decisions[len(needs.Decisions)-1]
		for _, actor := range nonOwners {
			if _, err := svc.ResolveDecision(ctx, scope, task.ID, actor, ResolveDecisionRequest{
				DecisionID: dec.ID,
				Response:   "waive",
				Comment:    "trying to waive",
			}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden for actor %q waiving proof, got %v", actor, err)
			}
		}
		// Decision must still be pending and owner can waive it.
		cur, err := svc.GetTask(ctx, scope, task.ID)
		if err != nil || cur.Decisions[len(cur.Decisions)-1].Status != "pending" {
			t.Fatalf("decision should remain pending after forbidden waive attempts: err=%v dec=%+v", err, cur.Decisions)
		}
		if _, err := svc.ResolveDecision(ctx, scope, task.ID, "owner:alice", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "waive",
			Comment:    "owner waived",
		}); err != nil {
			t.Fatalf("owner waive should succeed, got %v", err)
		}
		done := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskDone })
		if done.State != TaskDone {
			t.Fatalf("expected TaskDone after owner waive, got %s", done.State)
		}
	})

	t.Run("accept_result_refused_for_non_owners", func(t *testing.T) {
		svc, task := runDoneWhen(t, 1, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(req ExecutionRequest, _ int) string {
			return fakeStructuredReview(req, "not_met", "still failing")
		})
		dec := task.Decisions[len(task.Decisions)-1]
		if dec.Kind != "review_not_converging" {
			t.Fatalf("expected review_not_converging, got %+v", dec)
		}
		for _, actor := range nonOwners {
			if _, err := svc.ResolveDecision(ctx, task.Scope, task.ID, actor, ResolveDecisionRequest{
				DecisionID: dec.ID,
				Response:   "accept",
			}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden for actor %q accepting result, got %v", actor, err)
			}
		}
		got, err := svc.ResolveDecision(ctx, task.Scope, task.ID, "owner:alice", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil || got.State != TaskDone || got.Outcome != "accepted" {
			t.Fatalf("owner accept should succeed, got err=%v state=%s outcome=%s", err, got.State, got.Outcome)
		}
	})
}

func TestDoneWhenEvidenceWithoutRequestID(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)

	assertInvalidDoneWhen := func(t *testing.T, err error) {
		t.Helper()
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != "invalid_done_when" {
			t.Fatalf("expected invalid_done_when error, got %v", err)
		}
	}

	t.Run("create_task_and_chat_create_requests", func(t *testing.T) {
		svc := NewService(ServiceOptions{DisableAutoExec: true})
		defer svc.Close()
		scope := Scope{Kind: ScopeProject, ProjectID: "dw-ev-create"}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Proof items",
			Brief:     "Capture proof",
			Workspace: dir,
			Plan:      proofPlan(),
			DoneWhen: []DoneWhenItem{
				{ID: "p1", Text: "Show export dialog", NodeID: "w", Check: DoneWhenCheck{Kind: "evidence"}},
				{ID: "p2", Text: "Record flow", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "video"}},
			},
		})
		if err != nil {
			t.Fatalf("CreateTask with evidence items without request_id failed: %v", err)
		}
		if len(task.EvidenceRequests) != 2 {
			t.Fatalf("expected 2 created evidence requests, got %+v", task.EvidenceRequests)
		}
		r1, r2 := task.EvidenceRequests[0], task.EvidenceRequests[1]
		if r1.ID == "" || r2.ID == "" || r1.ID == r2.ID {
			t.Fatalf("expected distinct request IDs, got %+v", task.EvidenceRequests)
		}
		if r1.Kind != "image" || r1.Description != "Show export dialog" || r1.NodeID != "w" || !r1.Required || r1.Source != "owner" {
			t.Fatalf("unexpected r1: %+v", r1)
		}
		if r2.Kind != "video" || r2.Description != "Record flow" || r2.NodeID != "" || !r2.Required || r2.Source != "owner" {
			t.Fatalf("unexpected r2: %+v", r2)
		}
		if task.DoneWhen[0].Check.RequestID != r1.ID || task.DoneWhen[1].Check.RequestID != r2.ID {
			t.Fatalf("expected request IDs stored on DoneWhen items, got %+v", task.DoneWhen)
		}

		wbScope := Scope{Kind: ScopeWorkbench, SpaceID: "dw-ev-chat"}
		chat, err := svc.ActivateFromSession(ctx, ActivationRequest{
			Scope:           wbScope,
			Workspace:       dir,
			Goal:            "Export CSV",
			OwnerMessage:    "Pakai task Lana untuk ini.",
			SourceSessionID: "chat-ev",
			DoneWhen:        []DoneWhenItem{{Text: "Capture test log", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "text"}}},
		})
		if err != nil || chat.Task == nil {
			t.Fatalf("ActivateFromSession failed: %v", err)
		}
		if len(chat.Task.EvidenceRequests) != 1 {
			t.Fatalf("expected 1 evidence request from chat, got %+v", chat.Task.EvidenceRequests)
		}
		cr := chat.Task.EvidenceRequests[0]
		if cr.Kind != "text" || cr.Description != "Capture test log" || !cr.Required || cr.Source != "owner" || chat.Task.DoneWhen[0].Check.RequestID != cr.ID {
			t.Fatalf("unexpected chat evidence request %+v item %+v", cr, chat.Task.DoneWhen[0])
		}
	})

	t.Run("set_done_when_and_propose_change_no_duplicate_on_resave", func(t *testing.T) {
		svc := NewService(ServiceOptions{DisableAutoExec: true})
		defer svc.Close()
		scope := Scope{Kind: ScopeProject, ProjectID: "dw-ev-edit"}
		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Edit proof items",
			Brief:     "Start simple",
			Workspace: dir,
			Plan:      proofPlan(),
			DoneWhen:  []DoneWhenItem{goalItem("rev")},
		})
		if err != nil {
			t.Fatal(err)
		}
		list1 := []DoneWhenItem{
			goalItem("rev"),
			{ID: "pdf", Text: "Attach PDF", NodeID: "w", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "file"}},
		}
		task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
			Action:           "set_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         list1,
		})
		if err != nil {
			t.Fatalf("set_done_when failed: %v", err)
		}
		if len(task.EvidenceRequests) != 1 {
			t.Fatalf("expected 1 evidence request after set_done_when, got %+v", task.EvidenceRequests)
		}
		firstReqID := task.EvidenceRequests[0].ID
		if task.EvidenceRequests[0].Kind != "file" || task.EvidenceRequests[0].Description != "Attach PDF" || task.EvidenceRequests[0].NodeID != "w" || !task.EvidenceRequests[0].Required || task.EvidenceRequests[0].Source != "owner" || task.DoneWhen[1].Check.RequestID != firstReqID {
			t.Fatalf("unexpected request %+v item %+v", task.EvidenceRequests[0], task.DoneWhen[1])
		}

		// Saving the exact same list again (with request_id) must not create a second request.
		task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
			Action:           "set_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         task.DoneWhen,
		})
		if err != nil || len(task.EvidenceRequests) != 1 || task.DoneWhen[1].Check.RequestID != firstReqID {
			t.Fatalf("resaving with request_id created duplicate: err=%v reqs=%+v", err, task.EvidenceRequests)
		}
		// Saving the exact same input again (without request_id) must ALSO not create a second request.
		task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
			Action:           "set_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         list1,
		})
		if err != nil || len(task.EvidenceRequests) != 1 || task.DoneWhen[1].Check.RequestID != firstReqID {
			t.Fatalf("resaving without request_id created duplicate: err=%v reqs=%+v items=%+v", err, task.EvidenceRequests, task.DoneWhen)
		}

		// Agent proposes an additional evidence item; request is created only upon owner acceptance.
		proposed := append(append([]DoneWhenItem(nil), task.DoneWhen...), DoneWhenItem{
			ID: "pr", Text: "Share PR link", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "link"},
		})
		task, err = svc.PerformTaskAction(ctx, scope, task.ID, "worker", TaskActionRequest{
			Action:           "propose_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         proposed,
		})
		if err != nil {
			t.Fatalf("propose_done_when failed: %v", err)
		}
		if len(task.EvidenceRequests) != 1 {
			t.Fatalf("proposal must not create evidence request before acceptance, got %+v", task.EvidenceRequests)
		}
		dec := task.Decisions[len(task.Decisions)-1]
		task, err = svc.ResolveDecision(ctx, scope, task.ID, "owner", ResolveDecisionRequest{
			DecisionID: dec.ID,
			Response:   "accept",
		})
		if err != nil {
			t.Fatalf("accepting done_when_change failed: %v", err)
		}
		if len(task.EvidenceRequests) != 2 {
			t.Fatalf("expected 2 evidence requests after accepting done_when_change, got %+v", task.EvidenceRequests)
		}
		linkReq := task.EvidenceRequests[1]
		if linkReq.Kind != "link" || linkReq.Description != "Share PR link" || !linkReq.Required || linkReq.Source != "agent" || task.DoneWhen[2].Check.RequestID != linkReq.ID {
			t.Fatalf("unexpected accepted proposal request %+v item %+v", linkReq, task.DoneWhen[2])
		}
	})

	t.Run("defaults_keep_empty_request_id_and_each_task_gets_own", func(t *testing.T) {
		svc := NewService(ServiceOptions{DisableAutoExec: true})
		defer svc.Close()
		scope := Scope{Kind: ScopeProject, ProjectID: "dw-ev-defaults"}
		stages := DefaultBoardStages()
		stages[1].DoneWhen = []DoneWhenItem{{Text: "Stage clip", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "video"}}}
		board, err := svc.CreateBoard(ctx, scope.ProjectID, "owner", CreateBoardRequest{
			Name:     "ProofDefaults",
			Stages:   stages,
			DoneWhen: []DoneWhenItem{{Text: "Board shot", Check: DoneWhenCheck{Kind: "evidence"}}},
		})
		if err != nil {
			t.Fatalf("CreateBoard with evidence defaults failed: %v", err)
		}
		if board.DoneWhen[0].Check.RequestID != "" || board.Stages[1].DoneWhen[0].Check.RequestID != "" {
			t.Fatalf("board/stage defaults must keep empty request_id: board=%+v stage=%+v", board.DoneWhen, board.Stages[1].DoneWhen)
		}
		t1, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{Title: "T1", Workspace: dir, BoardID: board.ID})
		if err != nil {
			t.Fatalf("CreateTask t1 failed: %v", err)
		}
		t2, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{Title: "T2", Workspace: dir, BoardID: board.ID})
		if err != nil {
			t.Fatalf("CreateTask t2 failed: %v", err)
		}
		if len(t1.EvidenceRequests) != 2 || len(t2.EvidenceRequests) != 2 {
			t.Fatalf("expected 2 requests per task: t1=%+v t2=%+v", t1.EvidenceRequests, t2.EvidenceRequests)
		}
		if t1.EvidenceRequests[0].ID == t2.EvidenceRequests[0].ID || t1.EvidenceRequests[1].ID == t2.EvidenceRequests[1].ID {
			t.Fatalf("each task must get its own request IDs: t1=%+v t2=%+v", t1.EvidenceRequests, t2.EvidenceRequests)
		}
		if t1.EvidenceRequests[0].Source != "default" || t1.EvidenceRequests[1].Kind != "video" || t1.EvidenceRequests[1].NodeID != StageInProgress {
			t.Fatalf("unexpected default task requests: %+v", t1.EvidenceRequests)
		}
		if board.DoneWhen[0].Check.RequestID != "" || board.Stages[1].DoneWhen[0].Check.RequestID != "" {
			t.Fatalf("creating tasks must not mutate stored board defaults")
		}

		// Workbench space defaults keep empty request_id; each task gets its own.
		wbScope := Scope{Kind: ScopeWorkbench, SpaceID: "dw-ev-space"}
		settings, err := svc.PatchSettings(ctx, wbScope, "owner", SettingsPatch{
			DoneWhen: []DoneWhenItem{{Text: "Space log", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "text"}}},
		})
		if err != nil {
			t.Fatalf("PatchSettings failed: %v", err)
		}
		if settings.DoneWhen[0].Check.RequestID != "" {
			t.Fatalf("space default must keep empty request_id: %+v", settings.DoneWhen)
		}
		w1, err := svc.CreateTask(ctx, wbScope, "owner", CreateTaskRequest{Title: "W1", Workspace: dir})
		if err != nil {
			t.Fatal(err)
		}
		w2, err := svc.CreateTask(ctx, wbScope, "owner", CreateTaskRequest{Title: "W2", Workspace: dir})
		if err != nil {
			t.Fatal(err)
		}
		if len(w1.EvidenceRequests) != 1 || len(w2.EvidenceRequests) != 1 || w1.EvidenceRequests[0].ID == w2.EvidenceRequests[0].ID {
			t.Fatalf("each space task must get its own request: w1=%+v w2=%+v", w1.EvidenceRequests, w2.EvidenceRequests)
		}
	})

	t.Run("unknown_request_id_and_bad_kind_refused", func(t *testing.T) {
		svc := NewService(ServiceOptions{DisableAutoExec: true})
		defer svc.Close()
		scope := Scope{Kind: ScopeProject, ProjectID: "dw-ev-bad"}
		_, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Unknown req",
			Workspace: dir,
			Plan:      proofPlan(),
			DoneWhen:  []DoneWhenItem{{Text: "Proof", Check: DoneWhenCheck{Kind: "evidence", RequestID: "no_such_req"}}},
		})
		assertInvalidDoneWhen(t, err)

		_, err = svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Bad kind",
			Workspace: dir,
			Plan:      proofPlan(),
			DoneWhen:  []DoneWhenItem{{Text: "Proof", Check: DoneWhenCheck{Kind: "evidence", EvidenceKind: "audio"}}},
		})
		assertInvalidDoneWhen(t, err)

		task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title:     "Valid",
			Workspace: dir,
			Plan:      proofPlan(),
			DoneWhen:  []DoneWhenItem{goalItem("ok")},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
			Action:           "set_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         []DoneWhenItem{{Text: "Proof", Check: DoneWhenCheck{Kind: "evidence", RequestID: "missing"}}},
		})
		assertInvalidDoneWhen(t, err)

		_, err = svc.PerformTaskAction(ctx, scope, task.ID, "worker", TaskActionRequest{
			Action:           "propose_done_when",
			ExpectedRevision: task.Revision,
			DoneWhen:         []DoneWhenItem{{Text: "Proof", Check: DoneWhenCheck{Kind: "evidence", RequestID: "missing"}}},
		})
		assertInvalidDoneWhen(t, err)
	})
}

func TestDoneWhenCommandWithoutCommand(t *testing.T) {
	items := []DoneWhenItem{
		{ID: "cmd_open", Text: "All CSV tests pass", Check: DoneWhenCheck{Kind: "command"}},
		{ID: "cmd_fixed", Text: "CSV file exists", Check: DoneWhenCheck{Kind: "command", Command: "test -f csv"}},
	}
	if err := validateDoneWhen(items, nil); err != nil {
		t.Fatalf("command item without command must be valid, got %v", err)
	}
	var sawPrompt atomic.Bool
	_, task := runDoneWhen(t, 1, items, writeCandidate, func(req ExecutionRequest, _ int) string {
		if strings.Contains(req.Instructions, `["cmd_open"]`) &&
			strings.Contains(strings.ToLower(req.Instructions), "test") &&
			strings.Contains(strings.ToLower(req.Instructions), "reason") {
			sawPrompt.Store(true)
		}
		return fakeStructuredReview(req, "met", "ran go test ./csv")
	})
	if task.State != TaskDone {
		t.Fatalf("expected TaskDone, got state=%s reason=%q done_when=%+v", task.State, task.Reason, task.DoneWhen)
	}
	if !sawPrompt.Load() {
		t.Fatalf("review prompt did not include commandless item in pending IDs and ask to name the test used in reason")
	}
	if task.DoneWhen[0].Status != "met" || task.DoneWhen[0].Reason != "ran go test ./csv" {
		t.Fatalf("expected reviewer result on commandless item, got %+v", task.DoneWhen[0])
	}
	if task.DoneWhen[1].Status != "met" || task.DoneWhen[1].Reason != "exit 0" {
		t.Fatalf("expected runtime result on command item, got %+v", task.DoneWhen[1])
	}
}

func TestDoneWhenOwnerDecisionOpenItemIDs(t *testing.T) {
	t.Run("command_cannot_start_excludes_open_review_item", func(t *testing.T) {
		items := []DoneWhenItem{
			{ID: "cmd_bad", Text: "Run missing tool", Check: DoneWhenCheck{Kind: "command", Command: "missing_binary_xyz"}},
			{ID: "rev_open", Text: "Review behavior", Check: DoneWhenCheck{Kind: "review"}},
			{ID: "own", Text: "Owner signoff", Check: DoneWhenCheck{Kind: "owner"}},
		}
		_, task := runDoneWhen(t, 1, items, writeCandidate, func(req ExecutionRequest, _ int) string {
			return fakeStructuredReview(req, "met", "ok")
		})
		if task.State != TaskNeedsInput || len(task.Decisions) == 0 {
			t.Fatalf("expected TaskNeedsInput with decision, got state=%s", task.State)
		}
		dec := task.Decisions[len(task.Decisions)-1]
		if dec.Kind != "done_when_owner" {
			t.Fatalf("expected done_when_owner, got %+v", dec)
		}
		want := []string{"cmd_bad", "own"}
		if len(dec.OpenItemIDs) != len(want) || dec.OpenItemIDs[0] != want[0] || dec.OpenItemIDs[1] != want[1] {
			t.Fatalf("expected open_item_ids=%v (only needs_owner items), got %v", want, dec.OpenItemIDs)
		}
	})

	t.Run("only_needs_owner_items_included", func(t *testing.T) {
		task := Task{
			ID: "t-own",
			DoneWhen: []DoneWhenItem{
				{ID: "a_open", Status: "open"},
				{ID: "b_met", Status: "met"},
				{ID: "c_not_met", Status: "not_met"},
				{ID: "d_owner", Status: "needs_owner"},
				{ID: "e_accepted", Status: "accepted"},
			},
		}
		node := PlanNode{ID: "r"}
		att := Attempt{ID: "att", CandidateRef: "c1"}
		task.askReviewOwner(&node, &att, DefaultBoardStages(), task.CreatedAt, "done_when_owner", "Confirm", "approve", "retry", "cancel")
		got := task.Decisions[0].OpenItemIDs
		if len(got) != 1 || got[0] != "d_owner" {
			t.Fatalf("expected open_item_ids=[d_owner], got %v", got)
		}
	})
}

func TestParseReviewIgnoresNonDecidableKnownItems(t *testing.T) {
	items := []DoneWhenItem{
		{ID: "rev", Text: "Review behavior", Check: DoneWhenCheck{Kind: "review"}, Status: "open"},
		{ID: "cmd", Text: "Run tests", Check: DoneWhenCheck{Kind: "command", Command: "go test ./..."}, Status: "met"},
		{ID: "ev", Text: "Capture shot", Check: DoneWhenCheck{Kind: "evidence", RequestID: "shot"}, Status: "met"},
		{ID: "own", Text: "Owner confirm", Check: DoneWhenCheck{Kind: "owner"}, Status: "needs_owner"},
		{ID: "done_met", Text: "Already met", Check: DoneWhenCheck{Kind: "review"}, Status: "met"},
		{ID: "done_acc", Text: "Already accepted", Check: DoneWhenCheck{Kind: "review"}, Status: "accepted"},
	}
	block := func(results ...reviewItem) string {
		return "```lana-review\n" + asPrompt(reviewResult{Results: results, Findings: []Finding{}}) + "\n```"
	}

	// Extra results for known non-decidable items are ignored; only "rev" is returned.
	got, err := parseReview(block(
		reviewItem{ID: "rev", Status: "met", Reason: "checked"},
		reviewItem{ID: "cmd", Status: "not_met", Reason: "trying to override"},
		reviewItem{ID: "ev", Status: "not_met", Reason: "trying to override"},
		reviewItem{ID: "own", Status: "met", Reason: "trying to override"},
		reviewItem{ID: "done_met", Status: "not_met", Reason: "trying to override"},
		reviewItem{ID: "done_acc", Status: "not_met", Reason: "trying to override"},
	), items)
	if err != nil {
		t.Fatalf("expected non-decidable known items to be ignored, got err=%v", err)
	}
	if len(got.Results) != 1 || got.Results[0].ID != "rev" || got.Results[0].Status != "met" {
		t.Fatalf("expected only pending item rev in parsed results, got %+v", got.Results)
	}

	// Unknown ID, duplicate pending ID, duplicate ignored ID, and missing pending ID stay invalid.
	for name, msg := range map[string]string{
		"unknown_id": block(
			reviewItem{ID: "rev", Status: "met", Reason: "ok"},
			reviewItem{ID: "ghost", Status: "met", Reason: "unknown"},
		),
		"duplicate_pending": block(
			reviewItem{ID: "rev", Status: "met", Reason: "ok"},
			reviewItem{ID: "rev", Status: "met", Reason: "dup"},
		),
		"duplicate_ignored": block(
			reviewItem{ID: "rev", Status: "met", Reason: "ok"},
			reviewItem{ID: "cmd", Status: "met", Reason: "first"},
			reviewItem{ID: "cmd", Status: "met", Reason: "second"},
		),
		"missing_pending": block(
			reviewItem{ID: "cmd", Status: "met", Reason: "only cmd"},
		),
	} {
		if _, err := parseReview(msg, items); err == nil {
			t.Fatalf("case %s: expected invalid lana-review error", name)
		}
	}

	// End-to-end: reviewer returning an extra result for a command item does not overwrite it or fail the block.
	e2eItems := []DoneWhenItem{
		{ID: "rev", Text: "Review CSV", Check: DoneWhenCheck{Kind: "review"}},
		{ID: "cmd", Text: "CSV exists", Check: DoneWhenCheck{Kind: "command", Command: "test -f csv"}},
	}
	_, task := runDoneWhen(t, 1, e2eItems, writeCandidate, func(_ ExecutionRequest, _ int) string {
		return block(
			reviewItem{ID: "rev", Status: "met", Reason: "looks good"},
			reviewItem{ID: "cmd", Status: "not_met", Reason: "should be ignored"},
		)
	})
	if task.State != TaskDone || task.DoneWhen[1].Status != "met" || task.DoneWhen[1].Reason != "exit 0" {
		t.Fatalf("expected TaskDone with runtime command item preserved, got state=%s done_when=%+v", task.State, task.DoneWhen)
	}
}

func TestDowngradedFindingsDeduplicateAndPromote(t *testing.T) {
	ctx := context.Background()
	dir := initTempGitRepo(t)
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()

	if err := os.WriteFile(filepath.Join(dir, "csv"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref1, err := s.workspace.CommitChanges(ctx, dir, "add csv")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("no_trigger_deduplicates_and_promotes_when_rules_met", func(t *testing.T) {
		task := Task{ReviewRound: 1, Plan: Plan{Nodes: []PlanNode{{Kind: "work"}}}}
		// Round 1: bug without trigger -> stored as note.
		s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "Missing escape", File: "csv", Line: 2}}, dir, ref1)
		if len(task.Findings) != 1 || task.Findings[0].Kind != "note" || len(task.blockers()) != 0 {
			t.Fatalf("round 1 expected 1 downgraded note, got %+v", task.Findings)
		}
		origID := task.Findings[0].ID

		// Round 2 (same candidate, still no trigger) -> matched, stays 1 entry.
		task.PreviousCandidate = ref1
		task.ReviewRound = 2
		s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "  missing   escape ", File: "csv", Line: 2}}, dir, ref1)
		if len(task.Findings) != 1 || task.Findings[0].ID != origID || task.Findings[0].Kind != "note" || task.Findings[0].LastRound != 2 {
			t.Fatalf("round 2 must deduplicate downgraded note, got %+v", task.Findings)
		}

		// Round 3 (adds trigger, but lines unchanged since ref1) -> stays 1 note, not a blocker yet.
		task.ReviewRound = 3
		s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "Missing escape", File: "csv", Line: 2, Trigger: "export comma"}}, dir, ref1)
		if len(task.Findings) != 1 || task.Findings[0].ID != origID || task.Findings[0].Kind != "note" || len(task.blockers()) != 0 {
			t.Fatalf("round 3 unchanged lines must keep finding as 1 note, got %+v", task.Findings)
		}

		// Round 4: line 2 changes in ref2; reviewer reports bug with file + trigger on changed line -> promotes in place.
		if err := os.WriteFile(filepath.Join(dir, "csv"), []byte("line1\nline2 changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ref2, err := s.workspace.CommitChanges(ctx, dir, "change line 2")
		if err != nil {
			t.Fatal(err)
		}
		task = cloneJSON(task) // Verify persistence across JSON round-trip.
		task.PreviousCandidate = ref1
		task.ReviewRound = 4
		returned := s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "Missing escape", File: "csv", Line: 2, Trigger: "export comma"}}, dir, ref2)
		if returned {
			t.Fatalf("promoting a downgraded note must not count as a fixed bug returning")
		}
		if len(task.Findings) != 1 || task.Findings[0].ID != origID || task.Findings[0].Kind != "bug" || task.Findings[0].Status != "open" || task.Findings[0].Trigger != "export comma" || len(task.blockers()) != 1 {
			t.Fatalf("round 4 expected in-place promotion to blocking bug, got %+v", task.Findings)
		}
	})

	t.Run("unchanged_lines_note_deduplicates_across_rounds_and_json", func(t *testing.T) {
		head := s.workspace.CommitSHA(ctx, dir)
		task := Task{ReviewRound: 2, PreviousCandidate: head, Plan: Plan{Nodes: []PlanNode{{Kind: "work"}}}}
		s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "Header bug", File: "csv", Line: 1, Trigger: "open"}}, dir, head)
		if len(task.Findings) != 1 || task.Findings[0].Kind != "note" {
			t.Fatalf("expected 1 downgraded note, got %+v", task.Findings)
		}
		origID := task.Findings[0].ID

		task = cloneJSON(task)
		task.ReviewRound = 3
		s.mergeFindings(&task, []Finding{{Kind: "bug", Title: "Header bug", File: "csv", Line: 1, Trigger: "open"}}, dir, head)
		if len(task.Findings) != 1 || task.Findings[0].ID != origID || task.Findings[0].Kind != "note" || task.Findings[0].LastRound != 3 {
			t.Fatalf("expected unchanged-lines note to deduplicate across rounds, got %+v", task.Findings)
		}
	})
}

func mustGitShow(t *testing.T, dir, ref string) []byte {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "show", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}
