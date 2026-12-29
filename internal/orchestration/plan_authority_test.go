package orchestration

import (
	"slices"
	"strings"
	"testing"
)

func lastDecision(t *testing.T, v Task, kind string) Decision {
	t.Helper()
	for i := len(v.Decisions) - 1; i >= 0; i-- {
		if v.Decisions[i].Kind == kind {
			return v.Decisions[i]
		}
	}
	t.Fatalf("no decision %s in %+v", kind, v.Decisions)
	return Decision{}
}

func openPlanChanges(v Task) (n int) {
	for _, d := range v.Decisions {
		if d.Kind == planChangeKind && d.Status == "pending" {
			n++
		}
	}
	return n
}

// The lead may refine work that waits. It does not need the owner for that.
func TestLeadRefinesPendingWorkAlone(t *testing.T) {
	for name, edits := range map[string][]PlanEdit{
		"add beside":       {{Op: "add_parallel", NodeID: "b", Step: &ActivationStep{Title: "Tests"}}},
		"add before":       {{Op: "add_before", NodeID: "d", Step: &ActivationStep{Title: "Check"}}},
		"new dependencies": {{Op: "set_dependencies", NodeID: "b", DependsOn: []string{"a", "c"}}},
		"other agent":      {{Op: "reassign", NodeID: "b", ChoiceID: "codex"}},
		"clearer goal":     {{Op: "edit", NodeID: "d", Step: &ActivationStep{Goal: "Join b and c"}}},
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task := diamond(t)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: edits, Reason: "needed"})
			if err != nil {
				t.Fatal(err)
			}
			if got.PlanRevision != 2 || openPlanChanges(got) != 0 || planRevisionAttempt(got.Attempts, "att-c").State != "running" {
				t.Fatalf("plan %d, decisions %+v", got.PlanRevision, got.Decisions)
			}
			events, _, _, _ := s.ListEvents(t.Context(), scope, 0, 0)
			ev := events[len(events)-1]
			if ev.Type != "plan.revised" || ev.Actor != "lana" || ev.Data["reason"] != "needed" || ev.Data["plan_revision"] == nil || ev.Data["summary"] == "" {
				t.Fatalf("event = %+v", ev)
			}
			if n := findPlanNode(got.Plan.Nodes, "b"); n.Pinned {
				t.Fatal("only the owner pins an agent")
			}
		})
	}
}

func TestLeadAsksTheOwnerForMaterialChanges(t *testing.T) {
	for name, c := range map[string]struct {
		edits  []PlanEdit
		reason string
	}{
		"remove":           {[]PlanEdit{{Op: "remove", NodeID: "b"}}, `removes the step "b"`},
		"skip":             {[]PlanEdit{{Op: "skip", NodeID: "b"}}, `skips the step "b"`},
		"interrupt":        {[]PlanEdit{{Op: "edit", NodeID: "c", Step: &ActivationStep{Goal: "other"}}}, `stops the running step "c"`},
		"wider scope":      {[]PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{ScopePaths: []string{"api/", "infra/"}}}}, "may change infra"},
		"replace a pinned": {[]PlanEdit{{Op: "reassign", NodeID: "d", ChoiceID: "codex"}}, "the owner chose"},
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task := diamond(t)
			for i := range task.Plan.Nodes {
				if n := &task.Plan.Nodes[i]; n.Kind == "work" {
					n.ScopePaths, n.Pinned = []string{"api/"}, n.ID == "d"
				}
			}
			task.Revision++
			if _, err := s.store.SaveTask(t.Context(), task, 1, nil, nil); err != nil {
				t.Fatal(err)
			}
			req := TaskActionRequest{Action: "edit_plan", Edits: c.edits, Reason: "because"}
			prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "lana", req)
			if err != nil || len(prev.Impact.NeedsOwner) != 1 || !strings.Contains(prev.Impact.NeedsOwner[0], c.reason) {
				t.Fatalf("preview = %+v, %v", prev.Impact, err)
			}
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", req)
			if err != nil {
				t.Fatal(err)
			}
			d := lastDecision(t, got, planChangeKind)
			if got.PlanRevision != 1 || got.State != TaskRunning || d.NodeID != "" || d.Plan == nil || !strings.Contains(d.Reason, c.reason) || !strings.Contains(d.Reason, "because") {
				t.Fatalf("state %s, plan %d, decision %+v", got.State, got.PlanRevision, d)
			}
			if planRevisionAttempt(got.Attempts, "att-c").State != "running" {
				t.Fatal("the question stopped another branch")
			}
			if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "lana", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err == nil {
				t.Fatal("the lead approved its own proposal")
			}
			got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"})
			if err != nil {
				t.Fatal(err)
			}
			if got.PlanRevision != 2 || openPlanChanges(got) != 0 || got.State != TaskRunning {
				t.Fatalf("not applied: state %s, plan %d", got.State, got.PlanRevision)
			}
			if att := planRevisionAttempt(got.Attempts, "att-c"); (name == "interrupt") != (att.State == "canceled") {
				t.Fatalf("c = %s", att.State)
			}
		})
	}
	// The owner does the same at once.
	s, scope, task := diamond(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "remove", NodeID: "b"}}})
	if err != nil || got.PlanRevision != 2 || !slices.Equal(findPlanNode(got.Plan.Nodes, "d").DependsOn, []string{"a", "c"}) {
		t.Fatalf("d waits for %v, %v", findPlanNode(got.Plan.Nodes, "d").DependsOn, err)
	}
}

