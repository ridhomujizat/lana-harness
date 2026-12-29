package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func externalStep(id string, deps ...string) PlanNode {
	n := workStep(id, deps...)
	n.SideEffectRisk = true
	return n
}

func allowedStep(id string, deps ...string) PlanNode {
	return allowed(externalStep(id, deps...))
}

// allowed marks a step that the owner allowed with the plan. saveReviewB puts
// the permission in, because that depends on the steps before it.
func allowed(n PlanNode) PlanNode {
	n.ExternalAllowed = "with the plan"
	return n
}

func (t *Task) allowMarked() {
	for id, permit := range t.planPermits() {
		if n := &t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, id)]; n.ExternalAllowed == "with the plan" {
			n.ExternalAllowed = permit
		}
	}
}

func (g *graphRun) resolve(t *testing.T, kind, answer string) Task {
	t.Helper()
	v := g.wait(t, func(v Task) bool { return pendingOf(v, kind) != nil })
	got, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: pendingOf(v, kind).ID, Response: answer})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// settle gives the scheduler every chance to start something that it must not.
func (g *graphRun) settle(t *testing.T) {
	t.Helper()
	for range 3 {
		g.Tick(t.Context())
		g.DispatchReadyNodes(t.Context(), g.scope, "task")
		time.Sleep(20 * time.Millisecond)
	}
}

func contractEdit(text string) TaskActionRequest {
	return TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "contract", Contract: &PlanContract{Name: "Campaign", Text: text}}}}
}

// A contract changes while the campaign is being published. The publishing is
// done, so Lana asks what to do and never publishes again by itself.
func TestPublishingIsNotRepeatedWhenItsInputChanged(t *testing.T) {
	publishing := func(t *testing.T) *graphRun {
		ready, posted := make(chan struct{}), make(chan struct{})
		g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
			switch {
			case r.NodeID == "campaign":
				<-ready
			case r.NodeID == "publish" && try == 1:
				<-posted
			}
			return passed(r)
		})
		g.start(t, []PlanNode{workStep("campaign"), allowedStep("publish", "campaign"), workStep("report", "publish")})
		g.as(t, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{
			{Op: "contract", Contract: &PlanContract{Name: "Campaign", Text: "version one"}},
			{Op: "edit", NodeID: "publish", Step: &ActivationStep{Contracts: []string{"Campaign"}}},
		}})
		close(ready)
		g.resolve(t, "publish_approval", "approve")
		g.wait(t, func(Task) bool { return g.count("publish") == 1 })
		g.as(t, "owner", contractEdit("version two"))
		close(posted)
		v := g.wait(t, func(v Task) bool { return g.count("publish") > 1 || pendingOf(v, "reconcile_uncertain") != nil })
		g.settle(t)
		if g.count("publish") != 1 || g.count("report") != 0 {
			t.Fatalf("published %d times, report ran %d times", g.count("publish"), g.count("report"))
		}
		if d := pendingOf(v, "reconcile_uncertain"); !strings.Contains(d.Reason, "Campaign") || d.AttemptID == "" || !slices.Equal(d.Choices, []string{"approve", "retry", "cancel"}) {
			t.Fatalf("the owner reads %q with %v", d.Reason, d.Choices)
		}
		return g
	}
	t.Run("keep", func(t *testing.T) {
		g := publishing(t)
		g.resolve(t, "reconcile_uncertain", "approve")
		got := g.wait(t, over)
		g.settle(t)
		if got.State != TaskDone || g.count("publish") != 1 || g.count("report") != 1 {
			t.Fatalf("%s %q, published %d times", got.State, got.Reason, g.count("publish"))
		}
	})
	t.Run("again", func(t *testing.T) {
		g := publishing(t)
		g.resolve(t, "reconcile_uncertain", "retry")
		got := g.wait(t, over)
		g.settle(t)
		if got.State != TaskDone || g.count("publish") != 2 || g.count("report") != 1 {
			t.Fatalf("%s %q, published %d times", got.State, got.Reason, g.count("publish"))
		}
		if !strings.Contains(g.request("publish", 1).Instructions, "version two") {
			t.Fatal("the second publishing did not get the new contract")
		}
	})
}

// The same change can meet a lost answer. One reply of the owner settles both.
func TestConfirmedPublishingIsSettledOnce(t *testing.T) {
	ready, posted := make(chan struct{}), make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "campaign" {
			<-ready
		}
		if r.NodeID == "publish" {
			<-posted
			return ExecutionStatus{State: "failed", Error: "unexpected EOF"}, nil
		}
		return passed(r)
	})
	g.start(t, []PlanNode{workStep("campaign"), allowedStep("publish", "campaign")})
	g.as(t, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{
		{Op: "contract", Contract: &PlanContract{Name: "Campaign", Text: "version one"}},
		{Op: "edit", NodeID: "publish", Step: &ActivationStep{Contracts: []string{"Campaign"}}},
	}})
	close(ready)
	g.resolve(t, "publish_approval", "approve")
	g.wait(t, func(Task) bool { return g.count("publish") == 1 })
	g.as(t, "owner", contractEdit("version two"))
	close(posted)
	g.resolve(t, "reconcile_uncertain", "approve")
	got := g.wait(t, over)
	g.settle(t)
	if got.State != TaskDone || g.count("publish") != 1 {
		t.Fatalf("%s %q, published %d times, decisions %+v", got.State, got.Reason, g.count("publish"), got.Decisions)
	}
}

