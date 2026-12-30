package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestOrchestrationToolStrictScopingAndOwnerGuards(t *testing.T) {
	ctx := context.Background()
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()

	scopeA := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-a"}
	scopeB := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-b"}
	wsA := t.TempDir()
	wsB := t.TempDir()

	// Seed a task in scopeB so we can verify scopeA sessions can NEVER see it.
	taskB, err := svc.CreateTask(ctx, scopeB, "owner", orchestration.CreateTaskRequest{
		Title: "Secret B", Brief: "Belongs to B", Workspace: wsB,
	})
	if err != nil {
		t.Fatal(err)
	}

	resolver := func(_ context.Context, sessionID string) (orchestration.Scope, string, error) {
		switch sessionID {
		case "sess-a":
			return scopeA, wsA, nil
		default:
			return orchestration.Scope{}, "", errors.New("session has no authorized scope")
		}
	}
	tool := NewOrchestrationTool(svc, resolver, nil)

	// 1. Missing SessionID -> rejected.
	out, err := tool.Call(ctx, core.ToolCtx{OwnerTurn: true}, json.RawMessage(`{"operation":"status"}`))
	if err != nil || out.Status != core.ToolStatusError || !strings.Contains(out.Output, "missing trusted session") {
		t.Fatalf("missing session expected error, got out=%+v err=%v", out, err)
	}

	// 2. Unauthorized session -> rejected.
	out, err = tool.Call(ctx, core.ToolCtx{SessionID: "sess-unbound", OwnerTurn: true}, json.RawMessage(`{"operation":"status"}`))
	if err != nil || out.Status != core.ToolStatusError || !strings.Contains(out.Output, "permission denied") {
		t.Fatalf("unbound session expected permission denied, got out=%+v err=%v", out, err)
	}

	// 3. Model attempting to pass scope_kind / scope_id / workspace -> rejected by strict schema!
	out, err = tool.Call(ctx, core.ToolCtx{SessionID: "sess-a", OwnerTurn: true}, json.RawMessage(`{"operation":"status","scope_kind":"project","scope_id":"proj-b"}`))
	if err != nil || out.Status != core.ToolStatusError {
		t.Fatalf("injected scope fields must be rejected, got out=%+v err=%v", out, err)
	}

	// 4. Model attempting to resolve owner decision -> rejected!
	out, err = tool.Call(ctx, core.ToolCtx{SessionID: "sess-a", OwnerTurn: true}, json.RawMessage(`{"operation":"decision","task_id":"`+taskB.ID+`"}`))
	if err != nil || out.Status != core.ToolStatusError {
		t.Fatalf("decision operation must be rejected for agents, got out=%+v err=%v", out, err)
	}

	// 5. Cross-scope task inspection -> fails (cannot see scopeB's task from sess-a!).
	out, err = tool.Call(ctx, core.ToolCtx{SessionID: "sess-a", OwnerTurn: true}, json.RawMessage(`{"operation":"status","task_id":"`+taskB.ID+`"}`))
	if err != nil || out.Status != core.ToolStatusError {
		t.Fatalf("cross-scope task lookup must fail, got out=%+v err=%v", out, err)
	}

	// 6. Non-owner or nested subagent turn cannot create tasks or mutate settings!
	for _, tc := range []core.ToolCtx{
		{SessionID: "sess-a", OwnerTurn: false, Depth: 0, AgentName: "lana"},
		{SessionID: "sess-a", OwnerTurn: true, Depth: 1, AgentName: "subagent"},
	} {
		out, _ = tool.Call(ctx, tc, json.RawMessage(`{"operation":"create","title":"Unauthorized","brief":"nope"}`))
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, "permission denied") {
			t.Fatalf("non-root/non-owner create expected permission denied, got %+v", out)
		}
		out, _ = tool.Call(ctx, tc, json.RawMessage(`{"operation":"settings","chat_instruction":"Set 4 workers"}`))
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, "permission denied") {
			t.Fatalf("non-root/non-owner settings mutation expected permission denied, got %+v", out)
		}
		out, _ = tool.Call(ctx, tc, json.RawMessage(`{"operation":"action","action":"follow_up","task_id":"x","reason":"more"}`))
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, "permission denied") {
			t.Fatalf("an agent started a follow-up on its own: %+v", out)
		}
	}

	// 7. Root owner turn creates task bound strictly to scopeA + wsA and returns a short receipt!
	out, err = tool.Call(ctx, core.ToolCtx{SessionID: "sess-a", TurnID: "turn-1", CallID: "call-1", OwnerTurn: true, Depth: 0, AgentName: "lana"}, json.RawMessage(`{"operation":"create","title":"Valid task","brief":"Allowed","command_id":"tool-create-1"}`))
	if err != nil || out.Status != core.ToolStatusSuccess {
		t.Fatalf("valid root owner create failed: out=%+v err=%v", out, err)
	}
	var receipt struct {
		TaskID             string `json:"task_id"`
		Key                string `json:"key"`
		Title              string `json:"title"`
		State              string `json:"state"`
		WaitingForApproval bool   `json:"waiting_for_approval"`
		Instruction        string `json:"instruction"`
	}
	if err := json.Unmarshal([]byte(out.Output), &receipt); err != nil {
		t.Fatalf("unmarshal create receipt: %v (raw=%s)", err, out.Output)
	}
	if receipt.TaskID == "" || receipt.Key == "" || receipt.Title != "Valid task" || receipt.State == "" {
		t.Fatalf("short create receipt incomplete: %+v", receipt)
	}
	if receipt.WaitingForApproval {
		t.Fatalf("default auto task should not wait for approval: %+v", receipt)
	}
	if !strings.Contains(strings.ToLower(receipt.Instruction), "one sentence") || !strings.Contains(strings.ToLower(receipt.Instruction), "not do the work") {
		t.Fatalf("unexpected instruction: %q", receipt.Instruction)
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(out.Output), &rawMap); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"plan", "attempts", "decisions", "done_when", "evidence_requests"} {
		if _, exists := rawMap[forbidden]; exists {
			t.Fatalf("create output must be short, not full task JSON (found %q): %s", forbidden, out.Output)
		}
	}
	created, err := svc.GetTask(ctx, scopeA, receipt.TaskID)
	if err != nil {
		t.Fatalf("GetTask(%q): %v", receipt.TaskID, err)
	}
	if created.Scope != scopeA || created.Workspace != wsA || created.SourceSessionID != "sess-a" {
		t.Fatalf("created task scope/workspace mismatch: %+v", created)
	}
}

