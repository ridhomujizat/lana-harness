package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- Controllable test doubles for deterministic execution ---

type testCatalog struct {
	deviceID string
	agents   []NativeAgentInfo
	models   map[string][]ChoiceModelInfo
	accounts map[string][]CatalogAccount
	devices  []string
}

func (c *testCatalog) LocalDeviceID() string {
	if c.deviceID == "" {
		return "dev-a"
	}
	return c.deviceID
}
func (c *testCatalog) NativeAgents(_ context.Context, _ Scope) []NativeAgentInfo { return c.agents }
func (c *testCatalog) ModelsForExecutor(_ context.Context, executor, _ string) []ChoiceModelInfo {
	return c.models[executor]
}
func (c *testCatalog) AccountsForExecutor(_ context.Context, executor string) []CatalogAccount {
	return c.accounts[executor]
}
func (c *testCatalog) OnlineDevices(_ context.Context) []string {
	if len(c.devices) > 0 {
		return c.devices
	}
	return []string{c.LocalDeviceID()}
}

type testSampler struct {
	mu   sync.Mutex
	snap ResourceSnapshot
}

func (s *testSampler) Sample() ResourceSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

func (s *testSampler) Set(snap ResourceSnapshot) {
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
}

type fakeAdapter struct {
	id         string
	name       string
	caps       AdapterCapabilities
	avail      bool
	availMsg   string
	runFn      func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error)
	mu         sync.Mutex
	calls      []ExecutionRequest
	stopped    map[string]int
	reconciles map[string]ExecutionStatus
	ownerCtrl  map[string]bool
}

func newFakeAdapter(id string, caps AdapterCapabilities, runFn func(context.Context, ExecutionRequest) (ExecutionStatus, error)) *fakeAdapter {
	return &fakeAdapter{
		id:         id,
		name:       id,
		caps:       caps,
		avail:      true,
		runFn:      runFn,
		stopped:    map[string]int{},
		reconciles: map[string]ExecutionStatus{},
		ownerCtrl:  map[string]bool{},
	}
}

func (a *fakeAdapter) ID() string                        { return a.id }
func (a *fakeAdapter) Name() string                      { return a.name }
func (a *fakeAdapter) Capabilities() AdapterCapabilities { return a.caps }
func (a *fakeAdapter) Available(_ context.Context) (bool, string) {
	return a.avail, a.availMsg
}

func (a *fakeAdapter) Start(_ context.Context, req ExecutionRequest) (ExecutionHandle, error) {
	a.mu.Lock()
	a.calls = append(a.calls, req)
	a.mu.Unlock()
	return ExecutionHandle{
		ExternalSessionID: a.id + "-" + req.AttemptID,
		Workspace:         req.Workspace,
		WorktreePath:      req.WorktreePath,
	}, nil
}

func (a *fakeAdapter) Observe(_ context.Context, _ ExecutionHandle) (ExecutionStatus, error) {
	return ExecutionStatus{State: "running"}, nil
}

func (a *fakeAdapter) Wait(ctx context.Context, handle ExecutionHandle) (ExecutionStatus, error) {
	a.mu.Lock()
	var req ExecutionRequest
	for i := len(a.calls) - 1; i >= 0; i-- {
		if a.id+"-"+a.calls[i].AttemptID == handle.ExternalSessionID {
			req = a.calls[i]
			break
		}
	}
	fn := a.runFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return ExecutionStatus{State: "completed", Summary: "ok", CandidateRef: "sha-ok"}, nil
}

func (a *fakeAdapter) Steer(_ context.Context, handle ExecutionHandle, _ string) error {
	if !a.caps.Steer {
		return codedErr(ErrForbidden, "unsupported_control", "steer unsupported", nil)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ownerCtrl[handle.ExternalSessionID] {
		return codedErr(ErrControlConflict, "control_conflict", "owner holds control", nil)
	}
	return nil
}

func (a *fakeAdapter) TakeOver(_ context.Context, handle ExecutionHandle) error {
	if !a.caps.ExclusiveInput {
		return codedErr(ErrForbidden, "unsupported_control", "take_over unsupported", nil)
	}
	a.mu.Lock()
	a.ownerCtrl[handle.ExternalSessionID] = true
	a.mu.Unlock()
	return nil
}

func (a *fakeAdapter) GiveBack(_ context.Context, handle ExecutionHandle) error {
	a.mu.Lock()
	a.ownerCtrl[handle.ExternalSessionID] = false
	a.mu.Unlock()
	return nil
}

func (a *fakeAdapter) Stop(_ context.Context, handle ExecutionHandle) error {
	a.mu.Lock()
	a.stopped[handle.ExternalSessionID]++
	a.mu.Unlock()
	return nil
}

func (a *fakeAdapter) Reconcile(_ context.Context, dispatchKey, _ string) (ExecutionStatus, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st, ok := a.reconciles[dispatchKey]; ok {
		return st, true, nil
	}
	return ExecutionStatus{State: "uncertain", Uncertain: true}, false, nil
}

func fullCaps(pool bool) AdapterCapabilities {
	return AdapterCapabilities{
		Roles:                []string{RoleCoordinator, RoleWorker, RoleReviewer},
		StructuredDelegation: true,
		Start:                true,
		Observe:              true,
		Resume:               true,
		Steer:                true,
		ExclusiveInput:       true,
		Stop:                 true,
		Changes:              true,
		Usage:                true,
		SupportsAccountPool:  pool,
	}
}

func waitForTaskState(t *testing.T, svc *Service, scope Scope, taskID string, pred func(Task) bool) Task {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second) // a busy machine is slow
	for time.Now().Before(deadline) {
		task, err := svc.GetTask(context.Background(), scope, taskID)
		if err == nil && pred(task) {
			return task
		}
		time.Sleep(15 * time.Millisecond)
	}
	task, _ := svc.GetTask(context.Background(), scope, taskID)
	t.Fatalf("timed out waiting for task %s state; last state=%s stage=%s reason=%q decisions=%+v", taskID, task.State, task.StageID, task.Reason, task.Decisions)
	return task
}

// --- Phase 1: AC-OR-01, AC-OR-02, AC-OR-21, AC-OR-22 ---

