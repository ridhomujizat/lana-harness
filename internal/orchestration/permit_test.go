package orchestration

import (
	"strings"
	"sync"
	"testing"
)

// Whatever ends a permission can be read in the new question, and nothing else
// ends it. Otherwise the owner would answer the same words twice.
func TestPermitHoldsWhatTheQuestionSays(t *testing.T) {
	plan := func(made bool) Task {
		task := Task{Scope: Scope{Kind: ScopeProject}}
		research, copyStep, publish := workStep("research"), workStep("copy", "research"), externalStep("publish", "copy", "design")
		copyStep.Contracts, copyStep.ExpectedOutputs = []string{"Brief"}, []string{"Copy", "Notes"}
		task.Plan = Plan{Nodes: []PlanNode{research, copyStep, publish, workStep("design"), workStep("other")}, Edges: []PlanEdge{{From: "copy", To: "publish", Kind: EdgeInput, ArtifactName: "Copy"}}}
		task.writeContract("Brief", "public", task.CreatedAt)
		if made {
			for _, id := range []string{"research", "copy", "design"} {
				task.Plan.Nodes[findNodeIndex(task.Plan.Nodes, id)].State = NodePassed
				task.Attempts = append(task.Attempts, Attempt{ID: "try-" + id, NodeID: id, State: "completed"})
			}
			for _, name := range []string{"Copy", "Notes"} {
				task.newVersion(&Artifact{ID: name + "1", Name: name, ProducerNode: "copy", Digest: "sha256:1"}, task.CreatedAt)
			}
		}
		return task
	}
	node := func(id string, change func(*PlanNode)) func(*Task) {
		return func(v *Task) { change(&v.Plan.Nodes[findNodeIndex(v.Plan.Nodes, id)]) }
	}
	version := func(name string) func(*Task) {
		return func(v *Task) {
			v.newVersion(&Artifact{ID: name + "2", Name: name, ProducerNode: "copy", Digest: "sha256:2"}, v.CreatedAt)
		}
	}
	const planned, ready = 1, 2 // when the change counts
	for name, c := range map[string]struct {
		change func(*Task)
		counts int
	}{
		"goal":                     {node("publish", func(n *PlanNode) { n.Goal = "x" }), planned | ready},
		"instructions":             {node("publish", func(n *PlanNode) { n.Instructions = "x" }), planned | ready},
		"criteria":                 {node("publish", func(n *PlanNode) { n.AcceptanceCriteria = []string{"x"} }), planned | ready},
		"outputs":                  {node("publish", func(n *PlanNode) { n.ExpectedOutputs = []string{"x"} }), planned | ready},
		"dependency":               {node("publish", func(n *PlanNode) { n.DependsOn = []string{"copy"} }), planned | ready},
		"named output":             {func(v *Task) { v.Plan.Edges[0].ArtifactName = "Notes" }, planned | ready},
		"title of a source":        {node("copy", func(n *PlanNode) { n.Title = "x" }), planned},
		"goal of a source":         {node("copy", func(n *PlanNode) { n.Goal = "x" }), planned},
		"instructions of a source": {node("copy", func(n *PlanNode) { n.Instructions = "x" }), planned},
		"criteria of a source":     {node("copy", func(n *PlanNode) { n.AcceptanceCriteria = []string{"x"} }), planned},
		"outputs of a source":      {node("copy", func(n *PlanNode) { n.ExpectedOutputs = []string{"Copy"} }), planned},
		"contract of a source":     {func(v *Task) { v.writeContract("Brief", "internal", v.CreatedAt) }, planned},
		"source of a source":       {node("copy", func(n *PlanNode) { n.DependsOn = []string{"other"} }), planned},
		"goal further back":        {node("research", func(n *PlanNode) { n.Goal = "x" }), planned},
		"a source with the same title": {func(v *Task) {
			v.Plan.Nodes[4].Title = "DESIGN"
			v.Plan.Nodes[2].DependsOn = []string{"copy", "other"}
		}, planned | ready},
		"new content":      {version("Copy"), ready},
		"content not used": {version("Notes"), 0},
		"another run": {func(v *Task) {
			v.Attempts = append(v.Attempts, Attempt{ID: "again", NodeID: "design", State: "completed"})
		}, ready},
		"another branch":     {node("other", func(n *PlanNode) { n.Goal = "x" }), 0},
		"agent of a source":  {node("copy", func(n *PlanNode) { n.Assignee, n.Effort = "x", "high" }), 0},
		"case of an output":  {func(v *Task) { v.Plan.Edges[0].ArtifactName = "copy" }, 0},
		"order of the steps": {node("publish", func(n *PlanNode) { n.DependsOn = []string{"design", "copy"} }), 0},
	} {
		for when, made := range map[int]bool{planned: false, ready: true} {
			task := plan(made)
			publish := func() PlanNode { return findPlanNodeByID(task.Plan, "publish") }
			allowed, text := task.permit(publish()), task.externalAction(publish())
			if counts, over := task.checkPermit(publish(), allowed); !counts || over {
				t.Fatal("a new permit does not count")
			}
			c.change(&task)
			counts, _ := task.checkPermit(publish(), allowed)
			if want := c.counts&when == 0; counts != want {
				t.Errorf("%s, inputs made %v: the permit counts %v, want %v", name, made, counts, want)
			}
			if now := task.externalAction(publish()); !counts && now == text {
				t.Errorf("%s, inputs made %v: the owner reads the same as before: %q", name, made, now)
			}
		}
	}
}

