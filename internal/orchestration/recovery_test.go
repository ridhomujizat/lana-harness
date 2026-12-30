package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func passed(r ExecutionRequest) (ExecutionStatus, error) {
	return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
}

func nodeState(t Task, id string) NodeState {
	return t.Plan.Nodes[findNodeIndex(t.Plan.Nodes, id)].State
}

func attemptsOf(t Task, id string) (out []Attempt) {
	for _, a := range t.Attempts {
		if a.NodeID == id {
			out = append(out, a)
		}
	}
	return out
}

func (g *graphRun) do(t *testing.T, action string) Task {
	t.Helper()
	cur, err := g.GetTask(t.Context(), g.scope, "task")
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.PerformTaskAction(t.Context(), g.scope, "task", "owner", TaskActionRequest{Action: action, ExpectedRevision: cur.Revision})
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return got
}

// tick runs the scheduler until the test ends.
func (g *graphRun) tick(t *testing.T, s *Service) {
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		for sleep(ctx, 5*time.Millisecond) {
			s.Tick(ctx)
		}
	})
	t.Cleanup(func() { stop(); wg.Wait() })
}

func quickTransport(t *testing.T, d time.Duration) {
	old := transportWait
	transportWait = d
	t.Cleanup(func() { transportWait = old })
}

func (g *graphRun) startAs(t *testing.T, autonomy AutonomyMode, questions string, nodes []PlanNode) {
	t.Helper()
	board, _ := g.EnsureDefaultBoard(t.Context(), g.scope.ProjectID)
	coordinator := g.lead
	if coordinator == "" {
		coordinator = "worker"
	}
	saveReviewB(t, g.Service, Task{
		ID: "task", Title: "task", Scope: g.scope, ProjectID: g.scope.ProjectID, BoardID: board.ID,
		State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1,
		Autonomy: autonomy, Questions: questions, Coordinator: coordinator,
		Workspace: initTempGitRepo(t), Plan: Plan{Revision: 1, Nodes: nodes}, CreatedAt: time.Now(),
	})
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
}

// The exit test of phase 2: Backend fails after its files are there, Frontend
// goes on, and the answer of the owner repairs Backend from those files.
func TestFailedBranchGoesOnFromItsCheckpoint(t *testing.T) {
	front := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		file := filepath.Join(r.WorktreePath, r.NodeID+".txt")
		switch r.NodeID {
		case "front":
			<-front
		case "back":
			if try == 1 {
				write(t, file, "half")
				return ExecutionStatus{State: "failed", Error: "tests fail"}, nil
			}
			if b, err := os.ReadFile(file); err != nil || string(b) != "half" {
				t.Errorf("try %d lost the files: %q %v", try, b, err)
			}
			if try == 2 {
				return ExecutionStatus{State: "failed", Error: "tests fail"}, nil
			}
		case "join":
			for _, id := range []string{"front", "back"} {
				if _, err := os.Stat(filepath.Join(r.WorktreePath, id+".txt")); err != nil {
					t.Errorf("integration has no result of %s", id)
				}
			}
		}
		write(t, file, "whole "+r.NodeID)
		return passed(r)
	})
	back := workStep("back", "contract")
	back.Pinned = true
	g.start(t, []PlanNode{workStep("contract"), workStep("front", "contract"), back, workStep("join", "front", "back")})
	asked := g.wait(t, func(v Task) bool {
		return hasPendingDecision(v.Decisions, "escalation") || g.count("answer") > 0 || over(v)
	})
	if asked.State != TaskRunning || asked.StageID != StageNeedYou || nodeState(asked, "front") != NodeRunning {
		t.Fatalf("frontend must go on: %s %s front=%s", asked.State, asked.StageID, nodeState(asked, "front"))
	}
	if a := attemptsOf(asked, "back"); len(a) != 2 || a[0].Checkpoint == "" {
		t.Fatalf("no checkpoint: %+v", a)
	}
	close(front)
	idle := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput })
	if nodeState(idle, "front") != NodePassed || nodeState(idle, "join") != NodePending {
		t.Fatalf("front=%s join=%s", nodeState(idle, "front"), nodeState(idle, "join"))
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: pendingDecisionID(idle), Response: "retry"}); err != nil {
		t.Fatal(err)
	}
	done := g.wait(t, over)
	if done.State != TaskDone || g.count("contract") != 1 || g.count("front") != 1 || g.count("back") != 3 || g.count("join") != 1 {
		t.Fatalf("%s %q contract=%d front=%d back=%d join=%d", done.State, done.Reason, g.count("contract"), g.count("front"), g.count("back"), g.count("join"))
	}
}

