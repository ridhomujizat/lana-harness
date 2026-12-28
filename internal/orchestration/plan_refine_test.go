package orchestration

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// leadRun runs a drafted Project task. The lead answers each planning run with
// the next draft, and the workers write one file for each step.
type leadRun struct {
	*graphRun
	id string
}

func draftText(t *testing.T, d map[string]any) string {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return "```lana-plan\n" + string(b) + "\n```"
}

func draftStep(id string, more map[string]any) map[string]any {
	st := map[string]any{"id": id, "title": strings.ToUpper(id), "goal": "do " + id, "profile": "worker", "scope_paths": []string{id + ".txt"}}
	for k, v := range more {
		st[k] = v
	}
	return st
}

func startLeadRun(t *testing.T, req CreateTaskRequest, lead func(n int, r ExecutionRequest) string) *leadRun {
	t.Helper()
	return startLeadWork(t, req, lead, func(r ExecutionRequest) (string, string) { return r.NodeID + ".txt", r.Goal })
}

// startLeadWork lets the workers write the file that work names.
func startLeadWork(t *testing.T, req CreateTaskRequest, lead func(n int, r ExecutionRequest) string, work func(r ExecutionRequest) (file, text string)) *leadRun {
	t.Helper()
	planned := 0
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if isPlanStep(r.NodeID) {
			planned++
			return ExecutionStatus{State: "completed", Summary: lead(planned, r)}, nil
		}
		if r.Role == RoleReviewer {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok")}, nil
		}
		file, text := work(r)
		return ExecutionStatus{State: "completed", Summary: "result of " + r.NodeID}, os.WriteFile(filepath.Join(r.WorktreePath, file), []byte(text), 0o600)
	})
	g.ownerChose(t, "worker")
	req.Title, req.Brief, req.Workspace, req.Coordinator, req.DraftPlan = "Big job", cmp.Or(req.Brief, "Do a big job"), initTempGitRepo(t), "worker", true
	if req.Autonomy == "" {
		req.Autonomy = AutonomyAuto
	}
	task, err := g.CreateTask(t.Context(), g.scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.wg.Wait)
	return &leadRun{graphRun: g, id: task.ID}
}

func (l *leadRun) until(t *testing.T, pred func(Task) bool) Task {
	t.Helper()
	return waitForTaskState(t, l.Service, l.scope, l.id, pred)
}

func (l *leadRun) answer(t *testing.T, kind, response string) Task {
	t.Helper()
	v := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, kind) })
	got, err := l.ResolveDecision(context.Background(), l.scope, l.id, "owner", ResolveDecisionRequest{DecisionID: lastDecision(t, v, kind).ID, Response: response})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func workDone(v Task) (n int) {
	for _, p := range v.Plan.Nodes {
		if p.Kind == "work" && p.State == NodePassed {
			n++
		}
	}
	return n
}

// The limit is one draft, not the graph. The steps pass here without a worker,
// because a hundred real worktrees would only test Git.
func TestPlanGrowsOverSeveralDrafts(t *testing.T) {
	const drafts, size = 10, 11
	s, scope, task := diamond(t)
	stages, _, err := s.resolveStagesForScope(t.Context(), scope, "")
	if err != nil {
		t.Fatal(err)
	}
	task.Attempts, task.DoneWhen = nil, []DoneWhenItem{{Text: "It works", Check: DoneWhenCheck{Kind: "review"}}}
	task.Plan = Plan{Nodes: []PlanNode{{ID: planNodeID, Kind: planNodeKind, State: NodeRunning, Assignee: "lead", Instructions: "- worker: Worker"}}}
	var events []Event
	for n := 1; n <= drafts; n++ {
		var steps []any
		for i := range size {
			steps = append(steps, draftStep(fmt.Sprintf("s%d-%d", n, i), nil))
		}
		d := map[string]any{"summary": fmt.Sprint("part ", n), "steps": steps}
		if n < drafts {
			d["refine_after"] = []string{fmt.Sprintf("s%d-0", n)}
		}
		planning := ""
		for i := range task.Plan.Nodes {
			node := &task.Plan.Nodes[i]
			if node.Kind == planNodeKind && node.State != NodePassed {
				if ready, why := EvaluateNodeReadiness(task, node.ID, nil); n > 1 && !ready {
					t.Fatal(why)
				}
				planning, node.State = node.ID, NodeRunning
			}
		}
		task.Attempts = append(task.Attempts, Attempt{ID: fmt.Sprint("a", n), TaskID: task.ID, NodeID: planning, State: "running", PlanRevision: task.PlanRevision})
		s.finishPlanning(t.Context(), scope, &task, len(task.Attempts)-1, ExecutionStatus{State: "completed", Summary: draftText(t, d)}, stages, &events, s.now())
		if last := task.Attempts[len(task.Attempts)-1]; last.State != "completed" {
			t.Fatalf("part %d: %s", n, last.Error)
		}
		for i := range task.Plan.Nodes {
			if node := &task.Plan.Nodes[i]; node.Kind == "work" {
				node.State = NodePassed
			}
		}
	}
	if err := ValidatePlan(&task.Plan); err != nil || workDone(task) != drafts*size {
		t.Fatalf("%d steps, %v", workDone(task), err)
	}
	covered := reviewedWork(task.Plan)
	for _, n := range task.Plan.Nodes {
		if n.Kind == "work" && !covered[n.ID] {
			t.Fatalf("nobody reviews %s", n.ID)
		}
	}
	if len(task.PlanHistory) != drafts-1 {
		t.Fatalf("history = %d", len(task.PlanHistory))
	}
}

