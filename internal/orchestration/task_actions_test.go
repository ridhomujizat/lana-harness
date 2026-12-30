package orchestration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func newTaskActionService(t *testing.T, reg *AdapterRegistry, autoExec bool) *Service {
	t.Helper()
	s := NewService(ServiceOptions{
		Adapters:        reg,
		EvidenceHome:    t.TempDir(),
		DisableAutoExec: !autoExec,
		Admission:       NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}}),
	})
	t.Cleanup(s.Close)
	return s
}

func taskActionScope(t *testing.T, s *Service) Scope {
	t.Helper()
	scope := Scope{Kind: ScopeProject, ProjectID: "task-actions"}
	if _, err := s.EnsureDefaultBoard(t.Context(), scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	return scope
}

func findPlanNode(nodes []PlanNode, id string) PlanNode {
	for _, n := range nodes {
		if n.ID == id {
			return n
		}
	}
	return PlanNode{}
}

func TestRetryNoteReachesNextAttemptAndClearsOnSuccess(t *testing.T) {
	reg := NewAdapterRegistry()
	var mu sync.Mutex
	var diags []string
	longTail := strings.Repeat("é", 2100)
	note := "Please fix the parser edge case\nAPI_KEY=super-secret\n" + longTail
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		diags = append(diags, req.PriorDiagnostic)
		mu.Unlock()
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	s := newTaskActionService(t, reg, false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
		StageID: StageNeedYou, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "w", Kind: "work", Title: "work", Goal: "work", Assignee: "worker", StageID: StageInProgress, State: NodeNeedsInput, RetryLimit: 1,
		}}},
		Attempts: []Attempt{{
			ID: "a1", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "failed", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk1",
		}},
	}
	saveReviewB(t, s, task)

	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "retry", NodeID: "w", Message: note, ExpectedRevision: task.Revision,
	}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Plan.Nodes[0].RetryNote
	if !strings.Contains(stored, "Please fix the parser edge case") || strings.Contains(stored, "super-secret") {
		t.Fatalf("retry note not stored/redacted: %q", stored)
	}
	wantStored := RedactSensitive("Please fix the parser edge case\nAPI_KEY=super-secret\n" + longTail)
	if !utf8.ValidString(stored) || stored != wantStored {
		t.Fatalf("retry note stored/redacted wrong: valid=%v runes=%d want=%d", utf8.ValidString(stored), utf8.RuneCountInString(stored), utf8.RuneCountInString(wantStored))
	}

	s.DispatchReadyNodes(t.Context(), scope, task.ID)
	s.wg.Wait()
	mu.Lock()
	if len(diags) != 1 || !strings.Contains(diags[0], "Retry note from the owner/leader:") || !strings.Contains(diags[0], "Please fix the parser edge case") || strings.Contains(diags[0], "super-secret") {
		t.Fatalf("next attempt prior diagnostic = %q", diags)
	}
	mu.Unlock()

	got, err = s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan.Nodes[0].RetryNote != "" {
		t.Fatalf("retry note not cleared after success: %q", got.Plan.Nodes[0].RetryNote)
	}
}

func gitTestCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestRetryStartsFromPreviousCandidate(t *testing.T) {
	dir := initTempGitRepo(t)
	base := gitTestCommand(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "candidate.txt"), []byte("from-candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, dir, "add", "candidate.txt")
	gitTestCommand(t, dir, "commit", "-m", "candidate")
	candidate := gitTestCommand(t, dir, "rev-parse", "HEAD")
	gitTestCommand(t, dir, "branch", "cand", candidate)
	gitTestCommand(t, dir, "reset", "--hard", base)

	reg := NewAdapterRegistry()
	sawCandidate := false
	var seenPath string
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		seenPath = req.WorktreePath
		if req.WorktreePath != "" {
			if _, err := os.Stat(filepath.Join(req.WorktreePath, "candidate.txt")); err == nil {
				sawCandidate = true
			}
		}
		return ExecutionStatus{State: "completed", Summary: "ok"}, nil
	}))
	s := newTaskActionService(t, reg, false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
		StageID: StageNeedYou, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Workspace: dir,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "w", Kind: "work", Title: "work", Goal: "work", Assignee: "worker", StageID: StageInProgress, State: NodeFailed, CandidateRef: candidate, RetryLimit: 1,
		}}},
		Attempts: []Attempt{{
			ID: "a1", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "completed", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk1", CandidateRef: candidate,
		}},
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "retry", NodeID: "w", ExpectedRevision: task.Revision})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got.Plan.Nodes[0].CandidateRef != candidate {
		t.Fatalf("retry lost candidate ref: got %q want %q", got.Plan.Nodes[0].CandidateRef, candidate)
	}
	s.DispatchReadyNodes(t.Context(), scope, task.ID)
	s.wg.Wait()
	if !sawCandidate {
		t.Fatalf("retried attempt did not start from previous candidate (worktree=%q)", seenPath)
	}
}

