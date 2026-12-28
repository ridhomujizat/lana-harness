package orchestration

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// save stores a changed task as the next revision.
func save(t *testing.T, s *Service, task *Task) {
	t.Helper()
	task.Revision++
	if _, err := s.store.SaveTask(t.Context(), *task, task.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
}

// cancelPeer is a laptop that cannot be told to stop until it is back.
type cancelPeer struct {
	*lostPeer
	mu      sync.Mutex
	cancels int
	back    bool
	unknown bool // it never got the step
}

func (p *cancelPeer) Cancel(_ context.Context, _ string, r RemoteCancelRequest) (RemoteAttemptReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancels++
	if p.unknown {
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	if !p.back {
		return RemoteAttemptReceipt{}, ErrDeviceOffline
	}
	return RemoteAttemptReceipt{AttemptID: r.AttemptID, State: "canceled", Generation: r.Generation}, nil
}

// The step ran on a laptop that went away. A stop, or an edit of the step, waits
// until that laptop confirmed it. Only then may another worker start.
func TestStopOnALostLaptopNeverStartsASecondWriter(t *testing.T) {
	for _, how := range []string{"stop", "edit", "whole plan"} {
		t.Run(how, func(t *testing.T) {
			quickTransport(t, time.Millisecond)
			grace := pauseGrace
			pauseGrace = 20 * time.Millisecond
			t.Cleanup(func() { pauseGrace = grace })
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
			p := &cancelPeer{lostPeer: &lostPeer{arrives: true}}
			g.SetPeerTransport(p, g.LocalDeviceID())
			if _, err := g.PatchSettings(t.Context(), g.scope, "owner", SettingsPatch{DeviceMappings: &[]DeviceWorkspaceMapping{{DeviceID: "there", WorkspacePath: "/work"}}}); err != nil {
				t.Fatal(err)
			}
			far := workStep("far")
			far.DeviceID = "there"
			g.start(t, []PlanNode{far})
			v := g.wait(t, func(v Task) bool { a := attemptsOf(v, "far"); return len(a) == 1 && a[0].Disconnected })
			switch how {
			case "stop":
				got := g.as(t, "owner", TaskActionRequest{Action: "stop_attempt", NodeID: "far"})
				if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: lastDecision(t, got, stepStopped).ID, Response: "retry"}); err != nil {
					t.Fatal(err)
				}
			case "edit":
				g.as(t, "owner", TaskActionRequest{Action: "revise_plan", Steps: []ActivationStep{{ID: "far", Goal: "something else"}}})
			case "whole plan":
				plan := cloneJSON(v.Plan)
				plan.Nodes[0].Goal = "something else"
				g.as(t, "owner", TaskActionRequest{Action: "revise_plan", Plan: &plan})
			}
			for range 3 {
				g.Tick(t.Context())
				time.Sleep(40 * time.Millisecond)
			}
			v, _ = g.GetTask(t.Context(), g.scope, "task")
			p.mu.Lock()
			cancels := p.cancels
			p.back = true
			p.mu.Unlock()
			if a := attemptsOf(v, "far"); p.sent() != 1 || cancels < 2 || a[0].State != "canceling" {
				t.Fatalf("sent %d, asked to stop %d times, attempt %s", p.sent(), cancels, a[0].State)
			}
			p.set(func() { p.offline = false })
			waitForTaskState(t, g.Service, g.scope, "task", func(v Task) bool {
				g.Tick(t.Context())
				return len(attemptsOf(v, "far")) == 2
			})
			if p.sent() != 2 {
				t.Fatalf("sent %d", p.sent())
			}
		})
	}
}

// The dispatch got lost on its way, so nothing runs there and the step can go on.
func TestStopOfAStepThatNeverArrived(t *testing.T) {
	quickTransport(t, time.Hour)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	p := &cancelPeer{lostPeer: &lostPeer{}, unknown: true}
	g.SetPeerTransport(p, g.LocalDeviceID())
	if _, err := g.PatchSettings(t.Context(), g.scope, "owner", SettingsPatch{DeviceMappings: &[]DeviceWorkspaceMapping{{DeviceID: "there", WorkspacePath: "/work"}}}); err != nil {
		t.Fatal(err)
	}
	far := workStep("far")
	far.DeviceID = "there"
	g.start(t, []PlanNode{far})
	g.wait(t, func(v Task) bool { a := attemptsOf(v, "far"); return len(a) == 1 && a[0].Disconnected })
	got := g.as(t, "owner", TaskActionRequest{Action: "stop_attempt", NodeID: "far"})
	if a := attemptsOf(got, "far"); a[0].State != "canceled" {
		t.Fatalf("attempt %s", a[0].State)
	}
}

