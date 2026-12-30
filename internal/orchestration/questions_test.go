package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const askBlock = "I set up the table.\n```lana-question\n" + `{"question":"Which database?","choices":["SQLite","Postgres","cancel"],"why":"It decides the driver"}` + "\n```"

// asker is a service with a worker that asks before it works, a lead and a
// worker beside it.
type asker struct {
	*Service
	scope  Scope
	mu     sync.Mutex
	runs   map[string][]ExecutionRequest
	review func(ExecutionRequest, int) string
	lead   func(ExecutionRequest) (ExecutionStatus, error)
	// ask is what the worker says in its run number n, from 1. Empty: it works.
	ask func(n int) string
}

func (a *asker) seen(node string) []ExecutionRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.runs[node])
}

func (a *asker) note(r ExecutionRequest) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := r.NodeID
	if strings.HasPrefix(key, "answer_") {
		key = "answer"
	}
	a.runs[key] = append(a.runs[key], r)
	return len(a.runs[key])
}

func newAsker(t *testing.T, ask func(int) string, lead string) *asker {
	t.Helper()
	a := &asker{runs: map[string][]ExecutionRequest{}, ask: ask}
	a.lead = func(ExecutionRequest) (ExecutionStatus, error) {
		return ExecutionStatus{State: "completed", Summary: lead}, nil
	}
	reg := NewAdapterRegistry()
	reg.Register(newFakeAdapter("worker", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		n := a.note(r)
		if r.NodeID == "db" {
			name := "first.txt"
			text := a.ask(n)
			if text == "" {
				name, text = "db.txt", "done"
			}
			return ExecutionStatus{State: "completed", Summary: text}, os.WriteFile(filepath.Join(r.WorktreePath, name), []byte("x"), 0o600)
		}
		return ExecutionStatus{State: "completed", Summary: "done"}, os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte("x"), 0o600)
	}))
	reg.Register(newFakeAdapter("lead", fullCaps(false), func(_ context.Context, r ExecutionRequest) (ExecutionStatus, error) {
		count := a.note(r)
		if r.Role == RoleReviewer {
			if a.review != nil {
				return ExecutionStatus{State: "completed", Summary: a.review(r, count)}, nil
			}
			var ids []reviewItem
			task, _ := a.GetTask(context.Background(), a.scope, r.TaskID)
			for _, d := range task.DoneWhen {
				ids = append(ids, reviewItem{ID: d.ID, Status: "met", Reason: "looked"})
			}
			return ExecutionStatus{State: "completed", Summary: "```lana-review\n" + asPrompt(reviewResult{Results: ids, Findings: []Finding{}}) + "\n```"}, nil
		}
		return a.lead(r)
	}))
	a.Service = newTaskActionService(t, reg, true)
	a.scope = taskActionScope(t, a.Service)
	return a
}

func (a *asker) task(t *testing.T, req CreateTaskRequest) Task {
	t.Helper()
	req.Title, req.Brief, req.Workspace, req.Coordinator = "Store", "Store the orders", initTempGitRepo(t), "lead"
	if req.Autonomy == "" {
		req.Autonomy = AutonomyAuto
	}
	if req.Plan == nil {
		step := func(id string, deps ...string) PlanNode {
			return PlanNode{ID: id, Title: id, Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress, DependsOn: deps, ScopePaths: []string{}}
		}
		req.Plan = &Plan{Nodes: []PlanNode{step("db"), step("page"), step("style", "page"), step("join", "db", "style")}}
	}
	task, err := a.CreateTask(t.Context(), a.scope, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.wg.Wait)
	return task
}

func once(n int) string {
	if n == 1 {
		return askBlock
	}
	return ""
}

func questionOf(t *testing.T, task Task) Decision {
	t.Helper()
	i := slices.IndexFunc(task.Decisions, func(d Decision) bool { return d.Kind == workerQuestion })
	if i < 0 {
		t.Fatalf("no question in %+v", task.Decisions)
	}
	return task.Decisions[i]
}

