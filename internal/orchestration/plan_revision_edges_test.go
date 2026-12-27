package orchestration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// planEdgeCheck is a Done when command that reports its start through a marker
// file and then waits for a release file. The loop gives up after about five
// seconds, so a broken test cannot hang.
type planEdgeCheck struct{ started, release string }

func newPlanEdgeCheck(t *testing.T) planEdgeCheck {
	t.Helper()
	dir := t.TempDir()
	return planEdgeCheck{started: filepath.Join(dir, "started"), release: filepath.Join(dir, "release")}
}

func (c planEdgeCheck) item() DoneWhenItem {
	command := fmt.Sprintf("touch '%s'; i=0; while [ ! -f '%s' ]; do i=$((i+1)); [ $i -gt 100 ] && exit 9; sleep 0.05; done; echo released", c.started, c.release)
	return DoneWhenItem{ID: "wait", Text: "Slow check passes", Check: DoneWhenCheck{Kind: "command", Command: command}}
}

func (c planEdgeCheck) waitStarted(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(c.started); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the review check command never started")
}

func (c planEdgeCheck) finish(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(c.release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func planEdgeAttempts(task Task, nodeID string) []Attempt {
	var out []Attempt
	for _, a := range task.Attempts {
		if a.NodeID == nodeID {
			out = append(out, a)
		}
	}
	return out
}

func planEdgeItem(t *testing.T, task Task, id string) DoneWhenItem {
	t.Helper()
	for _, d := range task.DoneWhen {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("done when item %q not found in %+v", id, task.DoneWhen)
	return DoneWhenItem{}
}

// planEdgeReviewInChecks returns a task whose review attempt is inside
// prepareReview, with its only Done when command still running.
func planEdgeReviewInChecks(t *testing.T, reg *AdapterRegistry, check planEdgeCheck) (*Service, Task, Attempt) {
	t.Helper()
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	created, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
		Title: "Export CSV", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto,
		DoneWhen: []DoneWhenItem{check.item()}, Plan: proofPlan(),
	})
	if err != nil {
		t.Fatal(err)
	}
	check.waitStarted(t)
	task, err := s.GetTask(t.Context(), scope, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	reviews := planEdgeAttempts(task, "r")
	if len(reviews) != 1 || reviews[0].State != "running" {
		t.Fatalf("review attempts during the check = %+v, want one running", reviews)
	}
	return s, task, reviews[0]
}

func TestPlanEdgeAddedStepKeepsReviewInChecks(t *testing.T) {
	for _, order := range []string{"step ends before the review", "step ends after the review"} {
		t.Run(order, func(t *testing.T) {
			stepFirst := order == "step ends before the review"
			check := newPlanEdgeCheck(t)
			releaseStep := make(chan struct{})
			releaseStepOnce := sync.OnceFunc(func() { close(releaseStep) })
			defer releaseStepOnce()
			var reviewCalls atomic.Int32
			reg := NewAdapterRegistry()
			reg.Register(newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				if req.NodeID == "extra" {
					select {
					case <-releaseStep:
					case <-ctx.Done():
						return ExecutionStatus{}, ctx.Err()
					}
				}
				if err := os.WriteFile(filepath.Join(req.WorktreePath, req.NodeID+".txt"), []byte(req.NodeID), 0o600); err != nil {
					return ExecutionStatus{}, err
				}
				return ExecutionStatus{State: "completed", Summary: "done " + req.NodeID}, nil
			}))
			reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				reviewCalls.Add(1)
				return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
			}))
			s, task, review := planEdgeReviewInChecks(t, reg, check)

			revised, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "owner", TaskActionRequest{
				Action: "revise_plan", Steps: []ActivationStep{{ID: "extra", Title: "Extra", Goal: "Write extra", Agent: "worker"}},
			})
			if err != nil {
				t.Fatalf("revise_plan: %v", err)
			}
			if revised.PlanRevision != task.PlanRevision+1 || findPlanNode(revised.Plan.Nodes, "extra").ID == "" {
				t.Fatalf("plan revision = %d nodes = %+v, want revision %d with step extra", revised.PlanRevision, revised.Plan.Nodes, task.PlanRevision+1)
			}
			if n := reviewCalls.Load(); n != 0 {
				t.Fatalf("reviewer started %d times before the check ended", n)
			}
			if stepFirst {
				releaseStepOnce()
				waitForTaskState(t, s, task.Scope, task.ID, func(v Task) bool {
					return findPlanNode(v.Plan.Nodes, "extra").State == NodePassed
				})
			}
			check.finish(t)

			waitForTaskState(t, s, task.Scope, task.ID, func(v Task) bool {
				a := planRevisionAttempt(v.Attempts, review.ID)
				return a != nil && a.State != "running"
			})
			releaseStepOnce()
			// Any later dispatch must not replace the accepted review.
			got := waitForTaskState(t, s, task.Scope, task.ID, func(v Task) bool {
				return v.State == TaskDone || v.State == TaskNeedsInput || v.State == TaskFailed
			})
			reviews := planEdgeAttempts(got, "r")
			if len(reviews) != 1 || reviews[0].ID != review.ID || reviews[0].State != "completed" || reviews[0].PlanRevision != revised.PlanRevision {
				t.Fatalf("review attempts = %+v, want only %s completed at plan revision %d", reviews, review.ID, revised.PlanRevision)
			}
			// No review covered the added step, so one more checks the result
			// that holds both steps.
			if n := reviewCalls.Load(); n != 2 {
				t.Fatalf("reviewer calls = %d, want 2", n)
			}
			final := got.Plan.Nodes[len(got.Plan.Nodes)-1]
			finals := planEdgeAttempts(got, final.ID)
			if final.Kind != "review" || final.State != NodePassed || !slices.Contains(final.DependsOn, "extra") || len(finals) != 1 {
				t.Fatalf("final review = %+v attempts = %+v, want one passed review that covers extra", final, finals)
			}
			if files := gitTestCommand(t, got.Workspace, "ls-tree", "--name-only", finals[0].CandidateRef); !strings.Contains(files, "extra.txt") {
				t.Fatalf("final review candidate holds %q, want extra.txt", files)
			}
			if node := findPlanNode(got.Plan.Nodes, "r"); node.State != NodePassed {
				t.Fatalf("review step = %s (%s), want passed", node.State, node.Reason)
			}
			if item := planEdgeItem(t, got, "wait"); item.Status != "met" || item.CandidateRef == "" || item.CandidateRef != finals[0].CandidateRef {
				t.Fatalf("command item = %+v, want met for candidate %q", item, finals[0].CandidateRef)
			}
			var stored []CheckRecord
			for _, c := range got.Checks {
				if c.GateID == "wait" {
					stored = append(stored, c)
				}
			}
			if len(stored) != 2 || stored[0].Status != "passed" || stored[0].AttemptID != review.ID || stored[0].Observed != "released" {
				t.Fatalf("stored command checks = %+v, want the first passed for attempt %s", stored, review.ID)
			}
			if got.State != TaskDone {
				t.Fatalf("task = %s (%s), want done", got.State, got.Reason)
			}
		})
	}
}