// A stop here is over at once, and a late result of the stopped worker does not
// count for the changed step.
func TestLocalStopIsConfirmedAtOnce(t *testing.T) {
	for _, how := range []string{"stop", "edit"} {
		t.Run(how, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				if try == 1 {
					select {}
				}
				return passed(r)
			})
			g.start(t, []PlanNode{workStep("a")})
			g.wait(t, func(Task) bool { return g.count("a") == 1 })
			time.Sleep(50 * time.Millisecond)
			req := TaskActionRequest{Action: "stop_attempt", NodeID: "a"}
			if how == "edit" {
				req = TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "a", Step: &ActivationStep{Goal: "another way"}}}}
			}
			start := time.Now()
			got := g.as(t, "owner", req)
			if a := attemptsOf(got, "a")[0]; a.State != "canceled" || a.Error != "stopped by owner" || time.Since(start) > 2*time.Second {
				t.Fatalf("attempt %s %q after %s", a.State, a.Error, time.Since(start))
			}
			if how == "stop" {
				if d := lastDecision(t, got, stepStopped); nodeState(got, "a") != NodeNeedsInput || d.Status != "pending" {
					t.Fatalf("a is %s, %+v", nodeState(got, "a"), got.Decisions)
				}
				return
			}
			if done := g.wait(t, over); done.State != TaskDone || g.count("a") != 2 || g.request("a", 1).Goal != "another way" {
				t.Fatalf("%s, a ran %d times", done.State, g.count("a"))
			}
		})
	}
}

// uncertain is a diamond whose step c may or may not have published.
func uncertain(t *testing.T) (*Service, Scope, Task) {
	s, scope, task := diamond(t)
	c := &task.Plan.Nodes[2]
	c.State, c.SideEffectRisk = NodeNeedsInput, true
	task.Attempts[1].State = "uncertain"
	task.Decisions = []Decision{{ID: "q", TaskID: "task", NodeID: "c", AttemptID: "att-c", Kind: "reconcile_uncertain", Status: "pending", Choices: []string{"approve", "retry", "cancel"}}}
	task.PlanHistory = []PlanChange{{Revision: 1, Actor: "owner", Changed: []string{"c"}, Before: []PlanNode{func() PlanNode { d := c.definition(); d.Goal = "an older c"; return d }()}}}
	save(t, s, &task)
	return s, scope, task
}

func TestAnUncertainExternalStepCannotBeEdited(t *testing.T) {
	for name, req := range map[string]TaskActionRequest{
		"steps":     {Action: "revise_plan", Steps: []ActivationStep{{ID: "c", Goal: "do c, reworded", External: true}}},
		"edit":      {Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "c", Step: &ActivationStep{Goal: "other"}}}},
		"reassign":  {Action: "edit_plan", Edits: []PlanEdit{{Op: "set_dependencies", NodeID: "c", DependsOn: []string{}}}},
		"skip":      {Action: "edit_plan", Edits: []PlanEdit{{Op: "skip", NodeID: "c"}}},
		"skip step": {Action: "skip", NodeID: "c", Reason: "no"},
		"remove":    {Action: "edit_plan", Edits: []PlanEdit{{Op: "remove", NodeID: "c"}}},
		"restore":   {Action: "restore_plan", PlanRevision: 0},
	} {
		for _, actor := range []string{"lana", "owner"} {
			t.Run(name+" by "+actor, func(t *testing.T) {
				s, scope, task := uncertain(t)
				_, err := s.PreviewTaskAction(t.Context(), scope, task.ID, actor, req)
				wantCode(t, err, "outcome_unknown")
				_, err = s.PerformTaskAction(t.Context(), scope, task.ID, actor, req)
				wantCode(t, err, "outcome_unknown")
			})
		}
	}
	// Other steps can change, also the one before it. It keeps waiting.
	s, scope, task := uncertain(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "a", Step: &ActivationStep{Goal: "another a"}}}})
	if err != nil || nodeState(got, "a") != NodePending || nodeState(got, "c") != NodeNeedsInput || !hasPendingDecision(got.Decisions, "reconcile_uncertain") {
		t.Fatalf("a %s, c %s, %v", nodeState(got, "a"), nodeState(got, "c"), err)
	}
}

