import type {
  Board,
  BoardStage,
  NodeState,
  Task,
  TaskAction,
  TaskArtifact,
  TaskAttempt,
  TaskDecision,
  TaskEvent,
  TaskNode,
  TaskState,
} from "../api/orchestration";
import type { BadgeTone } from "../ui/gr8r";
import { duration } from "./workflow-common";

/* Spec 99: the pure rules of the task views, shared by Projects and the
   Workbench. No React and no requests here. */

/* The round status marks, drawn in task-parts.tsx. */
export type Glyph = "empty" | "dashed" | "half" | "pie" | "alert" | "check" | "cross" | "stop" | "clock" | "help";

export interface StatusLook {
  label: string;
  glyph: Glyph;
  tone: BadgeTone;
  /* Something is executing or being checked right now. */
  live: boolean;
}

const TASK_LOOK: Record<TaskState, StatusLook> = {
  todo: { label: "Todo", glyph: "empty", tone: "gray", live: false },
  queued: { label: "Queued", glyph: "clock", tone: "gray", live: false },
  running: { label: "Working", glyph: "half", tone: "accent", live: true },
  reviewing: { label: "In review", glyph: "pie", tone: "violet", live: true },
  needs_input: { label: "Needs you", glyph: "alert", tone: "amber", live: false },
  canceling: { label: "Canceling", glyph: "stop", tone: "gray", live: false },
  canceled: { label: "Canceled", glyph: "stop", tone: "gray", live: false },
  failed: { label: "Failed", glyph: "cross", tone: "red", live: false },
  done: { label: "Done", glyph: "check", tone: "green", live: false },
  unknown: { label: "Unknown state", glyph: "help", tone: "gray", live: false },
};

const NODE_LOOK: Record<NodeState, StatusLook> = {
  pending: { label: "Waiting", glyph: "empty", tone: "gray", live: false },
  queued: { label: "Queued", glyph: "clock", tone: "gray", live: false },
  running: { label: "Working", glyph: "half", tone: "accent", live: true },
  reviewing: { label: "Checking", glyph: "pie", tone: "violet", live: true },
  needs_input: { label: "Needs you", glyph: "alert", tone: "amber", live: false },
  passed: { label: "Passed", glyph: "check", tone: "green", live: false },
  skipped: { label: "Skipped", glyph: "dashed", tone: "gray", live: false },
  failed: { label: "Failed", glyph: "cross", tone: "red", live: false },
  canceling: { label: "Canceling", glyph: "stop", tone: "gray", live: false },
  canceled: { label: "Canceled", glyph: "stop", tone: "gray", live: false },
  unknown: { label: "Unknown state", glyph: "help", tone: "gray", live: false },
};

export function taskLook(state: TaskState): StatusLook {
  return TASK_LOOK[state];
}

export function nodeLook(state: NodeState): StatusLook {
  return NODE_LOOK[state];
}

export function isOpen(task: Task): boolean {
  return task.state !== "done" && task.state !== "canceled";
}

export function progressText(progress: { completed: number; total: number }): string {
  if (progress.total <= 0) return "No applicable steps";
  return progress.completed + " of " + progress.total + (progress.total === 1 ? " step" : " steps");
}

/* A task without a plan yet has nothing to count. */
export function taskProgressText(task: Task): string {
  if (task.plan.nodes.length === 0 && task.progress.total === 0) {
    return task.state === "done" || task.state === "canceled" ? "No steps" : "Preparing the plan";
  }
  return progressText(task.progress);
}

/* The scheduler records some reasons in its own words. Here they are said the
   way a person would; a reason this list does not know stays as it is. */
const REASONS: [RegExp, string][] = [
  [/^.*policy requires plan approval.*$/i, "Waits for your approval"],
  [/^canceled by owner/i, "You canceled it"],
  [/^canceled via decision.*$/i, "You canceled it"],
  [/^(attempt )?stopped by owner/i, "You stopped it"],
  [/^(attempt )?stopped by agent/i, "The agent stopped it"],
  [/^rejected by owner/i, "You asked for changes"],
  [/^repair after review rejection/i, "Fixing what the review found"],
  [/^waiting for repaired candidate/i, "Waiting for the fix"],
  [/^repair retry with diagnostic/i, "Trying again after a failure"],
  [/^coordinator takeover after .*$/i, "The coordinator took over"],
  [/^waiting for pinned tool or account.*$/i, "Waiting for the agent or its account"],
  [/^awaiting sign-in.*$/i, "Waiting for you to sign in"],
  [/^awaiting revised plan.*$/i, "Waiting for your new plan"],
  [/^daemon restarted .*$/i, "Lana restarted while the agent worked. Check what it did first."],
  [/^(uncertain execution outcome|execution ended with uncertain).*$/i, "It is not known how the last attempt ended"],
  [/^queued: (this computer is busy|waiting for device pressure|cpu load|available ram).*$/i, "This computer is busy. The step starts when the load drops"],
  [/^(.+?) binary "[^"]*" is not installed.*$/i, "$1 is not installed"],
];

/* Reviewers sometimes cite every attachment in one sentence. Keep the
   references in the task for the viewer, but read the list as a count. */
export function reviewReason(text: string) {
  return text.replace(
    /\b(?:requests? +)?ev[dr]_\w+\b(?:(?:, *|,? +and +)ev[dr]_\w+\b)*/gi,
    (group) => {
      const count = new Set(group.match(/\bev[dr]_\w+/gi)).size;
      return count === 1 ? "1 proof item" : count + " proof items";
    }
  ).replace(/^Rejected for inadequate evidence, (\d+ proof items?)\./i, "Insufficient proof ($1).");
}

/* "Missing evidence: image: Login page (evr_1)" without the kind and the id. */
const proofWords = (text: string) =>
  text.replace(/^missing evidence:/i, "Missing proof:").replace(/(^Missing proof:|[;,]) (?:text|image|video|file|link): /g, "$1 ").replace(/ \(evr_\w+\)/g, "");

