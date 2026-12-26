package orchestration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewAEvidenceBudget(t *testing.T) {
	task := Task{Plan: *proofPlan(), ReviewLimit: 2, RepairCount: 1,
		EvidenceRequests: proofRequests()[:1], Evidence: []Evidence{{RequestID: "shot", NodeID: "w", CandidateRef: "B", Status: "valid"}},
		Attempts: []Attempt{{NodeID: "w", CandidateRef: "B"}}}
	task.Plan.Nodes[0].CandidateRef = "B"
	if !task.rejectEvidence(1, &Attempt{NodeID: "r"}, "reject shot", ScopeSettings{}, nil, time.Now(), &[]Event{}) || !hasPendingDecision(task.Decisions, "evidence_missing") || task.Plan.Nodes[0].RetryCount != 0 {
		t.Fatalf("last repair already spent by another worker, got %s retries=%d", task.State, task.Plan.Nodes[0].RetryCount)
	}
}

func TestReviewAEvidenceResume(t *testing.T) {
	for _, kind := range []string{"missing", "rejected"} {
		t.Run(kind, func(t *testing.T) {
			task := Task{Plan: *proofPlan(), ReviewLimit: 2, EvidenceRequests: proofRequests()[:1], Attempts: []Attempt{{NodeID: "w", CandidateRef: "A"}}}
			if kind == "missing" {
				task.checkEvidence(0, &task.Attempts[0], ExecutionStatus{State: "completed", CandidateRef: "A"}, ScopeSettings{}, nil, time.Now(), &[]Event{})
			} else {
				task.Plan.Nodes[0].CandidateRef = "A"
				task.Evidence = []Evidence{{RequestID: "shot", NodeID: "w", CandidateRef: "A", Status: "valid"}}
				task.rejectEvidence(1, &Attempt{NodeID: "r"}, "reject shot", ScopeSettings{}, nil, time.Now(), &[]Event{})
			}
			if n := task.Plan.Nodes[0]; n.RetryCount != 1 || n.ResumeRef != "A" {
				t.Fatalf("retry=%d resume=%q", n.RetryCount, n.ResumeRef)
			}
		})
	}
}

func reviewATask(t *testing.T, req CreateTaskRequest) (*Service, Task) {
	t.Helper()
	s := NewService(ServiceOptions{DisableAutoExec: true, EvidenceHome: t.TempDir()})
	t.Cleanup(s.Close)
	req.Title = "Review regression"
	req.Brief = "Check work"
	if req.Plan == nil {
		req.Plan = proofPlan()
	}
	task, err := s.CreateTask(t.Context(), Scope{Kind: ScopeProject, ProjectID: "review-a"}, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	return s, task
}

func TestReviewAOwnerDecisions(t *testing.T) {
	for _, kind := range []string{"plan_approval", "gate_approval", "publish_approval", "reconcile_uncertain", "escalation"} {
		t.Run(kind, func(t *testing.T) {
			s, task := reviewATask(t, CreateTaskRequest{Autonomy: AutonomyAskFirst})
			d := &task.Decisions[0]
			if kind != "plan_approval" {
				d.Kind = kind
				d.Choices = []string{"approve", "retry"}
				task.Revision++
				if _, err := s.store.SaveTask(t.Context(), task, task.Revision-1, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			req := ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}
			if kind == "reconcile_uncertain" || kind == "escalation" {
				req.Response = "retry"
			}
			if kind == "escalation" {
				if _, err := s.ResolveDecision(t.Context(), task.Scope, task.ID, "agent:worker", req); err != nil {
					t.Fatal(err)
				}
				return
			}
			if _, err := s.ResolveDecision(t.Context(), task.Scope, task.ID, "agent:worker", req); !errors.Is(err, ErrForbidden) {
				t.Fatalf("agent resolution: %v", err)
			}
			_, err := s.ResolveDecision(t.Context(), task.Scope, task.ID, "peer:laptop", req)
			if kind == "plan_approval" {
				if err != nil {
					t.Fatalf("linked laptop plan approval: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("linked laptop resolution: %v", err)
			}
		})
	}
}

func TestReviewAAskFirst(t *testing.T) {
	for _, action := range []string{"start", "move", "dispatch"} {
		t.Run(action, func(t *testing.T) {
			s, task := reviewATask(t, CreateTaskRequest{Autonomy: AutonomyAskFirst})
			if action == "dispatch" {
				task.State = TaskQueued
				task.Revision++
				if _, err := s.store.SaveTask(t.Context(), task, task.Revision-1, nil, nil); err != nil {
					t.Fatal(err)
				}
				s.DispatchReadyNodes(t.Context(), task.Scope, task.ID)
				got, err := s.GetTask(t.Context(), task.Scope, task.ID)
				if err != nil || got.Revision != task.Revision {
					t.Fatalf("dispatcher processed unapproved task: %v state=%s", err, got.State)
				}
				return
			}
			if _, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "agent:worker", TaskActionRequest{Action: action, StageID: StageInProgress}); err == nil {
				t.Fatal("unapproved task queued")
			}
		})
	}
}

func TestReviewAWorktree(t *testing.T) {
	dir := initTempGitRepo(t)
	path := filepath.Join(t.TempDir(), "owner")
	if out, err := exec.Command("git", "-C", dir, "worktree", "add", "--detach", path).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	plan := proofPlan()
	n := &plan.Nodes[0]
	n.TaskOwnedWorktree = true
	n.WorktreePath = path
	n.WorktreeBranch = "owner"
	start := false
	s, task := reviewATask(t, CreateTaskRequest{Workspace: dir, Plan: plan, Start: &start})
	if n := task.Plan.Nodes[0]; n.TaskOwnedWorktree || n.WorktreePath != "" || n.WorktreeBranch != "" {
		t.Error("accepted client allocation")
	}
	_, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "owner", TaskActionRequest{Action: "git_cleanup", Meta: map[string]string{"integrated": "true", "worktree_path": path}})
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("cleanup: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestReviewACheckDiagnostic(t *testing.T) {
	s, task := reviewATask(t, CreateTaskRequest{})
	got, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "agent:worker", TaskActionRequest{Action: "record_check", CommandID: "check", Check: &CheckRecord{Name: "test", Status: "failed", NodeID: "w", Diagnostic: "API_KEY=private-value"}})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.store.GetTask(t.Context(), task.Scope.Key(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, found, err := s.store.GetCommand(t.Context(), task.Scope.Key(), "check")
	if err != nil || !found || strings.Contains(string(receipt.Response), "private-value") {
		t.Fatalf("unsafe or missing command receipt: %v", err)
	}
	for _, v := range []Task{got, saved} {
		if strings.Contains(v.Checks[0].Diagnostic, "private-value") {
			t.Error("unredacted diagnostic")
		}
	}
}

func TestReviewAArtifact(t *testing.T) {
	for _, mode := range []string{"stable", "repeated"} {
		t.Run(mode, func(t *testing.T) {
			reg := NewAdapterRegistry()
			reg.Register(newFakeAdapter("worker", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
				return ExecutionStatus{State: "completed", CandidateRef: "A"}, nil
			}))
			var s *Service
			scope := Scope{Kind: ScopeProject, ProjectID: "artifact"}
			reviews := 0
			reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				reviews++
				if reviews > 2 {
					return ExecutionStatus{State: "failed", Error: "extra review"}, nil
				}
				if reviews == 1 || mode == "repeated" {
					_, err := s.PerformTaskAction(ctx, scope, req.TaskID, "owner", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "output", ProducerNode: "w", CandidateRef: []string{"B", "C"}[reviews-1]}})
					if err != nil {
						t.Error(err)
					}
				}
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
			}))
			s = proofSvc(t, reg)
			task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Artifact", Brief: "Work", Plan: proofPlan(), DoneWhen: []DoneWhenItem{goalItem("ok")}})
			if err != nil {
				t.Fatal(err)
			}
			got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput || len(v.Attempts) > 3 })
			if len(got.Attempts) != 3 || got.Attempts[1].State != "superseded" || mode == "stable" && got.State != TaskDone || mode == "repeated" && (got.State != TaskNeedsInput || !hasPendingDecision(got.Decisions, "review_unclear")) {
				t.Fatalf("state=%s attempts=%d", got.State, len(got.Attempts))
			}
		})
	}
}

