package orchestration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQuotaFallbackCarriesCheckpoint(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "a", Label: "one", Priority: 1}, CatalogAccount{Ref: "b", Label: "two", Priority: 2}, CatalogAccount{Ref: "c", Label: "three", Priority: 3}), []StageChoice{{ID: "plan", ProfileID: "plan"}}, func(r ExecutionRequest) ExecutionStatus {
		if r.AccountLabel == "one" {
			st := noQuotaLeft("plan", ", resets in 3h")
			if r.WorktreePath == "" {
				t.Error("missing worktree")
			} else if err := os.WriteFile(filepath.Join(r.WorktreePath, "checkpoint.txt"), []byte("saved"), 0600); err != nil {
				t.Error(err)
			}
			return st
		}
		if b, err := os.ReadFile(filepath.Join(r.WorktreePath, "checkpoint.txt")); r.Checkpoint == "" || err != nil || string(b) != "saved" {
			t.Errorf("lost checkpoint on %s: %s", r.AccountLabel, r.Checkpoint)
		}
		if r.AccountLabel == "two" {
			return noQuotaLeft("plan", ", resets in 3h")
		}
		return ExecutionStatus{State: "completed", Summary: "done"}
	})
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	dir := initTempGitRepo(t)
	saveReviewB(t, s, Task{ID: "task", Title: "task", Workspace: dir, Scope: scope, ProjectID: scope.ProjectID, BoardID: board.ID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "plan", Plan: Plan{Revision: 1, Nodes: []PlanNode{{ID: "a", Title: "a", Kind: "work", StageID: StageInProgress, State: NodePending}, {ID: "b", Kind: "work", State: NodeSkipped}}}})
	s.DispatchReadyNodes(t.Context(), scope, "task")
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput })
	if len(task.Attempts) != 3 || task.Attempts[0].Checkpoint == "" || task.Attempts[2].State != "completed" {
		t.Fatalf("attempts %d state %s reason %s", len(task.Attempts), task.State, task.Reason)
	}
}

