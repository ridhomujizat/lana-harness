package orchestration

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

func learnedTask(id, step string, l ...Learning) Task {
	return Task{
		ID: id, Key: strings.ToUpper(id), Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, State: TaskDone, Revision: 1,
		Plan:     Plan{Nodes: []PlanNode{{ID: step, Title: "Build", Kind: "work", State: NodePassed}}},
		Checks:   []CheckRecord{{NodeID: step, Status: "passed"}},
		Attempts: []Attempt{{ID: "att" + id, NodeID: step, State: "completed", StartedAt: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), Result: &StepResult{Learned: l}}},
	}
}

func ownerAnswer(topic, question, answer string) Decision {
	at := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	return Decision{ID: "d" + topic, Kind: workerQuestion, Topic: topic, Reason: question, Status: "resolved", Actor: "owner", Resolution: answer, ResolvedAt: &at}
}

func learnRun(t *testing.T) (*Service, *fakeKnowledgeSink, func(Task) Task) {
	t.Helper()
	s := newTaskActionService(t, NewAdapterRegistry(), false)
	sink := &fakeKnowledgeSink{}
	s.SetKnowledgeSink(sink)
	return s, sink, func(task Task) Task {
		t.Helper()
		if _, err := s.store.GetTask(t.Context(), task.Scope.Key(), task.ID); err != nil {
			saveReviewB(t, s, task)
		}
		s.maybeCaptureProjectLearning(t.Context(), task)
		got, err := s.store.GetTask(t.Context(), task.Scope.Key(), task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
}

func noteText(t *testing.T, sink *fakeKnowledgeSink, id string) string {
	t.Helper()
	n, err := sink.KnowledgeNote(t.Context(), "p", id)
	if err != nil {
		t.Fatalf("note %s: %v (have %v)", id, err, sink.snapshot())
	}
	text, _, _ := strings.Cut(n.Body, noteData)
	return text
}

func TestLearningReplacesAndKeepsTheHistory(t *testing.T) {
	_, sink, done := learnRun(t)
	first := done(learnedTask("t1", "n1", Learning{Topic: "Session store", Statement: "Sessions are kept in Redis.", Kind: "state", Source: "store/session.go"}))
	if !slices.Equal(first.Knowledge, []string{"project-session-store"}) {
		t.Fatalf("notes %v", first.Knowledge)
	}
	text := noteText(t, sink, "project-session-store")
	for _, want := range []string{"Sessions are kept in Redis.", "task T1, step Build, store/session.go", "found by a worker"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q is not in %s", want, text)
		}
	}
	saves := sink.saves
	done(first) // The same task ends again.
	if sink.saves != saves {
		t.Fatal("the same statement was written again")
	}
	done(learnedTask("t2", "n1", Learning{Topic: "session store", Statement: "sessions are kept in redis", Kind: "state"}))
	if text = noteText(t, sink, "project-session-store"); strings.Contains(text, "Earlier versions") {
		t.Fatalf("the same statement became a version: %s", text)
	}
	done(learnedTask("t3", "n1", Learning{Topic: "Session store", Statement: "Sessions are kept in SQLite.", Kind: "state"}))
	text = noteText(t, sink, "project-session-store")
	now, before, ok := strings.Cut(text, "Earlier versions")
	if !ok || !strings.Contains(now, "SQLite") || strings.Contains(now, "Redis") || !strings.Contains(before, "Redis") {
		t.Fatalf("note %s", text)
	}
	done(first)
	if !strings.Contains(strings.Split(noteText(t, sink, "project-session-store"), "Earlier")[0], "SQLite") {
		t.Fatal("an old task brought its old statement back")
	}
}

func TestOwnerDecisionWinsAndAContradictionIsMarked(t *testing.T) {
	s, sink, done := learnRun(t)
	done(learnedTask("t1", "n1", Learning{Topic: "Theme", Statement: "The page uses a dark theme.", Kind: "state"}))
	asked := learnedTask("t2", "n1")
	asked.Decisions = []Decision{ownerAnswer("Theme", "Which theme should the page use?", "Light")}
	done(asked)
	text := noteText(t, sink, "project-theme")
	if !strings.Contains(text, "Answer: Light") || !strings.Contains(text, "decision of the owner") || !strings.Contains(strings.Split(text, "Earlier versions")[1], "dark") {
		t.Fatalf("note %s", text)
	}
	late := learnedTask("t3", "n1", Learning{Topic: "Theme", Statement: "The theme follows the system.", Kind: "state"})
	at := time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC)
	late.Attempts[0].EndedAt = &at
	done(late)
	text = noteText(t, sink, "project-theme")
	if !strings.HasPrefix(text, "Which theme should the page use?\nAnswer: Light") || !strings.Contains(text, needsClarifying) || !strings.Contains(text, "follows the system") {
		t.Fatalf("note %s", text)
	}
	prompt := s.knowledgeFor(t.Context(), Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, Title: "Change the theme"}, PlanNode{Kind: "work", Goal: "Change the theme of the page"})
	if !strings.Contains(prompt, "Answer: Light") || !strings.Contains(prompt, "follow the decision of the owner") || strings.Contains(prompt, "dark") {
		t.Fatalf("prompt %s", prompt)
	}
	// The owner decides again, so the note is clear again.
	again := learnedTask("t4", "n1")
	again.Decisions = []Decision{ownerAnswer("Theme", "Which theme should the page use?", "The one of the system")}
	at = at.AddDate(0, 0, 1)
	again.Decisions[0].ResolvedAt = &at
	done(again)
	if text = noteText(t, sink, "project-theme"); strings.Contains(text, needsClarifying) {
		t.Fatalf("note %s", text)
	}
}