func TestOwnerAnswersAWorker(t *testing.T) {
	a := newAsker(t, once, "")
	task := a.task(t, CreateTaskRequest{Questions: QuestionsOwner, EvidenceRequests: []EvidenceRequest{{ID: "out", Kind: "file", Description: "x", NodeID: "db"}}})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool {
		return v.State == TaskNeedsInput && findPlanNode(v.Plan.Nodes, "style").State == NodePassed
	})
	d := questionOf(t, got)
	db := findPlanNode(got.Plan.Nodes, "db")
	if d.Status != "pending" || got.StageID != StageNeedYou || !strings.HasPrefix(d.Reason, "Which database?") || len(d.Choices) != 3 {
		t.Fatalf("stage %s question %+v", got.StageID, d)
	}
	if len(got.Decisions) != 1 || db.State != NodeNeedsInput || db.RetryCount != 0 || db.ResumeRef == "" {
		t.Fatalf("decisions %+v step %+v", got.Decisions, db)
	}
	if len(a.seen("join")) != 0 || len(a.seen("answer")) != 0 {
		t.Fatal("a step ran that must wait")
	}
	first := got.Attempts[slices.IndexFunc(got.Attempts, func(v Attempt) bool { return v.NodeID == "db" })]
	if strings.Contains(first.Summary, "lana-question") || !strings.Contains(first.Summary, "Asked: Which database?") {
		t.Fatalf("summary %q", first.Summary)
	}

	for _, actor := range []string{"rina", "owner:workbench-pane:p1"} {
		if _, err := a.ResolveDecision(t.Context(), a.scope, task.ID, actor, ResolveDecisionRequest{DecisionID: d.ID, Response: "SQLite"}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%s: %v", actor, err)
		}
	}
	// "cancel" is a proposed answer here, not an order to end the task.
	if _, err := a.ResolveDecision(t.Context(), a.scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "cancel", Comment: "no database at all"}); err != nil {
		t.Fatal(err)
	}
	got = waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return len(a.seen("db")) >= 2 })
	if got.State == TaskCanceled || got.StageID == StageNeedYou {
		t.Fatalf("state %s stage %s", got.State, got.StageID)
	}
	again := a.seen("db")[1]
	for _, want := range []string{"Which database?", "The owner answered: cancel", "no database at all"} {
		if !strings.Contains(again.PriorDiagnostic, want) {
			t.Fatalf("%q is not in %q", want, again.PriorDiagnostic)
		}
	}
	if _, err := os.Stat(filepath.Join(again.WorktreePath, "first.txt")); err != nil {
		t.Fatal("the step does not go on from its earlier work:", err)
	}
	if _, err := a.ResolveDecision(t.Context(), a.scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "SQLite"}); !errors.Is(err, ErrAlreadyResolved) {
		t.Fatalf("second answer: %v", err)
	}
}

func TestLeadAnswersAWorker(t *testing.T) {
	a := newAsker(t, once, "```lana-answer\n"+`{"owner":false,"answer":"SQLite","why":"The project has it already"}`+"\n```")
	task := a.task(t, CreateTaskRequest{})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State.IsTerminal() || pendingDecisionID(v) != "" })
	d := questionOf(t, got)
	if got.State != TaskDone || d.Status != "resolved" || d.Resolution != "SQLite" || d.Actor != "lead:lead" {
		t.Fatalf("state %s decisions %+v", got.State, got.Decisions)
	}
	if note := a.seen("db")[1].PriorDiagnostic; !strings.Contains(note, "The lead answered: SQLite") {
		t.Fatalf("note %q", note)
	}
	lead := a.seen("answer")[0]
	if lead.Role != RoleCoordinator || !strings.Contains(lead.Instructions, "Which database?") || !strings.Contains(lead.Instructions, "Store the orders") {
		t.Fatalf("lead reads %q", lead.Instructions)
	}
	if got.Progress.Total != got.Progress.Completed || strings.Contains(strings.Join(got.ChangedFiles, " "), "answer") {
		t.Fatalf("progress %+v files %v", got.Progress, got.ChangedFiles)
	}
	text, _ := PaneNotice(got)
	if !strings.Contains(text, "the lead answered a step: Which database?") {
		t.Fatalf("notice %q", text)
	}
}