export function plainReason(reason: string): string {
  let text = proofWords(reason.trim()).replace(/ failed 1 times:/, " failed:");
  const known = REASONS.find(([rule]) => rule.test(text));
  if (known) text = text.replace(known[0], known[1]);
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/* What the owner reads before an approval of the plan: everything the server
   says except its fixed first sentence. It names each action outside the
   project, so nothing else may be left out or put in other words. */
export function planApprovalDetails(reason: string): string {
  return reason.replace(/^Ask first policy requires plan approval before dispatching workers(\.\s*|$)/, "").trim();
}

type LabelOf = (name: string) => string;
const asIs: LabelOf = (name) => name;

/* The one line that says what is happening: the reason the task waits, else
   the steps that are being worked on. */
export function currentLine(task: Task, labelOf: LabelOf = asIs): string {
  const pending = pendingDecision(task);
  if (pending) return pending.title;
  if (task.pause) return task.pause.state === "paused" ? "Paused" : "Pausing";
  if (task.reason && !taskLook(task.state).live) return plainReason(summaryText(task.reason));
  const live = task.plan.nodes.filter((n) => nodeLook(n.state).live);
  if (live.length) {
    return live.map((n) => (n.assignee ? labelOf(n.assignee) + ": " : "") + n.title).join(", ");
  }
  const queued = task.plan.nodes.find((n) => n.state === "queued" && n.reason);
  if (queued) return plainReason(summaryText(queued.reason));
  return task.state === "done" ? summaryText(task.outcome) : "";
}

export function pendingDecision(task: Task): TaskDecision | null {
  const open = task.decisions.filter((d) => d.pending);
  /* Of several questions about one step, only the newest still counts. */
  return open.filter((d) => d.node_id === open[0]?.node_id).at(-1) ?? null;
}

export function isPlanApproval(decision: TaskDecision): boolean {
  return (
    decision.kind === "plan_approval" ||
    decision.kind === "approve_plan" ||
    decision.title === "Approve the plan" ||
    /policy requires plan approval/i.test(decision.reason)
  );
}

const TOOL_DISPLAY: Record<string, string> = {
  "claude-code": "Claude Code",
  claude: "Claude Code",
  codex: "Codex",
  antigravity: "Antigravity",
  agy: "Antigravity",
  "command-code": "Command Code",
  cmd: "Command Code",
  dsh: "DeepSeek Harness",
  omp: "OMP",
  gemini: "Gemini CLI",
  "gemini-cli": "Gemini CLI",
  cursor: "Cursor",
  opencode: "OpenCode",
  copilot: "Copilot",
  lana: "Lana",
};

/* A Lana agent profile ID starts with "lana-"; strip it when looking up the
   agent's avatar or display name. */
export function cleanAgentId(raw: string): string {
  const trimmed = raw.trim();
  return trimmed.startsWith("lana-") ? trimmed.slice(5) : trimmed;
}

/* Turn an executor or agent ID (such as "claude-code" or "lana-rina") into a
   readable display name, preferring a Lana agent's configured display name. */
export function displayAgentName(raw: string, roomLabel?: (id: string) => string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  if (trimmed === "You" || trimmed === "Lana" || trimmed === "Schedule" || trimmed === "Linked laptop") {
    return trimmed;
  }
  const id = cleanAgentId(trimmed);
  const resolved = roomLabel ? roomLabel(id) : "";
  if (resolved && resolved !== id) return resolved;
  const tool = TOOL_DISPLAY[id.toLowerCase()];
  if (tool) return tool;
  if (trimmed.startsWith("lana-") && id && /^[a-z0-9_-]+$/.test(id)) {
    return id.charAt(0).toUpperCase() + id.slice(1);
  }
  return resolved || id;
}

/* Short fraction for board cards and desktop table rows, e.g. "1/2". */
export function progressFraction(task: Task): string {
  if (task.state === "done") return "Done";
  if (task.progress.total <= 0) return "";
  return task.progress.completed + "/" + task.progress.total;
}

function firstLine(text: string): string {
  return (text.trim().split("\n")[0] ?? "").trim();
}

/* Tooltips and screen-reader words stay short; the full text is in the step
   detail. */
export function briefText(text: string, max = 200): string {
  return text.length > max ? text.slice(0, max).trimEnd() + "…" : text;
}

/* Worker summaries can carry a fenced lana-result block meant for the daemon.
   The owner sees plain words only: what was delivered, what was left out and
   what was added. A broken or cut-off block is dropped and the rest stays. */
export function summaryText(summary: string): string {
  const open =
    /```[ \t]*lana-result[^\n]*(?:\n|$)/i.exec(summary) ??
    /* Some models label the same block as json. */
    /```[ \t]*json[ \t]*\n(?=\s*\{\s*"(?:delivered|left_out|added)"\s*:)/i.exec(summary);
  if (!open) return summary;
  const start = open.index + open[0].length;
  const closeAt = summary.indexOf("```", start);
  const before = summary.slice(0, open.index);
  const after = closeAt >= 0 ? summary.slice(closeAt + 3) : "";
  const outside = [before.trim(), after.trim()].filter(Boolean).join("\n");
  if (closeAt < 0) return outside;
  let data: unknown;
  try {
    data = JSON.parse(summary.slice(start, closeAt).trim());
  } catch {
    return outside;
  }
  const fields =
    typeof data === "object" && data !== null && !Array.isArray(data) ? (data as Record<string, unknown>) : {};
  const strings = (value: unknown): string[] =>
    Array.isArray(value)
      ? value.filter((item): item is string => typeof item === "string" && item.trim() !== "")
      : [];
  const delivered = strings(fields.delivered);
  const added = strings(fields.added);
  const leftOut = Array.isArray(fields.left_out) ? fields.left_out : [];
  const lines: string[] = [];
  if (delivered.length) lines.push(delivered.join("; "));
  if (outside) lines.push(outside);
  for (const entry of leftOut) {
    let item = "";
    let reason = "";
    if (typeof entry === "string") {
      item = entry.trim();
    } else if (typeof entry === "object" && entry !== null) {
      const row = entry as Record<string, unknown>;
      if (typeof row.item === "string") item = row.item.trim();
      if (typeof row.reason === "string") reason = row.reason.trim();
    }
    if (!item) continue;
    lines.push("Not done: " + item + (reason ? " (" + reason + ")" : ""));
  }
  if (added.length) lines.push("Also added: " + added.join("; "));
  return lines.join("\n");
}

/* The daemon says "waiting for <step id> (<state>)"; the step title reads
   better. Any id that is not in the plan keeps the plain reason. */
function waitingLine(task: Task, reason: string): string | null {
  const match = /^waiting for\s+(.+)$/i.exec(reason.trim());
  if (!match) return null;
  const parts = (match[1] ?? "")
    .split(/\s*(?:,|;|\band\b)\s*/i)
    .map((part) => part.trim())
    .filter(Boolean);
  if (!parts.length) return null;
  const titles = new Map(task.plan.nodes.map((n) => [n.id, n.title]));
  const found: string[] = [];
  for (const part of parts) {
    const id = part.replace(/\s*\([^()]*\)\s*$/, "").trim();
    const title = titles.get(id);
    if (!title) return null;
    found.push(title);
  }
  return "Waiting for " + joinNames(found);
}

/* What one step does now, or what it waits for. */
export function repairing(task: Task) {
  return task.repair_pending && (task.state === "running" || task.state === "queued") &&
    task.plan.nodes.some(n => (n.kind === "review" || n.role === "reviewer") && n.state === "pending");
}

export function nodeLine(task: Task, node: TaskNode): string {
  const asks = task.decisions.find((d) => d.pending && d.node_id === node.id);
  if (asks) return asks.title;
  if ((node.kind === "review" || node.role === "reviewer") && node.state === "pending" && repairing(task)) {
    return "Waiting for fixes";
  }
  if (node.state === "pending" || node.state === "queued") {
    if (node.reason) return waitingLine(task, node.reason) ?? plainReason(summaryText(node.reason));
    const before = (dependenciesOf(task.plan).get(node.id) ?? []).flatMap((id) =>
      task.plan.nodes.filter((n) => n.id === id && n.state !== "passed" && n.state !== "skipped")
    );
    if (before.length === 1) return "Waiting for " + (before[0]?.title ?? "");
    if (before.length === 2) return "Waiting for both parts";
    if (before.length > 2) return "Waiting for " + before.length + " steps";
    return node.state === "queued" ? "Starts soon" : "Not started yet";
  }
  if (node.state === "running") {
    if (node.activity) return node.activity;
    const ago = timeAgo(attemptsOf(task, node.id)[0]?.started_at ?? "");
    return ago ? "Started " + ago : "Running";
  }
  if (node.state === "passed") {
    const last = attemptsOf(task, node.id)[0];
    const ago = timeAgo(last?.ended_at ?? "");
    return firstLine(summaryText(last?.summary ?? "")) || (ago ? "Finished " + ago : "Finished");
  }
  return node.activity || plainReason(summaryText(node.reason)) || (node.goal !== node.title ? firstLine(node.goal) : "");
}

const NUMBERS = ["No", "One", "Two", "Three", "Four", "Five", "Six"];

function countWord(n: number): string {
  return NUMBERS[n] ?? String(n);
}

function joinNames(names: string[]): string {
  if (names.length < 2) return names[0] ?? "";
  return names.slice(0, -1).join(", ") + " and " + (names[names.length - 1] ?? "");
}

export function isReview(node: TaskNode): boolean {
  return node.role === "reviewer" || /\breview/i.test(node.title);
}

function agentsOf(nodes: TaskNode[], labelOf: LabelOf): string[] {
  return Array.from(new Set(nodes.map((n) => n.assignee).filter(Boolean))).map(labelOf);
}

/* What happens after the owner approves the plan, in one sentence. */
export function planSentence(task: Task, labelOf: LabelOf = asIs): string {
  const steps = stepOrder(task.plan).filter((n) => n.state !== "skipped");
  const workers = agentsOf(steps.filter((n) => !isReview(n)), labelOf);
  const checkers = agentsOf(steps.filter(isReview), labelOf);
  const checks = checkers.length > 1 ? " check it" : " checks it";
  if (workers.length) {
    if (workers.length === 1 && checkers.length === 1 && workers[0] === checkers[0]) {
      return workers[0] + " will do the work, then check it in a separate session.";
    }
    return joinNames(workers) + " will do the work" + (checkers.length ? ", then " + joinNames(checkers) + checks : "") + ".";
  }
  if (checkers.length) return joinNames(checkers) + " will check the work.";
  return "The coordinator will assign the steps and start the work.";
}

/* Strip machine verdict markers such as "VERDICT: ACCEPTED." from review check
   details so the owner reads a normal sentence. */
export function cleanCheckDetail(detail: string): string {
  const stripped = proofWords(summaryText(detail).trim())
    .replace(/^verdict\s*:\s*(?:accepted|rejected|approved|pass(?:ed)?|fail(?:ed)?)\b[\s.:;\-—]*/i, "")
    .trim();
  if (!stripped) return "";
  return stripped.charAt(0).toUpperCase() + stripped.slice(1);
}

/* The bold sentence under the graph, and the quiet one below it. */
export function taskSummary(task: Task, labelOf: LabelOf = asIs): { title: string; detail: string } {
  const nodes = task.plan.nodes;
  const skipped = nodes.filter((n) => n.state === "skipped");
  const only = skipped.length === 1 ? skipped[0] : undefined;
  const skips = skipped.length
    ? joinNames(skipped.map((n) => n.title)) +
      (only ? " was skipped" + (only.reason ? ": " + plainReason(summaryText(only.reason)) : "") : " were skipped")
    : "";
  const reason = task.reason ? plainReason(summaryText(task.reason)) : skips;
  if (task.state === "done") return { title: "This task is done", detail: firstLine(summaryText(task.outcome)) || skips };
  if (task.state === "canceled") return { title: "This task was canceled", detail: reason };
  if (task.state === "canceling") return { title: "Stopping the agents", detail: "" };
  if (task.state === "failed") return { title: "A step failed", detail: reason };

  if (task.pause) {
    return { title: task.pause.state === "paused" ? "The task is paused" : "The agents are stopping", detail: task.pause.reason || skips };
  }

  const live = nodes.filter((n) => nodeLook(n.state).live);
  const first = live[0];
  if (first && live.length > 1) {
    const agents = agentsOf(live, labelOf).length;
    const title = agents > 1 ? countWord(agents) + " agents are working in parallel" : countWord(live.length) + " steps are running";
    return { title, detail: skips };
  }
  if (first) {
    const who = first.assignee ? labelOf(first.assignee) : "An agent";
    return { title: who + (isReview(first) ? " is checking the work" : " is working on " + first.title), detail: skips };
  }
  if (task.state === "needs_input") return { title: "The work waits for you", detail: reason };
  const queued = nodes.find((n) => n.state === "queued");
  if (queued) return { title: queued.title + " starts next", detail: queued.reason ? plainReason(summaryText(queued.reason)) : skips };
  return { title: task.state === "todo" && nodes.length ? "Nothing runs yet" : "", detail: skips };
}

/* The step after the ones that run now. */
export function upNext(task: Task, labelOf: LabelOf = asIs): { agent: string; text: string } | null {
  if (!isOpen(task) || task.pause) return null;
  const next = stepOrder(task.plan).find((n) => n.state === "queued" || n.state === "pending");
  if (!next) return null;
  const who = next.assignee ? labelOf(next.assignee) : "An agent";
  return { agent: next.assignee, text: who + (isReview(next) ? " will check the work" : " will work on " + next.title) };
}

/* A task ID is long; its end is enough to tell two tasks apart. */
export function shortId(id: string): string {
  return id.length > 14 ? id.slice(-6) : id;
}

/* Prefer the stable key from the API (e.g. "NL-1"), falling back to shortId
   for older servers that do not send a key. */
export function taskKey(task: Pick<Task, "id" | "key">): string {
  return task.key || shortId(task.id);
}

export interface TaskChanges {
  worktree: string;
  branch: string;
  ref: string;
  files: string[];
  added?: number;
  deleted?: number;
  /* An attempt carrying the candidate worktree/session for Open changes. */
  attempt?: TaskAttempt;
}

/* The verified candidate changes of a task, falling back to the last step's
   worktree when the server has not populated the top-level candidate fields. */
export function taskChanges(task: Task): TaskChanges | null {
  const hasCandidate = Boolean(
    task.candidate_worktree || task.candidate_branch || task.candidate_ref || task.changed_files.length
  );
  let fallback: TaskAttempt | undefined;
  for (const node of stepOrder(task.plan).slice().reverse()) {
    const found = attemptsOf(task, node.id).find((a) => a.worktree || a.branch);
    if (found) {
      fallback = found;
      break;
    }
  }
  if (!fallback) {
    fallback = task.attempts
      .slice()
      .reverse()
      .find((a) => a.worktree || a.branch);
  }
  if (!hasCandidate) {
    if (!fallback) return null;
    return {
      worktree: fallback.worktree,
      branch: fallback.branch,
      ref: "",
      files: [],
      attempt: fallback,
    };
  }
  const worktree = task.candidate_worktree || fallback?.worktree || "";
  const branch = task.candidate_branch || fallback?.branch || "";
  const matched =
    task.attempts.find((a) => (worktree && a.worktree === worktree) || (branch && a.branch === branch)) ?? fallback;
  const attempt: TaskAttempt | undefined =
    worktree || branch
      ? matched
        ? { ...matched, worktree: worktree || matched.worktree, branch: branch || matched.branch }
        : {
            id: "",
            node_id: "",
            sequence: 1,
            state: "passed",
            agent: "",
            provider: "",
            model: "",
            account: "",
            device: "",
            reason: "",
            session_id: task.source_session_id,
            session_kind: "",
            input_owner: "",
            worktree,
            branch,
            usage: "",
            started_at: "",
            ended_at: "",
            allowed_actions: null,
          }
      : matched;
  return {
    worktree,
    branch,
    ref: task.candidate_ref,
    files: task.changed_files,
    ...(task.changed_added !== undefined ? { added: task.changed_added } : {}),
    ...(task.changed_deleted !== undefined ? { deleted: task.changed_deleted } : {}),
    attempt,
  };
}

/* Format changed file count and preview list: "1 file changed" and up to three
   file names followed by "+N more". */
export function changedFilesSummary(files: string[]): { title: string; detail: string } {
  if (!files.length) return { title: "Changes ready", detail: "" };
  const title = files.length === 1 ? "1 file changed" : files.length + " files changed";
  const shown = files.slice(0, 3);
  const rest = files.length - shown.length;
  const detail = shown.join(", ") + (rest > 0 ? ", +" + rest + " more" : "");
  return { title, detail };
}

/* The result artifacts that belong under Results: the verified-changes
   artifact is already shown in the Changes row. */
export function resultArtifacts(artifacts: TaskArtifact[]): TaskArtifact[] {
  return artifacts.filter(
    (a) =>
      a.id !== "verified_changes" &&
      a.kind !== "verified_changes" &&
      a.title !== "verified_changes" &&
      a.name !== "verified_changes"
  );
}

/* The agent a row shows: who works now, else who does the first step. */
export function mainAgent(task: Task): string {
  const nodes = task.plan.nodes.filter((n) => n.assignee && n.state !== "skipped");
  const pick = nodes.find((n) => nodeLook(n.state).live) ?? nodes.find((n) => !isReview(n)) ?? nodes[0];
  return pick?.assignee || task.coordinator;
}

export function assigneesOf(task: Task): string[] {
  const names = [task.coordinator, ...task.plan.nodes.filter((n) => n.state !== "skipped").map((n) => n.assignee)];
  return Array.from(new Set(names.filter(Boolean)));
}

export function attemptsOf(task: Task, nodeId: string): TaskAttempt[] {
  return task.attempts.filter((a) => a.node_id === nodeId).sort((a, b) => b.sequence - a.sequence);
}

/* A control shows only when the server allows it and it fits this step. */
export function nodeActions(task: Task, node: TaskNode): TaskAction[] {
  const attempt = attemptsOf(task, node.id)[0];
  const allowed = new Set(attempt?.allowed_actions ?? task.allowed_actions);
  const skipAllowed = task.allowed_actions.includes("skip");
  const active = node.state === "running" || node.state === "reviewing" || node.state === "needs_input";
  const owned = attempt?.input_owner === "owner";
  const out: TaskAction[] = [];
  if (active && !owned && allowed.has("steer")) out.push("steer");
  if (active && !owned && allowed.has("take_over")) out.push("take_over");
  if (owned && allowed.has("give_back")) out.push("give_back");
  if (active && allowed.has("stop_attempt")) out.push("stop_attempt");
  /* A step that waits for an answer is retried through that answer. */
  const stuck = node.state === "failed" || (node.state === "needs_input" && !pendingDecision(task));
  if (stuck && allowed.has("retry")) out.push("retry");
  if ((node.state === "pending" || node.state === "queued" || node.state === "failed") && skipAllowed) out.push("skip");
  return out;
}

export function taskById(tasks: Task[], id: string): Task | undefined {
  return tasks.find((t) => t.id === id);
}

/* A child whose parent is not in the list still needs a place to show. */
export function topTasks(tasks: Task[]): Task[] {
  const ids = new Set(tasks.map((t) => t.id));
  return tasks.filter((t) => !t.parent_id || !ids.has(t.parent_id));
}

export function childrenOf(tasks: Task[], id: string): Task[] {
  return tasks.filter((t) => t.parent_id === id);
}

/* The task a conversation is about: its newest open task, else its newest. */
export function taskOfSession(tasks: Task[], sessionId: string): Task | null {
  const mine = tasks.filter((t) => t.source_session_id === sessionId);
  mine.sort((a, b) => Number(isOpen(b)) - Number(isOpen(a)) || b.created_at.localeCompare(a.created_at));
  return mine[0] ?? null;
}

/* ------------------------------------------------------------------ */
/* Boards                                                              */
/* ------------------------------------------------------------------ */

export const DEFAULT_STAGES: { id: string; name: string }[] = [
  { id: "todo", name: "Todo" },
  { id: "in_progress", name: "In Progress" },
  { id: "review", name: "Review" },
  { id: "need_you", name: "Need You" },
  { id: "done", name: "Done" },
];

const STATE_STAGE: Partial<Record<TaskState, string>> = {
  todo: "todo",
  queued: "in_progress",
  running: "in_progress",
  reviewing: "review",
  needs_input: "need_you",
  failed: "need_you",
  done: "done",
};

/* The server owns the stage. The state decides only for a task whose stage is
   not on this board, so no card is ever lost. */
export function stageOf(task: Task, stages: { id: string }[]): string {
  if (stages.some((s) => s.id === task.stage_id)) return task.stage_id;
  const mapped = STATE_STAGE[task.state];
  if (mapped && stages.some((s) => s.id === mapped)) return mapped;
  return stages[0]?.id ?? "";
}

export type StageKind = "todo" | "in_progress" | "review" | "need_you" | "done" | "custom";

const STAGE_GLYPH: Record<StageKind, Glyph> = {
  todo: "empty",
  in_progress: "half",
  review: "pie",
  need_you: "alert",
  done: "check",
  custom: "half",
};

/* The server says what a stage means; without that, its ID does. */
export function stageKind(stage: { id: string; extra?: Record<string, unknown> }): StageKind {
  const known = [stage.extra?.kind, stage.id].find((k): k is StageKind => typeof k === "string" && k in STAGE_GLYPH);
  return known ?? "custom";
}

export function stageGlyph(kind: StageKind): Glyph {
  return STAGE_GLYPH[kind];
}

/* A state that its stage does not say already: "Queued" in In Progress does
   say more, "Working" there does not. */
export function addsToStage(state: TaskState, kind: StageKind): boolean {
  if (state === "queued" || state === "failed") return true;
  return STATE_STAGE[state] !== kind && !(kind === "custom" && state === "running");
}

export function defaultBoard(boards: Board[]): Board | null {
  return boards.find((b) => b.is_default) ?? boards[0] ?? null;
}

export function boardTasks(tasks: Task[], board: Board, isDefault: boolean): Task[] {
  return tasks.filter((t) => t.board_id === board.id || (!t.board_id && isDefault));
}

/* The one role the daemon fills in a stage of a plan it makes itself, or null
   when no agent works there. */
export function workRole(stage: BoardStage): "worker" | "reviewer" | null {
  const kind = stage.extra.kind;
  if (kind === "todo" || kind === "need_you" || kind === "done") return null;
  return kind === "review" || /review/i.test(stage.name) ? "reviewer" : "worker";
}

/* A stable ID for a new stage, readable and unique on this board. */
export function stageId(name: string, stages: BoardStage[]): string {
  const base =
    name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "_")
      .replace(/^_+|_+$/g, "") || "stage";
  let id = base;
  for (let n = 2; stages.some((s) => s.id === id); n++) id = base + "_" + n;
  return id;
}

export function moveItem<T>(items: T[], from: number, to: number): T[] {
  if (from === to || from < 0 || to < 0 || from >= items.length || to >= items.length) return items;
  const next = items.slice();
  const [item] = next.splice(from, 1);
  if (item !== undefined) next.splice(to, 0, item);
  return next;
}

/* ------------------------------------------------------------------ */
/* The graph                                                           */
/* ------------------------------------------------------------------ */

interface Size {
  w: number;
  h: number;
}

interface GraphSizes {
  node: Size;
  lead: Size;
  /* A skipped step is a small pill. */
  pill: Size;
  gapX: number;
  gapY: number;
  pad: number;
}

export const NODE_W = 208;

const ROOMY: GraphSizes = {
  node: { w: NODE_W, h: 100 },
  lead: { w: NODE_W, h: 62 },
  pill: { w: 180, h: 38 },
  gapX: 28,
  gapY: 40,
  pad: 24,
};

/* Two steps side by side on a phone. */
const COMPACT: GraphSizes = {
  node: { w: 148, h: 92 },
  lead: { w: 168, h: 54 },
  pill: { w: 156, h: 34 },
  gapX: 10,
  gapY: 34,
  pad: 12,
};

/* Room for a line that passes a row without touching its steps. */
const LANE_W = 12;

export const COORDINATOR_ID = "__coordinator__";

export interface PlacedNode {
  id: string;
  node: TaskNode | null;
  row: number;
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface PlacedEdge {
  id: string;
  from: string;
  to: string;
  path: string;
  /* The tip of the arrow. */
  tip: { x: number; y: number };
  look: "visual" | "passed" | "skipped" | "waiting";
  /* The work already went this way. */
  taken: boolean;
}

export interface GraphLayout {
  width: number;
  height: number;
  nodes: PlacedNode[];
  edges: PlacedEdge[];
}

/* The real dependencies of every step, from depends_on and the plan edges.
   An edge to a step that is not in the plan is dropped. */
export function dependenciesOf(plan: Task["plan"]): Map<string, string[]> {
  const deps = new Map<string, string[]>(plan.nodes.map((n) => [n.id, []]));
  const add = (from: string, to: string) => {
    const into = deps.get(to);
    if (into && deps.has(from) && from !== to && !into.includes(from)) into.push(from);
  };
  for (const n of plan.nodes) for (const from of n.depends_on) add(from, n.id);
  for (const e of plan.edges) add(e.from, e.to);
  return deps;
}

/* Each step sits one row below its deepest predecessor. A cycle, which the
   server refuses, must not hang the page: the walk ignores a step it is
   already inside. */
export function rowsOf(plan: Task["plan"]): TaskNode[][] {
  const deps = dependenciesOf(plan);
  const depth = new Map<string, number>();
  const walk = (id: string, inside: Set<string>): number => {
    const known = depth.get(id);
    if (known !== undefined) return known;
    if (inside.has(id)) return 0;
    inside.add(id);
    let max = -1;
    for (const from of deps.get(id) ?? []) max = Math.max(max, walk(from, inside));
    inside.delete(id);
    depth.set(id, max + 1);
    return max + 1;
  };
  const rows: TaskNode[][] = [];
  for (const node of plan.nodes) {
    const row = walk(node.id, new Set());
    (rows[row] ??= []).push(node);
  }
  return rows.filter((row) => row && row.length > 0);
}

/* The step list says the same as the graph, top to bottom. */
export function stepOrder(plan: Task["plan"]): TaskNode[] {
  return rowsOf(plan).flat();
}

/* A line down, across at the middle of the gap, and down again, with round
   corners. */
function elbow(points: { x: number; y: number }[]): string {
  const first = points[0];
  if (!first) return "";
  let d = "M" + first.x + " " + first.y;
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1]!;
    const b = points[i]!;
    if (Math.abs(a.x - b.x) < 1) {
      d += "V" + b.y;
      continue;
    }
    const mid = (a.y + b.y) / 2;
    const side = b.x > a.x ? 1 : -1;
    const r = Math.min(10, Math.abs(b.x - a.x) / 2, Math.abs(b.y - a.y) / 2);
    d +=
      "V" + (mid - r) +
      "Q" + a.x + " " + mid + " " + (a.x + side * r) + " " + mid +
      "H" + (b.x - side * r) +
      "Q" + b.x + " " + mid + " " + b.x + " " + (mid + r) +
      "V" + b.y;
  }
  return d;
}