func TestPlanEdgeChangedDoneWhenRepeatsReviewInChecks(t *testing.T) {
	check := newPlanEdgeCheck(t)
	var mu sync.Mutex
	var prompts, reviewAttempts []string
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: writeCandidate(req, 1)}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		prompts = append(prompts, req.Instructions)
		reviewAttempts = append(reviewAttempts, req.AttemptID)
		mu.Unlock()
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
	}))
	s, task, review := planEdgeReviewInChecks(t, reg, check)

	edited, err := s.PerformTaskAction(t.Context(), task.Scope, task.ID, "owner", TaskActionRequest{
		Action: "set_done_when", ExpectedRevision: task.Revision,
		DoneWhen: []DoneWhenItem{
			{ID: "exists", Text: "CSV file exists", Check: DoneWhenCheck{Kind: "command", Command: "test -s csv"}},
			{ID: "looks", Text: "CSV looks right", Check: DoneWhenCheck{Kind: "review"}},
		},
	})
	if err != nil {
		t.Fatalf("set_done_when: %v", err)
	}
	check.finish(t)

	got := waitForTaskState(t, s, task.Scope, task.ID, func(v Task) bool {
		return v.State == TaskDone || v.State == TaskNeedsInput || v.State == TaskFailed
	})
	if got.State != TaskDone {
		t.Fatalf("task = %s (%s), want done", got.State, got.Reason)
	}
	reviews := planEdgeAttempts(got, "r")
	if len(reviews) != 2 {
		t.Fatalf("review attempts = %+v, want the discarded one and a new one", reviews)
	}
	if reviews[0].ID != review.ID || reviews[0].State != "superseded" {
		t.Fatalf("first review attempt = %+v, want %s superseded", reviews[0], review.ID)
	}
	if reviews[1].State != "completed" || reviews[1].PlanRevision != edited.PlanRevision {
		t.Fatalf("second review attempt = %+v, want completed at plan revision %d", reviews[1], edited.PlanRevision)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 1 || reviewAttempts[0] != reviews[1].ID {
		t.Fatalf("reviewer ran for attempts %v, want only %s", reviewAttempts, reviews[1].ID)
	}
	if !strings.Contains(prompts[0], "CSV looks right") || strings.Contains(prompts[0], "Slow check passes") {
		t.Fatalf("reviewer did not get the new list: %s", prompts[0])
	}
	if len(got.DoneWhen) != 2 {
		t.Fatalf("done when = %+v, want the new list of two items", got.DoneWhen)
	}
	for _, id := range []string{"exists", "looks"} {
		if item := planEdgeItem(t, got, id); item.Status != "met" || item.CandidateRef != reviews[1].CandidateRef {
			t.Fatalf("item %s = %+v, want met for candidate %q", id, item, reviews[1].CandidateRef)
		}
	}
	for _, c := range got.Checks {
		if c.GateID == "wait" && c.Status == "passed" {
			t.Fatalf("a check of the old list still counts: %+v", c)
		}
	}
}