func TestRevisePlanStepsChangesOneStepOnly(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	oldCheck := StageGate{ID: "g", Kind: "automated_check", Name: "old", Required: true, Command: "old"}
	otherCheck := StageGate{ID: "g2", Kind: "automated_check", Name: "keep", Required: true, Command: "keep"}
	newCheck := StageGate{ID: "g3", Kind: "automated_check", Name: "new", Required: true, Command: "new"}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-w", Checks: []StageGate{oldCheck}},
			{ID: "other", Kind: "work", Title: "Other", Goal: "Other", Assignee: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-other", Checks: []StageGate{otherCheck}},
		}, Edges: []PlanEdge{}},
		Checks: []CheckRecord{
			{ID: "c1", TaskID: "task", NodeID: "w", Kind: "automated_check", Name: "old", Status: "passed", CandidateRef: "cand-w"},
			{ID: "c2", TaskID: "task", NodeID: "other", Kind: "automated_check", Name: "keep", Status: "passed", CandidateRef: "cand-other"},
		},
		Evidence: []Evidence{
			{ID: "e1", RequestID: "r1", NodeID: "w", CandidateRef: "cand-w", Status: "valid"},
			{ID: "e2", RequestID: "r2", NodeID: "other", CandidateRef: "cand-other", Status: "valid"},
		},
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action:           "revise_plan",
		ExpectedRevision: task.Revision,
		Steps: []ActivationStep{
			{ID: "w", Title: "Work updated", Goal: "Work", Agent: "worker", Checks: []StageGate{newCheck}},
			{ID: "other", Title: "Other", Goal: "Other", Agent: "worker", Checks: []StageGate{otherCheck}},
			{ID: "new", Title: "New step", Agent: "worker"},
		},
	})
	if err != nil {
		t.Fatalf("revise_plan steps: %v", err)
	}
	if got.PlanRevision != 2 {
		t.Fatalf("plan revision = %d, want 2", got.PlanRevision)
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if w.Title != "Work updated" || w.State != NodePending || !stageGatesEqual(w.Checks, []StageGate{oldCheck, newCheck}) || w.CandidateRef != "cand-w" {
		t.Fatalf("changed step = %+v", w)
	}
	other := findPlanNode(got.Plan.Nodes, "other")
	if other.Title != "Other" || other.State != NodePassed || other.CandidateRef != "cand-other" || !stageGatesEqual(other.Checks, []StageGate{otherCheck}) {
		t.Fatalf("untouched step changed = %+v", other)
	}
	added := findPlanNode(got.Plan.Nodes, "new")
	if added.Title != "New step" || added.State != NodePending || added.Assignee != "worker" {
		t.Fatalf("added step = %+v", added)
	}
	checkStatus := map[string]string{}
	for _, c := range got.Checks {
		checkStatus[c.ID] = c.Status
	}
	if checkStatus["c1"] != "invalidated" || checkStatus["c2"] != "passed" {
		t.Fatalf("check statuses = %v", checkStatus)
	}
	evStatus := map[string]string{}
	for _, e := range got.Evidence {
		evStatus[e.ID] = e.Status
	}
	if evStatus["e1"] != "outdated" || evStatus["e2"] != "valid" {
		t.Fatalf("evidence statuses = %v", evStatus)
	}
}

func TestRevisePlanStepsStopsChangedRunningStep(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			var peer *reviewDPeer
			if remote {
				peer = &reviewDPeer{final: "canceled"}
				s.SetPeerTransport(peer, s.LocalDeviceID())
			}
			scope := taskActionScope(t, s)
			device := s.LocalDeviceID()
			if remote {
				device = "peer"
			}
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
				StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
				Plan: Plan{Revision: 1, Nodes: []PlanNode{{
					ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning,
				}}},
				Attempts: []Attempt{{
					ID: "att-w", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: device, DispatchKey: "dk",
				}},
			}
			saveReviewB(t, s, task)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
				Action: "revise_plan", ExpectedRevision: task.Revision,
				Steps: []ActivationStep{{ID: "w", Title: "Changed title", Agent: "worker"}},
			})
			if err != nil {
				t.Fatalf("revise_plan: %v", err)
			}
			if got.Attempts[0].State != "canceled" {
				t.Fatalf("running attempt state = %s, want canceled", got.Attempts[0].State)
			}
			if got.Plan.Nodes[0].State != NodePending {
				t.Fatalf("changed node state = %s, want pending", got.Plan.Nodes[0].State)
			}
			if remote && peer.cancels != 1 {
				t.Fatalf("remote cancel calls = %d, want 1", peer.cancels)
			}
		})
	}
}

func TestSkipStopsRunningAttemptAndKeepsTaskRunning(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	var mu sync.Mutex
	calls := map[string]int{}
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(true), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		calls[req.NodeID]++
		mu.Unlock()
		select {
		case <-release:
			return ExecutionStatus{State: "completed", Summary: "ok"}, nil
		case <-ctx.Done():
			return ExecutionStatus{State: "canceled"}, ctx.Err()
		}
	}))
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "a", Kind: "work", Title: "A", Assignee: "worker", StageID: StageInProgress, State: NodeRunning},
			{ID: "b", Kind: "work", Title: "B", Assignee: "worker", StageID: StageInProgress, State: NodePending},
		}},
		Attempts: []Attempt{{
			ID: "att-a", NodeID: "a", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk",
		}},
	}
	saveReviewB(t, s, task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "skip", NodeID: "a", Reason: "no longer needed", ExpectedRevision: task.Revision,
	})
	if err != nil {
		t.Fatalf("skip: %v", err)
	}
	if got.Plan.Nodes[0].State != NodeSkipped {
		t.Fatalf("skipped node state = %s", got.Plan.Nodes[0].State)
	}
	if got.Attempts[0].State != "canceled" {
		t.Fatalf("skipped node attempt state = %s, want canceled", got.Attempts[0].State)
	}
	if got.State != TaskRunning || got.StageID != StageInProgress {
		t.Fatalf("skip changed task to state=%s stage=%s", got.State, got.StageID)
	}
	got = waitForTaskState(t, s, scope, task.ID, func(tk Task) bool {
		return slices.ContainsFunc(tk.Attempts, func(a Attempt) bool { return a.NodeID == "b" })
	})
	releaseAll()
	s.wg.Wait()
	mu.Lock()
	if calls["b"] == 0 {
		t.Fatal("other ready node b was not dispatched after skip")
	}
	mu.Unlock()
	got, _ = s.GetTask(t.Context(), scope, task.ID)
	if b := findPlanNode(got.Plan.Nodes, "b"); b.State == NodeSkipped {
		t.Fatalf("node b skipped unexpectedly: %+v", b)
	}
}