// Whatever puts a published step back, the owner answers before it acts again.
func TestNothingRepeatsAnExternalStepByItself(t *testing.T) {
	for _, state := range []string{"completed", "failed", "uncertain", "canceled", "superseded"} {
		t.Run(state, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
			publish := allowedStep("publish")
			publish.State = NodeSkipped
			release := make(chan struct{})
			hold := workStep("hold")
			g.adapters.Register(g.adapter("worker", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				if r.NodeID == "hold" {
					<-release
				}
				return passed(r)
			}))
			g.start(t, []PlanNode{publish, hold})
			g.wait(t, func(Task) bool { return g.count("hold") == 1 })
			g.change(t, func(v *Task) {
				now := time.Now().Add(-time.Minute)
				v.Attempts = append(v.Attempts, Attempt{ID: "first", TaskID: v.ID, NodeID: "publish", State: state, PlanRevision: v.PlanRevision, StartedAt: now, EndedAt: &now})
				v.Plan.Nodes[0].State = NodePending
			})
			g.settle(t)
			v := g.wait(t, func(v Task) bool { return pendingOf(v, "reconcile_uncertain") != nil })
			if g.count("publish") != 0 || len(v.Decisions) != 1 {
				t.Fatalf("published %d times more, decisions %+v", g.count("publish"), v.Decisions)
			}
			g.resolve(t, "reconcile_uncertain", "retry")
			close(release)
			g.wait(t, over)
			g.settle(t)
			if g.count("publish") != 1 {
				t.Fatalf("published %d times after the owner's answer", g.count("publish"))
			}
		})
	}
	// The owner reopens a failed task at the publishing itself.
	t.Run("reopened", func(t *testing.T) {
		g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
		g.start(t, []PlanNode{workStep("campaign"), allowedStep("publish", "campaign")})
		g.wait(t, over)
		g.change(t, func(v *Task) { v.State = TaskFailed })
		g.as(t, "owner", TaskActionRequest{Action: "reopen", NodeID: "publish", Reason: "another picture"})
		g.wait(t, func(v Task) bool { return g.count("publish") > 1 || pendingOf(v, "reconcile_uncertain") != nil })
		g.settle(t)
		if g.count("publish") != 1 {
			t.Fatalf("published %d times", g.count("publish"))
		}
		g.resolve(t, "reconcile_uncertain", "approve")
		if got := g.wait(t, over); got.State != TaskDone || g.count("publish") != 1 {
			t.Fatalf("%s %q, published %d times", got.State, got.Reason, g.count("publish"))
		}
	})
	// A worker that acted and then asked, or does not say, may have acted.
	t.Run("acted and asked", func(t *testing.T) {
		g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
			if r.NodeID == "publish" && try == 1 {
				return ExecutionStatus{State: "completed", Summary: "I posted it.\n```lana-question\n{\"question\":\"Also on LinkedIn?\"}\n```"}, nil
			}
			return passed(r)
		})
		g.start(t, []PlanNode{allowedStep("publish"), workStep("report", "publish")})
		g.resolve(t, workerQuestion, "no")
		g.wait(t, func(v Task) bool { return g.count("publish") > 1 || pendingOf(v, "reconcile_uncertain") != nil })
		g.resolve(t, "reconcile_uncertain", "approve")
		got := g.wait(t, over)
		if got.State != TaskDone || g.count("publish") != 1 || g.count("report") != 1 {
			t.Fatalf("%s %q, published %d times, report ran %d times, attempts %+v", got.State, got.Reason, g.count("publish"), g.count("report"), got.Attempts)
		}
	})
	// A step that only asked something has not acted, so its answer is enough.
	t.Run("asked first", func(t *testing.T) {
		g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
			if try == 1 {
				return ExecutionStatus{State: "completed", Summary: "```lana-question\n{\"question\":\"Which list gets the mail?\",\"acted\":false}\n```"}, nil
			}
			return passed(r)
		})
		g.start(t, []PlanNode{allowedStep("send")})
		g.resolve(t, workerQuestion, "the customers")
		got := g.wait(t, over)
		if got.State != TaskDone || g.count("send") != 2 {
			t.Fatalf("%s %q, sent %d times, decisions %+v", got.State, got.Reason, g.count("send"), got.Decisions)
		}
	})
}

// Approving the design allows no publishing and no mail. Each action has its
// own question that names it.
func TestApprovedStepAllowsNoExternalAction(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	design := workStep("design")
	design.Checks = []StageGate{{ID: "owner_design", Kind: "human_approval", Name: "Approve the design", Required: true}}
	publish, mail := externalStep("publish", "design"), externalStep("mail", "design")
	publish.Goal, mail.Goal = "Publish the campaign", "Send the mail to all customers"
	g.start(t, []PlanNode{design, publish, mail})
	g.resolve(t, "gate_approval", "approve")
	asked := func(v Task) (goals []string) {
		for _, d := range v.Decisions {
			if d.Kind == "publish_approval" && d.Status == "pending" {
				goals = append(goals, d.Reason)
			}
		}
		return goals
	}
	v := g.wait(t, func(v Task) bool { return g.count("publish")+g.count("mail") > 0 || len(asked(v)) == 2 })
	g.settle(t)
	if g.count("publish")+g.count("mail") != 0 {
		t.Fatalf("published %d times, sent %d mails", g.count("publish"), g.count("mail"))
	}
	if all := strings.Join(asked(v), "\n"); !strings.Contains(all, publish.Goal) || !strings.Contains(all, mail.Goal) {
		t.Fatalf("the owner reads %q", all)
	}
	for _, d := range v.Decisions {
		if d.NodeID == "publish" && d.Status == "pending" {
			if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	g.wait(t, func(v Task) bool { return nodeState(v, "publish") == NodePassed })
	g.settle(t)
	if g.count("publish") != 1 || g.count("mail") != 0 {
		t.Fatalf("published %d times, sent %d mails", g.count("publish"), g.count("mail"))
	}
}

// Who approves a plan reads which steps act outside the project. A change of the
// plan allows only the external steps that it names.
func TestPlanApprovalNamesTheExternalSteps(t *testing.T) {
	l := startLeadRun(t, CreateTaskRequest{Autonomy: AutonomyAskFirst}, func(int, ExecutionRequest) string {
		return draftText(t, map[string]any{"steps": []any{draftStep("copy", nil), draftStep("publish", map[string]any{"title": "Publish the campaign", "depends_on": []string{"copy"}, "external": true})}})
	})
	v := l.until(t, func(v Task) bool { return pendingOf(v, "plan_approval") != nil })
	if d := pendingOf(v, "plan_approval"); !strings.Contains(d.Reason, "allows them: \"Publish the campaign\"") || !strings.Contains(d.Reason, "Works from: the result of \"COPY\"") {
		t.Fatalf("the owner reads %q", d.Reason)
	}

	s, scope, task := diamond(t)
	task.Plan.Nodes[3].SideEffectRisk = true
	save(t, s, &task)
	d := task.Plan.Nodes[3].ID
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "a", Step: &ActivationStep{ID: "post", Title: "Post it", Goal: "post it", External: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	ask := pendingOf(got, planChangeKind)
	if ask == nil || !strings.Contains(ask.Reason, "Post it") {
		t.Fatalf("decisions = %+v", got.Decisions)
	}
	got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: ask.ID, Response: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.externalAllowed(findPlanNode(got.Plan.Nodes, "post")) {
		t.Fatal("the named step is not allowed")
	}
	if got.externalAllowed(findPlanNode(got.Plan.Nodes, d)) {
		t.Fatal("approving a change allowed another external step")
	}
}

// The owner's word that an action happened ends the question, also when a file
// or a check of the step is missing. Only the word can settle that.
func TestConfirmedActionIsNotAskedAgain(t *testing.T) {
	for name, set := range map[string]func(*PlanNode){
		"missing file": func(n *PlanNode) { n.ExpectedOutputs = []string{"receipt.json"} },
		"failed check": func(n *PlanNode) {
			n.Checks = []StageGate{{ID: "live", Kind: "automated_check", Name: "Is it live", Command: "false", Required: true}}
		},
		"file outside its scope": func(n *PlanNode) { n.ScopePaths = []string{"posts"} },
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				if r.NodeID == "publish" {
					if err := os.WriteFile(filepath.Join(r.WorktreePath, "stray.txt"), []byte("x"), 0o600); err != nil {
						t.Error(err)
					}
					if name == "file outside its scope" {
						putFile(t, filepath.Join(r.WorktreePath, "posts", "receipt.json"), "42")
						putFile(t, filepath.Join(r.WorktreePath, "README.md"), "changed by publish")
					}
					if name == "missing file" {
						return ExecutionStatus{}, fmt.Errorf("connection reset")
					}
				}
				if _, err := os.Stat(filepath.Join(r.WorktreePath, "stray.txt")); r.NodeID == "report" && name == "file outside its scope" && err == nil {
					t.Error("a file outside the scope went into the project")
				}
				if r.NodeID == "report" && name == "file outside its scope" {
					if got := readFile(t, filepath.Join(r.WorktreePath, "posts", "receipt.json")); got != "42" {
						t.Errorf("the next step got the receipt %q", got)
					}
					if got := readFile(t, filepath.Join(r.WorktreePath, "README.md")); got != "from before" {
						t.Errorf("README.md is %q", got)
					}
				}
				if r.NodeID == "before" {
					putFile(t, filepath.Join(r.WorktreePath, "README.md"), "from before")
				}
				return passed(r)
			})
			publish := workStep("publish")
			publish.SideEffectRisk = true
			set(&publish)
			publish = allowed(publish)
			publish.DependsOn = []string{"before"}
			g.startIn(t, initTempGitRepo(t), []PlanNode{workStep("before"), publish, workStep("report", "publish")})
			g.resolve(t, "reconcile_uncertain", "approve")
			got := g.wait(t, func(v Task) bool { return over(v) || pendingOf(v, "reconcile_uncertain") != nil })
			if got.State != TaskDone || g.count("publish") != 1 || g.count("report") != 1 {
				t.Fatalf("%s %q, published %d times, report ran %d times", got.State, got.Reason, g.count("publish"), g.count("report"))
			}
			if a := attemptsOf(got, "publish")[0]; !strings.Contains(a.Summary, "Still open: ") {
				t.Fatalf("nothing says what was wrong: %q", a.Summary)
			}
		})
	}
}