func TestReadyWorkRunsWhileTheNextPartIsPlanned(t *testing.T) {
	planning, side := make(chan struct{}), make(chan struct{})
	var prompt string
	l := startLeadRun(t, CreateTaskRequest{}, func(n int, r ExecutionRequest) string {
		if n == 1 {
			return draftText(t, map[string]any{"steps": []any{draftStep("look", nil), draftStep("side", nil), draftStep("after", map[string]any{"depends_on": []string{"side"}})}, "refine_after": []string{"look"}})
		}
		prompt = r.Instructions
		close(planning)
		<-side // The rest of the plan goes on meanwhile.
		return draftText(t, map[string]any{"steps": []any{draftStep("build", nil), draftStep("extra", map[string]any{"depends_on": []string{"after"}})}})
	})
	<-planning
	l.until(t, func(v Task) bool { return findPlanNode(v.Plan.Nodes, "after").State == NodePassed })
	close(side)
	got := l.until(t, func(v Task) bool { return workDone(v) == 5 })
	if !strings.Contains(prompt, "result of look") || !strings.Contains(prompt, "- after (") || !strings.Contains(prompt, "later part of the plan") {
		t.Fatalf("the lead did not get the results: %s", prompt)
	}
	build := findPlanNode(got.Plan.Nodes, "build")
	if !slices.Contains(build.DependsOn, "look") || l.count("look") != 1 || l.count("side") != 1 {
		t.Fatalf("build waits for %v", build.DependsOn)
	}
}

func TestRepeatedPartEndsThePlanning(t *testing.T) {
	first := map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}}
	for name, second := range map[string]map[string]any{
		"nothing": {"steps": []any{}},
		// The same work under another name is still the same work.
		"same work": {"steps": []any{draftStep("again", map[string]any{"goal": "Do look.", "scope_paths": []string{"look.txt"}})}, "refine_after": []string{"again"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := startLeadRun(t, CreateTaskRequest{}, func(n int, _ ExecutionRequest) string {
				return draftText(t, []map[string]any{first, second}[min(n, 2)-1])
			})
			got := l.until(t, func(v Task) bool {
				return slices.ContainsFunc(v.Plan.Nodes, func(n PlanNode) bool { return n.Kind == planNodeKind && n.Reason == "The plan needs no more steps" })
			})
			if n := len(got.Plan.Nodes); n != 4 || got.PlanRevision != 2 {
				t.Fatalf("steps = %v, plan %d", stepIDs(got), got.PlanRevision)
			}
			l.until(t, func(v Task) bool { return l.count("review") > 0 })
		})
	}
}