func TestStopAttemptOnSkippedStepOnlyStopsAttempt(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto,
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "a", Kind: "work", Title: "A", Assignee: "worker", StageID: StageInProgress, State: NodeSkipped, Reason: "not needed",
		}}},
		Attempts: []Attempt{{
			ID: "att-a", NodeID: "a", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(),
		}},
	}
	saveReviewB(t, s, task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "stop_attempt", AttemptID: "att-a", ExpectedRevision: task.Revision,
	})
	if err != nil {
		t.Fatalf("stop_attempt: %v", err)
	}
	if got.Plan.Nodes[0].State != NodeSkipped {
		t.Fatalf("skipped node state = %s, want skipped", got.Plan.Nodes[0].State)
	}
	if got.State != TaskRunning || got.StageID != StageInProgress {
		t.Fatalf("stop_attempt changed task to state=%s stage=%s", got.State, got.StageID)
	}
	if got.Attempts[0].State != "canceled" {
		t.Fatalf("attempt state = %s, want canceled", got.Attempts[0].State)
	}
	events, _, _, err := s.ListEvents(t.Context(), scope, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == "attempt.stopped" {
			found = true
		}
	}
	if !found {
		t.Fatal("attempt.stopped event not emitted")
	}
}

func TestLateResultDoesNotChangeSkippedNode(t *testing.T) {
	for _, attState := range []string{"running", "canceled"} {
		t.Run(attState, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
				StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto,
				Plan: Plan{Revision: 1, Nodes: []PlanNode{{
					ID: "a", Kind: "work", Title: "A", Assignee: "worker", StageID: StageInProgress, State: NodeSkipped, Reason: "skipped",
				}}},
				Attempts: []Attempt{{
					ID: "att-a", NodeID: "a", TaskID: "task", PlanRevision: 1, State: attState, Executor: "worker", DeviceID: s.LocalDeviceID(),
				}},
			}
			saveReviewB(t, s, task)
			s.completeAttempt(scope, task.ID, "att-a", "a", ExecutionStatus{State: "completed", CandidateRef: "cand", Summary: "done"}, "", "")
			got, err := s.GetTask(t.Context(), scope, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Plan.Nodes[0].State != NodeSkipped {
				t.Fatalf("late result changed skipped node to %s", got.Plan.Nodes[0].State)
			}
			if got.State != TaskRunning || got.StageID != StageInProgress {
				t.Fatalf("late result changed task to state=%s stage=%s", got.State, got.StageID)
			}
		})
	}
}

func TestRevisePlanCommandIDHashCoversStepsAndRemoveSteps(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodePending},
			{ID: "w2", Kind: "work", Title: "W2", Assignee: "worker", StageID: StageInProgress, State: NodePending},
		}},
	}
	saveReviewB(t, s, task)
	first := TaskActionRequest{
		Action: "revise_plan", CommandID: "cmd-1", ExpectedRevision: 1,
		Steps: []ActivationStep{{ID: "w1", Title: "T1", Agent: "worker"}},
	}
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", first); err != nil {
		t.Fatalf("first revise: %v", err)
	}
	conflicts := map[string]TaskActionRequest{
		"steps": {
			Action: "revise_plan", CommandID: "cmd-1",
			Steps: []ActivationStep{{ID: "w1", Title: "T2", Agent: "worker"}},
		},
		"remove_steps": {
			Action: "revise_plan", CommandID: "cmd-1",
			Steps:       []ActivationStep{{ID: "w1", Title: "T1", Agent: "worker"}},
			RemoveSteps: []string{"w2"},
		},
	}
	for name, req := range conflicts {
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req); !errors.Is(err, ErrCommandConflict) {
			t.Fatalf("%s: expected ErrCommandConflict, got %v", name, err)
		}
	}
	replay, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", first)
	if err != nil || findPlanNode(replay.Plan.Nodes, "w1").Title != "T1" {
		t.Fatalf("identical replay failed: %v node=%+v", err, findPlanNode(replay.Plan.Nodes, "w1"))
	}
}

