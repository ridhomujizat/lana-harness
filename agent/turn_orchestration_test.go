package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

func orchestrationTurnTools(t *testing.T, cfg core.AgentConfig, sess core.NewSession, registerTool bool, extraTools ...string) []string {
	t.Helper()
	h := newHarness(t, mock.Script{Responses: []mock.Response{textResponse("ok")}},
		map[string]core.AgentConfig{"assistant": cfg})
	if registerTool {
		if err := h.tools.Register(fakeMCPTool{name: OrchestrationTaskTool}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range extraTools {
		if _, ok := h.tools.Get(name); !ok {
			if err := h.tools.Register(fakeMCPTool{name: name}); err != nil {
				t.Fatal(err)
			}
		}
	}
	sess.Agent = "assistant"
	if sess.Workspace == "" {
		sess.Workspace = h.ws
	}
	created, err := h.store.Create(context.Background(), sess)
	if err != nil {
		t.Fatal(err)
	}
	h.info = created
	recording := &recordingProvider{}
	h.llm.providers["mock"] = recording
	if result := h.run(t, "hi"); result.StopReason != "end_turn" {
		t.Fatalf("result=%+v", result)
	}
	return toolSpecNames(recording.last.Tools)
}

func TestSessionHasOrchestrationScope(t *testing.T) {
	cases := []struct {
		name string
		info core.SessionInfo
		want bool
	}{
		{"project web session", core.SessionInfo{Channel: "web", Project: "proj-1"}, true},
		{"project cli session", core.SessionInfo{Channel: "cli", Project: "proj-1"}, true},
		{"workbench space session", core.SessionInfo{Channel: "workbench", Address: "space_1"}, true},
		{"workbench empty address", core.SessionInfo{Channel: "workbench", Address: "   "}, false},
		{"orchestration project worker", core.SessionInfo{Channel: "orchestration", Address: "project:p1/task-1/node-1"}, true},
		{"orchestration workbench worker", core.SessionInfo{Channel: "orchestration", Address: "workbench:sp1/task-1/node-1"}, true},
		{"orchestration empty project id", core.SessionInfo{Channel: "orchestration", Address: "project:/task-1/node-1"}, false},
		{"orchestration empty workbench id", core.SessionInfo{Channel: "orchestration", Address: "workbench:/task-1/node-1"}, false},
		{"orchestration invalid address", core.SessionInfo{Channel: "orchestration", Address: "other:x/task-1/node-1"}, false},
		{"unbound web chat", core.SessionInfo{Channel: "web", Address: "owner"}, false},
		{"unbound cli chat", core.SessionInfo{Channel: "cli", Address: "default"}, false},
		{"telegram chat", core.SessionInfo{Channel: "telegram", Address: "12345"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionHasOrchestrationScope(tc.info); got != tc.want {
				t.Fatalf("SessionHasOrchestrationScope(%+v) = %v, want %v", tc.info, got, tc.want)
			}
		})
	}
}

func TestAutoOfferedToolsOrchestrationTask(t *testing.T) {
	if got := AutoOfferedTools(AutoOfferState{OrchestrationTask: true}); !slices.Equal(got, []string{OrchestrationTaskTool}) {
		t.Fatalf("AutoOfferedTools = %v, want [%s]", got, OrchestrationTaskTool)
	}
	if got := AutoOfferedTools(AutoOfferState{Root: true}); slices.Contains(got, OrchestrationTaskTool) {
		t.Fatalf("AutoOfferedTools = %v, unexpected %s", got, OrchestrationTaskTool)
	}
}

func TestTurnOffersOrchestrationTask(t *testing.T) {
	customBase := core.AgentConfig{
		Provider: "mock",
		Model:    "m",
		Toolset:  core.ToolsetCustom,
		Tools:    []string{"read_file"},
	}

	t.Run("project session with explicit custom tools", func(t *testing.T) {
		names := orchestrationTurnTools(t, customBase, core.NewSession{Channel: "web", Project: "proj-1"}, true)
		if !slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("offered tools=%v, %s missing", names, OrchestrationTaskTool)
		}
		if !slices.IsSorted(names) {
			t.Fatalf("offered tools=%v, not sorted", names)
		}
	})

	t.Run("workbench space session", func(t *testing.T) {
		names := orchestrationTurnTools(t, customBase, core.NewSession{Channel: "workbench", Address: "space_abc"}, true)
		if !slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("offered tools=%v, %s missing", names, OrchestrationTaskTool)
		}
	})

	t.Run("orchestration worker session project", func(t *testing.T) {
		names := orchestrationTurnTools(t, customBase, core.NewSession{Channel: "orchestration", Address: "project:p1/t1/n1"}, true)
		if !slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("offered tools=%v, %s missing", names, OrchestrationTaskTool)
		}
	})

	t.Run("orchestration worker session workbench", func(t *testing.T) {
		names := orchestrationTurnTools(t, customBase, core.NewSession{Channel: "orchestration", Address: "workbench:s1/t1/n1"}, true)
		if !slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("offered tools=%v, %s missing", names, OrchestrationTaskTool)
		}
	})

	t.Run("not offered in unbound chats", func(t *testing.T) {
		for _, sess := range []core.NewSession{
			{Channel: "web", Address: "owner"},
			{Channel: "cli", Address: "default"},
			{Channel: "telegram", Address: "999"},
			{Channel: "workbench", Address: ""},
			{Channel: "orchestration", Address: "invalid"},
		} {
			names := orchestrationTurnTools(t, customBase, sess, true)
			if slices.Contains(names, OrchestrationTaskTool) {
				t.Fatalf("session %+v offered %s: %v", sess, OrchestrationTaskTool, names)
			}
		}
	})

	t.Run("not offered in unbound chat even when listed in tools", func(t *testing.T) {
		cfg := customBase
		cfg.Tools = []string{"read_file", OrchestrationTaskTool}
		names := orchestrationTurnTools(t, cfg, core.NewSession{Channel: "web", Address: "owner"}, true)
		if slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("unbound chat should not offer %s even if listed: %v", OrchestrationTaskTool, names)
		}
	})

	t.Run("not offered when unregistered", func(t *testing.T) {
		names := orchestrationTurnTools(t, customBase, core.NewSession{Channel: "web", Project: "proj-1"}, false)
		if slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("unregistered %s was offered: %v", OrchestrationTaskTool, names)
		}
	})

	t.Run("disabled_tools removes it", func(t *testing.T) {
		cfg := customBase
		cfg.DisabledTools = []string{OrchestrationTaskTool}
		names := orchestrationTurnTools(t, cfg, core.NewSession{Channel: "web", Project: "proj-1"}, true)
		if slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("disabled %s was offered: %v", OrchestrationTaskTool, names)
		}
	})

	t.Run("listed is not duplicated", func(t *testing.T) {
		cfg := customBase
		cfg.Tools = []string{"read_file", OrchestrationTaskTool}
		names := orchestrationTurnTools(t, cfg, core.NewSession{Channel: "web", Project: "proj-1"}, true)
		count := 0
		for _, name := range names {
			if name == OrchestrationTaskTool {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("offered tools=%v, %s offered %d times, want 1", names, OrchestrationTaskTool, count)
		}
	})

	t.Run("stays in base list when deferral is active", func(t *testing.T) {
		on := true
		cfg := core.AgentConfig{
			Provider:   "mock",
			Model:      "m",
			DeferTools: &on,
			Tools:      []string{"read_file", "calendar"},
		}
		names := orchestrationTurnTools(t, cfg, core.NewSession{Channel: "web", Project: "proj-1"}, true, "tool_search", "calendar")
		if !slices.Contains(names, OrchestrationTaskTool) {
			t.Fatalf("base tools=%v, %s should not be deferred behind tool_search", names, OrchestrationTaskTool)
		}
		if !slices.Contains(names, "tool_search") {
			t.Fatalf("base tools=%v, expected deferral active with tool_search", names)
		}
		if slices.Contains(names, "calendar") {
			t.Fatalf("base tools=%v, expected calendar to be deferred", names)
		}
	})
}

