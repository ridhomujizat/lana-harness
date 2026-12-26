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
			return ExecutionStatus{State: "completed", Summary: answer}, nil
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

func TestOnlyTheLastStepOwesSharedProof(t *testing.T) {
	task := Task{
		Plan:             Plan{Nodes: []PlanNode{{ID: "a", Kind: "work", State: NodeRunning}, {ID: "b", Kind: "work", State: NodeRunning}, {ID: "r", Kind: "review", State: NodePending}}},
		EvidenceRequests: []EvidenceRequest{{ID: "shot", Kind: "image", Required: true}},
	}
	if m := task.missingEvidence("a", ""); len(m) != 0 {
		t.Fatalf("step a owes %+v while b still works", m)
	}
	task.Plan.Nodes[1].State = NodePassed
	if m := task.missingEvidence("a", ""); len(m) != 1 {
		t.Fatal("the last step owes the shared proof")
	}
}
