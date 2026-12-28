package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const goodDraft = "I looked around.\n```lana-plan\n" + `{"title":"Split the bill","summary":"Maths and page in parallel",
"done_when":[{"text":"Totals match","check":{"kind":"command","command":"test -f math.txt"}},{"text":"Easy to use","check":{"kind":"review"}}],
"steps":[{"id":"math","title":"Maths","goal":"Write the maths","profile":"worker","scope_paths":["math.txt"]},
{"id":"page","title":"Page","goal":"Write the page","profile":"worker","scope_paths":["page.txt"]}],"proof":{"shot":"page"}}` + "\n```"

func draftTask(t *testing.T, answer string, req CreateTaskRequest) (*Service, Scope, Task, func() []ExecutionRequest) {
	t.Helper()
	var asked []ExecutionRequest
	lead := newFakeAdapter("lead", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		if r.NodeID == planNodeID {
			asked = append(asked, r)
			answers := strings.Split(answer, "|||") // One for each try.
			return ExecutionStatus{State: "completed", Summary: answers[min(len(asked), len(answers))-1]}, nil
		}
		if r.Role == RoleWorker {
			if err := os.WriteFile(filepath.Join(r.WorktreePath, "one.txt"), []byte("x"), 0o600); err != nil {
				return ExecutionStatus{}, err
			}
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	worker := newFakeAdapter("worker", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		err := os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte("x"), 0o600)
		return ExecutionStatus{State: "completed", Summary: "done"}, err
	})
	reg := NewAdapterRegistry()
	reg.Register(lead)
	reg.Register(worker)
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	reviewer := "lead"
	if _, err := s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Reviewer: &reviewer}); err != nil {
		t.Fatal(err)
	}
	req.Brief, req.Title = "Make a page that splits a bill between friends", "Make a page that splits…"
	req.Workspace, req.Coordinator, req.DraftPlan = initTempGitRepo(t), "lead", true
	if req.Autonomy == "" {
		req.Autonomy = AutonomyAuto
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	return s, scope, task, func() []ExecutionRequest { return asked }
}

func stepIDs(v Task) (ids []string) {
	for _, n := range v.Plan.Nodes {
		ids = append(ids, n.ID)
	}
	return ids
}

func TestLeadDraftsThePlan(t *testing.T) {
	s, scope, task, asked := draftTask(t, goodDraft, CreateTaskRequest{EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Description: "The page"}}})
	if task.Plan.Nodes[0].Kind != planNodeKind {
		t.Fatalf("first step = %+v", task.Plan.Nodes[0])
	}
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
		return findPlanNode(v.Plan.Nodes, "math").State == NodePassed && findPlanNode(v.Plan.Nodes, "page").State == NodePassed
	})
	if ids := stepIDs(got); !slices.Equal(ids, []string{"plan", "math", "page", "review"}) {
		t.Fatalf("steps = %v", ids)
	}
	if n := findPlanNode(got.Plan.Nodes, "math"); n.ProfileID != "worker" && n.Assignee != "worker" {
		t.Fatalf("math goes to %+v", n)
	}
	if got.Title != "Split the bill" || len(got.DoneWhen) != 2 || got.DoneWhen[0].Source != "agent" || got.DoneWhen[0].Text != "Totals match" {
		t.Fatalf("title %q, done when %+v", got.Title, got.DoneWhen)
	}
	if got.EvidenceRequests[0].NodeID != "page" {
		t.Fatalf("proof = %+v", got.EvidenceRequests)
	}
	r := asked()[0]
	if r.Role == RoleWorker || !strings.Contains(r.Instructions, "- worker: ") {
		t.Fatalf("planning request = role %s, %s", r.Role, r.Instructions)
	}
}