// chainRun writes research, then a copy from it. The copy waits for release.
func chainRun(t *testing.T, publish ...PlanNode) (g *graphRun, release func()) {
	hold := make(chan struct{})
	g = newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		switch r.NodeID {
		case "copy":
			<-hold
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"Copy","summary":"public copy"},{"name":"Notes","summary":"notes"}]}`)}, nil
		case "research":
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"Facts","summary":"public facts"}]}`)}, nil
		}
		return passed(r)
	})
	release = sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	g.ownerChose(t, "worker")
	copyStep, edges := workStep("copy", "research"), []PlanEdge{}
	copyStep.ExpectedOutputs = []string{"Copy", "Notes"}
	if len(publish) > 0 {
		edges = append(edges, PlanEdge{From: "copy", To: "publish", Kind: EdgeInput, ArtifactName: "Copy"})
	}
	g.start(t, append([]PlanNode{workStep("research"), copyStep, workStep("other")}, publish...), edges...)
	g.waitPassed(t, "research", 1)
	return g, release
}

func swapped(step, name string) TaskActionRequest {
	return TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: name, ProducerNode: step, Kind: "text", Summary: "internal draft"}}
}

var proposedPublish = TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "copy", Step: &ActivationStep{ID: "publish", Title: "Publish", Goal: "Publish the copy", External: true, Inputs: []StepInput{{Step: "copy", Name: "Copy"}}}}}}

