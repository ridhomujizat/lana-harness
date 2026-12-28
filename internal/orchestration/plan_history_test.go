package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRestoreAnEarlierPlan(t *testing.T) {
	s, scope, task := diamond(t)
	do := func(req TaskActionRequest) Task {
		t.Helper()
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	do(TaskActionRequest{Action: "edit_plan", Reason: "first", Edits: []PlanEdit{{Op: "add_parallel", NodeID: "b", Step: &ActivationStep{ID: "e", Title: "E"}}}})
	do(TaskActionRequest{Action: "edit_plan", Reason: "second", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: "another way"}}, {Op: "remove", NodeID: "e"}}})
	got := do(TaskActionRequest{Action: "edit_plan", Reason: "third", Edits: []PlanEdit{{Op: "edit", NodeID: "c", Step: &ActivationStep{Goal: "another c"}}}})
	if len(got.PlanHistory) != 3 || planRevisionAttempt(got.Attempts, "att-c").State != "canceled" {
		t.Fatalf("history = %+v", got.PlanHistory)
	}

	// Back to the plan with e, but before c changed.
	req := TaskActionRequest{Action: "restore_plan", PlanRevision: 2, Reason: "back"}
	prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil || !slices.Equal(refIDs(prev.Impact.Added), []string{"e"}) || !slices.Equal(refIDs(prev.Impact.Changed), []string{"b", "c"}) {
		t.Fatalf("impact = %+v, %v", prev.Impact, err)
	}
	req.PreviewID = prev.ID
	got = do(req)
	if got.PlanRevision != 5 || findPlanNode(got.Plan.Nodes, "b").Goal != "do b" || findPlanNode(got.Plan.Nodes, "c").Goal != "do c" || !slices.Equal(findPlanNode(got.Plan.Nodes, "d").DependsOn, []string{"b", "c", "e"}) {
		t.Fatalf("plan %d: %+v", got.PlanRevision, got.Plan.Nodes)
	}
	if h := got.PlanHistory[len(got.PlanHistory)-1]; h.Restored != 2 || h.Reason != "back" {
		t.Fatalf("history entry = %+v", h)
	}
	// All the way back, and the restore itself can be undone.
	got = do(TaskActionRequest{Action: "restore_plan", PlanRevision: 1})
	if !slices.Equal(sortedStrings(stepIDs(got)), []string{"a", "b", "c", "d", "review"}) || findPlanNode(got.Plan.Nodes, "a").State != NodePassed {
		t.Fatalf("steps = %v", stepIDs(got))
	}
	for _, r := range []int{0, 6, 99} {
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "restore_plan", PlanRevision: r})
		wantCode(t, err, "unknown_plan_revision")
	}
}

func TestHistoryIsBounded(t *testing.T) {
	s, scope, task := diamond(t)
	for i := range maxPlanHistory + 5 {
		if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: fmt.Sprint("try ", i)}}}}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.GetTask(t.Context(), scope, task.ID)
	if n := len(got.PlanHistory); n != maxPlanHistory || got.PlanHistory[0].Revision != 7 {
		t.Fatalf("%d entries from revision %d", n, got.PlanHistory[0].Revision)
	}
}

// heldRun runs steps in a task that stays open, because the step "hold" never ends.
func heldRun(t *testing.T) *graphRun {
	t.Helper()
	release := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "hold" {
			<-release
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte(r.Goal), 0o600)
	})
	t.Cleanup(func() { close(release) })
	return g
}

func (g *graphRun) as(t *testing.T, actor string, req TaskActionRequest) Task {
	t.Helper()
	got, err := g.PerformTaskAction(context.Background(), g.scope, "task", actor, req)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// waitPassed waits until a step passed after n runs.
func (g *graphRun) waitPassed(t *testing.T, id string, n int) Task {
	t.Helper()
	got := waitForTaskState(t, g.Service, g.scope, "task", func(v Task) bool {
		return g.count(id) >= n && findPlanNode(v.Plan.Nodes, id).State == NodePassed
	})
	if g.count(id) != n {
		t.Fatalf("%s ran %d times, want %d", id, g.count(id), n)
	}
	return got
}

// A published result is never published twice, whatever plan comes back.
func TestRestoreDoesNotRepeatAnExternalAction(t *testing.T) {
	g := heldRun(t)
	publish := workStep("publish", "make")
	publish.SideEffectRisk = true
	publish.ExternalAllowed = publish.externalText()
	g.start(t, []PlanNode{workStep("make"), publish, workStep("hold")})
	g.waitPassed(t, "publish", 1)

	g.as(t, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "make", Step: &ActivationStep{Goal: "make it blue"}}}})
	g.waitPassed(t, "make", 2)
	g.as(t, "owner", TaskActionRequest{Action: "restore_plan", PlanRevision: 1})
	got := g.waitPassed(t, "make", 3)
	if n := findPlanNode(got.Plan.Nodes, "publish"); g.count("publish") != 1 || n.State != NodePassed || got.PlanRevision != 3 || g.request("make", 2).Goal != "do make" || g.count("hold") != 1 {
		t.Fatalf("publish ran %d times and is %s, plan %d, hold ran %d times", g.count("publish"), n.State, got.PlanRevision, g.count("hold"))
	}
}

