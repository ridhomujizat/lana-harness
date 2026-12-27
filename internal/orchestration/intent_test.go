package orchestration

import "testing"

func TestTaskCommandAndStartPhrases(t *testing.T) {
	const goal = "Build the login page"
	for _, tc := range []struct {
		message, goal string
		active        bool
		want          string
		clarify       bool
	}{
		{message: "/lana-task", goal: goal, want: "start"},
		{message: "/lana-task bikin halaman \"login\"", goal: goal, want: "start"},
		{message: "/Lana-Task\nwhat is a lana task? explain it on a page", goal: goal, want: "start"},
		{message: "/lana-task ini", goal: "ini", want: "none", clarify: true},
		{message: "/lana-task batalkan", goal: goal, active: true, want: "cancel"},
		{message: "/lana-task cancel button in the form", goal: goal, active: true, want: "start"},
		{message: "/lana-tasks", goal: goal, want: "none"},
		{message: "see /lana-task", goal: goal, want: "none"},
		{message: "mulai task lana", goal: goal, want: "start"},
		{message: "oke, pakai Lana task ya", goal: goal, want: "start"},
		{message: "jangan mulai task lana", goal: goal, want: "none"},
		{message: "jangan dulu buat task lana", goal: goal, want: "none"},
		{message: "gimana cara mulai task lana", goal: goal, want: "none"},
		{message: "mulai task", goal: goal, want: "none"},
	} {
		got := ClassifyActivationIntent(tc.message, tc.goal, tc.active)
		if got.Action != tc.want || got.Activate != (tc.want != "none") || (got.ClarificationNeeded != "") != tc.clarify {
			t.Errorf("%q: got %+v, want %s", tc.message, got, tc.want)
		}
	}
}

// A step with its own model must not land in the owner's pane, which keeps the
// model it was started with.
func TestStepWithModelIsNotAdoptedByThePane(t *testing.T) {
	stages := []Stage{{ID: StageInProgress, Kind: StageInProgress}}
	s := &Service{}
	node := func(st ActivationStep) PlanNode {
		t.Helper()
		n, err := s.planNodeFromActivationStep(nil, nil, ScopeSettings{}, stages, "claude-code", "", st, 0, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := node(ActivationStep{Title: "Work", Agent: "claude-code"}); !n.AdoptedCallerSession {
		t.Fatal("a plain step should stay in the pane")
	}
	n := node(ActivationStep{Title: "Work", Agent: "claude-code", Model: "claude-sonnet-5-6", Effort: "high"})
	if n.AdoptedCallerSession || n.ModelID != "claude-sonnet-5-6" || n.Effort != "high" {
		t.Fatalf("step = %+v", n)
	}
}