/* Top to bottom: the coordinator centered above the entry steps, parallel
   steps side by side in plan order, a joining step below them. The
   coordinator's lines are drawing only; they are not dependencies.

   "stable" (Project tasks) gives every step the same place whatever its state.
   A step also stands under the steps it waits for. */
export function layoutGraph(plan: Task["plan"], compact = false, stable = false): GraphLayout {
  const size = compact ? COMPACT : ROOMY;
  const cardOf = (node: TaskNode) => (node.state === "skipped" ? size.pill : size.node);
  const sizeOf = (node: TaskNode) => (stable ? size.node : cardOf(node));
  const deps = dependenciesOf(plan);
  const rows = rowsOf(plan);
  const rowOf = new Map<string, number>();
  rows.forEach((row, i) => row.forEach((n) => rowOf.set(n.id, i)));

  const links: { from: string; to: string }[] = [];
  const before = new Map<string, Set<string>>();
  for (const n of rows.flat()) {
    const direct = deps.get(n.id) ?? [];
    before.set(n.id, new Set(direct.flatMap((id) => [id, ...(before.get(id) ?? [])])));
    /* No line where the way already leads through another step. */
    for (const from of direct) if (!direct.some((via) => before.get(via)?.has(from))) links.push({ from, to: n.id });
  }

  /* One lane per long line in each row it passes. In a stable graph the lines
     that leave one step share a lane, so that a large plan stays narrow. */
  const laneOf = (link: { from: string; to: string }) => (stable ? link.from : link.from + ">" + link.to);
  const lanes: string[][] = rows.map(() => []);
  for (const link of links) {
    for (let r = (rowOf.get(link.from) ?? 0) + 1; r < (rowOf.get(link.to) ?? 0); r++) {
      if (!lanes[r]?.includes(laneOf(link))) lanes[r]?.push(laneOf(link));
    }
  }
  const rowWidth = (r: number) =>
    (rows[r] ?? []).reduce((sum, n) => sum + sizeOf(n).w + size.gapX, 0) -
    size.gapX +
    (lanes[r]?.length ?? 0) * (LANE_W + size.gapX);
  const places = stable ? alignRows(rows, lanes, links, size) : null;
  const inner = places ? places.width : Math.max(size.lead.w, ...rows.map((_, r) => rowWidth(r)));
  const width = inner + size.pad * 2;

  /* Row 0 is the coordinator. */
  const heights = [size.lead.h, ...rows.map((row) => Math.max(...row.map((n) => sizeOf(n).h)))];
  const tops: number[] = [];
  let y = size.pad;
  for (const h of heights) {
    tops.push(y);
    y += h + size.gapY;
  }
  const topOf = (row: number) => tops[row] ?? 0;
  const bottomOf = (row: number) => topOf(row) + (heights[row] ?? 0);

  const leadX = places ? size.pad + places.lead - size.lead.w / 2 : (width - size.lead.w) / 2;
  const root: PlacedNode = { id: COORDINATOR_ID, node: null, row: 0, x: leadX, y: topOf(0), ...size.lead };
  const placed: PlacedNode[] = [root];
  const at = new Map<string, PlacedNode>();
  const laneX = new Map<string, number>();
  rows.forEach((row, r) => {
    if (places) {
      for (const node of row) {
        const card = cardOf(node);
        const x = size.pad + (places.nodes.get(node.id) ?? 0) - card.w / 2;
        const p: PlacedNode = { id: node.id, node, row: r + 1, x, y: topOf(r + 1), ...card };
        placed.push(p);
        at.set(node.id, p);
      }
      for (const lane of lanes[r] ?? []) laneX.set(lane + "@" + r, size.pad + (places.lanes.get(lane + "@" + r) ?? 0));
      return;
    }
    let x = (width - rowWidth(r)) / 2;
    for (const node of row) {
      const p: PlacedNode = { id: node.id, node, row: r + 1, x, y: topOf(r + 1), ...sizeOf(node) };
      placed.push(p);
      at.set(node.id, p);
      x += p.w + size.gapX;
    }
    for (const lane of lanes[r] ?? []) {
      laneX.set(lane + "@" + r, x + LANE_W / 2);
      x += LANE_W + size.gapX;
    }
  });

  const begun = plan.nodes.some((n) => n.state !== "pending" && n.state !== "skipped" && n.state !== "unknown");
  const edges: PlacedEdge[] = [];
  const connect = (from: PlacedNode, to: PlacedNode, look: PlacedEdge["look"], key: string) => {
    const x = from.x + from.w / 2;
    /* A pill ends above its taller neighbours: go below the whole row first. */
    const points = [
      { x, y: from.y + from.h },
      { x, y: bottomOf(from.row) },
    ];
    for (let row = from.row + 1; row < to.row; row++) {
      const lane = laneX.get((stable ? from.id : key) + "@" + (row - 1));
      if (lane !== undefined) points.push({ x: lane, y: topOf(row) }, { x: lane, y: bottomOf(row) });
    }
    const tip = { x: to.x + to.w / 2, y: to.y - 2 };
    points.push(tip);
    const open = !from.node || from.node.state === "passed" || from.node.state === "skipped";
    const reached = to.node?.state !== "pending" && to.node?.state !== "unknown";
    edges.push({ id: key, from: from.id, to: to.id, path: elbow(points), tip, look, taken: begun && open && reached });
  };
  for (const node of rows[0] ?? []) {
    const to = at.get(node.id);
    if (to) connect(root, to, "visual", COORDINATOR_ID + ">" + node.id);
  }
  for (const link of links) {
    const from = at.get(link.from);
    const to = at.get(link.to);
    if (!from || !to || from.row >= to.row) continue;
    const state = from.node?.state;
    connect(from, to, state === "passed" ? "passed" : state === "skipped" ? "skipped" : "waiting", link.from + ">" + link.to);
  }
  /* A line the work took lies over a waiting one that shares its way. */
  edges.sort((a, b) => Number(a.taken) - Number(b.taken));

  return { width, height: bottomOf(rows.length) + size.pad, nodes: placed, edges };
}

