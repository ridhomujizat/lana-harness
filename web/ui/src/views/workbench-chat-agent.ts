import { createContext, useContext } from "react";
import type { ChatMode } from "../api/workbench-chat";

/* The chat view serves all six coding agents (specs 71, 88, 101): Claude Code,
   the Antigravity CLI (agy), Codex, Command Code (cmd), OMP and dsh. Everything
   the view says or offers that depends on the agent comes from here. */

export type ChatAgentId = "claude" | "agy" | "codex" | "cmd" | "omp" | "dsh";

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
  /* False when the tool has no interactive /model picker driven by the daemon. */
  canPickModel?: boolean;
  /* Spec 101 REQ-WBA-071: dsh ACP reports image: false. */
  allowImages?: boolean;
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

/* Codex's modes: Plan mode toggles via Shift+Tab (or /plan), and permission
   presets run through /permissions (Ask for approval, Approve for me, Read
   Only, Full Access). */
const CODEX_MODES: ChatModeInfo[] = [
  { id: "default", label: "⏸ Ask for approval", short: "⏸ ask", desc: "Read and edit workspace files; ask for outside edits or internet", tone: "" },
  { id: "plan", label: "⏸ Plan mode", short: "⏸ plan mode", desc: "Plan first, never changes files", tone: "blue" },
  { id: "auto", label: "⏵⏵ Approve for me", short: "⏵⏵ auto", desc: "Only ask for actions detected as potentially unsafe", tone: "green" },
  { id: "readOnly", label: "⏸ Read only", short: "⏸ read only", desc: "Read workspace files, ask before edits or internet access", tone: "amber" },
  { id: "bypassPermissions", label: "⏵⏵ Full access", short: "⏵⏵ full access", desc: "Edit outside workspace and access internet without approval", tone: "red" },
];

export const CODEX_AGENT: ChatAgentInfo = {
  id: "codex",
  name: "Codex",
  product: "Codex",
  command: "codex",
  modes: CODEX_MODES,
  pickModel: false,
};

export const CMD_AGENT: ChatAgentInfo = {
  id: "cmd",
  name: "Command Code",
  product: "Command Code",
  command: "cmd",
  modes: [],
  pickModel: false,
  canPickModel: false,
};

export const OMP_AGENT: ChatAgentInfo = {
  id: "omp",
  name: "OMP",
  product: "OMP",
  command: "omp",
  modes: [],
  pickModel: false,
  canPickModel: false,
};

export const DSH_AGENT: ChatAgentInfo = {
  id: "dsh",
  name: "dsh",
  product: "dsh",
  command: "dsh",
  modes: [],
  pickModel: false,
  canPickModel: false,
  allowImages: false,
};

export function chatAgentInfo(agent?: string): ChatAgentInfo {
  if (agent === "agy" || agent === "antigravity") return AGY_AGENT;
  if (agent === "codex") return CODEX_AGENT;
  if (agent === "cmd" || agent === "command-code" || agent === "commandcode") return CMD_AGENT;
  if (agent === "omp") return OMP_AGENT;
  if (agent === "dsh") return DSH_AGENT;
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

/* Codex display names ("GPT-6.2-Sol", "GPT-6.1 Terra") stay verbatim; a
   lowercase rollout slug ("gpt-6.2-sol") becomes "GPT-6.2-Sol". */
export function codexModelLabel(model: string): string {
  const trimmed = (model || "").trim();
  if (!trimmed) return "Model";
  if (/[A-Z]/.test(trimmed)) return trimmed;
  const parts = trimmed
    .split("-")
    .filter(Boolean)
    .map((w) => {
      if (w === "gpt") return "GPT";
      if (/^\d/.test(w) || /^o\d/i.test(w)) return w;
      return w.charAt(0).toUpperCase() + w.slice(1);
    });
  return parts.join("-") || trimmed;
}

export function pickerModelLabel(agent: ChatAgentId, model: string): string {
  return agent === "codex" ? codexModelLabel(model) : agyModelLabel(model);
}

/* Matches a picker model label against the session's live or transcript model.
   Codex display names ("GPT-6.1 Terra") and rollout slugs ("gpt-6.1-terra")
   differ in casing and hyphen vs. space. */
export function samePickerModel(agent: ChatAgentId, a: string, b: string): boolean {
  if (!a || !b) return false;
  if (agent === "codex") {
    const norm = (s: string) => s.trim().toLowerCase().replace(/[\s-]+/g, "-");
    return norm(a) === norm(b);
  }
  return agyModelLabel(a) === agyModelLabel(b);
}

/* Matches two reasoning effort names; Codex's footer writes "extra high" for
   the "xhigh" level in models_cache.json. */
export function sameEffort(a: string, b: string): boolean {
  const norm = (s: string) => {
    const t = s.trim().toLowerCase();
    return t === "extra high" ? "xhigh" : t;
  };
  const na = norm(a);
  return !!na && na === norm(b);
}