func TestUnusableDraftKeepsTheDefaultPlan(t *testing.T) {
	for name, answer := range map[string]string{
		"no block":       "Sorry, no plan.",
		"bad JSON":       "```lana-plan\n{\n```",
		"unknown worker": strings.ReplaceAll(goodDraft, `"profile":"worker"`, `"profile":"nobody"`),
		"cycle":          strings.Replace(goodDraft, `"goal":"Write the maths"`, `"goal":"Write the maths","depends_on":["math"]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task, _ := draftTask(t, answer, CreateTaskRequest{})
			answerStages(t, s, scope, task.ID, "worker") // No draft named an agent.
			got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
				return findPlanNode(v.Plan.Nodes, StageInProgress).State == NodePassed
			})
			plan := findPlanNode(got.Plan.Nodes, planNodeID)
			if plan.State != NodePassed || !strings.Contains(plan.Reason, "Continues as one step") || len(got.DoneWhen) != 1 {
				t.Fatalf("plan step = %+v, done when %+v", plan, got.DoneWhen)
			}
		})
	}
}

func TestLeadRepairsAnUnusableDraft(t *testing.T) {
	bad := strings.Replace(goodDraft, "Write the maths", `Show "Paid" for zero`, 1)
	s, scope, task, asked := draftTask(t, bad+"|||"+goodDraft, CreateTaskRequest{})
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return findPlanNode(v.Plan.Nodes, "page").State == NodePassed })
	if ids := stepIDs(got); !slices.Equal(ids, []string{"plan", "math", "page", "review"}) {
		t.Fatalf("steps = %v", ids)
	}
	if n := len(asked()); n != 2 || !strings.Contains(formatScopedPrompt(asked()[1]), "Your plan could not be used") {
		t.Fatalf("asked %d times, last: %s", n, formatScopedPrompt(asked()[n-1]))
	}
	if plan := findPlanNode(got.Plan.Nodes, planNodeID); plan.Reason != "" || plan.RetryNote != "" {
		t.Fatalf("plan step = %+v", plan)
	}
}

func TestDraftKeepsTheOwnersListAndWaitsForApproval(t *testing.T) {
	s, scope, task, asked := draftTask(t, goodDraft, CreateTaskRequest{
		Autonomy: AutonomyAskFirst,
		DoneWhen: []DoneWhenItem{{Text: "My own rule", Check: DoneWhenCheck{Kind: "review"}}},
	})
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return hasPendingDecision(v.Decisions, "plan_approval") })
	if len(got.DoneWhen) != 1 || got.DoneWhen[0].Text != "My own rule" || !strings.Contains(asked()[0].Instructions, "- My own rule") {
		t.Fatalf("done when = %+v", got.DoneWhen)
	}
	time.Sleep(100 * time.Millisecond)
	if v, _ := s.GetTask(t.Context(), scope, task.ID); len(v.Attempts) != 1 || !slices.Contains(stepIDs(v), "math") {
		t.Fatalf("work started before approval: %d attempts, steps %v", len(v.Attempts), stepIDs(v))
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: got.Decisions[0].ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return findPlanNode(v.Plan.Nodes, "page").State == NodePassed })
}

func TestOwnerSendsThePlanBack(t *testing.T) {
	better := strings.ReplaceAll(goodDraft, `"id":"page"`, `"id":"icon"`)
	better = strings.ReplaceAll(better, `"shot":"page"`, `"shot":"icon"`)
	better = strings.ReplaceAll(better, "page.txt", "icon.txt")
	s, scope, task, asked := draftTask(t, goodDraft+"|||"+better, CreateTaskRequest{Autonomy: AutonomyAskFirst})
	waiting := func(n int) Task {
		return waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
			return len(v.Decisions) == n && v.Decisions[n-1].Kind == "plan_approval" && v.Decisions[n-1].Status == "pending"
		})
	}
	got := waiting(1)
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: got.Decisions[0].ID, Response: "revise_plan", Comment: "Add an icon"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "session:chat", TaskActionRequest{Action: "start"}); err == nil {
		t.Fatal("an agent started the plan that the owner sent back")
	}
	got = waiting(2)
	if ids := stepIDs(got); !slices.Equal(ids, []string{"plan", "math", "icon", "review"}) || len(got.Attempts) != 2 {
		t.Fatalf("steps = %v, %d attempts", ids, len(got.Attempts))
	}
	if ask := formatScopedPrompt(asked()[1]); !strings.Contains(ask, "Add an icon") || !strings.Contains(ask, "- page (Page") {
		t.Fatal(ask)
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: got.Decisions[1].ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return findPlanNode(v.Plan.Nodes, "icon").State == NodePassed })
}

func TestAgentCannotStartAPlanThatWasSentBack(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), nil))
	s := newTaskActionService(t, reg, true)
	t.Cleanup(s.wg.Wait)
	scope := taskActionScope(t, s)
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "By hand", Autonomy: AutonomyAskFirst, Workspace: t.TempDir(),
		Plan: &Plan{Nodes: []PlanNode{{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress}}}})
	if err != nil {
		t.Fatal(err)
	}
	if task, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: "revise_plan"}); err != nil || task.State != TaskTodo {
		t.Fatal(task.State, err)
	}
	for _, action := range []TaskActionRequest{{Action: "start"}, {Action: "retry", NodeID: "w"}, {Action: "move", StageID: StageInProgress}} {
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "session:chat", action); err == nil {
			t.Fatalf("an agent could %s the plan", action.Action)
		}
	}
	task, err = s.PerformTaskAction(t.Context(), scope, task.ID, "session:chat", TaskActionRequest{Action: "chat_revise", ChatInstruction: "Also add a test"})
	if err != nil || !hasPendingDecision(task.Decisions, "plan_approval") || len(task.Attempts) != 0 {
		t.Fatalf("the owner was not asked again: %+v, %v", task.Decisions, err)
	}
}

// Neither parallel step can show the combined result, so a step after both does.
func TestSharedProofOfParallelStepsGetsItsOwnStep(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("maker", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		switch {
		case r.Role == RoleReviewer:
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok")}, nil
		case r.NodeID == "a" || r.NodeID == "b":
			return ExecutionStatus{State: "completed", Summary: "done"}, os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte("x"), 0o600)
		}
		for _, name := range []string{"a.txt", "b.txt"} {
			if _, err := os.Stat(filepath.Join(r.WorktreePath, name)); err != nil {
				return ExecutionStatus{}, err
			}
		}
		return ExecutionStatus{State: "completed", Summary: "recorded"}, os.WriteFile(filepath.Join(r.EvidenceDir, "both.txt"), []byte("a and b"), 0o600)
	}))
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	work := func(id string) PlanNode {
		return PlanNode{ID: id, Kind: "work", Title: id, Goal: id, StageID: StageInProgress, Assignee: "maker", Role: RoleWorker, State: NodePending}
	}
	task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		Title: "T", Brief: "Do it", Coordinator: "maker", Reviewer: "maker", Autonomy: AutonomyAuto, Workspace: initTempGitRepo(t),
		EvidenceRequests: []EvidenceRequest{{ID: "both", Kind: "text", Description: "Both files", Required: true}},
		Plan:             &Plan{Nodes: []PlanNode{work("a"), work("b"), {ID: "review", Kind: "review", Title: "Review", StageID: StageReview, Assignee: "maker", Role: RoleReviewer, State: NodePending, DependsOn: []string{"a", "b"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.wg.Wait)
	got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput || v.State == TaskFailed })
	if got.State != TaskDone || len(got.Plan.Nodes) != 4 || got.Plan.Nodes[2].Kind != "evidence" || got.EvidenceRequests[0].NodeID != got.Plan.Nodes[2].ID {
		t.Fatalf("state %s (%s), nodes %+v", got.State, got.Reason, got.Plan.Nodes)
	}
}

func TestCoordinatorModelForOneTask(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lead", fullCaps(false), nil))
	reg.Register(newFakeAdapter("worker", fullCaps(false), nil))
	s := NewService(ServiceOptions{Adapters: reg, DisableAutoExec: true, Catalog: &testCatalog{models: map[string][]ChoiceModelInfo{
		"lead": {{ID: "opus", ProviderID: "lead", Efforts: []string{"low", "high"}}, {ID: "sonnet", ProviderID: "lead"}},
	}}})
	t.Cleanup(s.Close)
	scope := taskActionScope(t, s)
	req := CreateTaskRequest{Title: "Page", Brief: "Make a page", Coordinator: "lead", CoordinatorProviderID: "lead", CoordinatorModelID: "opus", CoordinatorEffort: "high", Reviewer: "worker", DraftPlan: true}
	task, err := s.CreateTask(t.Context(), scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{planNodeID: "opus", StageInProgress: "opus", "review": ""} {
		if n := findPlanNode(task.Plan.Nodes, id); n.ModelID != want {
			t.Errorf("step %q runs on model %q, want %q", id, n.ModelID, want)
		} else if (n.Effort == "high") != (want != "") {
			t.Errorf("step %q runs with effort %q", id, n.Effort)
		}
	}

	// The drafted plan keeps the model on the lead's own steps only.
	draft, err := parsePlanDraft(strings.Replace(goodDraft, `"profile":"worker"`, `"profile":"lead"`, 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applyPlanDraft(t.Context(), scope, &task, draft, time.Now()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"math": "opus", "page": ""} {
		if n := findPlanNode(task.Plan.Nodes, id); n.ModelID != want {
			t.Errorf("drafted step %q runs on model %q, want %q", id, n.ModelID, want)
		}
	}

	req.CoordinatorEffort = "max"
	if _, err := s.CreateTask(t.Context(), scope, "owner", req); err == nil || !strings.Contains(err.Error(), "not offered") {
		t.Fatalf("an effort the model does not have: err = %v", err)
	}
	req.CoordinatorModelID, req.CoordinatorEffort = "gpt", ""
	if _, err := s.CreateTask(t.Context(), scope, "owner", req); err == nil || !strings.Contains(err.Error(), "not compatible") {
		t.Fatalf("a model of another agent: err = %v", err)
	}
}

func TestPlanDraftIgnoresAnUnreadableProof(t *testing.T) {
	for _, proof := range []string{`"build"`, `[]`, `null`, `{"a":1}`} {
		d, err := parsePlanDraft("```lana-plan\n" + `{"steps":[{"id":"build","title":"Build","goal":"Build it","profile":"w","laptop":"d_1"}],"proof":` + proof + "}\n```")
		if err != nil || len(d.Steps) != 1 || d.Steps[0].Laptop != "d_1" || len(d.Proof) != 0 {
			t.Errorf("%s: %+v %v", proof, d, err)
		}
	}
	if strings.Contains(planInstructions(nil, &Task{}, nil, nil), `"proof"`) {
		t.Error("a task without proof asks for it")
	}
	if !strings.Contains(planInstructions(nil, &Task{EvidenceRequests: []EvidenceRequest{{ID: "p"}}}, nil, []string{"- d_1: Studio (workers: w)"}), `"proof":{"proof id"`) {
		t.Error("a task with proof does not ask for it")
	}
}

func TestPlanDraftPlacesTheReviewOnALinkedLaptop(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lead", fullCaps(false), nil))
	reg.Register(NewCLIAdapter("claude-code", "Claude Code", "sh", fullCaps(false), nil))
	reg.Register(NewCLIAdapter("codex", "Codex", "sh", fullCaps(false), nil))
	s := NewService(ServiceOptions{LocalDeviceID: "there", Adapters: reg, EvidenceHome: t.TempDir(), DisableAutoExec: true})
	t.Cleanup(s.Close)
	links := &commitBridge{inProcessPeerBridge: &inProcessPeerBridge{peers: map[string]*Service{"there": s}, offline: map[string]bool{}}}
	s.SetPeerTransport(links, "here")
	scope := taskActionScope(t, s)
	drafted := func(review string) (Task, error) {
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Page", Brief: "Make a page", Coordinator: "lead", DraftPlan: true})
		if err != nil {
			t.Fatal(err)
		}
		d, err := parsePlanDraft("```lana-plan\n" + `{"steps":[{"id":"a","title":"A","goal":"A","profile":"claude-code","laptop":"there","scope_paths":["a"]},{"id":"b","title":"B","goal":"B","profile":"claude-code","depends_on":["a"],"scope_paths":["b"]}]` + review + "}\n```")
		if err != nil {
			t.Fatal(err)
		}
		return task, s.applyPlanDraft(t.Context(), scope, &task, d, time.Now())
	}
	reviewOf := func(task Task) PlanNode {
		var out []PlanNode
		for _, n := range task.Plan.Nodes {
			if n.Kind == "review" {
				out = append(out, n)
			}
		}
		if len(out) != 1 {
			t.Fatalf("reviews %+v", out)
		}
		return out[0]
	}

	task, err := drafted(`,"review":{"profile":"codex","laptop":"there"}`)
	if err != nil {
		t.Fatal(err)
	}
	n := reviewOf(task)
	if n.DeviceID != "there" || n.ProfileID != "codex" || n.Role != RoleReviewer || n.StageID != StageReview || !slices.Equal(n.DependsOn, []string{"b"}) {
		t.Fatalf("review %+v", n)
	}
	// A later review stays with the same agent on the same laptop.
	task.DoneWhen = []DoneWhenItem{goalItem("ok")}
	task.Plan.Nodes = append(task.Plan.Nodes, PlanNode{ID: "more", Kind: "work", Role: RoleWorker, State: NodePassed})
	if !task.scheduleFinalReview(nil) {
		t.Fatal("no review of the added step")
	}
	if last := task.Plan.Nodes[len(task.Plan.Nodes)-1]; last.DeviceID != "there" || last.ProfileID != "codex" {
		t.Fatalf("later review %+v", last)
	}

	if task, err = drafted(""); err != nil || reviewOf(task).DeviceID != "" {
		t.Fatalf("review without a wish: %+v %v", reviewOf(task), err)
	}
	for _, bad := range []string{`{"profile":"ghost","laptop":"there"}`, `{"profile":"codex","laptop":"moon"}`} {
		if _, err := drafted(`,"review":` + bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

// The owner says in the request which model does what, and what to approve.
func TestPlanDraftTakesModelsAndApprovals(t *testing.T) {
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("lead", fullCaps(false), nil))
	for _, id := range []string{"claude-code", "codex"} {
		reg.Register(NewCLIAdapter(id, id, "sh", fullCaps(false), nil))
	}
	s := NewService(ServiceOptions{LocalDeviceID: "here", Adapters: reg, EvidenceHome: t.TempDir(), DisableAutoExec: true})
	t.Cleanup(s.Close)
	scope := taskActionScope(t, s)
	catalog, err := s.ListChoices(t.Context(), scope, "", "")
	if err != nil {
		t.Fatal(err)
	}
	drafted := func(model, review string) (Task, error) {
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "App", Brief: "Make an app", Coordinator: "lead", DraftPlan: true})
		if err != nil {
			t.Fatal(err)
		}
		d, err := parsePlanDraft("```lana-plan\n" + `{"steps":[{"id":"design","title":"Design","goal":"Draw it","profile":"claude-code","model":"` + model + `","approval":"Setuju dengan desainnya?","scope_paths":["design"]},{"id":"build","title":"Build","goal":"Build it","profile":"codex","depends_on":["design"],"scope_paths":["app"]}]` + review + "}\n```")
		if err != nil {
			t.Fatal(err)
		}
		return task, s.applyPlanDraft(t.Context(), scope, &task, d, time.Now())
	}
	task, err := drafted("opus", `,"review":{"profile":"claude-code","model":"sonnet"}`)
	if err != nil {
		t.Fatal(err)
	}
	at := func(id string) *PlanNode { return &task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, id)] }
	if n := at("design"); n.ModelID != "opus" || len(n.Checks) != 1 || n.Checks[0].Kind != "human_approval" {
		t.Fatalf("design %+v", n)
	}
	if n := at("review"); n.ProfileID != "claude-code" || n.ModelID != "sonnet" || n.DeviceID != "" || !slices.Equal(n.DependsOn, []string{"build"}) {
		t.Fatalf("review %+v", n)
	}
	if n := at("build"); n.ModelID != "" || len(n.Checks) != 0 {
		t.Fatalf("build %+v", n)
	}

	// The finished design waits for the owner. A no sends it back.
	at("design").State = NodePassed
	var events []Event
	task.askStepApproval(nil, &events, time.Now())
	task.syncQuestions(nil, time.Now())
	if d := task.stepAsks(); d == nil || d.NodeID != "design" || !strings.Contains(d.Reason, "Setuju dengan desainnya?") || task.StageID != StageNeedYou {
		t.Fatalf("no question: %+v", task.Decisions)
	}

	claude, _ := canonicalProfileMatch(catalog, "claude-code")
	claude.Models = []ChoiceModelInfo{{ID: "opus", Available: true}, {ID: "old"}, {ID: "sonnet", Available: true}}
	if got := planModels(claude); got != ", models: opus, sonnet" {
		t.Fatalf("models %q", got)
	}
}