func TestOwnerEditsAndDeletesNotes(t *testing.T) {
	_, sink, done := learnRun(t)
	first := done(learnedTask("t1", "n1", Learning{Topic: "Port", Statement: "The server uses port 8080.", Kind: "state"}))
	n, _ := sink.KnowledgeNote(t.Context(), "p", "project-port")
	n.Body = strings.Replace(n.Body, "The server uses port 8080.", "The server must use port 9000.", 1)
	sink.set("p", n)
	done(learnedTask("t2", "n1", Learning{Topic: "Port", Statement: "The server uses port 8080 again.", Kind: "state"}))
	if text := noteText(t, sink, "project-port"); !strings.HasPrefix(text, "The server must use port 9000.") || !strings.Contains(text, needsClarifying) {
		t.Fatalf("the edit of the owner is lost: %s", text)
	}
	// The owner archives the note. The task that wrote it does not bring it back.
	n, _ = sink.KnowledgeNote(t.Context(), "p", "project-port")
	n.Active = false
	sink.set("p", n)
	saves := sink.saves
	done(first)
	if sink.saves != saves {
		t.Fatal("the archived note came back from the same task")
	}
	done(learnedTask("t9", "n1", Learning{Topic: "Port", Statement: "The server uses port 7000.", Kind: "state"}))
	if text := noteText(t, sink, "project-port-2"); !strings.Contains(text, "7000") {
		t.Fatalf("note %s", text)
	}
	// The same for a note that is gone completely.
	delete(sink.notes["p"], "project-port")
	saves = sink.saves
	done(first)
	if sink.saves != saves {
		t.Fatal("the deleted note came back from the same task")
	}
}

