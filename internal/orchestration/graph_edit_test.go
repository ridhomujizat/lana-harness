package orchestration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// diamond is A -> B,C -> D with a review at the end. A is done and C runs.
func diamond(t *testing.T) (*Service, Scope, Task) {
	t.Helper()
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	a, b, c, d := workStep("a"), workStep("b", "a"), workStep("c", "a"), workStep("d", "b", "c")
	a.State, c.State = NodePassed, NodeRunning
	b.ScopePaths = []string{"api/"}
	review := PlanNode{ID: "review", Kind: "review", Title: "Review", Role: RoleReviewer, Assignee: "worker", StageID: StageReview, State: NodePending, DependsOn: []string{"d"}}
	task := Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning, StageID: StageInProgress,
		Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Reviewer: "worker",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{a, b, c, d, review}},
		Attempts: []Attempt{
			{ID: "att-a", NodeID: "a", TaskID: "task", PlanRevision: 1, State: "completed", Executor: "worker", Summary: "a is done"},
			{ID: "att-c", NodeID: "c", TaskID: "task", PlanRevision: 1, State: "running", Executor: "worker", DeviceID: s.LocalDeviceID()},
		},
	}
	if err := ValidatePlan(&task.Plan); err != nil {
		t.Fatal(err)
	}
	saveReviewB(t, s, task)
	return s, scope, task
}

func wantCode(t *testing.T, err error, code string) CodedError {
	t.Helper()
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
	return *ce
}

func refIDs(refs []StepRef) (ids []string) {
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestRemovingTheMandatoryReviewIsRefused(t *testing.T) {
	s, scope, task := diamond(t)
	for name, req := range map[string]TaskActionRequest{
		"chat text":          {Action: "revise_plan", ChatInstruction: "Hapus langkah review"},
		"chat with selected": {Action: "chat_revise", NodeID: "review", ChatInstruction: "Hapus langkah ini"},
		"english":            {Action: "revise_plan", ChatInstruction: "Remove the review step"},
		"skip":               {Action: "revise_plan", ChatInstruction: "Lewati langkah review"},
		"structured":         {Action: "edit_plan", Edits: []PlanEdit{{Op: "remove", NodeID: "review"}}},
		"steps":              {Action: "revise_plan", RemoveSteps: []string{"review"}},
		"whole plan":         {Action: "revise_plan", Plan: &Plan{Nodes: task.Plan.Nodes[:4]}},
		"skip action":        {Action: "skip", NodeID: "review", Reason: "no time"},
	} {
		t.Run(name, func(t *testing.T) {
			if req.Action != "skip" {
				_, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
				wantCode(t, err, "review_protected")
			}
			_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
			wantCode(t, err, "review_protected")
			got, _ := s.GetTask(t.Context(), scope, task.ID)
			if got.Revision != task.Revision || len(got.Plan.Nodes) != 5 || findPlanNode(got.Plan.Nodes, "review").State != NodePending {
				t.Fatalf("the plan changed: %v", stepIDs(got))
			}
		})
	}
}

func TestUnclearTextNeverBecomesAStep(t *testing.T) {
	s, scope, task := diamond(t)
	for _, c := range []struct{ node, text string }{
		{"", "Yang tadi kurang bagus"},
		{"b", "Jangan hapus langkah ini"},
		{"b", "Kenapa langkah ini dihapus?"},
		{"b", "Hapus langkah d"},
		{"b", "Hapus langkah ini dan tambahkan tes"},
		{"b", "Tambahkan langkah"},
		{"b", "Tambahkan validasi ke langkah ini"},
		{"", "Tambahkan tes paralel"},
		{"", "Hapus langkah"},
		{"gone", "Hapus langkah ini"},
	} {
		_, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "revise_plan", NodeID: c.node, ChatInstruction: c.text})
		ce := wantCode(t, err, "edit_unclear")
		if q, _ := ce.Details["question"].(string); q == "" {
			t.Errorf("%q: no question", c.text)
		}
		if targets, _ := ce.Details["targets"].([]StepRef); len(targets) != 5 {
			t.Errorf("%q: targets = %v", c.text, ce.Details["targets"])
		}
	}
	if got, _ := s.GetTask(t.Context(), scope, task.ID); got.Revision != task.Revision || len(got.Plan.Nodes) != 5 {
		t.Fatalf("the plan changed: %v", stepIDs(got))
	}
}

