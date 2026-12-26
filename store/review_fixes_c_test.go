package store

import (
	"fmt"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestReviewCCanceledReceipt(t *testing.T) {
	s, _ := openTest(t)
	rec := orchestration.RemoteAttemptReceipt{AttemptID: "att", Generation: 1, State: "running"}
	for _, state := range []string{"running", "canceled", "completed"} {
		rec.State = state
		if err := s.SaveRemoteReceipt(t.Context(), rec); err != nil && state != "completed" {
			t.Fatal(err)
		}
	}
	if got, _, err := s.GetRemoteReceipt(t.Context(), "att"); err != nil || got.State != "canceled" {
		t.Fatalf("state %s err %v", got.State, err)
	}
}

func TestReviewCSnapshotCursor(t *testing.T) {
	s, _ := openTest(t)
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "p"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; i <= 100; i++ {
			task := orchestration.Task{Scope: scope, ID: "task", Revision: i}
			ev := orchestration.Event{ScopeKey: scope.Key(), ID: fmt.Sprint(i), TaskID: task.ID, Revision: i}
			if _, err := s.SaveTask(t.Context(), task, i-1, []orchestration.Event{ev}, nil); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	defer func() { <-done }()
	for {
		tasks, cur, err := s.ListTasks(t.Context(), scope.Key())
		if err != nil {
			t.Fatal(err)
		}
		rev := 0
		if len(tasks) > 0 {
			rev = tasks[0].Revision
		}
		if cur > int64(rev) {
			t.Fatalf("cursor %d ahead of revision %d", cur, rev)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}