func TestOnlyVerifiedAndSafeFactsAreLearned(t *testing.T) {
	good := Learning{Topic: "Build", Statement: "The build needs Node 22.", Kind: "state"}
	for name, change := range map[string]func(*Task){
		"no check":        func(v *Task) { v.Checks = nil },
		"failed check":    func(v *Task) { v.Checks[0].Status = "failed" },
		"another result":  func(v *Task) { v.Plan.Nodes[0].CandidateRef, v.Checks[0].CandidateRef = "new", "old" },
		"step not passed": func(v *Task) { v.Plan.Nodes[0].State = NodeSkipped },
		"task not done":   func(v *Task) { v.State = TaskFailed },
		"workbench":       func(v *Task) { v.Scope = Scope{Kind: ScopeWorkbench, SpaceID: "p"} },
	} {
		_, sink, done := learnRun(t)
		task := learnedTask("t1", "n1", good)
		change(&task)
		if done(task); sink.saves != 0 {
			t.Errorf("%s: it was saved", name)
		}
	}
	reviewed := learnedTask("t1", "n1", good)
	reviewed.Checks = nil
	reviewed.Plan.Nodes = append(reviewed.Plan.Nodes, PlanNode{ID: "r", Kind: "review", State: NodePassed, DependsOn: []string{"n1"}})
	_, sink, done := learnRun(t)
	if done(reviewed); sink.saves != 1 {
		t.Error("a passed review is a proof too")
	}
	for _, bad := range []Learning{
		{Topic: "Key", Statement: "Use api_key=abcdef123456 for the server."},
		{Topic: "Key", Statement: "Use [REDACTED] for the server."},
		{Topic: "Client", Statement: "The contact is someone@example.com."},
		{Topic: "Client", Statement: "Call +62 812 3456 7890 for help."},
		{Topic: "Log", Statement: "12:30:11 server started"},
		{Topic: "Log", Statement: "```\noutput\n```"},
		{Topic: "Log", Statement: strings.Repeat("long ", 200)},
		{Topic: "Progress", Statement: "Implemented the login page."},
		{Topic: "", Statement: "A statement without a topic."},
	} {
		if reusable(bad.Topic, bad.Statement, bad.Source) {
			t.Errorf("%q would be saved", bad.Statement)
		}
	}
	off := false
	s, sink, done := learnRun(t)
	if _, err := s.PatchSettings(t.Context(), reviewed.Scope, "owner", SettingsPatch{KnowledgeLearning: &off}); err != nil {
		t.Fatal(err)
	}
	if done(reviewed); sink.saves != 0 {
		t.Error("the owner switched learning off")
	}
	lead := learnedTask("t1", "n1")
	lead.Decisions = []Decision{ownerAnswer("Theme", "Which theme?", "Light")}
	lead.Decisions[0].Actor = "lead:maker"
	_, sink, done = learnRun(t)
	if done(lead); sink.saves != 0 {
		t.Error("an answer of the lead counts as one of the owner")
	}
}

func TestKnowledgeStaysInItsProjectAndIsBounded(t *testing.T) {
	s, sink, _ := learnRun(t)
	for i := range 12 {
		id := "project-theme-" + string(rune('a'+i))
		sink.set("p", KnowledgeNote{ID: id, Active: true, Revision: "r", Description: "Theme rule " + id, Body: strings.Repeat("theme ", 200)})
	}
	sink.set("p", KnowledgeNote{ID: "project-theme-old", Active: false, Description: "Theme rule old", Body: "OLD NOTE"})
	sink.set("p", KnowledgeNote{ID: "project-database", Active: true, Description: "Database backups", Body: "BACKUP NOTE"})
	step := PlanNode{Kind: "work", Title: "Theme", Goal: "Change the theme rule"}
	got := s.knowledgeFor(t.Context(), Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}}, step)
	if n := strings.Count(got, "\n- ["); n == 0 || n > maxKnowledge || len([]rune(got)) > maxKnowledgeText+500 {
		t.Fatalf("%d notes, %d characters", n, len(got))
	}
	if strings.Contains(got, "OLD NOTE") || strings.Contains(got, "BACKUP NOTE") {
		t.Fatalf("prompt %s", got)
	}
	for name, task := range map[string]Task{
		"another project": {Scope: Scope{Kind: ScopeProject, ProjectID: "q"}},
		"workbench":       {Scope: Scope{Kind: ScopeWorkbench, SpaceID: "p"}},
	} {
		if got := s.knowledgeFor(t.Context(), task, step); got != "" {
			t.Errorf("%s reads %s", name, got)
		}
	}
	if s.knowledgeFor(t.Context(), Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}}, PlanNode{Kind: "check", Goal: step.Goal}) != "" {
		t.Error("a check has no prompt")
	}
	if s.knowledgeFor(t.Context(), Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}}, PlanNode{Kind: planNodeKind, Goal: step.Goal}) == "" {
		t.Error("the lead plans without the notes")
	}
}