func TestRevisePlanRemoveStepsRules(t *testing.T) {
	t.Run("removes node and edges", func(t *testing.T) {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		task := Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan: Plan{Revision: 1, Nodes: []PlanNode{
				{ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodePassed},
				{ID: "w2", Kind: "work", Title: "W2", Assignee: "worker", StageID: StageInProgress, State: NodePending, DependsOn: []string{"w1"}},
			}, Edges: []PlanEdge{{From: "w1", To: "w2", Kind: EdgeOrder}}},
		}
		saveReviewB(t, s, task)
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			Action: "revise_plan", ExpectedRevision: task.Revision, RemoveSteps: []string{"w2"},
		})
		if err != nil {
			t.Fatalf("remove: %v", err)
		}
		if len(got.Plan.Nodes) != 1 || got.Plan.Nodes[0].ID != "w1" || len(got.Plan.Edges) != 0 {
			t.Fatalf("plan after removal: nodes=%+v edges=%+v", got.Plan.Nodes, got.Plan.Edges)
		}
	})

	t.Run("refuses running step", func(t *testing.T) {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		task := Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan: Plan{Revision: 1, Nodes: []PlanNode{{
				ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodeRunning,
			}}},
			Attempts: []Attempt{{
				ID: "att", NodeID: "w1", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(),
			}},
		}
		saveReviewB(t, s, task)
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			Action: "revise_plan", ExpectedRevision: task.Revision, RemoveSteps: []string{"w1"},
		})
		var ce *CodedError
		if !errors.Is(err, ErrControlConflict) || !errors.As(err, &ce) || ce.Code != "control_conflict" || !strings.Contains(ce.Message, "stop") {
			t.Fatalf("running removal error = %v", err)
		}
	})

	t.Run("refuses removed step with required check", func(t *testing.T) {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		task := Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan: Plan{Revision: 1, Nodes: []PlanNode{{
				ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodePending,
				Checks: []StageGate{{ID: "req", Kind: "automated_check", Name: "Required gate", Required: true, Command: "make test"}},
			}}},
		}
		saveReviewB(t, s, task)
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			Action: "revise_plan", ExpectedRevision: task.Revision, RemoveSteps: []string{"w1"},
		})
		var ce *CodedError
		if !errors.Is(err, ErrGatePending) || !errors.As(err, &ce) || ce.Code != "review_protected" || (!strings.Contains(ce.Message, "Required gate") && !strings.Contains(ce.Message, "req")) {
			t.Fatalf("required-check removal error = %v", err)
		}
	})

	t.Run("refuses removed step bound to done when item", func(t *testing.T) {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		task := Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan: Plan{Revision: 1, Nodes: []PlanNode{{
				ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodePending,
			}}},
			DoneWhen: []DoneWhenItem{{
				ID: "dw1", Text: "README exists", NodeID: "w1", Source: "owner", Status: "open",
				Check: DoneWhenCheck{Kind: "review"},
			}},
		}
		saveReviewB(t, s, task)
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			Action: "revise_plan", ExpectedRevision: task.Revision, RemoveSteps: []string{"w1"},
		})
		var ce *CodedError
		if !errors.Is(err, ErrInvalidInput) || !errors.As(err, &ce) || ce.Code != "invalid_request" || !strings.Contains(ce.Message, "README exists") {
			t.Fatalf("done-when removal error = %v", err)
		}
	})

	t.Run("refuses removed dependency", func(t *testing.T) {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		task := Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan: Plan{Revision: 1, Nodes: []PlanNode{
				{ID: "w1", Kind: "work", Title: "W1", Assignee: "worker", StageID: StageInProgress, State: NodePassed},
				{ID: "w2", Kind: "work", Title: "W2", Assignee: "worker", StageID: StageInProgress, State: NodePending, DependsOn: []string{"w1"}},
			}, Edges: []PlanEdge{{From: "w1", To: "w2", Kind: EdgeOrder}}},
		}
		saveReviewB(t, s, task)
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
			Action: "revise_plan", ExpectedRevision: task.Revision, RemoveSteps: []string{"w1"},
		})
		var ce *CodedError
		if !errors.Is(err, ErrInvalidInput) || !errors.As(err, &ce) || ce.Code != "invalid_request" || !strings.Contains(ce.Message, "w2") {
			t.Fatalf("dependent removal error = %v", err)
		}
	})
}

func TestRevisePlanStepOmittedFieldsKeepExisting(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	reqCheck := StageGate{ID: "req", Kind: "automated_check", Name: "Required", Required: true, Command: "make test"}
	optCheck := StageGate{ID: "opt", Kind: "automated_check", Name: "Optional", Command: "echo opt"}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "prep", Kind: "work", Title: "Prep", Goal: "Prep", Assignee: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-prep"},
			{ID: "w", Kind: "work", Title: "Old title", Goal: "Old goal", Assignee: "choice-worker", ProfileID: "prof-worker", ChoiceID: "choice-worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-w", ScopePaths: []string{"src"}, DependsOn: []string{"prep"}, ExpectedOutputs: []string{"out.txt"}, Checks: []StageGate{reqCheck, optCheck}},
		}, Edges: []PlanEdge{{From: "prep", To: "w", Kind: EdgeOrder}}},
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{ID: "w", Goal: "New goal"}},
	})
	if err != nil {
		t.Fatalf("revise_plan: %v", err)
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if w.Title != "Old title" || w.Goal != "New goal" {
		t.Fatalf("title/goal = %q/%q", w.Title, w.Goal)
	}
	if w.Assignee != "choice-worker" || w.ProfileID != "prof-worker" || w.ChoiceID != "choice-worker" {
		t.Fatalf("assignment changed: %q/%q/%q", w.Assignee, w.ProfileID, w.ChoiceID)
	}
	if !slices.Equal(w.ScopePaths, []string{"src"}) || !slices.Equal(w.DependsOn, []string{"prep"}) || !slices.Equal(w.ExpectedOutputs, []string{"out.txt"}) {
		t.Fatalf("lists changed: scope=%v deps=%v outputs=%v", w.ScopePaths, w.DependsOn, w.ExpectedOutputs)
	}
	if !stageGatesEqual(w.Checks, []StageGate{reqCheck, optCheck}) {
		t.Fatalf("checks changed: %+v", w.Checks)
	}
	if w.State != NodePending || w.CandidateRef != "cand-w" {
		t.Fatalf("state=%s candidate=%q", w.State, w.CandidateRef)
	}
}

func TestRevisePlanStepEmptyArrayClearsOptionalLists(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	reqCheck := StageGate{ID: "req", Kind: "automated_check", Name: "Required", Required: true, Command: "make test"}
	optCheck := StageGate{ID: "opt", Kind: "automated_check", Name: "Optional", Command: "echo opt"}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "prep", Kind: "work", Title: "Prep", Goal: "Prep", Assignee: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-prep"},
			{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", ProfileID: "worker", ChoiceID: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-w", ScopePaths: []string{"src"}, DependsOn: []string{"prep"}, ExpectedOutputs: []string{"out.txt"}, Checks: []StageGate{reqCheck, optCheck}},
		}, Edges: []PlanEdge{{From: "prep", To: "w", Kind: EdgeOrder}}},
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{
			ID: "w", Title: "Work", Goal: "Work", Agent: "worker",
			ScopePaths: []string{}, DependsOn: []string{}, ExpectedOutputs: []string{}, Checks: []StageGate{},
		}},
	})
	if err != nil {
		t.Fatalf("revise_plan: %v", err)
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if len(w.ScopePaths) != 0 || len(w.DependsOn) != 0 || len(w.ExpectedOutputs) != 0 {
		t.Fatalf("optional lists not cleared: scope=%v deps=%v outputs=%v", w.ScopePaths, w.DependsOn, w.ExpectedOutputs)
	}
	if !stageGatesEqual(w.Checks, []StageGate{reqCheck}) {
		t.Fatalf("required checks not kept: %+v", w.Checks)
	}
	for _, e := range got.Plan.Edges {
		if e.From == "prep" && e.To == "w" {
			t.Fatalf("stale dependency edge kept: %+v", got.Plan.Edges)
		}
	}
	if w.State != NodePending {
		t.Fatalf("state = %s, want pending", w.State)
	}
}

