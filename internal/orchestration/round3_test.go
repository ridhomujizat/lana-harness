package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Round 3 Point 1: Vague review ("I looked around.") MUST NOT pass; explicit
// acceptance is required, explicit rejection always wins, negative phrases in
// quoted evidence never override explicit acceptance, unclear verdict asks
// reviewer once more then escalates to owner decision, and review prompt
// includes exact verdict format instructions.
func TestRound3Point1ExplicitReviewVerdictAndUnclearRetry(t *testing.T) {
	ctx := context.Background()

	// 1. Unit tests for EvaluateReviewVerdict.
	if v, reason := EvaluateReviewVerdict("I looked around.", nil); v != VerdictUnclear || !strings.Contains(reason, "no clear verdict") {
		t.Fatalf("vague review expected VerdictUnclear, got v=%v reason=%q", v, reason)
	}
	if v, _ := EvaluateReviewVerdict("Looks great!", nil); v != VerdictUnclear {
		t.Fatalf("prose without explicit verdict line must be VerdictUnclear, got %v", v)
	}
	// Quoted negative evidence must NOT override explicit VERDICT: ACCEPTED!
	quotedAccept := "Checked the diff:\n> REJECT: old warning in test output\n```text\nCHANGES REQUESTED: sample error fixture\n```\nAll issues fixed.\nVERDICT: ACCEPTED"
	if v, reason := EvaluateReviewVerdict(quotedAccept, nil); v != VerdictAccepted {
		t.Fatalf("quoted negative text + VERDICT: ACCEPTED expected VerdictAccepted, got v=%v reason=%q", v, reason)
	}
	// Explicit outputs approved=true or verdict=accepted passes.
	if v, _ := EvaluateReviewVerdict("Checked.", map[string]any{"approved": true}); v != VerdictAccepted {
		t.Fatalf("approved=true expected VerdictAccepted, got %v", v)
	}
	if v, _ := EvaluateReviewVerdict("Checked.", map[string]any{"verdict": "approved"}); v != VerdictAccepted {
		t.Fatalf("verdict=approved expected VerdictAccepted, got %v", v)
	}
	// Explicit rejection ALWAYS wins over acceptance!
	if v, _ := EvaluateReviewVerdict("VERDICT: ACCEPTED\nVERDICT: REJECTED", nil); v != VerdictRejected {
		t.Fatalf("explicit rejection must win over acceptance, got %v", v)
	}
	if v, _ := EvaluateReviewVerdict("VERDICT: ACCEPTED", map[string]any{"approved": false}); v != VerdictRejected {
		t.Fatalf("approved=false must win over VERDICT: ACCEPTED, got %v", v)
	}

	// 2. End-to-end: Reviewer answers "I looked around." twice -> asked ONCE more
	// (worker NOT re-run), then escalates to owner decision (NEVER Done)!
	var workCalls, revCalls atomic.Int32
	var sawVerdictInstruction atomic.Bool
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		workCalls.Add(1)
		return ExecutionStatus{State: "completed", Summary: "implemented feature", CandidateRef: "c1"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		revCalls.Add(1)
		if strings.Contains(req.Instructions, "lana-review") {
			sawVerdictInstruction.Store(true)
		}
		return ExecutionStatus{State: "completed", Summary: "I looked around."}, nil
	}))
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-r3-p1"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "r3-p1-unclear",
		Title:     "Unclear review test",
		Brief:     "Ensure vague review never passes",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker", DependsOn: []string{}},
				{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
			},
			Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	escalated := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "review_unclear")
	})
	if !sawVerdictInstruction.Load() {
		t.Fatal("review prompt did not instruct executor on lana-review format")
	}
	if workCalls.Load() != 1 {
		t.Fatalf("unclear review must NOT re-run worker; workCalls=%d", workCalls.Load())
	}
	if revCalls.Load() != 2 {
		t.Fatalf("unclear review must ask reviewer once more (total 2 attempts), got %d", revCalls.Load())
	}
	if escalated.State == TaskDone {
		t.Fatal("vague review must NEVER mark task Done")
	}

	// 3. End-to-end: First vague, second explicit VERDICT: ACCEPTED -> Done!
	var rev2Calls atomic.Int32
	reg2 := NewAdapterRegistry()
	reg2.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "done", CandidateRef: "c2"}, nil
	}))
	reg2.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if rev2Calls.Add(1) == 1 {
			return ExecutionStatus{State: "completed", Summary: "I looked around."}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "Checked diff.\n" + fakeStructuredReview(req, "met", "checked diff")}, nil
	}))
	svc2 := NewService(ServiceOptions{
		Adapters:  reg2,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc2.Close()
	t2, err := svc2.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "r3-p1-recover",
		Title:     "Clarify then accept",
		Brief:     "Second try explicit accept",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker", DependsOn: []string{}},
				{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"w"}},
			},
			Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = waitForTaskState(t, svc2, scope, t2.ID, func(tk Task) bool { return tk.State == TaskDone })
	if rev2Calls.Load() != 2 {
		t.Fatalf("expected 2 review attempts, got %d", rev2Calls.Load())
	}

	// Also verify CLI prompt format includes explicit verdict instruction!
	cliPrompt := formatScopedPrompt(ExecutionRequest{TaskID: "t", Title: "Review", Role: RoleReviewer, Goal: "Check diff"})
	if !strings.Contains(cliPrompt, "VERDICT: ACCEPTED") {
		t.Fatalf("CLI review prompt missing VERDICT instruction: %q", cliPrompt)
	}
}