func TestAnotherWorkerTakesOverAndNeverTheLead(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "hard" {
			return ExecutionStatus{State: "failed", Error: "cannot do it"}, nil
		}
		return passed(r)
	})
	var leadRan atomic.Bool
	g.adapters.Register(g.adapter("boss", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		leadRan.Store(true)
		return passed(r)
	}))
	g.adapters.Register(g.adapter("other", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "hard" && !strings.Contains(r.Instructions, "Another worker takes over") {
			t.Errorf("the new worker does not know why: %q", r.Instructions)
		}
		return passed(r)
	}))
	g.lead = "boss"
	easy := workStep("easy")
	easy.Assignee, easy.ProfileID = "other", "other"
	g.start(t, []PlanNode{easy, workStep("hard")})
	done := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	tries := attemptsOf(done, "hard")
	if done.State != TaskDone || len(tries) != 3 || tries[2].Executor != "other" || tries[0].Executor != "worker" || leadRan.Load() {
		t.Fatalf("%s %q lead=%v tries=%+v", done.State, done.Reason, leadRan.Load(), tries)
	}
	if events(t, g, "step.strategy_changed") != 1 {
		t.Fatal("the change of worker is not in the history")
	}
}

func TestLeadChangesTheApproachOnce(t *testing.T) {
	var fixed atomic.Bool
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if !strings.Contains(r.PriorDiagnostic, "use the other parser") {
			return ExecutionStatus{State: "failed", Error: "parser breaks"}, nil
		}
		fixed.Store(true)
		return passed(r)
	})
	g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"use the other parser\"}\n```"}, nil
	}))
	g.lead = "boss"
	g.start(t, []PlanNode{workStep("parse")})
	done := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	if done.State != TaskDone || !fixed.Load() || g.count("parse") != 3 {
		t.Fatalf("%s %q tries=%d", done.State, done.Reason, g.count("parse"))
	}
}

// A new cause after an earlier strategy change is allowed again. The lead is
// asked first, and the same cause after that goes to the owner.
func TestNewCauseAfterStrategyChangeAsksTheLead(t *testing.T) {
	const (
		turnLimit = "the worker reached its turn limit"
		npmCache  = "out-of-scope edits: npm cache files in the candidate commit"
	)
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "a" {
			if try <= 2 {
				return ExecutionStatus{State: "failed", Code: CodeRunTimeLimit, Error: turnLimit}, nil
			}
			return ExecutionStatus{State: "failed", Code: CodeOutOfScope, Error: npmCache}, nil
		}
		return passed(r)
	})
	var leadRuns atomic.Int32
	g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
		leadRuns.Add(1)
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"remove the npm cache files in the step folder\"}\n```"}, nil
	}))
	g.lead = "boss"
	g.startAs(t, AutonomyAuto, "", []PlanNode{workStep("a")})
	got := g.wait(t, func(v Task) bool { return hasPendingDecision(v.Decisions, "escalation") })
	n := findPlanNode(got.Plan.Nodes, "a")
	if n.StrategyChanges != 2 || n.StrategyCause == "" || len(n.StrategyCause) > 100 || strings.Contains(n.StrategyCause, "npm") || leadRuns.Load() != 2 {
		t.Fatalf("changes %d cause %q lead runs %d", n.StrategyChanges, n.StrategyCause, leadRuns.Load())
	}
	if g.count("a") != 4 {
		t.Fatalf("the step ran %d times", g.count("a"))
	}
	var questions []Decision
	for _, d := range got.Decisions {
		if d.Kind == workerQuestion && d.Action == changeStrategy {
			if d.Actor != "lead:boss" || d.Status != "resolved" {
				t.Fatalf("a strategy question did not go to the lead: %+v", d)
			}
			questions = append(questions, d)
		}
	}
	if len(questions) != 2 {
		t.Fatalf("the lead was asked %d times: %+v", len(questions), got.Decisions)
	}
	if !strings.Contains(questions[1].Reason, "new failure after an earlier strategy change") || !strings.Contains(questions[1].Reason, "exact commands") || !strings.Contains(questions[1].Reason, "step's own folder") {
		t.Fatalf("the lead does not know why it is asked again: %q", questions[1].Reason)
	}
}

