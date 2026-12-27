package orchestration

import (
	"context"
	"fmt"
)

const dependencyLost = "dependency_lost"

// lostDependencies lists the tasks that this one waits for but that will not
// finish.
func lostDependencies(task Task, scopeTasks map[string]Task) []string {
	var lost []string
	for _, id := range task.DependsOnTasks {
		if dep, ok := scopeTasks[id]; !ok || dep.State == TaskCanceled || dep.State == TaskFailed {
			lost = append(lost, id)
		}
	}
	return lost
}

func (s *Service) scopeTasks(ctx context.Context, scope Scope) map[string]Task {
	list, _, _ := s.store.ListTasks(ctx, scope.Key())
	tasks := make(map[string]Task, len(list))
	for _, t := range list {
		tasks[t.ID] = t
	}
	return tasks
}

// askLostDependency asks the owner what to do with a task that would wait
// forever. It tells whether the task now waits for an answer.
func (s *Service) askLostDependency(ctx context.Context, scope Scope, task *Task, scopeTasks map[string]Task, stages []Stage) bool {
	lost := lostDependencies(*task, scopeTasks)
	if len(lost) == 0 {
		return false
	}
	dep, now := scopeTasks[lost[0]], s.now().UTC()
	reason := "The task that this one waits for no longer exists. Start anyway?"
	if dep.ID != "" {
		reason = fmt.Sprintf("This task waits for %s %q, which was %s. Start anyway?", dep.Key, capRunes(dep.Title, 80), dep.State)
	}
	d := Decision{ID: newID("dec"), TaskID: task.ID, Kind: dependencyLost, Action: dependencyLost, Reason: reason, Choices: []string{"continue", "cancel"}, Status: "pending", CreatedAt: now}
	revision := task.Revision
	task.Decisions = append(task.Decisions, d)
	task.ReturnStageID = task.StageID
	task.StageID = findStageByKind(stages, StageNeedYou, StageNeedYou)
	task.State, task.Reason = TaskNeedsInput, reason
	task.Revision++
	task.UpdatedAt = now
	event := taskEvent(scope, *task, "decision.requested", "system", map[string]any{"reason": reason, "decision_id": d.ID, "kind": d.Kind}, now)
	_, _ = s.store.SaveTask(ctx, *task, revision, []Event{event}, nil)
	return true
}
