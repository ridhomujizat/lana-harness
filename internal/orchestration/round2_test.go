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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type spyPaneControl struct {
	mu            sync.Mutex
	onlySessionID string
	info          WorkbenchPaneInfo
	typed         []string
	killed        []string
	states        []WorkbenchPaneInfo
	stateIx       int
}

func (p *spyPaneControl) SessionState(_ context.Context, id string) (WorkbenchPaneInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.onlySessionID != "" && id != p.onlySessionID {
		return WorkbenchPaneInfo{Exists: false}, nil
	}
	if len(p.states) > 0 {
		idx := p.stateIx
		if idx >= len(p.states) {
			idx = len(p.states) - 1
		} else {
			p.stateIx++
		}
		return p.states[idx], nil
	}
	return p.info, nil
}

func (p *spyPaneControl) TypeInput(_ context.Context, _, text string) error {
	p.mu.Lock()
	p.typed = append(p.typed, text)
	p.mu.Unlock()
	return nil
}

func (p *spyPaneControl) KillSession(_ context.Context, id string) error {
	p.mu.Lock()
	p.killed = append(p.killed, id)
	p.mu.Unlock()
	return nil
}

// Round 2 Item A: Stop on a reused owner pane NEVER calls KillSession; at most
// sends Ctrl-C ("\x03") when actively running this attempt's turn. Only
// task-started sessions may be killed.
func TestRound2ItemANeverKillReusedPaneOnStop(t *testing.T) {
	ctx := context.Background()

	// 1. Reused owner pane: Stop releases assignment, sends Ctrl-C, NEVER kills!
	pane := &spyPaneControl{
		states: []WorkbenchPaneInfo{
			{Exists: true, Busy: false, Agent: "claude"}, // Start pre-check
			{Exists: true, Busy: true, Agent: "claude"},  // stay running while we Stop
		},
	}
	adap := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{
		Roles: []string{RoleWorker}, Start: true, Observe: true, Steer: true, ExclusiveInput: true, Stop: true, Terminal: true,
	}, pane)

	h, err := adap.Start(ctx, ExecutionRequest{
		TaskID: "t-a", NodeID: "n1", AttemptID: "att-1", ReuseSessionID: "owner-pane-1", Goal: "Do work",
	})
	if err != nil {
		t.Fatalf("Start reused pane: %v", err)
	}
	if !h.Reused || h.TaskStarted {
		t.Fatalf("expected Reused=true TaskStarted=false, got %+v", h)
	}
	if err := adap.Stop(ctx, h); err != nil {
		t.Fatalf("Stop reused pane: %v", err)
	}
	pane.mu.Lock()
	killedReused := slices.Clone(pane.killed)
	typedReused := slices.Clone(pane.typed)
	pane.mu.Unlock()
	if len(killedReused) != 0 {
		t.Fatalf("Stop MUST NEVER kill a reused owner pane; killed=%v", killedReused)
	}
	if !slices.Contains(typedReused, "\x03") {
		t.Fatalf("expected Ctrl-C interrupt for active dispatched turn on reused pane; typed=%v", typedReused)
	}

	// 2. Reused pane where owner called TakeOver: Stop must NOT kill AND must NOT send Ctrl-C!
	pane2 := &spyPaneControl{
		states: []WorkbenchPaneInfo{
			{Exists: true, Busy: false, Agent: "claude"},
			{Exists: true, Busy: true, Agent: "claude"},
		},
	}
	adap2 := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{
		Roles: []string{RoleWorker}, Start: true, Observe: true, Steer: true, ExclusiveInput: true, Stop: true, Terminal: true,
	}, pane2)
	h2, err := adap2.Start(ctx, ExecutionRequest{
		TaskID: "t-a2", NodeID: "n1", AttemptID: "att-2", ReuseSessionID: "owner-pane-2", Goal: "Do work",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := adap2.TakeOver(ctx, h2); err != nil {
		t.Fatalf("TakeOver: %v", err)
	}
	if err := adap2.Stop(ctx, h2); err != nil {
		t.Fatalf("Stop after TakeOver: %v", err)
	}
	pane2.mu.Lock()
	if len(pane2.killed) != 0 {
		t.Fatalf("Stop after TakeOver killed pane: %v", pane2.killed)
	}
	if slices.Contains(pane2.typed, "\x03") {
		t.Fatalf("Stop after owner TakeOver must not inject Ctrl-C: %v", pane2.typed)
	}
	pane2.mu.Unlock()

	// 3. Task-started session (Reused=false, TaskStarted=true): Stop MAY terminate it.
	pane3 := &spyPaneControl{}
	adap3 := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{
		Roles: []string{RoleWorker}, Start: true, Stop: true, Terminal: true,
	}, pane3)
	if err := adap3.Stop(ctx, ExecutionHandle{ExternalSessionID: "task-owned-pane", Reused: false, TaskStarted: true}); err != nil {
		t.Fatalf("Stop task-owned session: %v", err)
	}
	pane3.mu.Lock()
	if !slices.Contains(pane3.killed, "task-owned-pane") {
		t.Fatalf("expected KillSession on task-started session, got %v", pane3.killed)
	}
	pane3.mu.Unlock()
}