func TestLeadPassesAQuestionOn(t *testing.T) {
	for name, c := range map[string]struct {
		reply ExecutionStatus
		want  string
	}{
		"only the owner": {ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"owner\":true,\"answer\":\"\",\"why\":\"It costs money\"}\n```"}, "It costs money"},
		"no block":       {ExecutionStatus{State: "completed", Summary: "Take SQLite."}, "no clear answer"},
		"empty answer":   {ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"owner\":false,\"answer\":\" \"}\n```"}, "no clear answer"},
		"failed":         {ExecutionStatus{State: "failed", Error: "no network"}, "could not answer: no network"},
		"no quota":       {ExecutionStatus{State: "failed", Error: "You've hit your usage limit"}, "could not answer"},
		"uncertain":      {ExecutionStatus{State: "uncertain", Uncertain: true}, "could not answer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAsker(t, once, "")
			a.lead = func(ExecutionRequest) (ExecutionStatus, error) { return c.reply, nil }
			task := a.task(t, CreateTaskRequest{})
			got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
			d := questionOf(t, got)
			if len(got.Decisions) != 1 || d.Status != "pending" || !strings.Contains(d.Reason, "Which database?") || !strings.Contains(d.Reason, c.want) || got.StageID != StageNeedYou {
				t.Fatalf("decisions %+v", got.Decisions)
			}
			if len(a.seen("answer")) != 1 || len(a.seen("db")) != 1 {
				t.Fatalf("runs %d %d", len(a.seen("answer")), len(a.seen("db")))
			}
		})
	}
}

func TestLeadStopsAnsweringAStepThatAsksForEver(t *testing.T) {
	a := newAsker(t, func(int) string { return askBlock }, "```lana-answer\n{\"answer\":\"SQLite\"}\n```")
	task := a.task(t, CreateTaskRequest{})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	if n := len(a.seen("answer")); n != maxLeadAnswers || len(got.Decisions) != maxLeadAnswers+1 {
		t.Fatalf("lead answered %d times, %d questions", n, len(got.Decisions))
	}
}

func TestWhoAnswers(t *testing.T) {
	for _, c := range []struct {
		mode        AutonomyMode
		scope, task string
		want        bool
	}{
		{AutonomyAskFirst, "", "", false},
		{AutonomyAuto, "", "", true},
		{AutonomyFullAuto, "auto", "auto", true},
		{AutonomyAskFirst, "lead", "", true},
		{AutonomyAuto, "owner", "", false},
		{AutonomyAuto, "owner", "auto", true},
		{AutonomyAskFirst, "lead", "auto", false},
		{AutonomyAskFirst, "owner", "lead", true},
		{AutonomyFullAuto, "lead", "owner", false},
	} {
		if got := (Task{Autonomy: c.mode, Questions: c.task}).leadAnswers(ScopeSettings{Questions: c.scope}); got != c.want {
			t.Errorf("%+v = %v", c, got)
		}
	}
}

func TestQuestionSettings(t *testing.T) {
	a := newAsker(t, once, "")
	patch := func(v string) (ScopeSettings, error) {
		return a.PatchSettings(t.Context(), a.scope, "rina", SettingsPatch{Questions: &v, Source: "chat"})
	}
	if _, err := patch("nobody"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad value: %v", err)
	}
	if set, err := patch("Leader"); err != nil || set.Questions != QuestionsLead || set.Sources["questions"] != "chat" {
		t.Fatalf("%+v %v", set, err)
	}
	if set, err := patch("owner"); err != nil || set.Questions != QuestionsOwner {
		t.Fatalf("%+v %v", set, err)
	}
	if _, err := a.CreateTask(t.Context(), a.scope, "owner", CreateTaskRequest{Title: "x", Questions: "nobody"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad task value: %v", err)
	}
	// The setting of the project counts for a task without its own choice.
	task := a.task(t, CreateTaskRequest{})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	if len(a.seen("answer")) != 0 {
		t.Fatal("the lead answered")
	}
	for _, v := range []string{"", "nobody"} {
		if _, err := a.PerformTaskAction(t.Context(), a.scope, got.ID, "owner", TaskActionRequest{Action: "set_questions", Questions: v}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

// The owner says "let the lead decide" while a question is open, and takes it back.
func TestOpenQuestionMovesToTheLeadAndBack(t *testing.T) {
	hold := make(chan struct{})
	a := newAsker(t, once, "")
	a.lead = func(ExecutionRequest) (ExecutionStatus, error) {
		<-hold
		return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"Postgres\"}\n```"}, nil
	}
	task := a.task(t, CreateTaskRequest{Questions: QuestionsOwner})
	waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	set := func(v string) {
		t.Helper()
		if _, err := a.PerformTaskAction(t.Context(), a.scope, task.ID, "rina", TaskActionRequest{Action: "set_questions", Questions: v}); err != nil {
			t.Fatal(err)
		}
	}
	set(QuestionsLead)
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return len(a.seen("answer")) == 1 })
	if d := questionOf(t, got); d.Status != withLead || got.StageID == StageNeedYou || got.State == TaskNeedsInput {
		t.Fatalf("state %s stage %s %+v", got.State, got.StageID, d)
	}
	set(QuestionsOwner)
	close(hold)
	a.wg.Wait()
	got, _ = a.GetTask(t.Context(), a.scope, task.ID)
	d := questionOf(t, got)
	if d.Status != "pending" || got.State != TaskNeedsInput || got.StageID != StageNeedYou || len(a.seen("db")) != 1 {
		t.Fatalf("state %s stage %s %+v", got.State, got.StageID, d)
	}
	if _, err := a.ResolveDecision(t.Context(), a.scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: d.ID, Response: "SQLite"}); err != nil {
		t.Fatal(err)
	}
	waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskDone })
}