func TestPlanEdgeReopenSupersedesRunningAttempt(t *testing.T) {
	started := make(chan int32, 4)
	releases := map[int32]chan struct{}{1: make(chan struct{}), 2: make(chan struct{})}
	releaseFirst := sync.OnceFunc(func() { close(releases[1]) })
	releaseSecond := sync.OnceFunc(func() { close(releases[2]) })
	defer releaseFirst()
	defer releaseSecond()
	var calls atomic.Int32
	reg := NewAdapterRegistry()
	// The worker ignores cancellation, so the first run still delivers a result
	// after the reopen.
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if req.NodeID != "core" {
			return ExecutionStatus{State: "completed", Summary: "VERDICT: ACCEPTED"}, nil
		}
		n := calls.Add(1)
		started <- n
		if release, ok := releases[n]; ok {
			<-release
		}
		return ExecutionStatus{State: "completed", Summary: fmt.Sprintf("result %d", n), CandidateRef: fmt.Sprintf("cand-%d", n)}, nil
	}))
	waitStarted := func(want int32) {
		t.Helper()
		select {
		case n := <-started:
			if n != want {
				t.Fatalf("started run %d, want %d", n, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("run %d never started", want)
		}
	}

	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	now := time.Now().UTC()
	saveReviewB(t, s, Task{
		ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued,
		StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker",
		Plan: Plan{Revision: 1, Nodes: []PlanNode{{
			ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress, State: NodePending,
		}}},
		CreatedAt: now, UpdatedAt: now,
	})
	s.DispatchReadyNodes(t.Context(), scope, "task")
	waitStarted(1)
	running := waitForTaskState(t, s, scope, "task", func(v Task) bool {
		return len(v.Attempts) == 1 && v.Attempts[0].ExternalSessionID != ""
	})
	oldID := running.Attempts[0].ID
	running.State = TaskFailed
	running.Outcome = "failed"
	running.Revision++
	if _, err := s.store.SaveTask(t.Context(), running, running.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}

	reopened, err := s.PerformTaskAction(t.Context(), scope, "task", "owner", TaskActionRequest{Action: "reopen"})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if old := planRevisionAttempt(reopened.Attempts, oldID); old == nil || old.State != "superseded" || old.EndedAt == nil {
		t.Fatalf("old attempt after reopen = %+v, want superseded with ended_at", old)
	}
	waitStarted(2)

	releaseFirst()
	got := waitForTaskState(t, s, scope, "task", func(v Task) bool {
		old := planRevisionAttempt(v.Attempts, oldID)
		return old != nil && old.Summary == "result 1"
	})
	if old := planRevisionAttempt(got.Attempts, oldID); old.State != "superseded" || old.CandidateRef == "cand-1" {
		t.Fatalf("old attempt after its late result = %+v, want superseded without candidate", old)
	}
	if core := findPlanNode(got.Plan.Nodes, "core"); core.State != NodeRunning || core.CandidateRef != "" {
		t.Fatalf("step after the late result = %s candidate %q, want running without candidate", core.State, core.CandidateRef)
	}

	releaseSecond()
	got = waitForTaskState(t, s, scope, "task", func(v Task) bool {
		return findPlanNode(v.Plan.Nodes, "core").State == NodePassed
	})
	if core := findPlanNode(got.Plan.Nodes, "core"); core.CandidateRef != "cand-2" {
		t.Fatalf("step candidate = %q, want cand-2", core.CandidateRef)
	}
	attempts := planEdgeAttempts(got, "core")
	if len(attempts) != 2 || attempts[0].State != "superseded" || attempts[1].State != "completed" || attempts[1].PlanRevision != reopened.PlanRevision {
		t.Fatalf("attempts = %+v, want one superseded and one completed at plan revision %d", attempts, reopened.PlanRevision)
	}
	s.wg.Wait()
	if n := calls.Load(); n != 2 {
		t.Fatalf("step ran %d times, want 2", n)
	}
}

func TestPlanEdgeStartupKeepsStrandedStepForRetry(t *testing.T) {
	// The owner can retry the stranded step itself, or answer the step that
	// waits for input. Both must continue the stranded step from its commit.
	for _, retryNode := range []string{"core", "other"} {
		t.Run("retry "+retryNode, func(t *testing.T) {
			base := initTempGitRepo(t)
			baseRef := gitTestCommand(t, base, "rev-parse", "HEAD")
			wt := filepath.Join(t.TempDir(), "wt")
			gitTestCommand(t, base, "worktree", "add", "-b", "cand", wt, "HEAD")
			if err := os.WriteFile(filepath.Join(wt, "candidate.txt"), []byte("from candidate"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitTestCommand(t, wt, "add", "candidate.txt")
			gitTestCommand(t, wt, "commit", "-m", "candidate")
			candidate := gitTestCommand(t, wt, "rev-parse", "HEAD")

			var calls atomic.Int32
			coreStart := make(chan string, 4)
			reg := NewAdapterRegistry()
			reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				calls.Add(1)
				if req.NodeID == "core" {
					out, err := exec.Command("git", "-C", req.WorktreePath, "rev-parse", "HEAD").CombinedOutput()
					if err != nil {
						coreStart <- fmt.Sprintf("rev-parse: %v: %s", err, out)
					} else {
						coreStart <- strings.TrimSpace(string(out))
					}
				}
				return ExecutionStatus{State: "completed", Summary: "VERDICT: ACCEPTED"}, nil
			}))
			s := newTaskActionService(t, reg, true)
			scope := taskActionScope(t, s)
			now := time.Now().UTC()
			ended := now.Add(-time.Minute)
			saveReviewB(t, s, Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
				StageID: StageNeedYou, Revision: 1, PlanRevision: 2, Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: base,
				Plan: Plan{Revision: 2, Nodes: []PlanNode{
					{
						ID: "core", Kind: "work", Title: "Core", Goal: "Core", Assignee: "worker", StageID: StageInProgress,
						State: NodeRunning, WorktreePath: wt, WorktreeBranch: "cand", TaskOwnedWorktree: true,
					},
					{ID: "other", Kind: "work", Title: "Other", Goal: "Other", Assignee: "worker", StageID: StageInProgress, State: NodeNeedsInput},
				}},
				Attempts: []Attempt{{
					ID: "att-core", NodeID: "core", TaskID: "task", PlanRevision: 1, Sequence: 1, State: "running",
					Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: "dk-task-1-core-1", LeaseGeneration: 1,
					WorktreePath: wt, WorktreeBranch: "cand", TaskOwnedWorktree: true, BaseRef: baseRef,
					StartedAt: now.Add(-2 * time.Minute), EndedAt: &ended,
				}},
				CreatedAt: now, UpdatedAt: now,
			})

			if err := s.ReconcileOnStartup(t.Context()); err != nil {
				t.Fatal(err)
			}
			// The regular dispatch triggers must respect needs_input as well.
			s.DispatchReadyNodes(t.Context(), scope, "task")
			s.PumpQueuedTasks(t.Context())
			s.wg.Wait()
			got, err := s.GetTask(t.Context(), scope, "task")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != TaskNeedsInput || len(got.Attempts) != 1 || calls.Load() != 0 {
				t.Fatalf("after startup: state=%s attempts=%d runs=%d, want needs_input with nothing dispatched", got.State, len(got.Attempts), calls.Load())
			}
			if att := got.Attempts[0]; att.State != "superseded" || att.ReconciliationStatus != "reconciled" {
				t.Fatalf("stranded attempt = %s/%s, want superseded/reconciled", att.State, att.ReconciliationStatus)
			}
			if core := findPlanNode(got.Plan.Nodes, "core"); core.State != NodePending || core.ResumeRef != candidate {
				t.Fatalf("stranded step = %s resume_ref %q, want pending from %q", core.State, core.ResumeRef, candidate)
			}

			if _, err := s.PerformTaskAction(t.Context(), scope, "task", "owner", TaskActionRequest{Action: "retry", NodeID: retryNode}); err != nil {
				t.Fatalf("retry: %v", err)
			}
			select {
			case head := <-coreStart:
				if head != candidate {
					t.Fatalf("next attempt started at %q, want %q", head, candidate)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the stranded step never ran after retry")
			}
			got = waitForTaskState(t, s, scope, "task", func(v Task) bool {
				return findPlanNode(v.Plan.Nodes, "core").State == NodePassed
			})
			next := planRevisionAttemptForNode(got.Attempts, "core", "att-core")
			if next == nil || next.State != "completed" || next.PlanRevision != 2 {
				t.Fatalf("next attempt = %+v, want completed at plan revision 2", next)
			}
			s.wg.Wait()
		})
	}
}