func TestOrchestrationToolSpecAndSchema(t *testing.T) {
	tool := NewOrchestrationTool(nil, nil, nil)
	spec := tool.Spec()
	if spec.Name != "orchestration_task" {
		t.Fatalf("name = %q", spec.Name)
	}
	desc := strings.ToLower(spec.Description)
	for _, want := range []string{"pakai task lana", "question", "quotation", "negation", "ordinary chat", "wording"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q:\n%s", want, spec.Description)
		}
	}
	var schema map[string]any
	if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
		t.Fatalf("invalid input schema JSON: %v", err)
	}
	rawSchema := string(spec.InputSchema)
	for _, want := range []string{"\"accounts\"", "\"account\"", `"done_when"`, `"evidence_kind"`, `"command"`, `"evidence"`, `"review"`, `"owner"`, `"text"`} {
		if !strings.Contains(rawSchema, want) {
			t.Fatalf("input schema missing %s:\n%s", want, rawSchema)
		}
	}
}

func TestOrchestrationToolCreateWaitingForApproval(t *testing.T) {
	ctx := context.Background()
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-ask"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) {
		return scope, ws, nil
	}, nil)

	out, err := tool.Call(ctx, core.ToolCtx{SessionID: "sess-ask", TurnID: "turn-1", CallID: "call-1", OwnerTurn: true, AgentName: "lana"}, json.RawMessage(`{"operation":"create","title":"Needs approval","brief":"Wait for owner","autonomy":"ask_first"}`))
	if err != nil || out.Status != core.ToolStatusSuccess {
		t.Fatalf("create ask_first failed: out=%+v err=%v", out, err)
	}
	var receipt struct {
		TaskID             string `json:"task_id"`
		Key                string `json:"key"`
		Title              string `json:"title"`
		State              string `json:"state"`
		WaitingForApproval bool   `json:"waiting_for_approval"`
		Instruction        string `json:"instruction"`
	}
	if err := json.Unmarshal([]byte(out.Output), &receipt); err != nil {
		t.Fatal(err)
	}
	if !receipt.WaitingForApproval || receipt.State != string(orchestration.TaskNeedsInput) {
		t.Fatalf("ask_first receipt = %+v, want waiting_for_approval=true state=needs_input", receipt)
	}
	if !strings.Contains(strings.ToLower(receipt.Instruction), "one sentence") {
		t.Fatalf("instruction = %q", receipt.Instruction)
	}
}