func TestStepAccountReassignment(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "private", Label: "third", Priority: 1}, CatalogAccount{Ref: "p", Label: "paid", Paid: true}), []StageChoice{{ID: "plan", ProfileID: "plan"}}, nil)
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	task := Task{Scope: scope, ProjectID: scope.ProjectID, Coordinator: "plan", Plan: Plan{Nodes: []PlanNode{{ID: "w", Title: "fix", Kind: "work", ProfileID: "plan", Assignee: "plan", ChoiceID: "plan", StageID: StageInProgress, State: NodePassed, CandidateRef: "existing", AccountAuto: true}}}}
	for _, label := range []string{"missing", "private", "paid", "third"} {
		plan, _, err := s.applyPlanStepEdit(t.Context(), scope, &task, TaskActionRequest{Steps: []ActivationStep{{ID: "w", Account: label}}}, board.Stages)
		if label != "third" {
			if err == nil {
				t.Fatalf("accepted %s", label)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		c := planChange{plan: plan, redo: []string{"w"}}
		task.keepReassignedWork(c)
		n := plan.Nodes[0]
		if n.AccountLabel != label || n.AccountAuto || !n.Pinned || n.ResumeRef != "existing" {
			t.Fatalf("binding %+v", n)
		}
		plan.Nodes[0].ScopePaths = []string{"other"}
		task.keepReassignedWork(c)
		if plan.Nodes[0].ResumeRef != "" {
			t.Fatal("kept checkpoint outside revised scope")
		}
	}
}

func TestLegacyQuotaRecovery(t *testing.T) {
	dir := initTempGitRepo(t)
	git := func(args ...string) string { return gitTestCommand(t, dir, args...) }
	base := git("rev-parse", "HEAD")
	add := func(name string) string {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", name)
		git("commit", "-m", "Lana candidate: task/w")
		return git("rev-parse", "HEAD")
	}
	git("checkout", "-b", "lana/first")
	first := add("work")
	git("checkout", "-b", "lana/paused", base)
	paused := add("tests")
	task := Task{Scope: Scope{Kind: ScopeProject}, ID: "task", Attempts: []Attempt{
		{NodeID: "w", State: "failed", InputKey: "same", ErrorCode: CodeQuotaExhausted, StartRef: base, TaskOwnedWorktree: true, WorktreeBranch: "lana/first"},
		{NodeID: "w", State: "canceled", InputKey: "same", StartRef: base, Checkpoint: paused, TaskOwnedWorktree: true, Error: pausedAttempt},
	}}
	n := PlanNode{Kind: "work", ID: "w", ResumeRef: paused}
	s := Service{workspace: NewWorkspaceManager(nil)}
	a := WorktreeAllocation{TaskOwned: true, WorktreePath: dir, StartRef: paused}
	task.Attempts[0].InputKey = "different"
	if ref, err := s.recoverQuotaWork(t.Context(), task, n, &a); ref != "" || err != nil {
		t.Fatal(ref, err)
	}
	task.Attempts[0].InputKey = "same"
	if ref, err := s.recoverQuotaWork(t.Context(), task, n, &a); ref != first || err != nil {
		t.Fatal(ref, err)
	}
	if git("show", "HEAD:work") != "work" || git("show", "HEAD:tests") != "tests" || a.StartRef == paused {
		t.Fatal("missing work")
	}
}

func TestReviewCorrectionBoundToCandidate(t *testing.T) {
	n := PlanNode{ID: "review", RetryCount: 1}
	task := Task{Attempts: []Attempt{{NodeID: "review", State: "failed", CandidateRef: "one", ID: "a"}}}
	var s Service
	s.reviewDrafts.Store("a", "observations")
	if s.reviewCorrection(task, n, "two") != "" || !strings.Contains(s.reviewCorrection(task, n, "one"), "observations") || s.reviewCorrection(task, n, "one") != "" {
		t.Fatal("wrong draft")
	}
}

func TestWorkerUsageAndReadSignal(t *testing.T) {
	var log strings.Builder
	r := eventReader{log: &log}
	for range 3 {
		r.tool("read_file", map[string]any{"path": "a"})
	}
	r.line([]byte(`{"event":"result","result":{"usage":{"input_tokens":10,"cache_read_tokens":2,"output_tokens":7}}}`))
	if r.usage.InputTokens != 12 || r.usage.OutputTokens != 7 || !strings.Contains(log.String(), "repeated read") {
		t.Fatal(r.usage, log.String())
	}
	r.line([]byte(`{"type":"result","usage":{"input_tokens":10,"cache_read_input_tokens":5,"output_tokens":4}}`))
	if r.usage.InputTokens != 15 || r.usage.OutputTokens != 4 {
		t.Fatal(r.usage)
	}
}

func TestIndependentRepairGroups(t *testing.T) {
	task := Task{Scope: Scope{Kind: ScopeProject}, DoneWhen: []DoneWhenItem{goalItem("done")}, Plan: Plan{Nodes: []PlanNode{
		{ID: "ui", Kind: "work", State: NodePassed, ScopePaths: []string{"ui"}},
		{ID: "server", Kind: "work", State: NodePassed, ScopePaths: []string{"server"}},
		{ID: "review", Kind: "review", DependsOn: []string{"ui", "server"}},
	}}, Findings: []Finding{bug("ui/a", "button"), bug("server/b", "cache")}}
	n := &task.Plan.Nodes[2]
	if !task.queueRepair(n, nil, time.Now()) || task.RepairCount != 1 {
		t.Fatal("wrong round")
	}
	for _, id := range []string{"ui", "server"} {
		node := task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, id)]
		if !task.repairingStep(id) || node.State != NodePending {
			t.Fatal("not repairing", id)
		}
		task.workerPrompt(&node)
		if strings.Contains(node.Instructions, "button") != (id == "ui") || strings.Contains(node.Instructions, "cache") != (id == "server") {
			t.Fatal(node.Instructions)
		}
	}
}

