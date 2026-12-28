package orchestration

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// stopWait is how long an action waits for the end of a stopped worker, so that
// a normal stop is over when the answer comes.
const stopWait = 2 * time.Second

const (
	stoppedByPrefix = "stopped by "
	stillStopping   = "waiting until the stopped worker has ended"
)

// stop asks the worker of an attempt to end. The attempt stays "canceling" until
// that is confirmed, because its laptop can be away and still work.
func (a *Attempt) stop(by string) { a.State, a.Error = "canceling", stoppedByPrefix+by }

// stoppedByHand reports an attempt that somebody stopped or replaced. A pause
// only interrupts, so its late result still counts.
func (a Attempt) stoppedByHand() bool {
	return a.State == "canceling" && strings.HasPrefix(a.Error, stoppedByPrefix) && a.Error != pausedAttempt
}

// stopping reports whether an earlier worker of the step may still run.
func (t *Task) stopping(nodeID string) bool {
	return t.project() && slices.ContainsFunc(t.Attempts, func(a Attempt) bool { return a.NodeID == nodeID && a.State == "canceling" })
}

// endStopped stops the workers of a changed Project task and goes on as soon as
// each one is really over. Tick asks again for those that did not confirm.
func (s *Service) endStopped(ctx context.Context, task Task, ids []string) Task {
	var wait sync.WaitGroup
	for _, id := range ids {
		i := slices.IndexFunc(task.Attempts, func(a Attempt) bool { return a.ID == id })
		if i < 0 {
			continue
		}
		device := task.Attempts[i].DeviceID
		wait.Add(1)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer wait.Done()
			if device == "" || device == "local" || device == s.LocalDeviceID() {
				s.stopLiveAttempt(s.rootContext(), id)
			}
			s.stopPaused(task.Scope, task.ID, id)
			if !s.disableAutoExec {
				s.DispatchReadyNodes(s.rootContext(), task.Scope, task.ID)
			}
		}()
	}
	over := make(chan struct{})
	go func() { wait.Wait(); close(over) }()
	select {
	case <-over:
	case <-ctx.Done():
	case <-time.After(stopWait):
	}
	if latest, err := s.GetTask(ctx, task.Scope, task.ID); err == nil {
		return latest
	}
	return task
}
