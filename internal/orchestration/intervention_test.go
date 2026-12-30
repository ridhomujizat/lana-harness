package orchestration

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLeadRepairLimitAndFreshFindings(t *testing.T) {
	for _, mode := range []string{"new", "repeated", "owner", "fixed"} {
		t.Run(mode, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				if r.StructuredReview {
					title := fmt.Sprintf("problem %d", try)
					if mode == "repeated" {
						title = "same"
					}
					findings := []Finding{bug("a.md", title)}
					if mode == "fixed" && try == 3 {
						findings = nil
					}
					return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "checked", findings...)}, nil
				}
				if try >= 3 && !strings.Contains(r.PriorDiagnostic, "check the regression") {
					t.Error("missing lead instructions")
				}
				write(t, filepath.Join(r.WorktreePath, "a.md"), fmt.Sprint(try))
				return ExecutionStatus{State: "completed", Summary: outputs("a.md")}, nil
			})
			g.adapters.Register(g.adapter("boss", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				if !strings.Contains(r.Instructions, "problem") {
					t.Error("missing new finding")
				}
				return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"check the regression\"}\n```"}, nil
			}))
			req := CreateTaskRequest{Title: "repair", Brief: "write it", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Coordinator: "boss", DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: reviewedStep()}}
			if mode == "owner" {
				req.Questions = QuestionsOwner
			}
			task, err := g.CreateTask(t.Context(), g.scope, "owner", req)
			if err != nil {
				t.Fatal(err)
			}
			got := waitForTaskState(t, g.Service, g.scope, task.ID, over)
			want := map[string]int{"new": 5, "fixed": 3, "owner": 2, "repeated": 2}[mode]
			if got.ReviewRound != want || g.count("r") != want || g.count("w") != want || (got.State == TaskDone) != (mode == "fixed") {
				t.Fatalf("state %s reason %s rounds=%d review=%d worker=%d", got.State, got.Reason, got.ReviewRound, g.count("r"), g.count("w"))
			}
		})
	}
}

func TestInterventionPriorityAndAging(t *testing.T) {
	now := time.Now()
	makeTask := func(id, action string) Task {
		d := Decision{ID: id, Status: withLead, Action: action, NodeID: "w"}
		return Task{ID: id, Scope: Scope{Kind: ScopeProject}, Decisions: []Decision{d}, Plan: Plan{Nodes: []PlanNode{workStep("w"), workStep(answerNodeID(id))}}}
	}
	risk := makeTask("risk", reviewRepair)
	risk.Findings = []Finding{{Kind: "bug", Status: "open", Category: "security"}}
	many := makeTask("many", changeStrategy)
	many.Plan.Nodes = append(many.Plan.Nodes, workStep("a", "w"), workStep("b", "w"))
	list := queueOrder([]Task{makeTask("proof", verifyCandidate), makeTask("worker", changeStrategy), makeTask("review", reviewRepair), many, risk}, now)
	for i, id := range []string{"risk", "many", "review", "worker", "proof"} {
		if list[i].ID != id {
			t.Fatal(i, list[i].ID)
		}
	}
	if (Task{Priority: PriorityLow}).queueUrgency(now.Add(-2*agingStep), now) < risk.queueUrgency(now, now) {
		t.Fatal("starvation")
	}
}

func TestBatchNoticesKeepOwnerDecisions(t *testing.T) {
	now := time.Now()
	task := Task{ID: "task", Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, SourceSessionID: "chat", CreatedAt: now.Add(-time.Minute), UpdatedAt: now, State: TaskDone}
	peers := []Task{task}
	for i := range 19 {
		other := task
		other.ID = fmt.Sprint(i)
		other.State = TaskRunning
		peers = append(peers, other)
	}
	if !quietInChat(task, Notice{}, peers) || quietInChat(task, Notice{Asks: true}, peers) || quietInChat(task, Notice{Failed: true}, peers) {
		t.Fatal("only routine notices should be quiet")
	}
	peers[1].SourceSessionID = "other"
	peers[2].State = TaskDone
	peers[2].UpdatedAt = task.CreatedAt.Add(-time.Hour)
	if quietInChat(task, Notice{}, peers[:4]) {
		t.Fatal("unrelated tasks affected this chat")
	}
}

func TestOnlyRepairTargetReceivesRepairContext(t *testing.T) {
	task := Task{RepairPending: true, Findings: []Finding{bug("front.go", "unrelated defect")}, Scope: Scope{Kind: ScopeProject}, Checks: []CheckRecord{{Name: "review_feedback", NodeID: "front"}}, DoneWhen: []DoneWhenItem{goalItem("ok")}}
	front, back := workStep("front"), workStep("back")
	task.workerPrompt(&front)
	task.workerPrompt(&back)
	if !strings.Contains(front.Instructions, "Original objective: do front") || back.Goal != "do back" || strings.Contains(back.Instructions, "Repair only") || strings.Contains(back.Instructions, "unrelated defect") {
		t.Fatal("repair leaked across branches")
	}
}

