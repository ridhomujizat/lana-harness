package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// boardAgent is an agent with three models; the test never starts it.
type boardAgent struct{ planLead }

func (boardAgent) ID() string   { return "claude-code" }
func (boardAgent) Name() string { return "Claude Code" }

type boardCatalog struct{ orchestration.CatalogProvider }

func (boardCatalog) LocalDeviceID() string { return "this" }
func (boardCatalog) NativeAgents(context.Context, orchestration.Scope) []orchestration.NativeAgentInfo {
	return nil
}
func (boardCatalog) ModelsForExecutor(context.Context, string, string) []orchestration.ChoiceModelInfo {
	var out []orchestration.ChoiceModelInfo
	for _, id := range []string{"opus", "sonnet", "haiku"} {
		out = append(out, orchestration.ChoiceModelInfo{ID: id, Available: true, Efforts: []string{"low", "medium", "high"}})
	}
	return out
}
func (boardCatalog) AccountsForExecutor(context.Context, string) []orchestration.CatalogAccount {
	return nil
}
func (boardCatalog) OnlineDevices(context.Context) []string { return []string{"this"} }

func TestOwnerSetsTheStagesOfTheBoardInChat(t *testing.T) {
	reg := orchestration.NewAdapterRegistry()
	reg.Register(boardAgent{})
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true, Adapters: reg, Catalog: boardCatalog{}, EvidenceHome: t.TempDir()})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat-board"}
	ws, n := t.TempDir(), 0
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	call := func(owner bool, in string) core.ToolOutput {
		t.Helper()
		n++
		out, err := tool.Call(t.Context(), core.ToolCtx{SessionID: "s", TurnID: "t", CallID: "c" + string(rune('a'+n)), OwnerTurn: owner, AgentName: "lana"}, json.RawMessage(in))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	board := func(out core.ToolOutput) (b orchestration.Board) {
		t.Helper()
		if out.Status != core.ToolStatusSuccess {
			t.Fatalf("%+v", out)
		}
		if err := json.Unmarshal([]byte(out.Output), &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	stages := `"stages":[{"name":"Todo"},{"name":"Design","profile":"Claude Code","model":"opus","effort":"medium","approval":"Setuju?"},{"name":"Coding","profile":"claude-code","model":"sonnet","effort":"high"},{"name":"Review","profile":"claude-code","model":"haiku"}]`
	for name, c := range map[string]struct {
		owner bool
		in    string
		want  string
	}{
		"not the owner": {false, `{"operation":"board","title":"App",` + stages + `}`, "owner turn"},
		"unknown agent": {true, `{"operation":"board","title":"App","stages":[{"name":"Design","profile":"nobody"}]}`, "Use one of: claude-code"},
		"unknown model": {true, `{"operation":"board","title":"App","stages":[{"name":"Design","profile":"claude-code","model":"gpt"}]}`, "models: opus, sonnet, haiku"},
		"wrong effort":  {true, `{"operation":"board","title":"App","stages":[{"name":"Design","profile":"claude-code","model":"opus","effort":"huge"}]}`, "effort"},
		"only a review": {true, `{"operation":"board","title":"App","stages":[{"name":"Review"}]}`, "at least one stage"},
		"no agent":      {true, `{"operation":"board","title":"App","stages":[{"name":"Design","model":"opus"}]}`, "name its agent"},
	} {
		if out := call(c.owner, c.in); out.Status != core.ToolStatusError || !strings.Contains(out.Output, c.want) {
			t.Errorf("%s: %+v", name, out)
		}
	}

	first := board(call(true, `{"operation":"board","title":"App",`+stages+`}`))
	var names []string
	for _, st := range first.Stages {
		names = append(names, st.Name+":"+st.Kind)
	}
	if got := strings.Join(names, " "); got != "Todo:todo Design:custom Coding:in_progress Review:review Need You:need_you Done:done" || !first.IsDefault {
		t.Fatalf("stages %s, default %v", got, first.IsDefault)
	}

	if out := call(true, `{"operation":"create","title":"Page","brief":"One page"}`); out.Status != core.ToolStatusSuccess {
		t.Fatalf("%+v", out)
	}
	tasks, _, err := svc.ListTasks(t.Context(), scope, orchestration.ListTasksFilter{})
	if err != nil || len(tasks) != 1 || tasks[0].BoardID != first.ID {
		t.Fatalf("%v %+v", err, tasks)
	}
	var plan []string
	for _, n := range tasks[0].Plan.Nodes {
		plan = append(plan, strings.Join([]string{n.ID, n.ProfileID, n.ModelID, n.Effort}, "/"))
	}
	if got := strings.Join(plan, " "); got != "design/claude-code/opus/medium coding/claude-code/sonnet/high review/claude-code/haiku/" {
		t.Errorf("plan %s", got)
	}
	if d := tasks[0].Plan.Nodes[0]; len(d.Checks) != 1 || d.Checks[0].Kind != "human_approval" || !strings.Contains(d.Instructions, "Design part") {
		t.Errorf("design %+v", d)
	}

	// A change keeps what it does not name.
	next := board(call(true, `{"operation":"board","board_id":"`+first.ID+`","stages":[{"name":"Design","approval":""},{"name":"Coding","effort":"low"},{"name":"Test","profile":"claude-code"},{"name":"Review"}]}`))
	by := map[string]orchestration.Stage{}
	for _, st := range next.Stages {
		by[st.Name] = st
	}
	choice := func(name, role string) orchestration.StageChoice { return by[name].RolePolicies[role].Choices[0] }
	if c := choice("Design", orchestration.RoleWorker); c.ModelID != "opus" || c.Effort != "medium" || len(by["Design"].Gates) != 0 {
		t.Errorf("design %+v %+v", c, by["Design"].Gates)
	}
	if c := choice("Coding", orchestration.RoleWorker); c.ModelID != "sonnet" || c.Effort != "low" {
		t.Errorf("coding %+v", c)
	}
	if c := choice("Review", orchestration.RoleReviewer); c.ModelID != "haiku" || len(by["Review"].Gates) != 1 {
		t.Errorf("review %+v %+v", c, by["Review"].Gates)
	}
	if next.Name != "App" || len(next.Stages) != 7 {
		t.Errorf("board %+v", next)
	}
	if out := call(false, `{"operation":"board"}`); out.Status != core.ToolStatusSuccess || !strings.Contains(out.Output, first.ID) {
		t.Errorf("list %+v", out)
	}
}

type stepAccountCatalog struct{ boardCatalog }

func (stepAccountCatalog) AccountsForExecutor(context.Context, string) []orchestration.CatalogAccount {
	return []orchestration.CatalogAccount{
		{Executor: "claude-code", Ref: "private-ref", Label: "third", SignedIn: true, Compatible: true, InPool: true},
		{Executor: "claude-code", Ref: "private-paid", Label: "paid", SignedIn: true, Compatible: true, InPool: true, Paid: true},
	}
}

func TestTaskAccountLabels(t *testing.T) {
	reg := orchestration.NewAdapterRegistry()
	reg.Register(boardAgent{})
	svc := orchestration.NewService(orchestration.ServiceOptions{DisableAutoExec: true, Adapters: reg, Catalog: stepAccountCatalog{}, EvidenceHome: t.TempDir()})
	defer svc.Close()
	scope := orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "chat-board"}
	ws := t.TempDir()
	tool := NewOrchestrationTool(svc, func(context.Context, string) (orchestration.Scope, string, error) { return scope, ws, nil }, nil)
	for _, owner := range []bool{true, false} {
		out, err := tool.Call(t.Context(), core.ToolCtx{OwnerTurn: owner, SessionID: "s"}, json.RawMessage("{\"operation\":\"accounts\"}"))
		if err != nil || strings.Contains(out.Output, "private") || strings.Contains(out.Output, "paid") || strings.Contains(out.Output, "third") != owner {
			t.Fatal(err, out.Output)
		}
	}
}