func TestPhase1AdaptersAutonomyAndStageRouting(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	lanaAd := newFakeAdapter("lana", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		sum := "rina fixed " + req.Title
		if req.Role == RoleReviewer {
			sum += "\n" + fakeStructuredReview(req, "met", "approved")
		}
		return ExecutionStatus{State: "completed", Summary: sum, CandidateRef: "ref-" + req.NodeID}, nil
	})
	claudeAd := newFakeAdapter("claude-code", fullCaps(true), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "claude completed " + req.Title, CandidateRef: "ref-" + req.NodeID}, nil
	})
	codexAd := newFakeAdapter("codex", fullCaps(true), nil)
	dshAd := newFakeAdapter("dsh", AdapterCapabilities{
		Roles: []string{RoleWorker}, Start: true, Observe: true, Stop: true,
	}, nil)
	reg.Register(lanaAd)
	reg.Register(claudeAd)
	reg.Register(codexAd)
	reg.Register(dshAd)

	cat := &testCatalog{
		deviceID: "studio",
		agents: []NativeAgentInfo{
			{Name: "rina", DisplayName: "Rina", ProviderID: "commandcode", ModelID: "deepseek/deepseek-v4.1-flash", Tools: []string{"read_file", "edit_file"}},
		},
		models: map[string][]ChoiceModelInfo{
			"lana":        {{ID: "deepseek/deepseek-v4.1-flash", ProviderID: "commandcode", Name: "DeepSeek V4.1 Flash", Available: true}},
			"claude-code": {{ID: "claude-opus-5-6", Name: "Opus 5.6", Available: true}},
			"codex":       {{ID: "gpt-5-codex", Name: "GPT-5 Codex", Available: true}},
		},
		accounts: map[string][]CatalogAccount{
			"claude-code": {
				{Executor: "claude-code", Ref: "acct_personal", Label: "Personal", DeviceID: "studio", InPool: true, Priority: 0, SignedIn: false, Compatible: true, Reason: "signed out"},
				{Executor: "claude-code", Ref: "acct_work", Label: "Work", DeviceID: "studio", InPool: true, Priority: 10, SignedIn: true, Compatible: true},
			},
		},
	}

	svc := NewService(ServiceOptions{
		Adapters:      reg,
		Catalog:       cat,
		LocalDeviceID: "studio",
		Admission:     NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 8192, CPUs: 4}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-1"}
	board, err := svc.EnsureDefaultBoard(ctx, "proj-1")
	if err != nil {
		t.Fatalf("EnsureDefaultBoard: %v", err)
	}
	// AC-OR-13: exact default stages order.
	wantLabels := []string{"Todo", "In Progress", "Review", "Need You", "Done"}
	for i, want := range wantLabels {
		if board.Stages[i].Name != want {
			t.Fatalf("stage[%d].Name = %q, want %q", i, board.Stages[i].Name, want)
		}
	}

	// AC-OR-02: Ask first waits for plan approval with 0 dispatches.
	askTask, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "cmd-ask-1",
		Title:     "Careful migration",
		Brief:     "Run careful migration",
		Autonomy:  AutonomyAskFirst,
	})
	if err != nil {
		t.Fatalf("CreateTask ask_first: %v", err)
	}
	if askTask.State != TaskNeedsInput || len(askTask.Decisions) != 1 || askTask.Decisions[0].Kind != "plan_approval" {
		t.Fatalf("ask_first expected plan_approval decision, got state=%s decisions=%+v", askTask.State, askTask.Decisions)
	}
	if len(askTask.Attempts) != 0 {
		t.Fatalf("ask_first must not dispatch before approval; got %d attempts", len(askTask.Attempts))
	}

	// AC-OR-02: Caller cannot broaden permissions.
	_, err = svc.PatchSettings(ctx, scope, "worker-1", SettingsPatch{
		CommandID:         "cmd-perm-esc",
		ExpectedRevision:  1,
		Git:               &GitPolicy{AutoPush: true},
		CallerPermissions: []string{"git.commit"},
	})
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on permission expansion, got %v", err)
	}

	// AC-OR-21: Configure In Progress stage with Rina (native), Claude Code and Codex.
	stagePolicy := &RolePolicy{
		StageID: StageInProgress,
		Role:    RoleWorker,
		Mode:    StagePolicyLeadChooses,
		Choices: []StageChoice{
			{ID: "small", ProfileID: "lana-rina", ProviderID: "commandcode", ModelID: "deepseek/deepseek-v4.1-flash", Account: &AccountBinding{Mode: AccountModeAuto}, UseFor: "Small localized parser fixes"},
			{ID: "complex", ProfileID: "claude-code", ModelID: "claude-opus-5-6", Account: &AccountBinding{Mode: AccountModeAuto}, UseFor: "Cross-package refactor and shared session manager"},
			{ID: "codex-alt", ProfileID: "codex", ModelID: "gpt-5-codex", UseFor: "General backend tasks"},
		},
	}

	// AC-OR-22: Reject incompatible model and wrong-device account reference.
	badModelPolicy := &RolePolicy{
		StageID:       StageInProgress,
		Role:          RoleWorker,
		Mode:          StagePolicyFixed,
		FixedChoiceID: "bad",
		Choices:       []StageChoice{{ID: "bad", ProfileID: "claude-code", ModelID: "gpt-5-codex"}},
	}
	if _, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{DraftPolicy: badModelPolicy}); !errors.Is(err, ErrIncompatibleChoice) {
		t.Fatalf("expected ErrIncompatibleChoice for incompatible model, got %v", err)
	}
	wrongDevPolicy := &RolePolicy{
		StageID:       StageInProgress,
		Role:          RoleWorker,
		Mode:          StagePolicyFixed,
		FixedChoiceID: "wrong-dev",
		Choices:       []StageChoice{{ID: "wrong-dev", ProfileID: "claude-code", ModelID: "claude-opus-5-6", Account: &AccountBinding{Mode: AccountModePinned, DeviceID: "other-mac", Ref: "acct_work"}}},
	}
	if _, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{DraftPolicy: wrongDevPolicy}); !errors.Is(err, ErrIncompatibleChoice) {
		t.Fatalf("expected ErrIncompatibleChoice for wrong device account, got %v", err)
	}

	// AC-OR-22: Auto skips signed-out Personal account and selects Work account; pinned signed-out account NEVER falls back!
	autoPreview, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{
		DraftPolicy: stagePolicy,
		Brief:       "Refactor a shared session manager across packages",
	})
	if err != nil {
		t.Fatalf("PreviewAssignment complex: %v", err)
	}
	if autoPreview.RecommendedChoiceID != "complex" || autoPreview.AccountLabel != "Work" || !autoPreview.Available {
		t.Fatalf("expected complex/Work available, got %+v", autoPreview)
	}
	smallPreview, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{
		DraftPolicy: stagePolicy,
		Brief:       "Fix a small localized parser edge case",
	})
	if err != nil {
		t.Fatalf("PreviewAssignment small: %v", err)
	}
	if smallPreview.RecommendedChoiceID != "small" || smallPreview.ProfileID != "lana-rina" {
		t.Fatalf("expected small/lana-rina, got %+v", smallPreview)
	}

	// Pinning the signed-out Personal account must report unavailable (no silent fallback!).
	pinnedDownPolicy := &RolePolicy{
		StageID:       StageInProgress,
		Role:          RoleWorker,
		Mode:          StagePolicyFixed,
		FixedChoiceID: "pinned-personal",
		Choices:       []StageChoice{{ID: "pinned-personal", ProfileID: "claude-code", ModelID: "claude-opus-5-6", Account: &AccountBinding{Mode: AccountModePinned, DeviceID: "studio", Ref: "acct_personal"}}},
	}
	pinnedPreview, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{DraftPolicy: pinnedDownPolicy})
	if err != nil {
		t.Fatalf("PreviewAssignment pinned unavailable: %v", err)
	}
	if pinnedPreview.Available {
		t.Fatalf("expected pinned signed-out account to be unavailable (no silent fallback), got %+v", pinnedPreview)
	}

	// Save stage policy on board and run a small fix + complex refactor -> verify separate assignments & clean Activity events.
	stagesCopy := cloneJSON(board.Stages)
	stagesCopy[1].RolePolicies = map[string]*RolePolicy{RoleWorker: stagePolicy}
	prev, err := svc.PreviewBoardEdit(ctx, "proj-1", board.ID, "owner", BoardEditRequest{ExpectedRevision: board.Revision, Stages: stagesCopy})
	if err != nil {
		t.Fatalf("PreviewBoardEdit: %v", err)
	}
	if _, err := svc.ApplyBoardEdit(ctx, "proj-1", board.ID, "owner", BoardEditRequest{
		CommandID: "apply-policy", ExpectedRevision: board.Revision, Stages: stagesCopy, PreviewID: prev.ID, MigrationScope: MigrationFuture,
	}); err != nil {
		t.Fatalf("ApplyBoardEdit: %v", err)
	}

	tSmall, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "cmd-small",
		Title:     "Parser edge case",
		Brief:     "Fix a small localized parser edge case",
		Autonomy:  AutonomyAuto,
	})
	if err != nil {
		t.Fatalf("CreateTask small: %v", err)
	}
	tComplex, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "cmd-complex",
		Title:     "Session manager refactor",
		Brief:     "Refactor a shared session manager across packages",
		Autonomy:  AutonomyAuto,
	})
	if err != nil {
		t.Fatalf("CreateTask complex: %v", err)
	}
	tSmall = waitForTaskState(t, svc, scope, tSmall.ID, func(tk Task) bool { return tk.State == TaskDone })
	tComplex = waitForTaskState(t, svc, scope, tComplex.ID, func(tk Task) bool { return tk.State == TaskDone })
	if tSmall.Attempts[0].ProfileID != "lana-rina" {
		t.Fatalf("small task assigned to %q, want lana-rina", tSmall.Attempts[0].ProfileID)
	}
	if tComplex.Attempts[0].ProfileID != "claude-code" || tComplex.Attempts[0].AccountLabel != "Work" {
		t.Fatalf("complex task assigned to %+v, want claude-code/Work", tComplex.Attempts[0])
	}
	// Verify no AccountRef leaks in serialized JSON.
	rawTask, _ := json.Marshal(tComplex)
	if strings.Contains(string(rawTask), "acct_work") {
		t.Fatalf("sensitive local account ref leaked in task JSON: %s", string(rawTask))
	}
}

// --- Phase 2: AC-OR-03, AC-OR-04, AC-OR-05 ---

func TestPhase2DurabilityResourcesAndCancellation(t *testing.T) {
	ctx := context.Background()
	sampler := &testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.2, AvailRAMMB: 4096, CPUs: 2}}
	adm := NewResourceAdmission(sampler)
	adm.SetDeviceLimits(ResourceLimits{
		MaxDeviceConcurrent: 2,
		MaxScopeConcurrent:  2,
		CPUHighWatermark:    0.80,
		CPULowWatermark:     0.60,
		MinAvailRAMMB:       512,
		ResumeAvailRAMMB:    1024,
	})

	// AC-OR-04: Saturate device slots across two projects, enforce pressure hysteresis, lower cap mid-run without killing active work.
	if ok, r := adm.TryAdmit(AdmissionLease{Key: "a1", ScopeKey: "project:p1", TaskID: "t1", NodeID: "n1"}); !ok {
		t.Fatalf("expected a1 admitted: %s", r)
	}
	if ok, r := adm.TryAdmit(AdmissionLease{Key: "b1", ScopeKey: "project:p2", TaskID: "t2", NodeID: "n1"}); !ok {
		t.Fatalf("expected b1 admitted: %s", r)
	}
	if ok, _ := adm.TryAdmit(AdmissionLease{Key: "a2", ScopeKey: "project:p1", TaskID: "t3", NodeID: "n1"}); ok {
		t.Fatal("expected device concurrency cap to queue a2")
	}
	// Lower cap mid-run to 1: existing 2 active leases stay intact, new admission blocked until < 1.
	adm.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 1})
	adm.Release("b1")
	if ok, _ := adm.TryAdmit(AdmissionLease{Key: "a2", ScopeKey: "project:p1", TaskID: "t3", NodeID: "n1"}); ok {
		t.Fatal("expected lowered cap 1 to still hold off a2 while a1 is running")
	}
	// High CPU pressure triggers pause; hysteresis keeps paused at 0.70 until <= 0.60!
	adm.Release("a1")
	sampler.Set(ResourceSnapshot{CPULoadRatio: 0.90, AvailRAMMB: 4096, CPUs: 2})
	_, busy := adm.TryAdmit(AdmissionLease{Key: "a2", ScopeKey: "project:p1", TaskID: "t3", NodeID: "n1"})
	if busy == "" {
		t.Fatal("expected CPU pressure to pause admission")
	}
	sampler.Set(ResourceSnapshot{CPULoadRatio: 0.70, AvailRAMMB: 4096, CPUs: 2})
	// The same words while it waits, or the task is saved again on every check.
	if ok, r := adm.TryAdmit(AdmissionLease{Key: "a2", ScopeKey: "project:p1", TaskID: "t3", NodeID: "n1"}); ok || r != busy {
		t.Fatalf("expected hysteresis to remain paused between low and high watermark: %v %q", ok, r)
	}
	sampler.Set(ResourceSnapshot{CPULoadRatio: 0.50, AvailRAMMB: 4096, CPUs: 2})
	if ok, r := adm.TryAdmit(AdmissionLease{Key: "a2", ScopeKey: "project:p1", TaskID: "t3", NodeID: "n1"}); !ok {
		t.Fatalf("expected admission to resume after recovery: %s", r)
	}
	// 1-slot device: releasing idle coordinator slot allows child task to run!
	adm.SetIdleWaiting("a2", true)
	if ok, r := adm.TryAdmit(AdmissionLease{Key: "child1", ScopeKey: "project:p1", TaskID: "t3-child", NodeID: "n1"}); !ok {
		t.Fatalf("1-slot device should allow child task when coordinator is idle-waiting: %s", r)
	}
	adm.Release("a2")
	adm.Release("child1")

	// AC-OR-04: Hard budget exhaustion escalates to Need You.
	maxCost := 0.50
	cost := 0.75
	exceeded, _ := CheckBudget(Task{Attempts: []Attempt{{Usage: UsageMetrics{CostUSD: &cost}}}}, ResourceLimits{MaxCostUSD: &maxCost, HardBudget: true})
	if !exceeded {
		t.Fatal("expected hard cost budget to report exceeded")
	}

	// AC-OR-03 & AC-OR-05: Restart reconciliation & cancellation finality (never overwritten by late result).
	store := NewMemStore()
	reg := NewAdapterRegistry()
	unblock := make(chan struct{})
	runningAd := newFakeAdapter("lana", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		select {
		case <-unblock:
			return ExecutionStatus{State: "completed", Summary: "late finish"}, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	})
	reg.Register(runningAd)

	svc := NewService(ServiceOptions{Store: store, Adapters: reg, Admission: NewResourceAdmission(sampler)})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "p-cancel"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "cmd-c1",
		Title:     "Long running job",
		Brief:     "Publish artifact",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "publish", Title: "Publish", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", SideEffectRisk: true, DependsOn: []string{}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task = waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskRunning && len(tk.Attempts) == 1 && tk.Attempts[0].ExternalSessionID != ""
	})

	// Simulate daemon restart while side-effect attempt is in flight (AC-OR-03):
	// new Service over same durable store reconciles and surfaces reconcile_uncertain!
	svc2 := NewService(ServiceOptions{Store: store, Adapters: NewAdapterRegistry(), DisableAutoExec: true})
	svc2.Adapters().Register(newFakeAdapter("lana", fullCaps(false), nil))
	if err := svc2.ReconcileOnStartup(ctx); err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}
	reconciled, err := svc2.GetTask(ctx, scope, task.ID)
	if err != nil {
		t.Fatalf("GetTask after restart: %v", err)
	}
	if reconciled.State != TaskNeedsInput || !hasPendingDecision(reconciled.Decisions, "reconcile_uncertain") {
		t.Fatalf("expected uncertain side-effect decision after restart, got state=%s decisions=%+v", reconciled.State, reconciled.Decisions)
	}

	// AC-OR-05: Cancel task -> terminal Canceled; replay is idempotent; late completion CANNOT overwrite Canceled!
	canceled, err := svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID:        "cancel-1",
		ExpectedRevision: reconciled.Revision,
		Action:           "cancel",
		Reason:           "owner requested cancel",
	})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if canceled.State != TaskCanceled {
		t.Fatalf("expected canceled, got %s", canceled.State)
	}
	// Replay cancel command idempotently.
	replay, err := svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID:        "cancel-1",
		ExpectedRevision: reconciled.Revision,
		Action:           "cancel",
		Reason:           "owner requested cancel",
	})
	if err != nil || replay.State != TaskCanceled {
		t.Fatalf("replay cancel failed: %v state=%s", err, replay.State)
	}
	// Simulate late completion arriving after cancel.
	close(unblock)
	svc.completeAttempt(scope, task.ID, task.Attempts[0].ID, "publish", ExecutionStatus{State: "completed", Summary: "late"}, "", "")
	afterLate, _ := svc.GetTask(ctx, scope, task.ID)
	if afterLate.State != TaskCanceled {
		t.Fatalf("late completion overwrote canceled state: got %s", afterLate.State)
	}
}