// Lana picks the agent and the laptop of a step when it starts. A proposal from
// before that still sees the finished step, and does not take it for a changed one.
func TestProposalFromBeforeAStepStarted(t *testing.T) {
	hold := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "research" {
			<-hold
		}
		if r.NodeID == "copy" {
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"Copy","summary":"public copy"}]}`)}, nil
		}
		return passed(r)
	})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	g.ownerChose(t, "worker")
	copyStep := workStep("copy", "research")
	copyStep.Assignee, copyStep.ProfileID, copyStep.ExpectedOutputs = "", "", []string{"Copy"}
	g.start(t, []PlanNode{workStep("research"), copyStep})
	g.as(t, "lana", proposedPublish)
	release()
	g.waitPassed(t, "copy", 1)
	d := pendingOf(g.as(t, "lana", swapped("copy", "Copy")), planChangeKind)
	if d == nil || !strings.Contains(d.Reason, `Copy (version 2) of "copy"`) || strings.Contains(d.Reason, "still have to make") {
		t.Fatalf("the owner reads %+v", d)
	}
	// One approval is enough, and the finished step does not run again.
	v := g.resolve(t, planChangeKind, "approve")
	if again := pendingOf(v, planChangeKind); again != nil {
		t.Fatalf("the owner has to approve again: %s", again.Reason)
	}
	g.waitPassed(t, "publish", 1)
	if n := g.count("copy"); n != 1 {
		t.Fatalf("the copy ran %d times", n)
	}
}

// An open proposal follows what happens to the inputs of the step that it adds.
// What does not matter for them, and a step that just finishes, keep it.
func TestOpenProposalFollowsItsInputs(t *testing.T) {
	for name, c := range map[string]struct {
		act   func(g *graphRun, release func())
		reads string // in the new question; empty keeps the question
	}{
		"the copy is swapped": {func(g *graphRun, release func()) {
			release()
			g.waitPassed(t, "copy", 1)
			g.as(t, "lana", swapped("copy", "Copy"))
		}, `Copy (version 2) of "copy"`},
		"the facts are swapped": {func(g *graphRun, _ func()) { g.as(t, "lana", swapped("research", "Facts")) }, "Facts version 2"},
		"the copy is finished": {func(g *graphRun, release func()) {
			release()
			g.waitPassed(t, "copy", 1)
		}, ""},
		"other notes": {func(g *graphRun, release func()) {
			release()
			g.waitPassed(t, "copy", 1)
			g.as(t, "lana", swapped("copy", "Notes"))
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			g, release := chainRun(t)
			old := *pendingOf(g.as(t, "lana", proposedPublish), planChangeKind)
			c.act(g, release)
			v := g.wait(t, func(Task) bool { return true })
			d := pendingOf(v, planChangeKind)
			if d == nil || (d.ID == old.ID) != (c.reads == "") || !strings.Contains(d.Reason, c.reads) {
				t.Fatalf("the owner reads %+v", d)
			}
			if d.ID != old.ID {
				if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old.ID, Response: "approve"}); err == nil {
					t.Fatal("the answer to the earlier question was accepted")
				}
			}
			release()
			g.resolve(t, planChangeKind, "approve")
			v = g.wait(t, func(v Task) bool { return over(v) || pendingOf(v, "publish_approval") != nil })
			if ask := pendingOf(v, "publish_approval"); c.reads == "" && (ask != nil || g.count("publish") != 1 || g.count("copy") != 1) {
				t.Fatalf("published %d times, copied %d times, %s %q, steps %+v, decisions %+v", g.count("publish"), g.count("copy"), v.State, v.Reason, v.Plan.Nodes, v.Decisions)
			}
		})
	}
}

// The owner allowed what the plan makes of the facts, not what somebody puts in
// their place before the copy is written.
func TestSwappedSourceOfASourceAsksAgain(t *testing.T) {
	g, release := chainRun(t, allowedStep("publish", "copy"))
	g.as(t, "lana", swapped("research", "Facts"))
	release()
	v := g.wait(t, func(v Task) bool { return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil })
	if g.count("publish") > 0 || !strings.Contains(pendingOf(v, "publish_approval").Reason, `Works from: Copy (version `) {
		t.Fatalf("published %d times, decisions %+v", g.count("publish"), v.Decisions)
	}
}

// A plan can come up for approval when its inputs are there already.
func TestPlanApprovalHoldsTheContentThatIsThere(t *testing.T) {
	g, release := chainRun(t, externalStep("publish", "copy"))
	release()
	g.wait(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
	g.change(t, func(v *Task) {
		v.Decisions, v.State = nil, TaskNeedsInput
		var events []Event
		v.askPlanApproval(v.Scope, nil, &events, v.CreatedAt, "", 0)
	})
	v := g.as(t, "lana", swapped("copy", "Notes"))
	old := *pendingOf(v, "plan_approval")
	if !strings.Contains(old.Reason, `Copy (version 1) of "copy"`) {
		t.Fatalf("the owner reads %q", old.Reason)
	}
	v = g.as(t, "lana", swapped("copy", "Copy"))
	if d := pendingOf(v, "plan_approval"); d.ID == old.ID || !strings.Contains(d.Reason, `Copy (version 2) of "copy"`) {
		t.Fatalf("the owner still reads %q", d.Reason)
	}
}