func reviewRepairRun(t *testing.T, lead func(ExecutionRequest) (ExecutionStatus, error)) (*graphRun, Task) {
	t.Helper()
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.StructuredReview {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "checked", bug("a.md", fmt.Sprintf("problem %d", try)))}, nil
		}
		write(t, filepath.Join(r.WorktreePath, "a.md"), fmt.Sprint(try))
		return ExecutionStatus{State: "completed", Summary: outputs("a.md")}, nil
	})
	g.adapters.Register(g.adapter("boss", func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return lead(r) }))
	req := CreateTaskRequest{Title: "repair", Brief: "write it", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Coordinator: "boss", DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: reviewedStep()}}
	task, err := g.CreateTask(t.Context(), g.scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	got := waitForTaskState(t, g.Service, g.scope, task.ID, func(v Task) bool {
		return v.State == TaskNeedsInput && hasPendingDecision(v.Decisions, "review_not_converging")
	})
	return g, got
}

func checkReviewOwnerDecision(t *testing.T, got Task, wantWhy string) Decision {
	t.Helper()
	var pending []Decision
	for _, d := range got.Decisions {
		if d.Status == "pending" {
			pending = append(pending, d)
		}
		if d.Kind == workerQuestion && d.open() {
			t.Fatalf("a worker question stays open: %+v", d)
		}
	}
	if len(pending) != 1 {
		t.Fatalf("pending decisions = %+v", pending)
	}
	d := pending[0]
	if d.Kind != "review_not_converging" || d.Action != "review_not_converging" || d.NodeID != "r" || !slices.Equal(d.Choices, []string{"retry", "accept", "take_over", "cancel"}) {
		t.Fatalf("decision = %+v", d)
	}
	if !strings.HasPrefix(d.Reason, "The repair limit was reached.") || strings.Contains(d.Reason, "{") || strings.Contains(d.Reason, "Keep working changes") {
		t.Fatalf("reason = %q", d.Reason)
	}
	if wantWhy != "" && !strings.Contains(d.Reason, wantWhy) {
		t.Fatalf("reason = %q, want %q", d.Reason, wantWhy)
	}
	if d.CandidateRef == "" || d.AttemptID == "" {
		t.Fatalf("candidate or attempt missing: %+v", d)
	}
	if got.State != TaskNeedsInput || got.StageID != StageNeedYou || nodeState(got, "r") != NodeNeedsInput || nodeState(got, "w") != NodePassed {
		t.Fatalf("state=%s stage=%s w=%s r=%s", got.State, got.StageID, nodeState(got, "w"), nodeState(got, "r"))
	}
	return d
}

func leadLeavesItToOwner(ExecutionRequest) (ExecutionStatus, error) {
	return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"owner\":true,\"why\":\"unsure\"}\n```"}, nil
}

// When the lead cannot plan the repair, the owner gets a normal review decision.
func TestReviewRepairOwnerDecisionWhenLeadSaysOwner(t *testing.T) {
	g, got := reviewRepairRun(t, leadLeavesItToOwner)
	checkReviewOwnerDecision(t, got, "unsure")
	if g.count("w") != 2 || g.count("r") != 2 {
		t.Fatalf("runs w=%d r=%d", g.count("w"), g.count("r"))
	}
	w := findPlanNode(got.Plan.Nodes, "w")
	if w.CandidateRef == "" || w.RetryCount != 1 || got.RepairCount != 1 || got.RepairPending {
		t.Fatalf("work=%+v repairs=%d pending=%v", w, got.RepairCount, got.RepairPending)
	}
}

func TestReviewRepairOwnerDecisionAccept(t *testing.T) {
	g, got := reviewRepairRun(t, leadLeavesItToOwner)
	d := checkReviewOwnerDecision(t, got, "unsure")
	if _, err := g.ResolveDecision(t.Context(), g.scope, got.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "accept"}); err != nil {
		t.Fatal(err)
	}
	done := waitForTaskState(t, g.Service, g.scope, got.ID, func(v Task) bool { return v.State == TaskDone })
	if done.State != TaskDone || g.count("w") != 2 || g.count("r") != 2 {
		t.Fatalf("state=%s runs w=%d r=%d", done.State, g.count("w"), g.count("r"))
	}
}

func TestReviewRepairOwnerDecisionRetry(t *testing.T) {
	g, got := reviewRepairRun(t, leadLeavesItToOwner)
	d := checkReviewOwnerDecision(t, got, "unsure")
	if _, err := g.ResolveDecision(t.Context(), g.scope, got.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "retry"}); err != nil {
		t.Fatal(err)
	}
	after := waitForTaskState(t, g.Service, g.scope, got.ID, func(v Task) bool {
		return g.count("w") == 3 && g.count("r") == 3 && v.State == TaskNeedsInput
	})
	if g.count("w") != 3 || g.count("r") != 3 {
		t.Fatalf("after retry: %s runs w=%d r=%d", after.State, g.count("w"), g.count("r"))
	}
	if instr := g.request("w", 2).Instructions; !strings.Contains(instr, "problem 2") {
		t.Fatalf("worker instructions missing the open finding: %q", instr)
	}
}