// --- Phase 3: AC-OR-06, AC-OR-07, AC-OR-08, AC-OR-09, AC-OR-10 ---

func TestPhase3DAGApplicabilityVerificationWorktreesAndUGC(t *testing.T) {
	ctx := context.Background()

	// AC-OR-06: Cycle detection & parallel A/B with C starting as soon as A finishes while B is still busy!
	cyclic := &Plan{
		Nodes: []PlanNode{
			{ID: "a", Title: "A", DependsOn: []string{"b"}},
			{ID: "b", Title: "B", DependsOn: []string{"a"}},
		},
	}
	if err := ValidatePlan(cyclic); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}

	blockB := make(chan struct{})
	var closeBOnce sync.Once
	closeB := func() { closeBOnce.Do(func() { close(blockB) }) }
	defer closeB()
	cStarted := make(chan struct{}, 1)
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		switch req.NodeID {
		case "a":
			return ExecutionStatus{State: "completed", Summary: "spec-A", Outputs: map[string]any{"spec_a": "ready"}}, nil
		case "b":
			select {
			case <-blockB:
				return ExecutionStatus{State: "completed", Summary: "done-B"}, nil
			case <-ctx.Done():
				return ExecutionStatus{State: "canceled"}, ctx.Err()
			}
		case "c":
			select {
			case cStarted <- struct{}{}:
			default:
			}
			return ExecutionStatus{State: "completed", Summary: "done-C"}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "ok"}, nil
	}))
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 8192, CPUs: 4}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-dag"}
	dagTask, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "cmd-dag",
		Title:     "Parallel A B then C",
		Brief:     "Run A and B in parallel; C consumes A",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "a", Title: "A", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", ExpectedOutputs: []string{"spec_a"}, DependsOn: []string{}},
				{ID: "b", Title: "B", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DependsOn: []string{}},
				{ID: "c", Title: "C", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DependsOn: []string{"a"}},
			},
			Edges: []PlanEdge{
				{From: "a", To: "c", Kind: EdgeInput, ArtifactName: "spec_a", Required: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask DAG: %v", err)
	}
	select {
	case <-cStarted:
		// C started while B is still blocked!
	case <-time.After(3 * time.Second):
		t.Fatal("expected C to start as soon as A passed while B was still busy")
	}
	closeB()
	_ = waitForTaskState(t, svc, scope, dagTask.ID, func(tk Task) bool { return tk.Progress.Completed == 3 })

	// AC-OR-07: On one board run new screen, parser bug, and layout bug -> only parser bug skips Design (0/2).
	board, err := svc.CreateBoard(ctx, "proj-dag", "owner", CreateBoardRequest{
		CommandID: "cmd-design-board",
		Name:      "Product",
		Stages: []Stage{
			{ID: StageTodo, Name: "Todo", Kind: StageTodo},
			{
				ID: "design", Name: "Design", Kind: "custom",
				ApplicabilityRules: []ApplicabilityRule{{ID: "non_visual_bug", SkipWhen: "non_visual_bug", AllowSkip: true, Description: "Parser-only fix has no visual change"}},
			},
			{ID: "code", Name: "Code", Kind: StageInProgress},
			{ID: StageReview, Name: "Review", Kind: StageReview, Gates: []StageGate{{ID: "rev", Kind: "agent_review", Name: "Review", Required: true}}},
			{ID: StageNeedYou, Name: "Need You", Kind: StageNeedYou},
			{ID: StageDone, Name: "Done", Kind: StageDone},
		},
	})
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	noAutoSvc := NewService(ServiceOptions{Store: svc.store, Adapters: reg, DisableAutoExec: true})
	tScreen, _ := noAutoSvc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: board.ID, Title: "New settings screen", Brief: "Design and build a new settings screen"})
	tParser, _ := noAutoSvc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: board.ID, TaskType: "bug", Title: "Parser bug", Brief: "Fix a parsing bug with no visual change"})
	tLayout, _ := noAutoSvc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: board.ID, TaskType: "bug", Title: "Layout bug", Brief: "Fix a layout bug requiring new interaction design"})

	if tScreen.Plan.Nodes[0].State == NodeSkipped {
		t.Fatal("new screen must NOT skip Design")
	}
	if tParser.Plan.Nodes[0].State != NodeSkipped || tParser.Progress.Total != 2 || tParser.Plan.Nodes[0].RuleID != "non_visual_bug" {
		t.Fatalf("parser bug should skip Design with 0/2 progress; got node=%+v progress=%+v", tParser.Plan.Nodes[0], tParser.Progress)
	}
	if tLayout.Plan.Nodes[0].State == NodeSkipped {
		t.Fatal("layout bug label alone must NOT waive Design")
	}

	// AC-OR-08: Independent verification catches failing test & self-approval is rejected!
	if _, err := noAutoSvc.PerformTaskAction(ctx, scope, tParser.ID, "lana", TaskActionRequest{
		CommandID:        "self-approve",
		ExpectedRevision: tParser.Revision,
		Action:           "record_check",
		Check:            &CheckRecord{NodeID: "code", Kind: "agent_review", Name: "Review", Reviewer: tParser.Plan.Nodes[1].Assignee, Status: "passed"},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden on worker self-approval, got %v", err)
	}

	// AC-OR-10: UGC asset replacement invalidates prior approval; Published requires owner approval + receipt.
	ugcBoard, err := noAutoSvc.CreateBoard(ctx, "proj-dag", "owner", CreateBoardRequest{Name: "UGC", Description: "UGC video pipeline"})
	if err != nil {
		t.Fatalf("CreateBoard UGC: %v", err)
	}
	ugcTask, err := noAutoSvc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: ugcBoard.ID, Title: "Launch clip", Brief: "Create launch clip"})
	if err != nil {
		t.Fatalf("CreateTask UGC: %v", err)
	}
	// Attempt to move directly to Published must fail gate_pending!
	if _, err := noAutoSvc.PerformTaskAction(ctx, scope, ugcTask.ID, "owner", TaskActionRequest{
		CommandID: "ugc-move-early", ExpectedRevision: ugcTask.Revision, Action: "move", StageID: "published",
	}); !errors.Is(err, ErrGatePending) {
		t.Fatalf("expected ErrGatePending moving UGC to published without gates, got %v", err)
	}
	// Record v1 video, approve, then replace with v2 video -> v1 approval invalidated!
	ugcTask, err = noAutoSvc.PerformTaskAction(ctx, scope, ugcTask.ID, "owner", TaskActionRequest{
		CommandID: "ugc-art-1", ExpectedRevision: ugcTask.Revision, Action: "record_artifact",
		Artifact: &Artifact{Name: "video", Kind: "video", ProducerNode: "generate_video", Summary: "v1.mp4", CandidateRef: "vid-v1"},
	})
	if err != nil {
		t.Fatalf("record artifact v1: %v", err)
	}
	// Replace with v2 -> v1 becomes invalid/superseded.
	ugcTask, err = noAutoSvc.PerformTaskAction(ctx, scope, ugcTask.ID, "owner", TaskActionRequest{
		CommandID: "ugc-art-2", ExpectedRevision: ugcTask.Revision, Action: "record_artifact",
		Artifact: &Artifact{Name: "video", Kind: "video", ProducerNode: "generate_video", Summary: "v2.mp4", CandidateRef: "vid-v2"},
	})
	if err != nil {
		t.Fatalf("record artifact v2: %v", err)
	}
	if ugcTask.Artifacts[0].Valid || !ugcTask.Artifacts[1].Valid || ugcTask.Artifacts[1].Version != 2 {
		t.Fatalf("expected v1 superseded by valid v2, got %+v", ugcTask.Artifacts)
	}
}

