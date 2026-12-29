package orchestration

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func report(json string) string { return "Report.\n```lana-result\n" + json + "\n```" }

func TestParseStepResult(t *testing.T) {
	r, ok := parseStepResult(report(`{"outcome":"done","summary":"ok","delivered":["a"],"outputs":[{"path":"a.txt","digest":"sha256:fake"},{"name":""}],"checks":[{"name":"unit","status":"passed"}]}`))
	if !ok || r.Outcome != OutcomeDone || len(r.Outputs) != 1 || r.Outputs[0].Name != "a.txt" || len(r.Checks) != 1 {
		t.Fatalf("ok=%v r=%+v", ok, r)
	}
	if r.Outputs[0].Digest != "" {
		t.Fatal("a worker cannot set the digest itself")
	}
	for name, text := range map[string]string{
		"older adapter": report(`{"delivered":["a"],"left_out":[],"added":[]}`),
		"no block":      "done", "broken": report(`{"outcome":`), "unknown outcome": report(`{"outcome":"maybe"}`),
	} {
		if _, ok := parseStepResult(text); ok {
			t.Errorf("%s: must count as unstructured", name)
		}
	}
	r, ok = parseStepResult(report(`{"outcome":"invalid_input","reason":"field id is missing"}`))
	if !ok || r.InputProblem == nil || r.InputProblem.Reason != "field id is missing" {
		t.Fatalf("r=%+v", r)
	}
}

func TestLooksLikePath(t *testing.T) {
	for name, want := range map[string]bool{
		"docs/plan.md": true, "video.mp4": true, "API contract": false, "/api/users": false, "client/server": false,
		"v1.2": false, "docs/*.md": false, "https://x.io/a.md": false, "summary": false,
	} {
		if looksLikePath(name) != want {
			t.Errorf("%q: want %v", name, want)
		}
	}
}

func TestFileDigestStaysInTheWorkFolder(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "secret.txt"), "x")
	write(t, filepath.Join(dir, "in.txt"), "x")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if d, err := fileDigest(dir, "in.txt"); err != nil || !strings.HasPrefix(d, "sha256:") {
		t.Fatalf("d=%q err=%v", d, err)
	}
	for _, name := range []string{"../" + filepath.Base(outside) + "/secret.txt", "link.txt", "gone.txt", filepath.Join(outside, "secret.txt")} {
		if _, err := fileDigest(dir, name); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// graphRun runs a Project task with one scripted worker in a real repository.
type graphRun struct {
	*Service
	scope Scope
	mu    sync.Mutex
	runs  map[string][]ExecutionRequest
	lead  string // coordinator of the task, "worker" when empty
}

func (g *graphRun) count(node string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.runs[node])
}

func (g *graphRun) request(node string, i int) ExecutionRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	if i >= len(g.runs[node]) {
		return ExecutionRequest{}
	}
	return g.runs[node][i]
}

// stoppable is a fake tool that ends its work when it is told to stop.
type stoppable struct {
	*fakeAdapter
	mu   sync.Mutex
	ends map[string]context.CancelFunc
}

func (a *stoppable) Stop(ctx context.Context, h ExecutionHandle) error {
	a.mu.Lock()
	end := a.ends[h.ExternalSessionID]
	a.mu.Unlock()
	if end != nil {
		end()
	}
	return a.fakeAdapter.Stop(ctx, h)
}

func (a *stoppable) Wait(ctx context.Context, h ExecutionHandle) (ExecutionStatus, error) {
	run, end := context.WithCancel(ctx)
	defer end()
	a.mu.Lock()
	a.ends[h.ExternalSessionID] = end
	a.mu.Unlock()
	st, err := a.fakeAdapter.Wait(run, h)
	if run.Err() != nil && ctx.Err() == nil && st.State != "completed" {
		return ExecutionStatus{State: "canceled", Error: "stopped"}, nil
	}
	return st, err
}