func TestRevisePlanStepChecksKeepRequiredAndReplaceOptional(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	req1 := StageGate{ID: "req1", Kind: "automated_check", Name: "Required one", Required: true, Command: "make test"}
	req2 := StageGate{ID: "req2", Kind: "automated_check", Name: "Required two", Required: true, Command: "make lint"}
	optOld := StageGate{ID: "opt1", Kind: "automated_check", Name: "Old optional", Command: "echo old"}
	newOpt := StageGate{ID: "opt2", Kind: "automated_check", Name: "New optional", Command: "echo new"}
	weakened := StageGate{ID: "req1", Kind: "automated_check", Name: "Weakened", Required: false, Command: "true"}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodePassed, CandidateRef: "cand-w",
			Checks: []StageGate{req1, optOld, req2},
		}}},
	}
	saveReviewB(t, s, task)

	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{
			ID: "w", Title: "Work", Goal: "Work", Agent: "worker",
			Checks: []StageGate{weakened, newOpt},
		}},
	})
	if err != nil {
		t.Fatalf("revise_plan: %v", err)
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if !stageGatesEqual(w.Checks, []StageGate{req1, req2, newOpt}) {
		t.Fatalf("checks = %+v, want required req1+req2 then newOpt", w.Checks)
	}
	// Explicit empty array replaces optional checks but keeps required ones.
	got, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: got.Revision,
		Steps: []ActivationStep{{
			ID: "w", Title: "Work", Goal: "Work", Agent: "worker", Checks: []StageGate{},
		}},
	})
	if err != nil {
		t.Fatalf("revise_plan clear: %v", err)
	}
	w = findPlanNode(got.Plan.Nodes, "w")
	if !stageGatesEqual(w.Checks, []StageGate{req1, req2}) {
		t.Fatalf("checks after clear = %+v, want required req1+req2", w.Checks)
	}
}

func TestRevisePlanStepDependenciesWriteOrderEdges(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	stages, _, err := s.resolveStagesForScope(t.Context(), scope, "")
	if err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{
			{ID: "dep", Kind: "work", Title: "Dep", Goal: "Dep", Assignee: "worker", ProfileID: "worker", ChoiceID: "worker", StageID: StageInProgress, State: NodePending},
			{ID: "olddep", Kind: "work", Title: "Old", Goal: "Old", Assignee: "worker", ProfileID: "worker", ChoiceID: "worker", StageID: StageInProgress, State: NodePending},
			{ID: "w", Kind: "work", Title: "Target", Goal: "Target", Assignee: "worker", ProfileID: "worker", ChoiceID: "worker", StageID: StageInProgress, State: NodePending, DependsOn: []string{"olddep"}},
		}, Edges: []PlanEdge{{From: "olddep", To: "w", Kind: EdgeOrder}}},
	}
	req := TaskActionRequest{Action: "revise_plan", Steps: []ActivationStep{
		{ID: "w", Title: "Target", Goal: "Target", Agent: "worker", DependsOn: []string{"dep"}},
		{ID: "fresh", Title: "Fresh", Goal: "Fresh", Agent: "worker", DependsOn: []string{"dep", "w"}},
	}}
	plan, changed, err := s.applyPlanStepEdit(t.Context(), scope, &task, req, stages)
	if err != nil {
		t.Fatalf("applyPlanStepEdit: %v", err)
	}
	if !slices.Contains(changed, "w") {
		t.Fatalf("changed = %v, want w", changed)
	}
	if got := findPlanNode(plan.Nodes, "fresh"); got.Title != "Fresh" {
		t.Fatalf("new step missing: %+v", got)
	}
	edgeCounts := func(plan Plan) map[string]int {
		counts := map[string]int{}
		for _, e := range plan.Edges {
			if e.Kind != EdgeOrder {
				t.Fatalf("edge %+v kind = %q, want %q", e, e.Kind, EdgeOrder)
			}
			counts[e.From+"->"+e.To]++
		}
		return counts
	}
	counts := edgeCounts(plan)
	if counts["olddep->w"] != 0 {
		t.Fatalf("stale edge kept: %+v", plan.Edges)
	}
	for _, key := range []string{"dep->w", "dep->fresh", "w->fresh"} {
		if counts[key] != 1 {
			t.Fatalf("edges = %+v, want %s once", plan.Edges, key)
		}
	}
	// Re-applying a changed step with the same dependencies adds no duplicates.
	task.Plan = plan
	req.Steps = []ActivationStep{{ID: "fresh", Title: "Fresh updated", Goal: "Fresh", Agent: "worker", DependsOn: []string{"dep", "w"}}}
	plan, _, err = s.applyPlanStepEdit(t.Context(), scope, &task, req, stages)
	if err != nil {
		t.Fatalf("second applyPlanStepEdit: %v", err)
	}
	counts = edgeCounts(plan)
	for _, key := range []string{"dep->w", "dep->fresh", "w->fresh"} {
		if counts[key] != 1 {
			t.Fatalf("duplicate edges after re-apply: %+v", plan.Edges)
		}
	}
}

