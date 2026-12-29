package orchestration

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// assignRun is a project whose board has Design, Code and Review. Its agents
// are the lead and what the test adds.
func assignRun(t *testing.T, stages []Stage, agents ...string) (*Service, Scope, *fakeAdapter) {
	t.Helper()
	reg := NewAdapterRegistry()
	run := func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		if r.Role == RoleReviewer {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "good") + "\nVERDICT: APPROVED"}, nil
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	}
	lead := newFakeAdapter("lead", fullCaps(false), run)
	reg.Register(lead)
	for _, a := range agents {
		reg.Register(newFakeAdapter(a, fullCaps(false), run))
	}
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	if stages == nil {
		stages = []Stage{
			{ID: "todo", Name: "Todo", Kind: StageTodo},
			{ID: "design", Name: "Design", Kind: "custom", Order: 1},
			{ID: "code", Name: "Code", Kind: StageInProgress, Order: 2, RolePolicies: workersOf("code", "coder")},
			{ID: "review", Name: "Review", Kind: StageReview, Order: 3},
			{ID: "need_you", Name: "Need You", Kind: StageNeedYou, Order: 4},
			{ID: "done", Name: "Done", Kind: StageDone, Order: 5},
		}
	}
	board, err := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	board.Stages = stages
	if err := s.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: scope.ProjectID, Version: board.Version, Stages: stages}, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	return s, scope, lead
}

func pendingOf(task Task, kind string) *Decision {
	for i := range task.Decisions {
		if d := &task.Decisions[i]; d.Kind == kind && d.Status == "pending" {
			return d
		}
	}
	return nil
}

// answerStages gives every stage without an agent to one agent.
func answerStages(t *testing.T, s *Service, scope Scope, id, agent string) {
	t.Helper()
	task := waitForTaskState(t, s, scope, id, func(v Task) bool { return pendingOf(v, stageAssignment) != nil })
	d := pendingOf(task, stageAssignment)
	var list []StageAssignment
	for _, m := range d.Missing {
		list = append(list, StageAssignment{StageID: m.StageID, Role: m.Role, ChoiceID: agent})
	}
	if _, err := s.ResolveDecision(t.Context(), scope, id, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "assign", Assignments: list}); err != nil {
		t.Fatal(err)
	}
}

func assignTask(t *testing.T, s *Service, scope Scope) Task {
	t.Helper()
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Page", Brief: "Build a page", Coordinator: "lead", Autonomy: AutonomyAuto})
	if err != nil {
		t.Fatal(err)
	}
	return waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
}