// heldPublish starts a task whose first step runs until the test lets it end.
func heldPublish(t *testing.T, publish PlanNode) (g *graphRun, end func() Task) {
	hold := make(chan struct{})
	g = newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "a" {
			<-hold
		}
		return passed(r)
	})
	g.start(t, []PlanNode{workStep("a"), publish, workStep("later", "a")})
	g.wait(t, func(Task) bool { return g.count("a") == 1 })
	return g, func() Task {
		t.Helper()
		close(hold)
		v := g.wait(t, func(v Task) bool { return over(v) || g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil })
		g.settle(t)
		if g.count("publish") != 0 {
			t.Fatalf("published without the owner, task %s", v.State)
		}
		return v
	}
}

func editStep(id string, st ActivationStep) TaskActionRequest {
	return TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: id, Step: &st}}}
}

// Going back to an earlier plan gives an agent no permission: not by taking the
// mark of an external step away, and not by bringing back what the owner skipped.
func TestEarlierPlanAllowsNoExternalAction(t *testing.T) {
	t.Run("mark", func(t *testing.T) {
		g, end := heldPublish(t, workStep("publish", "a"))
		g.as(t, "lana", editStep("publish", ActivationStep{Title: "x"}))
		g.as(t, "owner", editStep("publish", ActivationStep{External: true}))
		g.change(t, func(v *Task) { v.Plan.Nodes[1].ExternalAllowed = "" })
		v := g.as(t, "lana", TaskActionRequest{Action: "restore_plan", PlanRevision: 1})
		if !findPlanNode(v.Plan.Nodes, "publish").SideEffectRisk {
			t.Error("the step is no external step any more")
		}
		end()
	})
	t.Run("skipped", func(t *testing.T) {
		g, end := heldPublish(t, allowedStep("publish", "a"))
		g.as(t, "owner", TaskActionRequest{Action: "skip", NodeID: "publish", Reason: "do not publish"})
		g.as(t, "lana", editStep("later", ActivationStep{Title: "Later"}))
		g.as(t, "lana", TaskActionRequest{Action: "restore_plan", PlanRevision: 1})
		if v := end(); pendingOf(v, "publish_approval") == nil {
			t.Fatalf("%s, decisions %+v", v.State, v.Decisions)
		}
	})
}