// A step gets at most two strategy changes, also with another worker.
func TestStrategyChangesStopAtTwo(t *testing.T) {
	var leadRuns atomic.Int32
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "a" {
			return ExecutionStatus{State: "failed", Code: CodeRunTimeLimit, Error: "turn limit"}, nil
		}
		return passed(r)
	})
	g.adapters.Register(g.adapter("other", func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID != "a" {
			return passed(r)
		}
		switch try {
		case 3:
			return ExecutionStatus{State: "failed", Code: CodeVerificationFailed, Error: "verification check failed: tests"}, nil
		case 4:
			return ExecutionStatus{State: "failed", Code: CodeInvalidInput, Error: "invalid input: missing manifest"}, nil
		case 5:
			return ExecutionStatus{State: "failed", Code: CodeOutputMissing, Error: "output missing: report"}, nil
		}
		return passed(r)
	}))
	g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
		leadRuns.Add(1)
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"try another way\"}\n```"}, nil
	}))
	g.lead = "boss"
	easy := workStep("easy")
	easy.Assignee, easy.ProfileID = "other", "other"
	g.startAs(t, AutonomyAuto, "", []PlanNode{easy, workStep("a")})
	got := g.wait(t, func(v Task) bool { return hasPendingDecision(v.Decisions, "escalation") })
	n := findPlanNode(got.Plan.Nodes, "a")
	if n.StrategyChanges != maxStrategyChanges || leadRuns.Load() != 1 || g.count("a") != 4 {
		t.Fatalf("changes %d lead runs %d step runs %d cause %q", n.StrategyChanges, leadRuns.Load(), g.count("a"), n.StrategyCause)
	}
}

// Ask first and questions=owner never ask the lead, also for a new cause.
func TestAskFirstOrOwnerNeverAsksTheLead(t *testing.T) {
	for name, c := range map[string]struct {
		autonomy  AutonomyMode
		questions string
	}{
		"ask first":       {AutonomyAskFirst, ""},
		"questions owner": {AutonomyAuto, QuestionsOwner},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				if r.NodeID == "a" {
					return ExecutionStatus{State: "failed", Code: CodeRunTimeLimit, Error: "turn limit"}, nil
				}
				return passed(r)
			})
			g.adapters.Register(g.adapter("other", func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				if r.NodeID == "a" {
					switch try {
					case 3:
						return ExecutionStatus{State: "failed", Code: CodeOutOfScope, Error: "out-of-scope edits: npm cache files"}, nil
					}
				}
				return passed(r)
			}))
			var leadRuns atomic.Int32
			g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
				leadRuns.Add(1)
				return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"do it\"}\n```"}, nil
			}))
			g.lead = "boss"
			easy := workStep("easy")
			easy.Assignee, easy.ProfileID = "other", "other"
			g.startAs(t, c.autonomy, c.questions, []PlanNode{easy, workStep("a")})
			got := g.wait(t, func(v Task) bool { return hasPendingDecision(v.Decisions, "escalation") })
			n := findPlanNode(got.Plan.Nodes, "a")
			if leadRuns.Load() != 0 || n.StrategyChanges != 1 || g.count("a") != 3 {
				t.Fatalf("lead runs %d changes %d step runs %d", leadRuns.Load(), n.StrategyChanges, g.count("a"))
			}
		})
	}
}

