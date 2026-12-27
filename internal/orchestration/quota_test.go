package orchestration

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQuotaReached(t *testing.T) {
	wib := time.FixedZone("WIB", 7*3600)
	laptop := time.Local
	time.Local = wib
	defer func() { time.Local = laptop }()
	now := time.Date(2026, 12, 27, 12, 28, 40, 0, wib).UTC() // as the service passes it
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, wib) }
	for _, c := range []struct {
		diag string
		out  bool
		back time.Time
	}{
		{"Antigravity exited with error: error: Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 46m35s.\nAGY_ERROR: {}", true, now.Add(46*time.Minute + 35*time.Second)},
		{"Codex exited with error: ERROR: You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 1:23 PM.", true, at(27, 13, 23)},
		{"Codex exited with error: ERROR: You've hit your usage limit. Try again at Dec 30th, 2026 9:05 AM.", true, at(30, 9, 5)},
		{"Codex exited with error: ERROR: You've hit your usage limit. Try again in 2 days 3 hours.", true, now.Add(51 * time.Hour)},
		{"Claude Code exited with error: You've hit your limit · resets 3am (Asia/Jakarta)", true, at(28, 3, 0)},
		{"Claude Code exited with error: Claude AI usage limit reached|1798365600", true, time.Unix(1798365600, 0)},
		{"Command Code exited with error: insufficient credits", true, time.Time{}},
		{"Codex exited with error: ERROR: stream disconnected", false, time.Time{}},
		{"FAIL TestQuota: quota exceeded", false, time.Time{}},
	} {
		out, back := quotaReached(c.diag, now)
		if out != c.out || !back.Equal(c.back) {
			t.Errorf("%q: got %v %v, want %v %v", c.diag, out, back, c.out, c.back)
		}
	}
}

func TestClaudeLimitOnStdoutIsKept(t *testing.T) {
	a := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{}, nil)
	got := a.exitDiagnostic(context.DeadlineExceeded, "work done so far\nYou've hit your limit · resets 3am (Asia/Jakarta)", "")
	if out, back := quotaReached(got, time.Now()); !out || back.IsZero() {
		t.Fatalf("the limit is lost: %q", got)
	}
}

// An agent without quota gets one try, not four. Lana asks the owner, and
// goes on by itself when the quota is back.
func TestQuotaAsksOnceAndContinues(t *testing.T) {
	var runs atomic.Int32
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("antigravity", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		if runs.Add(1) == 1 {
			return ExecutionStatus{State: "failed", Error: "Antigravity exited with error: Individual quota reached. Resets in 46m35s."}, nil
		}
		if req.PriorDiagnostic != "" {
			t.Errorf("the quota is given as a mistake to fix: %q", req.PriorDiagnostic)
		}
		return ExecutionStatus{State: "completed", Summary: "ok"}, nil
	}))
	reg.Register(newFakeAdapter("codex", fullCaps(false), nil))
	s := newTaskActionService(t, reg, true)
	var later atomic.Int64
	s.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	scope := taskActionScope(t, s)
	create := func(id string) Task {
		task, err := s.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{CommandID: id, Title: "Icon", Brief: "Icon", Workspace: t.TempDir(), Plan: &Plan{Nodes: []PlanNode{
			{ID: "icon", Title: "Icon", Kind: "work", StageID: StageInProgress, State: NodePending, Assignee: "antigravity", RetryLimit: 2, DependsOn: []string{}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return waitForTaskState(t, s, scope, task.ID, func(tk Task) bool { return hasPendingDecision(tk.Decisions, quotaDecision) })
	}
	task := create("one")
	d := task.Decisions[len(task.Decisions)-1]
	if runs.Load() != 1 || task.State != TaskNeedsInput || d.ResumeAt == nil || !strings.Contains(d.Reason, "Lana continues it at") || len(task.Checks) != 0 {
		t.Fatalf("runs %d, state %s, checks %d, decision %+v", runs.Load(), task.State, len(task.Checks), d)
	}
	s.Tick(t.Context())
	if got, _ := s.GetTask(t.Context(), scope, task.ID); got.State != TaskNeedsInput {
		t.Fatalf("it went on too early: %s", got.State)
	}
	later.Store(int64(time.Hour))
	s.Tick(t.Context())
	waitForTaskState(t, s, scope, task.ID, func(tk Task) bool { return tk.Plan.Nodes[0].State == NodePassed })

	// The owner does not wait and names another agent.
	runs.Store(0)
	task = create("two")
	d = task.Decisions[len(task.Decisions)-1]
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "reassign"}); err == nil {
		t.Fatal("reassign without an agent must not run the same agent again")
	}
	if _, err := s.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "reassign", ChoiceOverride: "codex"}); err != nil {
		t.Fatal(err)
	}
	task = waitForTaskState(t, s, scope, task.ID, func(tk Task) bool { return tk.Plan.Nodes[0].State == NodePassed })
	if last := task.Attempts[len(task.Attempts)-1]; last.Executor != "codex" {
		t.Fatalf("the step ran on %s", last.Executor)
	}
}
