package orchestration

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func snapshot(t *testing.T, g *graphRun, id string) string {
	t.Helper()
	task, err := g.store.GetTask(t.Context(), g.scope.Key(), id)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(task)
	return string(b)
}

func (g *graphRun) tasks(t *testing.T) []Task {
	t.Helper()
	list, _, err := g.store.ListTasks(t.Context(), g.scope.Key())
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestFollowUpIsOneNewTask(t *testing.T) {
	g, _, task := oneFile(t, "")
	before := snapshot(t, g, "task")
	for _, want := range []string{"follow_up", "reopen", "request_evidence", "keep_workspace"} {
		if !slices.Contains(task.AllowedActions, want) {
			t.Fatalf("%s is missing in %v", want, task.AllowedActions)
		}
	}
	req := TaskActionRequest{Action: "follow_up", Message: "Make it blue\nand larger", CommandID: "cmd-1", ExpectedRevision: task.Revision}
	next := g.mustAct(t, "task", req)
	if next.ID == "task" || next.FollowUpOf != "task" || next.ParentTaskID != "" || next.Brief != req.Message || next.Title != "Make it blue" || len(next.DoneWhen) == 0 {
		t.Fatalf("new task %+v", next)
	}
	if next.BoardID != task.BoardID || next.Autonomy != task.Autonomy || next.Coordinator != task.Coordinator || next.Workspace != task.Workspace {
		t.Fatalf("the settings were not copied: %+v", next)
	}
	again := g.mustAct(t, "task", req)
	if again.ID != next.ID || len(g.tasks(t)) != 2 {
		t.Fatalf("a replay made another task: %s, %d tasks", again.ID, len(g.tasks(t)))
	}
	other := req
	other.Message = "something else"
	if _, err := g.act(t, "task", other); codeOf(err) != "command_conflict" {
		t.Fatalf("another payload with the same command: %v", err)
	}
	if snapshot(t, g, "task") != before {
		t.Fatal("the finished task changed")
	}

	// The choice of an agent held for the first task only.
	answerStages(t, g.Service, g.scope, next.ID, "worker")
	done := waitForTaskState(t, g.Service, g.scope, next.ID, over)
	if done.State != TaskDone {
		t.Fatalf("follow-up: state=%s reason=%s %+v", done.State, done.Reason, done.Decisions)
	}
	third := g.mustAct(t, next.ID, TaskActionRequest{Action: "follow_up", Message: "Now in green"})
	if third.FollowUpOf != next.ID || !strings.Contains(third.Inherited, "Make it blue") || strings.Contains(third.Inherited, "do w") {
		t.Fatalf("a chain links to its predecessor only: %+v %s", third.FollowUpOf, third.Inherited)
	}
}

func TestReopenOfDoneTaskMakesAFollowUp(t *testing.T) {
	g, _, _ := oneFile(t, "")
	before := snapshot(t, g, "task")
	if _, err := g.act(t, "task", TaskActionRequest{Action: "follow_up"}); codeOf(err) != "invalid_request" {
		t.Fatalf("a follow-up without words: %v", err)
	}
	next := g.mustAct(t, "task", TaskActionRequest{Action: "reopen", NodeID: "w", Reason: "too short"})
	if next.FollowUpOf != "task" || !strings.Contains(next.Brief, "do w") || !strings.Contains(next.Brief, "too short") {
		t.Fatalf("reopen: %+v", next.Brief)
	}
	for _, action := range []string{"start", "move", "retry", "cancel", "revise_plan"} {
		if _, err := g.act(t, "task", TaskActionRequest{Action: action, NodeID: "w", StageID: StageInProgress}); codeOf(err) != "task_done" {
			t.Errorf("%s changed a finished task: %v", action, err)
		}
	}
	if snapshot(t, g, "task") != before {
		t.Fatal("the finished task changed")
	}
}

// More proof of a finished result is a task of its own that changes no file.
func TestOptionalProofOfADoneTask(t *testing.T) {
	dir := initTempGitRepo(t)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "proof" {
			if readFile(t, filepath.Join(r.WorktreePath, "a.txt")) != "a" {
				t.Error("the proof step does not see the result")
			}
			write(t, filepath.Join(r.EvidenceDir, "run.log"), "works")
			return ExecutionStatus{State: "completed", Summary: "captured"}, nil
		}
		write(t, filepath.Join(r.WorktreePath, "a.txt"), "a")
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	g.startIn(t, dir, []PlanNode{workStep("w"), workStep("v", "w")})
	if task := g.wait(t, over); task.State != TaskDone {
		t.Fatalf("a task without proof must end: %s %s", task.State, task.Reason)
	}
	g.wg.Wait()
	before, head := snapshot(t, g, "task"), runGit(t, dir, "rev-parse", "HEAD")
	next := g.mustAct(t, "task", TaskActionRequest{Action: "request_evidence", CommandID: "p", EvidenceRequests: []EvidenceRequest{{Kind: "text", Description: "The log", Required: true}}})
	done := waitForTaskState(t, g.Service, g.scope, next.ID, over)
	if done.State != TaskDone || done.FollowUpOf != "task" || g.count("proof") != 1 || len(done.Evidence) != 1 || done.Evidence[0].Status != "valid" {
		t.Fatalf("proof: state=%s reason=%s evidence=%+v", done.State, done.Reason, done.Evidence)
	}
	if snapshot(t, g, "task") != before || runGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("the proof changed the finished task or the project")
	}
}