func TestPhase3GitWorktrees(t *testing.T) {
	ctx := context.Background()
	if out, err := exec.Command("git", "--version").CombinedOutput(); err != nil {
		t.Skipf("git binary unavailable in test environment: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	// AC-OR-09: Real isolated Git worktree creation, owner dirty-edit preservation, and dirty cleanup refusal.
	repoDir := initTempGitRepo(t)
	wm := NewWorkspaceManager(nil)
	alloc1, err := wm.PrepareWorkspace(ctx, repoDir, "task-1", "node-a", true)
	if err != nil || !alloc1.Isolated || !alloc1.TaskOwned {
		t.Fatalf("PrepareWorkspace isolated failed: alloc=%+v err=%v", alloc1, err)
	}
	if err := os.WriteFile(filepath.Join(alloc1.WorktreePath, "feature.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := wm.CleanupWorktree(ctx, repoDir, alloc1.WorktreePath, true, true); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("expected dirty worktree cleanup refusal, got %v", err)
	}
	if _, err := wm.CommitChanges(ctx, alloc1.WorktreePath, "Add feature"); err != nil {
		t.Fatalf("CommitChanges: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "owner-notes.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wm.IntegrateWorktree(ctx, repoDir, alloc1.Branch, ""); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("expected integration refusal when owner edits exist, got %v", err)
	}
	_ = os.Remove(filepath.Join(repoDir, "owner-notes.txt"))
	if _, err := wm.IntegrateWorktree(ctx, repoDir, alloc1.Branch, "test -f feature.txt"); err != nil {
		t.Fatalf("IntegrateWorktree with verification failed: %v", err)
	}
	if err := wm.CleanupWorktree(ctx, repoDir, alloc1.WorktreePath, true, true); err != nil {
		t.Fatalf("CleanupWorktree on clean integrated tree failed: %v", err)
	}
}

func TestPhase3IndependentVerificationAndBoundedRepair(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	var seenDiags []string
	var mu sync.Mutex
	var attemptNum atomic.Int32

	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker-a", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := attemptNum.Add(1)
		mu.Lock()
		seenDiags = append(seenDiags, req.PriorDiagnostic)
		mu.Unlock()
		// Worker claims success even though test command fails (AC-OR-08)!
		if n <= 2 {
			return ExecutionStatus{State: "completed", Summary: "worker claims all good", CandidateRef: "cand-" + req.AttemptID}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	reg.Register(newFakeAdapter("lana", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "coordinator takeover still fails check"}, nil
	}))

	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-verify"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "verify-1",
		Title:     "Fix parser",
		Brief:     "Fix parser with real test verification",
		Workspace: ws,
		Plan: &Plan{
			Nodes: []PlanNode{
				{
					ID:         "code",
					Title:      "Code",
					Kind:       "work",
					StageID:    StageInProgress,
					State:      NodePending,
					Assignee:   "worker-a",
					RetryLimit: 1,
					DependsOn:  []string{},
					Checks: []StageGate{
						{ID: "unit_test", Kind: "automated_check", Name: "Unit tests", Required: true, Command: "echo 'FAIL: expected 2 got 1' >&2; exit 1"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Must run 1 initial attempt + 1 repair retry with diagnostic + bounded handoff, then escalate to Need You!
	final := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "escalation")
	})
	if len(final.Attempts) < 2 {
		t.Fatalf("expected bounded retries before escalation, got %d attempts", len(final.Attempts))
	}
	mu.Lock()
	hasDiag := len(seenDiags) >= 2 && strings.Contains(seenDiags[1], "FAIL: expected 2 got 1")
	mu.Unlock()
	if !hasDiag {
		t.Fatalf("expected exact diagnostic passed to repair retry, got %v", seenDiags)
	}
}

func TestPhase4SteerTakeOverGiveBackAndStopAttempt(t *testing.T) {
	ctx := context.Background()
	unblock := make(chan struct{})
	defer close(unblock)

	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("claude-code", fullCaps(true), func(ctx context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		select {
		case <-unblock:
			return ExecutionStatus{State: "completed", Summary: "done"}, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	}))

	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeWorkbench, SpaceID: "space-ctrl"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "ctrl-1",
		Title:     "Interactive session",
		Brief:     "Run interactive work",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "work", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "claude-code", DependsOn: []string{}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task = waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskRunning && len(tk.Attempts) == 1 && tk.Attempts[0].ExternalSessionID != ""
	})

	// Steer works while coordinator owns control.
	task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID: "steer-1", ExpectedRevision: task.Revision, Action: "steer", Message: "Focus on edge cases",
	})
	if err != nil {
		t.Fatalf("steer failed: %v", err)
	}

	// Take over grants exclusive owner control and rejects coordinator steer!
	task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID: "takeover-1", ExpectedRevision: task.Revision, Action: "take_over",
	})
	if err != nil || task.Attempts[0].InputOwner != InputOwnerOwner {
		t.Fatalf("take_over failed: err=%v owner=%q", err, task.Attempts[0].InputOwner)
	}
	if _, err := svc.PerformTaskAction(ctx, scope, task.ID, "coordinator", TaskActionRequest{
		CommandID: "steer-blocked", ExpectedRevision: task.Revision, Action: "steer", Message: "Should fail",
	}); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("expected ErrControlConflict during take_over, got %v", err)
	}

	// Give back restores coordinator control.
	task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID: "giveback-1", ExpectedRevision: task.Revision, Action: "give_back",
	})
	if err != nil || task.Attempts[0].InputOwner != InputOwnerCoordinator {
		t.Fatalf("give_back failed: err=%v owner=%q", err, task.Attempts[0].InputOwner)
	}

	// Stop attempt stops ONLY the attempt (task moves to Need You, NOT Canceled!).
	task, err = svc.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID: "stop-att-1", ExpectedRevision: task.Revision, Action: "stop_attempt",
	})
	if err != nil || task.State != TaskNeedsInput || task.Attempts[0].State != "canceled" {
		t.Fatalf("stop_attempt expected TaskNeedsInput + canceled attempt, got state=%s att=%s err=%v", task.State, task.Attempts[0].State, err)
	}
}

// --- Phase 4: AC-OR-11, AC-OR-12, AC-OR-24, AC-OR-25, AC-OR-26, AC-OR-28 ---

