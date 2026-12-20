import { describe, expect, it } from "vitest";
import { normalizeToolName, workbenchToolMeta } from "./tool-cards";

describe("workbenchToolMeta (Claude Code, Codex, AGY)", () => {
  it("strips mcp__<server>__ prefix for MCP-bridged tools", () => {
    expect(normalizeToolName("mcp__lana__knowledge_search")).toBe("knowledge_search");
    expect(normalizeToolName("mcp__hub__session_search")).toBe("session_search");
    expect(normalizeToolName("workflow")).toBe("workflow");
  });

  it("prefers explicit result.meta when provided", () => {
    const res = workbenchToolMeta("mcp__lana__knowledge_search", {
      text: "raw fallback",
      meta: { kind: "knowledge_search", query: "tokens", results: [] },
    });
    expect(res).toEqual({
      name: "knowledge_search",
      meta: { kind: "knowledge_search", query: "tokens", results: [] },
    });
  });

  it("parses workflow list and run JSON payloads from result.text", () => {
    const list = workbenchToolMeta("workflow", {
      text: JSON.stringify({
        workflows: [{ id: "wf-1", name: "Daily", status: "active", active: true }],
      }),
    });
    expect(list?.name).toBe("workflow");
    expect(list?.meta.kind).toBe("workflow_list");

    const run = workbenchToolMeta("mcp__lana__workflow", {
      text: JSON.stringify({
        id: "run-7",
        number: 7,
        status: "succeeded",
        trigger: "agent",
        duration_ms: 1200,
      }),
    });
    expect(run?.meta.kind).toBe("workflow_run");
    expect(run?.meta.run_id).toBe("run-7");
  });

  it("falls back to null for errors, unknown tools, or non-JSON text", () => {
    expect(workbenchToolMeta("bash", { text: '{"kind":"workflow_run"}' })).toBeNull();
    expect(workbenchToolMeta("workflow", { text: "plain text output" })).toBeNull();
    expect(
      workbenchToolMeta("knowledge_search", {
        text: '{"kind":"knowledge_search"}',
        is_error: true,
      })
    ).toBeNull();
  });
});