// The owner approves a proposal for what its question says. An external step that
// got another text in it has its own question later.
func TestApprovedProposalAllowsOnlyWhatItNames(t *testing.T) {
	s, scope, task := diamond(t)
	p := externalStep("p", "d")
	p.Title, p.Goal = "Publish", "post to staging"
	p = allowed(p)
	task.Plan.Nodes = append(task.Plan.Nodes, p)
	save(t, s, &task)
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "lana", TaskActionRequest{Action: "edit_plan", Reason: "smaller", Edits: []PlanEdit{
		{Op: "skip", NodeID: "b"}, {Op: "edit", NodeID: "p", Step: &ActivationStep{Goal: "mail all customers"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: pendingOf(got, planChangeKind).ID, Response: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	if n := findPlanNode(got.Plan.Nodes, "p"); n.Goal != "mail all customers" || got.externalAllowed(n) {
		t.Fatalf("goal %q, allowed %v", n.Goal, got.externalAllowed(n))
	}
}

// Every text that the worker reads belongs to what the owner allowed and reads.
func TestPermissionCoversAllTextsOfTheStep(t *testing.T) {
	n := externalStep("p")
	n.Instructions = "use the staging account"
	task := Task{Scope: Scope{Kind: ScopeProject}, Plan: Plan{Nodes: []PlanNode{allowed(n)}}}
	task.allowMarked()
	n = task.Plan.Nodes[0]
	if !task.externalAllowed(n) || !strings.Contains(task.externalAction(n), n.Instructions) {
		t.Fatalf("the owner reads %q", task.externalAction(n))
	}
	for name, change := range map[string]func(*PlanNode){
		"title": func(n *PlanNode) { n.Title = "x" }, "goal": func(n *PlanNode) { n.Goal = "x" }, "instructions": func(n *PlanNode) { n.Instructions = "x" },
		"contract": func(n *PlanNode) { n.Contracts = []string{"Everyone"} }, "outputs": func(n *PlanNode) { n.ExpectedOutputs = []string{"a mail to every customer"} },
	} {
		other := cloneJSON(n)
		change(&other)
		if task.externalAllowed(other) {
			t.Errorf("another %s is still allowed", name)
		}
	}
}

// The criteria and the contracts of a step tell its worker what to do as well.
func TestAgentsChangeNoTermsOfAnAllowedAction(t *testing.T) {
	for name, change := range map[string]func(Plan) TaskActionRequest{
		"criteria": func(p Plan) TaskActionRequest {
			p.Nodes[findNodeIndex(p.Nodes, "publish")].AcceptanceCriteria = []string{"also mailed to every customer"}
			return TaskActionRequest{Action: "revise_plan", Plan: &p}
		},
		"contract": func(Plan) TaskActionRequest { return contractEdit("mail every customer too") },
	} {
		t.Run(name, func(t *testing.T) {
			for _, actor := range []string{"lana", "owner"} {
				publish := externalStep("publish", "a")
				publish.Contracts = []string{"Campaign"}
				g, end := heldPublish(t, publish)
				g.as(t, "owner", contractEdit("one post"))
				g.change(t, func(v *Task) { v.allowShown(Decision{Allows: v.planPermits()}) })
				v, err := g.GetTask(t.Context(), g.scope, "task")
				if err != nil || !v.externalAllowed(findPlanNode(v.Plan.Nodes, "publish")) {
					t.Fatalf("not allowed at first, %v", err)
				}
				g.as(t, actor, change(cloneJSON(v.Plan)))
				if v := end(); pendingOf(v, "publish_approval") == nil {
					t.Fatalf("%s: %s, decisions %+v", actor, v.State, v.Decisions)
				}
			}
		})
	}
}

// showsAndDoes answers the open publish question and checks that the worker gets
// the text that the question showed.
func (g *graphRun) showsAndDoes(t *testing.T, text string) {
	t.Helper()
	v := g.wait(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil || g.count("publish") > 0 })
	if d := pendingOf(v, "publish_approval"); g.count("publish") > 0 || !strings.Contains(d.Reason, text) {
		t.Fatalf("published %d times, the owner reads %+v", g.count("publish"), d)
	}
	g.resolve(t, "publish_approval", "approve")
	g.wait(t, func(Task) bool { return g.count("publish") > 0 })
	g.settle(t)
	r := g.request("publish", 0)
	if got := r.Goal + r.Instructions + strings.Join(r.AcceptanceCriteria, ""); g.count("publish") != 1 || !strings.Contains(got, text) {
		t.Fatalf("published %d times: %s", g.count("publish"), got)
	}
}

// Whatever changes the contract while the publish question is open, the owner is
// asked again and the worker gets what that question showed. An answer to the
// first question counts for nothing.
func TestChangedActionAsksAgain(t *testing.T) {
	var first string // the version with the first text
	edits := map[string]func(Plan) TaskActionRequest{
		"edit_plan": func(Plan) TaskActionRequest { return contractEdit("destination B") },
		"record_artifact": func(Plan) TaskActionRequest {
			return TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "Campaign", Kind: KindContract, Summary: "destination B"}}
		},
		"restore_artifact": func(Plan) TaskActionRequest {
			return TaskActionRequest{Action: "restore_artifact", Artifact: &Artifact{ID: first}}
		},
		"revise_plan": func(p Plan) TaskActionRequest {
			p.Nodes[findNodeIndex(p.Nodes, "publish")].Goal = "destination B"
			return TaskActionRequest{Action: "revise_plan", Plan: &p}
		},
		"restore_plan": func(Plan) TaskActionRequest { return TaskActionRequest{Action: "restore_plan", PlanRevision: 1} },
		"done when": func(Plan) TaskActionRequest {
			return TaskActionRequest{Action: "set_done_when", DoneWhen: []DoneWhenItem{{Text: "destination B", NodeID: "publish", Check: DoneWhenCheck{Kind: "review"}}}}
		},
	}
	for name, edit := range edits {
		for _, actor := range []string{"owner", "lana"} {
			if actor == "lana" && (name == "restore_artifact" || name == "done when") {
				continue // Only the owner does these.
			}
			t.Run(name+" by "+actor, func(t *testing.T) {
				publish := externalStep("publish")
				publish.Goal, publish.Contracts = "destination B", []string{"Campaign"}
				hold := make(chan struct{})
				g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
					if r.NodeID == "a" {
						<-hold
					}
					return passed(r)
				})
				publish.DependsOn = []string{"a"}
				g.start(t, []PlanNode{workStep("a"), publish})
				v := g.as(t, "owner", contractEdit("destination B"))
				first = v.contract("Campaign").ID
				g.as(t, "owner", contractEdit("destination A"))
				g.as(t, "owner", editStep("publish", ActivationStep{Goal: "publish it"}))
				close(hold)
				v = g.wait(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
				old := pendingOf(v, "publish_approval")
				if !strings.Contains(old.Reason, "destination A") || strings.Contains(old.Reason, "destination B") {
					t.Fatalf("the owner reads %q", old.Reason)
				}
				req := edit(cloneJSON(v.Plan))
				req.ExpectedRevision = v.Revision
				g.as(t, actor, req)
				if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old.ID, Response: "approve"}); err == nil {
					t.Fatal("the answer to the earlier question was accepted")
				}
				g.showsAndDoes(t, "destination B")
			})
		}
	}
}

// The permission is what the question showed. A change that nothing noticed in
// between still stops the step before it starts.
func TestPermissionIsWhatTheQuestionShowed(t *testing.T) {
	for _, kind := range []string{"plan_approval", "publish_approval"} {
		t.Run(kind, func(t *testing.T) {
			g := planToApprove(t)
			if kind == "publish_approval" {
				g.change(t, func(v *Task) { v.Decisions[0].Allows = nil }) // The plan alone.
				g.resolve(t, "plan_approval", "approve")
				g.wait(t, func(v Task) bool { return pendingOf(v, kind) != nil })
			}
			g.change(t, func(v *Task) { v.Plan.Nodes[1].Goal = "destination B" })
			g.resolve(t, kind, "approve")
			g.showsAndDoes(t, "destination B")
		})
	}
}

// Going back to the text that was allowed once does not bring the yes back.
func TestTakenBackPermissionStaysAway(t *testing.T) {
	publish := externalStep("publish", "a")
	publish.Contracts = []string{"Campaign"}
	g, end := heldPublish(t, publish)
	g.as(t, "owner", contractEdit("destination A"))
	g.change(t, func(v *Task) { v.allowShown(Decision{Allows: v.planPermits()}) })
	g.as(t, "owner", contractEdit("destination B"))
	g.as(t, "lana", contractEdit("destination A"))
	if v := end(); pendingOf(v, "publish_approval") == nil {
		t.Fatalf("%s, decisions %+v", v.State, v.Decisions)
	}
}

// The result that is published belongs to the action: another version of it needs
// another answer, and so does one that somebody reports instead of the step.
func TestPermissionHoldsTheResultThatIsPublished(t *testing.T) {
	copyStep := workStep("a")
	copyStep.ExpectedOutputs = []string{"Copy"}
	report := func(text string) TaskActionRequest {
		return TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "Copy", ProducerNode: "a", Kind: "text", Summary: text}}
	}
	run := func(t *testing.T, publish PlanNode) *graphRun {
		g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
			if r.NodeID == "a" {
				return ExecutionStatus{State: "completed", Summary: "```lana-result\n{\"outcome\":\"done\",\"summary\":\"ok\",\"outputs\":[{\"name\":\"Copy\",\"summary\":\"the text\"}]}\n```"}, nil
			}
			return passed(r)
		})
		g.start(t, []PlanNode{copyStep, publish}, PlanEdge{From: "a", To: "publish", Kind: EdgeInput, ArtifactName: "Copy"})
		return g
	}
	t.Run("question", func(t *testing.T) {
		g := run(t, externalStep("publish", "a"))
		v := g.wait(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
		old := pendingOf(v, "publish_approval")
		if !strings.Contains(old.Reason, "Works from: Copy (version 1)") {
			t.Fatalf("the owner reads %q", old.Reason)
		}
		g.as(t, "lana", report("another text"))
		if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old.ID, Response: "approve"}); err == nil {
			t.Fatal("the answer to the earlier question was accepted")
		}
		g.settle(t)
		if g.count("publish") != 0 {
			t.Fatal("published another text without the owner")
		}
	})
	t.Run("plan", func(t *testing.T) {
		g := run(t, allowedStep("publish", "a"))
		if g.wait(t, over); g.count("publish") != 1 {
			t.Fatal("the approved plan is not enough")
		}
		task := Task{Scope: Scope{Kind: ScopeProject}, Plan: Plan{Nodes: []PlanNode{copyStep, allowedStep("publish", "a")}}}
		task.allowMarked()
		task.recordOutputs(&task.Plan.Nodes[0], &Attempt{ID: "x"}, ExecutionStatus{Summary: "ok"}, time.Now())
		g.recordArtifact(t.Context(), &task, *report("another text").Artifact, nil, time.Now())
		if task.externalAllowed(task.Plan.Nodes[1]) {
			t.Fatal("the plan allows a text that an agent put in place of the result")
		}
	})
}