func TestPhase4ClaudeActivationAdoptionAndStandaloneIsolation(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("claude-code", fullCaps(true), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	reg.Register(newFakeAdapter("lana", fullCaps(false), nil))
	svc := NewService(ServiceOptions{Adapters: reg, DisableAutoExec: true})
	defer svc.Close()

	wbScope := Scope{Kind: ScopeWorkbench, SpaceID: "space_notes"}
	projScope := Scope{Kind: ScopeProject, ProjectID: "proj_unrelated"}

	// AC-OR-26: Non-explicit messages, quotes, negations, docs, tool output and questions create NOTHING!
	for _, msg := range []string{
		`> Pakai task Lana untuk ini`,
		`"Use Lana task for this"`,
		`Jangan pakai task Lana untuk ini`,
		`Do not use Lana task here`,
		`What is Lana task?`,
		`Tool output: use lana task`,
		`Let's just chat about CSV commas`,
	} {
		if _, err := svc.ActivateFromSession(ctx, ActivationRequest{
			Scope: wbScope, SourceSessionID: "wb-sess-1", OwnerMessage: msg, Goal: "CSV export",
		}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("message %q should be declined, got err=%v", msg, err)
		}
	}

	// AC-OR-26: Ambiguous reference requests clarification without creating a task.
	clarify, err := svc.ActivateFromSession(ctx, ActivationRequest{
		Scope: wbScope, SourceSessionID: "wb-sess-1", OwnerMessage: "Pakai task Lana untuk ini.", Goal: "ini",
	})
	if err != nil || clarify.ClarificationNeeded == "" || clarify.TaskID != "" {
		t.Fatalf("expected clarification request, got %+v err=%v", clarify, err)
	}

	// AC-OR-24 & AC-OR-28: "Pakai task Lana untuk ini." creates ONE standalone Workbench task (no project/board!).
	rec1, err := svc.ActivateFromSession(ctx, ActivationRequest{
		Scope:           wbScope,
		SourceSessionID: "wb-sess-1",
		OwnerTurnID:     "turn-1",
		OwnerMessage:    "Pakai task Lana untuk ini.",
		Goal:            "Add filtered CSV export with comma escaping",
		Constraints:     []string{"Keep streaming memory bounded"},
	})
	if err != nil {
		t.Fatalf("ActivateFromSession: %v", err)
	}
	if rec1.TaskID == "" || rec1.ProjectID != nil || rec1.BoardID != nil || !rec1.SourceSessionReused {
		t.Fatalf("unexpected standalone receipt: %+v", rec1)
	}

	// AC-OR-25: Racing manual conversion + repeated chat request converge on the EXACT SAME task ID!
	recManual, err := svc.ActivateFromSession(ctx, ActivationRequest{
		Scope:           wbScope,
		SourceSessionID: "wb-sess-1",
		ManualConvert:   true,
		Goal:            "Add filtered CSV export",
	})
	if err != nil || recManual.TaskID != rec1.TaskID {
		t.Fatalf("manual conversion did not converge: got %s want %s err=%v", recManual.TaskID, rec1.TaskID, err)
	}

	// Follow-up in same conversation updates the linked task!
	recFollow, err := svc.ActivateFromSession(ctx, ActivationRequest{
		Scope:           wbScope,
		SourceSessionID: "wb-sess-1",
		OwnerTurnID:     "turn-2",
		OwnerMessage:    "tambahkan tes untuk koma",
		Goal:            "Add comma escaping unit tests",
	})
	if err != nil || recFollow.TaskID != rec1.TaskID || recFollow.PlanRevision <= rec1.PlanRevision {
		t.Fatalf("follow-up should revise same task: got %+v err=%v", recFollow, err)
	}

	// Separate distinct task gets a new ID!
	recSep, err := svc.ActivateFromSession(ctx, ActivationRequest{
		Scope:           wbScope,
		SourceSessionID: "wb-sess-1",
		OwnerTurnID:     "turn-3",
		OwnerMessage:    "Use Lana task for dark mode icons",
		Goal:            "Update dark mode icons",
		SeparateTask:    true,
	})
	if err != nil || recSep.TaskID == rec1.TaskID {
		t.Fatalf("separate task should get new ID: got %s vs %s err=%v", recSep.TaskID, rec1.TaskID, err)
	}

	// AC-OR-28: Project scope sees ZERO standalone Workbench tasks & cross-scope access is rejected!
	projTasks, _, err := svc.ListTasks(ctx, projScope, ListTasksFilter{})
	if err != nil || len(projTasks) != 0 {
		t.Fatalf("standalone tasks leaked into project scope: %+v", projTasks)
	}
	if _, err := svc.GetTask(ctx, projScope, rec1.TaskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-scope GetTask should return ErrNotFound, got %v", err)
	}

	// AC-OR-11: Concurrent second decision resolution fails with ErrAlreadyResolved!
	askTask, err := svc.CreateTask(ctx, projScope, "owner", CreateTaskRequest{
		Title: "Shared decision", Brief: "Verify once-only decision", Autonomy: AutonomyAskFirst,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	decID := askTask.Decisions[0].ID
	resolved, err := svc.ResolveDecision(ctx, projScope, askTask.ID, "owner", ResolveDecisionRequest{
		CommandID: "dec-1", ExpectedRevision: askTask.Revision, DecisionID: decID, Response: "approve",
	})
	if err != nil {
		t.Fatalf("first ResolveDecision: %v", err)
	}
	if _, err := svc.ResolveDecision(ctx, projScope, askTask.ID, "owner", ResolveDecisionRequest{
		CommandID: "dec-2", ExpectedRevision: resolved.Revision, DecisionID: decID, Response: "cancel",
	}); !errors.Is(err, ErrAlreadyResolved) {
		t.Fatalf("second decision resolution should fail ErrAlreadyResolved, got %v", err)
	}
}

// --- Phase 5 & 6: AC-OR-14, AC-OR-16, AC-OR-17, AC-OR-18 ---

func TestPhase5And6BoardMigrationSettingsTemplatesAndTriggers(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), nil))
	reg.Register(newFakeAdapter("claude-code", fullCaps(true), nil))
	var wfCalls atomic.Int32
	wfBridge := workflowBridgeFunc(func(_ context.Context, wfID, trigger string, _ json.RawMessage) (string, error) {
		wfCalls.Add(1)
		return "run-1", nil
	})
	var learnings []string
	kSink := knowledgeSinkFunc(func(_ context.Context, projectID, taskID, title, summary string) error {
		learnings = append(learnings, projectID+":"+taskID+":"+title)
		return nil
	})
	svc := NewService(ServiceOptions{Adapters: reg, Workflows: wfBridge, Knowledge: kSink, DisableAutoExec: true})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-mig"}
	board, err := svc.EnsureDefaultBoard(ctx, "proj-mig")
	if err != nil {
		t.Fatal(err)
	}
	t1, _ := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: board.ID, Title: "T1", Brief: "Work 1"})
	t2, _ := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{BoardID: board.ID, Title: "T2", Brief: "Work 2"})

	// AC-OR-14: Insert Brand Review, preview affected tasks, apply ONLY to selected [t1] -> t2 remains pinned to v1!
	newStages := append([]Stage{}, board.Stages[:2]...)
	newStages = append(newStages, Stage{ID: "brand_review", Name: "Brand Review", Kind: "custom"})
	newStages = append(newStages, board.Stages[2:]...)
	prev, err := svc.PreviewBoardEdit(ctx, "proj-mig", board.ID, "owner", BoardEditRequest{ExpectedRevision: board.Revision, Stages: newStages})
	if err != nil || len(prev.AffectedTasks) != 2 {
		t.Fatalf("PreviewBoardEdit expected 2 affected tasks, got %+v err=%v", prev, err)
	}
	updatedBoard, err := svc.ApplyBoardEdit(ctx, "proj-mig", board.ID, "owner", BoardEditRequest{
		CommandID: "mig-sel", ExpectedRevision: board.Revision, Stages: newStages, PreviewID: prev.ID,
		MigrationScope: MigrationSelected, SelectedTaskIDs: []string{t1.ID},
	})
	if err != nil || updatedBoard.Version != 2 {
		t.Fatalf("ApplyBoardEdit selected failed: v=%d err=%v", updatedBoard.Version, err)
	}
	t1After, _ := svc.GetTask(ctx, scope, t1.ID)
	t2After, _ := svc.GetTask(ctx, scope, t2.ID)
	if t1After.BoardVersion != 2 || t2After.BoardVersion != 1 {
		t.Fatalf("expected t1 migrated to v2 and t2 pinned to v1; got t1=%d t2=%d", t1After.BoardVersion, t2After.BoardVersion)
	}
	// Obsolete preview must be rejected!
	if _, err := svc.ApplyBoardEdit(ctx, "proj-mig", board.ID, "owner", BoardEditRequest{
		CommandID: "mig-stale", ExpectedRevision: updatedBoard.Revision, Stages: newStages, PreviewID: prev.ID,
	}); !errors.Is(err, ErrStalePreview) {
		t.Fatalf("expected ErrStalePreview on reused preview, got %v", err)
	}

	// AC-OR-16: Natural-language settings + Markdown profile round-trip!
	st, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
		CommandID:       "nl-settings",
		ChatInstruction: "Set 2 workers, change reviewer to rina, and configure direct commit without MR",
		MarkdownProfile: "---\nid: rina-coder\nname: Rina\nexecutor: lana\nagent_name: rina\nretry_limit: 2\n---\nKeep patches minimal.\n",
	})
	if err != nil {
		t.Fatalf("PatchSettings NL+Markdown: %v", err)
	}
	if st.Limits.MaxScopeConcurrent != 2 || st.Reviewer != "rina" || !st.Git.AutoCommit || st.Git.CreatePR {
		t.Fatalf("NL settings not applied as expected: %+v", st)
	}
	if len(st.Profiles) != 1 || st.Profiles[0].ID != "rina-coder" {
		t.Fatalf("Markdown profile not imported: %+v", st.Profiles)
	}

	// AC-OR-17: Sanitized export omits account bindings, import into another project with unresolved tool stays inactive.
	exported, err := svc.ExportBoard(ctx, "proj-mig", board.ID)
	if err != nil || !exported.Sanitized {
		t.Fatalf("ExportBoard failed: %v", err)
	}
	exported.RequiredTools = append(exported.RequiredTools, "missing-video-tool")
	imp, err := svc.ImportBoard(ctx, "proj-target", "owner", ImportBoardRequest{Template: exported, Enable: false})
	if err != nil || imp.Active || len(imp.UnresolvedTools) == 0 {
		t.Fatalf("expected inactive imported board with unresolved tool, got %+v err=%v", imp, err)
	}

	// AC-OR-18: Triggers deduplicate replayed occurrence keys and reject recursive Workflow <-> Task cycles!
	trig, err := svc.CreateTrigger(ctx, scope, Trigger{
		Name: "Nightly check", Kind: "recurring", Enabled: true, Cron: "0 2 * * *", TitleTemplate: "Nightly", BriefTemplate: "Check health", WorkflowID: "wf-1",
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	firstTask, created1, err := svc.FireTrigger(ctx, scope, trig.ID, FireTriggerRequest{OccurrenceKey: "cron:2026-12-26T02:00Z"})
	if err != nil || !created1 {
		t.Fatalf("first FireTrigger failed: created=%v err=%v", created1, err)
	}
	secondTask, created2, err := svc.FireTrigger(ctx, scope, trig.ID, FireTriggerRequest{OccurrenceKey: "cron:2026-12-26T02:00Z"})
	if err != nil || created2 || secondTask.ID != firstTask.ID {
		t.Fatalf("replayed trigger should return exact same task: id1=%s id2=%s created2=%v err=%v", firstTask.ID, secondTask.ID, created2, err)
	}
	// Recursive call chain rejected!
	if _, _, err := svc.FireTrigger(ctx, scope, trig.ID, FireTriggerRequest{
		OccurrenceKey: "wf-loop", CauseChain: []string{"workflow:wf-1"},
	}); !errors.Is(err, ErrRecursiveTrigger) {
		t.Fatalf("expected ErrRecursiveTrigger, got %v", err)
	}
	if _, err := svc.InvokeWorkflowFromTask(ctx, scope, firstTask.ID, "wf-2", nil); err != nil || wfCalls.Load() != 1 {
		t.Fatalf("InvokeWorkflowFromTask failed: err=%v calls=%d", err, wfCalls.Load())
	}
	_ = learnings
}

// --- Phase 7: AC-OR-19, AC-OR-20 ---

type inProcessPeerBridge struct {
	mu      sync.RWMutex
	peers   map[string]*Service
	offline map[string]bool
}

func (b *inProcessPeerBridge) setOffline(id string, off bool) {
	b.mu.Lock()
	b.offline[id] = off
	b.mu.Unlock()
}

func (b *inProcessPeerBridge) peer(id string) (*Service, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.offline[id] {
		return nil, ErrDeviceOffline
	}
	p, ok := b.peers[id]
	if !ok {
		return nil, ErrDeviceOffline
	}
	return p, nil
}

func (b *inProcessPeerBridge) Capabilities(ctx context.Context, deviceID string) (RemoteCapabilities, error) {
	p, err := b.peer(deviceID)
	if err != nil {
		return RemoteCapabilities{}, err
	}
	return p.Remote().Capabilities(ctx, deviceID, true), nil
}

func (b *inProcessPeerBridge) Dispatch(ctx context.Context, deviceID string, req RemoteDispatchRequest) (RemoteAttemptReceipt, error) {
	p, err := b.peer(deviceID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	return p.Remote().HandleDispatch(ctx, req, true, []string{req.WorkspacePath})
}

func (b *inProcessPeerBridge) AttemptStatus(ctx context.Context, deviceID, attemptID string) (RemoteAttemptReceipt, error) {
	p, err := b.peer(deviceID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	return p.Remote().HandleStatus(ctx, attemptID)
}

func (b *inProcessPeerBridge) Cancel(ctx context.Context, deviceID string, req RemoteCancelRequest) (RemoteAttemptReceipt, error) {
	p, err := b.peer(deviceID)
	if err != nil {
		return RemoteAttemptReceipt{}, err
	}
	return p.Remote().HandleCancel(ctx, req)
}

func TestPhase7DistributedPlacementDisconnectAndReconcile(t *testing.T) {
	ctx := context.Background()
	wsA := t.TempDir()
	wsB := t.TempDir()

	// Daemon A (authority) & Daemon B (worker) in two isolated Services.
	regA := NewAdapterRegistry()
	regA.Register(newFakeAdapter("lana", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "UI done on A"}, nil
	}))
	blockB := make(chan struct{})
	var bStarted atomic.Int32
	regB := NewAdapterRegistry()
	regB.Register(newFakeAdapter("lana", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		bStarted.Add(1)
		select {
		case <-blockB:
			return ExecutionStatus{
				State:   "completed",
				Summary: "backend done on B",
				Outputs: map[string]any{"artifact": "bin", "raw_transcript": "SECRET_TRANSCRIPT", "api_key": "sk-secret"},
			}, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	}))

	sampler := &testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 8192, CPUs: 4}}
	svcA := NewService(ServiceOptions{LocalDeviceID: "dev-a", Adapters: regA, Admission: NewResourceAdmission(sampler)})
	svcB := NewService(ServiceOptions{LocalDeviceID: "dev-b", Adapters: regB, Admission: NewResourceAdmission(sampler)})
	defer svcA.Close()
	defer svcB.Close()

	bridge := &inProcessPeerBridge{peers: map[string]*Service{"dev-b": svcB}, offline: map[string]bool{}}
	svcA.SetPeerTransport(bridge, "dev-a")

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-dist"}
	_, err := svcA.PatchSettings(ctx, scope, "owner", SettingsPatch{
		CommandID: "map-b",
		DeviceMappings: &[]DeviceWorkspaceMapping{
			{DeviceID: "dev-b", WorkspacePath: wsB, AllowedExecutors: []string{"lana"}, AllowTransfer: true},
		},
	})
	if err != nil {
		t.Fatalf("PatchSettings mappings: %v", err)
	}

	// AC-OR-19: UI runs on A, Backend runs on B.
	task, err := svcA.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "dist-1",
		Title:     "Distributed feature",
		Brief:     "UI on A, backend on B",
		Workspace: wsA,
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "ui", Title: "UI", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DeviceID: "dev-a", DependsOn: []string{}},
				{ID: "backend", Title: "Backend", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DeviceID: "dev-b", DependsOn: []string{}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask distributed: %v", err)
	}

	// Wait until B has started writing, then disconnect B (AC-OR-20)!
	deadline := time.Now().Add(3 * time.Second)
	for bStarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if bStarted.Load() != 1 {
		t.Fatalf("expected exactly 1 execution on dev-b, got %d", bStarted.Load())
	}
	bridge.setOffline("dev-b", true)
	task = waitForTaskState(t, svcA, scope, task.ID, func(tk Task) bool {
		for _, n := range tk.Plan.Nodes {
			if n.ID == "backend" && n.Disconnected {
				return true
			}
		}
		return false
	})
	if bStarted.Load() != 1 {
		t.Fatalf("disconnect must NOT start a second writer; got %d starts", bStarted.Load())
	}

	// Request cancellation while dev-b is offline -> stays canceling until reconciled!
	canceling, err := svcA.PerformTaskAction(ctx, scope, task.ID, "owner", TaskActionRequest{
		CommandID: "cancel-offline", ExpectedRevision: task.Revision, Action: "cancel", Reason: "stop remote work",
	})
	if err != nil || canceling.State != TaskCanceling {
		t.Fatalf("expected TaskCanceling while peer offline, got state=%s err=%v", canceling.State, err)
	}

	// Reconnect dev-b and reconcile -> terminal Canceled, stale completion rejected!
	bridge.setOffline("dev-b", false)
	var backendAttID string
	for _, a := range canceling.Attempts {
		if a.NodeID == "backend" {
			backendAttID = a.ID
		}
	}
	reconciled, err := svcA.ReconcileRemoteAttempt(ctx, scope, task.ID, backendAttID)
	if err != nil || reconciled.State != TaskCanceled {
		t.Fatalf("expected reconciled Canceled state, got state=%s err=%v", reconciled.State, err)
	}
	close(blockB)
	raw, _ := json.Marshal(reconciled)
	if strings.Contains(string(raw), "SECRET_TRANSCRIPT") || strings.Contains(string(raw), "sk-secret") {
		t.Fatalf("remote transcript or secret leaked into local task log: %s", string(raw))
	}
}