// Design and Review have no agent. One question asks for both, nothing starts
// before the answer, and the lead does nothing by itself.
func TestEmptyDesignAndReviewStagesAskOnce(t *testing.T) {
	s, scope, lead := assignRun(t, nil, "coder", "designer")
	task := assignTask(t, s, scope)
	d := pendingOf(task, stageAssignment)
	if d == nil || len(task.Decisions) != 1 || len(d.Missing) != 2 || len(task.Attempts) != 0 || task.StageID != "need_you" {
		t.Fatalf("state %s attempts %d decisions %+v", task.State, len(task.Attempts), task.Decisions)
	}
	if d.Missing[0].StageName != "Design" || d.Missing[0].Role != RoleWorker || d.Missing[1].StageName != "Review" || d.Missing[1].Role != RoleReviewer || !slices.Equal(d.Choices, []string{"assign", "cancel"}) {
		t.Fatalf("missing %+v choices %v", d.Missing, d.Choices)
	}
	if len(lead.calls) != 0 {
		t.Fatal("the lead started without an answer")
	}
	answer := func(actor string, list ...StageAssignment) error {
		_, err := s.ResolveDecision(t.Context(), scope, task.ID, actor, ResolveDecisionRequest{DecisionID: d.ID, Response: "assign", Assignments: list})
		return err
	}
	design := StageAssignment{StageID: "design", Role: RoleWorker, ChoiceID: "designer"}
	review := StageAssignment{StageID: "review", Role: RoleReviewer, ChoiceID: "lead", Persist: true}
	for name, list := range map[string][]StageAssignment{
		"none":          nil,
		"one is absent": {design},
		"unknown agent": {design, {StageID: "review", Role: RoleReviewer, ChoiceID: "nobody"}},
		"unknown stage": {design, review, {StageID: "code", Role: RoleWorker, ChoiceID: "lead"}},
		"twice":         {design, design, review},
	} {
		if err := answer("owner", list...); err == nil {
			t.Fatalf("%s: the answer was taken", name)
		}
	}
	if err := answer("coder", design, review); err == nil {
		t.Fatal("an agent answered for the owner")
	}
	if err := answer("owner", design, review); err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	if task.State != TaskDone {
		t.Fatalf("state %s: %s", task.State, task.Reason)
	}
	by := map[string]string{}
	for _, a := range task.Attempts {
		by[task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, a.NodeID)].StageID] = a.ProfileID
		if a.AssignmentReason == "" {
			t.Fatalf("attempt %s has no reason", a.NodeID)
		}
	}
	if by["design"] != "designer" || by["code"] != "coder" || by["review"] != "lead" {
		t.Fatalf("agents %v", by)
	}

	// Review was kept for later tasks, Design only for this one.
	next := assignTask(t, s, scope)
	d = pendingOf(next, stageAssignment)
	if d == nil || len(d.Missing) != 1 || d.Missing[0].StageID != "design" {
		t.Fatalf("the second task asks %+v", next.Decisions)
	}
	board, _ := s.store.GetBoard(t.Context(), scope.ProjectID, next.BoardID)
	for _, st := range board.Stages {
		if rp := st.RolePolicies[RoleWorker]; st.ID == "design" && rp != nil {
			t.Fatalf("the default of Design changed: %+v", rp)
		}
	}
}

// The lead may do the work when the owner says so. It gets a session of its own.
func TestLeadAsWorkerHasItsOwnSession(t *testing.T) {
	s, scope, lead := assignRun(t, nil, "coder")
	task := assignTask(t, s, scope)
	answerStages(t, s, scope, task.ID, "lead")
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	sessions := map[string]bool{}
	for _, a := range task.Attempts {
		sessions[a.ExternalSessionID] = true
	}
	if task.State != TaskDone || len(sessions) != len(task.Attempts) || len(lead.calls) != 2 {
		t.Fatalf("state %s sessions %d attempts %d", task.State, len(sessions), len(task.Attempts))
	}
}

// A project that names its reviewer and has one member keeps working as before.
func TestNamedReviewerAndOnlyMemberNeedNoQuestion(t *testing.T) {
	s, scope, _ := assignRun(t, nil, "coder", "checker")
	s.SetProjectResolver(projectFunc(func(id string) ProjectInfo { return ProjectInfo{ID: id, Lead: "lead", Members: []string{"coder"}} }))
	reviewer := "checker"
	if _, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Reviewer: &reviewer}); err != nil {
		t.Fatal(err)
	}
	task := assignTask(t, s, scope)
	if task.State != TaskDone || len(task.Decisions) != 0 {
		t.Fatalf("state %s decisions %+v", task.State, task.Decisions)
	}
	for _, a := range task.Attempts {
		if a.ProfileID == "lead" {
			t.Fatalf("the lead did %s", a.NodeID)
		}
	}
}