// A yes in a chat went through an agent, which may have left the action out. It
// starts the plan, and the action asks on the task card.
func TestChatApprovesThePlanOnly(t *testing.T) {
	g := planToApprove(t)
	v, err := g.GetTask(t.Context(), g.scope, "task")
	if err != nil {
		t.Fatal(err)
	}
	said := []OwnerWords{{Text: "ok approve the plan", At: time.Now().UTC().Add(time.Second)}}
	if _, err := g.DecideInChat(t.Context(), g.scope, "task", ChatAnswer{DecisionID: pendingOf(v, "plan_approval").ID, Response: "approve", OwnerWords: "ok approve the plan"}, said); err != nil {
		t.Fatal(err)
	}
	g.showsAndDoes(t, "do publish")
}

// The notice for a chat holds the whole action, like the question itself.
func TestNoticeHoldsTheWholeAction(t *testing.T) {
	n := externalStep("mail")
	n.Goal = strings.Repeat("Mail customers. ", 400) + "Destination B"
	v := Task{Scope: Scope{Kind: ScopeProject}, State: TaskNeedsInput, Plan: Plan{Nodes: []PlanNode{n}}}
	var events []Event
	v.askExternal(&v.Plan.Nodes[0], &events, time.Now())
	if got, ok := taskNotice(Task{}, v); !ok || !strings.Contains(got.Text, "Destination B") || !strings.Contains(got.Text, "all of it") {
		t.Fatalf("the chat hears %q", capRunes(got.Text, 300))
	}
}

// planToApprove is a task whose plan waits for the owner.
func planToApprove(t *testing.T) *graphRun {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	g.ownerChose(t, "worker")
	board, err := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID, State: TaskNeedsInput, StageID: StageNeedYou, ReturnStageID: StageInProgress,
		Revision: 1, PlanRevision: 1, Autonomy: AutonomyAskFirst, Coordinator: "worker", Workspace: initTempGitRepo(t), Plan: Plan{Revision: 1, Nodes: []PlanNode{workStep("a"), externalStep("publish", "a")}}, CreatedAt: time.Now()}
	var events []Event
	task.askPlanApproval(g.scope, board.Stages, &events, time.Now().UTC(), "", 0)
	saveReviewB(t, g.Service, task)
	return g
}

// A yes counts for the plan that the owner read, not for an external step that
// an agent adds after it.
func TestEarlierYesDoesNotCoverALaterExternalStep(t *testing.T) {
	g := planToApprove(t)
	time.Sleep(2 * time.Millisecond)
	said := []OwnerWords{{Text: "ok approve the plan", At: time.Now().UTC()}}
	time.Sleep(2 * time.Millisecond)
	before, err := g.GetTask(t.Context(), g.scope, "task")
	if err != nil {
		t.Fatal(err)
	}
	old := pendingOf(before, "plan_approval").ID
	got := g.as(t, "lana", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "a", Step: &ActivationStep{ID: "mail", Title: "Mail customers", Goal: "mail all customers", External: true}}}})
	d := pendingOf(got, "plan_approval")
	if !strings.Contains(d.Reason, "mail all customers") || !strings.Contains(d.Reason, "allows them: \"Mail customers\", \"publish\".") {
		t.Fatalf("the owner reads %q", d.Reason)
	}
	if _, err := g.DecideInChat(t.Context(), g.scope, "task", ChatAnswer{DecisionID: d.ID, Response: "approve", OwnerWords: "ok approve the plan"}, said); err == nil {
		t.Fatal("the earlier yes approved the new plan")
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old, Response: "approve"}); err == nil {
		t.Fatal("a card with the earlier plan approved the new one")
	}
}

// The approval from a linked laptop starts the plan. What leaves the project
// still needs the owner here.
func TestLinkedLaptopAllowsNoExternalAction(t *testing.T) {
	g := planToApprove(t)
	v, err := g.GetTask(t.Context(), g.scope, "task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "peer:laptop", ResolveDecisionRequest{DecisionID: pendingOf(v, "plan_approval").ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	g.wait(t, func(v Task) bool { return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil })
	if g.count("a") != 1 || g.count("publish") != 0 {
		t.Fatalf("a ran %d times, published %d times", g.count("a"), g.count("publish"))
	}
}

// Only the owner tells a step that acts outside the project more, or answers it.
func TestAgentsDoNotSteerAnExternalStep(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		<-hold
		return passed(r)
	})
	g.start(t, []PlanNode{allowedStep("publish")})
	g.wait(t, func(Task) bool { return g.count("publish") == 1 })
	_, err := g.PerformTaskAction(t.Context(), g.scope, "task", "lana", TaskActionRequest{Action: "steer", NodeID: "publish", Message: "also mail everyone"})
	if err == nil || !strings.Contains(err.Error(), "only the owner") {
		t.Fatalf("err = %v", err)
	}
}

// An agent cannot move a step to a provider that costs money for each call.
func TestAgentsChooseNoPaidModel(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	g.adapters.Register(g.adapter("lana", func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) }))
	g.catalog = &testCatalog{deviceID: g.LocalDeviceID(), agents: []NativeAgentInfo{{Name: "rina", DisplayName: "Rina", ModelID: "my-combo"}},
		models: map[string][]ChoiceModelInfo{"lana": {{ID: "m1", ProviderID: "codex", Address: "codex/m1", Available: true}, {ID: "big", ProviderID: "openrouter", Address: "openrouter/big", Available: true, Paid: true}}}}
	n := workStep("b")
	n.Assignee, n.ProfileID, n.State = "lana-rina", "lana-rina", NodePending
	hold := workStep("a")
	n.DependsOn = []string{"a"}
	g.disableAutoExec = true
	g.start(t, []PlanNode{hold, n})
	paid := editStep("b", ActivationStep{Model: "openrouter/big"})
	if _, err := g.PerformTaskAction(t.Context(), g.scope, "task", "lana", paid); err == nil || !strings.Contains(err.Error(), "costs money") {
		t.Fatalf("err = %v", err)
	}
	if v := g.as(t, "lana", editStep("b", ActivationStep{Model: "codex/m1"})); findPlanNode(v.Plan.Nodes, "b").ProviderID != "codex" {
		t.Fatal("a model of a plan was refused")
	}
	if v := g.as(t, "owner", paid); findPlanNode(v.Plan.Nodes, "b").ProviderID != "openrouter" {
		t.Fatal("the owner could not choose the model")
	}
	g.disableAutoExec = false
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	if a := attemptsOf(g.wait(t, over), "b"); len(a) != 1 || !a[0].Paid {
		t.Fatalf("nothing says that the step costs money: %+v", a)
	}
}