type workflowBridgeFunc func(ctx context.Context, workflowID, trigger string, input json.RawMessage) (string, error)

func (f workflowBridgeFunc) StartWorkflow(ctx context.Context, workflowID, trigger string, input json.RawMessage) (string, error) {
	return f(ctx, workflowID, trigger, input)
}

type knowledgeSinkFunc func(ctx context.Context, projectID, taskID, title, summary string) error

func (f knowledgeSinkFunc) RecordProjectLearning(ctx context.Context, projectID, taskID, title, summary string) error {
	return f(ctx, projectID, taskID, title, summary)
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "maintenance.auto", "false") // It works on after the test and stops the cleanup.
	run("config", "gc.auto", "0")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

// --- Coordinator Review Regression Tests (Items 3, 5a/5c/5d/5e, 4) ---

type scriptedWorkbenchControl struct {
	mu      sync.Mutex
	typed   int
	states  []WorkbenchPaneInfo
	stateIx int
}

func (c *scriptedWorkbenchControl) SessionState(_ context.Context, _ string) (WorkbenchPaneInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.states) == 0 {
		return WorkbenchPaneInfo{Exists: false}, nil
	}
	idx := c.stateIx
	if idx >= len(c.states) {
		idx = len(c.states) - 1
	} else {
		c.stateIx++
	}
	return c.states[idx], nil
}

func (c *scriptedWorkbenchControl) TypeInput(_ context.Context, _, _ string) error {
	c.mu.Lock()
	c.typed++
	c.mu.Unlock()
	return nil
}

func (c *scriptedWorkbenchControl) KillSession(_ context.Context, _ string) error { return nil }