func TestLaterPartOnlyAdds(t *testing.T) {
	for name, tc := range map[string]struct {
		part map[string]any
		want string
	}{
		"changes a step": {map[string]any{"steps": []any{draftStep("look", map[string]any{"goal": "something else"})}}, "already a step"},
		"cycle":          {map[string]any{"steps": []any{draftStep("x", map[string]any{"depends_on": []string{"y"}}), draftStep("y", map[string]any{"depends_on": []string{"x"}})}}, "cycle"},
		"unknown step":   {map[string]any{"steps": []any{draftStep("x", map[string]any{"depends_on": []string{"nobody"}})}}, "nobody"},
		"done when":      {map[string]any{"steps": []any{draftStep("x", nil)}, "done_when": []any{map[string]any{"text": "less", "check": map[string]any{"kind": "review"}}}}, "done_when"},
		"half repeated":  {map[string]any{"steps": []any{draftStep("x", nil), draftStep("again", map[string]any{"goal": "do look", "scope_paths": []string{"look.txt"}})}}, "repeat work"},
	} {
		t.Run(name, func(t *testing.T) {
			var retry string
			l := startLeadRun(t, CreateTaskRequest{}, func(n int, r ExecutionRequest) string {
				if n == 1 {
					return draftText(t, map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}})
				}
				retry = formatScopedPrompt(r)
				return draftText(t, tc.part)
			})
			// The task must not end without its later part, so the owner decides.
			got := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, "escalation") })
			if d := lastDecision(t, got, "escalation"); got.State != TaskNeedsInput || !strings.Contains(d.Reason, tc.want) || !strings.Contains(retry, tc.want) {
				t.Fatalf("state %s, reason %q, retry %q", got.State, d.Reason, retry)
			}
			if got.PlanRevision != 2 || findPlanNode(got.Plan.Nodes, "look").Goal != "do look" {
				t.Fatalf("the plan changed: %v", stepIDs(got))
			}
		})
	}
}

// Under Ask First the first approval covers more work of the same kind. New
// files or an action outside the project need another one.
func TestLaterPartUnderAskFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		step   map[string]any
		reason string
	}{
		"same scope": {map[string]any{"scope_paths": []string{"look.txt"}}, ""},
		"no scope":   {map[string]any{"scope_paths": nil}, ""},
		"wider":      {map[string]any{"scope_paths": []string{"infra/"}}, "may change infra"},
		"external":   {map[string]any{"scope_paths": []string{"look.txt"}, "external": true}, "acts outside the project"},
	} {
		t.Run(name, func(t *testing.T) {
			l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyAskFirst}, func(n int, _ ExecutionRequest) string {
				if n == 1 {
					return draftText(t, map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}})
				}
				return draftText(t, map[string]any{"steps": []any{draftStep("next", tc.step)}})
			})
			l.answer(t, "plan_approval", "approve")
			if tc.reason != "" {
				got := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, planChangeKind) })
				d := lastDecision(t, got, planChangeKind)
				if got.State != TaskNeedsInput || !strings.Contains(d.Reason, tc.reason) || findPlanNode(got.Plan.Nodes, "next").ID != "" || d.Plan == nil {
					t.Fatalf("state %s, %+v", got.State, d)
				}
				l.answer(t, planChangeKind, "approve")
			}
			got := l.until(t, func(v Task) bool {
				return slices.Contains(stepIDs(v), "next") && slices.ContainsFunc(v.Plan.Nodes, func(n PlanNode) bool { return isPlanStep(n.ID) && n.ID != planNodeID && n.State == NodePassed })
			})
			if n := findPlanNode(got.Plan.Nodes, "next"); len(n.ScopePaths) != 1 || n.SideEffectRisk != (name == "external") {
				t.Fatalf("next = %+v", n)
			}
			if tc.reason == "" && slices.ContainsFunc(got.Decisions, func(d Decision) bool { return d.Kind == planChangeKind }) {
				t.Fatal("asked for a compatible part")
			}
		})
	}
	t.Run("reject", func(t *testing.T) {
		l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyAskFirst}, func(n int, _ ExecutionRequest) string {
			if n == 1 {
				return draftText(t, map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}})
			}
			return draftText(t, map[string]any{"steps": []any{draftStep("next", map[string]any{"scope_paths": []string{"infra/"}})}})
		})
		l.answer(t, "plan_approval", "approve")
		l.answer(t, planChangeKind, "reject")
		got := l.until(t, func(v Task) bool { return l.count("review") > 0 })
		if slices.Contains(stepIDs(got), "next") || l.count("next") != 0 {
			t.Fatalf("steps = %v", stepIDs(got))
		}
	})
}