// An older stored node with one strategy change and no cause may change again
// for a new cause.
func TestOldStrategyChangeWithoutCauseAllowsNewCause(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "a" && try == 1 {
			return ExecutionStatus{State: "failed", Code: CodeOutOfScope, Error: "out-of-scope edits: npm cache files"}, nil
		}
		return passed(r)
	})
	var leadRuns atomic.Int32
	g.adapters.Register(g.adapter("boss", func(ExecutionRequest, int) (ExecutionStatus, error) {
		leadRuns.Add(1)
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"remove the cache files\"}\n```"}, nil
	}))
	g.lead = "boss"
	old := workStep("a")
	old.RetryCount = 1
	old.StrategyChanges = 1
	g.startAs(t, AutonomyAuto, "", []PlanNode{old})
	done := g.wait(t, over)
	n := findPlanNode(done.Plan.Nodes, "a")
	if done.State != TaskDone || g.count("a") != 2 || leadRuns.Load() != 1 || n.StrategyChanges != 2 || n.StrategyCause == "" {
		t.Fatalf("state %s runs %d lead runs %d node %+v", done.State, g.count("a"), leadRuns.Load(), n)
	}
}

// The owner's retry gives the step its strategy changes again. An agent's
// retry does not.
func TestOwnerRetryResetsStrategyChanges(t *testing.T) {
	for name, c := range map[string]struct {
		actor string
		reset bool
	}{
		"owner": {"owner", true},
		"agent": {"lana", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
				StageID: StageNeedYou, ReturnStageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
				Plan: Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeFailed, RetryCount: 1, StrategyChanges: 2, StrategyCause: "out_of_scope:abc123"}}},
			}
			saveReviewB(t, s, task)
			got, err := s.PerformTaskAction(t.Context(), scope, task.ID, c.actor, TaskActionRequest{Action: "retry", NodeID: "w", ExpectedRevision: 1})
			if err != nil {
				t.Fatal(err)
			}
			n := got.Plan.Nodes[0]
			if c.reset {
				if n.StrategyChanges != 0 || n.StrategyCause != "" {
					t.Fatalf("owner retry kept changes %d cause %q", n.StrategyChanges, n.StrategyCause)
				}
			} else if n.StrategyChanges != 2 || n.StrategyCause != "out_of_scope:abc123" {
				t.Fatalf("agent retry reset changes %d cause %q", n.StrategyChanges, n.StrategyCause)
			}
		})
	}
}

func TestResolveDecisionOwnerRetryResetsStrategyChanges(t *testing.T) {
	for name, c := range map[string]struct {
		actor string
		reset bool
	}{
		"owner": {"owner", true},
		"agent": {"lana", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTaskActionService(t, NewAdapterRegistry(), false)
			scope := taskActionScope(t, s)
			task := Task{
				ID: "task", Title: "task", Scope: scope, ProjectID: scope.ProjectID, State: TaskNeedsInput,
				StageID: StageNeedYou, ReturnStageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "lana",
				Plan:      Plan{Revision: 1, Nodes: []PlanNode{{ID: "w", Kind: "work", Title: "Work", Goal: "Work", Assignee: "worker", StageID: StageInProgress, State: NodeNeedsInput, StrategyChanges: 2, StrategyCause: "out_of_scope:abc123"}}},
				Decisions: []Decision{{ID: "d", TaskID: "task", NodeID: "w", Kind: "escalation", Action: "resolve_failure", Choices: []string{"retry", "reassign", "cancel"}, Status: "pending"}},
			}
			saveReviewB(t, s, task)
			got, err := s.ResolveDecision(t.Context(), scope, task.ID, c.actor, ResolveDecisionRequest{DecisionID: "d", Response: "retry"})
			if err != nil {
				t.Fatal(err)
			}
			n := got.Plan.Nodes[0]
			if c.reset {
				if n.StrategyChanges != 0 || n.StrategyCause != "" {
					t.Fatalf("owner retry kept changes %d cause %q", n.StrategyChanges, n.StrategyCause)
				}
			} else if n.StrategyChanges != 2 || n.StrategyCause != "out_of_scope:abc123" {
				t.Fatalf("agent retry reset changes %d cause %q", n.StrategyChanges, n.StrategyCause)
			}
		})
	}
}