// Round 2 Item B: Reuse SourceSessionID for at most ONE compatible work step;
// sibling work steps, different executors, and review steps NEVER reuse it.
func TestRound2ItemBSourceSessionAtMostOneWorkStepNeverReview(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	reuseByNode := map[string]string{}

	reg := NewAdapterRegistry()
	claudeCaps := fullCaps(true)
	claudeCaps.Terminal = true
	reg.Register(newFakeAdapter("claude-code", claudeCaps, func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		reuseByNode[req.NodeID] = req.ReuseSessionID
		mu.Unlock()
		sum := "Done " + req.NodeID
		if req.StructuredReview {
			sum += "\n" + fakeStructuredReview(req, "met", "approved")
		}
		return ExecutionStatus{State: "completed", Summary: sum}, nil
	}))
	reg.Register(newFakeAdapter("lana", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		reuseByNode[req.NodeID] = req.ReuseSessionID
		mu.Unlock()
		sum := "Done " + req.NodeID
		if req.StructuredReview {
			sum += "\n" + fakeStructuredReview(req, "met", "approved")
		}
		return ExecutionStatus{State: "completed", Summary: sum}, nil
	}))

	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeWorkbench, SpaceID: "space-itemb"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID:       "itemb-1",
		Title:           "Split work + review",
		Brief:           "Verify single source session reuse",
		SourceSessionID: "pane-owner-99",
		Coordinator:     "claude-code",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w1", Title: "Work 1", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "claude-code", DependsOn: []string{}},
				{ID: "w2", Title: "Work 2", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "claude-code", DependsOn: []string{}},
				{ID: "w_lana", Title: "Lana Work", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DependsOn: []string{}},
				{ID: "rev", Title: "Review", Kind: "review", StageID: StageReview, State: NodePending, Assignee: "claude-code", DependsOn: []string{"w1", "w2", "w_lana"}},
			},
			Edges: []PlanEdge{
				{From: "w1", To: "rev", Kind: EdgeOrder},
				{From: "w2", To: "rev", Kind: EdgeOrder},
				{From: "w_lana", To: "rev", Kind: EdgeOrder},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	_ = waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskDone })

	mu.Lock()
	defer mu.Unlock()
	reusedCount := 0
	for _, nid := range []string{"w1", "w2"} {
		if reuseByNode[nid] == "pane-owner-99" {
			reusedCount++
		}
	}
	if reusedCount != 1 {
		t.Fatalf("expected exactly ONE compatible work step to reuse pane-owner-99, got %d (%+v)", reusedCount, reuseByNode)
	}
	if reuseByNode["w_lana"] != "" {
		t.Fatalf("different executor lana must NOT reuse owner pane, got %q", reuseByNode["w_lana"])
	}
	if reuseByNode["rev"] != "" {
		t.Fatalf("review step MUST NEVER reuse owner pane, got %q", reuseByNode["rev"])
	}
}