// Another proposal of the lead takes the place of an open one. The later part is
// not lost: the lead plans it again after the owner answered.
func TestReplacedPartIsPlannedAgain(t *testing.T) {
	l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyAskFirst}, func(n int, _ ExecutionRequest) string {
		if n == 1 {
			return draftText(t, map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}})
		}
		return draftText(t, map[string]any{"steps": []any{draftStep("next", map[string]any{"scope_paths": []string{"infra/"}})}})
	})
	l.answer(t, "plan_approval", "approve")
	v := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, planChangeKind) })
	part := lastDecision(t, v, planChangeKind)
	got, err := l.PerformTaskAction(t.Context(), l.scope, l.id, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "look", Step: &ActivationStep{ID: "ops", Title: "Ops", ScopePaths: []string{"ops/"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	other := lastDecision(t, got, planChangeKind)
	if other.ID == part.ID || openPlanChanges(got) != 1 || got.State != TaskNeedsInput || l.count(part.NodeID) != 1 {
		t.Fatalf("state %s, %+v", got.State, got.Decisions)
	}
	l.answer(t, planChangeKind, "reject")
	got = l.until(t, func(v Task) bool { return openPlanChanges(v) == 1 })
	if d := lastDecision(t, got, planChangeKind); d.NodeID != part.NodeID || l.count(part.NodeID) != 2 || !strings.Contains(d.Reason, "infra") {
		t.Fatalf("%+v", d)
	}
}

// The lead writes the contract, and both sides work from the same version.
func TestDraftWritesContractsAndInputs(t *testing.T) {
	steps := []any{
		draftStep("api", map[string]any{"contracts": []string{"api"}, "group": "Backend"}),
		draftStep("page", map[string]any{"contracts": []string{"API"}, "group": "Frontend"}),
	}
	l := startLeadRun(t, CreateTaskRequest{}, func(int, ExecutionRequest) string {
		return draftText(t, map[string]any{"contracts": []any{map[string]any{"name": "API", "text": "GET /bill returns total"}}, "steps": steps})
	})
	got := l.until(t, func(v Task) bool { return workDone(v) == 2 })
	if a := got.contract("API"); a == nil || a.Version != 1 || a.ProducerNode != "" || a.Kind != KindContract || a.Validation != ArtifactReported {
		t.Fatalf("contract = %+v", a)
	}
	for _, id := range []string{"api", "page"} {
		if in := l.request(id, 0).Instructions; !strings.Contains(in, "API, version 1") || !strings.Contains(in, "GET /bill returns total") {
			t.Fatalf("%s works without the contract: %s", id, in)
		}
	}
	// Groups add no step, no session and no dependency.
	if api, page := findPlanNode(got.Plan.Nodes, "api"), findPlanNode(got.Plan.Nodes, "page"); api.Group != "Backend" || page.Group != "Frontend" || !slices.Equal(page.DependsOn, []string{planNodeID}) || len(got.Plan.Nodes) != 4 {
		t.Fatalf("steps = %+v", got.Plan.Nodes)
	}

	// A named input becomes an input edge and an output of the step before it.
	s, scope, task := diamond(t)
	task.Plan = Plan{Nodes: []PlanNode{{ID: planNodeID, Kind: planNodeKind, State: NodeRunning, Instructions: "- worker: Worker"}}}
	task.DoneWhen = []DoneWhenItem{{Text: "It works", Check: DoneWhenCheck{Kind: "review"}}}
	d, err := parsePlanDraft(draftText(t, map[string]any{"steps": []any{draftStep("schema", nil), draftStep("db", map[string]any{"inputs": []any{map[string]any{"step": "schema", "name": "DB schema"}}})}}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applyPlanDraft(t.Context(), scope, &task, d, s.now()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(task.Plan.Edges, PlanEdge{From: "schema", To: "db", Kind: EdgeInput, ArtifactName: "DB schema", Required: true}) || !slices.Equal(findPlanNode(task.Plan.Nodes, "schema").ExpectedOutputs, []string{"DB schema"}) {
		t.Fatalf("edges = %+v", task.Plan.Edges)
	}
	for name, bad := range map[string]map[string]any{
		"unknown contract": {"steps": []any{draftStep("x", map[string]any{"contracts": []string{"nope"}})}},
		"empty contract":   {"contracts": []any{map[string]any{"name": "API"}}, "steps": []any{draftStep("x", nil)}},
	} {
		d, err := parsePlanDraft(draftText(t, bad))
		if err == nil {
			err = s.applyPlanDraft(t.Context(), scope, &task, d, s.now())
		}
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPlanningFollowsTheChosenStrategy(t *testing.T) {
	two := []any{draftStep("one", nil), draftStep("two", nil)}
	chain := []any{draftStep("one", nil), draftStep("two", map[string]any{"depends_on": []string{"one"}})}
	t.Run("single", func(t *testing.T) {
		var asked []string
		l := startLeadRun(t, CreateTaskRequest{Strategy: StrategySingle}, func(n int, r ExecutionRequest) string {
			asked = append(asked, formatScopedPrompt(r))
			return draftText(t, map[string]any{"steps": [][]any{two, chain}[min(n, 2)-1]})
		})
		got := l.until(t, func(v Task) bool { return workDone(v) == 2 })
		if len(asked) != 2 || !strings.Contains(asked[0], "wants a single worker") || !strings.Contains(asked[1], "cannot run in parallel") || got.workerSlots() != 1 {
			t.Fatalf("asked %q", asked)
		}
	})
	t.Run("another strategy", func(t *testing.T) {
		tries := 0
		l := startLeadRun(t, CreateTaskRequest{Strategy: StrategySwarm, Workers: 2}, func(n int, r ExecutionRequest) string {
			if tries = n; n == 1 && !strings.Contains(r.Instructions, "At most 2 workers") {
				t.Error(r.Instructions)
			}
			return draftText(t, map[string]any{"strategy": []string{"single", "swarm"}[min(n, 2)-1], "steps": two})
		})
		if got := l.until(t, func(v Task) bool { return workDone(v) == 2 }); tries != 2 || got.Strategy != StrategySwarm || got.workerSlots() != 2 {
			t.Fatalf("tries %d, strategy %s", tries, got.Strategy)
		}
	})
	t.Run("exact count", func(t *testing.T) {
		tries := 0
		l := startLeadRun(t, CreateTaskRequest{Workers: 2, WorkersExact: true}, func(n int, _ ExecutionRequest) string {
			tries = n
			return draftText(t, map[string]any{"steps": chain})
		})
		got := l.until(t, func(v Task) bool { return workDone(v) == 2 })
		if n := findPlanNode(got.Plan.Nodes, planNodeID); tries != 2 || !strings.Contains(n.Reason, "exactly 2 workers") || len(got.Plan.Nodes) != 4 {
			t.Fatalf("tries %d, plan step %+v", tries, n)
		}
	})
}

func TestSetStrategy(t *testing.T) {
	s, scope, task := diamond(t)
	set := func(actor string, req TaskActionRequest) (Task, error) {
		req.Action = "set_strategy"
		return s.PerformTaskAction(t.Context(), scope, task.ID, actor, req)
	}
	got, err := set("owner", TaskActionRequest{Strategy: StrategySingle})
	if err != nil || got.Strategy != StrategySingle || got.workerSlots() != 1 || planRevisionAttempt(got.Attempts, "att-c").State != "running" {
		t.Fatalf("strategy %q, %v", got.Strategy, err)
	}
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_parallel", NodeID: "b", Step: &ActivationStep{Title: "E"}}}})
	wantCode(t, err, "strategy_single")
	if got, err = set("owner", TaskActionRequest{Strategy: StrategyAuto, Workers: 2}); err != nil || got.Strategy != "" || got.workerSlots() != 2 {
		t.Fatalf("strategy %q, %v", got.Strategy, err)
	}
	for _, req := range []TaskActionRequest{{Strategy: "many"}, {Strategy: StrategySingle, Workers: 3}, {Workers: -1}, {WorkersExact: true}} {
		_, err = set("owner", req)
		wantCode(t, err, "invalid_strategy")
	}
	if _, err = s.PatchSettings(t.Context(), scope, "owner", SettingsPatch{Limits: &ResourceLimits{MaxScopeConcurrent: 2}}); err != nil {
		t.Fatal(err)
	}
	_, err = set("owner", TaskActionRequest{Workers: 5, WorkersExact: true})
	wantCode(t, err, "workers_over_limit")
	if _, err = set("lana", TaskActionRequest{Strategy: StrategySwarm}); err == nil {
		t.Fatal("an agent changed the owner's choice")
	}
}

// A small task gets a short prompt about size, and a Workbench task none of it.
func TestPlanPromptIsForProjectTasks(t *testing.T) {
	_, _, task := diamond(t)
	text := task.planPrompt(PlanNode{ID: planNodeID, Kind: planNodeKind})
	for _, want := range []string{"short look is enough", "as few steps", `"inputs"`, `"contracts"`, `"refine_after"`, "because workers, laptops or accounts are busy", `"external":true`} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt misses %s", want)
		}
	}
	task.Scope.Kind = ScopeWorkbench
	if text := task.planPrompt(PlanNode{ID: planNodeID, Kind: planNodeKind}); text != "" {
		t.Fatal(text)
	}
}