// adapter makes a scripted tool that notes every run.
func (g *graphRun) adapter(id string, work func(r ExecutionRequest, try int) (ExecutionStatus, error)) *stoppable {
	return &stoppable{ends: map[string]context.CancelFunc{}, fakeAdapter: newFakeAdapter(id, fullCaps(false), func(ctx context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		g.mu.Lock()
		g.runs[r.NodeID] = append(g.runs[r.NodeID], r)
		try := len(g.runs[r.NodeID])
		g.mu.Unlock()
		type answer struct {
			st  ExecutionStatus
			err error
		}
		done := make(chan answer, 1)
		go func() {
			st, err := work(r, try)
			done <- answer{st, err}
		}()
		select {
		case a := <-done:
			return a.st, a.err
		case <-ctx.Done():
			return ExecutionStatus{}, ctx.Err()
		}
	})}
}

func newGraphRun(t *testing.T, work func(r ExecutionRequest, try int) (ExecutionStatus, error)) *graphRun {
	t.Helper()
	g := &graphRun{runs: map[string][]ExecutionRequest{}}
	reg := NewAdapterRegistry()
	reg.Register(g.adapter("worker", work))
	g.Service = newTaskActionService(t, reg, true)
	g.scope = taskActionScope(t, g.Service)
	board, err := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range board.Stages {
		board.Stages[i].Gates = nil
	}
	if err := g.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: g.scope.ProjectID, Version: board.Version, Stages: board.Stages}, nil); err != nil {
		t.Fatal(err)
	}
	return g
}

// ownerChose sets one agent for the work and the review of the board, as an
// owner does who lets the lead work too.
func (g *graphRun) ownerChose(t *testing.T, agent string) {
	t.Helper()
	board, err := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range board.Stages {
		st := &board.Stages[i]
		if role := map[string]string{StageInProgress: RoleWorker, StageReview: RoleReviewer}[st.Kind]; role != "" {
			st.RolePolicies = map[string]*RolePolicy{role: {StageID: st.ID, Role: role, Mode: StagePolicyLeadChooses, Choices: []StageChoice{{ID: agent, ProfileID: agent}}}}
		}
	}
	if err := g.store.SaveBoard(t.Context(), board, BoardVersion{BoardID: board.ID, ProjectID: g.scope.ProjectID, Version: board.Version, Stages: board.Stages}, nil); err != nil {
		t.Fatal(err)
	}
}

func workStep(id string, deps ...string) PlanNode {
	if deps == nil {
		deps = []string{}
	}
	return PlanNode{ID: id, Kind: "work", Title: id, Goal: "do " + id, Assignee: "worker", ProfileID: "worker", StageID: StageInProgress, State: NodePending, DependsOn: deps, RetryLimit: 1}
}

func (g *graphRun) start(t *testing.T, nodes []PlanNode, edges ...PlanEdge) {
	t.Helper()
	g.startIn(t, initTempGitRepo(t), nodes, edges...)
}

// startIn runs the task in dir, which may be a plain folder without Git.
func (g *graphRun) startIn(t *testing.T, dir string, nodes []PlanNode, edges ...PlanEdge) {
	t.Helper()
	board, _ := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	saveReviewB(t, g.Service, Task{
		ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID, State: TaskQueued, StageID: StageInProgress,
		Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: cmp.Or(g.lead, "worker"), Workspace: dir,
		Plan: Plan{Revision: 1, Nodes: nodes, Edges: edges}, CreatedAt: time.Now(),
	})
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
}

func (g *graphRun) wait(t *testing.T, pred func(Task) bool) Task {
	t.Helper()
	return waitForTaskState(t, g.Service, g.scope, "task", pred)
}

// stepOutputs leaves out the combined result that Lana adds itself.
func stepOutputs(task Task) (out []Artifact) {
	for _, a := range task.Artifacts {
		if a.ProducerNode != "" {
			out = append(out, a)
		}
	}
	return out
}

func over(task Task) bool { return task.State == TaskDone || task.State == TaskNeedsInput }