// Round 2 Item C: Real temporary Git repositories testing worktree handoff,
// two parallel workers, dirty owner tree preservation, review seeing combined
// candidate & diff, owner inspection on TaskDone without Git integration,
// adopted owner session diff capture, and parallel merge conflict visibility.
func TestRound2ItemCWorktreeHandoffParallelDirtyOwnerAndConflict(t *testing.T) {
	ctx := context.Background()
	if out, err := exec.Command("git", "--version").CombinedOutput(); err != nil {
		t.Skipf("git binary unavailable in sandbox: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	// --- Scenario 1: Two parallel workers + dirty owner tree + Review sees combined diff + Done preserves inspectable candidate ---
	repoDir := initTempGitRepo(t)
	ownerFile := filepath.Join(repoDir, "owner-wip.txt")
	if err := os.WriteFile(ownerFile, []byte("owner untouched wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var reviewSawBothFiles atomic.Bool
	var reviewSawDiff atomic.Bool

	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker-a", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "part_a.txt"), []byte("from worker A\n"), 0o644); err != nil {
			return ExecutionStatus{State: "failed", Error: err.Error()}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "wrote part_a.txt"}, nil
	}))
	reg.Register(newFakeAdapter("worker-b", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if err := os.WriteFile(filepath.Join(req.WorktreePath, "part_b.txt"), []byte("from worker B\n"), 0o644); err != nil {
			return ExecutionStatus{State: "failed", Error: err.Error()}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "wrote part_b.txt"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		_, errA := os.Stat(filepath.Join(req.WorktreePath, "part_a.txt"))
		_, errB := os.Stat(filepath.Join(req.WorktreePath, "part_b.txt"))
		_, errOwner := os.Stat(filepath.Join(req.WorktreePath, "owner-wip.txt"))
		if errA == nil && errB == nil && os.IsNotExist(errOwner) {
			reviewSawBothFiles.Store(true)
		}
		if strings.Contains(req.ContextRefs["diff"], "from worker A") && strings.Contains(req.ContextRefs["diff"], "from worker B") {
			reviewSawDiff.Store(true)
		}
		return ExecutionStatus{State: "completed", Summary: "Verified combined A+B.\n" + fakeStructuredReview(req, "met", "verified combined A+B")}, nil
	}))

	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-git-c"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "git-c-1",
		Title:     "Parallel A and B",
		Brief:     "Verify combined candidate handoff",
		Workspace: repoDir,
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "a", Title: "Part A", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker-a", DependsOn: []string{}},
				{ID: "b", Title: "Part B", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "worker-b", DependsOn: []string{}},
				{ID: "rev", Title: "Review", Kind: "review", StageID: StageReview, State: NodePending, Assignee: "reviewer", DependsOn: []string{"a", "b"}},
			},
			Edges: []PlanEdge{{From: "a", To: "rev", Kind: EdgeOrder}, {From: "b", To: "rev", Kind: EdgeOrder}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask parallel git: %v", err)
	}
	done := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskDone })

	if !reviewSawBothFiles.Load() {
		t.Fatal("review worktree did not contain combined part_a.txt + part_b.txt (or leaked owner-wip.txt)")
	}
	if !reviewSawDiff.Load() {
		t.Fatal("reviewer did not receive combined unified diff of worker A and worker B")
	}
	if done.CandidateWorktree == "" || done.CandidateBranch == "" || done.CandidateRef == "" {
		t.Fatalf("Done task must expose inspectable candidate fields, got wt=%q branch=%q ref=%q", done.CandidateWorktree, done.CandidateBranch, done.CandidateRef)
	}
	if _, err := os.Stat(filepath.Join(done.CandidateWorktree, "part_a.txt")); err != nil {
		t.Fatalf("part_a.txt missing in preserved CandidateWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(done.CandidateWorktree, "part_b.txt")); err != nil {
		t.Fatalf("part_b.txt missing in preserved CandidateWorktree: %v", err)
	}
	// Owner's dirty file MUST be completely untouched!
	ownerBytes, err := os.ReadFile(ownerFile)
	if err != nil || string(ownerBytes) != "owner untouched wip\n" {
		t.Fatalf("owner dirty file was modified or lost: %q err=%v", string(ownerBytes), err)
	}

	// --- Scenario 2: Adopted owner session editing in main repo without sweeping in unrelated dirty owner file ---
	wm := NewWorkspaceManager(nil)
	origBase := wm.CommitSHA(ctx, repoDir)
	baseline, err := wm.CaptureDirtyBaseline(ctx, repoDir)
	if err != nil {
		t.Fatalf("CaptureDirtyBaseline: %v", err)
	}
	adoptedFile := filepath.Join(repoDir, "adopted_work.txt")
	if err := os.WriteFile(adoptedFile, []byte("from adopted claude session\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	candAlloc, candSHA, stepFiles, err := wm.CaptureAdoptedSessionCandidate(ctx, repoDir, "task-adopt", "step-1", origBase, baseline)
	if err != nil || !candAlloc.TaskOwned || candSHA == "" {
		t.Fatalf("CaptureAdoptedSessionCandidate failed: alloc=%+v sha=%q err=%v", candAlloc, candSHA, err)
	}
	if !slices.Contains(stepFiles, "adopted_work.txt") || slices.Contains(stepFiles, "owner-wip.txt") {
		t.Fatalf("expected only adopted_work.txt captured, got %v", stepFiles)
	}
	if _, err := os.Stat(filepath.Join(candAlloc.WorktreePath, "owner-wip.txt")); !os.IsNotExist(err) {
		t.Fatal("unrelated owner-wip.txt must NOT be swept into adopted candidate worktree")
	}
	if b, err := os.ReadFile(ownerFile); err != nil || string(b) != "owner untouched wip\n" {
		t.Fatalf("owner-wip.txt altered during adopted capture: %q err=%v", string(b), err)
	}

	// --- Scenario 3: Parallel workers conflicting on the same file -> visible candidate_conflict decision, NEVER silent loss! ---
	conflictRepo := initTempGitRepo(t)
	regC := NewAdapterRegistry()
	regC.Register(newFakeAdapter("w1", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		_ = os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("line from worker 1\n"), 0o644)
		return ExecutionStatus{State: "completed", Summary: "w1 edited README"}, nil
	}))
	regC.Register(newFakeAdapter("w2", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		_ = os.WriteFile(filepath.Join(req.WorktreePath, "README.md"), []byte("conflicting line from worker 2\n"), 0o644)
		return ExecutionStatus{State: "completed", Summary: "w2 edited README"}, nil
	}))
	regC.Register(newFakeAdapter("rev", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "approved")}, nil
	}))
	svcC := NewService(ServiceOptions{
		Adapters:  regC,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svcC.Close()

	cScope := Scope{Kind: ScopeProject, ProjectID: "proj-git-conflict"}
	cTask, err := svcC.CreateTask(ctx, cScope, "owner", CreateTaskRequest{
		CommandID: "git-conflict-1",
		Title:     "Conflicting parallel edits",
		Brief:     "Trigger merge conflict on README.md",
		Workspace: conflictRepo,
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w1", Title: "W1", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "w1", DependsOn: []string{}},
				{ID: "w2", Title: "W2", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "w2", DependsOn: []string{}},
				{ID: "rev", Title: "Review", Kind: "review", StageID: StageReview, State: NodePending, Assignee: "rev", DependsOn: []string{"w1", "w2"}},
			},
			Edges: []PlanEdge{{From: "w1", To: "rev", Kind: EdgeOrder}, {From: "w2", To: "rev", Kind: EdgeOrder}},
		},
	})
	if err != nil {
		t.Fatalf("CreateTask conflict: %v", err)
	}
	blocked := waitForTaskState(t, svcC, cScope, cTask.ID, func(tk Task) bool {
		return tk.State == TaskNeedsInput && hasPendingDecision(tk.Decisions, "candidate_conflict")
	})
	if !strings.Contains(blocked.Reason, "conflict") {
		t.Fatalf("expected visible conflict reason, got %q", blocked.Reason)
	}
}

