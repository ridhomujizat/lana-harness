package orchestration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// takenOver runs a task until its review asks the owner, and takes it over.
func takenOver(t *testing.T, items []DoneWhenItem, work, review func(ExecutionRequest, int) string) (*Service, Task, Decision) {
	t.Helper()
	s, task := runDoneWhen(t, 1, items, work, review)
	d := task.Decisions[len(task.Decisions)-1]
	if task.State != TaskNeedsInput || d.Kind != "review_not_converging" {
		t.Fatal(task.State, task.Reason, d)
	}
	task, err := s.ResolveDecision(context.Background(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "take_over"})
	if err != nil {
		t.Fatal(err)
	}
	return s, task, task.Decisions[len(task.Decisions)-1]
}

func TestTakeOverKeepsTheTaskWithTheOwner(t *testing.T) {
	ctx := context.Background()
	s, task, d := takenOver(t, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(ExecutionRequest, int) string { return reviewText("not_met") })
	if task.State != TaskNeedsInput || d.Kind != ownerTakeover || d.Status != "pending" || !slices.Equal(d.Choices, []string{"give_back", "cancel"}) {
		t.Fatal(task.State, d)
	}
	for _, a := range task.Attempts {
		if a.WorktreePath == task.CandidateWorktree {
			t.Fatal("the owner shares a folder with an agent", a.NodeID)
		}
	}
	if body, err := os.ReadFile(filepath.Join(task.CandidateWorktree, "csv")); err != nil || string(body) != "first\n2\n" {
		t.Fatal(string(body), err)
	}
	for dir, want := range map[string]bool{task.CandidateWorktree: true, task.Attempts[0].WorktreePath: false} {
		if got, held, err := s.WorktreeTask(ctx, dir); err != nil || got.ID != task.ID || held != want {
			t.Fatal(dir, got.ID, held, err)
		}
	}
	if _, _, err := s.WorktreeTask(ctx, task.Workspace); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	attempts := len(task.Attempts)
	s.DispatchReadyNodes(ctx, task.Scope, task.ID)
	for _, action := range []string{"retry", "skip", "move"} {
		if _, err := s.PerformTaskAction(ctx, task.Scope, task.ID, "worker", TaskActionRequest{Action: action, NodeID: "r", StageID: StageDone, Reason: "x"}); !errors.Is(err, ErrControlConflict) {
			t.Fatal(action, err)
		}
	}
	if _, err := s.ResolveDecision(ctx, task.Scope, task.ID, "worker", ResolveDecisionRequest{DecisionID: d.ID, Response: "give_back"}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	// A folder that is gone keeps the question open.
	moved := task.CandidateWorktree + "-moved"
	if err := os.Rename(task.CandidateWorktree, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(ctx, task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "give_back"}); !errors.Is(err, ErrControlConflict) {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, task.Scope, task.ID)
	if err != nil || len(got.Attempts) != attempts || !hasPendingDecision(got.Decisions, ownerTakeover) {
		t.Fatal(err, len(got.Attempts))
	}
	if got, err = s.ResolveDecision(ctx, task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "cancel"}); err != nil || got.State != TaskCanceled {
		t.Fatal(err, got.State)
	}
}

