package lana

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/agent"
	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func TestRuntimeOrchestrationNativeRunnerAndToolScope(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t, "http://127.0.0.1:1", nil)

	// 1. Item 3: Unknown named native agent MUST fail closed (never silently fall back to default agent).
	if _, err := rt.runNativeOrchestrationAttempt(ctx, orchestration.ExecutionRequest{
		TaskID:    "t1",
		NodeID:    "n1",
		AttemptID: "a1",
		Scope:     orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-1"},
		AgentName: "nonexistent-agent",
		Goal:      "Do work",
	}); err == nil || !strings.Contains(err.Error(), "unknown native Lana agent") {
		t.Fatalf("unknown native agent expected fail-closed error, got %v", err)
	}

	// 2. Item 3: Empty workspace fails closed (never defaults to "."), and incompatible model override
	// fails closed via SetModel without mutating global agent config.
	if _, err := rt.runNativeOrchestrationAttempt(ctx, orchestration.ExecutionRequest{
		TaskID:    "t1",
		NodeID:    "n1",
		AttemptID: "a2-nows",
		Scope:     orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-1"},
		AgentName: "assistant",
		Goal:      "Do work",
	}); err == nil {
		t.Fatal("empty workspace expected fail-closed error")
	}

	beforeModel := rt.AgentModel("assistant")
	if _, err := rt.runNativeOrchestrationAttempt(ctx, orchestration.ExecutionRequest{
		TaskID:     "t1",
		NodeID:     "n1",
		AttemptID:  "a2",
		Scope:      orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: "proj-1"},
		AgentName:  "assistant",
		Workspace:  t.TempDir(),
		ProviderID: "nonexistent-provider",
		ModelID:    "nonexistent-model",
		Goal:       "Do work",
	}); err == nil || !strings.Contains(err.Error(), "apply model override") {
		t.Fatalf("invalid model override expected fail-closed error, got %v", err)
	}
	if afterModel := rt.AgentModel("assistant"); afterModel != beforeModel {
		t.Fatalf("global agent model mutated from %q to %q", beforeModel, afterModel)
	}

	// 3. Item 2: resolveToolSessionScope derives scope strictly from session metadata and rejects unbound sessions.
	ws := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	projSess, err := rt.store.Create(ctx, core.NewSession{Agent: "assistant", Channel: "web", Project: "proj-42", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	sc, gotWS, err := rt.resolveToolSessionScope(ctx, projSess.ID)
	if err != nil || sc.Kind != orchestration.ScopeProject || sc.ProjectID != "proj-42" || gotWS != ws {
		t.Fatalf("project session scope = (%+v, %q, %v)", sc, gotWS, err)
	}

	wbSess, err := rt.store.Create(ctx, core.NewSession{Agent: "assistant", Channel: "workbench", Address: "space_xyz", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	sc, gotWS, err = rt.resolveToolSessionScope(ctx, wbSess.ID)
	if err != nil || sc.Kind != orchestration.ScopeWorkbench || sc.SpaceID != "space_xyz" || gotWS != ws {
		t.Fatalf("workbench session scope = (%+v, %q, %v)", sc, gotWS, err)
	}

	unboundSess, err := rt.store.Create(ctx, core.NewSession{Agent: "assistant", Channel: "cli", Address: "default", Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rt.resolveToolSessionScope(ctx, unboundSess.ID); err == nil {
		t.Fatal("unbound CLI session should be rejected by resolveToolSessionScope")
	}

	// 4. Only the owner's own words of the turn count, not Lana's notes.
	add := func(kind string, payload any) {
		t.Helper()
		if _, err := rt.store.Append(ctx, projSess.ID, []core.EventDraft{{Kind: kind, TurnID: "turn-1", Payload: payload}}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(s string) core.ContentBlock { return core.ContentBlock{Kind: core.BlockText, Text: s} }
	add(core.KindUserMessage, core.UserMessage{V: 1, ContextBlocks: 1, Content: []core.ContentBlock{text("injected"), text("yes, start")}})
	add(core.KindUserMessage, core.UserMessage{V: 1, Runtime: true, Content: []core.ContentBlock{text("a note of Lana")}})
	add(core.KindQuestionAsked, core.QuestionAsked{V: 1, RequestID: "q", Block: &core.QuestionBlock{Kind: "confirm", Actions: []core.BlockAction{{ID: "a", Label: "Use style two"}}}})
	add(core.KindQuestionAnswered, core.QuestionAnswered{V: 1, RequestID: "q", Outcome: core.QuestionStatusAnswered, ActionID: "a"})
	said, err := rt.ownerWords(ctx, projSess.ID, "turn-1")
	if err != nil || len(said) != 2 || said[0].Text != "yes, start" || said[1].Text != "Use style two" || said[0].At.IsZero() {
		t.Fatalf("%v %+v", err, said)
	}
}

// Round 3 Point 2 (runtime level): reconcileNativeOrchestrationAttempt inspects
// the durable session store when a freshly started Runtime has empty adapter maps,
// recovering finished turns and reporting unfinished mid-SIGTERM turns as gone.
func TestRuntimeOrchestrationColdRestartNativeReconcile(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t, "http://127.0.0.1:1", nil)
	ws := t.TempDir()

	// 1. Finished native turn in store -> reconciles as completed with assistant text!
	doneSess, err := rt.store.Create(ctx, core.NewSession{
		Agent:     "assistant",
		Channel:   "orchestration",
		Address:   "project:p1/task-1/work/dk:finished:1",
		Workspace: ws,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.store.Append(ctx, doneSess.ID, []core.EventDraft{
		{Kind: core.KindTurnStart, TurnID: "turn-1", Payload: core.TurnStart{V: 1, TurnID: "turn-1"}},
		{Kind: core.KindAssistantMessage, TurnID: "turn-1", Payload: core.AssistantMessage{
			V: 1, Content: []core.ContentBlock{{Kind: core.BlockText, Text: "Finished cleanly.\nVERDICT: ACCEPTED"}},
		}},
		{Kind: core.KindTurnEnd, TurnID: "turn-1", Payload: core.TurnEnd{V: 1, TurnID: "turn-1", Reason: "stop"}},
	}); err != nil {
		t.Fatal(err)
	}

	stDone, found, err := rt.reconcileNativeOrchestrationAttempt(ctx, "dk:finished:1", "lana-att-1")
	if err != nil || !found || stDone.State != "completed" || !strings.Contains(stDone.Summary, "VERDICT: ACCEPTED") {
		t.Fatalf("finished native session reconcile = (%+v, %v, %v)", stDone, found, err)
	}

	// 2. Unfinished turn (daemon SIGTERM'd before turn/end) -> reported as gone (found=false)!
	midSess, err := rt.store.Create(ctx, core.NewSession{
		Agent:     "assistant",
		Channel:   "orchestration",
		Address:   "project:p1/task-2/work/dk:midterm:1",
		Workspace: ws,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.store.Append(ctx, midSess.ID, []core.EventDraft{
		{Kind: core.KindTurnStart, TurnID: "turn-2", Payload: core.TurnStart{V: 1, TurnID: "turn-2"}},
	}); err != nil {
		t.Fatal(err)
	}
	stMid, foundMid, err := rt.reconcileNativeOrchestrationAttempt(ctx, "dk:midterm:1", "lana-att-2")
	if err != nil || foundMid || stMid.State != "gone" {
		t.Fatalf("interrupted mid-turn native session expected (gone, false, nil), got (%+v, %v, %v)", stMid, foundMid, err)
	}
}

func TestRuntimeOrchestrationToolCatalogAndScopeParity(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t, "http://127.0.0.1:1", nil)

	// Dashboard catalog lists orchestration_task as auto-offered in the chat group.
	groups, err := rt.ToolCatalog("assistant")
	if err != nil {
		t.Fatalf("ToolCatalog: %v", err)
	}
	var entry *ToolEntry
	for i := range groups {
		if groups[i].ID != "chat" {
			continue
		}
		for j := range groups[i].Tools {
			if groups[i].Tools[j].Name == agent.OrchestrationTaskTool {
				entry = &groups[i].Tools[j]
				break
			}
		}
	}
	if entry == nil {
		t.Fatalf("orchestration_task missing from chat catalog group: %+v", groups)
	}
	if !entry.Enabled || entry.Source != "auto" {
		t.Fatalf("orchestration_task catalog entry = %+v, want enabled=true source=auto", *entry)
	}

	// Custom toolset agent also gets it auto-offered; disabled_tools turns it off.
	rt.cfgMu.Lock()
	rt.result.Config.Agents["custom_only"] = core.AgentConfig{
		Provider: "mock",
		Model:    "m",
		Toolset:  core.ToolsetCustom,
		Tools:    []string{"read_file"},
	}
	rt.result.Config.Agents["no_orch"] = core.AgentConfig{
		Provider:      "mock",
		Model:         "m",
		Toolset:       core.ToolsetCustom,
		Tools:         []string{"read_file"},
		DisabledTools: []string{agent.OrchestrationTaskTool},
	}
	rt.cfgMu.Unlock()

	findOrch := func(agentName string) ToolEntry {
		t.Helper()
		gs, err := rt.ToolCatalog(agentName)
		if err != nil {
			t.Fatalf("ToolCatalog(%s): %v", agentName, err)
		}
		for _, g := range gs {
			if g.ID == "chat" {
				for _, e := range g.Tools {
					if e.Name == agent.OrchestrationTaskTool {
						return e
					}
				}
			}
		}
		t.Fatalf("orchestration_task missing for %s", agentName)
		return ToolEntry{}
	}
	if e := findOrch("custom_only"); !e.Enabled || e.Source != "auto" {
		t.Fatalf("custom_only orchestration_task = %+v, want enabled=true source=auto", e)
	}
	if e := findOrch("no_orch"); e.Enabled || e.Source != "auto" {
		t.Fatalf("no_orch orchestration_task = %+v, want enabled=false source=auto", e)
	}

	// SessionHasOrchestrationScope matches resolveToolSessionScope across all session shapes.
	ws := t.TempDir()
	sessions := []core.NewSession{
		{Agent: "assistant", Channel: "web", Project: "proj-1", Workspace: ws},
		{Agent: "assistant", Channel: "workbench", Address: "space_1", Workspace: ws},
		{Agent: "assistant", Channel: "workbench", Address: "", Workspace: ws},
		{Agent: "assistant", Channel: "orchestration", Address: "project:p1/t1/n1", Workspace: ws},
		{Agent: "assistant", Channel: "orchestration", Address: "workbench:s1/t1/n1", Workspace: ws},
		{Agent: "assistant", Channel: "orchestration", Address: "invalid", Workspace: ws},
		{Agent: "assistant", Channel: "cli", Address: "default", Workspace: ws},
		{Agent: "assistant", Channel: "web", Address: "owner", Workspace: ws},
	}
	for _, spec := range sessions {
		info, err := rt.store.Create(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		_, _, resolveErr := rt.resolveToolSessionScope(ctx, info.ID)
		gotEligible := agent.SessionHasOrchestrationScope(info)
		wantEligible := resolveErr == nil
		if gotEligible != wantEligible {
			t.Fatalf("session %+v: SessionHasOrchestrationScope=%v, resolveToolSessionScope err=%v", spec, gotEligible, resolveErr)
		}
	}
}

// A notice counts as heard with and without the mark that Lana saves today.
// Other messages about the task do not.
func TestHeardTaskNotices(t *testing.T) {
	ctx := t.Context()
	rt := newTestRuntime(t, "http://127.0.0.1:1", nil)
	chat, err := rt.store.Create(ctx, core.NewSession{Agent: "assistant", Channel: "library", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	notice := func(id string) string {
		return "<task-notification>\nLana task: P-1 \"Site\"\ntask_id: " + id + "\nstate: done\n</task-notification>\nThis note is from Lana."
	}
	for _, m := range []core.UserMessage{
		{Content: []core.ContentBlock{{Kind: core.BlockText, Text: "<context>today</context>"}, {Kind: core.BlockText, Text: notice("task_1")}}},
		{Content: []core.ContentBlock{{Kind: core.BlockText, Text: notice("task_1") + " marked"}}, Job: &core.JobNotice{ID: "task_1"}},
		{Content: []core.ContentBlock{{Kind: core.BlockText, Text: notice("task_11")}}},
		{Content: []core.ContentBlock{{Kind: core.BlockText, Text: notice("task_1")}}, Job: &core.JobNotice{ID: "task_2"}},
		{Content: []core.ContentBlock{{Kind: core.BlockText, Text: "what is\ntask_id: task_1\nstate: done\n"}}},
	} {
		m.V = 1
		if _, err := rt.store.Append(ctx, chat.ID, []core.EventDraft{{Kind: core.KindUserMessage, TurnID: "t", Payload: m}}); err != nil {
			t.Fatal(err)
		}
	}
	got, ok := rt.heardTaskNotices(ctx, chat.ID, "task_1")
	if want := []string{notice("task_1"), notice("task_1") + " marked"}; !ok || !slices.Equal(got, want) {
		t.Fatalf("heard %q", got)
	}
}