func TestOrchestrationToolCreateAutoCommandIDIdempotency(t *testing.T) {
	ctx := context.Background()
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-idem"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) {
		return scope, ws, nil
	}, nil)

	input := json.RawMessage(`{"operation":"create","title":"Export CSV","brief":"Export filtered rows"}`)
	tc1 := core.ToolCtx{SessionID: "sess-1", TurnID: "turn-1", CallID: "call-1", OwnerTurn: true, AgentName: "lana"}
	out1, err := tool.Call(ctx, tc1, input)
	if err != nil || out1.Status != core.ToolStatusSuccess {
		t.Fatalf("first create failed: out=%+v err=%v", out1, err)
	}
	var r1, r2, r3 struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(out1.Output), &r1); err != nil {
		t.Fatal(err)
	}

	// Repeat with same session + call ID (command_id omitted) -> same task.
	out2, err := tool.Call(ctx, tc1, input)
	if err != nil || out2.Status != core.ToolStatusSuccess {
		t.Fatalf("second create (same call id) failed: out=%+v err=%v", out2, err)
	}
	if err := json.Unmarshal([]byte(out2.Output), &r2); err != nil {
		t.Fatal(err)
	}
	if r2.TaskID != r1.TaskID {
		t.Fatalf("same call replay created second task: %q vs %q", r1.TaskID, r2.TaskID)
	}

	// Repeat in the same turn with a different call ID -> still one task.
	tc2 := core.ToolCtx{SessionID: "sess-1", TurnID: "turn-1", CallID: "call-2", OwnerTurn: true, AgentName: "lana"}
	out3, err := tool.Call(ctx, tc2, input)
	if err != nil || out3.Status != core.ToolStatusSuccess {
		t.Fatalf("third create (same turn) failed: out=%+v err=%v", out3, err)
	}
	if err := json.Unmarshal([]byte(out3.Output), &r3); err != nil {
		t.Fatal(err)
	}
	if r3.TaskID != r1.TaskID {
		t.Fatalf("same turn repeat created second task: %q vs %q", r1.TaskID, r3.TaskID)
	}

	// Cancel the task so SourceAssociation is no longer active; replaying the
	// exact same (SessionID, CallID) still returns the original task via the
	// generated command_id!
	task, err := svc.GetTask(ctx, scope, r1.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PerformTaskAction(ctx, scope, r1.TaskID, "owner", orchestration.TaskActionRequest{
		Action:           "cancel",
		ExpectedRevision: task.Revision,
		CommandID:        "cancel-1",
	}); err != nil {
		t.Fatal(err)
	}
	out4, err := tool.Call(ctx, tc1, input)
	if err != nil || out4.Status != core.ToolStatusSuccess {
		t.Fatalf("replay after cancel failed: out=%+v err=%v", out4, err)
	}
	var r4 struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(out4.Output), &r4); err != nil {
		t.Fatal(err)
	}
	if r4.TaskID != r1.TaskID {
		t.Fatalf("command_id replay after cancel created second task: %q vs %q", r1.TaskID, r4.TaskID)
	}

	tasks, _, err := svc.ListTasks(ctx, scope, orchestration.ListTasksFilter{IncludeCanceled: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task in scope, got %d", len(tasks))
	}
}

