import { createContext, useContext } from "react";
import type { ChatMode } from "../api/workbench-chat";

/* The chat view serves three agents: Claude Code (spec 71), the Antigravity
   CLI (agy) and Codex (spec 88). Everything the view says or offers that
   depends on the agent comes from here. */

export type ChatAgentId = "claude" | "agy" | "codex";

export interface ChatModeInfo {
  id: ChatMode;
  label: string;
  short: string;
  desc: string;
  tone: string;
}

export interface ChatAgentInfo {
  id: ChatAgentId;
  /* "Claude wants to use…", "Ask Antigravity anything…". */
  name: string;
  /* The product, for "New … conversation" and "from the … transcript". */
  product: string;
  /* The command typed in the pane, for "typed into the same … terminal". */
  command: string;
  /* The Shift+Tab modes the agent offers; empty hides the mode control. */
  modes: ChatModeInfo[];
  /* Whether the composer offers Claude's model list; agy's and Codex's come
     from their /model picker instead. */
  pickModel: boolean;
}

const CLAUDE_MODES: ChatModeInfo[] = [
  { id: "default", label: "⏸ Manual", short: "⏸ manual", desc: "Ask before edits and commands", tone: "" },
  { id: "acceptEdits", label: "⏵⏵ Accept edits", short: "⏵⏵ accept edits", desc: "Edit files without asking, still ask for commands", tone: "amber" },
  { id: "plan", label: "⏸ Plan mode", short: "⏸ plan mode", desc: "Plan first, never changes files", tone: "blue" },
  { id: "auto", label: "⏵⏵ Auto mode", short: "⏵⏵ auto mode", desc: "Claude decides, risky actions are still checked", tone: "green" },
  { id: "bypassPermissions", label: "⏵⏵ Bypass permissions", short: "⏵⏵ bypass", desc: "Never asks (only when enabled)", tone: "red" },
];

/* agy's Shift+Tab modes; its footer shows no mode name in default. */
const AGY_MODES: ChatModeInfo[] = [
  { id: "default", label: "⏸ Default", short: "⏸ default", desc: "Ask before edits and commands", tone: "" },
  { id: "acceptEdits", label: "⏵⏵ Accept edits", short: "⏵⏵ accept edits", desc: "File edits auto-approved, commands still ask", tone: "amber" },
  { id: "plan", label: "⏸ Plan mode", short: "⏸ plan mode", desc: "Research and plan only", tone: "blue" },
  { id: "auto", label: "⏵⏵ Auto mode", short: "⏵⏵ auto mode", desc: "Edits and safe commands auto-approved", tone: "green" },
];

export const CLAUDE_AGENT: ChatAgentInfo = {
  id: "claude",
  name: "Claude",
  product: "Claude Code",
  command: "claude",
  modes: CLAUDE_MODES,
  pickModel: true,
};

export const AGY_AGENT: ChatAgentInfo = {
  id: "agy",
  name: "Antigravity",
  product: "Antigravity",
  command: "agy",
  modes: AGY_MODES,
  pickModel: false,
};

/* Codex has no Shift+Tab mode list; its model picker drives /model in the
   pane, the way agy's does. */
export const CODEX_AGENT: ChatAgentInfo = {
  id: "codex",
  name: "Codex",
  product: "Codex",
  command: "codex",
  modes: [],
  pickModel: false,
};

export function chatAgentInfo(agent?: string): ChatAgentInfo {
  if (agent === "agy") return AGY_AGENT;
  if (agent === "codex") return CODEX_AGENT;
  return CLAUDE_AGENT;
}

export const ChatAgentContext = createContext<ChatAgentInfo>(CLAUDE_AGENT);

export function useChatAgent(): ChatAgentInfo {
  return useContext(ChatAgentContext);
}

/* agy model ids ("gemini-4-neon-xhigh") as a name ("Gemini 4 Neon"); the
   effort suffix is shown on its own. */
export function agyModelLabel(model: string): string {
  if (!model) return "Model";
  if (/\s/.test(model)) return model;
  const words = model
    .replace(/-(low|medium|high|xhigh|max|minimal)$/i, "")
    .split("-")
    .filter(Boolean)
    .map((w) => (/^\d/.test(w) ? w : w.charAt(0).toUpperCase() + w.slice(1)));
  return words.join(" ") || model;
}