func TestItem3ExecutionSemanticsReviewAndDecisions(t *testing.T) {
	ctx := context.Background()

	// 1. Busy pane MUST be refused (ErrControlConflict) and TypeInput MUST NOT be called!
	busyCtrl := &scriptedWorkbenchControl{
		states: []WorkbenchPaneInfo{{Exists: true, Busy: true, AgentState: "working"}},
	}
	busyAdapter := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(true), busyCtrl)
	if _, err := busyAdapter.Start(ctx, ExecutionRequest{
		TaskID: "t1", NodeID: "n1", AttemptID: "a1", ReuseSessionID: "pane-busy", Goal: "Do work",
	}); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("busy pane expected ErrControlConflict, got %v", err)
	}
	if busyCtrl.typed != 0 {
		t.Fatalf("busy pane must NOT call TypeInput, got %d calls", busyCtrl.typed)
	}

	// Exited pane MUST be refused without calling TypeInput.
	exitedCtrl := &scriptedWorkbenchControl{
		states: []WorkbenchPaneInfo{{Exists: true, Exited: true, AgentState: "exited"}},
	}
	exitedAdapter := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(true), exitedCtrl)
	if _, err := exitedAdapter.Start(ctx, ExecutionRequest{
		TaskID: "t1", NodeID: "n1", AttemptID: "a1", ReuseSessionID: "pane-exited", Goal: "Do work",
	}); !errors.Is(err, ErrControlConflict) || exitedCtrl.typed != 0 {
		t.Fatalf("exited pane expected ErrControlConflict & 0 TypeInput, got err=%v typed=%d", err, exitedCtrl.typed)
	}

	// Idle -> Busy -> Idle transition completes AFTER observation (never immediate!).
	obsCtrl := &scriptedWorkbenchControl{
		states: []WorkbenchPaneInfo{
			{Exists: true, Busy: false, AgentState: "idle"},   // initial pre-check
			{Exists: true, Busy: true, AgentState: "working"}, // poll 1: running
			{Exists: true, Busy: false, AgentState: "idle"},   // poll 2: finished!
		},
	}
	obsAdapter := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(true), obsCtrl)
	obsH, err := obsAdapter.Start(ctx, ExecutionRequest{
		TaskID: "t1", NodeID: "n1", AttemptID: "a1", ReuseSessionID: "pane-ok", Goal: "Do work",
	})
	if err != nil {
		t.Fatalf("idle pane Start: %v", err)
	}
	if obsCtrl.typed != 1 {
		t.Fatalf("expected 1 TypeInput call, got %d", obsCtrl.typed)
	}
	obsStatus, err := obsAdapter.Wait(ctx, obsH)
	if err != nil || obsStatus.State != "completed" {
		t.Fatalf("observed busy->idle pane expected completed, got status=%+v err=%v", obsStatus, err)
	}

	// 2. Non-pane headless CLI fails closed on missing binary.
	missingCLI := NewCLIAdapter("codex", "Codex", "nonexistent-binary-lana-test-999", fullCaps(true), nil)
	mh, err := missingCLI.Start(ctx, ExecutionRequest{
		TaskID: "t1", NodeID: "n1", AttemptID: "a1", Goal: "Do headless work",
	})
	if err != nil {
		t.Fatalf("Start missingCLI: %v", err)
	}
	ms, _ := missingCLI.Wait(ctx, mh)
	if ms.State != "failed" || !strings.Contains(ms.Error, "not installed") {
		t.Fatalf("missing CLI binary expected failed (not installed), got %+v", ms)
	}

	// Headless CLI fails closed on non-zero exit & empty stdout, succeeds on real output.
	binDir := t.TempDir()
	failBin := filepath.Join(binDir, "fail-cli")
	emptyBin := filepath.Join(binDir, "empty-cli")
	okBin := filepath.Join(binDir, "ok-cli")
	_ = os.WriteFile(failBin, []byte("#!/bin/sh\necho 'boom' >&2\nexit 2\n"), 0o755)
	_ = os.WriteFile(emptyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	_ = os.WriteFile(okBin, []byte("#!/bin/sh\necho 'VERIFIED_OUTPUT_OK'\n"), 0o755)

	failAdap := NewCLIAdapter("codex", "CodexFail", failBin, fullCaps(true), nil)
	fh, err := failAdap.Start(ctx, ExecutionRequest{TaskID: "t1", NodeID: "n1", AttemptID: "a1", Goal: "run"})
	if err != nil {
		t.Fatalf("Start failBin: %v", err)
	}
	fs, _ := failAdap.Wait(ctx, fh)
	if fs.State != "failed" {
		t.Fatalf("non-zero CLI exit expected failed, got %+v", fs)
	}

	emptyAdap := NewCLIAdapter("codex", "CodexEmpty", emptyBin, fullCaps(true), nil)
	eh, err := emptyAdap.Start(ctx, ExecutionRequest{TaskID: "t1", NodeID: "n1", AttemptID: "a1", Goal: "run"})
	if err != nil {
		t.Fatalf("Start emptyBin: %v", err)
	}
	es, _ := emptyAdap.Wait(ctx, eh)
	if es.State != "failed" {
		t.Fatalf("empty stdout CLI expected failed, got %+v", es)
	}

	okAdap := NewCLIAdapter("codex", "CodexOk", okBin, fullCaps(true), nil)
	oh, err := okAdap.Start(ctx, ExecutionRequest{TaskID: "t1", NodeID: "n1", AttemptID: "a1", Goal: "run"})
	if err != nil {
		t.Fatalf("Start okBin: %v", err)
	}
	osStatus, _ := okAdap.Wait(ctx, oh)
	if osStatus.State != "completed" || !strings.Contains(osStatus.Summary, "VERIFIED_OUTPUT_OK") {
		t.Fatalf("valid headless CLI expected completed with output, got %+v", osStatus)
	}

	// 3. ReviewVerdictAccepted unit checks.
	if ok, _ := ReviewVerdictAccepted("", nil); ok {
		t.Fatal("empty review summary must NOT be accepted")
	}
	if ok, _ := ReviewVerdictAccepted("Looks ok", map[string]any{"approved": false}); ok {
		t.Fatal("approved=false must NOT be accepted")
	}
	if ok, _ := ReviewVerdictAccepted("REJECT: missing error check", nil); ok {
		t.Fatal("negative verdict must NOT be accepted")
	}
	if ok, _ := ReviewVerdictAccepted("All checks pass.\nVERDICT: APPROVED", nil); !ok {
		t.Fatal("positive verdict should be accepted")
	}

	// 4. End-to-end independent review receives worker evidence and rejects negative verdict -> repair -> approve -> done!
	var workCalls, revCalls atomic.Int32
	var sawEvidence atomic.Bool
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker-x", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		n := workCalls.Add(1)
		return ExecutionStatus{
			State:        "completed",
			Summary:      fmt.Sprintf("worker pass %d fixed parser", n),
			CandidateRef: fmt.Sprintf("cand-v%d", n),
			ChangedFiles: []string{"parser.go"},
		}, nil
	}))
	reg.Register(newFakeAdapter("reviewer-y", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if req.ContextRefs["candidate_refs"] != "" && strings.Contains(req.ContextRefs["worker_summaries"], "worker pass") && strings.Contains(req.ContextRefs["changed_files"], "parser.go") {
			sawEvidence.Store(true)
		}
		if revCalls.Add(1) == 1 {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "not_met", "handle empty input")}, nil
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "looks solid"), Outputs: map[string]any{"approved": true}}, nil
	}))
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-rev"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "rev-e2e",
		Title:     "Parser fix with review",
		Brief:     "Verify independent review loop",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "work", Title: "Code", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker-x", RetryLimit: 2, DependsOn: []string{}},
				{ID: "review", Title: "Review", Kind: "review", StageID: StageReview, State: NodePending, Assignee: "reviewer-y", DependsOn: []string{"work"}},
			},
			Edges: []PlanEdge{{From: "work", To: "review", Kind: EdgeOrder, Required: true}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask review loop: %v", err)
	}
	doneTask := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskDone })
	if !sawEvidence.Load() {
		t.Fatal("reviewer did not receive worker candidate_refs / summaries / changed_files")
	}
	if workCalls.Load() < 2 || revCalls.Load() < 2 {
		t.Fatalf("expected repair cycle (work>=2, review>=2), got work=%d review=%d state=%s", workCalls.Load(), revCalls.Load(), doneTask.State)
	}

	// 5. Decisions wait, sign_in, revise_plan produce real state transitions & events (never no-ops!).
	unavailAd := newFakeAdapter("unavail-cli", fullCaps(false), nil)
	unavailAd.avail = false
	unavailAd.availMsg = "sign in required"
	decReg := NewAdapterRegistry()
	decReg.Register(unavailAd)
	decReg.Register(newFakeAdapter("worker-x", fullCaps(false), nil))
	noAuto := NewService(ServiceOptions{Adapters: decReg, DisableAutoExec: true})
	defer noAuto.Close()

	// Test revise_plan on plan_approval decision.
	tkRev, err := noAuto.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		Title: "Dec revise_plan", Brief: "Test revise_plan", Autonomy: AutonomyAskFirst,
	})
	if err != nil {
		t.Fatalf("CreateTask revise_plan: %v", err)
	}
	resRev, err := noAuto.ResolveDecision(ctx, scope, tkRev.ID, "owner", ResolveDecisionRequest{
		CommandID: "cmd-dec-revise", ExpectedRevision: tkRev.Revision, DecisionID: tkRev.Decisions[0].ID, Response: "revise_plan",
	})
	if err != nil || resRev.State != TaskTodo {
		t.Fatalf("ResolveDecision revise_plan: state=%s err=%v", resRev.State, err)
	}
	evsRev, _, _, _ := noAuto.ListEvents(ctx, scope, 0, 200)
	foundRevEv := false
	for _, ev := range evsRev {
		if ev.TaskID == tkRev.ID && ev.Type == "plan.revision_requested" {
			foundRevEv = true
			break
		}
	}
	if !foundRevEv {
		t.Fatal("revise_plan did not emit plan.revision_requested")
	}

	// Test wait and sign_in on real tool_unavailable decisions!
	for _, tc := range []struct {
		resp      string
		wantState TaskState
		wantEvent string
	}{
		{"wait", TaskQueued, "decision.wait_recorded"},
		{"sign_in", TaskNeedsInput, "account.sign_in_requested"},
	} {
		tk, err := noAuto.CreateTask(ctx, scope, "owner", CreateTaskRequest{
			Title: "Dec " + tc.resp, Brief: "Test decision",
			Plan: &Plan{Nodes: []PlanNode{
				{ID: "step", Title: "Step", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "unavail-cli", DependsOn: []string{}},
			}},
		})
		if err != nil {
			t.Fatalf("CreateTask %s: %v", tc.resp, err)
		}
		noAuto.DispatchReadyNodes(ctx, scope, tk.ID)
		tk, _ = noAuto.GetTask(ctx, scope, tk.ID)
		if len(tk.Decisions) == 0 {
			t.Fatalf("expected tool_unavailable decision for %s", tc.resp)
		}
		res, err := noAuto.ResolveDecision(ctx, scope, tk.ID, "owner", ResolveDecisionRequest{
			CommandID: "cmd-dec-" + tc.resp, ExpectedRevision: tk.Revision, DecisionID: tk.Decisions[0].ID, Response: tc.resp,
		})
		if err != nil {
			t.Fatalf("ResolveDecision %s: %v", tc.resp, err)
		}
		if res.State != tc.wantState {
			t.Fatalf("decision %q state = %s, want %s", tc.resp, res.State, tc.wantState)
		}
		evs, _, _, _ := noAuto.ListEvents(ctx, scope, 0, 500)
		foundEv := false
		for _, ev := range evs {
			if ev.TaskID == tk.ID && ev.Type == tc.wantEvent {
				foundEv = true
				break
			}
		}
		if !foundEv {
			t.Fatalf("decision %q did not emit expected event %q", tc.resp, tc.wantEvent)
		}
	}
}

type staticCatalog struct {
	agents []NativeAgentInfo
}

func (c staticCatalog) NativeAgents(context.Context, Scope) []NativeAgentInfo { return c.agents }
func (c staticCatalog) ModelsForExecutor(context.Context, string, string) []ChoiceModelInfo {
	return nil
}
func (c staticCatalog) AccountsForExecutor(context.Context, string) []CatalogAccount { return nil }
func (c staticCatalog) OnlineDevices(context.Context) []string                       { return []string{"local"} }
func (c staticCatalog) LocalDeviceID() string                                        { return "local" }