// One task finds something out. The next task of the project reads it once.
func TestNextTaskStartsWithTheKnowledge(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","learned":[{"topic":"Invoice format","statement":"The invoice number starts with the year.","kind":"decision","source":"docs/invoice.md"}]}`)}, nil
	})
	sink := &fakeKnowledgeSink{}
	g.SetKnowledgeSink(sink)
	first := workStep("a")
	first.Checks = []StageGate{{ID: "c", Kind: "automated_check", Name: "ok", Command: "true", Required: true}}
	g.start(t, []PlanNode{first})
	g.wait(t, over)
	g.wg.Wait()
	next := workStep("b")
	next.Goal = "Print the invoice number"
	saveReviewB(t, g.Service, Task{ID: "next", Title: "next", Scope: g.scope, ProjectID: g.scope.ProjectID, State: TaskQueued, StageID: StageInProgress, Revision: 1, PlanRevision: 1, Autonomy: AutonomyAuto, Coordinator: "worker", Plan: Plan{Revision: 1, Nodes: []PlanNode{next}}})
	g.DispatchReadyNodes(t.Context(), g.scope, "next")
	waitForTaskState(t, g.Service, g.scope, "next", over)
	if got := g.request("b", 0).Instructions; strings.Count(got, "The invoice number starts with the year.") != 1 {
		t.Fatalf("prompt %s", got)
	}
	if got := g.request("a", 0).Instructions; strings.Contains(got, knowledgeHeader) {
		t.Fatalf("the first step had notes: %s", got)
	}
}

// The time of the decision counts, not the time at which its task ended.
func TestNewerOwnerDecisionStays(t *testing.T) {
	_, sink, done := learnRun(t)
	decided := func(id, answer string, day int) Task {
		task := learnedTask(id, "n")
		task.Decisions = []Decision{ownerAnswer("Database", "Which database?", answer)}
		at := time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC)
		task.Decisions[0].ResolvedAt = &at
		return task
	}
	parts := func() (now, before string) {
		now, before, _ = strings.Cut(noteText(t, sink, "project-database"), "## Earlier")
		return now, before
	}
	done(decided("new", "Postgres", 20))
	done(decided("old", "MySQL", 1))
	if now, before := parts(); !strings.Contains(now, "Postgres") || strings.Contains(now, "MySQL") || !strings.Contains(before, "MySQL") {
		t.Fatalf("now %s before %s", now, before)
	}
	// The owner writes the note by hand on day 25.
	n, _ := sink.KnowledgeNote(t.Context(), "p", "project-database")
	n.Body, n.Updated = "Use SQLite.", time.Date(2026, 5, 25, 0, 0, 0, 0, time.UTC)
	sink.set("p", n)
	done(decided("older", "Oracle", 24))
	if now, _ := parts(); !strings.HasPrefix(now, "Use SQLite.") {
		t.Fatalf("now %s", now)
	}
	done(decided("newest", "DuckDB", 26))
	if now, _ := parts(); !strings.Contains(now, "DuckDB") || strings.Contains(now, "SQLite") {
		t.Fatalf("now %s", now)
	}
}

// How it is does not replace how it should be, also when no owner decided it.
func TestObservedStateDoesNotReplaceADecision(t *testing.T) {
	s, sink, done := learnRun(t)
	found := func(id, statement, kind string, day int) {
		task := learnedTask(id, "n", Learning{Topic: "Cache", Statement: statement, Kind: kind})
		at := time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC)
		task.Attempts[0].EndedAt = &at
		done(task)
	}
	found("t1", "The cache must use Redis.", "decision", 1)
	found("t2", "The cache uses a local file.", "state", 2)
	found("t3", "The cache uses memory only.", "state", 3)
	found("t4", "The cache uses a table.", "state", 1)
	text := noteText(t, sink, "project-cache")
	now, before, _ := strings.Cut(text, "## Earlier")
	if !strings.HasPrefix(now, "The cache must use Redis.") || !strings.Contains(now, needsClarifying) || !strings.Contains(now, "memory only") ||
		strings.Contains(now, "local file") || strings.Contains(now, "a table") || !strings.Contains(before, "local file") {
		t.Fatalf("note %s", text)
	}
	prompt := s.knowledgeFor(t.Context(), Task{Scope: Scope{Kind: ScopeProject, ProjectID: "p"}, Title: "Cache"}, PlanNode{Kind: "work", Goal: "Change the cache"})
	if !strings.Contains(prompt, "how it was found") || !strings.Contains(prompt, "Redis") {
		t.Fatalf("prompt %s", prompt)
	}
	// The work agrees with the decision now.
	found("t5", "The cache must use Redis.", "state", 9)
	if text = noteText(t, sink, "project-cache"); strings.Contains(text, needsClarifying) {
		t.Fatalf("note %s", text)
	}
	// A decision that ends later but is older than the state keeps both.
	done(learnedTask("s1", "n", Learning{Topic: "Port", Statement: "The port is 80.", Kind: "state"}))
	old := learnedTask("s2", "n")
	old.Decisions = []Decision{ownerAnswer("Port", "Which port?", "Port 443")}
	at := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	old.Decisions[0].ResolvedAt = &at
	done(old)
	if text = noteText(t, sink, "project-port"); !strings.HasPrefix(text, "Which port?") || !strings.Contains(text, needsClarifying) {
		t.Fatalf("note %s", text)
	}
}