func TestGiveBackChecksTheOwnersChanges(t *testing.T) {
	ctx := context.Background()
	items := []DoneWhenItem{goalItem("csv"), {ID: "test", Text: "No bug", Check: DoneWhenCheck{Kind: "command", Command: "! grep -q bug csv"}}}
	for _, mode := range []string{"files", "commit", "broken"} {
		t.Run(mode, func(t *testing.T) {
			var repair string
			s, task, d := takenOver(t, items, func(r ExecutionRequest, i int) string {
				if i > 2 {
					body, _ := os.ReadFile(filepath.Join(r.WorktreePath, "csv"))
					repair = string(body)
				}
				return writeCandidate(r, i)
			}, func(r ExecutionRequest, i int) string {
				if i <= 2 {
					return reviewText("not_met")
				}
				if mode != "broken" && !strings.Contains(r.Instructions, "by hand") {
					t.Error("the review does not see the owner's changes")
				}
				return reviewText("met")
			})
			dir := task.CandidateWorktree
			text := "by hand\n"
			if mode == "broken" {
				text += "bug\n"
			}
			if err := errors.Join(os.WriteFile(filepath.Join(dir, "csv"), []byte(text), 0o644), os.WriteFile(filepath.Join(dir, "new file"), nil, 0o644)); err != nil {
				t.Fatal(err)
			}
			if mode == "commit" {
				if out, err := exec.Command("git", "-C", dir, "-c", "user.name=o", "-c", "user.email=o@example.com", "commit", "-qam", "mine").CombinedOutput(); err != nil {
					t.Fatal(string(out), err)
				}
			}
			if _, err := s.ResolveDecision(ctx, task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "give_back"}); err != nil {
				t.Fatal(err)
			}
			got := waitForTaskState(t, s, task.Scope, task.ID, func(x Task) bool { return x.State == TaskDone })
			i := slices.IndexFunc(got.Attempts, func(a Attempt) bool { return a.Executor == ownerExecutor })
			if i < 0 {
				t.Fatal("no attempt records the owner's changes")
			}
			a := got.Attempts[i]
			if a.State != "completed" || a.NodeID != "w" || !slices.Contains(a.ChangedFiles, "new file") || !slices.Contains(a.ChangedFiles, "csv") {
				t.Fatal(a)
			}
			if !slices.ContainsFunc(got.Evidence, func(e Evidence) bool { return e.AttemptID == a.ID && e.Title == candidateDiff }) {
				t.Fatal("no diff of the owner's changes", got.Evidence)
			}
			if (mode == "broken") != (repair == text) {
				t.Fatalf("the repair started from %q", repair)
			}
			if mode != "broken" && got.CandidateRef != a.CandidateRef && !s.sameCandidate(got.Workspace, got.CandidateRef, a.CandidateRef) {
				t.Fatal("the result is not the owner's version", got.CandidateRef, a.CandidateRef)
			}
		})
	}
}

func TestGiveBackWithoutChanges(t *testing.T) {
	s, task, d := takenOver(t, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(_ ExecutionRequest, i int) string {
		if i > 2 {
			return reviewText("met")
		}
		return reviewText("not_met")
	})
	if _, err := s.ResolveDecision(context.Background(), task.Scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "give_back"}); err != nil {
		t.Fatal(err)
	}
	got := waitForTaskState(t, s, task.Scope, task.ID, func(x Task) bool { return x.State == TaskDone })
	if slices.ContainsFunc(got.Attempts, func(a Attempt) bool { return a.Executor == ownerExecutor }) || got.ReviewRound != task.ReviewRound+1 {
		t.Fatal(got.ReviewRound, task.ReviewRound)
	}
}

func TestTakeOverPlainFolder(t *testing.T) {
	ctx := context.Background()
	s := NewService(ServiceOptions{DisableAutoExec: true})
	defer s.Close()
	dir := t.TempDir()
	task := Task{Workspace: dir, ID: "plain", Plan: Plan{Nodes: []PlanNode{{ID: "w", Kind: "work", State: NodePassed}, {ID: "r", Kind: "review", DependsOn: []string{"w"}}}}}
	if err := s.takeOverCandidate(ctx, &task, &task.Plan.Nodes[1], Decision{}, nil, s.now()); err != nil || task.CandidateWorktree != dir {
		t.Fatal(err, task.CandidateWorktree)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.giveBackCandidate(ctx, &task, &task.Plan.Nodes[1], task.Decisions[0], nil, s.now()); err != nil || len(task.Attempts) != 1 || task.Attempts[0].TaskOwnedWorktree {
		t.Fatal(err, task.Attempts)
	}
}