func TestClosedStepsDropTheirQuestion(t *testing.T) {
	for _, action := range []string{"skip", "cancel", "retry"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			hold := make(chan struct{})
			a := newAsker(t, once, "")
			a.lead = func(ExecutionRequest) (ExecutionStatus, error) {
				<-hold
				return ExecutionStatus{State: "completed", Summary: "```lana-answer\n{\"answer\":\"Postgres\"}\n```"}, nil
			}
			task := a.task(t, CreateTaskRequest{})
			got := waitForTaskState(t, a.Service, a.scope, task.ID, func(Task) bool { return len(a.seen("answer")) == 1 })
			_, err := a.PerformTaskAction(t.Context(), a.scope, task.ID, "owner", TaskActionRequest{Action: action, NodeID: "db", Reason: "not needed", ExpectedRevision: 0})
			close(hold)
			if err != nil {
				t.Fatalf("%v, step %+v", err, findPlanNode(got.Plan.Nodes, "db"))
			}
			got = waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskDone || v.State == TaskCanceled })
			if d := questionOf(t, got); d.Status != "invalidated" {
				t.Fatalf("state %s %+v", got.State, d)
			}
		})
	}
}

func TestChecksWaitForTheAnswer(t *testing.T) {
	a := newAsker(t, once, "")
	task := a.task(t, CreateTaskRequest{Questions: QuestionsOwner, Plan: &Plan{Nodes: []PlanNode{{
		ID: "db", Title: "db", Kind: "work", Role: RoleWorker, Assignee: "worker", StageID: StageInProgress,
		Checks: []StageGate{{ID: "file", Kind: "automated_check", Name: "file", Command: "test -f db.txt", Required: true}},
	}}}})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	if d := questionOf(t, got); len(got.Decisions) != 1 || len(got.Checks) != 0 {
		t.Fatalf("%+v checks %+v", d, got.Checks)
	}
}

// A lead without a free agent leaves the question to the owner.
func TestNoLeadAsksTheOwner(t *testing.T) {
	a := newAsker(t, once, "")
	task := a.task(t, CreateTaskRequest{Questions: QuestionsOwner})
	waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	ad, _ := a.adapters.Get("lead")
	ad.(*fakeAdapter).avail = false
	got, err := a.PerformTaskAction(t.Context(), a.scope, task.ID, "owner", TaskActionRequest{Action: "set_questions", Questions: QuestionsLead})
	if err != nil || questionOf(t, got).Status != "pending" || got.State != TaskNeedsInput {
		t.Fatalf("%v state %s %+v", err, got.State, got.Decisions)
	}
}

