package store

import (
	"errors"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestFindTaskByIDPrefix(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	for _, id := range []string{"task_06HB5KT9AAA", "task_06HB48J2BBB"} {
		task := orchestration.Task{ID: id, Scope: orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "p"}, Revision: 1, State: orchestration.TaskDone}
		if _, err := s.SaveTask(ctx, task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.FindTaskByIDPrefix(ctx, "task_06hb48j2"); err != nil || got.ID != "task_06HB48J2BBB" {
		t.Fatal(got.ID, err)
	}
	for _, prefix := range []string{"", "task_07", "task%"} {
		if _, err := s.FindTaskByIDPrefix(ctx, prefix); !errors.Is(err, orchestration.ErrNotFound) {
			t.Fatal(prefix, err)
		}
	}
}
