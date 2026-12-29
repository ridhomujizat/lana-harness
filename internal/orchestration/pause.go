package orchestration

import (
	"context"
	"errors"
	"slices"
	"time"
)

// pauseGrace is how long a stopped worker may take to end by itself.
var pauseGrace = 5 * time.Second

const pausedAttempt = "stopped by pause"

// pause holds a task at once. Nothing starts from here on, and every running
// attempt is asked to stop. It returns those attempts.
func (t *Task) pause(actor, reason string, events *[]Event, now time.Time) ([]string, error) {
	if !t.State.IsActive() || t.State == TaskCanceling || t.State == TaskTodo {
		return nil, codedErr(ErrControlConflict, "cannot_pause", "only a task that works can be paused", nil)
	}
	if t.Pause != nil {
		return nil, nil
	}
	t.Pause = &TaskPause{State: PausePausing, By: actor, Reason: reason, At: now}
	var stop []string
	for i := range t.Attempts {
		if a := &t.Attempts[i]; a.State == "running" || a.State == "queued" {
			a.State = "canceling"
			stop = append(stop, a.ID)
		}
	}
	*events = append(*events, taskEvent(t.Scope, *t, "task.pausing", actor, map[string]any{"attempts": stop, "reason": reason}, now))
	t.settlePause(events, now)
	return stop, nil
}

// settlePause ends the pausing state when every attempt confirmed its stop.
func (t *Task) settlePause(events *[]Event, now time.Time) {
	if t.Pause != nil && t.Pause.State == PausePausing && !t.running() {
		t.Pause.State = PausePaused
		*events = append(*events, taskEvent(t.Scope, *t, "task.paused", t.Pause.By, nil, now))
	}
}

// stopConfirmed closes an attempt that a pause or a person stopped. After a pause
// its step goes on later from the files that it left.
func (t *Task) stopConfirmed(i int, checkpoint string, stages []Stage, events *[]Event, now time.Time) {
	a := &t.Attempts[i]
	why := "The pause"
	if a.stoppedByHand() {
		why = "The stop"
	} else {
		a.Error = pausedAttempt
	}
	a.State, a.ReconciliationStatus, a.Disconnected = "canceled", "reconciled", false
	if findNodeIndex(t.Plan.Nodes, a.NodeID) < 0 {
		a.State = "superseded" // A plan change removed its step.
	}
	a.Checkpoint = checkpoint
	a.EndedAt = &now
	if j := findNodeIndex(t.Plan.Nodes, a.NodeID); j >= 0 && (t.Plan.Nodes[j].State == NodeRunning || t.Plan.Nodes[j].State == NodeReviewing) {
		n := &t.Plan.Nodes[j]
		n.Disconnected = false
		if n.SideEffectRisk {
			// Nobody knows how far the external action came.
			n.State, n.Reason = NodeNeedsInput, "stopped in the middle of an external action"
			a.State, a.ReconciliationStatus = "uncertain", "uncertain"
			d := Decision{
				ID: newID("dec"), TaskID: t.ID, NodeID: n.ID, AttemptID: a.ID, Kind: "reconcile_uncertain", Action: "reconcile_before_retry",
				Reason:  why + " interrupted an external action. Check whether it happened before it runs again.",
				Choices: []string{"approve", "retry", "cancel"}, Status: "pending", CreatedAt: now,
			}
			t.Decisions = append(t.Decisions, d)
			*events = append(*events, taskEvent(t.Scope, *t, "decision.requested", "system", map[string]any{"decision_id": d.ID, "node_id": n.ID, "reason": d.Reason}, now))
		} else {
			n.State, n.Reason = NodePending, "Stopped by the pause"
			if checkpoint != "" {
				n.ResumeRef = checkpoint
			}
			n.Recovery = "The task was paused. " + goesOn(*n)
		}
	}
	t.trackUsage()
	*events = append(*events, taskEvent(t.Scope, *t, "attempt.stopped", "system", map[string]any{"attempt_id": a.ID, "node_id": a.NodeID, "reason": a.Error}, now))
	t.settlePause(events, now)
	t.syncQuestions(stages, now)
}

