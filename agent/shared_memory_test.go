package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/providers/mock"
	"github.com/ridhomujizat/lana-harness/tools"
)

func TestSharedMemoryTurn(t *testing.T) {
	h := newKnowledgeHarness(t, nil, nil)
	dir := t.TempDir()
	config, err := json.Marshal([]sharedmemory.Project{{Directory: dir, Workspaces: []string{h.ws}, Readers: []string{"lana:assistant"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.home, "shared-memory.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mermaid.md"), []byte("---\ndescription: Use Pele\n---\nprivate body"), 0600); err != nil {
		t.Fatal(err)
	}
	h.run(t, "mermaid")
	if strings.Contains(userText(h.lastUserMessage(t)), "Pele") {
		t.Fatal("unexpected context in library session")
	}
	h.info, err = h.store.Create(t.Context(), core.NewSession{Agent: "assistant", Channel: "web", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	h.run(t, "mermaid")
	msg := userText(h.lastUserMessage(t))
	if !strings.Contains(msg, "Use Pele") || strings.Contains(msg, "private body") || strings.Contains(h.systemPrompts(t)[0], "Pele") {
		t.Fatal("unexpected shared context", msg)
	}
	h.run(t, "mermaid")
	if strings.Contains(userText(h.lastUserMessage(t)), "Pele") {
		t.Fatal("repeated context")
	}
}

func TestLanaSharedMemoryTool(t *testing.T) {
	script := mock.Script{Responses: []mock.Response{
		toolResponse("c1", "shared_memory_write", `{"id":"colors","description":"Use sage green"}`),
		textResponse("saved"),
	}}
	h := newHarness(t, script, nil)
	for _, tool := range []tools.SharedMemoryTool{{}, {Write: true}} {
		if err := h.tools.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	h.hooks.ToolsPreExecute.SetDefault(func(context.Context, core.ToolsPreExecuteInput) (core.ToolDecision, error) {
		return core.ToolDecision{Allowed: true}, nil
	})
	if err := sharedmemory.Bind(h.home, h.ws, sharedmemory.Project{ID: "demo", Readers: []string{"lana:assistant", "codex"}, Writers: []string{"lana:assistant"}}); err != nil {
		t.Fatal(err)
	}
	var err error
	h.info, err = h.store.Create(t.Context(), core.NewSession{Agent: "assistant", Channel: "cli", Workspace: h.ws})
	if err != nil {
		t.Fatal(err)
	}
	if result := h.run(t, "save the color"); result.Err != nil {
		t.Fatal(result.Err)
	}
	if text, err := sharedmemory.Recall(h.home, h.ws, "codex", "colors"); err != nil || !strings.Contains(text, "sage green") {
		t.Fatal(text, err)
	}
}