func TestOrchestrationToolCreateDoneWhenWithEvidenceKind(t *testing.T) {
	ctx := context.Background()
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-dw"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) {
		return scope, ws, nil
	}, nil)

	input := json.RawMessage(`{
		"operation": "create",
		"title": "CSV export",
		"brief": "Export CSV with commas",
		"done_when": [
			{"text": "Koma di judul tetap di satu kolom", "check": {"kind": "command", "command": "go test ./export -run TestCSV"}},
			{"text": "Screenshot dialog export dengan filter aktif", "check": {"kind": "evidence", "evidence_kind": "image"}},
			{"text": "Hanya baris terfilter yang diekspor", "check": {"kind": "review"}},
			{"text": "Format tanggal sesuai keinginan owner", "check": {"kind": "owner"}}
		]
	}`)
	out, err := tool.Call(ctx, core.ToolCtx{SessionID: "sess-dw", TurnID: "turn-1", CallID: "call-dw", OwnerTurn: true, AgentName: "lana"}, input)
	if err != nil || out.Status != core.ToolStatusSuccess {
		t.Fatalf("create with done_when failed: out=%+v err=%v", out, err)
	}
	var receipt struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(out.Output), &receipt); err != nil {
		t.Fatal(err)
	}
	task, err := svc.GetTask(ctx, scope, receipt.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(task.DoneWhen) != 4 {
		t.Fatalf("done_when len = %d, want 4: %+v", len(task.DoneWhen), task.DoneWhen)
	}
	if task.DoneWhen[0].Text != "Koma di judul tetap di satu kolom" || task.DoneWhen[0].Check.Kind != "command" || task.DoneWhen[0].Check.Command != "go test ./export -run TestCSV" {
		t.Fatalf("done_when[0] = %+v", task.DoneWhen[0])
	}
	if task.DoneWhen[1].Text != "Screenshot dialog export dengan filter aktif" || task.DoneWhen[1].Check.Kind != "evidence" || task.DoneWhen[1].Check.RequestID == "" {
		t.Fatalf("done_when[1] = %+v", task.DoneWhen[1])
	}
	if len(task.EvidenceRequests) != 1 || task.EvidenceRequests[0].ID != task.DoneWhen[1].Check.RequestID || task.EvidenceRequests[0].Kind != "image" || task.EvidenceRequests[0].Description != "Screenshot dialog export dengan filter aktif" {
		t.Fatalf("evidence_requests = %+v", task.EvidenceRequests)
	}
	if task.DoneWhen[2].Check.Kind != "review" || task.DoneWhen[3].Check.Kind != "owner" {
		t.Fatalf("done_when[2..3] = %+v", task.DoneWhen[2:])
	}
}

// planLead is an executor that can lead and work; the test never starts it.
type planLead struct{ orchestration.Adapter }

func (planLead) ID() string                               { return "lead" }
func (planLead) Name() string                             { return "Lead" }
func (planLead) Available(context.Context) (bool, string) { return true, "" }
func (planLead) Capabilities() orchestration.AdapterCapabilities {
	return orchestration.AdapterCapabilities{
		Roles:                []string{orchestration.RoleCoordinator, orchestration.RoleWorker, orchestration.RoleReviewer},
		StructuredDelegation: true, Start: true, Observe: true,
	}
}

func TestOrchestrationToolCreateLetsTheLeadPlan(t *testing.T) {
	reg := orchestration.NewAdapterRegistry()
	reg.Register(planLead{})
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true, Adapters: reg})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-plan"}
	if _, err := svc.PatchSettings(t.Context(), scope, "owner", orchestration.SettingsPatch{CommandID: "lead", ExpectedRevision: 1, Coordinator: new("lead"), Reviewer: new("lead")}); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c", OwnerTurn: true, AgentName: "lana"},
		json.RawMessage(`{"operation":"create","title":"Dashboard","brief":"Six widgets in parallel branches"}`))
	if err != nil || out.Status != core.ToolStatusSuccess {
		t.Fatalf("create failed: out=%+v err=%v", out, err)
	}
	tasks, _, err := svc.ListTasks(t.Context(), scope, orchestration.ListTasksFilter{})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %d, err %v", len(tasks), err)
	}
	if first := tasks[0].Plan.Nodes[0]; first.Kind != "plan" || !strings.Contains(first.Instructions, "how to split the work") {
		t.Fatalf("first step = %+v, want the lead's planning step", first)
	}
}

// The agent hears that an answer in chat did not allow a step that acts outside
// the project, so it does not promise the owner that the step just runs.
func TestChatApprovalSaysWhatItDoesNotAllow(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, func(context.Context, string, string) ([]OwnerWords, error) {
		return []OwnerWords{{Text: "setuju", At: time.Now().Add(time.Second)}}, nil
	})
	for _, outside := range []bool{true, false} {
		task, err := svc.CreateTask(t.Context(), scope, "lana", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws, Autonomy: orchestration.AutonomyAskFirst, Plan: &orchestration.Plan{Nodes: []orchestration.PlanNode{
			{ID: "w", Title: "Write", Kind: "work", Role: orchestration.RoleWorker},
			{ID: "p", Title: "Publish it", Kind: "work", Role: orchestration.RoleWorker, DependsOn: []string{"w"}, SideEffectRisk: outside},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]string{"operation": "decide", "task_id": task.ID, "response": "approve", "owner_words": "setuju"})
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: task.ID, CallID: "c", OwnerTurn: true, AgentName: "lana"}, raw)
		if err != nil || out.Status != core.ToolStatusSuccess {
			t.Fatalf("%v %+v", err, out)
		}
		var got struct{ ID, Note string }
		if err := json.Unmarshal([]byte(out.Output), &got); err != nil || got.ID != task.ID {
			t.Fatalf("%v: %s", err, out.Output)
		}
		if says := strings.Contains(got.Note, "Publish it") && strings.Contains(got.Note, "on the task card"); says != outside {
			t.Errorf("acts outside %v, note %q", outside, got.Note)
		}
	}
}