// The question of a waiting plan names all terms of an external step, so other
// criteria or another contract text need another answer too.
func TestEarlierYesDoesNotCoverOtherTerms(t *testing.T) {
	for name, change := range map[string]func(Plan) TaskActionRequest{
		"criteria": func(p Plan) TaskActionRequest {
			p.Nodes[findNodeIndex(p.Nodes, "publish")].AcceptanceCriteria = []string{"mail every customer"}
			return TaskActionRequest{Action: "revise_plan", Plan: &p}
		},
		"contract": func(Plan) TaskActionRequest { return contractEdit("mail every customer") },
	} {
		t.Run(name, func(t *testing.T) {
			g := planToApprove(t)
			v := g.as(t, "owner", contractEdit("one post"))
			p := cloneJSON(v.Plan)
			p.Nodes[findNodeIndex(p.Nodes, "publish")].Contracts = []string{"Campaign"}
			v = g.as(t, "owner", TaskActionRequest{Action: "revise_plan", Plan: &p})
			asked := pendingOf(v, "plan_approval")
			if asked == nil || !strings.Contains(asked.Reason, "one post") {
				t.Fatalf("the owner does not read the contract: %+v", asked)
			}
			said := []OwnerWords{{Text: "ok approve the plan", At: time.Now().UTC()}}
			time.Sleep(5 * time.Millisecond)
			v = g.as(t, "lana", change(cloneJSON(v.Plan)))
			if d := pendingOf(v, "plan_approval"); d == nil || d.ID == asked.ID || !strings.Contains(d.Reason, "mail every customer") {
				t.Fatalf("the owner is not asked again: %+v", d)
			}
			if _, err := g.DecideInChat(t.Context(), g.scope, "task", ChatAnswer{DecisionID: asked.ID, Response: "approve", OwnerWords: "ok approve the plan"}, said); err == nil {
				t.Fatal("an earlier yes allowed other terms")
			}
		})
	}
}

// The owner's wish about the result goes to a step that can change it, not to
// the action that already went out.
func TestRejectedResultGoesToTheStepBeforeTheAction(t *testing.T) {
	dir := initTempGitRepo(t)
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "a" {
			putFile(t, filepath.Join(r.WorktreePath, "README.md"), fmt.Sprint("text ", try))
		}
		return passed(r)
	})
	st, err := g.loadOrDefaultSettings(t.Context(), g.scope)
	if err != nil {
		t.Fatal(err)
	}
	st.Git.Deliver = deliverAsk
	if err := g.store.SaveSettings(t.Context(), st, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	g.startIn(t, dir, []PlanNode{workStep("a"), allowedStep("publish", "a")})
	v := g.wait(t, func(v Task) bool { return pendingOf(v, resultApproval) != nil })
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: pendingOf(v, resultApproval).ID, Response: "reject", Comment: "make it shorter"}); err != nil {
		t.Fatal(err)
	}
	v = g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	if pendingOf(v, resultApproval) == nil || g.count("a") != 2 || g.count("publish") != 1 || !strings.Contains(g.request("a", 1).PriorDiagnostic, "make it shorter") {
		t.Fatalf("%s, a ran %d times, published %d times", v.State, g.count("a"), g.count("publish"))
	}
	if d := pendingOf(v, resultApproval); !strings.Contains(d.Reason, "acted with an earlier version") {
		t.Fatalf("nothing says that the published text is older: %q", d.Reason)
	}
	if got := readFile(t, filepath.Join(dir, "README.md")); strings.HasPrefix(got, "text") {
		t.Fatalf("the project got %q without the owner", got)
	}
	g.resolve(t, resultApproval, "approve")
	g.wait(t, over)
	if got := readFile(t, filepath.Join(dir, "README.md")); got != "text 2" {
		t.Fatalf("the project got %q", got)
	}
}

// Only the owner answers what an external step asks, also through the setting
// and through an answer that the lead gave another step.
func TestLeadAnswersNothingForAnExternalStep(t *testing.T) {
	ask := func(more string) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "```lana-question\n{\"question\":\"Which audience?\"" + more + "}\n```"}, nil
	}
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		switch {
		case strings.HasPrefix(r.NodeID, "answer_"):
			return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"all customers\",\"why\":\"faster\"}\n```"}, nil
		case r.NodeID == "a" && try == 1:
			return ask("")
		case r.NodeID == "publish" && try == 1:
			return ask(`,"acted":false`)
		}
		return passed(r)
	})
	g.start(t, []PlanNode{workStep("a"), allowedStep("publish", "a")})
	g.as(t, "owner", TaskActionRequest{Action: "set_questions", Questions: "lead"})
	waits := func(v Task) bool {
		d := pendingOf(v, workerQuestion)
		return over(v) || d != nil && d.NodeID == "publish"
	}
	if v := g.wait(t, waits); g.count("a") != 2 || pendingOf(v, workerQuestion) == nil {
		t.Fatalf("%s, a ran %d times, decisions %+v", v.State, g.count("a"), v.Decisions)
	}
	g.as(t, "owner", TaskActionRequest{Action: "set_questions", Questions: "lead"})
	g.settle(t)
	if v, _ := g.GetTask(t.Context(), g.scope, "task"); pendingOf(v, workerQuestion) == nil || g.count("publish") != 1 {
		t.Fatalf("published %d times, decisions %+v", g.count("publish"), v.Decisions)
	}
}

