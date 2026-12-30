package orchestration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChatHearsWhatItsTaskNeeds(t *testing.T) {
	heard := make(chan Notice, 20)
	next := func(label string) Notice {
		t.Helper()
		select {
		case n := <-heard:
			if n.Label != label || n.SessionID != "chat" {
				t.Fatalf("got %+v, want %q", n, label)
			}
			return n
		case <-time.After(5 * time.Second):
			t.Fatalf("no notice %q", label)
			return Notice{}
		}
	}
	fail := true
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(context.Context, ExecutionRequest) (ExecutionStatus, error) {
		if fail {
			return ExecutionStatus{}, errors.New("no network")
		}
		return ExecutionStatus{State: "completed", Summary: "made the page"}, nil
	}))
	reg.Register(newFakeAdapter("reviewer", fullCaps(false), func(_ context.Context, req ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(req, "met", "ok")}, nil
	}))
	svc := NewService(ServiceOptions{Adapters: reg, Notify: func(n Notice) { heard <- n }, Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPULoadRatio: 0.1, AvailRAMMB: 4096, CPUs: 4}})})
	t.Cleanup(func() { svc.Close() })
	scope := Scope{Kind: ScopeProject, ProjectID: "notices"}
	create := func(session string) Task {
		task, err := svc.CreateTask(t.Context(), scope, "owner", CreateTaskRequest{Title: "Page", Workspace: t.TempDir(), SourceSessionID: session, Autonomy: AutonomyAuto, DoneWhen: []DoneWhenItem{goalItem("ok")}, Plan: &Plan{Nodes: []PlanNode{{ID: "w", Title: "Work", Kind: "work", Role: RoleWorker, Assignee: "worker", ProfileID: "worker", Pinned: true, StageID: StageInProgress}, {ID: "r", Title: "Review", Kind: "review", Role: RoleReviewer, Assignee: "reviewer", StageID: StageReview, DependsOn: []string{"w"}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return waitForTaskState(t, svc, scope, task.ID, func(tk Task) bool { return tk.State == TaskNeedsInput || tk.State.IsTerminal() })
	}
	create("") // a task that no chat asked for tells nobody
	task := create("chat")
	asked := next(task.Key + " needs you")
	if !strings.Contains(asked.Text, "no network") || !strings.Contains(asked.Text, "retry | reassign | cancel") || !strings.Contains(asked.Text, "not from the owner") {
		t.Fatal(asked.Text)
	}
	if !strings.Contains(asked.Text, "specific fix") || !strings.Contains(asked.Text, "Never dictate reply words") {
		t.Fatal(asked.Text)
	}
	fail = false
	var id string
	for _, d := range task.Decisions {
		if d.Status == "pending" {
			id = d.ID
		}
	}
	if _, err := svc.ResolveDecision(t.Context(), scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: id, Response: "retry"}); err != nil {
		t.Fatal(err)
	}
	if done := next(task.Key + " is done"); !strings.Contains(done.Text, "state: done") {
		t.Fatal(done.Text)
	}
	select {
	case n := <-heard:
		t.Fatalf("one notice too many: %+v", n)
	case <-time.After(300 * time.Millisecond):
	}
}

// A notice that was lost with the daemon comes once at the next start. What the
// chat already has in its log does not come again.
func TestMissedNoticesComeAtTheNextStart(t *testing.T) {
	now := time.Now()
	scope := Scope{Kind: ScopeProject, ProjectID: "p"}
	base := func(id string, state TaskState) Task {
		return Task{ID: id, Key: id, Title: id, Scope: scope, ProjectID: "p", State: state, Revision: 1, UpdatedAt: now, SourceSessionID: "chat"}
	}
	ask := func(id string) Decision {
		return Decision{ID: id, Kind: "escalation", Status: "pending", Reason: "which " + id, Choices: []string{"retry"}}
	}
	asks := base("ASKS", TaskNeedsInput)
	asks.Decisions = []Decision{ask("d1"), ask("d2")}
	quota := base("QUOTA", TaskQueued)
	quota.Plan.Nodes = []PlanNode{{ID: "w", Kind: "work", State: NodeQueued, Reason: noQuotaUntil("Claude", now.Add(time.Hour), now)}}
	old := base("OLD", TaskDone)
	old.UpdatedAt = now.Add(-8 * 24 * time.Hour)
	bench := base("BENCH", TaskDone)
	bench.Scope = Scope{Kind: ScopeWorkbench, SpaceID: "s"}
	store := NewMemStore()
	for _, task := range []Task{asks, quota, old, bench, base("DONE", TaskDone), base("RUNS", TaskRunning)} {
		if _, err := store.SaveTask(t.Context(), task, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	log := map[string][]string{"ASKS": {"decision_id: d1, choices: retry"}}
	start := func() (labels []string) {
		s := NewService(ServiceOptions{Store: store, DisableAutoExec: true, Notify: func(Notice) {}, Heard: func(_ context.Context, _, id string) ([]string, bool) { return log[id], true }})
		defer s.Close()
		for _, n := range s.missedNotices(t.Context()) {
			labels = append(labels, n.Label)
			if strings.Contains(n.Text, "which d1") {
				t.Errorf("an answered notice comes again: %s", n.Text)
			}
			log[n.TaskID] = append(log[n.TaskID], n.Text)
		}
		slices.Sort(labels)
		return labels
	}
	if got := start(); !slices.Equal(got, []string{"ASKS needs you", "DONE is done", "QUOTA waits for quota"}) {
		t.Fatalf("missed %q", got)
	}
	if got := start(); len(got) != 0 {
		t.Fatalf("again %q", got)
	}
}
