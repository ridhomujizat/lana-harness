package orchestration

import (
	"context"
	"errors"
	"fmt"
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

func newNoticeRecorder() (noticeStore, chan Notice) {
	heard := make(chan Notice, 20)
	return noticeStore{NewMemStore(), func(n Notice) { heard <- n }}, heard
}

func batchChatTask(id, key, title, session string, state TaskState, at time.Time) Task {
	return Task{ID: id, Key: key, Title: title, Scope: Scope{Kind: ScopeProject, ProjectID: "batch"},
		ProjectID: "batch", SourceSessionID: session, State: state, Revision: 1, CreatedAt: at.Add(-time.Minute), UpdatedAt: at}
}

func saveChatTask(t *testing.T, s noticeStore, task Task) {
	t.Helper()
	if _, err := s.SaveTask(t.Context(), task, -1, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func nextNotice(t *testing.T, heard chan Notice) Notice {
	t.Helper()
	select {
	case n := <-heard:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("no notice")
		return Notice{}
	}
}

func noNotice(t *testing.T, heard chan Notice) {
	t.Helper()
	select {
	case n := <-heard:
		t.Fatalf("one notice too many: %+v", n)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestBatchSendsOneClosingNoticeForLastTask(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	store, heard := newNoticeRecorder()
	a := batchChatTask("a", "A-1", "Alpha work", "chat", TaskRunning, now)
	b := batchChatTask("b", "B-2", "Beta work", "chat", TaskRunning, now)
	c := batchChatTask("c", "C-3", "Gamma work", "chat", TaskRunning, now)
	for _, task := range []Task{a, b, c} {
		saveChatTask(t, store, task)
	}
	a.State, a.UpdatedAt = TaskDone, now.Add(time.Second)
	saveChatTask(t, store, a)
	b.State, b.UpdatedAt = TaskDone, now.Add(2*time.Second)
	saveChatTask(t, store, b)
	c.State, c.UpdatedAt = TaskDone, now.Add(3*time.Second)
	saveChatTask(t, store, c)

	got := nextNotice(t, heard)
	if got.TaskID != c.ID || got.Label != c.Key+" is done" {
		t.Fatalf("got %+v, want the closing notice of %s", got, c.ID)
	}
	for _, peer := range []Task{a, b} {
		line := fmt.Sprintf("- %s %q: done", peer.Key, peer.Title)
		if !strings.Contains(got.Text, line) {
			t.Fatalf("missing %q in %s", line, got.Text)
		}
	}
	if !strings.Contains(got.Text, "These tasks ran at the same time and are over too:") {
		t.Fatal(got.Text)
	}
	if !strings.Contains(got.Text, "Summarise the whole batch") {
		t.Fatal(got.Text)
	}
	if !IsNotice(got.Text, c.ID) || !strings.Contains(got.Text, "state: done") {
		t.Fatal(got.Text)
	}
	noNotice(t, heard)
}

func TestBatchClosingNoticeAfterFailure(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	store, heard := newNoticeRecorder()
	a := batchChatTask("a", "A-1", "Alpha work", "chat", TaskRunning, now)
	b := batchChatTask("b", "B-2", "Beta work", "chat", TaskRunning, now)
	c := batchChatTask("c", "C-3", "Gamma work", "chat", TaskRunning, now)
	for _, task := range []Task{a, b, c} {
		saveChatTask(t, store, task)
	}
	a.State, a.UpdatedAt = TaskFailed, now.Add(time.Second)
	saveChatTask(t, store, a)
	failed := nextNotice(t, heard)
	if failed.TaskID != a.ID || failed.Label != a.Key+" failed" || !failed.Failed {
		t.Fatalf("got %+v, want the failed notice of %s", failed, a.ID)
	}
	if strings.Contains(failed.Text, "These tasks ran at the same time") {
		t.Fatal(failed.Text)
	}
	b.State, b.UpdatedAt = TaskDone, now.Add(2*time.Second)
	saveChatTask(t, store, b)
	c.State, c.UpdatedAt = TaskDone, now.Add(3*time.Second)
	saveChatTask(t, store, c)

	got := nextNotice(t, heard)
	if got.TaskID != c.ID || got.Label != c.Key+" is done" {
		t.Fatalf("got %+v, want the closing notice of %s", got, c.ID)
	}
	for _, line := range []string{
		fmt.Sprintf("- %s %q: failed", a.Key, a.Title),
		fmt.Sprintf("- %s %q: done", b.Key, b.Title),
	} {
		if !strings.Contains(got.Text, line) {
			t.Fatalf("missing %q in %s", line, got.Text)
		}
	}
	noNotice(t, heard)
}

func TestTwoOverlappingTasksKeepNormalNotices(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	store, heard := newNoticeRecorder()
	a := batchChatTask("a", "A-1", "Alpha work", "chat", TaskRunning, now)
	b := batchChatTask("b", "B-2", "Beta work", "chat", TaskRunning, now)
	for _, task := range []Task{a, b} {
		saveChatTask(t, store, task)
	}
	a.State, a.UpdatedAt = TaskDone, now.Add(time.Second)
	saveChatTask(t, store, a)
	first := nextNotice(t, heard)
	if first.TaskID != a.ID || first.Label != a.Key+" is done" {
		t.Fatalf("got %+v, want the done notice of %s", first, a.ID)
	}
	if strings.Contains(first.Text, "These tasks ran at the same time") || strings.Contains(first.Text, "Summarise the whole batch") {
		t.Fatal(first.Text)
	}
	b.State, b.UpdatedAt = TaskDone, now.Add(2*time.Second)
	saveChatTask(t, store, b)
	second := nextNotice(t, heard)
	if second.TaskID != b.ID || second.Label != b.Key+" is done" {
		t.Fatalf("got %+v, want the done notice of %s", second, b.ID)
	}
	if strings.Contains(second.Text, "These tasks ran at the same time") || strings.Contains(second.Text, "Summarise the whole batch") {
		t.Fatal(second.Text)
	}
	noNotice(t, heard)
}

func TestTodoPeerDoesNotHoldClosingNoticeBack(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	store, heard := newNoticeRecorder()
	a := batchChatTask("a", "A-1", "Alpha work", "chat", TaskRunning, now)
	b := batchChatTask("b", "B-2", "Beta work", "chat", TaskRunning, now)
	c := batchChatTask("c", "C-3", "Gamma work", "chat", TaskTodo, now)
	for _, task := range []Task{a, b, c} {
		saveChatTask(t, store, task)
	}
	a.State, a.UpdatedAt = TaskDone, now.Add(time.Second)
	saveChatTask(t, store, a)
	b.State, b.UpdatedAt = TaskDone, now.Add(2*time.Second)
	saveChatTask(t, store, b)

	got := nextNotice(t, heard)
	if got.TaskID != b.ID || got.Label != b.Key+" is done" {
		t.Fatalf("got %+v, want the closing notice of %s", got, b.ID)
	}
	if !strings.Contains(got.Text, fmt.Sprintf("- %s %q: done", a.Key, a.Title)) {
		t.Fatal(got.Text)
	}
	if strings.Contains(got.Text, c.Key) || strings.Contains(got.Text, c.Title) {
		t.Fatalf("todo peer named in closing notice: %s", got.Text)
	}
	noNotice(t, heard)
}

func TestMissedClosingNoticeComesOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	scope := Scope{Kind: ScopeProject, ProjectID: "p"}
	store := NewMemStore()
	makeTask := func(id, key string, at time.Time) Task {
		return Task{ID: id, Key: key, Title: key + " work", Scope: scope, ProjectID: "p", SourceSessionID: "chat",
			State: TaskDone, Revision: 1, CreatedAt: now.Add(-time.Minute), UpdatedAt: at}
	}
	a := makeTask("a", "A-1", now.Add(-3*time.Second))
	b := makeTask("b", "B-2", now.Add(-2*time.Second))
	c := makeTask("c", "C-3", now.Add(-time.Second))
	for _, task := range []Task{a, b, c} {
		if _, err := store.SaveTask(t.Context(), task, -1, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	log := map[string][]string{}
	start := func() []Notice {
		s := NewService(ServiceOptions{Store: store, DisableAutoExec: true, Notify: func(Notice) {}, Heard: func(_ context.Context, _, id string) ([]string, bool) { return log[id], true }})
		defer s.Close()
		var out []Notice
		for _, n := range s.missedNotices(t.Context()) {
			out = append(out, n)
			log[n.TaskID] = append(log[n.TaskID], n.Text)
		}
		return out
	}
	got := start()
	if len(got) != 1 || got[0].TaskID != c.ID || got[0].Label != c.Key+" is done" {
		t.Fatalf("missed %+v, want only the closing notice of %s", got, c.ID)
	}
	for _, peer := range []Task{a, b} {
		if !strings.Contains(got[0].Text, fmt.Sprintf("- %s %q: done", peer.Key, peer.Title)) {
			t.Fatal(got[0].Text)
		}
	}
	if again := start(); len(again) != 0 {
		t.Fatalf("again %+v", again)
	}
}