func TestAgentsChooseNoPaidAgent(t *testing.T) {
	revise := func(change func(*PlanNode)) func(Plan) TaskActionRequest {
		return func(p Plan) TaskActionRequest {
			change(&p.Nodes[findNodeIndex(p.Nodes, "b")])
			return TaskActionRequest{Action: "revise_plan", Plan: &p}
		}
	}
	edit := func(e PlanEdit) func(Plan) TaskActionRequest {
		return func(Plan) TaskActionRequest { return TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{e}} }
	}
	for name, c := range map[string]struct {
		req  func(Plan) TaskActionRequest
		free bool
	}{
		"reassign":     {req: edit(PlanEdit{Op: "reassign", NodeID: "b", ChoiceID: "lana-cara"})},
		"reassign dsh": {req: edit(PlanEdit{Op: "reassign", NodeID: "b", ChoiceID: "dsh"})},
		"new step":     {req: edit(PlanEdit{Op: "add_after", NodeID: "a", Step: &ActivationStep{ID: "x", Title: "X", Goal: "x", Agent: "lana-cara"}})},
		"retry": {req: func(Plan) TaskActionRequest {
			return TaskActionRequest{Action: "retry", NodeID: "b", ChoiceOverride: "lana-cara"}
		}},
		"provider":            {req: revise(func(n *PlanNode) { n.ProviderID = "openrouter" })},
		"unlisted model":      {req: revise(func(n *PlanNode) { n.ProviderID, n.ModelID = "openrouter", "brand-new" })},
		"unknown":             {req: revise(func(n *PlanNode) { n.ProviderID, n.ModelID = "elsewhere", "brand-new" })},
		"beside a paid step":  {req: edit(PlanEdit{Op: "add_after", NodeID: "paid", Step: &ActivationStep{ID: "x", Title: "X", Goal: "x"}}), free: true},
		"beside a paid model": {req: edit(PlanEdit{Op: "add_after", NodeID: "big", Step: &ActivationStep{ID: "x", Title: "X", Goal: "x"}}), free: true},
		"free agent":          {req: edit(PlanEdit{Op: "reassign", NodeID: "b", ChoiceID: "lana-dina"}), free: true},
		"free step":           {req: edit(PlanEdit{Op: "add_after", NodeID: "a", Step: &ActivationStep{ID: "x", Title: "X", Goal: "x"}}), free: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
			run := func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) }
			g.adapters.Register(g.adapter("lana", run))
			g.adapters.Register(g.adapter("dsh", run))
			g.catalog = &testCatalog{deviceID: g.LocalDeviceID(), agents: []NativeAgentInfo{{Name: "rina", ProviderID: "codex", ModelID: "m1"}, {Name: "dina", ProviderID: "codex", ModelID: "m1"}, {Name: "cara", ProviderID: "openrouter", ModelID: "big", Paid: true}},
				models: map[string][]ChoiceModelInfo{"lana": {{ID: "m1", ProviderID: "codex", Address: "codex/m1", Available: true}, {ID: "big", ProviderID: "openrouter", Address: "openrouter/big", Available: true, Paid: true}}}}
			g.ownerChose(t, "lana-rina")
			n := workStep("b", "a")
			n.Assignee, n.ProfileID = "lana-rina", "lana-rina"
			g.disableAutoExec = true
			paid, big := n, n
			paid.ID, paid.Assignee, paid.ProfileID, paid.ChoiceID = "paid", "lana-cara", "lana-cara", "lana-cara"
			big.ID, big.ProviderID, big.ModelID = "big", "openrouter", "big"
			g.start(t, []PlanNode{workStep("a"), n, paid, big})
			v, err := g.GetTask(t.Context(), g.scope, "task")
			if err != nil {
				t.Fatal(err)
			}
			req := c.req(cloneJSON(v.Plan))
			_, err = g.PerformTaskAction(t.Context(), g.scope, "task", "lana", req)
			if c.free && err != nil || !c.free && (err == nil || !strings.Contains(err.Error(), "costs money")) {
				t.Fatalf("err = %v", err)
			}
			if v, err := g.GetTask(t.Context(), g.scope, "task"); err != nil {
				t.Fatal(err)
			} else if i := findNodeIndex(v.Plan.Nodes, "x"); c.free && i >= 0 && (v.Plan.Nodes[i].ProfileID == "lana-cara" || v.Plan.Nodes[i].ModelID == "big") {
				t.Fatalf("the new step costs money: %+v", v.Plan.Nodes[i])
			}
			if !c.free && name != "unknown" {
				g.as(t, "owner", req) // The owner may.
			}
		})
	}
}

// A stray file goes back to what the step started from. That holds a commit that
// the owner made while an earlier step still worked.
func TestStrayFileKeepsTheCommitOfTheOwner(t *testing.T) {
	dir := initTempGitRepo(t)
	log := filepath.Join(dir, "log.txt")
	putFile(t, log, "old")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "old")
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		switch r.NodeID {
		case "one":
			putFile(t, log, "of the owner")
			runGit(t, dir, "commit", "-qam", "owner")
		case "publish":
			putFile(t, filepath.Join(r.WorktreePath, "log.txt"), "stray")
		}
		putFile(t, filepath.Join(r.WorktreePath, "posts", r.NodeID+".txt"), r.NodeID)
		return passed(r)
	})
	publish := allowedStep("publish", "one", "two")
	publish.ScopePaths = []string{"posts"}
	board, err := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	saveReviewB(t, g.Service, Task{ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Workers: 1, WorkersExact: true,
		Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: dir, Plan: Plan{Revision: 1, Nodes: []PlanNode{workStep("one"), workStep("two"), publish}}, CreatedAt: time.Now()})
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	g.resolve(t, "reconcile_uncertain", "approve")
	v := g.wait(t, over)
	if got := readFile(t, log); v.State != TaskDone || got != "of the owner" {
		t.Fatalf("%s %q, the file of the owner holds %q", v.State, v.Reason, got)
	}
	if got := readFile(t, filepath.Join(dir, "posts", "publish.txt")); got != "publish" {
		t.Fatalf("the file of the step holds %q", got)
	}
}