func TestRetryNoteKeepsFull5000Runes(t *testing.T) {
	reg := NewAdapterRegistry()
	var mu sync.Mutex
	var diags []string
	var prompts []string
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		diags = append(diags, req.PriorDiagnostic)
		prompts = append(prompts, formatScopedPrompt(req))
		mu.Unlock()
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}))
	s := newTaskActionService(t, reg, false)
	scope := taskActionScope(t, s)
	note := "α" + strings.Repeat("é", 4999)
	if utf8.RuneCountInString(note) != 5000 {
		t.Fatalf("test note runes = %d", utf8.RuneCountInString(note))
	}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
		StageID: StageNeedYou, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "w", Kind: "work", Title: "work", Goal: "work", Assignee: "worker", StageID: StageInProgress, State: NodeNeedsInput, RetryLimit: 1,
		}}},
		Attempts: []Attempt{{
			ID: "a1", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "failed", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk1",
		}},
	}
	saveReviewB(t, s, task)
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "retry", NodeID: "w", Message: note, ExpectedRevision: task.Revision,
	}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	got, err := s.GetTask(t.Context(), scope, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Plan.Nodes[0].RetryNote
	if stored != note || utf8.RuneCountInString(stored) != 5000 {
		t.Fatalf("stored retry note runes = %d, want 5000", utf8.RuneCountInString(stored))
	}
	s.DispatchReadyNodes(t.Context(), scope, task.ID)
	s.wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(diags) != 1 || !strings.Contains(diags[0], note) {
		t.Fatalf("prior diagnostic runes = %d, want full 5000-rune note", utf8.RuneCountInString(diags[0]))
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], note) {
		t.Fatalf("brief runes = %d, want full 5000-rune note", utf8.RuneCountInString(prompts[0]))
	}
}

func TestRevisePlanStepAppliesChangedExpectedOutputs(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "lana",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodePassed,
			CandidateRef: "cand-w", ExpectedOutputs: []string{"old.txt"},
		}}},
		Checks:   []CheckRecord{{ID: "c1", TaskID: "task", NodeID: "w", Kind: "automated_check", Name: "old", Status: "passed", CandidateRef: "cand-w"}},
		Evidence: []Evidence{{ID: "e1", RequestID: "r1", NodeID: "w", CandidateRef: "cand-w", Status: "valid"}},
	}
	saveReviewB(t, s, task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{
		Action: "revise_plan", ExpectedRevision: task.Revision,
		Steps: []ActivationStep{{
			ID: "w", Title: "Work", Goal: "Work", Agent: "worker", ExpectedOutputs: []string{"new.txt"},
		}},
	})
	if err != nil {
		t.Fatalf("revise_plan: %v", err)
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if !slices.Equal(w.ExpectedOutputs, []string{"new.txt"}) {
		t.Fatalf("expected outputs = %v, want [new.txt]", w.ExpectedOutputs)
	}
	if w.State != NodePending {
		t.Fatalf("state = %s, want pending", w.State)
	}
	if got.Checks[0].Status != "invalidated" || got.Evidence[0].Status != "outdated" {
		t.Fatalf("changed step evidence not invalidated: checks=%+v evidence=%+v", got.Checks, got.Evidence)
	}
}

func TestRetryNoteClearedByEvidenceWaiverAndOwnerApproval(t *testing.T) {
	t.Run("evidence waiver", func(t *testing.T) {
		reg := NewAdapterRegistry()
		reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", CandidateRef: "cand-w", Summary: "work done"}, nil
		}))
		reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "checked")}, nil
		}))
		s := proofSvc(t, reg)
		scope := Scope{Kind: ScopeProject, ProjectID: "retry-note-waiver"}
		plan := proofPlan()
		plan.Nodes[0].RetryNote = "old note"
		rs := []EvidenceRequest{{ID: "shot", Kind: "image", Description: "Export dialog", NodeID: "w", Required: true}}
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Waive", Brief: "Waive", EvidenceRequests: rs, Plan: plan})
		if err != nil {
			t.Fatal(err)
		}
		waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
			return v.State == TaskNeedsInput && hasPendingDecision(v.Decisions, "evidence_missing")
		})
		current, err := s.GetTask(t.Context(), scope, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		decIdx := -1
		for i := range current.Decisions {
			if current.Decisions[i].Status == "pending" && current.Decisions[i].Kind == "evidence_missing" {
				decIdx = i
				break
			}
		}
		if decIdx < 0 {
			t.Fatalf("no evidence_missing decision: %+v", current.Decisions)
		}
		s.wg.Wait() // the finished attempt still reads the flag
		s.disableAutoExec = true
		got, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: current.Decisions[decIdx].ID, Response: "waive"})
		if err != nil {
			t.Fatalf("waive: %v", err)
		}
		w := findPlanNode(got.Plan.Nodes, "w")
		if w.State != NodePassed {
			t.Fatalf("waived node state = %s, want passed", w.State)
		}
		if w.RetryNote != "" {
			t.Fatalf("retry note after evidence waiver = %q", w.RetryNote)
		}
	})

	t.Run("owner review approval", func(t *testing.T) {
		s, task := runDoneWhen(t, 1, []DoneWhenItem{goalItem("csv")}, func(r ExecutionRequest, i int) string {
			return writeCandidate(r, i)
		}, func(r ExecutionRequest, i int) string {
			return reviewText("not_met")
		})
		if task.State != TaskNeedsInput || len(task.Decisions) == 0 {
			t.Fatalf("state=%s decisions=%+v", task.State, task.Decisions)
		}
		d := task.Decisions[len(task.Decisions)-1]
		if d.Kind != "review_not_converging" {
			t.Fatalf("decision kind = %q, want review_not_converging", d.Kind)
		}
		current, err := s.GetTask(t.Context(), task.Scope, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		idx := findNodeIndex(current.Plan.Nodes, d.NodeID)
		if idx < 0 {
			t.Fatalf("decision node %q missing", d.NodeID)
		}
		current.Plan.Nodes[idx].RetryNote = "old note"
		if _, err := s.store.SaveTask(t.Context(), current, current.Revision, nil, nil); err != nil {
			t.Fatalf("save retry note: %v", err)
		}
		got, err := s.ResolveDecision(t.Context(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "accept"})
		if err != nil {
			t.Fatalf("accept review: %v", err)
		}
		n := findPlanNode(got.Plan.Nodes, d.NodeID)
		if n.State != NodePassed {
			t.Fatalf("approved node state = %s, want passed", n.State)
		}
		if n.RetryNote != "" {
			t.Fatalf("retry note after owner approval = %q", n.RetryNote)
		}
	})
}