func TestReviewRepairOwnerDecisionWhenLeadFails(t *testing.T) {
	g, got := reviewRepairRun(t, func(ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "failed", Error: "no network"}, nil
	})
	checkReviewOwnerDecision(t, got, "")
	if g.count("w") != 2 || g.count("r") != 2 {
		t.Fatalf("runs w=%d r=%d", g.count("w"), g.count("r"))
	}
}

func TestReviewRepairOwnerDecisionWhenOwnerTakesQuestions(t *testing.T) {
	hold := make(chan struct{})
	var leadCalls atomic.Int32
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.StructuredReview {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "checked", bug("a.md", fmt.Sprintf("problem %d", try)))}, nil
		}
		write(t, filepath.Join(r.WorktreePath, "a.md"), fmt.Sprint(try))
		return ExecutionStatus{State: "completed", Summary: outputs("a.md")}, nil
	})
	g.adapters.Register(g.adapter("boss", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		leadCalls.Add(1)
		<-hold
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"owner\":true,\"why\":\"unsure\"}\n```"}, nil
	}))
	req := CreateTaskRequest{Title: "repair", Brief: "repair", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Coordinator: "boss", DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: reviewedStep()}}
	task, err := g.CreateTask(t.Context(), g.scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	cur := waitForTaskState(t, g.Service, g.scope, task.ID, func(v Task) bool {
		return leadCalls.Load() == 1 && slices.ContainsFunc(v.Decisions, func(d Decision) bool {
			return d.Status == withLead && d.Action == reviewRepair
		})
	})
	if _, err := g.PerformTaskAction(t.Context(), g.scope, task.ID, "owner", TaskActionRequest{Action: "set_questions", Questions: QuestionsOwner, ExpectedRevision: cur.Revision}); err != nil {
		t.Fatal(err)
	}
	close(hold)
	got := waitForTaskState(t, g.Service, g.scope, task.ID, func(v Task) bool {
		return v.State == TaskNeedsInput && hasPendingDecision(v.Decisions, "review_not_converging") &&
			!slices.ContainsFunc(v.Plan.Nodes, func(n PlanNode) bool { return n.Kind == answerNodeKind && !n.State.IsTerminal() })
	})
	checkReviewOwnerDecision(t, got, "")
	if g.count("w") != 2 {
		t.Fatalf("work ran %d times", g.count("w"))
	}
}

// New work before the reviewed step ends the planning, whatever the lead says
// later. The step runs again on the new input, and the review sees that result.
func TestPlanChangeWhileLeadPlansRepair(t *testing.T) {
	for _, reply := range []string{`{"owner":true,"why":"unsure"}`, `{"answer":"do this"}`} {
		hold := make(chan struct{})
		g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
			if r.StructuredReview {
				findings := []Finding{bug("w.md", fmt.Sprintf("problem %d", try))}
				if try > 2 {
					findings = nil
				}
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "checked", findings...)}, nil
			}
			name := "w.md"
			if r.NodeID == "u" {
				name = fmt.Sprintf("u%d.md", try)
			}
			write(t, filepath.Join(r.WorktreePath, name), fmt.Sprint(try))
			return ExecutionStatus{State: "completed", Summary: outputs(name)}, nil
		})
		g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
			<-hold
			return ExecutionStatus{State: "completed", Summary: "```lana-answer\n" + reply + "\n```"}, nil
		}))
		review := workStep("r", "w")
		review.Kind, review.StageID = "review", StageReview
		task, err := g.CreateTask(t.Context(), g.scope, "owner", CreateTaskRequest{Title: "repair", Brief: "write it", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Coordinator: "boss", DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: []PlanNode{workStep("u"), workStep("w", "u"), review}}})
		if err != nil {
			t.Fatal(err)
		}
		waitForTaskState(t, g.Service, g.scope, task.ID, func(v Task) bool { return v.leadHas("w") })
		if _, err := g.PerformTaskAction(t.Context(), g.scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", Steps: []ActivationStep{{ID: "u", Goal: "new upstream work"}}}); err != nil {
			t.Fatal(err)
		}
		close(hold)
		got := waitForTaskState(t, g.Service, g.scope, task.ID, over)
		if got.State != TaskDone || g.count("u") != 2 || g.count("w") != 3 || g.count("r") != 3 {
			t.Fatalf("%s: state=%s reason=%q runs u=%d w=%d r=%d", reply, got.State, got.Reason, g.count("u"), g.count("w"), g.count("r"))
		}
	}
}
