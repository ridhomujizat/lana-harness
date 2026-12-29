package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reviewBTask(t *testing.T) (*Service, Task) {
	t.Helper()
	s := NewService(ServiceOptions{Adapters: NewAdapterRegistry(), DisableAutoExec: true, EvidenceHome: t.TempDir(), Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}})})
	t.Cleanup(s.Close)
	scope := Scope{Kind: ScopeProject, ProjectID: "p"}
	if _, err := s.EnsureDefaultBoard(t.Context(), "p"); err != nil {
		t.Fatal(err)
	}
	return s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: "p", State: TaskRunning, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto,
		Plan:     Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "work", Assignee: "lana", StageID: StageInProgress, State: NodeRunning}}},
		Attempts: []Attempt{{ID: "a", NodeID: "w", TaskID: "task", PlanRevision: 1, State: "running", Executor: "lana", DeviceID: s.LocalDeviceID(), DispatchKey: "key"}}}
}

func saveReviewB(t *testing.T, s *Service, v Task) {
	t.Helper()
	v.allowMarked()
	if _, err := s.store.SaveTask(t.Context(), v, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestReviewBDelayedFailure(t *testing.T) {
	for _, kind := range []string{"offline", "conflict"} {
		t.Run(kind, func(t *testing.T) {
			s, v := reviewBTask(t)
			v.State = TaskCanceled
			v.Attempts[0].State = "canceled"
			v.Plan.Nodes[0].State = NodeCanceled
			saveReviewB(t, s, v)
			if kind == "offline" {
				s.markRemoteDisconnectedOrFailed(v.Scope, v.ID, "a", "w", false, kind)
			} else {
				s.recordCandidateMergeConflict(v.Scope, v.ID, "a", "w", kind, nil)
			}
			got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
			if got.State != TaskCanceled || len(got.Decisions) != 0 {
				t.Fatalf("late failure changed state to %s, decisions %v", got.State, got.Decisions)
			}
		})
	}
}

type reviewBPeer struct {
	PeerTransport
	reconnected bool
}

func (p reviewBPeer) Cancel(_ context.Context, device string, _ RemoteCancelRequest) (RemoteAttemptReceipt, error) {
	if device == "offline" && !p.reconnected {
		return RemoteAttemptReceipt{}, ErrDeviceOffline
	}
	return RemoteAttemptReceipt{State: "canceled"}, nil
}

func TestReviewBRemoteCancel(t *testing.T) {
	for _, disconnected := range []bool{true, false} {
		s, v := reviewBTask(t)
		s.SetPeerTransport(reviewBPeer{}, s.LocalDeviceID())
		v.Attempts[0].DeviceID = "online"
		v.Attempts = append(v.Attempts, Attempt{ID: "b", NodeID: "other", DeviceID: "offline", State: "running", Disconnected: disconnected})
		v.Plan.Nodes = append(v.Plan.Nodes, PlanNode{ID: "other", State: NodeRunning, Disconnected: disconnected})
		saveReviewB(t, s, v)
		if _, err := s.PerformTaskAction(t.Context(), v.Scope, v.ID, "owner", TaskActionRequest{Action: "cancel"}); err != nil {
			t.Fatal(err)
		}
		got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
		if got.State != TaskCanceling || got.Attempts[0].State != "canceled" || got.Attempts[1].State != "canceling" {
			t.Errorf("disconnected=%v: %s, attempts %s %s", disconnected, got.State, got.Attempts[0].State, got.Attempts[1].State)
		}
		s.SetPeerTransport(reviewBPeer{reconnected: true}, s.LocalDeviceID())
		got, err := s.ReconcileRemoteAttempt(t.Context(), v.Scope, v.ID, "b")
		if err != nil || got.State != TaskCanceled || got.Attempts[1].State != "canceled" {
			t.Fatalf("final acknowledgment: %s %v", got.State, err)
		}

	}
}

func TestReviewBApproveUncertain(t *testing.T) {
	s, v := reviewBTask(t)
	v.Plan.Nodes[0].SideEffectRisk = true
	saveReviewB(t, s, v)
	if err := s.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
	if len(got.Decisions) == 0 {
		t.Fatal("missing decision")
	}
	got, err := s.ResolveDecision(t.Context(), v.Scope, v.ID, "owner", ResolveDecisionRequest{DecisionID: got.Decisions[0].ID, Response: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan.Nodes[0].State != NodePassed || got.Attempts[0].State != "completed" || got.Attempts[0].ReconciliationStatus != "reconciled" {
		t.Fatalf("node %s, attempt %s", got.Plan.Nodes[0].State, got.Attempts[0].State)
	}
}

func TestReviewBRecoveredScope(t *testing.T) {
	s, v := reviewBTask(t)
	v.Workspace = initTempGitRepo(t)
	alloc, err := s.workspace.PrepareWorkspace(t.Context(), v.Workspace, v.ID, "w", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ok", "outside"} {
		if err := os.WriteFile(filepath.Join(alloc.WorktreePath, name), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := &v.Attempts[0]
	a.WorktreePath, a.WorktreeBranch, a.BaseRef, a.TaskOwnedWorktree = alloc.WorktreePath, alloc.Branch, alloc.BaseRef, true
	v.Plan.Nodes[0].ScopePaths = []string{"ok"}
	f := newFakeAdapter("lana", fullCaps(false), nil)
	f.reconciles["key"] = ExecutionStatus{State: "completed", ChangedFiles: []string{"ok"}}
	s.adapters.Register(f)
	saveReviewB(t, s, v)
	if err := s.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
	if !strings.Contains(got.Attempts[0].Error, "outside") {
		t.Fatalf("recovered %s, error %q", got.Attempts[0].State, got.Attempts[0].Error)
	}
}

func TestReviewBAdoptedResume(t *testing.T) {
	if canReuseSourceSession(t.Context(), Task{SourceSessionID: "pane", Workspace: "repo"}, PlanNode{Kind: "work", AdoptedCallerSession: true, ResumeRef: strings.Repeat("a", 40)}, ResolvedAssignment{}, nil, "") {
		t.Fatal("adopted pane bypasses resume candidate")
	}
}

type reviewBStart struct {
	*fakeAdapter
	entered, release chan struct{}
}

func (f *reviewBStart) Start(ctx context.Context, req ExecutionRequest) (ExecutionHandle, error) {
	close(f.entered)
	<-f.release
	return f.fakeAdapter.Start(ctx, req)
}

func TestReviewBCancelDuringStart(t *testing.T) {
	s, v := reviewBTask(t)
	f := &reviewBStart{newFakeAdapter("lana", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed"}, nil
	}), make(chan struct{}), make(chan struct{})}
	s.adapters.Register(f)
	v.Attempts = nil
	v.Plan.Nodes[0].State = NodePending
	saveReviewB(t, s, v)
	s.DispatchReadyNodes(t.Context(), v.Scope, v.ID)
	select {
	case <-f.entered:
	case <-time.After(3 * time.Second):
		close(f.release)
		cur, _ := s.GetTask(t.Context(), v.Scope, v.ID)
		t.Fatalf("start not reached %s %s %s", cur.Plan.Nodes[0].State, cur.Plan.Nodes[0].Reason, cur.Reason)
	}
	_, err := s.PerformTaskAction(t.Context(), v.Scope, v.ID, "owner", TaskActionRequest{Action: "cancel"})
	close(f.release)
	if err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if f.stopped["lana-"+f.calls[0].AttemptID] != 1 {
		t.Fatalf("late handle stop calls %v", f.stopped)
	}
}

func TestReviewBMissingResume(t *testing.T) {
	s, v := reviewBTask(t)
	v.Workspace = initTempGitRepo(t)
	v.Attempts = nil
	v.Plan.Nodes[0].State = NodePending
	v.Plan.Nodes[0].ResumeRef = strings.Repeat("a", 40)
	f := newFakeAdapter("lana", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed"}, nil
	})
	s.adapters.Register(f)
	saveReviewB(t, s, v)
	s.DispatchReadyNodes(t.Context(), v.Scope, v.ID)
	s.wg.Wait()
	got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
	if len(f.calls) != 0 || got.State != TaskNeedsInput || len(got.Decisions) == 0 || !strings.Contains(got.Reason, "resume") {
		t.Fatalf("starts=%d state=%s reason=%q", len(f.calls), got.State, got.Reason)
	}
}

func TestReviewBIntegration(t *testing.T) {
	for _, mode := range []string{"retry", "branch", "combined"} {
		t.Run(mode, func(t *testing.T) {
			s, v := reviewBTask(t)
			ctx := t.Context()
			v.Workspace = initTempGitRepo(t)
			git := s.workspace
			if _, err := git.gitCmd(ctx, v.Workspace, "branch", "-M", "main"); err != nil {
				t.Fatal(err)
			}
			alloc, err := git.PrepareWorkspace(ctx, v.Workspace, v.ID, "r", true)
			if err != nil {
				t.Fatal(err)
			}
			commit := func(dir, file string) string {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0600); err != nil {
					t.Fatal(err)
				}
				sha, err := git.CommitChanges(ctx, dir, file)
				if err != nil {
					t.Fatal(err)
				}
				return sha
			}
			accepted := commit(alloc.WorktreePath, "A")
			v.Plan.Nodes = []PlanNode{{ID: "r", Kind: "review", State: NodePassed, TaskOwnedWorktree: true, WorktreePath: alloc.WorktreePath, WorktreeBranch: alloc.Branch, CandidateRef: accepted}}
			v.Checks = []CheckRecord{{NodeID: "r", Kind: "agent_review", CandidateRef: accepted, Status: "passed"}}
			switch mode {
			case "branch":
				if _, err := git.gitCmd(ctx, v.Workspace, "checkout", "-b", "release"); err != nil {
					t.Fatal(err)
				}
			case "combined":
				commit(v.Workspace, "target")
				v.Plan.Nodes[0].Checks = []StageGate{{Kind: "automated_check", Command: "test ! -f target"}}
			case "retry":
				if err := os.WriteFile(filepath.Join(v.Workspace, "A"), []byte("mine"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := git.CommitSHA(ctx, v.Workspace)
			if _, err := s.PatchSettings(ctx, v.Scope, "owner", SettingsPatch{Git: &GitPolicy{DirectIntegrate: true, TargetBranch: "main"}}); err != nil {
				t.Fatal(err)
			}
			var events []Event
			if _, err := s.finishTask(ctx, &v, "r", accepted, nil, &events, time.Now()); err != nil {
				t.Fatal(err)
			}
			if !hasPendingDecision(v.Decisions, "git_integration") {
				t.Fatalf("integration not blocked: %s %s", v.State, v.Reason)
			}
			if mode == "branch" {
				branch, err := git.gitCmd(ctx, v.Workspace, "symbolic-ref", "--short", "HEAD")
				if err != nil || strings.TrimSpace(string(branch)) != "release" || !strings.Contains(v.Reason, "main") {
					t.Fatalf("branch=%s reason=%s err=%v", branch, v.Reason, err)
				}
			}
			if mode == "retry" {
				if v.Decisions[0].CandidateRef != accepted {
					t.Error("missing accepted SHA")
				}
				saveReviewB(t, s, v)
				commit(alloc.WorktreePath, "B")
				if err := os.Remove(filepath.Join(v.Workspace, "A")); err != nil {
					t.Fatal(err)
				}
				v, err = s.ResolveDecision(ctx, v.Scope, v.ID, "owner", ResolveDecisionRequest{DecisionID: v.Decisions[0].ID, Response: "save"})
				if err != nil {
					t.Fatal(err)
				}
				if v.Checks[0].Status != "invalidated" {
					t.Error("stale review still valid")
				}
			}
			if git.CommitSHA(ctx, v.Workspace) != before || v.State != TaskNeedsInput {
				t.Fatalf("unexpected integration %s", v.State)
			}
		})
	}
}
