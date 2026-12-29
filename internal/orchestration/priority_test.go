package orchestration

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReadyOrderPrefersStepsThatUnlockMore(t *testing.T) {
	plan := Plan{Nodes: []PlanNode{workStep("alone"), workStep("root"), workStep("x", "root"), workStep("y", "x"), workStep("z", "root")}}
	if got := readyOrder(plan); got[0] != 1 || got[1] != 2 || got[2] != 0 {
		t.Fatalf("order %v", got)
	}
	// A dependency that is only an edge counts the same, and done steps do not count.
	plan = Plan{Nodes: []PlanNode{workStep("a"), workStep("b"), workStep("c")}, Edges: []PlanEdge{{From: "b", To: "c"}}}
	if got := readyOrder(plan); got[0] != 1 {
		t.Fatalf("order %v", got)
	}
	plan.Nodes[2].State = NodePassed
	if got := readyOrder(plan); got[0] != 0 {
		t.Fatalf("order %v", got)
	}
}

func TestPriorityOrdersFutureSlots(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	waiting := func(id, priority string, since time.Duration) Task {
		at := now.Add(-since)
		return Task{ID: id, Priority: priority, Plan: Plan{Nodes: []PlanNode{{ID: "n", State: NodeQueued, QueuedAt: &at}}}}
	}
	ids := func(list []Task) string {
		var out []string
		for _, v := range list {
			out = append(out, v.ID)
		}
		return strings.Join(out, " ")
	}
	got := ids(queueOrder([]Task{waiting("low", PriorityLow, 0), waiting("normal", "", 0), waiting("high", PriorityHigh, 0)}, now))
	if got != "high normal low" {
		t.Fatalf("order %s", got)
	}
	// After two steps of waiting a low task is as urgent as a new high one.
	got = ids(queueOrder([]Task{waiting("low", PriorityLow, 2*agingStep), waiting("normal", "", 0)}, now))
	if got != "low normal" {
		t.Fatalf("order %s", got)
	}
}

// New High tasks arrive all the time and there is one slot. Low still runs.
func TestLowPriorityDoesNotStarve(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	low := now
	for round := range 100 {
		claims := []slotClaim{
			{task: "low", scope: "project:a", urgency: Task{Priority: PriorityLow}.urgency(low, now), since: low, steps: 1},
			{task: fmt.Sprint("high", round), scope: "project:a", urgency: Task{Priority: PriorityHigh}.urgency(now, now), since: now, steps: 3},
		}
		if nextSlots(claims, 1, map[string]int{"project:a": 4}, map[string]int{}, map[string]int{})["low"] == 1 {
			if round == 0 {
				t.Fatal("low came before high")
			}
			return
		}
		now = now.Add(5 * time.Minute)
	}
	t.Fatal("the low task never got a slot")
}

func TestSlotsAreFairBetweenProjectsAndTasks(t *testing.T) {
	now := time.Now()
	claims := []slotClaim{
		{task: "a1", scope: "a", urgency: 1, since: now, steps: 9},
		{task: "a2", scope: "a", urgency: 1, since: now, steps: 9},
		{task: "b1", scope: "b", urgency: 1, since: now.Add(time.Minute), steps: 9},
	}
	free := map[string]int{"a": 9, "b": 9}
	got := nextSlots(claims, 4, free, map[string]int{}, map[string]int{})
	if got["a1"] != 1 || got["a2"] != 1 || got["b1"] != 2 {
		t.Fatalf("slots %v", got)
	}
	// A project that already uses slots waits for the other one.
	got = nextSlots(claims, 2, free, map[string]int{"b": 3}, map[string]int{"a1": 1})
	if got["b1"] != 0 || got["a2"] != 1 {
		t.Fatalf("slots %v", got)
	}
}

func TestSetPriority(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), nil))
	s := newTaskActionService(t, reg, false)
	scope := taskActionScope(t, s)
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "T", Brief: "Work", Coordinator: "worker", Priority: "High"})
	if err != nil || task.Priority != PriorityHigh || !slices.Contains(task.AllowedActions, "set_priority") {
		t.Fatalf("priority %q actions %v err %v", task.Priority, task.AllowedActions, err)
	}
	task, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "set_priority", Priority: "low"})
	if err != nil || task.Priority != PriorityLow {
		t.Fatalf("priority %q err %v", task.Priority, err)
	}
	for _, bad := range []string{"", "urgent"} {
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "set_priority", Priority: bad}); err == nil {
			t.Fatalf("priority %q was accepted", bad)
		}
	}
	if _, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "T", Brief: "Work", Coordinator: "worker", Priority: "now"}); err == nil {
		t.Fatal("an unknown priority was accepted")
	}
	pane := Scope{Kind: ScopeWorkbench, SpaceID: "space"}
	wb, err := s.CreateTask(t.Context(), pane, "owner", CreateTaskRequest{Title: "T", Brief: "Work", Coordinator: "worker"})
	if err != nil || slices.Contains(wb.AllowedActions, "set_priority") {
		t.Fatalf("workbench actions %v err %v", wb.AllowedActions, err)
	}
	if _, err := s.PerformTaskAction(t.Context(), pane, wb.ID, "owner", TaskActionRequest{Action: "set_priority", Priority: "low"}); err == nil {
		t.Fatal("a workbench task took a priority")
	}
}
