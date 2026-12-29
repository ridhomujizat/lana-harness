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

// jobs counts what runs, and lets every job wait for the test.
type jobs struct {
	mu      sync.Mutex
	order   []string // task/step of every start
	running map[string]int
	most    int
	twice   []string
	next    chan struct{}
	empty   map[string]bool // accounts without quota
}

func (j *jobs) run(ctx context.Context, r ExecutionRequest) (ExecutionStatus, error) {
	key := r.TaskID + "/" + r.NodeID
	j.mu.Lock()
	j.order = append(j.order, key+" "+r.ProfileID+" "+r.AccountLabel)
	j.running[key]++
	if j.running[key] > 1 {
		j.twice = append(j.twice, key)
	}
	sum := 0
	for _, n := range j.running {
		sum += n
	}
	j.most = max(j.most, sum)
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		j.running[key]--
		j.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return ExecutionStatus{}, ctx.Err()
	case <-j.next:
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.empty[r.AccountLabel] {
		return noQuotaLeft(r.ProfileID, ", resets in 3h"), nil
	}
	return ExecutionStatus{State: "completed", Summary: "done", Usage: UsageMetrics{InputTokens: 100}}, nil
}

func (j *jobs) started() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.order)
}

func (j *jobs) waitFor(t *testing.T, n int) []string {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got := j.started(); len(got) >= n {
			return got
		}
	}
	t.Fatalf("only %d of %d starts: %v", len(j.started()), n, j.started())
	return nil
}