type reconcileStubAdapter struct {
	id         string
	reconcile  func(dispatchKey, extID string) (ExecutionStatus, bool, error)
	waitCh     chan ExecutionStatus
	waitStatus ExecutionStatus
}

func (a *reconcileStubAdapter) ID() string   { return a.id }
func (a *reconcileStubAdapter) Name() string { return a.id }
func (a *reconcileStubAdapter) Capabilities() AdapterCapabilities {
	return fullCaps(false)
}
func (a *reconcileStubAdapter) Available(context.Context) (bool, string) { return true, "" }
func (a *reconcileStubAdapter) Start(_ context.Context, req ExecutionRequest) (ExecutionHandle, error) {
	return ExecutionHandle{ExternalSessionID: a.id + "-" + req.AttemptID}, nil
}
func (a *reconcileStubAdapter) Observe(context.Context, ExecutionHandle) (ExecutionStatus, error) {
	return ExecutionStatus{State: "running"}, nil
}
func (a *reconcileStubAdapter) Wait(ctx context.Context, _ ExecutionHandle) (ExecutionStatus, error) {
	if a.waitCh != nil {
		select {
		case st := <-a.waitCh:
			return st, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	}
	return a.waitStatus, nil
}
func (a *reconcileStubAdapter) Steer(context.Context, ExecutionHandle, string) error { return nil }
func (a *reconcileStubAdapter) TakeOver(context.Context, ExecutionHandle) error      { return nil }
func (a *reconcileStubAdapter) GiveBack(context.Context, ExecutionHandle) error      { return nil }
func (a *reconcileStubAdapter) Stop(context.Context, ExecutionHandle) error          { return nil }
func (a *reconcileStubAdapter) Reconcile(_ context.Context, dk, ext string) (ExecutionStatus, bool, error) {
	return a.reconcile(dk, ext)
}

// Round 2 Item E: ReconcileOnStartup routes BOTH "completed" and "running"
// reconciled attempts through verification, gates, next dispatch, and task
// completion, exactly once.
func TestRound2ItemEReconcileOnStartupRunsFullPipelineOnce(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	scope := Scope{Kind: ScopeProject, ProjectID: "proj-rec-e"}
	ws := t.TempDir()

	// Seed a persisted task whose work attempt was "running" before daemon restart.
	now := time.Now().UTC()
	seedTask := func(id, extID string, checkCmd string) Task {
		var checks []StageGate
		if checkCmd != "" {
			checks = []StageGate{{ID: "chk-1", Kind: "automated_check", Name: "Verify", Required: true, Command: checkCmd}}
		}
		tk := Task{
			ID:           id,
			Title:        "Reconcile " + id,
			Brief:        "Verify full pipeline after restart",
			State:        TaskRunning,
			StageID:      StageInProgress,
			Revision:     1,
			ProjectID:    scope.ProjectID,
			Scope:        scope,
			Coordinator:  "worker-e",
			Reviewer:     "reviewer-e",
			Autonomy:     AutonomyAuto,
			PlanRevision: 1,
			Workspace:    ws,
			Plan: Plan{
				Revision: 1,
				Nodes: []PlanNode{
					{ID: "work", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodeRunning, Assignee: "worker-e", Checks: checks, RetryLimit: 0, DependsOn: []string{}},
					{ID: "rev", Title: "Review", Kind: "review", StageID: StageReview, State: NodePending, Assignee: "reviewer-e", DependsOn: []string{"work"}},
				},
				Edges: []PlanEdge{{From: "work", To: "rev", Kind: EdgeOrder}},
			},
			Attempts: []Attempt{
				{
					ID: "att-" + id, TaskID: id, PlanRevision: 1, NodeID: "work", Sequence: 1,
					State: "running", DeviceID: "local", Executor: "worker-e",
					ExternalSessionID: extID, DispatchKey: "dk-" + id, Workspace: ws, StartedAt: now,
				},
			},
			CreatedAt: now, UpdatedAt: now,
		}
		if _, err := st.SaveTask(ctx, tk, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		return tk
	}

	// Task 1: Reconcile reports "completed" -> MUST run verification check, dispatch review, and finish TaskDone!
	tComp := seedTask("task-rec-comp", "ext-comp", "true")
	// Task 2: Reconcile reports "running" -> MUST spawn live waiter; when Wait completes, dispatch review & finish TaskDone!
	tRun := seedTask("task-rec-run", "ext-run", "true")

	waitCh := make(chan ExecutionStatus, 1)
	var reviewRuns atomic.Int32
	reg := NewAdapterRegistry()
	reg.Register(&reconcileStubAdapter{
		id:     "worker-e",
		waitCh: waitCh,
		reconcile: func(_, extID string) (ExecutionStatus, bool, error) {
			if extID == "ext-comp" {
				return ExecutionStatus{State: "completed", Summary: "finished before restart", CandidateRef: "cand-comp"}, true, nil
			}
			return ExecutionStatus{State: "running"}, true, nil
		},
	})
	reg.Register(newFakeAdapter("reviewer-e", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		reviewRuns.Add(1)
		return ExecutionStatus{State: "completed", Summary: "Verified after restart.\nVERDICT: ACCEPTED"}, nil
	}))

	svc := NewService(ServiceOptions{
		Store:     st,
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}}),
	})
	defer svc.Close()
	if _, err := svc.EnsureDefaultBoard(ctx, scope.ProjectID); err != nil {
		t.Fatal(err)
	}

	if err := svc.ReconcileOnStartup(ctx); err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}

	// Task 1 completes review -> Done!
	done1 := waitForTaskState(t, svc, scope, tComp.ID, func(tk Task) bool { return tk.State == TaskDone })
	if done1.Plan.Nodes[1].State != NodePassed {
		t.Fatalf("reconciled completed task must run review before Done, got %+v", done1.Plan.Nodes)
	}
	// Calling ReconcileOnStartup again must be an idempotent no-op (exactly once)!
	if err := svc.ReconcileOnStartup(ctx); err != nil {
		t.Fatalf("second ReconcileOnStartup: %v", err)
	}

	// Task 2 is still running until its live waiter receives completion!
	cur2, _ := svc.GetTask(ctx, scope, tRun.ID)
	if cur2.State == TaskDone {
		t.Fatal("still-running reconciled task should wait for Wait() before completing")
	}
	waitCh <- ExecutionStatus{State: "completed", Summary: "finished after reattach", CandidateRef: "cand-run"}
	done2 := waitForTaskState(t, svc, scope, tRun.ID, func(tk Task) bool { return tk.State == TaskDone })
	if done2.Plan.Nodes[1].State != NodePassed {
		t.Fatalf("reattached running task must run review before Done, got %+v", done2.Plan.Nodes)
	}
	if reviewRuns.Load() != 2 {
		t.Fatalf("expected exactly 2 review runs (1 per task), got %d", reviewRuns.Load())
	}
}