// A stopped step waits for the owner: a retry or a changed plan starts it again.
func TestStoppedStepStartsAgain(t *testing.T) {
	for name, next := range map[string]TaskActionRequest{
		"retry":  {Action: "retry", Message: "Green, not blue"},
		"change": {Action: "revise_plan", Steps: []ActivationStep{{ID: "w", Goal: "Green, not blue"}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
				StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
				Plan:     Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning}}},
				Attempts: []Attempt{{ID: "att-w", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk"}},
			}
			saveReviewB(t, s, task)
			stopped, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "stop_attempt", NodeID: "w", ExpectedRevision: 1})
			if err != nil {
				t.Fatal(err)
			}
			if stopped.State != TaskNeedsInput || !slices.Contains(stopped.AllowedActions, "retry") {
				t.Fatalf("after a stop: %s %v", stopped.State, stopped.AllowedActions)
			}
			if d := stopped.Decisions; len(d) != 1 || d[0].Kind != stepStopped || d[0].Status != "pending" {
				t.Fatalf("the owner gets no question: %+v", d)
			}
			next.ExpectedRevision = stopped.Revision
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", next)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != TaskQueued || got.StageID != StageInProgress || got.Plan.Nodes[0].State != NodePending {
				t.Fatalf("not started again: %s %s %+v", got.State, got.StageID, got.Plan.Nodes[0])
			}
			if got.Decisions[0].Status != "invalidated" {
				t.Fatalf("the question stays open: %+v", got.Decisions[0])
			}
		})
	}
}

// The answer to the question of a stopped step reaches the worker, together
// with a wish that the stopped run did not finish.
func TestStoppedStepTakesTheAnswer(t *testing.T) {
	for _, c := range []struct{ answer, comment, note string }{
		{"retry", "", "Collapse the sidebar"},
		{"retry", "Green, not blue", "Collapse the sidebar\n\nGreen, not blue"},
		{"reject", "Green, not blue", "Collapse the sidebar\n\nGreen, not blue"},
	} {
		t.Run(c.answer+c.comment, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
				StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
				Plan:     Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning, RetryNote: "Collapse the sidebar", ResumeRef: "ref"}}},
				Attempts: []Attempt{{ID: "att-w", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk"}},
			}
			saveReviewB(t, s, task)
			stopped, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "stop_attempt", NodeID: "w", ExpectedRevision: 1})
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: stopped.Decisions[0].ID, Response: c.answer, Comment: c.comment})
			if err != nil {
				t.Fatal(err)
			}
			n := got.Plan.Nodes[0]
			if got.State != TaskQueued || got.StageID != StageInProgress || n.State != NodePending || n.RetryNote != c.note || n.ResumeRef != "ref" {
				t.Fatalf("after %s: %s %s %+v", c.answer, got.State, got.StageID, n)
			}
		})
	}
}

// The owner may ask for changes in chat while the approval card is open.
func TestChangedStepEndsItsApprovalQuestion(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
		StageID: StageNeedYou, ReturnStageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
		Plan:      Plan{Revision: 1, Nodes: []PlanNode{{ID: "design", Kind: "work", Title: "Design", Goal: "Draw", Assignee: "worker", StageID: StageInProgress, State: NodePassed}}},
		Decisions: []Decision{{ID: "d", TaskID: "task", NodeID: "design", Kind: "gate_approval", Action: "approve_gate", Choices: []string{"approve", "reject", "cancel"}, Status: "pending"}},
	}
	saveReviewB(t, s, task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", ExpectedRevision: 1, Steps: []ActivationStep{{ID: "design", Goal: "Draw a sidebar that collapses"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != TaskQueued || got.Decisions[0].Status != "invalidated" || got.Plan.Nodes[0].State != NodePending {
		t.Fatalf("the changed step does not run: %s %+v %+v", got.State, got.Decisions, got.Plan.Nodes[0])
	}
}