// Stages that this task does not use, checks and steps with an agent of their
// own are not asked for.
func TestUnusedStagesAndNamedAgentsAreNotAsked(t *testing.T) {
	s, scope, _ := assignRun(t, nil, "coder")
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		Title: "Small", Brief: "Small", Coordinator: "lead", Autonomy: AutonomyAuto,
		Plan: &Plan{Nodes: []PlanNode{
			{ID: "a", Title: "a", Kind: "work", StageID: "code", Assignee: "coder", ProfileID: "coder"},
			{ID: "b", Title: "b", Kind: "work", StageID: "design", Assignee: "coder", ProfileID: "coder", DependsOn: []string{"a"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	if pendingOf(task, stageAssignment) != nil {
		t.Fatalf("asked: %+v", task.Decisions)
	}
}

func TestStageNeedsAreChecked(t *testing.T) {
	st := Stage{ID: "code", Name: "Code", Skills: []string{"go"}, Tools: []string{"edit_file"}}
	item := ChoiceCatalogItem{ID: "x", ProfileID: "x", Name: "X", Available: true, Capabilities: fullCaps(false)}
	if why := item.unfitFor(st, RoleWorker); why != "" {
		t.Fatalf("an agent without a list has no known limit: %s", why)
	}
	item.Skills = []string{"design"}
	if why := item.unfitFor(st, RoleWorker); !strings.Contains(why, `"go"`) {
		t.Fatalf("reason %q", why)
	}
	item.Skills, item.Tools = []string{"go"}, []string{"read_file"}
	if why := item.unfitFor(st, RoleWorker); !strings.Contains(why, `"edit_file"`) {
		t.Fatalf("reason %q", why)
	}
	item.Capabilities.Roles = []string{RoleReviewer}
	if why := item.unfitFor(st, RoleWorker); why == "" {
		t.Fatal("a reviewer took work")
	}

	// The stage passes over the agent that lacks the skill and says why.
	good := ChoiceCatalogItem{ID: "good", ProfileID: "good", Name: "Good", Available: true, Capabilities: fullCaps(false), Skills: []string{"go"}}
	bad := ChoiceCatalogItem{ID: "bad", ProfileID: "bad", Name: "Bad", Available: true, Capabilities: fullCaps(false), Skills: []string{"art"}}
	catalog := fitCatalog([]ChoiceCatalogItem{bad, good}, st, RoleWorker)
	rp := &RolePolicy{Mode: StagePolicyLeadChooses, Choices: []StageChoice{{ID: "bad", ProfileID: "bad"}, {ID: "good", ProfileID: "good"}}}
	r, others, err := ResolveStageAssignment(rp, catalog, "here", "", "", "", "", "")
	r.explainFallback(&Task{Scope: Scope{Kind: ScopeProject}}, others)
	if err != nil || r.ProfileID != "good" || !strings.Contains(r.Reason, "Bad does not have the skill") {
		t.Fatalf("got %+v err %v", r, err)
	}
	// A pin is not replaced.
	r, _, err = ResolveStageAssignment(rp, catalog, "here", "", "bad", "", "", "")
	if err != nil || r.ProfileID != "bad" || r.Available {
		t.Fatalf("the pin became %+v err %v", r, err)
	}
}

// The agent of the stage is away at the start of the step. An unpinned step
// goes to the next one, a pinned step waits for the owner.
func TestPinWaitsWhereAutoFallsBack(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		stages := []Stage{
			{ID: "todo", Name: "Todo", Kind: StageTodo},
			{ID: "code", Name: "Code", Kind: StageInProgress, Order: 1},
			{ID: "need_you", Name: "Need You", Kind: StageNeedYou, Order: 2},
			{ID: "done", Name: "Done", Kind: StageDone, Order: 3},
		}
		stages[1].RolePolicies = workersOf("code", "first")
		stages[1].RolePolicies[RoleWorker].Choices = append(stages[1].RolePolicies[RoleWorker].Choices, StageChoice{ID: "second", ProfileID: "second"})
		s, scope, _ := assignRun(t, stages, "first", "second")
		ad, _ := s.adapters.Get("first")
		first := ad.(*fakeAdapter)
		first.avail, first.availMsg = false, "first is signed out"
		n := PlanNode{ID: "a", Title: "a", Kind: "work", StageID: "code", Assignee: "first", ProfileID: "first", ChoiceID: "first", Pinned: pinned, State: NodePending, DependsOn: []string{}}
		saveReviewB(t, s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued, StageID: "code", Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lead", Plan: Plan{Revision: 1, Nodes: []PlanNode{n}}})
		s.DispatchReadyNodes(t.Context(), scope, "task")
		task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
		if pinned {
			if len(task.Attempts) != 0 || pendingOf(task, "tool_unavailable") == nil {
				t.Fatalf("the pin was replaced: %+v", task.Attempts)
			}
			continue
		}
		if len(task.Attempts) != 1 || task.Attempts[0].ProfileID != "second" || !strings.Contains(task.Attempts[0].AssignmentReason, "first is signed out") {
			t.Fatalf("attempts %+v", task.Attempts)
		}
	}
}

type projectFunc func(id string) ProjectInfo

func (f projectFunc) GetProject(_ context.Context, id string) (ProjectInfo, error) { return f(id), nil }

// A later step without an agent asks again, only for what is new. A step that
// the owner gives to the lead does not ask.
func TestAddedStepsAskForTheirAgent(t *testing.T) {
	s, scope, _ := assignRun(t, []Stage{
		{ID: "todo", Name: "Todo", Kind: StageTodo},
		{ID: "code", Name: "Code", Kind: StageInProgress, Order: 1},
		{ID: "need_you", Name: "Need You", Kind: StageNeedYou, Order: 2},
		{ID: "done", Name: "Done", Kind: StageDone, Order: 3},
	}, "coder", "other")
	hold := make(chan struct{})
	ad, _ := s.adapters.Get("coder")
	ad.(*fakeAdapter).runFn = func(ctx context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		select {
		case <-hold:
		case <-ctx.Done():
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, ctx.Err()
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "T", Brief: "Work", Coordinator: "lead", Autonomy: AutonomyFullAuto,
		Plan: &Plan{Nodes: []PlanNode{{ID: "a", Title: "a", Kind: "work", StageID: "code", Assignee: "coder", ProfileID: "coder"}}}})
	if err != nil {
		t.Fatal(err)
	}
	revise := func(steps ...ActivationStep) Task {
		t.Helper()
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", Steps: steps})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := revise(ActivationStep{ID: "b", Title: "b", Goal: "More work"})
	d := pendingOf(got, stageAssignment)
	if d == nil || len(d.Missing) != 1 || !slices.Equal(d.Missing[0].NodeIDs, []string{"b"}) {
		t.Fatalf("state %s decisions %+v", got.State, got.Decisions)
	}
	answerStages(t, s, scope, task.ID, "other")
	// The answer holds for this stage in this task, so a third step does not ask.
	revise(ActivationStep{ID: "c", Title: "c", Goal: "Even more"}, ActivationStep{ID: "d", Title: "d", Goal: "The lead does it", Profile: "lead"})
	close(hold)
	got = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	by := map[string]string{}
	for _, a := range got.Attempts {
		by[a.NodeID] = a.ProfileID
	}
	if got.State != TaskDone || by["b"] != "other" || by["c"] != "other" || by["d"] != "lead" {
		t.Fatalf("state %s agents %v decisions %+v", got.State, by, got.Decisions)
	}
}

func TestProofComesFromTheWorker(t *testing.T) {
	task := Task{Coordinator: "lead", Plan: Plan{Nodes: []PlanNode{workStep("a"), {ID: "p", Kind: "evidence", Assignee: "lead", State: NodePending}}}}
	task.proofByWorker(&task.Plan.Nodes[1], []ChoiceCatalogItem{{ID: "worker", ProfileID: "worker", Name: "worker"}})
	if n := task.Plan.Nodes[1]; n.ProfileID != "worker" || n.AssignmentReason == "" {
		t.Fatalf("node %+v", n)
	}
}

// The only account of an agent costs money. Lana does not take it for granted,
// and the owner must know it when the agent is chosen.
func TestPaidAgentNeedsTheOwnersWord(t *testing.T) {
	accounts := accountsOf("other", CatalogAccount{Ref: "k", Label: "api key", Paid: true})
	s, scope := quotaRun(t, accounts, nil, func(ExecutionRequest) ExecutionStatus { return ExecutionStatus{State: "completed", Summary: "done"} })
	startOne(t, s, scope, PlanNode{})
	task, _ := s.GetTask(t.Context(), scope, "task")
	d := pendingOf(task, stageAssignment)
	if d == nil {
		t.Fatalf("state %s decisions %+v", task.State, task.Decisions)
	}
	answer := func(paid bool) error {
		_, err := s.ResolveDecision(t.Context(), scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "assign",
			Assignments: []StageAssignment{{StageID: StageInProgress, Role: RoleWorker, ChoiceID: "other", Persist: true, Paid: paid}}})
		return err
	}
	if err := answer(false); err == nil || !strings.Contains(err.Error(), "api key") {
		t.Fatalf("answer without the word: %v", err)
	}
	if err := answer(true); err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, "task", func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput && len(v.Attempts) > 0 })
	if a := task.Attempts[0]; task.State != TaskDone || a.AccountLabel != "api key" || !a.Paid {
		t.Fatalf("state %s attempt %+v", task.State, a)
	}
	board, _ := s.EnsureDefaultBoard(t.Context(), scope.ProjectID)
	_, rp := stagePolicy(board.Stages, StageInProgress, RoleWorker)
	if rp == nil || rp.Choices[0].Account == nil || rp.Choices[0].Account.Ref != "k" {
		t.Fatalf("policy %+v", rp)
	}
}

// draftRun has a lead that drafts the given steps.
func draftRun(t *testing.T, stages []Stage, members []string, steps ...any) (*Service, Scope) {
	t.Helper()
	s, scope, _ := assignRun(t, stages, members...)
	s.adapters.Register(newFakeAdapter("lead", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		if isPlanStep(r.NodeID) {
			return ExecutionStatus{State: "completed", Summary: draftText(t, map[string]any{"steps": steps})}, nil
		}
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "good") + "\nVERDICT: APPROVED"}, nil
	}))
	s.SetProjectResolver(projectFunc(func(id string) ProjectInfo { return ProjectInfo{ID: id, Lead: "lead", Members: members} }))
	return s, scope
}

