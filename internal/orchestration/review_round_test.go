package orchestration

import (
	"path/filepath"
	"strconv"
	"testing"
)

// reviewedStep is one work step with an independent review of the same task.
func reviewedStep() []PlanNode {
	review := workStep("r", "w")
	review.Kind, review.StageID = "review", StageReview
	work := workStep("w")
	work.RetryLimit = 5
	return []PlanNode{work, review}
}

func bug(file, title string) Finding {
	return Finding{Kind: "bug", Status: "open", File: file, Title: title, Trigger: "open it", Severity: "major", Category: "correctness"}
}

// reviewRun starts a reviewed task in dir. The worker and the reviewer get the
// number of their run.
func reviewRun(t *testing.T, dir string, work func(dir string, try int), found func(try int) []Finding) (*graphRun, Task) {
	t.Helper()
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.StructuredReview {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok", found(try)...)}, nil
		}
		work(r.WorktreePath, try)
		return ExecutionStatus{State: "completed", Summary: outputs("a.md")}, nil
	})
	board, _ := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	task, err := g.CreateTask(t.Context(), g.scope, "owner", CreateTaskRequest{
		Title: "task", Brief: "write it", Workspace: dir, Autonomy: AutonomyAuto, Coordinator: "worker", BoardID: board.ID,
		DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: reviewedStep()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, waitForTaskState(t, g.Service, g.scope, task.ID, over)
}

func TestAtMostTwoReviewRounds(t *testing.T) {
	for name, dir := range map[string]func(*testing.T) string{
		"git":    initTempGitRepo,
		"folder": func(t *testing.T) string { return t.TempDir() },
	} {
		t.Run(name, func(t *testing.T) {
			// The step may retry five times, but the review repairs only once.
			g, task := reviewRun(t, dir(t),
				func(dir string, try int) { write(t, filepath.Join(dir, "a.md"), "text "+strconv.Itoa(try)) },
				func(int) []Finding { return []Finding{bug("a.md", "the text is wrong")} })
			if task.State != TaskNeedsInput || g.count("r") != 2 || g.count("w") != 2 || task.ReviewRound != 2 {
				t.Fatalf("state=%s reason=%s: %d reviews, %d work runs", task.State, task.Reason, g.count("r"), g.count("w"))
			}
			if len(task.Findings) != 1 || !task.Findings[0].blocks() || task.Findings[0].FirstRound != 1 || task.Findings[0].LastRound != 2 {
				t.Fatalf("one finding must keep its id: %+v", task.Findings)
			}
			d := task.Decisions[len(task.Decisions)-1]
			if d.Kind != "review_not_converging" || len(d.Choices) != 4 {
				t.Fatalf("question %+v", d)
			}
		})
	}
}

// The second review may report only what the repair changed, also without Git.
func TestSecondRoundInAPlainFolder(t *testing.T) {
	for name, tc := range map[string]struct {
		file  string
		line  int
		state TaskState
	}{
		"a changed file":          {file: "a.md", state: TaskNeedsInput},
		"a changed line":          {file: "a.md", line: 2, state: TaskNeedsInput},
		"an old line":             {file: "a.md", line: 1, state: TaskDone},
		"a file nobody touched":   {file: "old.md", state: TaskDone},
		"a file that Lana missed": {file: ".hidden", state: TaskNeedsInput},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "old.md"), "old")
			g, task := reviewRun(t, dir,
				func(dir string, try int) { write(t, filepath.Join(dir, "a.md"), "same\ntext "+strconv.Itoa(try)+"\n") },
				func(try int) []Finding {
					if try == 1 {
						return []Finding{bug("a.md", "the text is wrong")}
					}
					f := bug(tc.file, "another problem")
					f.Line = tc.line
					return []Finding{f}
				})
			if task.State != tc.state || g.count("r") != 2 {
				t.Fatalf("state=%s reason=%s after %d reviews: %+v", task.State, task.Reason, g.count("r"), task.Findings)
			}
		})
	}
}

func TestReviewHoldsOnlyForTheSameWork(t *testing.T) {
	_, done := reviewRun(t, t.TempDir(),
		func(dir string, _ int) { write(t, filepath.Join(dir, "a.md"), "text") },
		func(int) []Finding { return nil })
	if done.State != TaskDone {
		t.Fatalf("state=%s reason=%s", done.State, done.Reason)
	}
	for name, tc := range map[string]struct {
		change func(*Task)
		holds  bool
	}{
		"nothing changed":       {change: func(*Task) {}, holds: true},
		"a requirement waits":   {change: func(v *Task) { v.DoneWhen[0].Prior, v.DoneWhen[0].Status = "met", "open" }, holds: true},
		"a new requirement":     {change: func(v *Task) { v.DoneWhen[0].Status = "open" }},
		"other work":            {change: func(v *Task) { v.Plan.Nodes[0].CandidateRef += "x" }},
		"unknown work":          {change: func(v *Task) { v.Plan.Nodes[0].CandidateRef = "" }},
		"work still runs":       {change: func(v *Task) { v.Plan.Nodes[0].State = NodeRunning }},
		"another step":          {change: func(v *Task) { v.Plan.Nodes = append(v.Plan.Nodes, workStep("new")) }},
		"another review goal":   {change: func(v *Task) { v.Plan.Nodes[1].Goal = "look at the style" }},
		"the review is too old": {change: func(v *Task) { v.Attempts[len(v.Attempts)-1].ReviewStale = true }},
	} {
		task := cloneJSON(done)
		tc.change(&task)
		if got := task.reviewHolds(task.Plan.Nodes[1]); got != tc.holds {
			t.Errorf("%s: the review holds: %v", name, got)
		}
	}
}