func TestStoppingAnExternalStepAsksWhatHappened(t *testing.T) {
	for name, req := range map[string]TaskActionRequest{
		"stop": {Action: "stop_attempt", NodeID: "c"},
		"edit": {Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "c", Step: &ActivationStep{Goal: "other"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task := diamond(t)
			task.Plan.Nodes[2].SideEffectRisk = true
			save(t, s, &task)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
			if err != nil {
				t.Fatal(err)
			}
			d := lastDecision(t, got, "reconcile_uncertain")
			if len(got.Decisions) != 1 || d.AttemptID != "att-c" || !slices.Equal(d.Choices, []string{"approve", "retry", "cancel"}) || strings.Contains(d.Reason, "pause") {
				t.Fatalf("decisions = %+v", got.Decisions)
			}
			if a := planRevisionAttempt(got.Attempts, "att-c"); a.State != "uncertain" || nodeState(got, "c") != NodeNeedsInput {
				t.Fatalf("attempt %s, step %s", a.State, nodeState(got, "c"))
			}
			if ready, _ := EvaluateNodeReadiness(got, "c", nil); ready {
				t.Fatal("the step could run again")
			}
		})
	}
	s, scope, task := diamond(t)
	task.Plan.Nodes[2].SideEffectRisk = true
	save(t, s, &task)
	_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "skip", NodeID: "c"}}})
	wantCode(t, err, "outcome_unknown")
}

// The owner's skip is a plan change like every other one.
func TestOwnerSkipGoesThroughThePlanChange(t *testing.T) {
	s, scope, task := diamond(t)
	req := TaskActionRequest{Action: "skip", NodeID: "b", Reason: "not needed", RuleID: "r1"}
	prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil || prev.Impact == nil || !slices.Equal(refIDs(prev.Impact.Changed), []string{"b"}) {
		t.Fatalf("preview = %+v, %v", prev.Impact, err)
	}
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	if b := findPlanNode(got.Plan.Nodes, "b"); b.State != NodeSkipped || b.Reason != "not needed" || b.RuleID != "r1" || got.PlanRevision != 2 || len(got.PlanHistory) != 1 {
		t.Fatalf("b = %+v, plan %d, history %d", b, got.PlanRevision, len(got.PlanHistory))
	}
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "skip", NodeID: "c"})
	wantCode(t, err, "invalid_request")

	s, scope, task = diamond(t)
	task.Plan.Nodes[1].ExpectedOutputs = []string{"api"}
	task.Plan.Edges = append(task.Plan.Edges, PlanEdge{From: "b", To: "d", Kind: EdgeInput, ArtifactName: "api"})
	save(t, s, &task)
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "skip", NodeID: "b", Reason: "x"})
	wantCode(t, err, "missing_input")
}

func TestQuietFieldsOfAStepCanChange(t *testing.T) {
	s, scope, task := diamond(t)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "d", Step: &ActivationStep{External: true}}}})
	if err != nil || !findPlanNode(got.Plan.Nodes, "d").SideEffectRisk || !strings.Contains(got.PlanHistory[0].Summary, `"d"`) {
		t.Fatalf("d = %+v, %v", findPlanNode(got.Plan.Nodes, "d"), err)
	}
	plan := cloneJSON(got.Plan)
	plan.Nodes[0].RetryLimit = 3
	plan.Nodes[1].AcceptanceCriteria = []string{"fast"}
	req := TaskActionRequest{Action: "revise_plan", Plan: &plan}
	prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	notes := map[string]string{}
	for _, r := range prev.Impact.Changed {
		notes[r.ID] = r.Note
	}
	if len(notes) != 2 || notes["a"] != "retry limit" || notes["b"] != "criteria" {
		t.Fatalf("changed = %v", notes)
	}
	got, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	// Another limit is no reason to do finished work again.
	if h := got.PlanHistory[1]; !slices.Equal(h.Changed, []string{"a", "b"}) || nodeState(got, "a") != NodePassed || nodeState(got, "c") != NodeRunning {
		t.Fatalf("history %+v, a %s, c %s", h, nodeState(got, "a"), nodeState(got, "c"))
	}
}