func events(t *testing.T, g *graphRun, kind string) (n int) {
	t.Helper()
	list, _, _, err := g.store.ListEvents(t.Context(), g.scope.Key(), 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e.Type == kind {
			n++
		}
	}
	return n
}

func TestClaimedOutputMustExist(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if try > 1 {
			write(t, filepath.Join(r.WorktreePath, "docs/plan.md"), "plan")
		}
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"plan","path":"docs/plan.md"}]}`)}, nil
	})
	g.start(t, []PlanNode{workStep("a")})
	task := g.wait(t, over)
	if task.State != TaskDone || g.count("a") != 2 {
		t.Fatalf("state=%s runs=%d reason=%s", task.State, g.count("a"), task.Reason)
	}
	if c := task.Attempts[0].ErrorCode; c != CodeOutputMissing {
		t.Fatalf("error code %q", c)
	}
	task.Artifacts = stepOutputs(task)
	if len(task.Artifacts) != 1 || task.Artifacts[0].Validation != ArtifactVerified || task.Artifacts[0].Digest == "" || task.Artifacts[0].Version != 1 {
		t.Fatalf("artifacts=%+v", task.Artifacts)
	}
}

func TestOlderWorkerReportsStillPass(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), "x")
		return ExecutionStatus{State: "completed", Summary: "All done."}, nil
	})
	n := workStep("a")
	n.ExpectedOutputs = []string{"API contract", "a.txt"}
	g.start(t, []PlanNode{n})
	task := g.wait(t, over)
	task.Artifacts = stepOutputs(task)
	if task.State != TaskDone || g.count("a") != 1 || len(task.Artifacts) != 2 {
		t.Fatalf("state=%s runs=%d artifacts=%+v", task.State, g.count("a"), task.Artifacts)
	}
	for _, a := range task.Artifacts {
		if want := map[string]string{"API contract": ArtifactReported, "a.txt": ArtifactVerified}[a.Name]; a.Validation != want {
			t.Errorf("%s: %s", a.Name, a.Validation)
		}
	}
}

// A consumer that finds a wrong input sends it back to the step that made it,
// and only what depends on that input runs again.
func TestInvalidInputGoesToItsProducer(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		switch {
		case r.NodeID == "api" && try == 1:
			write(t, filepath.Join(r.WorktreePath, "api.json"), "{}")
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"API","path":"api.json"}]}`)}, nil
		case r.NodeID == "api":
			write(t, filepath.Join(r.WorktreePath, "api.json"), `{"id":1}`)
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"name":"API","path":"api.json"}]}`)}, nil
		case r.NodeID == "ui" && try == 1:
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"invalid_input","input_problem":{"name":"API","version":1,"reason":"field id is missing","evidence":"api.json:1"}}`)}, nil
		}
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), "x")
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	g.start(t, []PlanNode{workStep("api"), workStep("ui", "api"), workStep("copy")}, PlanEdge{From: "api", To: "ui", Kind: EdgeInput, ArtifactName: "API"})
	task := g.wait(t, over)
	if task.State != TaskDone {
		t.Fatalf("state=%s reason=%s", task.State, task.Reason)
	}
	if g.count("api") != 2 || g.count("ui") != 2 || g.count("copy") != 1 {
		t.Fatalf("runs api=%d ui=%d copy=%d", g.count("api"), g.count("ui"), g.count("copy"))
	}
	if !strings.Contains(g.request("api", 1).PriorDiagnostic+g.request("api", 1).Instructions, "field id is missing") {
		t.Fatal("the producer did not hear what is wrong")
	}
	in := g.request("ui", 1).Inputs
	if len(in) != 1 || in[0].Version != 2 || in[0].Digest == "" {
		t.Fatalf("the consumer must get version 2: %+v", in)
	}
	if events(t, g, "input.rejected") != 1 {
		t.Fatal("the rejection is not in the history")
	}
	if n := findPlanNode(task.Plan.Nodes, "ui"); n.RetryCount != 0 {
		t.Fatalf("a bad input is no failure of the consumer: %d", n.RetryCount)
	}
}

