package orchestration

import (
	"errors"
	"strings"
	"testing"
)

// Talk about work stays in chat. A suggested task waits for the owner's yes,
// and saying yes twice does not make a second one.
func TestActivationWaitsForConsent(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	say := func(session, turn, text string) (ActivationReceipt, error) {
		return s.ActivateFromSession(t.Context(), ActivationRequest{Scope: scope, SourceSessionID: session, OwnerTurnID: turn, OwnerMessage: text, Goal: "Rebuild the billing page, the API and the reports", Workspace: t.TempDir()})
	}
	tasks := func() int {
		list, _, err := s.ListTasks(t.Context(), scope, ListTasksFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if _, err := say("chat", "1", "ya"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("yes to nothing: %v", err)
	}
	_, err := say("chat", "2", "Halaman billing kita berantakan, API dan laporannya juga")
	if ce := wantCode(t, err, "activation_declined"); !strings.Contains(ce.Message, "suggest a Lana task") {
		t.Fatal(ce.Message)
	}
	// The same turn is not an answer, and neither is more talk or another chat.
	for _, c := range [][3]string{{"chat", "2", "ya"}, {"chat", "3", "ya tapi kenapa API-nya lambat?"}, {"other", "1", "ya"}} {
		if _, err := say(c[0], c[1], c[2]); err == nil {
			t.Fatalf("%v started a task", c)
		}
	}
	if tasks() != 0 {
		t.Fatal("a task exists without consent")
	}
	first, err := say("chat", "4", "Oke, silakan")
	if err != nil || first.TaskID == "" {
		t.Fatalf("receipt %+v, %v", first, err)
	}
	again, err := say("chat", "5", "pakai task lana")
	if err != nil || again.TaskID != first.TaskID || tasks() != 1 {
		t.Fatalf("a second task or writer: %+v, %v, %d tasks", again, err, tasks())
	}
}

func TestExplicitRequestActivates(t *testing.T) {
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	scope := taskActionScope(t, s)
	act := func(session, text string) (ActivationReceipt, error) {
		return s.ActivateFromSession(t.Context(), ActivationRequest{Scope: scope, SourceSessionID: session, OwnerTurnID: "1", OwnerMessage: text, Goal: "Build the login page", Workspace: t.TempDir()})
	}
	got, err := act("a", "Pakai task Lana untuk halaman login")
	if err != nil || got.TaskID == "" {
		t.Fatalf("%+v, %v", got, err)
	}
	// Discussion first: nothing starts, also with the command.
	for i, text := range []string{"Pakai task Lana, tapi diskusi dulu", "/lana-task bikin halaman login, jangan mulai dulu", "Use a Lana task for this, but let's discuss it first"} {
		got, err := act("talk"+string(rune('a'+i)), text)
		if err != nil || got.TaskID != "" || got.ClarificationNeeded == "" {
			t.Errorf("%q: %+v, %v", text, got, err)
		}
	}
	// Plan first: the task waits for the owner before any work.
	got, err = act("plan", "Pakai task Lana, rencanakan dulu")
	if err != nil {
		t.Fatal(err)
	}
	if task, _ := s.GetTask(t.Context(), scope, got.TaskID); task.Autonomy != AutonomyAskFirst || !hasPendingDecision(task.Decisions, "plan_approval") {
		t.Fatalf("autonomy %s, %+v", task.Autonomy, task.Decisions)
	}
	task, err := s.CreateTask(t.Context(), scope, "lana", CreateTaskRequest{Title: "Login", Brief: "Build the login page. Diskusikan dulu sebelum mulai.", Autonomy: AutonomyFullAuto})
	if err != nil || task.Autonomy != AutonomyAskFirst {
		t.Fatalf("autonomy %s, %v", task.Autonomy, err)
	}
	if task, err = s.CreateTask(t.Context(), scope, "lana", CreateTaskRequest{Title: "Login", Brief: "Add a button \"plan first\"", Autonomy: AutonomyAuto}); err != nil || task.Autonomy != AutonomyAuto {
		t.Fatalf("a quoted text changed the autonomy to %s, %v", task.Autonomy, err)
	}
}

// A follow-up goes through the same edit as every other change: after the work,
// before the review, and without touching what runs.
func TestFollowUpInChatUsesThePlanEdit(t *testing.T) {
	s, scope, task := diamond(t)
	if err := s.store.SaveSourceAssociation(t.Context(), SourceAssociation{ScopeKey: scope.Key(), SourceSessionID: "chat", OwnerTurnID: "0", TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	req := ActivationRequest{Scope: scope, SourceSessionID: "chat", OwnerTurnID: "1", OwnerMessage: "tambahkan tes untuk koma", Goal: "Test the comma"}
	for range 2 { // The second one is a replay of the same turn.
		if _, err := s.ActivateFromSession(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.GetTask(t.Context(), scope, task.ID)
	if len(got.Plan.Nodes) != 6 || got.PlanRevision != 2 || len(got.PlanHistory) != 1 {
		t.Fatalf("steps %v, plan %d", stepIDs(got), got.PlanRevision)
	}
	n := got.Plan.Nodes[4]
	if n.Goal != "Test the comma" || len(n.DependsOn) != 1 || n.DependsOn[0] != "d" || !reviewedWork(got.Plan)[n.ID] || planRevisionAttempt(got.Attempts, "att-c").State != "running" {
		t.Fatalf("follow-up = %+v", n)
	}
}