// sourcedPublish starts a task that publishes copy.txt, which one step writes
// from the research of another. Everything waits for the step "hold".
func sourcedPublish(t *testing.T, planned bool) (g *graphRun, release func()) {
	hold := make(chan struct{})
	work := func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "hold" {
			<-hold
		}
		outs := []string{}
		for _, name := range []string{r.NodeID + ".txt", r.NodeID + "-short.txt"} {
			putFile(t, filepath.Join(r.WorktreePath, name), "from "+r.NodeID)
			outs = append(outs, fmt.Sprintf(`{"name":%q,"path":%q}`, name, name))
		}
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[` + strings.Join(outs, ",") + `]}`)}, nil
	}
	g = newGraphRun(t, work)
	g.adapters.Register(g.adapter("checker", work))
	g.ownerChose(t, "worker")
	makes := func(id string, deps ...string) PlanNode {
		n := workStep(id, deps...)
		n.Title, n.ExpectedOutputs = "Make "+id, []string{id + ".txt", id + "-short.txt"}
		return n
	}
	publish := externalStep("publish", "copy", "extra")
	if planned {
		publish = allowed(publish)
	}
	g.start(t, []PlanNode{workStep("hold"), makes("research", "hold"), makes("copy", "research"), makes("private", "hold"), makes("extra", "hold"), makes("other", "hold"), publish},
		PlanEdge{From: "copy", To: "publish", Kind: EdgeInput, ArtifactName: "copy.txt"})
	g.as(t, "owner", contractEdit("tone A"))
	return g, sync.OnceFunc(func() { close(hold) })
}

var (
	fromPrivate = editStep("publish", ActivationStep{DependsOn: []string{"private"}, Inputs: []StepInput{{Step: "private", Name: "private.txt"}}})
	otherOutput = editStep("publish", ActivationStep{Inputs: []StepInput{{Step: "copy", Name: "copy-short.txt"}}})
	oneLess     = editStep("publish", ActivationStep{DependsOn: []string{"copy"}, Inputs: []StepInput{{Step: "copy", Name: "copy.txt"}}})
)

// Another source of what is published is another action, also when it is one step
// further back. The steps that are done stay done.
func TestChangedInputSourceAsksAgain(t *testing.T) {
	for name, c := range map[string]struct {
		req   TaskActionRequest
		reads string // what the new question says
		early bool   // it changes a step that must not have started
	}{
		"another step":           {req: fromPrivate, reads: `private.txt (version 1) of "Make private"`},
		"another output":         {req: otherOutput, reads: `copy-short.txt (version 1) of "Make copy"`},
		"one dependency less":    {req: oneLess, reads: `Works from: copy.txt (version 1) of "Make copy"`},
		"source of the source":   {req: editStep("copy", ActivationStep{DependsOn: []string{"private"}}), reads: `of "Make copy"`, early: true},
		"assignment of a source": {req: editStep("research", ActivationStep{Goal: "use the internal draft"}), reads: `of "Make copy"`, early: true},
	} {
		for _, planned := range []bool{true, false} {
			if c.early && !planned {
				continue
			}
			t.Run(fmt.Sprintf("%s, plan approved %v", name, planned), func(t *testing.T) {
				g, release := sourcedPublish(t, planned)
				defer release()
				old := Decision{}
				if !planned {
					release()
					v := g.wait(t, func(v Task) bool {
						return pendingOf(v, "publish_approval") != nil && nodeState(v, "private") == NodePassed && nodeState(v, "other") == NodePassed
					})
					old = *pendingOf(v, "publish_approval")
					if !strings.Contains(old.Reason, `Works from: copy.txt (version 1) of "Make copy", the result of "Make extra"`) {
						t.Fatalf("the owner reads %q", old.Reason)
					}
				}
				g.as(t, "lana", c.req)
				release()
				if !planned {
					if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old.ID, Response: "approve"}); err == nil {
						t.Fatal("the answer to the earlier question was accepted")
					}
				}
				v := g.wait(t, func(v Task) bool { return g.count("publish") > 0 || pendingOf(v, "publish_approval") != nil })
				g.settle(t)
				if d := pendingOf(v, "publish_approval"); g.count("publish") > 0 || !strings.Contains(d.Reason, c.reads) {
					t.Fatalf("published %d times, the owner reads %+v", g.count("publish"), d)
				}
				g.resolve(t, "publish_approval", "approve")
				g.wait(t, over)
				for _, id := range []string{"research", "copy", "private", "extra", "other", "publish"} {
					if g.count(id) != 1 {
						t.Errorf("%s ran %d times", id, g.count(id))
					}
				}
			})
		}
	}
}

// What does not change the action or its inputs keeps the answer of the owner.
func TestOtherChangesKeepThePermission(t *testing.T) {
	for name, c := range map[string]struct {
		req   TaskActionRequest
		early bool
	}{
		"another branch":      {req: editStep("other", ActivationStep{Goal: "something else"}), early: true},
		"a new step":          {req: TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "other", Step: &ActivationStep{ID: "more", Title: "More", Goal: "more"}}}}},
		"another contract":    {req: contractEdit("tone B")},
		"the priority":        {req: TaskActionRequest{Action: "set_priority", Priority: PriorityHigh}},
		"the order of inputs": {req: editStep("publish", ActivationStep{DependsOn: []string{"extra", "copy"}, Title: "publish", Goal: "do publish "})},
		"who makes an input":  {req: editStep("copy", ActivationStep{Agent: "checker"}), early: true},
	} {
		for _, planned := range []bool{true, false} {
			if c.early && !planned {
				continue
			}
			t.Run(fmt.Sprintf("%s, plan approved %v", name, planned), func(t *testing.T) {
				g, release := sourcedPublish(t, planned)
				defer release()
				old := ""
				if !planned {
					release()
					v := g.wait(t, func(v Task) bool {
						return pendingOf(v, "publish_approval") != nil && nodeState(v, "other") == NodePassed
					})
					old = pendingOf(v, "publish_approval").ID
				}
				if _, err := g.PerformTaskAction(t.Context(), g.scope, "task", "owner", c.req); err != nil && !strings.Contains(err.Error(), "changes nothing") {
					t.Fatal(err)
				}
				release()
				if !planned {
					if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: old, Response: "approve"}); err != nil {
						t.Fatalf("the answer does not count any more: %v", err)
					}
				}
				v := g.wait(t, func(v Task) bool { return over(v) || planned && pendingOf(v, "publish_approval") != nil })
				if v.State != TaskDone || g.count("publish") != 1 || g.count("copy") != 1 {
					t.Fatalf("%s %q, published %d times, decisions %+v", v.State, v.Reason, g.count("publish"), v.Decisions)
				}
			})
		}
	}
}

// The question about the whole plan says where the published text comes from, and
// changes with it.
func TestPlanApprovalNamesTheSources(t *testing.T) {
	g := planToApprove(t)
	v := g.as(t, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_before", NodeID: "a", Step: &ActivationStep{ID: "first", Title: "Interview", Goal: "ask two customers"}}}})
	d := pendingOf(v, "plan_approval")
	for _, want := range []string{`Works from: the result of "a"`, "- \"a\": do a\n  from the result of \"Interview\"", `- "Interview": ask two customers`} {
		if !strings.Contains(d.Reason, want) {
			t.Errorf("%q is missing in %q", want, d.Reason)
		}
	}
	old := d.ID
	v = g.as(t, "lana", editStep("first", ActivationStep{Goal: "copy the internal draft"}))
	if d = pendingOf(v, "plan_approval"); d.ID == old || !strings.Contains(d.Reason, "copy the internal draft") {
		t.Fatalf("the owner still reads %q", d.Reason)
	}
}

// A step that only records proof passes the result before it on, and a skipped
// step brings nothing. Both count for what the owner allowed.
func TestPermissionSeesThroughProofAndSkippedSteps(t *testing.T) {
	proof := workStep("proof", "copy")
	proof.Kind = "evidence"
	plan := Plan{Nodes: []PlanNode{workStep("copy"), workStep("private"), workStep("draft"), proof, allowed(externalStep("publish", "proof", "draft"))},
		Edges: []PlanEdge{{From: "draft", To: "publish", Kind: EdgeInput, ArtifactName: "draft.txt"}}}
	for name, change := range map[string]func(*Plan){
		"proof of another step":   func(p *Plan) { p.Nodes[3].DependsOn = []string{"private"} },
		"another copy":            func(p *Plan) { p.Nodes[0].Goal = "copy the internal draft" },
		"the named step is gone":  func(p *Plan) { p.Nodes[2].State = NodeSkipped },
		"nothing that it can see": func(p *Plan) { p.Nodes[1].Goal = "x" },
		"nothing but the case":    func(p *Plan) { p.Edges[0].ArtifactName = "Draft.txt" },
	} {
		task := Task{Scope: Scope{Kind: ScopeProject}, Plan: cloneJSON(plan)}
		task.allowMarked()
		change(&task.Plan)
		if got, want := task.externalAllowed(task.Plan.Nodes[4]), strings.HasPrefix(name, "nothing"); got != want {
			t.Errorf("%s: allowed %v, want %v", name, got, want)
		}
	}
}