// Nothing leaves the project before the owner allowed that step.
func TestAnExternalStepWaitsForTheOwner(t *testing.T) {
	work := func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return fileStep(r, r.NodeID, done(r.NodeID)) }
	draft := func(more map[string]any) map[string]any {
		return map[string]any{"steps": []any{draftStep("text", nil), draftStep("publish", map[string]any{"depends_on": []string{"text"}, "external": true}), draftStep("notes", more)}}
	}
	t.Run("auto asks once", func(t *testing.T) {
		sc := startScenario(t, t.TempDir(), "Prepare the launch", draft(nil), work)
		v := sc.until(t, func(v Task) bool {
			return pendingOf(v, "publish_approval") != nil && nodeState(v, "notes") == NodePassed
		})
		d := pendingOf(v, "publish_approval")
		if sc.count("publish") != 0 || d.NodeID != "publish" || !slices.Equal(d.Choices, []string{"approve", "cancel"}) || !strings.Contains(d.Reason, "PUBLISH") {
			t.Fatalf("published %d times, %+v", sc.count("publish"), d)
		}
		sc.restart(t)
		sc.Tick(t.Context())
		if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "agent:lana", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err == nil {
			t.Fatal("an agent allowed it")
		}
		if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err != nil {
			t.Fatal(err)
		}
		got := sc.until(t, over)
		asked := 0
		for _, d := range got.Decisions {
			if d.Kind == "publish_approval" {
				asked++
			}
		}
		if got.State != TaskDone || sc.count("publish") != 1 || asked != 1 {
			t.Fatalf("%s %q, published %d times, asked %d times", got.State, got.Reason, sc.count("publish"), asked)
		}
	})
	t.Run("skip instead", func(t *testing.T) {
		sc := startScenario(t, t.TempDir(), "Prepare the launch", draft(nil), work)
		sc.until(t, func(v Task) bool {
			return pendingOf(v, "publish_approval") != nil && nodeState(v, "notes") == NodePassed
		})
		if _, err := sc.PerformTaskAction(t.Context(), sc.scope, sc.id, "owner", TaskActionRequest{Action: "skip", NodeID: "publish", Reason: "not now"}); err != nil {
			t.Fatal(err)
		}
		if got := sc.until(t, over); got.State != TaskDone || sc.count("publish") != 0 {
			t.Fatalf("%s %q, published %d times", got.State, got.Reason, sc.count("publish"))
		}
	})
	// Someone else's words need their own approval, and the owner's own do not.
	t.Run("who wrote it", func(t *testing.T) {
		n := workStep("p")
		n.SideEffectRisk = true
		task := Task{Scope: Scope{Kind: ScopeProject}, Plan: Plan{Nodes: []PlanNode{n}}}
		if task.externalAllowed(task.Plan.Nodes[0]) {
			t.Fatal("allowed without the owner")
		}
		task.allowExternal(nil)
		if !task.externalAllowed(task.Plan.Nodes[0]) {
			t.Fatal("the owner's plan is not enough")
		}
		task.Plan.Nodes[0].Goal = "publish something else"
		if task.externalAllowed(task.Plan.Nodes[0]) {
			t.Fatal("another text kept the approval")
		}
		if d := task.Plan.Nodes[0].definition(); d.ExternalAllowed != "" {
			t.Fatal("a plan from outside can bring its own approval")
		}
	})
	t.Run("agent edit after the owner added it", func(t *testing.T) {
		s, scope, task := diamond(t)
		got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "d", Step: &ActivationStep{ID: "p", Title: "Post it", Goal: "post it", External: true}}}})
		if err != nil || !got.externalAllowed(findPlanNode(got.Plan.Nodes, "p")) {
			t.Fatalf("the owner's own step is not allowed, %v", err)
		}
		got, err = s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "p", Step: &ActivationStep{Goal: "post something else"}}}})
		if err != nil || got.externalAllowed(findPlanNode(got.Plan.Nodes, "p")) {
			t.Fatalf("the agent's text is allowed, %v", err)
		}
	})
	// An agent cannot use an earlier approval for another step.
	t.Run("approved step before it", func(t *testing.T) {
		p, q := workStep("p", "a"), workStep("q")
		p.SideEffectRisk, q.SideEffectRisk = true, true
		task := Task{Scope: Scope{Kind: ScopeProject}, Plan: Plan{Nodes: []PlanNode{workStep("a"), p, q}}}
		task.allowAnswered(Decision{Kind: "gate_approval", NodeID: "a"})
		task.Plan.Nodes[2].DependsOn = []string{"a"}
		if !task.externalAllowed(task.Plan.Nodes[1]) || task.externalAllowed(task.Plan.Nodes[2]) {
			t.Fatalf("steps = %+v", task.Plan.Nodes)
		}
	})
	// Full auto works within what the owner allowed. It allows nothing itself.
	t.Run("full auto", func(t *testing.T) {
		l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyFullAuto}, func(int, ExecutionRequest) string { return draftText(t, draft(nil)) })
		l.until(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
		if l.count("publish") != 0 {
			t.Fatal("published without the owner")
		}
	})
	t.Run("plan approval covers it", func(t *testing.T) {
		l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyAskFirst}, func(int, ExecutionRequest) string { return draftText(t, draft(nil)) })
		l.answer(t, "plan_approval", "approve")
		v := l.until(t, func(v Task) bool { return nodeState(v, "publish") == NodePassed })
		if pendingOf(v, "publish_approval") != nil {
			t.Fatal("asked twice")
		}
	})
	t.Run("later part", func(t *testing.T) {
		l := startLeadRun(t, CreateTaskRequest{}, func(n int, _ ExecutionRequest) string {
			if n == 1 {
				return draftText(t, map[string]any{"steps": []any{draftStep("look", nil)}, "refine_after": []string{"look"}})
			}
			return draftText(t, map[string]any{"steps": []any{draftStep("publish", map[string]any{"external": true})}})
		})
		v := l.until(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
		if l.count("publish") != 0 || nodeState(v, "publish") != NodePending {
			t.Fatalf("published %d times", l.count("publish"))
		}
	})
}

