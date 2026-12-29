package orchestration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// scenario runs a whole Project task from the owner's request to the report:
// the lead writes the plan, the workers do the steps and a reviewer judges.
type scenario struct {
	*graphRun
	id  string
	dir string

	mu    sync.Mutex
	heard []Notice
}

func startScenario(t *testing.T, dir, brief string, draft map[string]any, work func(r ExecutionRequest, try int) (ExecutionStatus, error)) *scenario {
	t.Helper()
	sc := &scenario{dir: dir}
	sc.graphRun = newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		switch {
		case isPlanStep(r.NodeID):
			return ExecutionStatus{State: "completed", Summary: draftText(t, draft)}, nil
		case r.Role == RoleReviewer:
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok")}, nil
		}
		return work(r, try)
	})
	sc.ownerChose(t, "worker")
	sc.store = noticeStore{sc.store, sc.hear}
	task, err := sc.CreateTask(t.Context(), sc.scope, "owner", CreateTaskRequest{
		Title: "Job", Brief: brief, Workspace: dir, Coordinator: "worker", DraftPlan: true, Autonomy: AutonomyAuto, SourceSessionID: "chat",
	})
	if err != nil {
		t.Fatal(err)
	}
	sc.id = task.ID
	t.Cleanup(sc.wg.Wait)
	return sc
}

func (sc *scenario) hear(n Notice) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.heard = append(sc.heard, n)
}

func (sc *scenario) notices(label string) (n int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, h := range sc.heard {
		if strings.Contains(h.Label, label) {
			n++
		}
	}
	return n
}

func (sc *scenario) until(t *testing.T, pred func(Task) bool) Task {
	t.Helper()
	return waitForTaskState(t, sc.Service, sc.scope, sc.id, pred)
}