// Both routes add E beside B: it waits for A, joins D, and C goes on.
func TestAddParallelJoinsTheNextStepAndKeepsRunningWork(t *testing.T) {
	for name, req := range map[string]TaskActionRequest{
		"chat text":  {Action: "revise_plan", NodeID: "b", ChatInstruction: "Tambahkan tes paralel"},
		"english":    {Action: "revise_plan", NodeID: "b", ChatInstruction: "Please add tests in parallel"},
		"structured": {Action: "edit_plan", Edits: []PlanEdit{{Op: "add_parallel", NodeID: "b", Step: &ActivationStep{Title: "Tests", Goal: "Write tests"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task := diamond(t)
			prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
			if err != nil {
				t.Fatal(err)
			}
			im := prev.Impact
			if im == nil || len(im.Added) != 1 || !slices.Equal(refIDs(im.Dependencies), []string{"d"}) || len(im.Stopped)+len(im.Removed)+len(im.Changed) != 0 || !slices.Equal(refIDs(im.Kept), []string{"a", "c"}) {
				t.Fatalf("impact = %+v", im)
			}
			if got, _ := s.GetTask(t.Context(), scope, task.ID); got.Revision != 1 || len(got.Plan.Nodes) != 5 {
				t.Fatal("a preview must not change the task")
			}

			req.PreviewID, req.CommandID, req.ExpectedRevision = prev.ID, "cmd-1", task.Revision
			if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req); err != nil {
				t.Fatal(err)
			}
			again, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
			if err != nil {
				t.Fatalf("replay: %v", err)
			}
			// Read it back from the store, as after a reload.
			got, _ := s.GetTask(t.Context(), scope, task.ID)
			if again.Revision != got.Revision || got.PlanRevision != 2 || len(got.Plan.Nodes) != 6 {
				t.Fatalf("replay has a second effect: revision %d and %d, plan %d, steps %v", again.Revision, got.Revision, got.PlanRevision, stepIDs(got))
			}
			e := findPlanNode(got.Plan.Nodes, im.Added[0].ID)
			if e.Kind != "work" || e.State != NodePending || !slices.Equal(e.DependsOn, []string{"a"}) || e.Assignee != "worker" || !slices.Equal(e.ScopePaths, []string{"api/"}) {
				t.Fatalf("e = %+v", e)
			}
			if d := findPlanNode(got.Plan.Nodes, "d"); !slices.Contains(d.DependsOn, e.ID) || len(d.DependsOn) != 3 {
				t.Fatalf("d waits for %v", d.DependsOn)
			}
			if c := planRevisionAttempt(got.Attempts, "att-c"); c.State != "running" || c.PlanRevision != 2 || findPlanNode(got.Plan.Nodes, "c").State != NodeRunning {
				t.Fatalf("c did not go on: %+v", c)
			}
			if h := got.PlanHistory; len(h) != 1 || h[0].Revision != 2 || h[0].Actor != "owner" || !slices.Equal(h[0].Added, []string{e.ID}) || !slices.Equal(h[0].Changed, []string{"d"}) {
				t.Fatalf("history = %+v", h)
			}
		})
	}
}

func TestPreviewIsBoundToTheExactChange(t *testing.T) {
	s, scope, task := diamond(t)
	req := TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: "Build the new API"}}}}
	prev, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	altered := req
	altered.PreviewID = prev.ID
	altered.Edits = []PlanEdit{{Op: "edit", NodeID: "c", Step: &ActivationStep{Goal: "Build the new API"}}}
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", altered)
	wantCode(t, err, "preview_mismatch")

	req.PreviewID = prev.ID
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "lana", req)
	wantCode(t, err, "stale_preview")

	// Another change comes first, so what the owner saw is no longer true.
	if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "b", Step: &ActivationStep{Title: "Docs"}}}}); err != nil {
		t.Fatal(err)
	}
	_, err = s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
	wantCode(t, err, "stale_preview")
	if got, _ := s.GetTask(t.Context(), scope, task.ID); findPlanNode(got.Plan.Nodes, "b").Goal != "do b" {
		t.Fatal("a refused proposal changed the plan")
	}
}

