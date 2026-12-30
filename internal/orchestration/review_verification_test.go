package orchestration

import (
	"strings"
	"testing"
)

func TestReviewVerificationDoesNotReassignWork(t *testing.T) {
	for _, mode := range []string{"verified", "unavailable", "repeated", "owner"} {
		t.Run(mode, func(t *testing.T) {
			reply := `{"owner":false,"answer":"See the live run in the report"}`
			if mode == "unavailable" {
				reply = `{"owner":true,"why":"Need a browser capture"}`
			}
			a := newAsker(t, func(int) string { return "" }, "```lana-answer\n"+reply+"\n```")
			a.review = func(r ExecutionRequest, n int) string {
				if n == 1 || mode == "repeated" {
					return fakeStructuredReview(r, "needs_verification", "Missing a real browser capture")
				}
				return fakeStructuredReview(r, "met", "Checked the live run")
			}
			req := CreateTaskRequest{DoneWhen: []DoneWhenItem{goalItem("csv")}, Plan: &Plan{Nodes: []PlanNode{
				{ID: "db", Title: "DB", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress},
				{ID: "review", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "lead", StageID: StageReview, DependsOn: []string{"db"}},
			}}}
			if mode == "owner" {
				req.Questions = QuestionsOwner
			}
			task := a.task(t, req)
			got := waitForTaskState(t, a.Service, a.scope, task.ID, func(x Task) bool { return x.State.IsTerminal() || x.State == TaskNeedsInput })
			if len(a.seen("db")) != 1 || got.RepairCount != 0 || got.RepairPending {
				t.Fatalf("work rerun: %v repairs %d", len(a.seen("db")), got.RepairCount)
			}
			answers := a.seen("answer")
			if mode == "owner" {
				if len(answers) != 0 || got.State != TaskNeedsInput {
					t.Fatal(got.State, len(answers))
				}
				return
			}
			if len(answers) != 1 || !strings.Contains(answers[0].Instructions, "Missing a real browser capture") {
				t.Fatalf("state=%s lead calls=%d decisions=%+v", got.State, len(answers), got.Decisions)
			}
			if mode == "verified" {
				reviews := a.seen("review")
				if got.State != TaskDone || len(reviews) != 2 || !strings.Contains(reviews[1].PriorDiagnostic, "See the live run") {
					t.Fatalf("state=%s reviews=%d decisions=%+v", got.State, len(reviews), got.Decisions)
				}
			} else if got.State != TaskNeedsInput || got.DoneWhen[0].Status == "met" {
				t.Fatal(got.State, got.DoneWhen)
			}
		})
	}
}

func TestReviewResetsPriorCandidateResults(t *testing.T) {
	task := Task{}
	for _, status := range []string{"not_met", "needs_owner", "met", "accepted"} {
		d := goalItem(status)
		d.Status, d.Reason, d.CandidateRef = status, "old reason", "old"
		task.DoneWhen = append(task.DoneWhen, d)
	}
	s := &Service{}
	s.checkItems(t.Context(), &task, PlanNode{}, Attempt{}, "", "new")
	for _, d := range task.DoneWhen {
		if d.ID == "accepted" && d.Status == "accepted" {
			continue
		}
		if d.Status != "open" || d.Reason != "" || d.CandidateRef != "" {
			t.Fatal(d)
		}
	}
}

func TestReviewProofGapDoesNotHideDefect(t *testing.T) {
	_, task := runDoneWhen(t, 3, []DoneWhenItem{goalItem("csv")}, writeCandidate, func(r ExecutionRequest, i int) string {
		if i == 1 {
			return fakeStructuredReview(r, "needs_verification", "Missing screenshot", Finding{Kind: "bug", Title: "wrong delimiter", File: "csv", Line: 1, Trigger: "export"})
		}
		return fakeStructuredReview(r, "met", "checked fixed export")
	})
	if task.RepairCount != 1 || task.State != TaskDone {
		t.Fatal(task.State, task.RepairCount, task.Findings)
	}
}

func TestReviewFormatDiagnostics(t *testing.T) {
	for answer, want := range map[string]string{"no result": "complete fenced", "```lana-review\n{\n```": "valid JSON", "```lana-review\n{}\n```": "results array"} {
		if _, err := parseReview(answer, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: %v", answer, err)
		}
	}
	prompt := fitArgument(formatScopedPrompt(ExecutionRequest{StructuredReview: true, Role: RoleReviewer, Instructions: strings.Repeat("x", maxArgument*2) + Task{DoneWhen: []DoneWhenItem{goalItem("csv")}}.reviewPrompt()}))
	for _, want := range []string{"csv", "needs_verification", "```lana-review\n", `"findings":[]`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("lost %q", want)
		}
	}
}

func TestVerificationLeadOnlySeesCurrentProof(t *testing.T) {
	task := Task{Plan: Plan{Nodes: []PlanNode{{ID: "review", Kind: "review"}}}, Evidence: []Evidence{
		{ID: "live-report", CandidateRef: "current", Status: "valid", Excerpt: "three agents visible"},
		{ID: "old-report", CandidateRef: "previous", Status: "valid", Excerpt: "old observation"},
		{ID: "invalid-report", CandidateRef: "current", Status: "outdated", Excerpt: "withdrawn observation"},
	}}
	prompt := task.answerInstructions(Decision{Action: verifyCandidate, NodeID: "review", CandidateRef: "current"})
	if !strings.Contains(prompt, "three agents visible") || strings.Contains(prompt, "old observation") || strings.Contains(prompt, "withdrawn observation") {
		t.Fatal("wrong evidence in lead prompt")
	}
}