func TestPlanDeferralKeepsOrchestrationTaskInBase(t *testing.T) {
	on := true
	offered := sortedNames(append(append([]string(nil), core.StandardTools...), OrchestrationTaskTool, "mcp_manage")...)
	base, deferrable := planDeferral(offered, &on, alwaysDeferrable, true)
	if !containsString(base, OrchestrationTaskTool) {
		t.Fatalf("base=%v, want %s in base list", base, OrchestrationTaskTool)
	}
	if containsString(deferrable, OrchestrationTaskTool) {
		t.Fatalf("deferrable=%v, %s must not be deferred", deferrable, OrchestrationTaskTool)
	}
}

// versionedTool is a task tool whose description changes with an update.
type versionedTool struct {
	fakeMCPTool
	description *string
}

func (v versionedTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: v.name, Description: *v.description, InputSchema: json.RawMessage(`{"type":"object"}`)}
}

// Claude Code replays the tool version a conversation loaded first, so a
// resumed chat gets a changed task tool once with the owner's message.
func TestResumedChatLearnsChangedTaskTool(t *testing.T) {
	h, rt := claudeHarness(t, mock.Script{}, map[string]core.AgentConfig{"assistant": {Model: "claude-code/opus"}}, helloScript)
	description := "First version."
	if err := h.tools.Register(versionedTool{fakeMCPTool{name: OrchestrationTaskTool}, &description}); err != nil {
		t.Fatal(err)
	}
	h.reg.SetToolHost(&fakeToolHost{})
	info, err := h.store.Create(context.Background(), core.NewSession{Agent: "assistant", Channel: "web", Project: "proj-1", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.info = info
	h.run(t, "one")
	h.run(t, "two")
	description = "Second version, with boards."
	h.run(t, "three")
	h.run(t, "four")
	turns := rt.recorded()
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(turns))
	}
	for i, turn := range turns {
		var text strings.Builder
		for _, block := range turn.Input {
			text.WriteString(block.Text)
		}
		if got := strings.Contains(text.String(), "<tool-update>"); got != (i == 2) {
			t.Errorf("turn %d: tool update = %v", i+1, got)
		}
		if i == 2 && !strings.Contains(text.String(), description) {
			t.Errorf("turn 3 has no new description: %s", text.String())
		}
	}
}