func draftedTask(t *testing.T, s *Service, scope Scope) Task {
	t.Helper()
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Page", Brief: "Build a page", Coordinator: "lead", DraftPlan: true, Autonomy: AutonomyAuto})
	if err != nil {
		t.Fatal(err)
	}
	return waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
}

func oneWorkStage(agents ...string) []Stage {
	code := Stage{ID: "code", Name: "Code", Kind: StageInProgress, Order: 1}
	if len(agents) > 0 {
		code.RolePolicies = workersOf("code", agents[0])
	}
	return []Stage{
		{ID: "todo", Name: "Todo", Kind: StageTodo}, code, {ID: "review", Name: "Review", Kind: StageReview, Order: 2},
		{ID: "need_you", Name: "Need You", Kind: StageNeedYou, Order: 3}, {ID: "done", Name: "Done", Kind: StageDone, Order: 4},
	}
}

// The settings name the lead as reviewer when nobody chose one. A drafted plan
// must not take that for a choice.
func TestDraftedPlanAsksForTheReviewer(t *testing.T) {
	page := draftStep("page", map[string]any{"profile": "coder"})
	for _, c := range []struct {
		name    string
		members []string
		named   string
		by      string // empty: the owner is asked
	}{
		{"nobody", []string{"coder"}, "", ""},
		{"one other member", []string{"coder", "checker"}, "", "checker"},
		{"named in the settings", []string{"coder", "checker", "third"}, "checker", "checker"},
		{"the lead, by the owner", []string{"coder"}, "lead", "lead"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, scope := draftRun(t, oneWorkStage(), c.members, page)
			if c.named != "" {
				if _, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Reviewer: &c.named}); err != nil {
					t.Fatal(err)
				}
			}
			task := draftedTask(t, s, scope)
			if asked := pendingOf(task, stageAssignment); (asked != nil) != (c.by == "") || c.by != "" && task.State != TaskDone {
				t.Fatalf("%s %q asked %+v", task.State, task.Reason, asked)
			}
			for _, a := range task.Attempts {
				if a.NodeID == "review" && a.ProfileID != c.by {
					t.Fatalf("%s reviewed", a.ProfileID)
				}
			}
		})
	}
}