// restart opens the same tasks in a new service, as a new daemon does.
func (sc *scenario) restart(t *testing.T) {
	t.Helper()
	old := sc.Service
	old.Close()
	old.wg.Wait()
	sc.Service = NewService(ServiceOptions{
		Adapters: old.adapters, Store: old.store, Workspace: old.workspace, EvidenceHome: t.TempDir(),
		Admission: NewResourceAdmission(&testSampler{snap: ResourceSnapshot{CPUs: 4, AvailRAMMB: 4096}}),
	})
	t.Cleanup(sc.Close)
	if err := sc.ReconcileOnStartup(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func fileStep(r ExecutionRequest, text string, outcome string) (ExecutionStatus, error) {
	if err := os.WriteFile(filepath.Join(r.WorktreePath, r.NodeID+".txt"), []byte(text), 0o600); err != nil {
		return ExecutionStatus{}, err
	}
	return ExecutionStatus{State: "completed", Summary: report(outcome)}, nil
}

func done(id string) string {
	return `{"outcome":"done","summary":"made ` + id + `","outputs":[{"name":"` + id + `","path":"` + id + `.txt"}]}`
}

// Backend and Frontend work from one contract. Backend fails and is repaired
// while Frontend goes on, and Integration runs once with both results.
func TestCodingScenario(t *testing.T) {
	front := make(chan struct{})
	draft := map[string]any{
		"contracts": []any{map[string]any{"name": "API", "text": "GET /bill returns total"}},
		"steps": []any{
			draftStep("backend", map[string]any{"contracts": []string{"API"}, "group": "Build"}),
			draftStep("frontend", map[string]any{"contracts": []string{"API"}, "group": "Build"}),
			draftStep("integration", map[string]any{"depends_on": []string{"backend", "frontend"}, "inputs": []any{
				map[string]any{"step": "backend", "name": "backend"}, map[string]any{"step": "frontend", "name": "frontend"},
			}}),
		},
	}
	sc := startScenario(t, initTempGitRepo(t), "Build the bill page", draft, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		switch r.NodeID {
		case "frontend":
			<-front
		case "backend":
			if try == 1 {
				st, _ := fileStep(r, "half", done("backend"))
				st.State, st.Error = "failed", "tests fail"
				return st, nil
			}
			close(front) // The repair is under way while Frontend still works.
		case "integration":
			for _, id := range []string{"backend", "frontend"} {
				if b, _ := os.ReadFile(filepath.Join(r.WorktreePath, id+".txt")); string(b) != "whole "+id {
					t.Errorf("integration reads %q from %s", b, id)
				}
			}
		}
		return fileStep(r, "whole "+r.NodeID, done(r.NodeID))
	})
	got := sc.until(t, over)
	if got.State != TaskDone || sc.count("backend") != 2 || sc.count("frontend") != 1 || sc.count("integration") != 1 {
		t.Fatalf("%s %q: backend %d, frontend %d, integration %d", got.State, got.Reason, sc.count("backend"), sc.count("frontend"), sc.count("integration"))
	}
	for _, id := range []string{"backend", "frontend"} {
		if !strings.Contains(sc.request(id, 0).Instructions, "GET /bill returns total") {
			t.Errorf("%s works without the contract", id)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(sc.dir, "integration.txt")); string(b) != "whole integration" {
		t.Fatalf("the result is not in the project: %q", b)
	}
}

// A campaign goes up to the owner's approval. Two answers, a restart and a lost
// answer of the publisher still publish it once.
func TestMarketingScenario(t *testing.T) {
	quickTransport(t, time.Millisecond)
	draft := map[string]any{"steps": []any{
		draftStep("audience", nil),
		draftStep("copy", map[string]any{"depends_on": []string{"audience"}}),
		draftStep("visuals", map[string]any{"depends_on": []string{"audience"}}),
		draftStep("campaign", map[string]any{"depends_on": []string{"copy", "visuals"}, "approval": "Publish this campaign?"}),
		draftStep("publish", map[string]any{"depends_on": []string{"campaign"}, "external": true}),
	}}
	lost := false
	sc := startScenario(t, t.TempDir(), "Prepare the launch campaign", draft, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "publish" && !lost {
			lost = true
			return ExecutionStatus{State: "failed", Error: "unexpected EOF"}, nil
		}
		return fileStep(r, r.NodeID, done(r.NodeID))
	})
	asked := sc.until(t, func(v Task) bool { return v.State == TaskNeedsInput })
	d := pendingOf(asked, "gate_approval")
	if d == nil || !strings.Contains(d.Reason, "Publish this campaign?") || sc.count("publish") != 0 {
		t.Fatalf("published %d times, decisions %+v", sc.count("publish"), asked.Decisions)
	}
	sc.restart(t)
	sc.Tick(t.Context())
	if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "agent:worker", ResolveDecisionRequest{DecisionID: d.ID, Response: "approve"}); err == nil {
		t.Fatal("a worker approved the publishing")
	}
	yes := ResolveDecisionRequest{DecisionID: d.ID, Response: "approve", CommandID: "yes"}
	for range 2 {
		if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "owner", yes); err != nil {
			t.Fatal(err)
		}
	}
	// The approved campaign does not publish itself. That action has its own question.
	asked = sc.until(t, func(v Task) bool { return pendingOf(v, "publish_approval") != nil })
	if sc.count("publish") != 0 {
		t.Fatal("published with the approval of the campaign")
	}
	if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "owner", ResolveDecisionRequest{DecisionID: pendingOf(asked, "publish_approval").ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	unsure := sc.until(t, func(v Task) bool { return pendingOf(v, "reconcile_uncertain") != nil })
	sc.restart(t)
	for range 3 {
		sc.Tick(t.Context())
	}
	time.Sleep(50 * time.Millisecond)
	if sc.count("publish") != 1 {
		t.Fatalf("published %d times", sc.count("publish"))
	}
	for _, id := range []string{"audience", "copy", "visuals", "campaign"} {
		if sc.count(id) != 1 {
			t.Errorf("%s ran %d times", id, sc.count(id))
		}
	}
	// The owner looked and found the campaign online, so the task ends without
	// a second try.
	u := pendingOf(unsure, "reconcile_uncertain")
	if _, err := sc.ResolveDecision(t.Context(), sc.scope, sc.id, "owner", ResolveDecisionRequest{DecisionID: u.ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	if got := sc.until(t, over); got.State != TaskDone || sc.count("publish") != 1 {
		t.Fatalf("%s %q, published %d times", got.State, got.Reason, sc.count("publish"))
	}
}

// Three sources are read at the same time in a folder without Git. The report
// finds a mistake in one of them, and only that source is read again.
func TestResearchScenario(t *testing.T) {
	draft := map[string]any{"steps": []any{
		draftStep("market", nil), draftStep("prices", nil), draftStep("rivals", nil),
		draftStep("summary", map[string]any{"depends_on": []string{"market", "prices", "rivals"}, "inputs": []any{
			map[string]any{"step": "market", "name": "market"}, map[string]any{"step": "prices", "name": "prices"}, map[string]any{"step": "rivals", "name": "rivals"},
		}}),
	}}
	var mu sync.Mutex
	together, most := 0, 0
	sc := startScenario(t, t.TempDir(), "Compare the market", draft, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "summary" {
			b, _ := os.ReadFile(filepath.Join(r.WorktreePath, "prices.txt"))
			if string(b) != "prices 2" {
				return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"invalid_input","input_problem":{"name":"prices","version":1,"reason":"the prices are from last year"}}`)}, nil
			}
			return fileStep(r, "summary", done("summary"))
		}
		mu.Lock()
		together++
		most = max(most, together)
		mu.Unlock()
		for range 200 { // Wait for a second source, however slow the computer is.
			mu.Lock()
			ok := most > 1
			mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		together--
		mu.Unlock()
		text := r.NodeID
		if r.NodeID == "prices" {
			text += " " + string(rune('0'+try))
		}
		return fileStep(r, text, done(r.NodeID))
	})
	got := sc.until(t, over)
	if got.State != TaskDone || sc.count("prices") != 2 || sc.count("market") != 1 || sc.count("rivals") != 1 || sc.count("summary") != 2 {
		t.Fatalf("%s %q: prices %d, market %d, rivals %d, summary %d", got.State, got.Reason, sc.count("prices"), sc.count("market"), sc.count("rivals"), sc.count("summary"))
	}
	if most < 2 {
		t.Error("the sources were read one after another")
	}
	if again := sc.request("prices", 1); !strings.Contains(again.PriorDiagnostic, "last year") || again.Goal == "" {
		t.Errorf("the producer does not read what is wrong: %+v", again)
	}
	if b, _ := os.ReadFile(filepath.Join(sc.dir, "summary.txt")); string(b) != "summary" {
		t.Fatalf("the report is not in the folder: %q", b)
	}

	// The chat hears of the end once, also after a restart.
	sc.restart(t)
	sc.Tick(t.Context())
	time.Sleep(50 * time.Millisecond)
	if n := sc.notices("is done"); n != 1 {
		t.Fatalf("%d reports of the end: %+v", n, sc.heard)
	}
	if sc.notices("needs you") != 0 {
		t.Fatalf("the chat heard of a routine repair: %+v", sc.heard)
	}
	if !slices.ContainsFunc(got.Artifacts, func(a Artifact) bool { return a.Name == "prices" && !a.Valid }) {
		t.Error("the wrong prices are still valid")
	}
}