// stopForPause stops the attempts of a paused task and waits until each one is
// really over. An attempt that does not confirm keeps the task in pausing.
func (s *Service) stopForPause(scope Scope, taskID string, attempts []string) {
	for _, id := range attempts {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.stopPaused(scope, taskID, id)
		}()
	}
}

func (s *Service) stopPaused(scope Scope, taskID, attemptID string) {
	ctx := s.rootContext()
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil {
		return
	}
	i := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.State == "canceling" })
	if i < 0 {
		return
	}
	s.liveMu.Lock()
	live := s.liveAttempts[attemptID]
	s.liveMu.Unlock()
	if a := t.Attempts[i]; a.DeviceID != "" && a.DeviceID != "local" && a.DeviceID != s.LocalDeviceID() {
		if live == nil { // A linked laptop has a waiter, which sends the stop itself.
			if _, err := s.ReconcileRemoteAttempt(ctx, scope, taskID, attemptID); errors.Is(err, ErrNotFound) && a.Disconnected {
				s.confirmStop(scope, taskID, attemptID) // It never arrived there.
			}
		}
		return
	}
	switch {
	case live == nil:
	case live.done == nil: // Not started yet.
		live.cancel()
		if !s.waitGone(ctx, attemptID) {
			return
		}
	default:
		_ = live.adapter.Stop(ctx, live.handle)
		select {
		case <-live.done:
		case <-ctx.Done():
			return
		case <-time.After(pauseGrace):
			live.cancel()
			<-live.done
			if st, err := live.adapter.Observe(ctx, live.handle); err == nil && st.State == "running" {
				return // Tick asks again.
			}
		}
	}
	s.confirmStop(scope, taskID, attemptID)
}

func (s *Service) waitGone(ctx context.Context, attemptID string) bool {
	for range 200 {
		s.liveMu.Lock()
		_, alive := s.liveAttempts[attemptID]
		s.liveMu.Unlock()
		if !alive {
			return true
		}
		if !sleep(ctx, 25*time.Millisecond) {
			return false
		}
	}
	return false
}

// confirmStop records that a stopped attempt is over.
func (s *Service) confirmStop(scope Scope, taskID, attemptID string) {
	ctx := context.Background()
	mu := s.scopeMutex(scope.Key())
	mu.Lock()
	defer mu.Unlock()
	t, err := s.store.GetTask(ctx, scope.Key(), taskID)
	if err != nil || t.State == TaskCanceling || t.State == TaskCanceled {
		return
	}
	i := slices.IndexFunc(t.Attempts, func(a Attempt) bool { return a.ID == attemptID && a.State == "canceling" })
	if i < 0 {
		return
	}
	stages, _, _ := s.resolveStagesForScope(ctx, scope, t.BoardID)
	a, now, revision := t.Attempts[i], s.now().UTC(), t.Revision
	kept := ""
	if j := findNodeIndex(t.Plan.Nodes, a.NodeID); j >= 0 {
		kept = s.checkpoint(ctx, t.ID, t.Plan.Nodes[j], a.WorktreePath, a.BaseRef, a.TaskOwnedWorktree)
	}
	var events []Event
	t.stopConfirmed(i, kept, stages, &events, now)
	t.Revision++
	t.UpdatedAt = now
	t.AllowedActions = s.computeAllowedActions(t)
	if _, err := s.store.SaveTask(ctx, t, revision, events, nil); err != nil {
		s.logger.Error("Could not save a stopped attempt", "attempt", attemptID, "error", err)
		return
	}
	s.evidence.cleanupAttempt(taskID, attemptID)
}

// resumePausing asks again for the stops that are not confirmed yet.
func (s *Service) resumePausing(ctx context.Context) {
	tasks, err := s.store.ListAllActiveTasks(ctx)
	if err != nil {
		return
	}
	for _, t := range tasks {
		if !t.project() || t.State == TaskCanceling {
			continue
		}
		var open []string
		for _, a := range t.Attempts {
			if a.State == "canceling" && s.now().Sub(t.UpdatedAt) > pauseGrace {
				open = append(open, a.ID)
			}
		}
		s.stopForPause(t.Scope, t.ID, open)
	}
}