// Twelve independent jobs of three tasks in two projects share four slots. One
// plan runs out, and Lana restarts in the middle.
func TestTwelveJobsOnFourSlots(t *testing.T) {
	j := &jobs{running: map[string]int{}, next: make(chan struct{}), empty: map[string]bool{}}
	plan := newFakeAdapter("plan", fullCaps(true), j.run)
	other := newFakeAdapter("other", fullCaps(false), j.run)
	store := NewMemStore()
	open := func() *Service {
		reg := NewAdapterRegistry()
		reg.Register(plan)
		reg.Register(other)
		s := NewService(ServiceOptions{
			Store: store, Adapters: reg, EvidenceHome: t.TempDir(), LocalDeviceID: "here",
			Catalog:   &testCatalog{deviceID: "here", accounts: accountsOf("plan", CatalogAccount{Ref: "r1", Label: "first", Priority: 1}, CatalogAccount{Ref: "r2", Label: "second", Priority: 2}, CatalogAccount{Ref: "r3", Label: "paid", Priority: 3, Paid: true})},
			Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 8, AvailRAMMB: 8192}}),
		})
		s.admission.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 4, MaxScopeConcurrent: 4})
		t.Cleanup(s.Close)
		return s
	}
	s := open()
	create := func(project, id string, steps int) {
		scope := Scope{Kind: ScopeProject, ProjectID: project}
		board, err := s.EnsureDefaultBoard(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		for i := range board.Stages {
			board.Stages[i].Gates = nil
			if board.Stages[i].Kind == StageInProgress {
				board.Stages[i].RolePolicies = workersOf(board.Stages[i].ID, "plan")
			}
		}
		if err := store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: project, Version: board.Version, Stages: board.Stages}, nil); err != nil {
			t.Fatal(err)
		}
		task := Task{ID: id, Title: id, Scope: scope, ProjectID: project, BoardID: board.ID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "plan", Plan: Plan{Revision: 1}}
		for i := range steps {
			n := PlanNode{ID: fmt.Sprint("s", i), Title: "step", Kind: "work", StageID: StageInProgress, State: NodePending, DependsOn: []string{}, RetryLimit: 1}
			if i == steps-1 {
				n.ProfileID, n.ChoiceID, n.Assignee, n.Pinned = "other", "other", "other", true
			}
			task.Plan.Nodes = append(task.Plan.Nodes, n)
		}
		saveReviewB(t, s, task)
		s.DispatchReadyNodes(t.Context(), scope, id)
	}
	create("p", "a", 6)
	j.waitFor(t, 4)
	create("p", "b", 3)
	create("q", "c", 3)
	if got := j.started(); len(got) != 4 {
		t.Fatalf("%d jobs run on four slots: %v", len(got), got)
	}

	// Running work goes on, and every free slot goes to the one that has least.
	for n := 5; n <= 8; n++ {
		j.next <- struct{}{}
		j.waitFor(t, n)
	}
	count := func(list []string, task string) (n int) {
		for _, v := range list {
			if strings.HasPrefix(v, task+"/") {
				n++
			}
		}
		return n
	}
	wave := j.started()[4:8]
	if count(wave, "c") < 1 || count(wave, "b") < 1 || count(wave, "a") > 2 {
		t.Fatalf("the free slots went to %v", wave)
	}

	// Lana stops. Two of the four runs go on without it, two are gone.
	s.Close()
	kept := map[string]bool{}
	tasks, _ := store.ListAllActiveTasks(t.Context())
	for _, task := range tasks {
		for _, a := range task.Attempts {
			if a.State != "running" {
				continue
			}
			state := "gone"
			if len(kept) < 2 {
				state, kept[a.ID] = "running", true
			}
			ad := plan
			if a.Executor == "other" {
				ad = other
			}
			ad.reconciles[a.DispatchKey] = ExecutionStatus{State: state}
		}
	}
	if len(kept) != 2 {
		t.Fatalf("kept %v", kept)
	}
	s = open()
	if err := s.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.PumpQueuedTasks(t.Context())
	time.Sleep(50 * time.Millisecond)
	if n, _ := s.admission.ActiveCounts(""); n != 4 {
		t.Fatalf("%d slots are in use after the restart", n)
	}

	// The first plan is empty from now on. Everything still ends.
	j.mu.Lock()
	j.empty["first"] = true
	j.mu.Unlock()
	close(j.next)
	for id, project := range map[string]string{"a": "p", "b": "p", "c": "q"} {
		task := waitForTaskState(t, s, Scope{Kind: ScopeProject, ProjectID: project}, id, func(v Task) bool { return v.State == TaskDone || v.State == TaskNeedsInput })
		if task.State != TaskDone {
			t.Fatalf("task %s: %s %s", id, task.State, task.Reason)
		}
		ended := map[string]int{}
		for _, a := range task.Attempts {
			if a.State == "completed" {
				ended[a.NodeID]++
			}
		}
		for i, n := range task.Plan.Nodes {
			if ended[n.ID] != 1 {
				t.Fatalf("step %s/%s ended %d times", id, n.ID, ended[n.ID])
			}
			if i == len(task.Plan.Nodes)-1 && n.ProfileID != "other" {
				t.Fatalf("the pinned step %s/%s went to %s", id, n.ID, n.ProfileID)
			}
		}
		if task.Usage == nil || task.Usage.InputTokens != int64(100*len(task.Plan.Nodes)) {
			t.Fatalf("usage %+v", task.Usage)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.twice) > 0 || j.most > 4 {
		t.Fatalf("started twice: %v, most at once %d", j.twice, j.most)
	}
	for _, v := range j.order {
		if strings.HasSuffix(v, " paid") {
			t.Fatalf("a paid account was used: %s", v)
		}
	}
	// Twelve jobs, two that the restart ended, two that Lana watches again (the
	// fake counts them), and the ones that met the empty plan.
	if n := len(j.order); n < 14 || n > 21 {
		t.Fatalf("%d starts: %v", n, j.order)
	}
}

// One profile does several steps at once, each in a session of its own, and the
// slots limit it.
func TestOneProfileManySessions(t *testing.T) {
	release := make(chan struct{})
	g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) {
		<-release
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	open := sync.OnceFunc(func() { close(release) })
	defer open()
	g.admission.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 2, MaxScopeConcurrent: 2})
	g.start(t, []PlanNode{workStep("a"), workStep("b"), workStep("c"), workStep("d"), workStep("e")})
	task := g.wait(t, func(v Task) bool {
		n := 0
		for _, a := range v.Attempts {
			if a.ExternalSessionID != "" {
				n++
			}
		}
		return n == 2
	})
	sessions, queued := map[string]bool{}, 0
	for _, a := range task.Attempts {
		sessions[a.ExternalSessionID+a.WorktreePath] = true
	}
	for _, n := range task.Plan.Nodes {
		if n.State == NodeQueued && strings.Contains(n.Reason, "limit reached (2/2)") {
			queued++
		}
	}
	if len(sessions) != 2 || queued != 3 {
		t.Fatalf("%d sessions, %d queued: %+v", len(sessions), queued, task.Plan.Nodes)
	}
	open()
	if task = g.wait(t, over); task.State != TaskDone {
		t.Fatalf("state %s: %s", task.State, task.Reason)
	}
}