func TestLostConnectionWaitsAndIsNotARepair(t *testing.T) {
	quickTransport(t, 30*time.Millisecond)
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if try < maxTransportTries {
			return ExecutionStatus{State: "failed", Error: "read: connection reset by peer"}, nil
		}
		return passed(r)
	})
	g.tick(t, g.Service)
	g.start(t, []PlanNode{workStep("a")})
	done := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	if done.State != TaskDone || g.count("a") != maxTransportTries || done.Plan.Nodes[0].RetryCount != 0 {
		t.Fatalf("%s %q tries=%d repairs=%d", done.State, done.Reason, g.count("a"), done.Plan.Nodes[0].RetryCount)
	}
	for i, a := range done.Attempts[1:] {
		if gap := a.StartedAt.Sub(*done.Attempts[i].EndedAt); gap < transportWait<<i {
			t.Errorf("try %d started after only %s", i+2, gap)
		}
	}
}

// A publish request whose answer is lost may have worked. It never runs again
// by itself, and the other steps go on.
func TestLostPublishAnswerIsNotRepeated(t *testing.T) {
	quickTransport(t, time.Millisecond)
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "publish" {
			return ExecutionStatus{State: "failed", Error: "unexpected EOF"}, nil
		}
		return passed(r)
	})
	g.tick(t, g.Service)
	publish := workStep("publish")
	publish.SideEffectRisk = true
	publish = allowed(publish)
	g.start(t, []PlanNode{publish, workStep("report")})
	got := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput && nodeState(v, "report") == NodePassed })
	time.Sleep(50 * time.Millisecond)
	if g.count("publish") != 1 || !hasPendingDecision(got.Decisions, "reconcile_uncertain") {
		t.Fatalf("published %d times, decisions %+v", g.count("publish"), got.Decisions)
	}
}

func TestPauseStopsEveryStepAndResumeGoesOn(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		file := filepath.Join(r.WorktreePath, r.NodeID+".txt")
		if try == 1 && r.NodeID != "after" {
			write(t, file, "half")
			select {}
		}
		if b, _ := os.ReadFile(file); r.NodeID != "after" && string(b) != "half" {
			t.Errorf("%s lost its files: %q", r.NodeID, b)
		}
		write(t, file, "whole "+r.NodeID)
		return passed(r)
	})
	g.start(t, []PlanNode{workStep("a"), workStep("b"), workStep("after", "a", "b")})
	g.wait(t, func(Task) bool { return g.count("a") == 1 && g.count("b") == 1 })
	time.Sleep(50 * time.Millisecond) // Both files are written now.
	if got := g.do(t, "pause"); got.Pause == nil || got.Pause.State != PausePausing || !slices.Contains(got.AllowedActions, "resume") {
		t.Fatalf("pause %+v actions %v", got.Pause, got.AllowedActions)
	}
	got := g.wait(t, func(v Task) bool { return v.Pause != nil && v.Pause.State == PausePaused })
	for _, a := range got.Attempts {
		if a.State != "canceled" || a.Checkpoint == "" {
			t.Fatalf("attempt %+v", a)
		}
	}
	g.Tick(t.Context())
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	g.do(t, "pause") // A second click changes nothing.
	if g.count("a") != 1 || g.count("b") != 1 {
		t.Fatal("a paused task started work")
	}
	g.do(t, "resume")
	done := g.wait(t, over)
	if done.State != TaskDone || g.count("a") != 2 || g.count("b") != 2 || g.count("after") != 1 || done.Pause != nil {
		t.Fatalf("%s %q a=%d b=%d after=%d", done.State, done.Reason, g.count("a"), g.count("b"), g.count("after"))
	}
	if n := done.Plan.Nodes[0]; n.RetryCount != 0 {
		t.Fatal("a pause counted as a failed try")
	}
}

