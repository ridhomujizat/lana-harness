package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func planRevisionAttempt(attempts []Attempt, id string) *Attempt {
	for i := range attempts {
		if attempts[i].ID == id {
			return &attempts[i]
		}
	}
	return nil
}

func planRevisionAttemptForNode(attempts []Attempt, nodeID, exceptID string) *Attempt {
	for i := range attempts {
		if attempts[i].NodeID == nodeID && attempts[i].ID != exceptID {
			return &attempts[i]
		}
	}
	return nil
}

func planRevisionSeedCoreTask(t *testing.T, s *Service, scope Scope, device string, leaseGen int64) Task {
	t.Helper()
	now := time.Now().UTC()
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress, State: NodeRunning},
			{ID: "dep", Kind: "work", Title: "Dep", Goal: "Dep", Assignee: "worker", StageID: StageInProgress, State: NodePending, DependsOn: []string{"core"}},
		}, Edges: []PlanEdge{{From: "core", To: "dep", Kind: EdgeOrder}}},
		Attempts: []Attempt{{
			ID: "att-core", NodeID: "core", TaskID: "task", PlanRevision: 1, Sequence: 1,
			State: "running", Executor: "worker", DeviceID: device, DispatchKey: "dk-task-1-core-1",
			LeaseGeneration: leaseGen, StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	saveReviewB(t, s, task)
	return task
}

func planRevisionBlockingAdapter(reg *AdapterRegistry, release <-chan struct{}) {
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		select {
		case <-release:
			return ExecutionStatus{State: "completed", Summary: "done", CandidateRef: "cand-" + req.NodeID}, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	}))
}

func TestPlanRevisionAddedStepKeepsRunningAttemptValid(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	reg := NewAdapterRegistry()
	planRevisionBlockingAdapter(reg, release)
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	task := planRevisionSeedCoreTask(t, s, scope, s.LocalDeviceID(), 1)

	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{ID: "extra", Title: "Extra", Agent: "worker"}},
	}); err != nil {
		t.Fatalf("revise_plan: %v", err)
	}

	s.completeAttempt(scope, task.ID, "att-core", "core", ExecutionStatus{
		State: "completed", Summary: "core done", CandidateRef: "cand-core",
	}, "", "")

	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	core := findPlanNode(got.Plan.Nodes, "core")
	if core.State != NodePassed {
		t.Fatalf("core node state = %s, want passed (attempt=%+v)", core.State, planRevisionAttempt(got.Attempts, "att-core"))
	}
	if att := planRevisionAttempt(got.Attempts, "att-core"); att == nil || att.State != "completed" || att.PlanRevision != got.PlanRevision {
		t.Fatalf("core attempt = %+v, want completed at plan revision %d", att, got.PlanRevision)
	}
	got = waitForTaskState(t, s, scope, task.ID, func(tk Task) bool {
		return planRevisionAttemptForNode(tk.Attempts, "dep", "") != nil
	})
	if dep := planRevisionAttemptForNode(got.Attempts, "dep", ""); dep == nil || dep.State == "superseded" {
		t.Fatalf("dependent attempt = %+v, want dispatched after core passed", dep)
	}
	releaseAll()
	s.wg.Wait()
}

type planRevisionPeer struct {
	PeerTransport
	receipt RemoteAttemptReceipt
}

func (p *planRevisionPeer) AttemptStatus(context.Context, string, string) (RemoteAttemptReceipt, error) {
	return p.receipt, nil
}