func TestConflictingQuotaEditsStaySeparate(t *testing.T) {
	dir := initTempGitRepo(t)
	git := func(args ...string) string { return gitTestCommand(t, dir, args...) }
	base := git("rev-parse", "HEAD")
	save := func(branch string) string {
		git("checkout", "-b", branch, base)
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(branch), 0600); err != nil {
			t.Fatal(err)
		}
		git("commit", "-am", "Lana candidate: task/w")
		return git("rev-parse", "HEAD")
	}
	save("lana/first")
	paused := save("lana/paused")
	task := Task{Scope: Scope{Kind: ScopeProject}, ID: "task", Attempts: []Attempt{
		{NodeID: "w", State: "failed", InputKey: "same", ErrorCode: CodeQuotaExhausted, StartRef: base, TaskOwnedWorktree: true, WorktreeBranch: "lana/first"},
		{NodeID: "w", State: "canceled", InputKey: "same", StartRef: base, Checkpoint: paused, TaskOwnedWorktree: true, Error: pausedAttempt},
	}}
	s := Service{workspace: NewWorkspaceManager(nil)}
	a := WorktreeAllocation{TaskOwned: true, WorktreePath: dir, StartRef: paused}
	n := PlanNode{Kind: "work", ID: "w", ResumeRef: paused}
	if _, err := s.recoverQuotaWork(t.Context(), task, n, &a); err == nil || git("status", "--porcelain") != "" || git("rev-parse", "HEAD") != paused {
		t.Fatal("overwrote conflicting edits")
	}
}

func TestAutoAccountLabelIsNotAPin(t *testing.T) {
	item := ChoiceCatalogItem{Accounts: []ChoiceAccountInfo{{Ref: "a", Label: "dup", Available: true, InPool: true}, {Ref: "b", Label: "dup", Available: true, InPool: true}}}
	if _, err := item.stepAccount("dup", "local"); err == nil {
		t.Fatal("ambiguous account accepted")
	}
	if agentChanged(PlanNode{}, PlanNode{AccountAuto: true, AccountLabel: "second"}) {
		t.Fatal("auto became a plan change")
	}
}

func TestEditedStepUsesRequestedAccountAfterResume(t *testing.T) {
	s, scope := quotaRun(t, accountsOf("plan", CatalogAccount{Ref: "automatic", Label: "first", Priority: 1}, CatalogAccount{Ref: "requested", Label: "third", Priority: 3}),
		[]StageChoice{{ID: "plan", ProfileID: "plan"}}, func(r ExecutionRequest) ExecutionStatus {
			if r.AccountRef != "requested" || r.AccountLabel != "third" {
				t.Errorf("wrong account %q", r.AccountLabel)
			}
			return noQuotaLeft("plan", "")
		})
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	n := PlanNode{ID: "a", Title: "A", Kind: "work", Goal: "finish", ProfileID: "plan", ChoiceID: "plan", Assignee: "plan", StageID: StageInProgress, State: NodePending, AccountAuto: true, AccountLabel: "first"}
	task := Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, BoardID: board.ID, State: TaskRunning, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "plan", Pause: &TaskPause{State: PausePaused}, Plan: Plan{Revision: 1, Nodes: []PlanNode{n}}}
	saveReviewB(t, s, task)
	changed, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{ExpectedRevision: 1, Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "a", Step: &ActivationStep{Account: "third"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if changed.Pause == nil || len(changed.Attempts) > 0 || changed.Plan.Nodes[0].AccountLabel != "third" {
		t.Fatal("pin was not saved on paused step")
	}
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "resume", ExpectedRevision: changed.Revision}); err != nil {
		t.Fatal(err)
	}
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput || v.State == TaskDone })
	if len(got.Attempts) != 1 || got.Attempts[0].AccountLabel != "third" || pendingOf(got, quotaDecision) == nil {
		t.Fatal("pin lost or silent fallback", got.Reason)
	}
}