func TestEditsAreValidatedAtPreviewAndApply(t *testing.T) {
	s, scope, task := diamond(t)
	for name, c := range map[string]struct {
		req  TaskActionRequest
		want error
	}{
		"cycle":              {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "set_dependencies", NodeID: "a", DependsOn: []string{"d"}}}}, ErrCycleDetected},
		"unknown step":       {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "set_dependencies", NodeID: "b", DependsOn: []string{"nobody"}}}}, ErrInvalidGraph},
		"duplicate id":       {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "add_after", NodeID: "b", Step: &ActivationStep{ID: "c", Title: "x"}}}}, ErrInvalidGraph},
		"no such step":       {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "zzz", Step: &ActivationStep{Goal: "x"}}}}, ErrNotFound},
		"input nobody makes": {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "d", Step: &ActivationStep{Inputs: []StepInput{{Step: "a", Name: "the schema"}}}}}}, ErrInvalidGraph},
		"unknown contract":   {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Contracts: []string{"API"}}}}}, ErrInvalidGraph},
		"unknown op":         {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "explode", NodeID: "b"}}}, ErrInvalidInput},
		"nothing":            {TaskActionRequest{Action: "edit_plan"}, ErrInvalidInput},
		"files outside":      {TaskActionRequest{Action: "edit_plan", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{ScopePaths: []string{"../etc"}}}}}, ErrInvalidGraph},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.PreviewTaskAction(t.Context(), scope, task.ID, "owner", c.req); !errors.Is(err, c.want) {
				t.Errorf("preview: %v, want %v", err, c.want)
			}
			if _, err := s.PerformTaskAction(t.Context(), scope, task.ID, "owner", c.req); !errors.Is(err, c.want) {
				t.Errorf("apply: %v, want %v", err, c.want)
			}
		})
	}
	if got, _ := s.GetTask(context.Background(), scope, task.ID); got.Revision != task.Revision {
		t.Fatal("a refused edit changed the task")
	}
}

// A plan change can give the task the name that fits it. One that waits for the
// owner renames the task only with the owner's yes.
func TestPlanChangeRenamesTheTask(t *testing.T) {
	s, scope, task := diamond(t)
	edit := TaskActionRequest{Action: "edit_plan", Title: " Opens at 7 ", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: "Opens at 7"}}}}
	got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "worker", edit)
	if err != nil || got.Title != "Opens at 7" {
		t.Fatalf("title %q, %v", got.Title, err)
	}
	edit.Title, edit.Edits = "", []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: "Opens at 7 sharp"}}}
	if got, err = s.PerformTaskAction(t.Context(), scope, task.ID, "worker", edit); err != nil || got.Title != "Opens at 7" {
		t.Fatalf("a change without a name: title %q, %v", got.Title, err)
	}
	edit.Title, edit.Edits = "Closed", []PlanEdit{{Op: "remove", NodeID: "b"}}
	got, err = s.PerformTaskAction(t.Context(), scope, task.ID, "worker", edit)
	if err != nil {
		t.Fatal(err)
	}
	d := pendingOf(got, planChangeKind)
	if d == nil || got.Title != "Opens at 7" || !strings.Contains(d.Reason, `renames the task to "Closed"`) {
		t.Fatalf("title %q, question %+v", got.Title, d)
	}
	if got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err != nil || got.Title != "Closed" {
		t.Fatalf("after the approval: title %q, %v", got.Title, err)
	}
}