func TestDecideInChat(t *testing.T) {
	a := newAsker(t, once, "")
	task := a.task(t, CreateTaskRequest{Questions: QuestionsOwner})
	got := waitForTaskState(t, a.Service, a.scope, task.ID, func(v Task) bool { return v.State == TaskNeedsInput })
	asked := questionOf(t, got).CreatedAt
	say := func(text string, at time.Time) []OwnerWords { return []OwnerWords{{Text: text, At: at}} }
	later := asked.Add(time.Minute)
	for name, c := range map[string]struct {
		answer ChatAnswer
		said   []OwnerWords
	}{
		"no words":     {ChatAnswer{Response: "SQLite"}, say("pakai sqlite", later)},
		"other words":  {ChatAnswer{Response: "SQLite", OwnerWords: "pakai postgres"}, say("pakai sqlite", later)},
		"nothing said": {ChatAnswer{Response: "SQLite", OwnerWords: "pakai sqlite"}, nil},
		"too early":    {ChatAnswer{Response: "SQLite", OwnerWords: "pakai sqlite"}, say("pakai sqlite", asked.Add(-time.Second))},
		"no response":  {ChatAnswer{OwnerWords: "pakai sqlite"}, say("pakai sqlite", later)},
		"unknown id":   {ChatAnswer{DecisionID: "dec_x", Response: "SQLite", OwnerWords: "pakai sqlite"}, say("pakai sqlite", later)},
	} {
		if _, err := a.DecideInChat(t.Context(), a.scope, task.ID, c.answer, c.said); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	got, err := a.DecideInChat(t.Context(), a.scope, task.ID, ChatAnswer{Response: "SQLite, one file per shop", OwnerWords: "pakai SQLite aja"}, say("Oke, pakai sqlite aja, satu file per toko", later))
	if err != nil {
		t.Fatal(err)
	}
	if d := questionOf(t, got); d.Status != "resolved" || d.Resolution != "SQLite, one file per shop" || d.Actor != "owner" {
		t.Fatalf("%+v", d)
	}
}

func TestQuestionReachesTheChatWhileOthersWork(t *testing.T) {
	d := Decision{ID: "dec_1", Kind: workerQuestion, Reason: "Which database?", Choices: []string{}, Status: withLead}
	old := Task{ID: "t", Key: "T-1", SourceSessionID: "s", State: TaskRunning, Decisions: []Decision{d}}
	if _, ok := taskNotice(Task{}, old); ok {
		t.Fatal("the lead still answers it")
	}
	now := cloneJSON(old)
	now.Decisions[0].Status = "pending"
	n, ok := taskNotice(old, now)
	if !ok || !n.Asks || !strings.Contains(n.Text, "Which database?") || !strings.Contains(n.Text, "own words") {
		t.Fatalf("%v %+v", ok, n)
	}
	if _, ok := taskNotice(now, now); ok {
		t.Fatal("told twice")
	}
}

func TestParseQuestion(t *testing.T) {
	block := func(s string) string { return "Report.\n```lana-question\n" + s + "\n```\n" }
	for name, c := range map[string]struct {
		text    string
		ok      bool
		want    string
		choices int
	}{
		"plain report":    {"Done.\n```lana-result\n{}\n```", false, "", 0},
		"only a mention":  {"May I use lana-question here?", false, "", 0},
		"empty":           {block(""), false, "", 0},
		"no question":     {block(`{"choices":["a"]}`), false, "", 1},
		"the example":     {block(`{"question":"the question","choices":["first choice"]}`), false, "the question", 1},
		"only signs":      {block(`{"question":"..."}`), false, "...", 0},
		"not closed":      {"```lana-question\n{\"question\":\"A?\"}", false, "", 0},
		"inside a quote":  {"````md\n```lana-question\n{\"question\":\"A?\"}\n```\n````", false, "", 0},
		"good":            {block(`{"question":" A? ","choices":["x","x"," ","y"],"why":"z"}`), true, "A?", 2},
		"broken JSON":     {block(`May I delete "orders"?`), true, `May I delete "orders"?`, 0},
		"too many":        {block(`{"question":"A?","choices":["1","2","3","4","5","6","7"]}`), true, "A?", 6},
		"after a result":  {"```lana-result\n{}\n```\n" + block(`{"question":"A?"}`), true, "A?", 0},
		"long is cut off": {block(`{"question":"` + strings.Repeat("a", 5000) + `"}`), true, "", 0},
	} {
		q, ok := parseQuestion(c.text)
		if ok != c.ok || ok && c.want != "" && q.Question != c.want || len(q.Choices) != c.choices || len([]rune(q.Question)) > 2001 {
			t.Errorf("%s: %v %+v", name, ok, q)
		}
	}
	b, _ := json.Marshal(Task{Decisions: []Decision{}})
	if strings.Contains(string(b), `"questions"`) {
		t.Error("an unset choice must not be on the wire")
	}
}