func TestOwnerAnswersADecisionInChat(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws, Autonomy: orchestration.AutonomyAskFirst, Plan: &orchestration.Plan{Nodes: []orchestration.PlanNode{{ID: "w", Kind: "work", Role: orchestration.RoleWorker}}}})
	if err != nil {
		t.Fatal(err)
	}
	said := []OwnerWords{{Text: "Oke, setuju. Mulai aja!", At: time.Now().Add(-time.Hour)}}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, func(context.Context, string, string) ([]OwnerWords, error) { return said, nil })
	decide := func(owner bool, words string) core.ToolOutput {
		raw, _ := json.Marshal(map[string]string{"operation": "decide", "task_id": task.ID, "response": "approve", "owner_words": words})
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c" + words, OwnerTurn: owner, AgentName: "lana"}, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	refused := func(name, want string, out core.ToolOutput) {
		if out.Status != core.ToolStatusError || !strings.Contains(out.Output, want) {
			t.Errorf("%s: %+v", name, out)
		}
	}
	refused("before the question", "before this question", decide(true, "setuju"))
	said[0].At = time.Now().Add(time.Second)
	refused("not an owner turn", "only the owner", decide(false, "setuju"))
	refused("no words", "required", decide(true, " ... "))
	refused("made up", "did not say", decide(true, "saya setuju"))
	refused("part of a word", "did not say", decide(true, "tuju"))
	if out := decide(true, "OKE setuju"); out.Status != core.ToolStatusSuccess {
		t.Fatalf("%+v", out)
	}
	got, err := svc.GetTask(t.Context(), scope, task.ID)
	if err != nil || got.Decisions[0].Status != "resolved" || got.Decisions[0].Actor != "owner" || !strings.Contains(got.Decisions[0].Comment, "OKE setuju") {
		t.Fatalf("%v %+v", err, got.Decisions)
	}
	refused("again", "no such pending", decide(true, "setuju"))
	for raw, want := range map[string]core.Risk{
		`{"operation":"status"}`:                          core.RiskRead,
		`{"operation":"settings"}`:                        core.RiskRead,
		`{"operation":"settings","chat_instruction":"x"}`: core.RiskExec,
		`{"operation":"decide"}`:                          core.RiskExec,
		`{"operation":"create"}`:                          core.RiskExec,
		`{`:                                               core.RiskExec,
	} {
		if got := tool.(interface {
			Risk(json.RawMessage) core.Risk
		}).Risk(json.RawMessage(raw)); got != want {
			t.Errorf("%s: %s", raw, got)
		}
	}
}

func TestProposedItemsJoinTheDoneWhenList(t *testing.T) {
	item := func(id, text string) orchestration.DoneWhenItem {
		return orchestration.DoneWhenItem{ID: id, Text: text, Check: orchestration.DoneWhenCheck{Kind: "review"}}
	}
	got := addDoneWhen([]orchestration.DoneWhenItem{item("a", "One"), item("b", "Two")}, []orchestration.DoneWhenItem{item("b", "Two, better"), item("", "Three"), item("", "One")})
	var texts []string
	for _, d := range got {
		texts = append(texts, d.Text)
	}
	if strings.Join(texts, "|") != "One|Two, better|Three" {
		t.Fatal(texts)
	}
}

