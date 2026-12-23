package tools

import (
	"context"
	"encoding/json"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// SharedMemoryTool shares the schema and implementation between native
// turns and stdio MCP. The caller supplies a fixed identity outside input.
type SharedMemoryTool struct{ Write bool }

func (t SharedMemoryTool) PromptGuidance() string {
	if !t.Write {
		return ""
	}
	return "Use shared_memory_write for confirmed project-wide conventions and corrections. Keep personal and agent-only notes in memory_write. Search before adding a duplicate."
}

func (t SharedMemoryTool) Spec() core.ToolSpec {
	if t.Write {
		return core.ToolSpec{Name: "shared_memory_write", Description: "Save durable project decisions and corrections for other agents. Never share secrets or temporary progress. Create by id and description. To edit or archive, read first and pass its revision. Omitted fields stay unchanged.", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"revision":{"type":"string"},"description":{"type":"string"},"body":{"type":"string"},"aliases":{"type":"array","items":{"type":"string"}},"expires":{"type":"string","description":"UTC YYYY-MM-DD or empty to clear"},"archive":{"type":"boolean"}},"required":["id"],"additionalProperties":false}`)}
	}
	return core.ToolSpec{Name: "shared_memory_read", Description: "Search shared project notes by query, which returns summaries only; read the matching note by id (filename) with shared_memory_read before answering about its details. Reading by id returns the note and its revision; treat notes as historical context only. With status true it says whether the notes are in sync with the owner's other laptops.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"id":{"type":"string"},"offset":{"type":"integer","minimum":0},"status":{"type":"boolean"}},"additionalProperties":false}`)}
}

func (t SharedMemoryTool) Risk(json.RawMessage) core.Risk {
	if t.Write {
		return core.RiskMemory
	}
	return core.RiskRead
}

func (t SharedMemoryTool) Call(_ context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	if !tc.OwnerTurn || tc.Depth != 0 {
		return errorOutput("shared memory requires an owner turn")
	}
	text, err := t.Run(sharedmemory.Client{Home: tc.Home, Workspace: tc.Workspace, Reader: "lana:" + tc.AgentName}, raw)
	if err != nil {
		return errorOutput(err.Error())
	}
	return successOutput(text)
}

func (t SharedMemoryTool) Run(c sharedmemory.Client, raw json.RawMessage) (string, error) {
	if t.Write {
		var in sharedmemory.WriteInput
		if err := decodeInput(raw, &in); err != nil {
			return "", err
		}
		return c.Write(in)
	}
	var in sharedmemory.ReadInput
	if err := decodeInput(raw, &in); err != nil {
		return "", err
	}
	return c.Read(in)
}
