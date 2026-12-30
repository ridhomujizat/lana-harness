package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// ownerTakeover is the open question while the owner changes the work by
	// hand. It keeps the task in Need You, with the folder and the way back.
	ownerTakeover = "owner_takeover"
	// ownerExecutor marks the attempt that records the owner's own changes.
	ownerExecutor = "owner"
)

// reviewedWork finds the last work step in front of a review. The owner's
// changes count as a new result of that step.
func (t *Task) reviewedWork(review PlanNode) *PlanNode {
	before := ancestorNodes(t.Plan, review.ID)
	var last *PlanNode
	for i := range t.Plan.Nodes {
		w := &t.Plan.Nodes[i]
		if w.Kind != "work" || w.State == NodeSkipped || (len(review.DependsOn) > 0 && !before[w.ID]) {
			continue
		}
		if last == nil || !ancestorNodes(t.Plan, last.ID)[w.ID] {
			last = w
		}
	}
	return last
}

// takeOverCandidate gives the owner a folder of their own with the reviewed
// work. No agent writes there, and the task waits until the owner gives it back.
func (s *Service) takeOverCandidate(ctx context.Context, t *Task, n *PlanNode, d Decision, stages []Stage, now time.Time) error {
	if t.Workspace == "" || t.reviewedWork(*n) == nil {
		return codedErr(ErrControlConflict, "no_candidate", "This task has no files to take over.", nil)
	}
	alloc := WorktreeAllocation{WorktreePath: t.Workspace}
	store := s.workspace.store(ctx, t.Workspace)
	ref := s.workspace.HeadSHA(ctx, store)
	if s.workspace.CommitSHA(ctx, store) != "" {
		var refs []string
		for _, r := range append([]string{d.CandidateRef}, collectInputCandidateRefs(*t, *n)...) {
			if r == "" || s.workspace.CommitRef(ctx, store, r) == "" {
				continue
			}
			refs = append(refs, r)
			if r == d.CandidateRef {
				break // The reviewed commit already holds every input.
			}
		}
		if len(refs) == 0 {
			return codedErr(ErrControlConflict, "no_candidate", "The work is not in this project folder. It can be on another laptop.", nil)
		}
		var err error
		if alloc, err = s.workspace.PrepareWorkspaceWithInputs(ctx, t.Workspace, t.ID, "owner", true, refs); err != nil {
			return err
		}
		ref = alloc.StartRef
	}
	n.InputOwner = InputOwnerOwner
	t.askReviewOwner(n, &Attempt{ID: d.AttemptID, CandidateRef: ref, WorktreePath: alloc.WorktreePath}, stages, now, ownerTakeover,
		"You are changing the files. Give the work back when you are done.", "give_back", "cancel")
	t.CandidateBranch = alloc.Branch
	return nil
}

// giveBackCandidate saves the owner's changes as a new attempt of the work
// step. The checks and the review then run again as after any other attempt.
func (s *Service) giveBackCandidate(ctx context.Context, t *Task, n *PlanNode, d Decision, stages []Stage, now time.Time) (dispatch bool, err error) {
	w := t.reviewedWork(*n)
	dir := t.CandidateWorktree
	if _, serr := os.Stat(dir); w == nil || serr != nil {
		return false, codedErr(ErrControlConflict, "worktree_missing", fmt.Sprintf("The folder %s is gone. Restore it, or cancel the task.", dir), nil)
	}
	git := t.CandidateBranch != ""
	ref := s.workspace.HeadSHA(ctx, dir)
	if git {
		if ref, err = s.workspace.SnapshotTaskWorktree(s.evidence.gitContext(ctx, t.ID), dir, t.ID, "owner"); err != nil {
			return false, err
		}
	}
	n.InputOwner = InputOwnerCoordinator
	n.State = NodePending
	n.Reason = ""
	n.RetryCount = 0
	w.RetryCount = 0
	n.resetStrategy()
	w.resetStrategy()
	t.RepairPending = false
	t.ReviewLimit = t.RepairCount + 2 // One repair may follow the owner's changes.
	t.Reason = ""
	t.ReturnStageID = ""
	if ref == d.CandidateRef {
		t.State = TaskQueued
		t.StageID = findStageByKind(stages, StageReview, StageReview)
		return true, nil
	}
	a := Attempt{
		ID: newID("att"), TaskID: t.ID, PlanRevision: t.PlanRevision, NodeID: w.ID, Sequence: countNodeAttempts(t.Attempts, w.ID) + 1,
		State: "running", DeviceID: s.LocalDeviceID(), Executor: ownerExecutor, InputOwner: InputOwnerCoordinator,
		Workspace: t.Workspace, WorktreePath: dir, WorktreeBranch: t.CandidateBranch, TaskOwnedWorktree: git,
		CandidateRef: ref, ReconciliationStatus: "clean", StartedAt: now,
	}
	for _, old := range slices.Backward(t.Attempts) {
		if old.NodeID == w.ID && old.BaseRef != "" {
			a.BaseRef = old.BaseRef
			break
		}
	}
	a.DispatchKey = fmt.Sprintf("dk:%s:%d:%s:%d", t.ID, t.PlanRevision, w.ID, a.Sequence)
	a.LeaseGeneration = int64(a.Sequence)
	t.Attempts = append(t.Attempts, a)
	w.State = NodeRunning
	w.Reason = ""
	w.WorktreePath, w.WorktreeBranch, w.TaskOwnedWorktree = dir, t.CandidateBranch, git
	if git {
		w.ResumeRef = ref // An agent that repairs this starts from the owner's commit.
	}
	t.State = TaskRunning
	t.StageID = findStageByKind(stages, StageInProgress, StageInProgress)
	return false, nil
}

// WorktreeTask returns the task that owns a worktree folder, and whether the
// owner took over the work in it. A folder of no task gives ErrNotFound.
func (s *Service) WorktreeTask(ctx context.Context, dir string) (t Task, takenOver bool, err error) {
	dir = filepath.Clean(dir)
	// PrepareWorkspaceWithInputs names the folder <task>-<step>-<time>.
	prefix, _, ok := strings.Cut(filepath.Base(dir), "-")
	if !ok || !strings.HasPrefix(prefix, "task_") || filepath.Base(filepath.Dir(filepath.Dir(dir))) != ".lana-worktrees" {
		return Task{}, false, ErrNotFound
	}
	if t, err = s.store.FindTaskByIDPrefix(ctx, prefix); err != nil {
		return Task{}, false, err
	}
	return t, t.CandidateWorktree == dir && hasPendingDecision(t.Decisions, ownerTakeover), nil
}