// The lead plans on a board with several work stages. The owner's agents of a
// stage count, an empty stage is asked for, and an unused one is not.
func TestLeadPlansOnTheStagesOfTheBoard(t *testing.T) {
	stages := oneWorkStage("coder")
	stages = append(stages, Stage{ID: "design", Name: "Design", Kind: "custom", Order: 0, Gates: []StageGate{{ID: "ok", Kind: "human_approval", Name: "Design approved", Required: true}}}, Stage{ID: "film", Name: "Film", Kind: "custom", Order: 1})
	s, scope := draftRun(t, stages, []string{"coder", "designer", "checker"},
		draftStep("sketch", map[string]any{"profile": "coder", "stage": "design"}),
		draftStep("look", map[string]any{"profile": "coder", "stage": "design", "depends_on": []string{"sketch"}, "approval": "Is it good?"}),
		draftStep("build", map[string]any{"profile": "designer", "stage": "Code", "depends_on": []string{"look"}}),
		draftStep("more", map[string]any{"profile": "coder", "stage": "code", "depends_on": []string{"look"}}))
	task := draftedTask(t, s, scope)
	d := pendingOf(task, stageAssignment)
	if d == nil || len(d.Missing) != 2 || d.Missing[0].StageID != "design" || d.Missing[1].StageID != "review" {
		t.Fatalf("%s %q asks %+v", task.State, task.Reason, d)
	}
	if plan := attemptsOf(task, planNodeID); len(plan) != 1 || len(task.Attempts) != 1 {
		t.Fatalf("attempts %+v", task.Attempts)
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "assign", Assignments: []StageAssignment{
		{StageID: "design", Role: RoleWorker, ChoiceID: "designer"}, {StageID: "review", Role: RoleReviewer, ChoiceID: "checker"},
	}}); err != nil {
		t.Fatal(err)
	}
	// The approval of the stage is asked once, after its last step, and holds the code.
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	if d = pendingOf(task, "gate_approval"); d == nil || d.NodeID != "look" || d.GateID != "ok" || len(attemptsOf(task, "build")) != 0 {
		t.Fatalf("%s %q asks %+v, build ran %d times", task.State, task.Reason, d, len(attemptsOf(task, "build")))
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || v.State == TaskNeedsInput })
	if task.State != TaskDone {
		t.Fatalf("%s %q %+v", task.State, task.Reason, task.Decisions)
	}
	who := map[string]string{}
	for _, a := range task.Attempts {
		who[a.NodeID] = a.ProfileID
	}
	if who["sketch"] != "designer" || who["look"] != "designer" || who["build"] != "coder" || who["more"] != "coder" || who["review"] != "checker" {
		t.Fatalf("%v", who)
	}
}