func TestPlanRevisionLinkedAttemptKeepsRunningResult(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	reg := NewAdapterRegistry()
	planRevisionBlockingAdapter(reg, release)
	s := newTaskActionService(t, reg, true)
	peer := &planRevisionPeer{receipt: RemoteAttemptReceipt{
		AttemptID: "att-core", State: "completed", Summary: "core done", CandidateRef: "cand-core", Generation: 1,
	}}
	s.SetPeerTransport(peer, s.LocalDeviceID())
	scope := taskActionScope(t, s)
	task := planRevisionSeedCoreTask(t, s, scope, "peer", 1)

	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{ID: "extra", Title: "Extra", Agent: "worker"}},
	}); err != nil {
		t.Fatalf("revise_plan: %v", err)
	}

	if _, err := s.ReconcileRemoteAttempt(t.Context(), scope, task.ID, "att-core"); err != nil {
		t.Fatalf("reconcile remote attempt: %v", err)
	}
	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	core := findPlanNode(got.Plan.Nodes, "core")
	if core.State != NodePassed {
		t.Fatalf("core node state = %s, want passed (attempt=%+v)", core.State, planRevisionAttempt(got.Attempts, "att-core"))
	}
	if att := planRevisionAttempt(got.Attempts, "att-core"); att == nil || att.State != "completed" || att.PlanRevision != got.PlanRevision {
		t.Fatalf("core attempt = %+v, want completed at plan revision %d", att, got.PlanRevision)
	}
	got = waitForTaskState(t, s, scope, task.ID, func(tk Task) bool {
		return planRevisionAttemptForNode(tk.Attempts, "dep", "") != nil
	})
	if dep := planRevisionAttemptForNode(got.Attempts, "dep", ""); dep == nil || dep.State == "superseded" {
		t.Fatalf("dependent attempt = %+v, want dispatched after core passed", dep)
	}
	releaseAll()
	s.wg.Wait()
}

func TestPlanRevisionChangedStepLateResultSuperseded(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	now := time.Now().UTC()
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress, State: NodeRunning,
		}}},
		Attempts: []Attempt{{
			ID: "att-core", NodeID: "core", TaskID: "task", PlanRevision: 1, Sequence: 1,
			State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk-task-1-core-1", StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{ID: "core", Title: "Core changed", Agent: "worker"}},
	})
	if err != nil {
		t.Fatalf("revise_plan: %v", err)
	}
	if got.PlanRevision != 2 {
		t.Fatalf("plan revision = %d, want 2", got.PlanRevision)
	}

	s.completeAttempt(scope, task.ID, "att-core", "core", ExecutionStatus{
		State: "completed", Summary: "stale result", CandidateRef: "cand-stale",
	}, "", "")
	got, err = s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	att := planRevisionAttempt(got.Attempts, "att-core")
	if att == nil || att.State != "superseded" {
		t.Fatalf("attempt state = %s, want superseded", att.State)
	}
	if att.ReconciliationStatus != "reconciled" {
		t.Fatalf("attempt reconciliation = %s, want reconciled", att.ReconciliationStatus)
	}
	if att.EndedAt == nil {
		t.Fatal("superseded attempt has no ended_at")
	}
	node := findPlanNode(got.Plan.Nodes, "core")
	if node.State == NodePassed || node.State != NodePending {
		t.Fatalf("changed node state = %s, want pending and not passed", node.State)
	}
	if node.Title != "Core changed" {
		t.Fatalf("changed node title = %q, want Core changed", node.Title)
	}
	if node.CandidateRef == "cand-stale" || att.CandidateRef == "cand-stale" {
		t.Fatalf("stale result leaked candidate: node=%q attempt=%q", node.CandidateRef, att.CandidateRef)
	}
}