// What the owner asks for in chat joins the list without a question. Words of
// the agent, a changed item and another turn stay a proposal.
func TestOwnersWordsJoinTheDoneWhenListAtOnce(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	review := orchestration.DoneWhenCheck{Kind: "review"}
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws, DoneWhen: []orchestration.DoneWhenItem{{Text: "Shows the menu", Check: review}}})
	if err != nil {
		t.Fatal(err)
	}
	said := []OwnerWords{{Text: "logonya bisa WhatsApp? terus judulnya pakai nama asli.", At: time.Now()}}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, func(context.Context, string, string) ([]OwnerWords, error) { return said, nil })
	calls := 0
	propose := func(owner bool, items ...orchestration.DoneWhenItem) (int, int) {
		t.Helper()
		calls++
		raw, _ := json.Marshal(map[string]any{"operation": "action", "action": "propose_done_when", "task_id": task.ID, "done_when": items})
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: fmt.Sprint("t", calls), OwnerTurn: owner}, raw)
		if err != nil || out.Status != core.ToolStatusSuccess {
			t.Fatal(err, out.Output)
		}
		got, err := svc.GetTask(t.Context(), scope, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		open := 0
		for _, d := range got.Decisions {
			if d.Status == "pending" && d.Kind == "done_when_change" {
				open++
			}
		}
		return len(got.DoneWhen), open
	}
	asked := orchestration.DoneWhenItem{Text: "Logonya bisa WhatsApp", Check: review}
	if n, open := propose(true, asked, orchestration.DoneWhenItem{Text: "judulnya pakai nama asli", Check: review}); n != 3 || open != 0 {
		t.Fatalf("the owner's words: %d items, %d questions", n, open)
	}
	if n, open := propose(true, orchestration.DoneWhenItem{Text: "Has a dark mode", Check: review}); n != 3 || open != 1 {
		t.Fatalf("the agent's words: %d items, %d questions", n, open)
	}
	if n, open := propose(true, orchestration.DoneWhenItem{ID: task.DoneWhen[0].ID, Text: "nama asli", Check: review}); n != 3 || open != 2 {
		t.Fatalf("a changed item: %d items, %d questions", n, open)
	}
	if n, open := propose(false, orchestration.DoneWhenItem{Text: "nama asli", Check: review}); n != 3 || open != 3 {
		t.Fatalf("not an owner turn: %d items, %d questions", n, open)
	}
}

// The owner changes a plan in chat: a step gets another goal and model, a new
// one goes in before the review and takes over a proof.
func TestOwnerChangesThePlanInChat(t *testing.T) {
	reg := orchestration.NewAdapterRegistry()
	reg.Register(planLead{})
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true, Adapters: reg, EvidenceHome: t.TempDir()})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat-plan"}
	ws := t.TempDir()
	node := func(id, kind, role string, deps ...string) orchestration.PlanNode {
		return orchestration.PlanNode{ID: id, Title: id, Kind: kind, Role: role, Goal: "old", Assignee: "lead", ProfileID: "lead", ChoiceID: "lead", ModelID: "first", DependsOn: deps}
	}
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "App", Workspace: ws,
		EvidenceRequests: []orchestration.EvidenceRequest{{ID: "shot", Kind: "image", Description: "The app", NodeID: "app"}},
		Plan:             &orchestration.Plan{Nodes: []orchestration.PlanNode{node("design", "work", orchestration.RoleWorker), node("app", "work", orchestration.RoleWorker, "design"), node("review", "review", orchestration.RoleReviewer, "app")}}})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	call := func(owner bool, rest string) core.ToolOutput {
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c" + rest, OwnerTurn: owner, AgentName: "lana"}, json.RawMessage(`{"operation":"action","action":"revise_plan","task_id":"`+task.ID+`"`+rest+`}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	steps := `,"steps":[{"id":"design","goal":"new","model":"second"},{"id":"try","title":"Try it","goal":"Open it","profile":"lead","depends_on":["app"],"proof":["shot"]},{"id":"review","depends_on":["try"]}]`
	for name, out := range map[string]core.ToolOutput{
		"not the owner": call(false, steps),
		"only words":    call(true, `,"chat_instruction":"use another tool for the design"`),
		"unknown proof": call(true, `,"steps":[{"id":"app","proof":["nothing"]}]`),
	} {
		if out.Status != core.ToolStatusError {
			t.Errorf("%s: %+v", name, out)
		}
	}
	if out := call(true, steps); out.Status != core.ToolStatusSuccess {
		t.Fatalf("%+v", out)
	}
	got, err := svc.GetTask(t.Context(), scope, task.ID)
	if err != nil || len(got.Plan.Nodes) != 4 {
		t.Fatalf("%v %+v", err, got.Plan.Nodes)
	}
	by := map[string]orchestration.PlanNode{}
	for _, n := range got.Plan.Nodes {
		by[n.ID] = n
	}
	if d := by["design"]; d.Goal != "new" || d.ModelID != "second" || d.Title != "design" {
		t.Errorf("design %+v", d)
	}
	if a := by["app"]; a.Goal != "old" || a.ModelID != "first" {
		t.Errorf("app %+v", a)
	}
	if r := by["review"]; len(r.DependsOn) != 1 || r.DependsOn[0] != "try" || r.ModelID != "first" || r.Kind != "review" {
		t.Errorf("review %+v", r)
	}
	if e := got.EvidenceRequests[0]; e.NodeID != "try" {
		t.Errorf("proof %+v", e)
	}
}