func TestRepeatedInvalidInputAsksTheOwner(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "ui" {
			return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"invalid_input","input_problem":{"name":"api","reason":"still wrong"}}`)}, nil
		}
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","summary":"api"}`)}, nil
	})
	g.start(t, []PlanNode{workStep("api"), workStep("ui", "api")})
	task := g.wait(t, over)
	if task.State != TaskNeedsInput || g.count("api") != 1+maxInputProblems {
		t.Fatalf("state=%s api runs=%d", task.State, g.count("api"))
	}
}

// A repaired step that ends with the same output does not run its consumers again.
func TestSameOutputKeepsTheConsumers(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), "same")
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	g.start(t, []PlanNode{workStep("a"), workStep("b", "a"), workStep("c", "b")})
	if task := g.wait(t, over); task.State != TaskDone {
		t.Fatalf("state=%s reason=%s", task.State, task.Reason)
	}
	g.wg.Wait()
	task, _ := g.GetTask(t.Context(), g.scope, "task")
	rev := task.Revision
	task.reworkStep(&task.Plan.Nodes[0], "check once more", time.Now())
	task.Revision++
	if _, err := g.store.SaveTask(t.Context(), task, rev, nil, nil); err != nil {
		t.Fatal(err)
	}
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	done := g.wait(t, over)
	if done.State != TaskDone || g.count("a") != 2 || g.count("b") != 1 || g.count("c") != 1 {
		t.Fatalf("state=%s reason=%s a=%d b=%d c=%d", done.State, done.Reason, g.count("a"), g.count("b"), g.count("c"))
	}
	if n := events(t, g, "node.reused"); n != 2 {
		t.Fatalf("both later steps were compared and kept, got %d", n)
	}
}

// In a folder without its own worktree the content of the changed files decides.
func TestChangedOutputRunsTheConsumers(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), strings.Repeat("x", try))
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	g.start(t, []PlanNode{workStep("a"), workStep("b", "a")})
	task := g.wait(t, over)
	g.wg.Wait()
	rev := task.Revision
	task.reworkStep(&task.Plan.Nodes[0], "make it longer", time.Now())
	task.Revision++
	if _, err := g.store.SaveTask(t.Context(), task, rev, nil, nil); err != nil {
		t.Fatal(err)
	}
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	done := g.wait(t, over)
	if done.State != TaskDone || g.count("a") != 2 || g.count("b") != 2 {
		t.Fatalf("state=%s reason=%s a=%d b=%d", done.State, done.Reason, g.count("a"), g.count("b"))
	}
	if !strings.Contains(g.request("b", 1).Instructions, "the result of a changed") {
		t.Fatalf("the consumer did not hear what changed:\n%s", g.request("b", 1).Instructions)
	}
}

// A result that arrives without the local checks keeps its claims as reported.
func TestResultFromElsewhereIsReported(t *testing.T) {
	s, v := reviewBTask(t)
	v.Plan.Nodes[0].State, v.Attempts[0].State = NodeRunning, "running"
	v.State = TaskRunning
	saveReviewB(t, s, v)
	s.completeAttempt(v.Scope, v.ID, v.Attempts[0].ID, v.Plan.Nodes[0].ID, ExecutionStatus{State: "completed", CandidateRef: "c1", Summary: report(`{"outcome":"done","outputs":[{"name":"plan","path":"docs/plan.md"}]}`)}, "", "")
	got, _ := s.GetTask(t.Context(), v.Scope, v.ID)
	out := stepOutputs(got)
	if len(out) != 1 || out[0].Validation != ArtifactReported || out[0].Digest != "" {
		t.Fatalf("outputs=%+v", out)
	}
}

