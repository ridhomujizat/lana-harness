package orchestration

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// keepAfterDone is how long the work folders and earlier versions of a Done
	// task stay.
	keepAfterDone = 7 * 24 * time.Hour
	cleanupEvery  = 24 * time.Hour
)

// cleanupDue runs the cleanup at startup and then once a day.
func (s *Service) cleanupDue(ctx context.Context) {
	now := s.now()
	s.mu.Lock()
	due := s.lastCleanup.IsZero() || now.Sub(s.lastCleanup) >= cleanupEvery
	if due {
		s.lastCleanup = now
	}
	s.mu.Unlock()
	if due {
		s.CleanupFinishedTasks(ctx)
	}
}

// CleanupFinishedTasks removes the temporary worktrees and the replaced
// versions of the tasks that are done for more than seven days. The history,
// the proof, the result and every file of the owner stay.
func (s *Service) CleanupFinishedTasks(ctx context.Context) {
	tasks, err := s.store.ListUncleanedTasks(ctx)
	if err != nil {
		s.logger.Warn("Could not list the finished tasks", "error", err)
		return
	}
	for _, t := range tasks {
		if ctx.Err() != nil {
			return
		}
		if t.cleanable(s.now()) {
			s.cleanupTask(ctx, t.Scope, t.ID)
		}
	}
}

// cleanable reports whether nothing can need the temporary files of a task.
func (t *Task) cleanable(now time.Time) bool {
	if !t.project() || t.State != TaskDone || t.KeepWorkspace || t.CleanedAt != nil || t.Pause != nil {
		return false
	}
	done := t.UpdatedAt // A task from before DoneAt existed.
	if t.DoneAt != nil {
		done = *t.DoneAt
	}
	if now.Sub(done) < keepAfterDone {
		return false
	}
	return !slices.ContainsFunc(t.Decisions, Decision.open) && !slices.ContainsFunc(t.Attempts, func(a Attempt) bool { return a.State == "running" || a.State == "queued" })
}

// delivered reports whether the result is in a place that the cleanup does not
// touch.
func (t *Task) delivered() bool {
	if t.IntegratedRef != "" || t.ResultPlace == resultInProject || t.CandidateRef == "" {
		return true
	}
	return slices.ContainsFunc(t.Pushed, func(p PushedResult) bool { return p.Ref == t.CandidateRef })
}

// safeApart reports whether a result that is not in the project folder is
// certainly stored without its work folders: as a commit on its own branch, or
// as copies of a plain folder. A folder of many repositories needs its work
// folder to combine the result later, so that one stays.
func (s *Service) safeApart(ctx context.Context, t Task) bool {
	if t.CandidateBranch != "" {
		return !s.workspace.isRoot(ctx, t.Workspace) && !strings.Contains(t.CandidateRef, "-dirty-") && s.workspace.commitOf(ctx, t.Workspace, t.CandidateRef) != "" &&
			s.workspace.isAncestor(ctx, t.Workspace, t.CandidateRef, "refs/heads/"+t.CandidateBranch)
	}
	if t.ResultPlace != resultOnBranch || !s.evidence.hasFolder(t.ID) || !s.workspace.plainFolder(ctx, t.Workspace) {
		return false
	}
	for _, list := range s.evidence.fileVersions(t) {
		if slices.ContainsFunc(list, func(v fileVersion) bool { return v.live && !s.evidence.hasCopy(t.ID, v.digest) }) {
			return false
		}
	}
	return true
}

// workFolderBack makes the work folder of a result again after the cleanup,
// because newer project files are combined and checked there. The next cleanup
// removes it.
func (s *Service) workFolderBack(ctx context.Context, t *Task) {
	if !t.project() || t.CleanedAt == nil || !t.canUseResult() || t.CandidateBranch == "" || t.CandidateWorktree == "" || s.workspace.isRoot(ctx, t.Workspace) {
		return
	}
	if _, err := os.Lstat(t.CandidateWorktree); !os.IsNotExist(err) {
		return
	}
	if _, err := s.workspace.gitCmd(ctx, t.Workspace, "worktree", "add", "--quiet", t.CandidateWorktree, t.CandidateBranch); err != nil {
		s.logger.Warn("Could not make the work folder again", "task", t.ID, "error", err) // Only a combination needs it, and that asks.
		return
	}
	t.CleanedAt = nil
}

