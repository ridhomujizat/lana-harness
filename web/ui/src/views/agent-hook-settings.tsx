import type { AgentHookState } from "../api/workbench";

/* Spec 69 / spec 77 REQ-WRA-009: the Workbench hooks Lana adds to the coding
   agents, so an agent knows it runs in a Workbench pane and reports the
   worktree its edits land in. They are set up in Settings > Hooks
   (spec 97 REQ-MSY-050); the Workbench keeps its install notice and the
   Accounts popup a one-line summary that links there. */

export const AGENT_HOOK_TITLE = "Connect Claude Code, Antigravity and Codex to the Workbench";
export const AGENT_HOOK_SETTINGS_HREF = "#/settings/hooks";

/* The Accounts popup footer: "Hooks: 2/3 folders", or "Hooks off". */
export function agentHookSummary(state: AgentHookState): string {
  if (!state.enabled) return "Hooks off";
  return "Hooks: " + state.folders.filter((f) => f.installed).length + "/" + state.folders.length + " folders";
}
