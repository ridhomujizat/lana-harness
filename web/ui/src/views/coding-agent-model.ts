import type {
  CodingAgentItem,
  CodingAgentLogEntry,
  CodingAgentState,
} from "../api/workbench-agents";

/* Spec 101 REQ-WBA-060 to REQ-WBA-064: the words, order and summaries of a
   coding agent's list. Pure helpers, so the list, panel and card agree. */

export interface CodingAgentStateMeta {
  label: string;
  tone: "gray" | "violet" | "amber" | "green" | "red";
  /* Counts as at work (REQ-WBA-061, state matrix). */
  active: boolean;
  /* The dot beside an agent tab in the panel. */
  dot: string;
  /* Stopped has no status dot in its pill (design screen 6). */
  showDot?: boolean;
}

export const CODING_AGENT_STATES: Record<CodingAgentState, CodingAgentStateMeta> = {
  starting: { label: "Starting", tone: "gray", active: true, dot: "var(--text-3)" },
  working: { label: "Working", tone: "violet", active: true, dot: "var(--violet)" },
  lana_answering: { label: "Lana is answering", tone: "violet", active: true, dot: "var(--violet)" },
  needs_owner: { label: "Needs you", tone: "amber", active: true, dot: "var(--amber)" },
  done: { label: "Done", tone: "green", active: false, dot: "var(--green)" },
  failed: { label: "Failed", tone: "red", active: false, dot: "var(--red)" },
  stopped: { label: "Stopped", tone: "gray", active: false, dot: "var(--text-3)", showDot: false },
};

export function stateMeta(state: string): CodingAgentStateMeta {
  return CODING_AGENT_STATES[state as CodingAgentState] ?? {
    label: state || "Unknown",
    tone: "gray",
    active: false,
    dot: "var(--text-3)",
  };
}

export function isActiveState(state: string): boolean {
  return stateMeta(state).active;
}

const AGENT_NAMES: Record<string, string> = {
  "claude-code": "Claude Code",
  claude: "Claude Code",
  codex: "Codex",
  antigravity: "Antigravity",
  agy: "Antigravity",
  "command-code": "Command Code",
  commandcode: "Command Code",
  cmd: "Command Code",
  omp: "OMP",
  dsh: "dsh",
};

export function codingAgentName(agent: string): string {
  return AGENT_NAMES[agent] ?? agent;
}

/* The Workbench session's agent label for the chat view, when it differs from
   the settings id. */
export function workbenchAgentLabel(agent: string): string {
  switch (agent) {
    case "claude-code":
    case "claude":
      return "claude";
    case "antigravity":
    case "agy":
      return "agy";
    case "codex":
      return "codex";
    case "omp":
      return "omp";
    case "command-code":
    case "commandcode":
      return "cmd";
    case "dsh":
      return "dsh";
    default:
      return agent;
  }
}

export function shortFolder(folder: string): string {
  const clean = (folder || "").replace(/\/+$/, "");
  if (!clean) {
    return "";
  }
  if (clean === "~") {
    return "~";
  }
  const parts = clean.split("/");
  return parts[parts.length - 1] || clean;
}

/* Needs you first, then active, then ended; the server's order is kept inside
   each group (API-WBA-004). */
export function sortCodingAgents(items: CodingAgentItem[]): CodingAgentItem[] {
  const rank = (item: CodingAgentItem): number => {
    if (item.state === "needs_owner") {
      return 0;
    }
    return stateMeta(item.state).active ? 1 : 2;
  };
  return items
    .map((item, index) => ({ item, index }))
    .sort((left, right) => {
      const delta = rank(left.item) - rank(right.item);
      return delta !== 0 ? delta : left.index - right.index;
    })
    .map((entry) => entry.item);
}

export interface CodingAgentSummary {
  working: number;
  needs: number;
  failed: number;
  done: number;
  stopped: number;
  active: number;
}

export function summarizeCodingAgents(items: CodingAgentItem[]): CodingAgentSummary {
  const summary: CodingAgentSummary = { working: 0, needs: 0, failed: 0, done: 0, stopped: 0, active: 0 };
  for (const item of items) {
    if (stateMeta(item.state).active) {
      summary.active += 1;
    }
    switch (item.state) {
      case "needs_owner":
        summary.needs += 1;
        break;
      case "failed":
        summary.failed += 1;
        break;
      case "done":
        summary.done += 1;
        break;
      case "stopped":
        summary.stopped += 1;
        break;
      case "starting":
      case "working":
      case "lana_answering":
        summary.working += 1;
        break;
      default:
        break;
    }
  }
  return summary;
}

/* The counts beside "Coding agents" (design screens 2, 5, 6). Stopped is kept
   out while another count is shown, and named when it is all there is. */
export function summaryParts(summary: CodingAgentSummary): string[] {
  const parts: string[] = [];
  if (summary.working) {
    parts.push(summary.working + " working");
  }
  if (summary.failed) {
    parts.push(summary.failed + " failed");
  }
  if (summary.done) {
    parts.push(summary.done + " done");
  }
  if (!parts.length && summary.stopped) {
    parts.push(summary.stopped + " stopped");
  }
  return parts;
}