// A result that is already on its way when the owner pauses is kept, but it
// starts nothing. The pause also survives a restart.
func TestPauseKeepsALateResultAndSurvivesARestart(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		select {}
	})
	g.start(t, []PlanNode{workStep("a"), workStep("b", "a")})
	running := g.wait(t, func(Task) bool { return g.count("a") == 1 })
	cur := running
	var evs []Event
	if _, err := cur.pause("owner", "", &evs, time.Now()); err != nil {
		t.Fatal(err)
	}
	cur, _ = g.store.GetTask(t.Context(), g.scope.Key(), "task")
	rev := cur.Revision
	if _, err := cur.pause("owner", "", &evs, time.Now()); err != nil {
		t.Fatal(err)
	}
	cur.Revision++
	if _, err := g.store.SaveTask(t.Context(), cur, rev, evs, nil); err != nil {
		t.Fatal(err)
	}
	g.completeAttempt(g.scope, "task", cur.Attempts[0].ID, "a", ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`), CandidateRef: "c"}, "", "")
	got, _ := g.GetTask(t.Context(), g.scope, "task")
	if nodeState(got, "a") != NodePassed || got.Pause == nil || got.Pause.State != PausePaused || g.count("b") != 0 {
		t.Fatalf("a=%s pause=%+v b ran %d times", nodeState(got, "a"), got.Pause, g.count("b"))
	}
	next := NewService(ServiceOptions{Adapters: g.adapters, Store: g.store, EvidenceHome: t.TempDir(), Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}})})
	t.Cleanup(next.Close)
	if err := next.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
	next.Tick(t.Context())
	time.Sleep(50 * time.Millisecond)
	if after, _ := next.GetTask(t.Context(), g.scope, "task"); after.Pause == nil || g.count("b") != 0 {
		t.Fatalf("a restart ended the pause: %+v, b ran %d times", after.Pause, g.count("b"))
	}
}

// lostPeer takes a step and loses the answer.
type lostPeer struct {
	PeerTransport
	mu         sync.Mutex
	dispatched int
	offline    bool
	arrives    bool
	receipt    RemoteAttemptReceipt
}

func (p *lostPeer) Capabilities(context.Context, string) (RemoteCapabilities, error) {
	return RemoteCapabilities{Online: true, AllowInbound: true}, nil
}

func (p *lostPeer) Dispatch(_ context.Context, _ string, r RemoteDispatchRequest) (RemoteAttemptReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dispatched++
	if p.dispatched == 1 {
		p.offline = true
		if p.arrives {
			p.receipt = RemoteAttemptReceipt{AttemptID: r.AttemptID, State: "running", Generation: r.Generation}
		}
		return RemoteAttemptReceipt{}, errors.New("unexpected EOF")
	}
	p.receipt = RemoteAttemptReceipt{AttemptID: r.AttemptID, State: "completed", Summary: report(`{"outcome":"done"}`), Generation: r.Generation, CandidateRef: "c"}
	return p.receipt, nil
}

func (p *lostPeer) AttemptStatus(_ context.Context, _, id string) (RemoteAttemptReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.offline:
		return RemoteAttemptReceipt{}, ErrDeviceOffline
	case p.receipt.AttemptID != id:
		return RemoteAttemptReceipt{}, ErrNotFound
	}
	return p.receipt, nil
}

func (p *lostPeer) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func (p *lostPeer) sent() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dispatched
}

func TestLostDispatchAnswerNeverStartsTwoWriters(t *testing.T) {
	quickTransport(t, time.Millisecond)
	for name, arrives := range map[string]bool{"it arrived": true, "it did not arrive": false} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
			p := &lostPeer{arrives: arrives}
			g.SetPeerTransport(p, g.LocalDeviceID())
			if _, err := g.PatchSettings(t.Context(), g.scope, "owner", SettingsPatch{DeviceMappings: &[]DeviceWorkspaceMapping{{DeviceID: "there", WorkspacePath: "/work"}}}); err != nil {
				t.Fatal(err)
			}
			far := workStep("far")
			far.DeviceID = "there"
			g.start(t, []PlanNode{far, workStep("near")})
			lost := g.wait(t, func(v Task) bool { a := attemptsOf(v, "far"); return len(a) == 1 && a[0].Disconnected })
			if lost.State == TaskNeedsInput {
				t.Fatal("a lost connection stopped the task")
			}
			g.tick(t, g.Service)
			time.Sleep(60 * time.Millisecond)
			if p.sent() != 1 {
				t.Fatal("a second writer started while nobody knew about the first")
			}
			p.set(func() { p.offline = false })
			if arrives {
				g.wait(t, func(v Task) bool { return !attemptsOf(v, "far")[0].Disconnected })
				p.set(func() {
					p.receipt.State, p.receipt.Summary, p.receipt.CandidateRef = "completed", report(`{"outcome":"done"}`), "c"
				})
			}
			done := g.wait(t, func(v Task) bool { return nodeState(v, "far") == NodePassed })
			if want := map[bool]int{true: 1, false: 2}[arrives]; p.sent() != want {
				t.Fatalf("sent %d times, want %d: %+v", p.sent(), want, done.Attempts)
			}
		})
	}
}

// The owner answers a question once. Another step that asks the same gets that
// answer, and the steps that asked nothing never wait.
func TestAnsweredQuestionIsNotAskedAgain(t *testing.T) {
	ask := "```lana-question\n{\"question\":\"Which database?\"}\n```"
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID != "free" && !strings.Contains(r.PriorDiagnostic, "SQLite") {
			return ExecutionStatus{State: "completed", Summary: ask}, nil
		}
		return passed(r)
	})
	who := QuestionsOwner
	if _, err := g.PatchSettings(t.Context(), g.scope, "owner", SettingsPatch{Questions: &who}); err != nil {
		t.Fatal(err)
	}
	g.start(t, []PlanNode{workStep("a"), workStep("b", "a"), workStep("free")})
	asked := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput })
	if nodeState(asked, "free") != NodePassed {
		t.Fatal("a question stopped a step that did not ask")
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: pendingDecisionID(asked), Response: "SQLite"}); err != nil {
		t.Fatal(err)
	}
	done := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput && len(v.Decisions) > 1 })
	if done.State != TaskDone || g.count("a") != 2 || g.count("b") != 2 || g.count("free") != 1 {
		t.Fatalf("%s %q a=%d b=%d free=%d", done.State, done.Reason, g.count("a"), g.count("b"), g.count("free"))
	}
}