type failingSaveStore struct {
	*MemStore
	failSave atomic.Bool
}

func (f *failingSaveStore) SaveTask(ctx context.Context, task Task, expectedRevision int, events []Event, cmd *CommandRecord) (int64, error) {
	if f.failSave.Load() {
		return 0, errors.New("disk full")
	}
	return f.MemStore.SaveTask(ctx, task, expectedRevision, events, cmd)
}

// Round 3 Point 2: Cold restart with a BRAND NEW Service and BRAND NEW default
// BuiltinCLIAdapters (empty in-memory maps!) on the same store.
// Covers:
// - native/headless step interrupted (no side-effect risk) -> starts 1 bounded retry (never stuck in running!)
// - interrupted step WITH side-effect risk -> surfaces reconcile_uncertain decision
// - live Workbench pane still alive in core -> reattaches and waits to completion
// - SaveTask error in ReconcileOnStartup is returned, never ignored!
func TestRound3Point2ColdRestartWithFreshDefaultAdapters(t *testing.T) {
	ctx := context.Background()
	st := &failingSaveStore{MemStore: NewMemStore()}
	scope := Scope{Kind: ScopeProject, ProjectID: "proj-cold"}
	now := time.Now().UTC()

	// Seed 3 persisted active tasks as they look immediately after SIGTERM:
	// 1. Native lana step with no side-effect risk (process died on SIGTERM).
	tNative := Task{
		ID: "task-native-restart", Title: "Native crash", Brief: "Restart cleanly",
		State: TaskRunning, StageID: StageInProgress, Revision: 1,
		ProjectID: scope.ProjectID, Scope: scope, Coordinator: "lana", Reviewer: "lana",
		Autonomy: AutonomyAuto, PlanRevision: 1,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodeRunning, Assignee: "lana", RetryLimit: 1, DependsOn: []string{}},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "lana", DependsOn: []string{"w"}},
		}, Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}}},
		Attempts: []Attempt{{
			ID: "att-native-1", TaskID: "task-native-restart", PlanRevision: 1, NodeID: "w", Sequence: 1,
			State: "running", DeviceID: "local", Executor: "lana", ExternalSessionID: "lana-att-native-1",
			DispatchKey: "dk:native:1", StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	// 2. Headless CLI step WITH SideEffectRisk -> must escalate to decision, NOT auto-retry!
	tSideEffect := Task{
		ID: "task-sidefx-restart", Title: "Publish", Brief: "Side effect",
		State: TaskRunning, StageID: StageInProgress, Revision: 1,
		ProjectID: scope.ProjectID, Scope: scope, Coordinator: "codex", Reviewer: "codex",
		Autonomy: AutonomyAuto, PlanRevision: 1,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "pub", Title: "Publish", Kind: "work", StageID: StageInProgress, State: NodeRunning, Assignee: "codex", SideEffectRisk: true, DependsOn: []string{}},
		}},
		Attempts: []Attempt{{
			ID: "att-pub-1", TaskID: "task-sidefx-restart", PlanRevision: 1, NodeID: "pub", Sequence: 1,
			State: "running", DeviceID: "local", Executor: "codex", ExternalSessionID: "codex-att-pub-1",
			DispatchKey: "dk:pub:1", StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	// 3. Workbench pane still alive in core -> must reattach waiter & complete!
	tPane := Task{
		ID: "task-pane-restart", Title: "Pane alive", Brief: "Reattach pane",
		State: TaskRunning, StageID: StageInProgress, Revision: 1,
		ProjectID: scope.ProjectID, Scope: scope, Coordinator: "claude-code", Reviewer: "lana",
		Autonomy: AutonomyAuto, PlanRevision: 1,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w", Title: "Pane work", Kind: "work", StageID: StageInProgress, State: NodeRunning, Assignee: "claude-code", DependsOn: []string{}},
			{ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, StageID: StageReview, State: NodePending, Assignee: "lana", DependsOn: []string{"w"}},
		}, Edges: []PlanEdge{{From: "w", To: "r", Kind: EdgeOrder}}},
		Attempts: []Attempt{{
			ID: "att-pane-1", TaskID: "task-pane-restart", PlanRevision: 1, NodeID: "w", Sequence: 1,
			State: "running", DeviceID: "local", Executor: "claude-code", ExternalSessionID: "pane-alive-7",
			ReusedSourceSession: true, DispatchKey: "dk:pane:1", StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	for _, tk := range []Task{tNative, tSideEffect, tPane} {
		if _, err := st.SaveTask(ctx, tk, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Fresh default adapters (empty in-memory runs maps, just like after SIGTERM restart!).
	paneCtl := &spyPaneControl{
		onlySessionID: "pane-alive-7",
		states: []WorkbenchPaneInfo{
			{Exists: true, Busy: true, Agent: "claude"},  // Reconcile check: alive!
			{Exists: true, Busy: true, Agent: "claude"},  // Wait reattach pre-check
			{Exists: true, Busy: true, Agent: "claude"},  // poll 1: still working
			{Exists: true, Busy: false, Agent: "claude"}, // poll 2: idle -> completed!
		},
	}
	freshAdapters := NewAdapterRegistry()
	RegisterDefaultAdapters(freshAdapters, paneCtl)
	var nativeRetryRan atomic.Int32
	if lanaAd, ok := freshAdapters.Get("lana"); ok {
		lanaAd.(*BuiltinCLIAdapter).SetRunner(func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			if req.Role == RoleReviewer {
				return ExecutionStatus{State: "completed", Summary: "Checked.\nVERDICT: ACCEPTED"}, nil
			}
			nativeRetryRan.Add(1)
			return ExecutionStatus{State: "completed", Summary: "recovered work"}, nil
		})
	}

	svc := NewService(ServiceOptions{
		Store:     st,
		Adapters:  freshAdapters,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svc.Close()

	// Verify SaveTask error is returned, NOT silently ignored!
	st.failSave.Store(true)
	if err := svc.ReconcileOnStartup(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected SaveTask error from ReconcileOnStartup, got %v", err)
	}
	st.failSave.Store(false)
	// Reset prepared pane states in case the failing-save pass visited tPane first.
	paneCtl.mu.Lock()
	paneCtl.stateIx = 0
	paneCtl.mu.Unlock()

	// Now run real cold-restart reconciliation!
	if err := svc.ReconcileOnStartup(ctx); err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}

	// 1. Native task MUST NOT stay stuck in running — it retries once and finishes Done!
	doneNative := waitForTaskState(t, svc, scope, tNative.ID, func(tk Task) bool { return tk.State == TaskDone })
	if nativeRetryRan.Load() != 1 {
		t.Fatalf("expected 1 bounded retry for interrupted native step, got %d", nativeRetryRan.Load())
	}
	if doneNative.Attempts[0].State != "failed" {
		t.Fatalf("orphaned attempt should be failed, got %s", doneNative.Attempts[0].State)
	}

	// 2. Side-effect headless CLI task MUST surface reconcile_uncertain decision (NOT stuck in running!).
	sideFX, _ := svc.GetTask(ctx, scope, tSideEffect.ID)
	if sideFX.State != TaskNeedsInput || !hasPendingDecision(sideFX.Decisions, "reconcile_uncertain") {
		t.Fatalf("side-effect restart expected TaskNeedsInput + reconcile_uncertain, got state=%s decs=%+v", sideFX.State, sideFX.Decisions)
	}

	// 3. Live Workbench pane task MUST reattach waiter, observe busy->idle, run review, and finish Done!
	_ = waitForTaskState(t, svc, scope, tPane.ID, func(tk Task) bool { return tk.State == TaskDone })
}

// Round 3 Points 3, 4, 5, 6, 7: Real Git tests covering:
// - Point 3: Adopted baseline persisted on Attempt; missing baseline after restart refuses capture & asks decision!
// - Point 4: -z git status parsing for spaces/quotes/non-ASCII filenames; unreadable file returns error (no silent skip); SnapshotTaskWorktree error fails step!
// - Point 5: Internal snapshot/merge bypasses pre-commit hook & gpgsign; owner CommitChanges keeps hooks!
// - Point 6: Adopted session committing on HEAD + leaving uncommitted edits covers BOTH from origBaseRef in ChangedFiles & scope check!
// - Point 7: Dirty workspace notice at plan time (AskFirst decision + uncommitted_files count; Auto event)!
func TestRound3Points3To7GitBaselineStatusZHooksAdoptedAndDirtyNotice(t *testing.T) {
	ctx := context.Background()
	if out, err := exec.Command("git", "--version").CombinedOutput(); err != nil {
		t.Skipf("git binary unavailable: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	wm := NewWorkspaceManager(nil)

	// --- Point 3: Missing adopted baseline after restart MUST NOT sweep owner edits; asks decision! ---
	repoP3 := initTempGitRepo(t)
	ownerDirty := filepath.Join(repoP3, "owner-secret-wip.txt")
	if err := os.WriteFile(ownerDirty, []byte("owner private wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stP3 := NewMemStore()
	svcP3 := NewService(ServiceOptions{Store: stP3, DisableAutoExec: true})
	defer svcP3.Close()
	scopeP3 := Scope{Kind: ScopeWorkbench, SpaceID: "space-p3"}
	now := time.Now().UTC()
	baseP3 := wm.CommitSHA(ctx, repoP3)
	tkP3 := Task{
		ID: "task-p3", Title: "Adopted missing baseline", Brief: "b",
		State: TaskRunning, StageID: StageInProgress, Revision: 1, SpaceID: "space-p3",
		Scope: scopeP3, SourceSessionID: "pane-p3", Coordinator: "claude-code", Autonomy: AutonomyAuto,
		PlanRevision: 1, Workspace: repoP3,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodeRunning, Assignee: "claude-code"},
		}},
		Attempts: []Attempt{{
			ID: "att-p3", TaskID: "task-p3", PlanRevision: 1, NodeID: "w", Sequence: 1,
			State: "running", DeviceID: "local", Executor: "claude-code",
			ExternalSessionID: "pane-p3", ReusedSourceSession: true,
			HasAdoptedBaseline: false, // missing after restart!
			Workspace:          repoP3, BaseRef: baseP3, StartedAt: now,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := stP3.SaveTask(ctx, tkP3, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	afterP3, err := svcP3.ReportAdoptedAttemptResult(ctx, scopeP3, "task-p3", "pane-p3", StepReportRequest{
		AttemptID: "att-p3", Summary: "done",
	})
	if err != nil {
		t.Fatalf("ReportAdoptedAttemptResult: %v", err)
	}
	if afterP3.State != TaskNeedsInput || !hasPendingDecision(afterP3.Decisions, "reconcile_uncertain") {
		t.Fatalf("missing baseline must ask with decision instead of sweeping owner edits; got state=%s decs=%+v", afterP3.State, afterP3.Decisions)
	}
	if afterP3.Attempts[0].TaskOwnedWorktree {
		t.Fatal("missing baseline must NOT create a candidate worktree copying owner edits")
	}

	// --- Point 4: -z parsing handles spaces, quotes, non-ASCII; unreadable file is an error (never silent skip)! ---
	repoP4 := initTempGitRepo(t)
	origBaseP4 := wm.CommitSHA(ctx, repoP4)
	baseP4, err := wm.CaptureDirtyBaseline(ctx, repoP4)
	if err != nil {
		t.Fatalf("CaptureDirtyBaseline clean: %v", err)
	}
	specialNames := []string{
		"dir with spaces/file name.txt",
		`file "quoted".txt`,
		"catatan-éñ-日本語.txt",
	}
	for _, rel := range specialNames {
		full := filepath.Join(repoP4, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("content:"+rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	candAllocP4, candSHAP4, changedP4, err := wm.CaptureAdoptedSessionCandidate(ctx, repoP4, "task-p4", "n1", origBaseP4, baseP4)
	if err != nil || candSHAP4 == "" {
		t.Fatalf("CaptureAdoptedSessionCandidate special names failed: err=%v sha=%q", err, candSHAP4)
	}
	for _, rel := range specialNames {
		if !slices.Contains(changedP4, rel) {
			t.Fatalf("expected special filename %q in changed files, got %v", rel, changedP4)
		}
		if _, err := os.Stat(filepath.Join(candAllocP4.WorktreePath, rel)); err != nil {
			t.Fatalf("special filename %q missing in candidate worktree: %v", rel, err)
		}
	}
	gitChangedP4, err := wm.ChangedFiles(ctx, candAllocP4.WorktreePath, origBaseP4)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range specialNames {
		if !slices.Contains(gitChangedP4, rel) {
			t.Fatalf("ChangedFiles -z missed %q, got %v", rel, gitChangedP4)
		}
	}
	// Unreadable file MUST return an error (skip chmod check only if running as root).
	if os.Geteuid() != 0 {
		unreadable := filepath.Join(repoP4, "unreadable.txt")
		if err := os.WriteFile(unreadable, []byte("secret"), 0o000); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(unreadable, 0o644) }()
		if _, err := wm.CaptureDirtyBaseline(ctx, repoP4); err == nil {
			t.Fatal("CaptureDirtyBaseline must return error on unreadable file, not skip silently")
		}
		if _, _, _, err := wm.CaptureAdoptedSessionCandidate(ctx, repoP4, "task-p4", "n2", origBaseP4, baseP4); err == nil {
			t.Fatal("CaptureAdoptedSessionCandidate must return error on unreadable file, not skip silently")
		}
		_ = os.Chmod(unreadable, 0o644)
	}

	// --- Point 5: Internal snapshot & merge bypass owner pre-commit hook & gpgsign; owner CommitChanges keeps hooks! ---
	repoP5 := initTempGitRepo(t)
	hookPath := filepath.Join(repoP5, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho 'OWNER_HOOK_BLOCKED' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Enable gpgsign in repo config with a bogus signing program so any signed commit would fail!
	if out, err := exec.Command("git", "-C", repoP5, "config", "commit.gpgsign", "true").CombinedOutput(); err != nil {
		t.Fatalf("git config gpgsign: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", repoP5, "config", "gpg.program", "/nonexistent-gpg-bin").CombinedOutput(); err != nil {
		t.Fatalf("git config gpg.program: %v %s", err, out)
	}

	// Internal SnapshotTaskWorktree MUST succeed despite failing hook & gpgsign=true!
	wtA, err := wm.PrepareWorkspaceWithInputs(ctx, repoP5, "t-p5", "a", true, nil)
	if err != nil {
		t.Fatalf("PrepareWorkspace a: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtA.WorktreePath, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shaA, err := wm.SnapshotTaskWorktree(ctx, wtA.WorktreePath, "t-p5", "a")
	if err != nil || shaA == "" {
		t.Fatalf("internal SnapshotTaskWorktree should bypass hook & gpgsign, got err=%v", err)
	}
	wtB, err := wm.PrepareWorkspaceWithInputs(ctx, repoP5, "t-p5", "b", true, nil)
	if err != nil {
		t.Fatalf("PrepareWorkspace b: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtB.WorktreePath, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shaB, err := wm.SnapshotTaskWorktree(ctx, wtB.WorktreePath, "t-p5", "b")
	if err != nil || shaB == "" {
		t.Fatalf("internal SnapshotTaskWorktree b failed: %v", err)
	}
	// Internal candidate merge MUST also bypass hook & gpgsign!
	if _, err := wm.PrepareWorkspaceWithInputs(ctx, repoP5, "t-p5", "merge", true, []string{shaA, shaB}); err != nil {
		t.Fatalf("internal candidate merge should bypass hook & gpgsign, got err=%v", err)
	}
	// Owner-configured CommitChanges MUST keep running owner hooks (so it fails with OWNER_HOOK_BLOCKED)!
	_ = exec.Command("git", "-C", repoP5, "config", "commit.gpgsign", "false").Run()
	if err := os.WriteFile(filepath.Join(repoP5, "owner_commit.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wm.CommitChanges(ctx, repoP5, "owner commit"); err == nil || !strings.Contains(err.Error(), "OWNER_HOOK_BLOCKED") {
		t.Fatalf("owner CommitChanges must still run owner pre-commit hook, got err=%v", err)
	}

	// --- Point 6: Adopted session commits on HEAD AND leaves uncommitted edits -> BOTH in ChangedFiles & scope check! ---
	repoP6 := initTempGitRepo(t)
	if err := os.WriteFile(filepath.Join(repoP6, "owner-wip.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origBaseP6 := wm.CommitSHA(ctx, repoP6)
	baseP6, err := wm.CaptureDirtyBaseline(ctx, repoP6)
	if err != nil {
		t.Fatal(err)
	}
	// Adopted session commits an out-of-scope file directly on HEAD:
	if err := os.MkdirAll(filepath.Join(repoP6, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoP6, "backend/secret.go"), []byte("package backend\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", repoP6, "add", "backend/secret.go"},
		{"-C", repoP6, "-c", "user.name=Test", "-c", "user.email=t@t", "commit", "-m", "adopted direct commit"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// AND leaves an uncommitted edit in ui/:
	if err := os.MkdirAll(filepath.Join(repoP6, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoP6, "ui/app.ts"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	allocP6, shaP6, changedP6, err := wm.CaptureAdoptedSessionCandidate(ctx, repoP6, "task-p6", "step1", origBaseP6, baseP6)
	if err != nil || shaP6 == "" {
		t.Fatalf("CaptureAdoptedSessionCandidate commit+dirty failed: %v", err)
	}
	if allocP6.BaseRef != origBaseP6 {
		t.Fatalf("expected BaseRef preserved as %s, got %s", origBaseP6, allocP6.BaseRef)
	}
	if !slices.Contains(changedP6, "backend/secret.go") || !slices.Contains(changedP6, "ui/app.ts") || slices.Contains(changedP6, "owner-wip.txt") {
		t.Fatalf("expected BOTH committed backend/secret.go and uncommitted ui/app.ts (not owner-wip.txt), got %v", changedP6)
	}
	if outOfScope := InspectScope(changedP6, []string{"ui/"}); !slices.Contains(outOfScope, "backend/secret.go") {
		t.Fatalf("scope check must catch committed out-of-scope file backend/secret.go, got %v", outOfScope)
	}

	// --- Point 7: Dirty workspace notice at plan time (AskFirst decision & Auto event) ---
	repoP7 := initTempGitRepo(t)
	_ = os.WriteFile(filepath.Join(repoP7, "wip1.txt"), []byte("1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoP7, "wip2.txt"), []byte("2\n"), 0o644)
	svcP7 := NewService(ServiceOptions{DisableAutoExec: true})
	defer svcP7.Close()
	scopeP7 := Scope{Kind: ScopeProject, ProjectID: "proj-p7"}

	tAsk, err := svcP7.CreateTask(ctx, scopeP7, "owner", CreateTaskRequest{
		CommandID: "p7-ask", Title: "Dirty ask", Brief: "b", Workspace: repoP7, Autonomy: AutonomyAskFirst,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tAsk.Decisions) == 0 || tAsk.Decisions[0].UncommittedFiles != 2 || !strings.Contains(tAsk.Decisions[0].Reason, "2 uncommitted files") {
		t.Fatalf("AskFirst plan decision expected uncommitted_files=2 & plain sentence, got %+v", tAsk.Decisions)
	}
	rawDec, _ := json.Marshal(tAsk.Decisions[0])
	if !strings.Contains(string(rawDec), `"uncommitted_files":2`) {
		t.Fatalf("Decision JSON missing uncommitted_files: %s", string(rawDec))
	}

	tAuto, err := svcP7.CreateTask(ctx, scopeP7, "owner", CreateTaskRequest{
		CommandID: "p7-auto", Title: "Dirty auto", Brief: "b", Workspace: repoP7, Autonomy: AutonomyAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	evsP7, _, _, _ := svcP7.ListEvents(ctx, scopeP7, 0, 100)
	foundNotice := false
	for _, ev := range evsP7 {
		if ev.TaskID == tAuto.ID && ev.Type == "workspace.uncommitted_files_noticed" {
			foundNotice = true
			break
		}
	}
	if !foundNotice {
		t.Fatalf("Auto task on dirty workspace must emit workspace.uncommitted_files_noticed event")
	}
}

// Round 3 Point 8: Generated two-step plan uses task title for work step and
// "Review" for review step, and sets same_agent_review=true when reviewer is
// the same agent as the worker (keeping separate session).
func TestRound3Point8GeneratedPlanTitlesAndSameAgentReview(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lana", fullCaps(false), nil))

	// Case 1: Single agent ("rina") -> work title is task title, review is "Review", same_agent_review=true!
	svcSingle := NewService(ServiceOptions{
		Adapters:        reg,
		Catalog:         staticCatalog{agents: []NativeAgentInfo{{Name: "rina", DisplayName: "Rina"}}},
		DisableAutoExec: true,
	})
	defer svcSingle.Close()
	scope := Scope{Kind: ScopeProject, ProjectID: "proj-p8"}
	tk, err := svcSingle.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "p8-single", Title: "Fix CSV parser", Brief: "Handle quoted commas", Coordinator: "rina", Autonomy: AutonomyAskFirst,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tk.Plan.Nodes) != 2 {
		t.Fatalf("expected 2-step plan, got %d nodes", len(tk.Plan.Nodes))
	}
	if tk.Plan.Nodes[0].Title != "Fix CSV parser" || tk.Plan.Nodes[1].Title != "Review" {
		t.Fatalf("expected titles ('Fix CSV parser', 'Review'), got (%q, %q)", tk.Plan.Nodes[0].Title, tk.Plan.Nodes[1].Title)
	}
	if !tk.Plan.Nodes[1].SameAgentReview {
		t.Fatalf("expected same_agent_review=true when reviewer==worker, got %+v", tk.Plan.Nodes[1])
	}
	raw, _ := json.Marshal(tk.Plan.Nodes[1])
	if !strings.Contains(string(raw), `"same_agent_review":true`) {
		t.Fatalf("review node JSON missing same_agent_review:true: %s", string(raw))
	}

	// Case 2: Distinct reviewer ("budi") -> same_agent_review=false!
	svcPair := NewService(ServiceOptions{
		Adapters:        reg,
		Catalog:         staticCatalog{agents: []NativeAgentInfo{{Name: "rina", DisplayName: "Rina"}, {Name: "budi", DisplayName: "Budi"}}},
		DisableAutoExec: true,
	})
	defer svcPair.Close()
	tk2, err := svcPair.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "p8-pair", Title: "Add OAuth", Brief: "Implement OAuth", Coordinator: "rina", Reviewer: "budi", Autonomy: AutonomyAskFirst,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tk2.Plan.Nodes[0].Title != "Add OAuth" || tk2.Plan.Nodes[1].Title != "Review" || tk2.Plan.Nodes[1].SameAgentReview {
		t.Fatalf("distinct reviewer expected same_agent_review=false, got %+v", tk2.Plan.Nodes)
	}
}