// Replacing all the work keeps the review: it moves behind the new steps, and a
// request that removes it too is refused.
func TestReplacedWorkKeepsItsReview(t *testing.T) {
	s, scope, task := diamond(t)
	task.ID, task.Attempts = "fresh", nil // Nothing of it ran yet.
	for i := range task.Plan.Nodes {
		task.Plan.Nodes[i].State = NodePending
	}
	saveReviewB(t, s, task)
	act := func(req TaskActionRequest) (Task, error) {
		return s.PerformTaskAction(t.Context(), scope, task.ID, "owner", req)
	}
	step := func(id string, on ...string) ActivationStep {
		return ActivationStep{ID: id, Title: id, Goal: "Write " + id, Agent: "worker", DependsOn: on}
	}
	req := TaskActionRequest{Action: "revise_plan", Steps: []ActivationStep{step("x"), step("y", "x"), step("z", "x")}, RemoveSteps: []string{"a", "b", "c", "d", "review"}}
	if _, err := act(req); err == nil || !strings.Contains(err.Error(), "review") {
		t.Fatalf("the review went away with the work: %v", err)
	}
	req.RemoveSteps = []string{"a", "b", "c", "d"}
	got, err := act(req)
	if err != nil {
		t.Fatal(err)
	}
	if deps := sortedStrings(findPlanNode(got.Plan.Nodes, "review").DependsOn); !slices.Equal(deps, []string{"y", "z"}) {
		t.Fatalf("the review waits for %v", deps)
	}
	if work := reviewedWork(got.Plan); len(work) != 3 {
		t.Fatalf("the review looks at %v", work)
	}
	got, err = act(TaskActionRequest{Action: "revise_plan", Steps: []ActivationStep{step("last", "y", "z")}})
	if work := reviewedWork(got.Plan); err != nil || len(work) != 4 {
		t.Fatalf("a step at the end has no review: %v, %v", work, err)
	}
}

// Every worker reads the brief, so a plan change can correct it. Once the plan
// is approved, or when the owner wrote it, the owner decides.
func TestPlanChangeCorrectsTheBrief(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Task)
		asks   bool
	}{
		"a draft from a chat": {func(v *Task) {
			v.SourceSessionID, v.State = "chat", TaskNeedsInput
			v.Decisions = []Decision{{ID: "d", Kind: "plan_approval", Status: "pending", Choices: []string{"approve"}}}
		}, false},
		"a draft of the owner": {func(v *Task) {
			v.State = TaskNeedsInput
			v.Decisions = []Decision{{ID: "d", Kind: "plan_approval", Status: "pending", Choices: []string{"approve"}}}
		}, true},
		"work that runs": {func(v *Task) { v.SourceSessionID = "chat" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, scope, task := diamond(t)
			task.ID, task.Brief = "other", "Use the folder old/"
			c.change(&task)
			saveReviewB(t, s, task)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, "worker", TaskActionRequest{Action: "edit_plan", Brief: "Use the folder new/", Edits: []PlanEdit{{Op: "edit", NodeID: "b", Step: &ActivationStep{Goal: "Write new/b"}}}})
			if err != nil {
				t.Fatal(err)
			}
			d := pendingOf(got, planChangeKind)
			if (d != nil) != c.asks || d != nil && !strings.Contains(d.Reason, "Use the folder new/") || (got.Brief == "Use the folder new/") == c.asks {
				t.Fatalf("brief %q, question %+v", got.Brief, d)
			}
			if d == nil {
				return
			}
			if got, err = s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err != nil || got.Brief != "Use the folder new/" {
				t.Fatalf("after the approval: brief %q, %v", got.Brief, err)
			}
		})
	}
}