// All steps of a changed plan keep their results, so the task ends at once.
func TestTaskThatEndsWithKeptStepsIsLearnedFrom(t *testing.T) {
	g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done","learned":[{"topic":"Invoice format","statement":"The invoice number starts with the year.","kind":"decision"}]}`)}, nil
	})
	first := workStep("a")
	first.Checks = []StageGate{{ID: "c", Kind: "automated_check", Name: "ok", Command: "true", Required: true}}
	g.start(t, []PlanNode{first})
	task := g.wait(t, over)
	g.wg.Wait()
	sink := &fakeKnowledgeSink{}
	g.SetKnowledgeSink(sink)
	prev := task.Revision
	task.State, task.StageID, task.Plan.Nodes[0].State, task.Plan.Nodes[0].Recheck = TaskQueued, StageInProgress, NodePending, true
	task.Revision++
	if _, err := g.store.SaveTask(t.Context(), task, prev, nil, nil); err != nil {
		t.Fatal(err)
	}
	g.DispatchReadyNodes(t.Context(), g.scope, task.ID)
	task = g.wait(t, over)
	if len(task.Attempts) != 1 || task.State != TaskDone {
		t.Fatalf("state %s, %d attempts", task.State, len(task.Attempts))
	}
	if sink.saves != 1 {
		t.Fatalf("%d notes saved", sink.saves)
	}
}

type unboundSink struct{ fakeKnowledgeSink }

func (*unboundSink) KnowledgeNote(context.Context, string, string) (KnowledgeNote, error) {
	return KnowledgeNote{}, sharedmemory.ErrUnbound
}

// The owner reads in the activity that a project without shared memory learns
// nothing.
func TestProjectWithoutSharedMemorySaysSo(t *testing.T) {
	s, _, done := learnRun(t)
	s.SetKnowledgeSink(&unboundSink{})
	task := done(learnedTask("t1", "n1", Learning{Topic: "Build", Statement: "The build needs Node 22.", Kind: "state"}, Learning{Topic: "Port", Statement: "The server uses port 8080.", Kind: "state"}))
	events, _, _, err := s.store.ListEvents(t.Context(), task.Scope.Key(), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == "knowledge.not_saved" {
			n++
		}
	}
	if n != 1 || len(task.Knowledge) != 0 {
		t.Fatalf("%d entries, notes %v", n, task.Knowledge)
	}
}