/* The middle of every step and lane, row by row. Each one wants to stand under
   the middle of what leads to it. Where two want the same place they move apart
   by the same distance. The left edge of the widest row is 0. */
function alignRows(rows: TaskNode[][], lanes: string[][], links: { from: string; to: string }[], size: GraphSizes) {
  const into = new Map<string, string[]>();
  for (const link of links) into.set(link.to, [...(into.get(link.to) ?? []), link.from]);
  const nodes = new Map<string, number>();
  const laneAt = new Map<string, number>();
  let left = -size.lead.w / 2;
  let right = size.lead.w / 2;
  let above = new Map<string, number>();
  rows.forEach((row, r) => {
    const middle = (ids: string[]) => {
      const known = ids.flatMap((id) => above.get(id) ?? []);
      return known.length ? known.reduce((sum, x) => sum + x, 0) / known.length : 0;
    };
    const items = [
      ...row.map((n) => ({ id: n.id, w: size.node.w, lane: false, want: middle(into.get(n.id) ?? []) })),
      ...(lanes[r] ?? []).map((id) => ({ id, w: LANE_W, lane: true, want: middle([id]) })),
    ].sort((a, b) => a.want - b.want);
    const xs: number[] = [];
    items.forEach((item, i) => {
      const before = items[i - 1];
      xs.push(before ? Math.max(item.want, xs[i - 1]! + (before.w + item.w) / 2 + size.gapX) : item.want);
    });
    const shift = items.reduce((sum, item, i) => sum + item.want - xs[i]!, 0) / Math.max(1, items.length);
    above = new Map();
    items.forEach((item, i) => {
      const x = xs[i]! + shift;
      above.set(item.id, x);
      if (item.lane) laneAt.set(item.id + "@" + r, x);
      else nodes.set(item.id, x);
      left = Math.min(left, x - item.w / 2);
      right = Math.max(right, x + item.w / 2);
    });
  });
  const move = (all: Map<string, number>) => new Map(Array.from(all, ([id, x]) => [id, x - left]));
  return { width: right - left, lead: -left, nodes: move(nodes), lanes: move(laneAt) };
}