func TestGraphEditsInChat(t *testing.T) {
	reg := orchestration.NewAdapterRegistry()
	reg.Register(planLead{})
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true, Adapters: reg, EvidenceHome: t.TempDir()})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat-graph"}
	ws := t.TempDir()
	node := func(id, kind, role string, deps ...string) orchestration.PlanNode {
		return orchestration.PlanNode{ID: id, Title: id, Kind: kind, Role: role, Goal: "do " + id, Assignee: "lead", ProfileID: "lead", ChoiceID: "lead", DependsOn: deps}
	}
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "App", Workspace: ws,
		Plan: &orchestration.Plan{Nodes: []orchestration.PlanNode{node("design", "work", orchestration.RoleWorker), node("app", "work", orchestration.RoleWorker, "design"), node("review", "review", orchestration.RoleReviewer, "app")}}})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	call := func(owner bool, rest string) orchestration.Task {
		t.Helper()
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c" + rest, OwnerTurn: owner, AgentName: "lana"}, json.RawMessage(`{"operation":"action","task_id":"`+task.ID+`",`+rest+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if owner != (out.Status == core.ToolStatusSuccess) {
			t.Fatalf("%s: %+v", rest, out)
		}
		got, _ := svc.GetTask(t.Context(), scope, task.ID)
		return got
	}
	add := `"action":"edit_plan","edits":[{"op":"add_parallel","node_id":"app","step":{"id":"docs","title":"Docs"}}]`
	call(false, add)
	if got := call(true, add); len(got.Plan.Nodes) != 4 || len(got.PlanHistory) != 1 || got.PlanHistory[0].Actor != "lana" {
		t.Fatalf("%+v", got.PlanHistory)
	}
	// The agent may not delete work, also not when the owner is in the chat.
	got := call(true, `"action":"edit_plan","edits":[{"op":"remove","node_id":"docs"}]`)
	if d := got.Decisions[len(got.Decisions)-1]; len(got.Plan.Nodes) != 4 || d.Kind != "plan_change" || d.Status != "pending" {
		t.Fatalf("%+v", got.Decisions)
	}
	call(false, `"action":"set_strategy","strategy":"single"`)
	if got := call(true, `"action":"set_strategy","strategy":"swarm","workers":2`); got.Strategy != "swarm" || got.Workers != 2 {
		t.Fatalf("strategy %q, workers %d", got.Strategy, got.Workers)
	}
}

// The owner says in a project chat who answers the workers.
func TestQuestionSettingsInChat(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	n := 0
	call := func(owner bool, raw string) core.ToolOutput {
		n++
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c" + strconv.Itoa(n), OwnerTurn: owner, AgentName: "lana"}, json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	act := `{"operation":"action","task_id":"` + task.ID + `","action":"set_questions","questions":`
	set := `{"operation":"settings","chat_instruction":"biar lead yang jawab","questions":`
	for name, c := range map[string]struct {
		owner bool
		raw   string
		ok    bool
	}{
		"task, not the owner":     {false, act + `"lead"}`, false},
		"task, unknown value":     {true, act + `"nobody"}`, false},
		"task, no value":          {true, act + `""}`, false},
		"task":                    {true, act + `"lead"}`, true},
		"settings, not the owner": {false, set + `"lead"}`, false},
		"settings, unknown value": {true, set + `"nobody"}`, false},
		"settings":                {true, set + `"lead"}`, true},
	} {
		if out := call(c.owner, c.raw); (out.Status == core.ToolStatusSuccess) != c.ok {
			t.Errorf("%s: %+v", name, out)
		}
	}
	got, _ := svc.GetTask(t.Context(), scope, task.ID)
	settings, _ := svc.GetSettings(t.Context(), scope)
	if got.Questions != orchestration.QuestionsLead || settings.Questions != orchestration.QuestionsLead {
		t.Fatalf("task %q settings %q", got.Questions, settings.Questions)
	}
}

func TestPriorityInChat(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	for i, c := range []struct {
		owner bool
		value string
		ok    bool
	}{{false, "high", false}, {true, "urgent", false}, {true, "high", true}} {
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: strconv.Itoa(i), OwnerTurn: c.owner, AgentName: "lana"},
			json.RawMessage(`{"operation":"action","action":"set_priority","task_id":"`+task.ID+`","priority":"`+c.value+`"}`))
		if err != nil || (out.Status == core.ToolStatusSuccess) != c.ok {
			t.Errorf("%+v: %v %+v", c, err, out)
		}
	}
	if got, _ := svc.GetTask(t.Context(), scope, task.ID); got.Priority != "high" {
		t.Fatalf("priority %q", got.Priority)
	}
}