func TestFinishedStepsSurviveARestart(t *testing.T) {
	hold := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "b" && try == 1 {
			<-hold
		}
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), "x")
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","outputs":[{"path":"` + r.NodeID + `.txt"}]}`)}, nil
	})
	g.start(t, []PlanNode{workStep("a"), workStep("b", "a")})
	defer close(hold)
	before := g.wait(t, func(Task) bool { return g.count("b") == 1 })
	worker, _ := g.adapters.Get("worker")
	worker.(*stoppable).reconciles["dk:task:1:b:1"] = ExecutionStatus{State: "gone"}
	next := NewService(ServiceOptions{Adapters: g.adapters, Store: g.store, EvidenceHome: t.TempDir(), Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}})})
	t.Cleanup(next.Close)
	if err := next.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := waitForTaskState(t, next, g.scope, "task", over)
	if done.State != TaskDone || g.count("a") != 1 || g.count("b") != 2 {
		t.Fatalf("state=%s reason=%s a=%d b=%d", done.State, done.Reason, g.count("a"), g.count("b"))
	}
	if stepOutputs(done)[0].ID != stepOutputs(before)[0].ID {
		t.Fatal("the finished output was replaced")
	}
}

func workerRuntimeService(t *testing.T, work func(ctx context.Context, r ExecutionRequest, try int) (ExecutionStatus, error)) (*Service, Scope, *stoppable) {
	t.Helper()
	var mu sync.Mutex
	tries := 0
	ad := &stoppable{ends: map[string]context.CancelFunc{}}
	ad.fakeAdapter = newFakeAdapter("worker", fullCaps(false), func(ctx context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		mu.Lock()
		tries++
		try := tries
		mu.Unlock()
		return work(ctx, r, try)
	})
	reg := NewAdapterRegistry()
	reg.Register(ad)
	s := newTaskActionService(t, reg, true)
	return s, taskActionScope(t, s), ad
}

func setRuntimeLimit(t *testing.T, s *Service, scope Scope, raw string) {
	t.Helper()
	var p SettingsPatch
	if err := json.Unmarshal([]byte(`{"limits":{"max_runtime_seconds":`+raw+`}}`), &p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PatchSettings(t.Context(), scope, "owner", p); err != nil {
		t.Fatal(err)
	}
}

func startWorkerTask(t *testing.T, s *Service, scope Scope) {
	t.Helper()
	saveReviewB(t, s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Plan: Plan{Revision: 1, Nodes: []PlanNode{workStep("a")}}})
	s.DispatchReadyNodes(t.Context(), scope, "task")
}

func TestRunTimeLimitStopsTheRun(t *testing.T) {
	var mu sync.Mutex
	var ctxErr error
	hasDeadline := false
	s, scope, ad := workerRuntimeService(t, func(ctx context.Context, _ ExecutionRequest, try int) (ExecutionStatus, error) {
		if try > 1 {
			return ExecutionStatus{State: "completed", Summary: "done"}, nil
		}
		_, d := ctx.Deadline()
		mu.Lock()
		hasDeadline = d
		mu.Unlock()
		<-ctx.Done()
		mu.Lock()
		ctxErr = ctx.Err()
		mu.Unlock()
		return ExecutionStatus{}, ctx.Err()
	})
	setRuntimeLimit(t, s, scope, "1")
	startWorkerTask(t, s, scope)
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return len(v.Attempts) == 2 && v.Attempts[1].State == "completed" })
	if len(task.Attempts) != 2 {
		t.Fatalf("attempts=%d reason=%s", len(task.Attempts), task.Reason)
	}
	first := task.Attempts[0]
	if first.State != "failed" || first.ErrorCode != CodeRunTimeLimit {
		t.Fatalf("first attempt state=%s code=%s error=%s", first.State, first.ErrorCode, first.Error)
	}
	if !strings.Contains(first.Error, "Stopped after 1 second, the longest run of one step in the task settings") {
		t.Fatalf("first error %q", first.Error)
	}
	if task.Attempts[1].State != "completed" {
		t.Fatalf("repair attempt %+v", task.Attempts[1])
	}
	mu.Lock()
	gotErr, gotDeadline := ctxErr, hasDeadline
	mu.Unlock()
	if !gotDeadline || gotErr != context.DeadlineExceeded {
		t.Fatalf("deadline=%v ctx err=%v", gotDeadline, gotErr)
	}
	ad.fakeAdapter.mu.Lock()
	stopped := ad.fakeAdapter.stopped["worker-"+first.ID]
	ad.fakeAdapter.mu.Unlock()
	if stopped != 1 {
		t.Fatalf("stops=%d", stopped)
	}
}

