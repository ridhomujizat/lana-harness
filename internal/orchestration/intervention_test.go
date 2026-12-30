package orchestration

import (
	"fmt"
	"path/filepath"
	"strings"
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