// A draft cannot leave out a stage with a required check, and the lead never
// becomes a worker by naming itself.
func TestDraftRespectsNeededStagesAndTheLead(t *testing.T) {
	stages := append(oneWorkStage("coder"), Stage{ID: "design", Name: "Design", Kind: "custom", Order: 1, Gates: []StageGate{{ID: "ok", Kind: "human_approval", Name: "Design approved", Required: true}}})
	var task Task
	d := planDraft{Steps: []ActivationStep{{ID: "a", Goal: "a", Profile: "coder", Stage: "code"}}}
	if err := task.placeSteps(&d, stages, true); err == nil || !strings.Contains(err.Error(), "design is needed") {
		t.Fatalf("a needed stage was left out: %v", err)
	}
	d.Steps = append(d.Steps, ActivationStep{ID: "b", Goal: "b", Profile: "coder", Stage: "design"})
	for i := range stages {
		stages[i].Order = map[string]int{"design": 1, "code": 2, "review": 3, "need_you": 4, "done": 5}[stages[i].ID]
	}
	if err := task.placeSteps(&d, stages, true); err != nil || !slices.Equal(d.Steps[0].DependsOn, []string{"b"}) || len(d.Steps[1].DependsOn) != 0 {
		t.Fatalf("the code does not wait for the design: %v %+v", err, d.Steps)
	}
	d.Steps = d.Steps[:1]
	d.Steps[0].DependsOn = nil
	task.Plan.Nodes = []PlanNode{{ID: "design", StageID: "design", State: NodeSkipped}}
	if err := task.placeSteps(&d, stages, true); err != nil || d.Steps[0].Profile != "coder" {
		t.Fatalf("%v %+v", err, d.Steps)
	}
	s, scope := draftRun(t, oneWorkStage(), []string{"coder", "checker"}, draftStep("page", map[string]any{"profile": "lead"}))
	if task = draftedTask(t, s, scope); pendingOf(task, stageAssignment) == nil {
		t.Fatalf("%s %q: the lead took the work", task.State, task.Reason)
	}
}