func TestRunTimeLimitZeroDoesNotStop(t *testing.T) {
	var mu sync.Mutex
	hasDeadline := true
	s, scope, _ := workerRuntimeService(t, func(ctx context.Context, _ ExecutionRequest, _ int) (ExecutionStatus, error) {
		_, d := ctx.Deadline()
		mu.Lock()
		hasDeadline = d
		mu.Unlock()
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	setRuntimeLimit(t, s, scope, "0")
	startWorkerTask(t, s, scope)
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return len(v.Attempts) == 1 && v.Attempts[0].State == "completed" })
	if len(task.Attempts) != 1 || task.Attempts[0].State != "completed" || task.Attempts[0].ErrorCode != "" {
		t.Fatalf("state=%s attempts=%+v", task.State, task.Attempts)
	}
	mu.Lock()
	got := hasDeadline
	mu.Unlock()
	if got {
		t.Fatal("a limit of 0 set a deadline")
	}
}

func TestRunTimeLimitEndsInTime(t *testing.T) {
	var mu sync.Mutex
	hasDeadline := false
	s, scope, _ := workerRuntimeService(t, func(ctx context.Context, _ ExecutionRequest, _ int) (ExecutionStatus, error) {
		_, d := ctx.Deadline()
		mu.Lock()
		hasDeadline = d
		mu.Unlock()
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	setRuntimeLimit(t, s, scope, "60")
	startWorkerTask(t, s, scope)
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return len(v.Attempts) == 1 && v.Attempts[0].State == "completed" })
	if len(task.Attempts) != 1 || task.Attempts[0].State != "completed" || task.Attempts[0].ErrorCode != "" {
		t.Fatalf("state=%s attempts=%+v", task.State, task.Attempts)
	}
	mu.Lock()
	got := hasDeadline
	mu.Unlock()
	if !got {
		t.Fatal("the limit did not set a deadline")
	}
}

func TestRunTimeLimitSkipsAReusedSourceSession(t *testing.T) {
	var mu sync.Mutex
	hasDeadline := true
	s, scope, _ := workerRuntimeService(t, func(ctx context.Context, r ExecutionRequest, _ int) (ExecutionStatus, error) {
		_, d := ctx.Deadline()
		mu.Lock()
		hasDeadline = d
		mu.Unlock()
		if err := os.WriteFile(filepath.Join(r.WorktreePath, "a.txt"), []byte("x"), 0o600); err != nil {
			return ExecutionStatus{}, err
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, nil
	})
	setRuntimeLimit(t, s, scope, "1")
	root := initTempGitRepo(t)
	n := workStep("a")
	n.AdoptedCallerSession = true
	saveReviewB(t, s, Task{ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Workspace: root, SourceSessionID: "pane", Plan: Plan{Revision: 1, Nodes: []PlanNode{n}}})
	s.DispatchReadyNodes(t.Context(), scope, "task")
	task := waitForTaskState(t, s, scope, "task", func(v Task) bool { return len(v.Attempts) == 1 && v.Attempts[0].State == "completed" })
	if len(task.Attempts) != 1 || !task.Attempts[0].ReusedSourceSession {
		t.Fatalf("state=%s attempts=%+v", task.State, task.Attempts)
	}
	mu.Lock()
	got := hasDeadline
	mu.Unlock()
	if got {
		t.Fatal("a reused source session was limited")
	}
}