func TestApprovalHoldsOnlyTheStepsBehindIt(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) })
	design := workStep("design")
	design.Checks = []StageGate{{ID: "look", Kind: "human_approval", Name: "Look at it", Required: true}}
	g.start(t, []PlanNode{design, workStep("build", "copy", "design"), workStep("copy"), workStep("print", "copy")})
	got := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput })
	if nodeState(got, "print") != NodePassed || g.count("build") != 0 {
		t.Fatalf("print=%s build ran %d times", nodeState(got, "print"), g.count("build"))
	}
	if why := findPlanNodeByID(got.Plan, "build").Reason; !strings.HasPrefix(why, "waiting for your approval") {
		t.Fatalf("build says %q", why)
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: pendingDecisionID(got), Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	if done := g.wait(t, settled); done.State != TaskDone || g.count("design") != 1 || g.count("build") != 1 {
		t.Fatalf("%s %q design=%d build=%d", done.State, done.Reason, g.count("design"), g.count("build"))
	}
}

// A step that is added later and has no agent asks, but the rest goes on.
func TestLateAssignmentQuestionHoldsOnlyItsStep(t *testing.T) {
	hold := make(chan struct{})
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "long" {
			<-hold
		}
		return passed(r)
	})
	g.adapters.Register(g.adapter("other", func(r ExecutionRequest, _ int) (ExecutionStatus, error) { return passed(r) }))
	g.start(t, []PlanNode{workStep("long"), workStep("next", "long")})
	g.wait(t, func(Task) bool { return g.count("long") == 1 })
	cur, _ := g.store.GetTask(t.Context(), g.scope.Key(), "task")
	late := workStep("late")
	late.Assignee, late.ProfileID = "", ""
	cur.Plan.Nodes = append(cur.Plan.Nodes, late)
	cur.Revision++
	if _, err := g.store.SaveTask(t.Context(), cur, cur.Revision-1, nil, nil); err != nil {
		t.Fatal(err)
	}
	g.DispatchReadyNodes(t.Context(), g.scope, "task")
	asked, _ := g.GetTask(t.Context(), g.scope, "task")
	d := pendingOf(asked, stageAssignment)
	if d == nil || asked.State != TaskRunning || asked.StageID != StageNeedYou {
		t.Fatalf("%s %s %+v", asked.State, asked.StageID, asked.Decisions)
	}
	close(hold)
	idle := g.wait(t, func(v Task) bool { return v.State == TaskNeedsInput })
	if nodeState(idle, "next") != NodePassed || g.count("late") != 0 || len(idle.Decisions) != 1 {
		t.Fatalf("next=%s late ran %d times, decisions %+v", nodeState(idle, "next"), g.count("late"), idle.Decisions)
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "assign", Assignments: []StageAssignment{{StageID: StageInProgress, Role: RoleWorker, ChoiceID: "other"}}}); err != nil {
		t.Fatal(err)
	}
	if done := g.wait(t, settled); done.State != TaskDone || g.count("late") != 1 || g.count("long") != 1 {
		t.Fatalf("%s %q", done.State, done.Reason)
	}
}

