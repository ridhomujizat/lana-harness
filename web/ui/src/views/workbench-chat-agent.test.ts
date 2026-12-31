import { describe, expect, it } from "vitest";
import {
  AGY_AGENT,
  CLAUDE_AGENT,
  CMD_AGENT,
  CODEX_AGENT,
  DSH_AGENT,
  OMP_AGENT,
  agyModelLabel,
  chatAgentInfo,
  codexModelLabel,
  pickerModelLabel,
  sameEffort,
  samePickerModel,
} from "./workbench-chat-agent";
import { chatSupport } from "./workbench-chat-view";

describe("chat agents", () => {
  it("picks the agent info from the chat's agent", () => {
    expect(chatAgentInfo("agy")).toBe(AGY_AGENT);
    expect(chatAgentInfo("antigravity")).toBe(AGY_AGENT);
    expect(chatAgentInfo("codex")).toBe(CODEX_AGENT);
    expect(chatAgentInfo("cmd")).toBe(CMD_AGENT);
    expect(chatAgentInfo("command-code")).toBe(CMD_AGENT);
    expect(chatAgentInfo("omp")).toBe(OMP_AGENT);
    expect(chatAgentInfo("dsh")).toBe(DSH_AGENT);
    expect(chatAgentInfo("claude")).toBe(CLAUDE_AGENT);
    expect(chatAgentInfo(undefined)).toBe(CLAUDE_AGENT);
    expect(DSH_AGENT.allowImages).toBe(false);
    expect(CMD_AGENT.canPickModel).toBe(false);
    expect(OMP_AGENT.canPickModel).toBe(false);
    expect(DSH_AGENT.canPickModel).toBe(false);
  });

  it("offers agy's four Shift+Tab modes and no model picker", () => {
    expect(AGY_AGENT.modes.map((m) => m.id)).toEqual(["default", "acceptEdits", "plan", "auto"]);
    expect(AGY_AGENT.pickModel).toBe(false);
    expect(CLAUDE_AGENT.modes.map((m) => m.id)).toContain("bypassPermissions");
  });

  it("gives Codex its Plan and /permissions modes and its own /model picker", () => {
    expect(CODEX_AGENT.name).toBe("Codex");
    expect(CODEX_AGENT.product).toBe("Codex");
    expect(CODEX_AGENT.command).toBe("codex");
    expect(CODEX_AGENT.modes.map((m) => m.id)).toEqual(["default", "plan", "auto", "readOnly", "bypassPermissions"]);
    expect(CODEX_AGENT.pickModel).toBe(false);
  });

  it("names agy models without the effort suffix", () => {
    expect(agyModelLabel("gemini-4-neon-xhigh")).toBe("Gemini 4 Neon");
    expect(agyModelLabel("gemini-4-hydrogen-high")).toBe("Gemini 4 Hydrogen");
    expect(agyModelLabel("Gemini 4 Neon")).toBe("Gemini 4 Neon");
    expect(agyModelLabel("")).toBe("Model");
  });

  it("keeps Codex display names and formats Codex slugs without dropping hyphens", () => {
    expect(codexModelLabel("GPT-6.2-Sol")).toBe("GPT-6.2-Sol");
    expect(codexModelLabel("GPT-6.1 Terra")).toBe("GPT-6.1 Terra");
    expect(codexModelLabel("gpt-6.2-sol")).toBe("GPT-6.2-Sol");
    expect(codexModelLabel("gpt-6.2-astra")).toBe("GPT-6.2-Astra");
    expect(codexModelLabel("o3")).toBe("o3");
    expect(codexModelLabel("")).toBe("Model");
    expect(pickerModelLabel("codex", "GPT-6.2-Sol")).toBe("GPT-6.2-Sol");
    expect(pickerModelLabel("agy", "gemini-4-neon-xhigh")).toBe("Gemini 4 Neon");
  });

  it("matches Codex picker models across casing and spaces and efforts across extra high/xhigh", () => {
    expect(samePickerModel("codex", "GPT-6.2-Sol", "GPT-6.2-Sol")).toBe(true);
    expect(samePickerModel("codex", "GPT-6.2-Sol", "gpt-6.2-sol")).toBe(true);
    expect(samePickerModel("codex", "GPT-6.1 Terra", "gpt-6.1-terra")).toBe(true);
    expect(samePickerModel("codex", "GPT-6.2-Sol", "GPT-6.2-Astra")).toBe(false);
    expect(samePickerModel("agy", "Gemini 4 Neon", "gemini-4-neon-xhigh")).toBe(true);
    expect(sameEffort("xhigh", "extra high")).toBe(true);
    expect(sameEffort("extra high", "xhigh")).toBe(true);
    expect(sameEffort("high", "HIGH")).toBe(true);
    expect(sameEffort("low", "high")).toBe(false);
  });

  it("opens the chat for Claude Code, Antigravity, Codex, OMP, Command Code and dsh panes", () => {
    expect(chatSupport("claude")).toBe("yes");
    expect(chatSupport("agy")).toBe("yes");
    expect(chatSupport("codex")).toBe("yes");
    expect(chatSupport("omp")).toBe("yes");
    expect(chatSupport("cmd")).toBe("yes");
    expect(chatSupport("command-code")).toBe("yes");
    expect(chatSupport("dsh")).toBe("yes");
    expect(chatSupport("")).toBe("none");
    expect(chatSupport("cursor")).toBe("none");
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