// goneAfterRestart answers like a real headless tool: its process ended with
// the daemon, so there is nothing to find.
type goneAfterRestart struct{ Adapter }

func (goneAfterRestart) Reconcile(context.Context, string, string) (ExecutionStatus, bool, error) {
	return ExecutionStatus{}, false, nil
}

// A restart that kills a worker is not the worker's failure: the step runs
// again and keeps its repair retry, until restarts repeat too often.
func TestStartupRunsInterruptedStepAgain(t *testing.T) {
	for _, tc := range []struct {
		name  string
		prior int
		again bool
	}{
		{"first restart", 0, true},
		{"fourth restart in a row", 3, true},
		{"fifth restart in a row", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			reg := NewAdapterRegistry()
			reg.Register(goneAfterRestart{newFakeAdapter("worker", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
				calls.Add(1)
				return ExecutionStatus{State: "completed", Summary: "done"}, nil
			})})
			s := newTaskActionService(t, reg, true)
			scope := taskActionScope(t, s)
			now := time.Now().UTC()
			var attempts []Attempt
			for i := range tc.prior + 1 {
				att := Attempt{
					ID: fmt.Sprintf("att-%d", i+1), NodeID: "w", TaskID: "task", PlanRevision: 1, Sequence: i + 1, State: "failed",
					Error: restartInterruption, Executor: "worker", DeviceID: s.LocalDeviceID(), DispatchKey: fmt.Sprintf("dk-task-1-w-%d", i+1), StartedAt: now,
				}
				if i == tc.prior {
					att.State, att.Error = "running", ""
				}
				attempts = append(attempts, att)
			}
			saveReviewB(t, s, Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskRunning, StageID: StageInProgress,
				Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: initTempGitRepo(t),
				Plan: Plan{Revision: 1, Nodes: []PlanNode{{
					ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeRunning, RetryCount: 1, RetryLimit: 1,
				}}},
				Attempts: attempts, CreatedAt: now, UpdatedAt: now,
			})
			if err := s.ReconcileOnStartup(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := NodePassed
			if !tc.again {
				want = NodeNeedsInput
			}
			got := waitForTaskState(t, s, scope, "task", func(v Task) bool { return findPlanNode(v.Plan.Nodes, "w").State == want })
			if n := findPlanNode(got.Plan.Nodes, "w").RetryCount; n != 1 {
				t.Fatalf("retry count = %d, want it unchanged at 1", n)
			}
			if ran := calls.Load() == 1; ran != tc.again {
				t.Fatalf("worker calls = %d, want again = %v", calls.Load(), tc.again)
			}
			s.wg.Wait()
		})
	}
}