// New work from the owner replaces the repair, so the step gets the new words.
// An agent cannot get past the repair limit that way.
func TestOwnersNewWorkReplacesTheRepair(t *testing.T) {
	for name, tc := range map[string]struct {
		actor   string
		pending bool
	}{
		"limit reached":  {actor: "owner"},
		"repair waiting": {actor: "owner", pending: true},
		"agent":          {actor: "lana"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
				StageID: StageNeedYou, ReturnStageID: StageReview, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana", Reviewer: "reviewer",
				DoneWhen: []DoneWhenItem{goalItem("app")}, RepairCount: 1, ReviewLimit: 2, RepairPending: tc.pending,
				Findings: []Finding{{ID: "f", Kind: "bug", Status: "open", Title: "Window stops the accounts", File: "main.go", Trigger: "close", Severity: "medium"}},
				Plan: Plan{Revision: 1, Nodes: []PlanNode{
					{ID: "app", Kind: "work", Title: "App", Goal: "Build", Assignee: "worker", StageID: StageInProgress, State: NodePassed},
					{ID: "try", Kind: "work", Title: "Try", Goal: "Try", Assignee: "worker", StageID: StageInProgress, State: NodePassed, DependsOn: []string{"app"}},
					{ID: "review", Kind: "review", Title: "Review", Goal: "Review", Assignee: "reviewer", StageID: StageReview, State: NodeNeedsInput, DependsOn: []string{"try"}},
				}},
			}
			if tc.pending {
				task.State, task.StageID = TaskQueued, StageInProgress
			} else {
				task.Decisions = []Decision{{ID: "d", TaskID: "task", NodeID: "review", Kind: "review_not_converging", Choices: []string{"retry", "accept", "take_over", "cancel"}, Status: "pending"}}
			}
			saveReviewB(t, s, task)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, tc.actor, TaskActionRequest{Action: "revise_plan", ExpectedRevision: 1, Steps: []ActivationStep{{ID: "app", Goal: "Build the app again"}}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.actor != "owner" {
				if got.State != TaskNeedsInput || got.Decisions[0].Status != "pending" || got.ReviewLimit != 2 {
					t.Fatalf("an agent passed the repair limit: %s %+v limit %d", got.State, got.Decisions, got.ReviewLimit)
				}
				// The owner's answer starts the step as the agent wrote it.
				if got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: "d", Response: "retry"}); err != nil {
					t.Fatal(err)
				}
			}
			if got.State != TaskQueued || pendingDecisionID(got) != "" || got.RepairPending || got.ReviewLimit != 3 {
				t.Fatalf("the repair goes on: %s %+v pending %v limit %d", got.State, got.Decisions, got.RepairPending, got.ReviewLimit)
			}
			n := findPlanNode(got.Plan.Nodes, "app")
			got.workerPrompt(&n)
			if n.Goal != "Build the app again" || !strings.Contains(n.Instructions, "Window stops the accounts") {
				t.Fatalf("the worker misses its work: %q %q", n.Goal, n.Instructions)
			}
		})
	}
}

func TestStoppedStepSaysWhoStoppedIt(t *testing.T) {
	for actor, want := range map[string]string{"owner": "You stopped this step", "lana": "The agent stopped this step"} {
		s := newTaskActionService(t, NewAdapterRegistry(), false)
		scope := taskActionScope(t, s)
		saveReviewB(t, s, Task{
			ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning,
			StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
			Plan:     Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning}}},
			Attempts: []Attempt{{ID: "a", TaskID: "task", NodeID: "w", State: "running", PlanRevision: 1}},
		})
		got, err := s.PerformTaskAction(t.Context(), scope, "task", actor, TaskActionRequest{Action: "stop_attempt", AttemptID: "a"})
		if err != nil {
			t.Fatal(err)
		}
		if d := got.Decisions[0]; !strings.HasPrefix(d.Reason, want) {
			t.Fatalf("%s: %q", actor, d.Reason)
		}
	}
}

// The owner gives a failed step to another agent, or puts a new step in its
// place. The account of the earlier agent must not come along, and the task
// goes on once its question is gone.
func TestFailedStepGoesOnWithAnotherAgent(t *testing.T) {
	for name, req := range map[string]TaskActionRequest{
		"other agent": {Steps: []ActivationStep{{ID: "icon", Profile: "codex"}}},
		"new step":    {Steps: []ActivationStep{{ID: "icon2", Title: "Icon", Goal: "Icon", Kind: "work", Profile: "codex"}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			saveReviewB(t, s, Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
				StageID: StageNeedYou, ReturnStageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "claude-code",
				Plan: Plan{Revision: 1, Nodes: []PlanNode{
					{ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "claude-code", ProfileID: "claude-code", StageID: StageInProgress, State: NodePending},
					{ID: "icon", Kind: "work", Title: "Icon", Goal: "Icon", Assignee: "antigravity", ProfileID: "antigravity", ProviderID: "antigravity", ModelID: "gemini", AccountRef: "agy-one", AccountLabel: "antigravity", AssignmentReason: "saved", StageID: StageInProgress, State: NodeNeedsInput},
				}},
				Decisions: []Decision{{ID: "d", TaskID: "task", NodeID: "icon", Kind: "escalation", Choices: []string{"retry", "cancel"}, Status: "pending"}},
			})
			req.Action, req.ExpectedRevision = "revise_plan", 1
			got, err := s.PerformTaskAction(t.Context(), scope, "task", "default", req)
			if err != nil {
				t.Fatal(err)
			}
			if name == "new step" {
				// The old step goes away in a second call, as the lead did it. Only the
				// owner deletes work, so the lead's call asks first.
				if got, err = s.PerformTaskAction(t.Context(), scope, "task", "default", TaskActionRequest{Action: "revise_plan", ExpectedRevision: got.Revision, RemoveSteps: []string{"icon"}}); err != nil {
					t.Fatal(err)
				}
				ask := got.Decisions[len(got.Decisions)-1]
				if ask.Kind != planChangeKind || findPlanNode(got.Plan.Nodes, "icon").ID == "" {
					t.Fatalf("the lead deleted work on its own: %+v", ask)
				}
				if got, err = s.ResolveDecision(t.Context(), scope, "task", "owner", ResolveDecisionRequest{DecisionID: ask.ID, Response: "approve"}); err != nil {
					t.Fatal(err)
				}
			}
			if got.State != TaskQueued || got.StageID != StageInProgress || pendingDecisionID(got) != "" {
				t.Fatalf("the task still waits: %s in %s %+v", got.State, got.StageID, got.Decisions)
			}
			n := got.Plan.Nodes[len(got.Plan.Nodes)-1]
			if n.ProfileID != "codex" || n.AccountRef != "" || n.AccountLabel != "" || n.AssignmentReason != "" {
				t.Fatalf("the step keeps the old account: %+v", n)
			}
		})
	}
}