func TestOnlyTheNewestProposalStaysOpen(t *testing.T) {
	s, scope, task := diamond(t)
	propose := func(edit PlanEdit) Task {
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{edit}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := lastDecision(t, propose(PlanEdit{Op: "remove", NodeID: "b"}), planChangeKind)
	got := propose(PlanEdit{Op: "remove", NodeID: "d"})
	if openPlanChanges(got) != 1 {
		t.Fatalf("decisions = %+v", got.Decisions)
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: first.ID, Response: "approve"}); err == nil {
		t.Fatal("the replaced proposal could still be approved")
	}
	// Reject drops the proposal and changes nothing else.
	got, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: lastDecision(t, got, planChangeKind).ID, Response: "reject"})
	if err != nil || got.PlanRevision != 1 || len(got.Plan.Nodes) != 5 || got.State != TaskRunning {
		t.Fatalf("after reject: state %s, steps %v, %v", got.State, stepIDs(got), err)
	}
}

// The owner approves what they saw. When the plan moved on they are asked again.
func TestAProposalOnAnOlderPlanIsAskedAgain(t *testing.T) {
	s, scope, task := diamond(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "remove", NodeID: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	first := lastDecision(t, got, planChangeKind)
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "b", Step: &ActivationStep{ID: "docs", Title: "Docs"}}}}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: first.ID, Response: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	second := lastDecision(t, got, planChangeKind)
	if second.ID == first.ID || second.Status != "pending" || got.PlanRevision != 2 || findPlanNode(got.Plan.Nodes, "b").ID == "" {
		t.Fatalf("applied an old proposal: plan %d, %+v", got.PlanRevision, second)
	}
	got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: second.ID, Response: "approve"})
	if err != nil || findPlanNode(got.Plan.Nodes, "b").ID != "" || !slices.Equal(findPlanNode(got.Plan.Nodes, "docs").DependsOn, []string{"a"}) {
		t.Fatalf("steps %v, %v", stepIDs(got), err)
	}
}

// A whole plan from outside brings definitions only. States, results, reviews
// and required checks come from the record of the daemon.
func TestWholePlanKeepsTheRecordOfTheDaemon(t *testing.T) {
	s, scope, task := diamond(t)
	task.Plan.Nodes[1].Checks = []StageGate{{ID: "unit", Kind: "automated_check", Name: "Unit tests", Required: true, Command: "true"}}
	task.Plan.Nodes[0].CandidateRef = "abc"
	task.Revision++
	if _, err := s.store.SaveTask(t.Context(), task, 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	plan := cloneJSON(task.Plan)
	for i := range plan.Nodes {
		plan.Nodes[i].State, plan.Nodes[i].Checks, plan.Nodes[i].CandidateRef = NodePassed, nil, "forged"
	}
	plan.Nodes[3].Goal = "join both"
	plan.Nodes = append(plan.Nodes, PlanNode{ID: "extra", Title: "Extra", Goal: "x", Assignee: "worker", State: NodePassed, CandidateRef: "forged", DependsOn: []string{"a"}})
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", Plan: &plan})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]NodeState{"a": NodePassed, "b": NodePending, "c": NodeRunning, "d": NodePending, "review": NodePending, "extra": NodePending} {
		if n := findPlanNode(got.Plan.Nodes, id); n.State != want || n.CandidateRef == "forged" {
			t.Errorf("%s = %s %q", id, n.State, n.CandidateRef)
		}
	}
	if b := findPlanNode(got.Plan.Nodes, "b"); len(b.Checks) != 1 {
		t.Fatalf("the required check is gone: %+v", b.Checks)
	}
	if findPlanNode(got.Plan.Nodes, "d").Goal != "join both" || planRevisionAttempt(got.Attempts, "att-c").State != "running" {
		t.Fatal("the change is not applied, or c stopped")
	}
}

func TestOwnerReassignsAndPins(t *testing.T) {
	s, scope, task := diamond(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "reassign", NodeID: "b", ChoiceID: "codex"}}})
	if n := findPlanNode(got.Plan.Nodes, "b"); err != nil || !n.Pinned || n.ChoiceID != "codex" || n.State != NodePending {
		t.Fatalf("b = %+v, %v", n, err)
	}
	for _, a := range []string{"edit_plan", "set_strategy", "restore_plan"} {
		if !slices.Contains(got.AllowedActions, a) {
			t.Errorf("%s is not offered: %v", a, got.AllowedActions)
		}
	}
	list, _, _ := s.ListTasks(t.Context(), scope, ListTasksFilter{})
	if one, _ := s.GetTask(t.Context(), scope, task.ID); len(list) != 1 || list[0].PlanHistory != nil || len(one.PlanHistory) != 1 {
		t.Fatal("the list carries the plan history, or the task does not")
	}
}