// A step works on top of the steps before it. Their files are not its edits,
// but its own edits to those files are.
func TestScopeIgnoresFilesFromEarlierSteps(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit string
		want NodeState
	}{
		{"own file only", "", NodePassed},
		{"edits a file of an earlier step", "a.txt", NodeNeedsInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewAdapterRegistry()
			reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
				files := []string{req.NodeID + ".txt"}
				if req.NodeID == "c" && tc.edit != "" {
					files = append(files, tc.edit)
				}
				for _, f := range files {
					if err := os.WriteFile(filepath.Join(req.WorktreePath, f), []byte("by "+req.NodeID), 0o600); err != nil {
						return ExecutionStatus{}, err
					}
				}
				return ExecutionStatus{State: "completed", Summary: "done"}, nil
			}))
			s := newTaskActionService(t, reg, true)
			scope := taskActionScope(t, s)
			node := func(id string, deps ...string) PlanNode {
				return PlanNode{ID: id, Kind: "work", Title: id, Goal: id, Assignee: "worker", StageID: StageInProgress, ScopePaths: []string{id + ".txt"}, DependsOn: deps}
			}
			task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{
				Title: "Scope", Workspace: initTempGitRepo(t), Autonomy: AutonomyAuto, Coordinator: "worker",
				Plan: &Plan{Nodes: []PlanNode{node("a"), node("b"), node("c", "a", "b")}},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := waitForTaskState(t, s, scope, task.ID, func(v Task) bool {
				n := findPlanNode(v.Plan.Nodes, "c")
				return n.State == NodePassed || n.State == NodeNeedsInput
			})
			if c := findPlanNode(got.Plan.Nodes, "c"); c.State != tc.want {
				t.Fatalf("step c = %s (%s), want %s", c.State, c.Reason, tc.want)
			}
			if tc.edit != "" {
				for _, a := range planEdgeAttempts(got, "c") {
					if a.Error != "out-of-scope edits detected: "+tc.edit {
						t.Fatalf("attempt error = %q, want only %s", a.Error, tc.edit)
					}
				}
			}
			s.wg.Wait()
		})
	}
}

// Only the newest question about a review waits for the owner.
func TestNewReviewQuestionReplacesOlderOnes(t *testing.T) {
	task := Task{Plan: Plan{Nodes: []PlanNode{{ID: "review", Kind: "review"}, {ID: "other", Kind: "review"}}},
		Decisions: []Decision{{ID: "plan", Kind: "plan_approval", Status: "pending"}}}
	att := &Attempt{ID: "a"}
	ask := func(node int, kind string) {
		task.askReviewOwner(&task.Plan.Nodes[node], att, nil, time.Now(), kind, kind, "retry")
	}
	ask(1, "review_unclear")
	ask(0, "review_unclear")
	ask(0, "review_unclear")
	ask(0, "review_not_converging")
	var open []string
	for _, d := range task.Decisions {
		if d.Status == "pending" {
			open = append(open, d.NodeID+" "+d.Kind)
		}
	}
	if want := []string{" plan_approval", "other review_unclear", "review review_not_converging"}; !slices.Equal(open, want) {
		t.Fatalf("open questions = %q, want %q", open, want)
	}
	task.dropReviewQuestions("review")
	if d := task.Decisions[len(task.Decisions)-1]; d.Status != "invalidated" {
		t.Fatalf("question after a new review = %s", d.Status)
	}
}