func TestPauseAndKeepInChat(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	task, err := svc.CreateTask(t.Context(), scope, "owner", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	for i, action := range []string{"pause", "resume", "keep_workspace"} {
		for _, owner := range []bool{false, true} {
			out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: strconv.FormatBool(owner), CallID: strconv.Itoa(i), OwnerTurn: owner, AgentName: "lana"},
				json.RawMessage(`{"operation":"action","action":"`+action+`","task_id":"`+task.ID+`","keep":true}`))
			if err != nil || (out.Status == core.ToolStatusSuccess) != owner {
				t.Fatalf("%s, owner %v: %v %s", action, owner, err, out.Output)
			}
			got, _ := svc.GetTask(t.Context(), scope, task.ID)
			if owner && (got.Pause != nil) != (action == "pause") || got.KeepWorkspace != (owner && action == "keep_workspace") {
				t.Fatalf("%s, owner %v: pause %+v keep %v", action, owner, got.Pause, got.KeepWorkspace)
			}
		}
	}
}

// A chat holds one open task. A second create says so instead of claiming a new
// task, and makes one when the owner asked for it.
func TestSecondCreateInAChat(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) {
		return orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}, ws, nil
	}, nil)
	create := func(turn, title string, separate bool) (got orchestrationCreateResult) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"operation": "create", "title": title, "brief": title, "separate_task": separate})
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: turn, CallID: turn, OwnerTurn: true, AgentName: "lana"}, raw)
		if err != nil || out.Status != core.ToolStatusSuccess {
			t.Fatalf("%v %+v", err, out)
		}
		if err := json.Unmarshal([]byte(out.Output), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := create("1", "Catalog", false)
	if strings.Contains(first.Instruction, "No new task") {
		t.Fatalf("the first create: %q", first.Instruction)
	}
	if again := create("2", "Checkout", false); again.TaskID != first.TaskID || !strings.Contains(again.Instruction, "No new task was created") || !strings.Contains(again.Instruction, first.Key) {
		t.Fatalf("the second create: %+v", again)
	}
	if other := create("3", "Checkout", true); other.TaskID == first.TaskID || other.Title != "Checkout" || strings.Contains(other.Instruction, "No new task") {
		t.Fatalf("a separate task: %+v", other)
	}
}

// A change of a plan that the owner still has to approve needs no permission of
// its own. Everything else does, also the same change once the work started.
func TestDraftPlanChangesNeedNoPermission(t *testing.T) {
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	task, err := svc.CreateTask(t.Context(), scope, "lana", orchestration.CreateTaskRequest{Title: "Site", Workspace: ws, Autonomy: orchestration.AutonomyAskFirst, Plan: &orchestration.Plan{Nodes: []orchestration.PlanNode{{ID: "w", Title: "Write", Kind: "work", Role: orchestration.RoleWorker}}}})
	if err != nil {
		t.Fatal(err)
	}
	risk := func(operation, action, id string) core.Risk {
		raw, _ := json.Marshal(map[string]string{"operation": operation, "action": action, "task_id": id})
		return tool.Risk(raw)
	}
	for _, action := range []string{"edit_plan", "revise_plan", "propose_done_when"} {
		if got := risk("action", action, task.ID); got != core.RiskRead {
			t.Errorf("%s of a draft has the risk %v", action, got)
		}
		if got := risk("action", action, "task_other"); got != core.RiskExec {
			t.Errorf("%s of an unknown task has the risk %v", action, got)
		}
	}
	if risk("action", "cancel", task.ID) != core.RiskExec || risk("decide", "", task.ID) != core.RiskExec || risk("create", "", "") != core.RiskExec {
		t.Error("an action that is more than a draft needs no permission")
	}
	if _, err := svc.ResolveDecision(t.Context(), scope, task.ID, "owner", orchestration.ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	if risk("action", "edit_plan", task.ID) != core.RiskExec {
		t.Error("a change of approved work needs no permission")
	}
}