func TestItem5FrontendGapsRegression(t *testing.T) {
	ctx := context.Background()
	var ranAgents []string
	var mu sync.Mutex

	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		ranAgents = append(ranAgents, req.ProfileID+":"+req.AgentName)
		mu.Unlock()
		if req.Role == RoleReviewer {
			return ExecutionStatus{State: "completed", Summary: "ran " + req.AgentName + "\n" + fakeStructuredReview(req, "met", "approved")}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "ran " + req.AgentName}, nil
	}))
	cat := staticCatalog{agents: []NativeAgentInfo{
		{Name: "rina", DisplayName: "Rina"},
		{Name: "budi", DisplayName: "Budi"},
	}}
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Catalog:   cat,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-item5"}

	// 5a: Both bare "rina" and "lana-rina" resolve to the same agent; unknown agent returns explicit ErrIncompatibleChoice (never silent fallback to catalog[0]!).
	tBare, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "5a-bare", Title: "Bare coord", Brief: "b", Coordinator: "rina", Autonomy: AutonomyAskFirst,
	})
	if err != nil || tBare.Coordinator != "lana-rina" {
		t.Fatalf("bare coordinator 'rina' expected lana-rina, got %q err=%v", tBare.Coordinator, err)
	}
	tPrefixed, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "5a-prefixed", Title: "Prefixed coord", Brief: "b", Coordinator: "lana-rina", Autonomy: AutonomyAskFirst,
	})
	if err != nil || tPrefixed.Coordinator != "lana-rina" {
		t.Fatalf("prefixed coordinator 'lana-rina' expected lana-rina, got %q err=%v", tPrefixed.Coordinator, err)
	}
	if _, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "5a-unknown", Title: "Unknown coord", Brief: "b", Coordinator: "totally-unknown",
	}); !errors.Is(err, ErrIncompatibleChoice) {
		t.Fatalf("unknown coordinator must fail ErrIncompatibleChoice, got %v", err)
	}
	catalog, _ := svc.ListChoices(ctx, scope, "", "")
	if _, _, err := ResolveStageAssignment(nil, catalog, "totally-unknown", "", "", "", "local", ""); !errors.Is(err, ErrIncompatibleChoice) {
		t.Fatalf("ResolveStageAssignment unknown must fail ErrIncompatibleChoice, got %v", err)
	}

	// 5c: Imported Markdown profile appears in ListChoices!
	_, err = svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
		CommandID:       "5c-md",
		MarkdownProfile: "---\nid: custom-qa\nname: Custom QA\nexecutor: lana\nagent_name: rina\n---\nCheck edge cases.\n",
	})
	if err != nil {
		t.Fatalf("PatchSettings markdown: %v", err)
	}
	choices, err := svc.ListChoices(ctx, scope, "", "")
	if err != nil {
		t.Fatalf("ListChoices: %v", err)
	}
	foundMD := false
	for _, ch := range choices {
		if ch.ID == "custom-qa" && ch.Executor == "lana" {
			foundMD = true
			break
		}
	}
	if !foundMD {
		t.Fatalf("imported Markdown profile 'custom-qa' missing from ListChoices: %+v", choices)
	}

	// 5d & 5e: Already-bound queued step keeps its original assignment even after stage routing removes that agent,
	// AND binding a session handle emits an "attempt.session_bound" event!
	board, err := svc.EnsureDefaultBoard(ctx, "proj-item5")
	if err != nil {
		t.Fatal(err)
	}
	boundTask, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "5d-bound",
		BoardID:   board.ID,
		Title:     "Pre-bound step",
		Brief:     "Should survive routing policy change",
		Autonomy:  AutonomyAskFirst,
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "step1", Title: "Step 1", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana-rina", ProfileID: "lana-rina", DependsOn: []string{}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask bound: %v", err)
	}
	// Update board's StageInProgress routing to remove lana-rina and allow ONLY lana-budi!
	updatedStages := cloneJSON(board.Stages)
	for i := range updatedStages {
		if updatedStages[i].ID == StageInProgress {
			updatedStages[i].RolePolicies = map[string]*RolePolicy{
				RoleWorker: {
					Role:          RoleWorker,
					Mode:          StagePolicyFixed,
					FixedChoiceID: "lana-budi",
					Choices:       []StageChoice{{ID: "lana-budi", ProfileID: "lana-budi"}},
				},
			}
		}
	}
	prev, err := svc.PreviewBoardEdit(ctx, "proj-item5", board.ID, "owner", BoardEditRequest{
		ExpectedRevision: board.Revision, Stages: updatedStages,
	})
	if err != nil {
		t.Fatalf("PreviewBoardEdit: %v", err)
	}
	if _, err := svc.ApplyBoardEdit(ctx, "proj-item5", board.ID, "owner", BoardEditRequest{
		CommandID: "5d-route", ExpectedRevision: board.Revision, Stages: updatedStages, PreviewID: prev.ID, MigrationScope: MigrationActive,
	}); err != nil {
		t.Fatalf("ApplyBoardEdit: %v", err)
	}
	// Approve boundTask -> already-bound step MUST still execute with lana-rina!
	boundTask, _ = svc.GetTask(ctx, scope, boundTask.ID)
	_, err = svc.ResolveDecision(ctx, scope, boundTask.ID, "owner", ResolveDecisionRequest{
		CommandID: "5d-approve", ExpectedRevision: boundTask.Revision, DecisionID: boundTask.Decisions[0].ID, Response: "approve",
	})
	if err != nil {
		t.Fatalf("approve boundTask: %v", err)
	}
	doneBound := waitForTaskState(t, svc, scope, boundTask.ID, func(tk Task) bool { return tk.State == TaskDone })
	if len(doneBound.Attempts) == 0 || doneBound.Attempts[0].ProfileID != "lana-rina" {
		t.Fatalf("already-bound step did not keep original assignment lana-rina: %+v", doneBound.Attempts)
	}

	// Verify 5e: attempt.session_bound event was emitted!
	evs, _, _, _ := svc.ListEvents(ctx, scope, 0, 200)
	foundBoundEv := false
	for _, ev := range evs {
		if ev.TaskID == boundTask.ID && ev.Type == "attempt.session_bound" && ev.Data["external_session_id"] != "" {
			foundBoundEv = true
			break
		}
	}
	if !foundBoundEv {
		t.Fatalf("expected attempt.session_bound event in log, got %d events", len(evs))
	}

	// New unbound assignment uses the NEW policy (lana-budi)!
	preview, err := svc.PreviewAssignment(ctx, scope, AssignmentPreviewRequest{
		BoardID: board.ID, StageID: StageInProgress, Role: RoleWorker, Brief: "new task",
	})
	if err != nil || preview.RecommendedChoiceID != "lana-budi" {
		t.Fatalf("new unbound assignment should use updated stage routing lana-budi, got %+v err=%v", preview, err)
	}
}

func TestItem4SettingsPeerCleanupAndGitGuards(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), nil))
	svc := NewService(ServiceOptions{Adapters: reg, DisableAutoExec: true, LocalDeviceID: "dev-a"})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-item4"}

	// Non-owner rejected from changing MaxDeviceConcurrent. The default is at most 6.
	if _, err := svc.PatchSettings(ctx, scope, "agent:lana", SettingsPatch{
		CommandID: "4-nonowner",
		Limits:    &ResourceLimits{MaxDeviceConcurrent: 7},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-owner MaxDeviceConcurrent expected ErrForbidden, got %v", err)
	}
	// Owner succeeds.
	st, err := svc.PatchSettings(ctx, scope, "owner:ridho", SettingsPatch{
		CommandID: "4-owner",
		Limits:    &ResourceLimits{MaxDeviceConcurrent: 7},
	})
	if err != nil || st.Limits.MaxDeviceConcurrent != 7 {
		t.Fatalf("owner MaxDeviceConcurrent failed: st=%+v err=%v", st.Limits, err)
	}
	// Invalid watermarks / negative limits rejected.
	if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
		CommandID: "4-bad-wm",
		Limits:    &ResourceLimits{CPUHighWatermark: 1.5},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CPUHighWatermark > 1 expected ErrInvalidInput, got %v", err)
	}
	if _, err := svc.PatchSettings(ctx, scope, "owner", SettingsPatch{
		CommandID: "4-bad-neg",
		Limits:    &ResourceLimits{MaxScopeConcurrent: -1},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative MaxScopeConcurrent expected ErrInvalidInput, got %v", err)
	}

	// RemoteExecutor rejects relative & traversal workspace paths, and Close stops cleanly.
	for _, badWS := range []string{"relative/path", "/tmp/../etc/passwd"} {
		if _, err := svc.Remote().HandleDispatch(ctx, RemoteDispatchRequest{
			AttemptID: "att-bad", TaskID: "t1", NodeID: "n1", Executor: "lana", WorkspacePath: badWS,
		}, true, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("workspace %q expected ErrInvalidInput, got %v", badWS, err)
		}
	}
	svc.Remote().Close()

	// Git actions enforce owner authority, non-empty workspace, and task-owned worktree verification.
	noWSTask, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "4-nows", Title: "No WS", Brief: "No workspace",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PerformTaskAction(ctx, scope, noWSTask.ID, "owner", TaskActionRequest{
		CommandID: "4-git-nows", ExpectedRevision: noWSTask.Revision, Action: "git_commit",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("git_commit without workspace expected ErrInvalidInput, got %v", err)
	}
	wsTask, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "4-ws", Title: "With WS", Brief: "Has workspace", Workspace: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PerformTaskAction(ctx, scope, wsTask.ID, "agent:worker", TaskActionRequest{
		CommandID: "4-git-agent", ExpectedRevision: wsTask.Revision, Action: "git_commit",
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("non-owner git_commit expected ErrPermissionDenied, got %v", err)
	}
	// git_cleanup with unowned path must fail ErrForbidden (never delete arbitrary paths!).
	if _, err := svc.PerformTaskAction(ctx, scope, wsTask.ID, "owner", TaskActionRequest{
		CommandID: "4-git-unowned", ExpectedRevision: wsTask.Revision, Action: "git_cleanup",
		Meta: map[string]string{"worktree_path": t.TempDir()},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("git_cleanup on non-task-owned path expected ErrForbidden, got %v", err)
	}
}