export function folderOf(item: CodingAgentItem): string {
  return item.folder || item.repo || "";
}

export function branchOrFolder(item: CodingAgentItem): { text: string; title: string; branch: boolean } {
  if (item.branch) {
    return { text: item.branch, title: item.branch, branch: true };
  }
  const folder = shortFolder(folderOf(item));
  return { text: folder, title: folderOf(item), branch: false };
}

export function parseTime(value: string | null | undefined): number {
  if (!value) {
    return 0;
  }
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? 0 : ms;
}

export function clockTime(value: string | null | undefined): string {
  const ms = parseTime(value);
  if (!ms) {
    return "";
  }
  return new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}

export function timeAgo(value: string | null | undefined, now = Date.now()): string {
  const ms = parseTime(value);
  if (!ms) {
    return "";
  }
  const seconds = Math.floor(Math.max(0, now - ms) / 1000);
  if (seconds < 45) {
    return "now";
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return minutes + " min ago";
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return hours + " h ago";
  }
  return Math.floor(hours / 24) + " d ago";
}

/* An option whose label asks the owner to write the reply ("No, and tell
   Codex what to do"). Clicking it opens the text box instead of answering. */
export function optionWantsText(option: { label: string; description?: string }): boolean {
  return /tell\s+.+\s+what\s+to\s+do|other\b|write your own/i.test(
    option.label + " " + (option.description || "")
  );
}

export function optionNumber(option: { key: string }, index: number): string {
  const key = (option.key || "").trim();
  return key && key.length <= 2 ? key : String(index + 1);
}

/* Who answered what in the Answers view (API-WBA-005, API-WBA-006). `rule` and
   `agent` show the Lana agent's name, the same to the owner. */
export function answerWho(
  entry: CodingAgentLogEntry,
  lanaAgent?: string
): { label: string; kind: "agent" | "owner" | "terminal" } {
  if (entry.by === "owner") {
    return { label: "You", kind: "owner" };
  }
  if (entry.by === "terminal") {
    return { label: "Terminal", kind: "terminal" };
  }
  return { label: entry.who || lanaAgent || "Lana", kind: "agent" };
}

export function answerTextOf(entry: CodingAgentLogEntry): string {
  const answer = (entry.answer || "").trim();
  const quote = (entry.quote || "").trim();
  if (!answer && quote) {
    return "You said: " + quote;
  }
  if (quote && (entry.by === "agent" || entry.by === "rule")) {
    return answer && answer !== quote ? answer + " · You said: " + quote : "You said: " + quote;
  }
  return answer || (entry.by === "terminal" ? "Answered in the terminal" : "Answered");
}

/* The inline action label in the panel's Chat view (design screens 3, 8, 10):
   `rule` and `agent` answers read the same ("postman-creater allowed"). */
export function inlineAnswerLabel(entry: CodingAgentLogEntry, lanaAgent?: string): string {
  const who = answerWho(entry, lanaAgent);
  const answer = (entry.answer || "").trim();
  const rejected = /^no\b|reject|deny/i.test(answer);
  if (who.kind === "terminal") {
    return "Answered in the terminal";
  }
  if (rejected) {
    return who.label + " rejected";
  }
  if (entry.quote && who.kind === "agent") {
    return who.label + " answered";
  }
  return who.label + " allowed";
}

export function answerClassText(entry: CodingAgentLogEntry): string {
  const kind = entry.class === "heavy" ? "Heavy" : "Light";
  return entry.reason ? kind + ": " + entry.reason : kind;
}

/* The line of a settled ask in the chat card (API-WBA-009). */
export function settledAskText(
  entry: CodingAgentLogEntry | null,
  lanaAgent?: string
): string {
  if (!entry) {
    return "Answered";
  }
  const who = answerWho(entry, lanaAgent);
  const what = answerTextOf(entry);
  if (who.kind === "agent") {
    return who.label + ": " + what;
  }
  if (who.kind === "owner") {
    return "You answered: " + what;
  }
  return what || "Answered in the terminal";
}

export function shortError(error: string, folder?: string): string {
  switch (error) {
    case "folder_not_allowed":
      return (shortFolder(folder || "") || "This folder") + " is not an allowed folder";
    case "agent_not_allowed":
      return "This coding agent is not allowed in the settings.";
    case "limit_reached":
      return "All coding agent places are at work.";
    case "in_place_refused":
      return "The original folder already has an active coding agent.";
    case "folder_busy":
      return "This folder already has an active coding agent.";
    case "workbench_unavailable":
      return "The Workbench is not running.";
    case "control_locked":
      return "Control is locked on this device.";
    case "quote_not_found":
      return "The owner's words were not found in this chat.";
    case "ask_gone":
      return "That request was already answered or changed.";
    case "ask_open":
      return "Answer the open request first.";
    case "not_resumable":
      return "This coding agent cannot be resumed.";
    case "folder_missing":
      return "The folder is gone. Put it back to resume.";
    default:
      return error;
  }
}