func TestReviewAWorktreeIntegration(t *testing.T) {
	ctx := t.Context()
	dir := initTempGitRepo(t)
	start := false
	s, task := reviewATask(t, CreateTaskRequest{Workspace: dir, Start: &start})
	a, err := s.workspace.PrepareWorkspace(ctx, dir, task.ID, "w", true)
	if err != nil || !a.TaskOwned {
		t.Fatalf("allocation: %v", err)
	}
	task.Attempts = []Attempt{{NodeID: "w", WorktreePath: a.WorktreePath, WorktreeBranch: a.Branch, TaskOwnedWorktree: a.TaskOwned}}
	task.Revision++
	if _, err := s.store.SaveTask(ctx, task, task.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
	cleanup := TaskActionRequest{Action: "git_cleanup", NodeID: "w", Meta: map[string]string{"integrated": "true"}}
	if _, err := s.PerformTaskAction(ctx, task.Scope, task.ID, "owner", cleanup); !errors.Is(err, ErrControlConflict) {
		t.Fatalf("unconfirmed cleanup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(a.WorktreePath, "feature"), []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, req := range []TaskActionRequest{
		{Action: "git_commit", NodeID: "w"},
		{Action: "git_integrate", NodeID: "w"},
		{Action: "git_cleanup", NodeID: "w"},
	} {
		if _, err := s.PerformTaskAction(ctx, task.Scope, task.ID, "owner", req); err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
	}
	if _, err := os.Stat(a.WorktreePath); !os.IsNotExist(err) {
		t.Fatal("integrated worktree remains")
	}
}

// A revised plan keeps the worktree Lana made for a step and ignores the one
// the caller names.
func TestReviewARevisedPlanWorktree(t *testing.T) {
	start := false
	s, task := reviewATask(t, CreateTaskRequest{Plan: proofPlan(), Start: &start})
	n := &task.Plan.Nodes[0]
	n.WorktreePath, n.WorktreeBranch, n.TaskOwnedWorktree = "/lana/own", "lana-own", true
	task.Revision++
	if _, err := s.store.SaveTask(t.Context(), task, task.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
	plan := cloneJSON(task.Plan)
	plan.Nodes[0].WorktreePath = "/somewhere/else"
	plan.Nodes[1].WorktreePath, plan.Nodes[1].TaskOwnedWorktree = "/somewhere/else", true
	got, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", Plan: &plan})
	if err != nil {
		t.Fatal(err)
	}
	if n := got.Plan.Nodes[0]; n.WorktreePath != "/lana/own" || n.WorktreeBranch != "lana-own" || !n.TaskOwnedWorktree {
		t.Errorf("lost its own worktree: %+v", n)
	}
	if n := got.Plan.Nodes[1]; n.WorktreePath != "" || n.TaskOwnedWorktree {
		t.Errorf("accepted the caller's worktree: %+v", n)
	}
}