func TestTaskWorkersLimit(t *testing.T) {
	release := make(chan struct{})
	g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) {
		<-release
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	g.admission.SetDeviceLimits(ResourceLimits{MaxDeviceConcurrent: 4, MaxScopeConcurrent: 4})
	saveReviewB(t, g.Service, Task{ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Workers: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Plan: Plan{Revision: 1, Nodes: []PlanNode{workStep("a"), workStep("b")}}})
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	task, _ := g.GetTask(t.Context(), g.scope, "task")
	close(release)
	if len(task.Attempts) != 1 || !strings.Contains(task.Plan.Nodes[1].Reason, "at most 1 at once") {
		t.Fatalf("attempts %d, node %+v", len(task.Attempts), task.Plan.Nodes[1])
	}
	if task = g.wait(t, over); task.State != TaskDone {
		t.Fatalf("state %s", task.State)
	}
}

// Only a step starts an agent. Everything around it is plain code.
func TestRoutineWorkStartsNoAgent(t *testing.T) {
	g := newGraphRun(t, func(_ ExecutionRequest, try int) (ExecutionStatus, error) {
		if try == 1 {
			return ExecutionStatus{State: "failed", Error: "it broke", Usage: UsageMetrics{Unknown: true}}, nil
		}
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`), Usage: UsageMetrics{InputTokens: 7}}, nil
	})
	g.SetKnowledgeSink(&fakeKnowledgeSink{})
	n := workStep("a")
	n.Checks = []StageGate{{ID: "c", Kind: "automated_check", Name: "ok", Command: "true", Required: true}}
	g.start(t, []PlanNode{n})
	task := g.wait(t, over)
	g.wg.Wait()
	for range 5 {
		g.Tick(t.Context())
		if _, err := g.GetTask(t.Context(), g.scope, "task"); err != nil {
			t.Fatal(err)
		}
		if _, err := g.ListChoices(t.Context(), g.scope, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	ad, _ := g.adapters.Get("worker")
	if calls := len(ad.(*stoppable).calls); task.State != TaskDone || calls != 2 || len(task.Attempts) != 2 {
		t.Fatalf("state %s, %d agent runs for %d attempts", task.State, calls, len(task.Attempts))
	}
	if u := task.Usage; u == nil || u.Attempts != 2 || u.Unknown != 1 || u.InputTokens != 7 || u.Agents["worker"].Unknown != 1 || u.Steps["a"].Attempts != 2 {
		t.Fatalf("usage %+v", u)
	}
}

type slowStop struct {
	*fakeAdapter
	gone chan struct{}
}

func (a *slowStop) Stopped(ctx context.Context, _ ExecutionHandle) {
	select {
	case <-a.gone:
	case <-ctx.Done():
	}
}

// The slot of a stopped run is free only when its process has ended.
func TestSlotIsFreeOnlyAfterTheStop(t *testing.T) {
	ad := &slowStop{gone: make(chan struct{}), fakeAdapter: newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, _ ExecutionRequest) (ExecutionStatus, error) {
		<-ctx.Done()
		return ExecutionStatus{}, ctx.Err()
	})}
	reg := NewAdapterRegistry()
	reg.Register(ad)
	s := newTaskActionService(t, reg, true)
	scope := taskActionScope(t, s)
	saveReviewB(t, s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Plan: Plan{Revision: 1, Nodes: []PlanNode{workStep("a")}}})
	s.DispatchReadyNodes(t.Context(), scope, "task")
	waitForTaskState(t, s, scope, "task", func(v Task) bool { return len(v.Attempts) == 1 && v.Attempts[0].ExternalSessionID != "" })
	if _, err := s.PerformTaskAction(t.Context(), scope, "task", "owner", TaskActionRequest{Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if n, _ := s.admission.ActiveCounts(""); n != 1 {
		t.Fatalf("%d slots in use while the process still runs", n)
	}
	close(ad.gone)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if n, _ := s.admission.ActiveCounts(""); n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slot stays taken")
		}
	}
}