// Round 2 Item G: Steer, TakeOver, GiveBack return clear not_running or
// unsupported_control errors instead of nil, and allowed_actions matches.
func TestRound2ItemGControlErrorsAndAllowedActions(t *testing.T) {
	ctx := context.Background()

	// 1. BuiltinCLIAdapter without live run returns not_running; non-reused returns unsupported_control.
	pane := &spyPaneControl{info: WorkbenchPaneInfo{Exists: true, Busy: false}}
	cli := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{
		Roles: []string{RoleWorker}, Start: true, Steer: true, ExclusiveInput: true, Stop: true, Terminal: true,
	}, pane)
	if err := cli.Steer(ctx, ExecutionHandle{ExternalSessionID: "missing", Reused: true}, "hi"); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("Steer without live run expected ErrControlConflict, got %v", err)
	}
	if err := cli.TakeOver(ctx, ExecutionHandle{ExternalSessionID: "missing", Reused: true}); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("TakeOver without live run expected ErrControlConflict, got %v", err)
	}
	if err := cli.GiveBack(ctx, ExecutionHandle{ExternalSessionID: "missing", Reused: true}); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("GiveBack without live run expected ErrControlConflict, got %v", err)
	}

	// 2. Native non-interactive adapter (Steer=false, ExclusiveInput=false):
	// allowed_actions MUST NOT list steer/take_over/give_back, and calling them returns ErrForbidden!
	unblock := make(chan struct{})
	defer close(unblock)
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	if lanaAd, ok := reg.Get("lana"); ok {
		lanaAd.(*BuiltinCLIAdapter).SetRunner(func(ctx context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
			select {
			case <-unblock:
				return ExecutionStatus{State: "completed", Summary: "done"}, nil
			case <-ctx.Done():
				return ExecutionStatus{State: "canceled"}, ctx.Err()
			}
		})
	}
	svc := NewService(ServiceOptions{
		Adapters:  reg,
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 2}}),
	})
	defer svc.Close()

	scope := Scope{Kind: ScopeProject, ProjectID: "proj-itemg"}
	task, err := svc.CreateTask(ctx, scope, "owner", CreateTaskRequest{
		CommandID: "itemg-1",
		Title:     "Native run",
		Brief:     "Non-interactive controls check",
		Plan: &Plan{
			Nodes: []PlanNode{
				{ID: "w", Title: "Work", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "lana", DependsOn: []string{}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	running := waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool {
		return tk.State == TaskRunning && len(tk.Attempts) == 1 && tk.Attempts[0].ExternalSessionID != ""
	})
	for _, forbidden := range []string{"steer", "take_over", "give_back"} {
		if slices.Contains(running.AllowedActions, forbidden) {
			t.Fatalf("non-interactive native attempt must NOT advertise %q in allowed_actions: %v", forbidden, running.AllowedActions)
		}
		if _, err := svc.PerformTaskAction(ctx, scope, running.ID, "owner", TaskActionRequest{
			CommandID: "try-" + forbidden, ExpectedRevision: running.Revision, Action: forbidden, Message: "hi",
		}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("calling %q on non-interactive attempt expected ErrForbidden, got %v", forbidden, err)
		}
	}

	// 3. Stale running attempt in store with NO live handle on daemon returns ErrControlConflict (not_running) and omits controls!
	stOnly := NewMemStore()
	svcNoLive := NewService(ServiceOptions{Store: stOnly, Adapters: reg, DisableAutoExec: true})
	defer svcNoLive.Close()
	now := time.Now().UTC()
	staleTask := Task{
		ID: "task-nolive", Title: "No live", Brief: "b", State: TaskRunning, StageID: StageInProgress, Revision: 1,
		ProjectID: "proj-itemg", Scope: scope, Coordinator: "claude-code", Autonomy: AutonomyAuto, PlanRevision: 1,
		Plan:      Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Title: "W", Kind: "work", State: NodeRunning, Assignee: "claude-code"}}},
		Attempts:  []Attempt{{ID: "att-nolive", TaskID: "task-nolive", NodeID: "w", State: "running", Executor: "claude-code", DeviceID: "local", InputOwner: InputOwnerCoordinator, StartedAt: now}},
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := stOnly.SaveTask(ctx, staleTask, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	gotNoLive, _ := svcNoLive.GetTask(ctx, scope, "task-nolive")
	if slices.Contains(gotNoLive.AllowedActions, "steer") || slices.Contains(gotNoLive.AllowedActions, "take_over") {
		t.Fatalf("attempt with no live handle must NOT advertise steer/take_over: %v", gotNoLive.AllowedActions)
	}
	for _, act := range []string{"steer", "take_over", "give_back"} {
		if _, err := svcNoLive.PerformTaskAction(ctx, scope, "task-nolive", "owner", TaskActionRequest{
			CommandID: "nolive-" + act, ExpectedRevision: gotNoLive.Revision, Action: act, Message: "hi",
		}); !errors.Is(err, ErrControlConflict) {
			t.Fatalf("no-live %q expected ErrControlConflict (not_running), got %v", act, err)
		}
	}
}

// Round 2 Item H: Short stable display key per scope ("NL-1", "NL-2"), unique
// per project or space, immutable across updates, serialized as JSON "key".
func TestRound2ItemHTaskDisplayKey(t *testing.T) {
	ctx := context.Background()
	projects := staticProjectResolver{
		"proj_nl": {ID: "proj_nl", Name: "New Lana", Folder: t.TempDir()},
	}
	svc := NewService(ServiceOptions{Projects: projects, DisableAutoExec: true})
	defer svc.Close()

	projScope := Scope{Kind: ScopeProject, ProjectID: "proj_nl"}
	t1, err := svc.CreateTask(ctx, projScope, "owner", CreateTaskRequest{CommandID: "k1", Title: "First", Brief: "a"})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := svc.CreateTask(ctx, projScope, "owner", CreateTaskRequest{CommandID: "k2", Title: "Second", Brief: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if t1.Key != "NL-1" || t2.Key != "NL-2" {
		t.Fatalf("expected NL-1 and NL-2, got %q and %q", t1.Key, t2.Key)
	}

	// Key appears in JSON as "key" and stays immutable across updates!
	raw, _ := json.Marshal(t1)
	if !strings.Contains(string(raw), `"key":"NL-1"`) {
		t.Fatalf("JSON missing \"key\":\"NL-1\": %s", string(raw))
	}
	updated, err := svc.PerformTaskAction(ctx, projScope, t1.ID, "owner", TaskActionRequest{
		CommandID: "k1-cancel", ExpectedRevision: t1.Revision, Action: "cancel", Reason: "done",
	})
	if err != nil || updated.Key != "NL-1" {
		t.Fatalf("key must remain immutable across updates, got %q err=%v", updated.Key, err)
	}

	// Separate Workbench space gets its own independent sequence!
	wbScope := Scope{Kind: ScopeWorkbench, SpaceID: "space_notes"}
	wt1, err := svc.CreateTask(ctx, wbScope, "owner", CreateTaskRequest{CommandID: "wk1", Title: "WB 1", Brief: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if wt1.Key == "" || !strings.HasSuffix(wt1.Key, "-1") {
		t.Fatalf("expected independent Workbench key ending in -1, got %q", wt1.Key)
	}
}

type staticProjectResolver map[string]ProjectInfo

func (r staticProjectResolver) GetProject(_ context.Context, id string) (ProjectInfo, error) {
	p, ok := r[id]
	if !ok {
		return ProjectInfo{}, ErrNotFound
	}
	return p, nil
}
