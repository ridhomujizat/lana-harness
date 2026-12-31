package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

type workbenchTestTool struct{ name string }

func (t workbenchTestTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: t.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (t workbenchTestTool) Risk(json.RawMessage) core.Risk { return core.RiskRead }
func (t workbenchTestTool) Call(context.Context, core.ToolCtx, json.RawMessage) (core.ToolOutput, error) {
	return core.ToolOutput{Status: core.ToolStatusSuccess}, nil
}

func workbenchTestConfig(enabled bool) map[string]core.AgentConfig {
	wb := &core.WorkbenchConfig{
		Enabled: enabled, MaxAgents: 3, Answers: core.WorkbenchAnswersLight,
		Folders: []string{}, Agents: []core.WorkbenchAgentConfig{{ID: core.WorkbenchAgentClaudeCode, Permission: "ask"}},
	}
	return map[string]core.AgentConfig{
		"assistant": {Provider: "mock", Model: "m", Workbench: wb},
	}
}

func offeredForSession(t *testing.T, h *harness, info core.SessionInfo) []string {
	t.Helper()
	rn := &Runner{reg: h.reg, sessionID: info.ID}
	resolved, err := rn.resolve(context.Background())
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	offered, _, _ := rn.offeredTools(context.Background(), resolved)
	return offered
}

// TestToolOfferedOnlyWhenOn covers AC-WBA-003 and REQ-WBA-010: workbench_agent
// is offered only when the agent's Workbench tab is on, in a root chat with the
// owner, and not in a scheduled run, subagent or task worker.
func TestToolOfferedOnlyWhenOn(t *testing.T) {
	on := newHarness(t, mock.Script{}, workbenchTestConfig(true))
	if err := on.tools.Register(workbenchTestTool{name: core.WorkbenchAgentTool}); err != nil {
		t.Fatal(err)
	}
	webInfo, err := on.store.Create(context.Background(), core.NewSession{Agent: "assistant", Channel: "web", Workspace: on.ws})
	if err != nil {
		t.Fatal(err)
	}
	if got := offeredForSession(t, on, webInfo); !slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("on web chat offered %v, want %s", got, core.WorkbenchAgentTool)
	}

	off := newHarness(t, mock.Script{}, workbenchTestConfig(false))
	if err := off.tools.Register(workbenchTestTool{name: core.WorkbenchAgentTool}); err != nil {
		t.Fatal(err)
	}
	offInfo, err := off.store.Create(context.Background(), core.NewSession{Agent: "assistant", Channel: "web", Workspace: off.ws})
	if err != nil {
		t.Fatal(err)
	}
	if got := offeredForSession(t, off, offInfo); slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("off agent offered %v, want no %s", got, core.WorkbenchAgentTool)
	}

	// A subagent, a task worker channel and a scheduled run never get it.
	child, err := on.store.Create(context.Background(), core.NewSession{
		Agent: "assistant", Channel: "web", Workspace: on.ws, ParentSessionID: webInfo.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := offeredForSession(t, on, child); slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("child session offered %v", got)
	}
	worker, err := on.store.Create(context.Background(), core.NewSession{
		Agent: "assistant", Channel: "orchestration", Workspace: on.ws,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := offeredForSession(t, on, worker); slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("worker session offered %v", got)
	}
	release := on.reg.MarkScheduled(webInfo.ID)
	if got := offeredForSession(t, on, webInfo); slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("scheduled run offered %v", got)
	}
	release()
	if got := offeredForSession(t, on, webInfo); !slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("after scheduled mark ended offered %v", got)
	}

	// disabled_tools removes it even when the tab is on.
	on.reg.ApplyConfig(core.Config{
		Providers: map[string]core.ProviderConfig{"mock": {Kind: "openai_compat"}},
		Agents: map[string]core.AgentConfig{
			"assistant": {Provider: "mock", Model: "m", Workbench: workbenchTestConfig(true)["assistant"].Workbench, DisabledTools: []string{core.WorkbenchAgentTool}},
		},
	})
	if got := offeredForSession(t, on, webInfo); slices.Contains(got, core.WorkbenchAgentTool) {
		t.Fatalf("disabled tool offered %v", got)
	}
}