// canKeepWorkspace reports whether temporary files are left to keep.
func (t *Task) canKeepWorkspace() bool {
	return t.project() && t.CleanedAt == nil && t.State != TaskCanceled && t.State != TaskCanceling
}

func (s *Service) cleanupTask(ctx context.Context, scope Scope, id string) {
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	t, err := s.store.GetTask(ctx, scope.Key(), id)
	now := s.now().UTC()
	if err != nil || !t.cleanable(now) || !t.delivered() && !s.safeApart(ctx, t) {
		return
	}
	owned, err := s.workspace.taskWorktrees(ctx, t.Workspace, t.ID)
	if err != nil {
		s.logger.Warn("Could not list the work folders", "task", t.ID, "error", err)
		return
	}
	store := s.workspace.store(ctx, t.Workspace)
	left, removed, gone := 0, []string{}, map[string]bool{}
	// clean reports whether the folder is gone. It never touches a folder that
	// is not in the list, and one with changes that no commit holds stays.
	clean := func(dir string) bool {
		if dir = realPath(dir); gone[dir] {
			return true
		}
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			gone[dir] = true
			return true
		}
		if !owned[dir] {
			return false
		}
		if err := s.workspace.CleanupWorktree(ctx, store, dir, true, true); err != nil {
			left++
			s.logger.Warn("A work folder stays for now", "task", t.ID, "folder", dir, "error", err)
			delete(owned, dir) // One try and one count for each run.
			return false
		}
		gone[dir] = true
		removed = append(removed, dir)
		return true
	}
	for i := range t.Attempts {
		a := &t.Attempts[i]
		local := a.DeviceID == "" || a.DeviceID == s.LocalDeviceID()
		if local && a.TaskOwnedWorktree && a.WorktreePath != "" && a.ReleasedAt == nil && clean(a.WorktreePath) {
			a.ReleasedAt = &now
		}
	}
	// The combined result has a worktree without an attempt.
	if t.CandidateBranch != "" && t.CandidateWorktree != "" {
		clean(t.CandidateWorktree)
	}
	for dir := range maps.Clone(owned) {
		if strings.HasPrefix(filepath.Base(dir), sanitizeBranchToken(t.ID)+"-verified-") {
			clean(dir)
		}
	}
	if left > 0 && len(removed) == 0 {
		return // The next run tries again.
	}
	event := "task.cleanup_partial"
	if left == 0 {
		s.evidence.dropCopies(t, true)
		t.CleanedAt, event = &now, "task.cleaned"
	}
	t.Revision++
	t.AllowedActions = s.computeAllowedActions(t)
	if _, err := s.store.SaveTask(ctx, t, t.Revision-1, []Event{taskEvent(scope, t, event, "system", map[string]any{"removed": removed, "left": left}, now)}, nil); err != nil {
		s.logger.Warn("Could not record a cleanup", "task", t.ID, "error", err)
	}
}

// taskWorktrees lists the worktrees that Lana made for a task. Git must know the
// folder as a worktree of this project, and its place and name must be Lana's.
func (m *WorkspaceManager) taskWorktrees(ctx context.Context, project, taskID string) (map[string]bool, error) {
	out := map[string]bool{}
	store := m.store(ctx, project)
	if m.CommitSHA(ctx, store) == "" && store == project {
		return out, nil // A plain folder has none.
	}
	list, err := m.gitCmd(ctx, store, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	for _, line := range parseNullSeparated(list) {
		dir, ok := strings.CutPrefix(line, "worktree ")
		if ok && filepath.Base(filepath.Dir(filepath.Dir(dir))) == ".lana-worktrees" && strings.HasPrefix(filepath.Base(dir), sanitizeBranchToken(taskID)+"-") {
			out[dir] = true
		}
	}
	return out, nil
}

// realPath follows links, as Git does for its list.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