func TestFollowUpInheritsWhatStillHolds(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == planNodeID {
			return ExecutionStatus{State: "completed", Summary: "no plan"}, nil
		}
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	board, _ := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	art := func(id, name, kind, text string) Artifact {
		a := Artifact{ID: id, Name: name, Kind: kind, Version: 3, Valid: true, Validation: ArtifactVerified, Digest: textDigest(text), CreatedAt: now}
		if kind == KindContract {
			a.Summary = text
		} else {
			a.Path, a.ProducerNode = name, "w"
		}
		return a
	}
	step := workStep("w")
	step.State = NodePassed
	saveReviewB(t, g.Service, Task{
		ID: "task", Key: "RES-1", Title: "Shop page", Brief: "Build the shop", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID, State: TaskDone, StageID: StageDone,
		Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: dir, Plan: Plan{Revision: 1, Nodes: []PlanNode{step}}, CreatedAt: now, DoneAt: &now,
		Attempts: []Attempt{{ID: "att", NodeID: "w", State: "completed", Summary: "Made the page.\n- worker: not a list entry"}},
		Decisions: []Decision{
			{ID: "d1", Kind: workerQuestion, Status: "resolved", Reason: "Which currency?", Resolution: "Rupiah"},
			{ID: "d2", Kind: workerQuestion, Status: "invalidated", Reason: "Old question?", Resolution: "No"},
		},
		Artifacts: []Artifact{art("a1", "same.txt", "output", "same"), art("a2", "edited.txt", "output", "first"), art("a3", "gone.txt", "output", "x"), art("a4", "API", KindContract, "GET /items")},
	})
	write(t, filepath.Join(dir, "same.txt"), "same")
	write(t, filepath.Join(dir, "edited.txt"), "second")

	next := g.mustAct(t, "task", TaskActionRequest{Action: "follow_up", Message: "Add a cart"})
	for _, want := range []string{"RES-1", "Build the shop", "Made the page.", "Which currency?", "Rupiah", "GET /items", "same.txt (same.txt, version 3): unchanged", "edited.txt (edited.txt, version 3): changed", "gone.txt (gone.txt, version 3): not there"} {
		if !strings.Contains(next.Inherited, want) {
			t.Errorf("%q is missing in:\n%s", want, next.Inherited)
		}
	}
	if strings.Contains(next.Inherited, "Old question") {
		t.Error("a dropped decision was inherited")
	}
	if c := next.contract("api"); c == nil || c.Version != 3 || c.TaskID != next.ID || c.ID == "a4" {
		t.Fatalf("contract %+v", c)
	}
	answerStages(t, g.Service, g.scope, next.ID, "worker")
	done := waitForTaskState(t, g.Service, g.scope, next.ID, over)
	lead := g.request(planNodeID, 0)
	if !strings.Contains(lead.Instructions, "Rupiah") || strings.Contains(lead.Instructions, "\n- worker: not a list entry") {
		t.Fatalf("the lead reads:\n%s", lead.Instructions)
	}
	var worker string
	for _, n := range done.Plan.Nodes {
		if n.Kind == "work" && n.State != NodeSkipped {
			worker = g.request(n.ID, 0).Instructions
		}
	}
	if strings.Count(worker, "Which currency?") != 1 {
		t.Fatalf("the worker must read it once:\n%s", worker)
	}
}

// Nothing changes a Done task from outside. More work is a follow-up.
func TestDoneTaskIsFinal(t *testing.T) {
	g, dir, before := oneFile(t, "mine")
	write(t, filepath.Join(dir, "notes.md"), "two")
	for action, req := range map[string]TaskActionRequest{
		"record_artifact":   {Artifact: &Artifact{Name: "notes.md", Path: "notes.md", ProducerNode: "w"}},
		"record_check":      {Check: &CheckRecord{Name: "size", NodeID: "w", Status: "failed"}},
		"set_done_when":     {DoneWhen: []DoneWhenItem{goalItem("new")}},
		"propose_done_when": {DoneWhen: []DoneWhenItem{goalItem("new")}},
		"edit_plan":         {Steps: []ActivationStep{{ID: "w", Goal: "other"}}},
		"restore_plan":      {},
		"set_strategy":      {Strategy: "parallel"},
		"start":             {},
		"retry":             {NodeID: "w"},
	} {
		req.Action = action
		if _, err := g.act(t, "task", req); codeOf(err) != "task_done" {
			t.Errorf("%s: %v", action, err)
		}
	}
	after, err := g.GetTask(t.Context(), g.scope, "task")
	if err != nil || after.State != TaskDone || after.Revision != before.Revision {
		t.Fatalf("state=%s revision %d, before %d, %v", after.State, after.Revision, before.Revision, err)
	}
}