// A removed step that comes back keeps its finished result.
func TestRestoredStepKeepsItsResult(t *testing.T) {
	g := heldRun(t)
	g.start(t, []PlanNode{workStep("one"), workStep("hold")})
	g.waitPassed(t, "one", 1)
	g.as(t, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "remove", NodeID: "one"}}})
	g.as(t, "owner", TaskActionRequest{Action: "restore_plan", PlanRevision: 1})
	g.waitPassed(t, "one", 1)
}

// Another version of a contract is version 2. Finished work that used the first
// one runs again, the rest keeps its result.
func TestOwnerEditsAContract(t *testing.T) {
	g := heldRun(t)
	g.start(t, []PlanNode{workStep("api"), workStep("page"), workStep("logo"), workStep("hold")})
	for _, id := range []string{"api", "page", "logo"} {
		g.waitPassed(t, id, 1)
	}
	got := g.as(t, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{
		{Op: "contract", Contract: &PlanContract{Name: "API", Text: "GET /users returns id and name"}},
		{Op: "edit", NodeID: "api", Step: &ActivationStep{Contracts: []string{"API"}}},
		{Op: "edit", NodeID: "page", Step: &ActivationStep{Contracts: []string{"API"}}},
	}})
	a := got.contract("API")
	if a == nil || a.Version != 1 || a.ProducerNode != "" || a.Kind != KindContract || a.Validation != ArtifactReported || a.Digest != textDigest("GET /users returns id and name") {
		t.Fatalf("contract = %+v", a)
	}
	g.waitPassed(t, "api", 2)
	g.waitPassed(t, "page", 2)

	req := TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "contract", Contract: &PlanContract{Name: "api", Text: "GET /users returns id, name and mail"}}}}
	prev, err := g.PreviewTaskAction(t.Context(), g.scope, "task", "owner", req)
	if err != nil || !slices.Equal(refIDs(prev.Impact.Rechecked), []string{"api", "page"}) || !slices.Equal(refIDs(prev.Impact.Kept), []string{"logo", "hold"}) {
		t.Fatalf("impact = %+v, %v", prev.Impact, err)
	}
	got = g.as(t, "owner", req)
	if a := got.contract("API"); a.Version != 2 || a.Name != "API" {
		t.Fatalf("contract = %+v", a)
	}
	g.waitPassed(t, "page", 3)
	g.waitPassed(t, "logo", 1)
	if in := g.request("page", 2).Instructions; !strings.Contains(in, "API, version 2") || !strings.Contains(in, "id, name and mail") {
		t.Fatalf("the worker did not get version 2: %s", in)
	}
	// The same text again is not a new version and no change.
	_, err = g.PerformTaskAction(t.Context(), g.scope, "task", "owner", req)
	wantCode(t, err, "no_change")
}

// A named input makes the producer deliver it, and only that input counts.
func TestInputEdgeNamesTheOutput(t *testing.T) {
	s, scope, task := diamond(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "d", Step: &ActivationStep{Inputs: []StepInput{{Step: "b", Name: "API schema"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Plan.Edges, PlanEdge{From: "b", To: "d", Kind: EdgeInput, ArtifactName: "API schema", Required: true}) || !slices.Equal(findPlanNode(got.Plan.Nodes, "b").ExpectedOutputs, []string{"API schema"}) || len(findPlanNode(got.Plan.Nodes, "d").DependsOn) != 2 {
		t.Fatalf("edges = %+v", got.Plan.Edges)
	}
	// The input cannot disappear without the step that needs it knowing.
	for _, e := range []PlanEdit{
		{Op: "remove", NodeID: "b"}, {Op: "set_dependencies", NodeID: "d", DependsOn: []string{"c"}},
		{Op: "edit", NodeID: "b", Step: &ActivationStep{ExpectedOutputs: []string{"other"}}}, {Op: "skip", NodeID: "b"},
	} {
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{e}})
		wantCode(t, err, "missing_input")
	}
}