// Everything that a note holds is read again before it is saved: the title of
// the step, the name of the task and the history of the note.
func TestNoPartOfANoteCarriesPrivateData(t *testing.T) {
	const mail, phone, key = "person@example.com", "+62 812 3456 7890", "api_key=abcdef123456"
	good := Learning{Topic: "Build", Statement: "The build needs Node 22.", Kind: "state"}
	leaks := func(t *testing.T, sink *fakeKnowledgeSink) {
		t.Helper()
		for _, n := range sink.notes["p"] {
			for _, bad := range []string{mail, phone, "812 3456", "abcdef123456"} {
				if strings.Contains(n.ID+n.Description+n.Body, bad) {
					t.Errorf("the note holds %q:\n%s", bad, n.Body)
				}
			}
		}
	}
	for name, change := range map[string]func(*Task){
		"mail in the step title":  func(v *Task) { v.Plan.Nodes[0].Title = "Write to " + mail },
		"phone in the step title": func(v *Task) { v.Plan.Nodes[0].Title = "Call " + phone },
		"key in the step title":   func(v *Task) { v.Plan.Nodes[0].Title = "Use " + key },
		"mail in the step id": func(v *Task) {
			v.Plan.Nodes[0].Title, v.Plan.Nodes[0].ID, v.Attempts[0].NodeID, v.Checks[0].NodeID = "", mail, mail, mail
		},
		"mail in the task key": func(v *Task) { v.Key = mail },
		"owner answer": func(v *Task) {
			v.Plan.Nodes[0].Title = "Write to " + mail
			d := ownerAnswer("Theme", "Which theme?", "Light")
			d.NodeID = v.Plan.Nodes[0].ID
			v.Decisions = []Decision{d}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, sink, done := learnRun(t)
			task := learnedTask("t1", "n1", good)
			change(&task)
			done(task)
			if sink.saves == 0 {
				t.Error("the safe fact is lost")
			}
			leaks(t, sink)
		})
	}
	// A note from before this rule is cleaned with its next change.
	t.Run("history", func(t *testing.T) {
		_, sink, done := learnRun(t)
		done(learnedTask("t1", "n1", good))
		n := sink.notes["p"]["project-build"]
		n.Body = strings.ReplaceAll(n.Body, "step Build", "step Write to "+mail)
		if !strings.Contains(n.Body, mail) {
			t.Fatalf("no source in %s", n.Body)
		}
		sink.notes["p"][n.ID] = n
		later := learnedTask("t2", "n1", Learning{Topic: "Build", Statement: "The build needs Node 24.", Kind: "state"})
		later.Attempts[0].StartedAt = later.Attempts[0].StartedAt.AddDate(0, 1, 0)
		done(later)
		if body := sink.notes["p"]["project-build"].Body; !strings.Contains(body, "Node 24") || !strings.Contains(body, "Node 22") {
			t.Fatalf("notes = %+v", sink.notes)
		}
		leaks(t, sink)
	})
}

func TestNotesRefuseSecretsAndContacts(t *testing.T) {
	for _, text := range []string{
		"The admin password is hunter2-Prod!", "password: hunter2", `{"password":"hunter2-Prod"}`, "kata sandi adalah rahasia123", "token: 9f8a7b6c5d4e", "Use " + "sk_" + "live_51H8xExampleExample",
		"JWT eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijk", "-----BEGIN PRIVATE KEY----- MIIEvQ", "postgres://app:example@localhost/app",
		"Call 555-1234", "Call 0812/3456/7890", "Call 0812\u00a03456\u00a07890", "Call 0812\u20133456\u20137890", "Write to jo@müller.de",
		"db_password: hunter2", "client_secret: abcdef", "adminPassword: hunter2", "DB_PASS=hunter2", "MYSQL_PWD=hunter2", "passwd: hunter2", "the password hunter2 works for staging",
		"the password is correcthorse", "Use the PIN 482913 for the admin page", "login admin / hunter2", "Basic YWRtaW46aHVudGVyMg==", "Post to https://hooks.slack.com/services/T0/B0/x", "https://api.example.com/?key=abc123def456",
		"Write to jo (at) example.com", "Call ٠٨١٢ ٣٤٥٦ ٧٨٩٠", "password: 2026-12-28", "Call 021 555 123 456", "phone 0812-34-56-7890", "phone 0812-34-56 7890", "call 0812.345.678 days", "ring 0812 345 678 days a week", "telp 5551234",
	} {
		if !private(text) || reusable("Login", text, "") {
			t.Errorf("%q may be saved", text)
		}
	}
	for _, text := range []string{
		"The build needs Node 22.", "Password hashing uses bcrypt.", "The token is refreshed every hour.", "The API listens on port 18300.", "Docs are at https://example.com/a/b.", "Images are 1920x1080.",
		"Releases happen on 2026-12-28 10:30.", "Server 192.168.100.200 is staging.", "Max upload is 100.000.000 bytes.", "Token lifetime is 3600 seconds, a refresh token is 30 days.", "Test pass: 120 of 120 must be green.",
		"The password is hashed with bcrypt.", "The password is at least 12 characters.", "Basic authentication is off.", "The login is at /v2/login.", "The budget is Rp 100.000.000.",
	} {
		if private(text) || !reusable("Build", text, "") {
			t.Errorf("%q is refused", text)
		}
	}
}