func TestPlanRevisionSupersededResultIsTerminalAndRedispatched(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "redispatched"}, nil
	}))
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	now := time.Now().UTC()
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 2, Autonomy: AutonomyAuto, Coordinator: "worker",
		Plan: Plan{Revision: 2, Nodes: []PlanNode{{
			ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress, State: NodeRunning,
		}}},
		Attempts: []Attempt{{
			ID: "att-core", NodeID: "core", TaskID: "task", PlanRevision: 1, Sequence: 1,
			State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk-task-1-core-1", StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	saveReviewB(t, s, task)

	s.completeAttempt(scope, task.ID, "att-core", "core", ExecutionStatus{
		State: "completed", Summary: "stale result", CandidateRef: "cand-stale",
	}, "", "")
	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	att := planRevisionAttempt(got.Attempts, "att-core")
	if att == nil || att.State != "superseded" {
		t.Fatalf("attempt state = %s, want superseded", att.State)
	}
	if att.ReconciliationStatus != "reconciled" {
		t.Fatalf("attempt reconciliation = %s, want reconciled", att.ReconciliationStatus)
	}
	if att.EndedAt == nil {
		t.Fatal("superseded attempt stored without ended_at")
	}
	got = waitForTaskState(t, s, scope, task.ID, func(tk Task) bool {
		return planRevisionAttemptForNode(tk.Attempts, "core", "att-core") != nil
	})
	next := planRevisionAttemptForNode(got.Attempts, "core", "att-core")
	if next == nil || next.PlanRevision != 2 {
		t.Fatalf("next dispatch attempt = %+v, want a new core attempt at plan revision 2", next)
	}
	s.wg.Wait()
}

func TestPlanRevisionRecoveryUnstrandsStoredAttempt(t *testing.T) {
	base := initTempGitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gitTestCommand(t, base, "worktree", "add", "-b", "cand", wt, "HEAD")
	if err := os.WriteFile(filepath.Join(wt, "candidate.txt"), []byte("from candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, wt, "add", "candidate.txt")
	gitTestCommand(t, wt, "commit", "-m", "candidate")
	candidate := gitTestCommand(t, wt, "rev-parse", "HEAD")

	var sawCandidate atomic.Bool
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		dir := req.WorktreePath
		if dir == "" {
			dir = req.Workspace
		}
		if _, err := os.Stat(filepath.Join(dir, "candidate.txt")); err == nil {
			sawCandidate.Store(true)
		}
		return ExecutionStatus{State: "completed", Summary: "continued"}, nil
	}))
	st := NewMemStore()
	s := NewService(ServiceOptions{
		Store: st, Adapters: reg, DisableAutoExec: true, EvidenceHome: t.TempDir(),
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}}),
	})
	t.Cleanup(s.Close)
	scope := Scope{Kind: ScopeProject, ProjectID: "plan-revision-recovery"}
	if _, err := s.EnsureDefaultBoard(t.Context(), scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ended := now.Add(-time.Minute)
	task := Task{
		ID: "task", Title: "task", Brief: "core", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 2, Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: base,
		Plan: Plan{Revision: 2, Nodes: []PlanNode{{
			ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress,
			State: NodeRunning, WorktreePath: wt, WorktreeBranch: "cand", TaskOwnedWorktree: true,
		}}},
		Attempts: []Attempt{{
			ID: "att-core", NodeID: "core", TaskID: "task", PlanRevision: 1, Sequence: 1, State: "running",
			Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk-task-1-core-1", LeaseGeneration: 1,
			WorktreePath: wt, WorktreeBranch: "cand", TaskOwnedWorktree: true,
			Summary: "core done", StartedAt: now.Add(-2 * time.Minute), EndedAt: &ended,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := st.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
		t.Fatal(err)
	}

	if err := s.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	att := planRevisionAttempt(got.Attempts, "att-core")
	if att == nil || att.State != "superseded" {
		t.Fatalf("attempt state = %s, want superseded", att.State)
	}
	if att.ReconciliationStatus != "reconciled" {
		t.Fatalf("attempt reconciliation = %s, want reconciled", att.ReconciliationStatus)
	}
	node := findPlanNode(got.Plan.Nodes, "core")
	if node.State != NodePending {
		t.Fatalf("node state = %s, want pending", node.State)
	}
	if node.ResumeRef != candidate {
		t.Fatalf("node resume_ref = %q, want candidate %q", node.ResumeRef, candidate)
	}
	if node.CandidateRef != candidate {
		t.Fatalf("node candidate_ref = %q, want candidate %q", node.CandidateRef, candidate)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree was lost: %v", err)
	}
	if branch := gitTestCommand(t, base, "rev-parse", "--verify", "refs/heads/cand"); branch != candidate {
		t.Fatalf("branch cand = %q, want %q", branch, candidate)
	}

	s.DispatchReadyNodes(t.Context(), scope, task.ID)
	waitForTaskState(t, s, scope, task.ID, func(tk Task) bool {
		return planRevisionAttemptForNode(tk.Attempts, "core", "att-core") != nil
	})
	s.wg.Wait()
	if !sawCandidate.Load() {
		t.Fatal("next attempt did not continue from the recovered candidate")
	}
}