/* The step an arrow key goes to: the closest one in the next row, or the
   neighbour in this row. */
export function neighbour(layout: GraphLayout, id: string, key: string): string | null {
  const here = layout.nodes.find((n) => n.id === id);
  if (!here) return null;
  const vertical = key === "ArrowDown" || key === "ArrowUp";
  const forward = key === "ArrowDown" || key === "ArrowRight";
  const others = layout.nodes.filter((n) => {
    if (vertical) return forward ? n.row === here.row + 1 : n.row === here.row - 1;
    return n.row === here.row && (forward ? n.x > here.x : n.x < here.x);
  });
  const away = (n: PlacedNode) => Math.abs(n.x + n.w / 2 - (here.x + here.w / 2));
  others.sort((a, b) => away(a) - away(b));
  return others[0]?.id ?? null;
}

/* ------------------------------------------------------------------ */
/* Text                                                                */
/* ------------------------------------------------------------------ */

export function timeAgo(at: string, now = Date.now()): string {
  const ms = Date.parse(at);
  if (!Number.isFinite(ms) || ms <= 0) return "";
  const min = Math.floor(Math.max(0, now - ms) / 60000);
  if (min < 1) return "just now";
  if (min < 60) return min + "m ago";
  const hours = Math.floor(min / 60);
  if (hours < 24) return hours + "h ago";
  const days = Math.floor(hours / 24);
  if (days < 30) return days + "d ago";
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

/* "Today", "Yesterday", or the date. */
export function dayOf(at: string, now = Date.now()): string {
  const date = new Date(at);
  if (Number.isNaN(date.getTime())) return "";
  const today = new Date(now);
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (date.toDateString() === today.toDateString()) return "Today";
  if (date.toDateString() === yesterday.toDateString()) return "Yesterday";
  return date.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

export function clockOf(at: string): string {
  const date = new Date(at);
  return Number.isNaN(date.getTime()) ? "" : date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/* The date and the time, such as "Dec 27, 10:13 AM". */
export function dateTimeOf(at: string): string {
  const ms = Date.parse(at);
  if (!Number.isFinite(ms) || ms <= 0) return "";
  return new Date(ms).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

/* When a run of a step ended and how long it took, or when it started. */
export function attemptTime(attempt: Pick<TaskAttempt, "state" | "started_at" | "ended_at">): string {
  const ended = dateTimeOf(attempt.ended_at);
  if (!ended) {
    const started = dateTimeOf(attempt.started_at);
    return started && "Started " + started;
  }
  const word = attempt.state === "passed" ? "Done" : attempt.state === "canceled" ? "Stopped" : attempt.state === "failed" ? "Failed" : "Ended";
  const took = attemptTook(attempt);
  return word + " " + ended + (took && " · took " + took);
}

export function attemptTook(attempt: Pick<TaskAttempt, "started_at" | "ended_at">): string {
  const ms = Date.parse(attempt.ended_at) - Date.parse(attempt.started_at);
  return dateTimeOf(attempt.started_at) && ms >= 0 ? duration(ms) : "";
}

export const ACTION_LABEL: Record<TaskAction, string> = {
  set_done_when: "Edit list",
  start: "Start work",
  move: "Move",
  revise_plan: "Change plan",
  skip: "Skip step",
  steer: "Send guidance",
  take_over: "Take over",
  give_back: "Give back",
  stop_attempt: "Stop step",
  retry: "Retry step",
  cancel: "Cancel task",
  reopen: "Reopen task",
  request_evidence: "Ask for more proof",
  use_result: "Use this result",
  undo_result: "Undo",
  push_result: "Push",
  edit_plan: "Change step",
  restore_plan: "Restore this plan",
  set_strategy: "Change strategy",
  pause: "Pause",
  resume: "Resume",
  set_priority: "Change priority",
  follow_up: "Follow up",
  keep_workspace: "Keep workspace",
  restore_artifact: "Restore this version",
};

const EVENT_TEXT: Record<string, string> = {
  "task.created": "Created the task",
  "task.started": "Started the task",
  "task.moved": "Moved the task",
  "task.completed": "Finished the task",
  "task.canceling": "Asked the agents to stop",
  "task.canceled": "Canceled the task",
  "task.reopened": "Reopened the task",
  "task.board_migrated": "Moved the task to the new board version",
  "plan.revised": "Changed the plan",
  "node.skipped": "Skipped a step",
  "node.retried": "Tried a step again",
  "node.handoff": "Gave a step to another agent",
  "attempt.started": "Started a step",
  "attempt.completed": "Finished a step",
  "attempt.failed": "A step failed",
  "evidence.collected": "Saved the proof of a step",
  "attempt.stopped": "Stopped a step",
  "attempt.steered": "Sent guidance",
  "attempt.taken_over": "Took over a session",
  "attempt.given_back": "Gave a session back",
  "attempt.uncertain": "Lost track of a step",
  "attempt.reconciled": "Found out how a step ended",
  "attempt.reattached": "Connected to a running step again",
  "resource.queued": "Put a step in the queue",
  "budget.exhausted": "The budget is used up",
  "check.recorded": "Recorded a check",
  "artifact.recorded": "Added a result",
  "decision.requested": "Asked for a decision",
  "decision.resolved": "Resolved a decision",
  "question.asked": "A step asked",
  "question.answered": "Answered a step",
  "question.passed_on": "Left a question to you",
  "task.questions_changed": "Changed who answers questions",
  "git.integrated": "Added the result",
  "git.pushed": "Pushed the result",
  "git.integration_blocked": "Could not add the result",
  "result.combining": "Asked an agent to combine the result with newer changes",
  "result.undone": "Took the result out again",
  "node.reused": "Kept the result of a step",
  "input.rejected": "A step could not work with an input",
  "input.replaced": "A step got a newer input",
  "task.paused": "Paused the task",
  "task.pausing": "Asked the agents to pause",
  "task.resumed": "Resumed the task",
  "task.priority_changed": "Changed the priority",
  "task.strategy_changed": "Changed the strategy",
  "task.keep_workspace": "Changed what happens to the temporary files",
  "task.cleaned": "Removed the temporary files",
  "task.cleanup_partial": "Removed some of the temporary files",
  "artifact.restored": "Restored an earlier version",
  "attempt.fallback": "Went on with another account",
  "attempt.restarted_after_crash": "Started a step again after Lana restarted",
  "attempt.recovered": "Continued a step from its last safe result",
  "step.strategy_changed": "Tries a step in another way",
  "stage.assigned": "Chose who does the work",
  "knowledge.saved": "Saved something for later tasks",
  "knowledge.not_saved": "Saved nothing for later tasks",
};

/* An event without a message still reads as words, with its reason. */
export function eventText(event: { type: string; message: string; detail?: string }): string {
  if (event.message) return event.message;
  const words = event.type.replace(/[._-]+/g, " ").trim();
  const what = EVENT_TEXT[event.type] ?? (words ? words.charAt(0).toUpperCase() + words.slice(1) : "Update");
  return event.detail ? what + ": " + event.detail : what;
}

export interface EventLike {
  type: string;
  message: string;
  detail?: string;
  node_id: string;
  attempt_id?: string;
}

const ANSWER_TEXT: Record<string, string> = {
  "resource.queued": "Put a question in the queue",
  "attempt.started": "Started to read a question",
  "attempt.completed": "Finished reading a question",
  "attempt.failed": "Could not answer a question",
  "attempt.restarted_after_crash": "Read a question again after Lana restarted",
};

function attemptNode(event: EventLike, task: Task): string {
  return task.attempts.find((a) => a.id && a.id === event.attempt_id)?.node_id ?? "";
}

/* The step an event is about. Some events name only the attempt. */
export function eventNode(event: EventLike, task: Task): TaskNode | undefined {
  const id = event.node_id || attemptNode(event, task);
  return id ? task.plan.nodes.find((n) => n.id === id) : undefined;
}

/* Who an event is about: Lana records the runs of a step, but the agent of
   that run did the work. */
export function eventActor(event: EventLike & { actor: string }, task: Task): string {
  const ran = /^attempt\.(started|completed|failed)$/.test(event.type);
  const agent = ran ? task.attempts.find((a) => a.id && a.id === event.attempt_id)?.agent : "";
  return agent || actorName(event.actor, task) || "Lana";
}

/* The lead has a name and a face: those of the coordinator. */
export function actorName(actor: string, task: Task): string {
  return (actor === "The lead" && task.coordinator) || actor;
}

/* What Lana writes down by itself is a log line. A question to the owner and
   the end of the task are news. */
export function isSystemLog(type: string, actor: string): boolean {
  return actor === "Lana" && !/^(decision\.requested|budget\.exhausted|task\.completed)$/.test(type);
}

/* The events worth a line. A step waits in the queue once, however often the
   reason was recorded. */
export function timelineEvents<T extends EventLike & { quiet?: boolean }>(events: T[]): T[] {
  const waiting = new Set<string>();
  return events.filter((event) => {
    if (event.quiet) return false;
    if (event.type !== "resource.queued") {
      waiting.delete(event.node_id);
      return true;
    }
    const again = waiting.has(event.node_id);
    waiting.add(event.node_id);
    return !again;
  });
}

export type ActivityRow = TaskEvent & { phases?: TaskEvent[] };

/* Only the timeline folds review phases. Keep the original events for details,
   and combine a retry only when the reviewer returned no readable verdict. */
export function activityRows(events: TaskEvent[], task: Task): ActivityRow[] {
  const attempts = new Map(task.attempts.map(a => [a.id, a]));
  const reviews = new Set(task.plan.nodes.filter(n => n.kind === "review" || n.role === "reviewer").map(n => n.id));
  const rows = new Map<string, ActivityRow>();
  let retry: ActivityRow | undefined;
  for (const event of timelineEvents(events)) {
    const id = event.attempt_id;
    const attempt = id ? attempts.get(id) : undefined;
    const node = event.node_id || attempt?.node_id;
    const verification = event.type === "question.asked" && node && reviews.has(node);
    const phase = verification || event.type === "review.checks" || event.type === "review.blocked" ||
      (node && reviews.has(node) && /^attempt\.(started|completed|failed)$/.test(event.type));
    if (!id || !phase) {
      rows.set(event.id, event);
      if (event.type.startsWith("decision.") || event.type === "attempt.started") retry = undefined;
      continue;
    }
    const key = "review:" + id;
    const previous = rows.get(key) ?? (event.type === "attempt.started" && node && retry?.node_id === node ? retry : undefined);
    if (previous) rows.delete("review:" + previous.attempt_id);
    const unreadable = event.type === "review.blocked" && attempt?.error?.startsWith("The review could not be read.");
    const current = unreadable ? { ...event, detail: attempt?.error } : event;
    const phases = [...(previous?.phases ?? []), current];
    const retried = phases[0]?.attempt_id !== id;
    const round = !unreadable && event.review_round ? " " + event.review_round : "";
    let message = event.message;
    if (verification) message = "Review asked the lead to check evidence";
    else if (unreadable) message = "Could not read the review";
    else if (event.type === "review.blocked") message = "Review" + round + (event.detail ? " blocked" : " requested changes");
    else if (event.type === "review.checks") message = "Running review checks";
    const row = {
      ...current, phases, node_id: node || "", actor: attempt?.agent || event.actor,
      message, detail: [current.detail, retried && "Retried after an unreadable review"].filter(Boolean).join(" · "),
    };
    rows.set(key, row);
    retry = unreadable ? row : undefined;
  }
  return [...rows.values()];
}

/* The same words with the step named, and the reason on its own line. */
export function eventView(event: EventLike, task: Task, labelOf: LabelOf = asIs): { title: string; detail: string } {
  const node = eventNode(event, task);
  /* The lead reads a question in a run of its own, which is no step of the plan. */
  const answering = !node && !event.message && (event.node_id || attemptNode(event, task)).startsWith("answer_") ? ANSWER_TEXT[event.type] : "";
  const text = answering || eventText({ type: event.type, message: summaryText(event.message) });
  const who = node?.assignee;
  const said = summaryText(event.detail ?? "").replace(/\s*What must the worker do differently\?[\s\S]*$/, "");
  const detail = said ? plainReason(said) : "";
  return {
    title: node && !event.message ? text.replace(/\ba (running )?step\b/i, () => node.title) : text,
    detail: who && said.startsWith(who + " failed ") ? labelOf(who) + detail.slice(who.length) : detail,
  };
}