// A lead that names a worker which costs money for each call does not lose its
// plan. The owner is asked who does the stage, and that answer also holds for
// the steps that come later.
func TestDraftWithAPaidWorkerAsksTheOwner(t *testing.T) {
	stages := oneWorkStage("coder")
	for i := range stages {
		stages[i].RolePolicies = nil
	}
	s, scope := draftRun(t, stages, []string{"dsh", "checker", "helper"},
		draftStep("write", map[string]any{"profile": "dsh"}),
		draftStep("publish", map[string]any{"profile": "dsh", "depends_on": []string{"write"}, "external": true}))
	task := draftedTask(t, s, scope)
	d := pendingOf(task, stageAssignment)
	if d == nil || findNodeIndex(task.Plan.Nodes, "write") < 0 || !findPlanNode(task.Plan.Nodes, "publish").SideEffectRisk || len(attemptsOf(task, "write")) != 0 {
		t.Fatalf("%s %q asks %+v, plan %+v", task.State, task.Reason, d, task.Plan.Nodes)
	}
	var answers []StageAssignment
	for _, m := range d.Missing {
		answers = append(answers, StageAssignment{StageID: m.StageID, Role: m.Role, ChoiceID: map[string]string{RoleWorker: "dsh", RoleReviewer: "checker"}[m.Role]})
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "assign", Assignments: answers}); err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
	if a := attemptsOf(task, "write"); len(a) != 1 || a[0].ProfileID != "dsh" {
		t.Fatalf("write ran %+v", a)
	}
	next, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "write", Step: &ActivationStep{ID: "more", Title: "More", Goal: "more"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := findPlanNode(next.Plan.Nodes, "more").ProfileID; got != "dsh" {
		t.Fatalf("the later step has the agent %q", got)
	}
}

// The owner agreed to pay for one step. A step that an agent adds beside it does
// not take that over.
func TestNewStepInheritsNoPaidAgent(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	g.adapters.Register(g.adapter("dsh", func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) }))
	g.ownerChose(t, "worker")
	g.disableAutoExec = true
	n := workStep("a")
	n.Assignee, n.ProfileID, n.Pinned = "dsh", "dsh", true
	g.start(t, []PlanNode{n})
	add := func(id string) TaskActionRequest {
		return TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "a", Step: &ActivationStep{ID: id, Title: id, Goal: id}}}}
	}
	g.as(t, "lana", add("b"))
	g.disableAutoExec = false
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	v := g.wait(t, over)
	if a, b := attemptsOf(v, "a"), attemptsOf(v, "b"); len(a) != 1 || a[0].ProfileID != "dsh" || len(b) != 1 || b[0].ProfileID != "worker" {
		t.Fatalf("a ran %+v, b ran %+v", a, b)
	}
}