func TestLeadDiagnosesNewBlockerOnce(t *testing.T) {
	var answers atomic.Int32
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if try <= 2 {
			return ExecutionStatus{State: "failed", Error: "turn limit"}, nil
		}
		if try == 3 {
			return ExecutionStatus{State: "failed", Error: "out-of-scope edits detected: web/ui/.npm-cache/_logs/debug.log", Summary: "typecheck blocked"}, nil
		}
		if !strings.Contains(r.PriorDiagnostic, "restore only generated files") {
			t.Errorf("missing lead advice: %s", r.PriorDiagnostic)
		}
		return ExecutionStatus{State: "failed", Error: "out-of-scope edits detected: web/ui/.npm-cache/_logs/debug.log"}, nil
	})
	g.adapters.Register(g.adapter("boss", func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		advice := "split the work"
		if answers.Add(1) == 2 {
			for _, want := range []string{"npm_config_cache", "typecheck blocked", "Step scope:", "out_of_scope"} {
				if !strings.Contains(r.Instructions, want) {
					t.Errorf("lead missing %s in %s", want, r.Instructions)
				}
			}
			advice = "restore only generated files"
		}
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"" + advice + "\"}\n```"}, nil
	}))
	g.lead = "boss"
	g.start(t, []PlanNode{workStep("front")})
	done := g.wait(t, func(v Task) bool { return over(v) || v.State == TaskNeedsInput })
	if done.State != TaskNeedsInput || answers.Load() != 2 || g.count("front") != 4 {
		t.Fatalf("state=%s reason=%s answers=%d tries=%d", done.State, done.Reason, answers.Load(), g.count("front"))
	}
}

// A step repairs as often as its retry limit says, by default once.
func TestRecoverRetryLimitIsHonored(t *testing.T) {
	for name, tc := range map[string]struct {
		limit int
		runs  int
	}{
		"limit 3": {limit: 3, runs: 4},
		"limit 1": {limit: 1, runs: 2},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
				write(t, filepath.Join(r.WorktreePath, "a.txt"), fmt.Sprint(try))
				return ExecutionStatus{State: "failed", Error: fmt.Sprintf("failure %d", try)}, nil
			})
			g.lead = "boss" // No lead adapter: the coordinator cannot help.
			step := workStep("a")
			step.RetryLimit = tc.limit
			g.start(t, []PlanNode{step})
			got := g.wait(t, func(v Task) bool { return over(v) })
			if got.State != TaskNeedsInput || g.count("a") != tc.runs || len(got.Decisions) != 1 || got.Decisions[0].Kind != "escalation" {
				t.Fatalf("state=%s runs=%d decisions=%+v", got.State, g.count("a"), got.Decisions)
			}
		})
	}
}
