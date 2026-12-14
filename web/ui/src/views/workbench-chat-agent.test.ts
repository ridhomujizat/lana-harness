import { describe, expect, it } from "vitest";
import { AGY_AGENT, CLAUDE_AGENT, CODEX_AGENT, agyModelLabel, chatAgentInfo } from "./workbench-chat-agent";
import { chatSupport } from "./workbench-chat-view";

describe("chat agents", () => {
  it("picks the agent info from the chat's agent", () => {
    expect(chatAgentInfo("agy")).toBe(AGY_AGENT);
    expect(chatAgentInfo("codex")).toBe(CODEX_AGENT);
    expect(chatAgentInfo("claude")).toBe(CLAUDE_AGENT);
    expect(chatAgentInfo(undefined)).toBe(CLAUDE_AGENT);
  });

  it("offers agy's four Shift+Tab modes and no model picker", () => {
    expect(AGY_AGENT.modes.map((m) => m.id)).toEqual(["default", "acceptEdits", "plan", "auto"]);
    expect(AGY_AGENT.pickModel).toBe(false);
    expect(CLAUDE_AGENT.modes.map((m) => m.id)).toContain("bypassPermissions");
  });

  it("gives Codex no modes and its own /model picker", () => {
    expect(CODEX_AGENT.name).toBe("Codex");
    expect(CODEX_AGENT.product).toBe("Codex");
    expect(CODEX_AGENT.command).toBe("codex");
    expect(CODEX_AGENT.modes).toEqual([]);
    expect(CODEX_AGENT.pickModel).toBe(false);
  });

  it("names agy models without the effort suffix", () => {
    expect(agyModelLabel("gemini-4-neon-xhigh")).toBe("Gemini 4 Neon");
    expect(agyModelLabel("gemini-4-hydrogen-high")).toBe("Gemini 4 Hydrogen");
    expect(agyModelLabel("Gemini 4 Neon")).toBe("Gemini 4 Neon");
    expect(agyModelLabel("")).toBe("Model");
  });

  it("opens the chat for Claude Code, Antigravity and Codex panes", () => {
    expect(chatSupport("claude")).toBe("yes");
    expect(chatSupport("agy")).toBe("yes");
    expect(chatSupport("codex")).toBe("yes");
    expect(chatSupport("omp")).toBe("no");
  });
});

describe("normalizeChatUpdate", () => {
  it("turns a dialog's null lists into arrays", async () => {
    const { normalizeChatUpdate } = await import("../api/workbench-chat");
    const update = normalizeChatUpdate({
      available: true,
      live: { state: "blocked", status: "", mode: "", input_empty: true, dialog: { kind: "permission", title: "Run?", lines: null, options: null } },
    } as unknown as Parameters<typeof normalizeChatUpdate>[0]);
    expect(update.live?.dialog?.lines).toEqual([]);
    expect(update.live?.dialog?.options).toEqual([]);
  });
});