// A lead that gives the same work another name comes to the owner. A plan that
// really grows does not, see TestPlanGrowsOverSeveralDrafts.
func TestALeadCannotPlanWithoutEnd(t *testing.T) {
	t.Run("same titles and files", func(t *testing.T) {
		l := startLeadWork(t, CreateTaskRequest{}, func(n int, _ ExecutionRequest) string {
			id := fmt.Sprint("look-", n)
			return draftText(t, map[string]any{"steps": []any{draftStep(id, map[string]any{"title": "Look", "scope_paths": []string{"look.txt"}, "goal": fmt.Sprint("look again in way ", n)})}, "refine_after": []string{id}})
		}, func(r ExecutionRequest) (string, string) { return "look.txt", r.Goal })
		v := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, planChangeKind) || workDone(v) > 6 })
		if d := pendingOf(v, planChangeKind); d == nil || workDone(v) != 1 || !strings.Contains(d.Reason, "repeats") {
			t.Fatalf("%d steps, decisions %+v", workDone(v), v.Decisions)
		}
		// The owner may allow it, and is asked again about the next one.
		first := pendingOf(v, planChangeKind).ID
		l.answer(t, planChangeKind, "approve")
		v = l.until(t, func(v Task) bool { d := pendingOf(v, planChangeKind); return d != nil && d.ID != first })
		if workDone(v) != 2 {
			t.Fatalf("%d steps", workDone(v))
		}
		l.answer(t, planChangeKind, "reject")
		l.until(t, over)
	})
	t.Run("new words, same files", func(t *testing.T) {
		l := startLeadWork(t, CreateTaskRequest{}, func(n int, _ ExecutionRequest) string {
			return draftText(t, map[string]any{"steps": []any{draftStep(fmt.Sprint("s", n), map[string]any{"title": fmt.Sprint("Angle ", n), "scope_paths": []string{"look.txt"}, "goal": fmt.Sprint("angle ", n)})}, "refine_after": []string{fmt.Sprint("s", n)}})
		}, func(r ExecutionRequest) (string, string) { return "look.txt", r.Goal })
		v := l.until(t, func(v Task) bool { return hasPendingDecision(v.Decisions, planChangeKind) || workDone(v) > 8 })
		if d := pendingOf(v, planChangeKind); d == nil || workDone(v) != 1+maxQuietParts || !strings.Contains(d.Reason, "nothing new") {
			t.Fatalf("%d steps, decisions %+v", workDone(v), v.Decisions)
		}
	})
}
