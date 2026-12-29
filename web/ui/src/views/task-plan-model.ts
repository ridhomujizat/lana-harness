import { PLAN_IMPACT_LISTS } from "../api/orchestration";
import type {
  NodeState,
  PlanEdit,
  PlanImpact,
  StepProgress,
  StepRef,
  Task,
  TaskArtifact,
  TaskAttempt,
  TaskNode,
  TaskPlan,
  TaskPriority,
  TaskStrategy,
} from "../api/orchestration";
import { COORDINATOR_ID, attemptsOf, dependenciesOf, isReview, nodeLook, plainReason, stepOrder, summaryText } from "./task-model";

/* Spec 99, the Project task graph: the pure rules of groups, plan changes,
   pause and the final report. Only Project tasks use this file. */

/* ------------------------------------------------------------------ */
/* Groups                                                              */
/* ------------------------------------------------------------------ */

/* A plan with more steps than this starts with its groups collapsed. */
export const FLAT_LIMIT = 20;

export interface StepGroup {
  id: string;
  title: string;
  nodes: TaskNode[];
}

const GROUP_PREFIX = "__group__";

export function isGroupId(id: string): boolean {
  return id.startsWith(GROUP_PREFIX);
}

/* The groups of a large plan: by the group the lead named, else by stage. A
   small plan stays flat.

   Two groups can need each other: a Backend step waits for a Design step, which
   waits for an earlier Backend step. One box for each group would then make a
   circle, so a group is cut into parts wherever that would happen. The state of
   a step plays no role, so a live update never moves a step to another group. */
export function stepGroups(plan: TaskPlan, stages: { id: string; name: string }[] = []): StepGroup[] {
  if (plan.nodes.length <= FLAT_LIMIT) return [];
  const names = new Map(stages.map((s) => [s.id, s.name]));
  const nameOf = (n: TaskNode) => n.group || names.get(n.stage_id ?? "") || "";
  const deps = dependenciesOf(plan);
  const parts = new Map<string, { id: string; name: string; nodes: TaskNode[] }[]>();
  const home = new Map<string, string>();
  const after = new Map<string, Set<string>>();
  const reaches = (from: string, targets: Set<string>): boolean => {
    const seen = new Set([from]);
    const queue = [from];
    for (let at = queue.pop(); at !== undefined; at = queue.pop()) {
      for (const next of after.get(at) ?? []) {
        if (targets.has(next)) return true;
        if (seen.has(next)) continue;
        seen.add(next);
        queue.push(next);
      }
    }
    return false;
  };
  for (const node of stepOrder(plan)) {
    const name = nameOf(node);
    const from = (deps.get(node.id) ?? []).map((id) => home.get(id) ?? id);
    let place = node.id;
    if (name) {
      const known = parts.get(name) ?? [];
      parts.set(name, known);
      const last = known.at(-1);
      const others = new Set(from.filter((id) => id !== last?.id));
      if (last && !reaches(last.id, others)) {
        last.nodes.push(node);
        place = last.id;
      } else {
        place = GROUP_PREFIX + name + (known.length ? "#" + (known.length + 1) : "");
        known.push({ id: place, name, nodes: [node] });
      }
    }
    home.set(node.id, place);
    for (const id of from) {
      if (id === place) continue;
      const out = after.get(id) ?? new Set<string>();
      after.set(id, out.add(place));
    }
  }
  const groups = Array.from(parts.values()).flatMap((list) =>
    list.map((p, i) => ({ id: p.id, title: p.name + (i ? " · part " + (i + 1) : ""), nodes: p.nodes }))
  );
  /* One box for the whole plan would only hide it. */
  if (groups.length < 2) return [];
  /* A box around one step says less than the step. */
  return groups.filter((g) => g.nodes.length > 1);
}

/* What a collapsed group must not hide comes first. */
const LOUDEST: NodeState[] = ["needs_input", "failed", "running", "reviewing", "canceling", "queued", "pending", "unknown", "canceled"];

/* A step that waits for an answer counts as such, also when its own state does
   not say so yet. */
export function shownState(task: Task, node: TaskNode): NodeState {
  return task.decisions.some((d) => d.pending && d.node_id === node.id) ? "needs_input" : node.state;
}

export function groupState(task: Task, group: StepGroup): NodeState {
  const states = new Set(group.nodes.map((n) => shownState(task, n)));
  return LOUDEST.find((s) => states.has(s)) ?? (states.has("passed") ? "passed" : "skipped");
}

/* A skipped step is neither done nor left to do. */
export function groupProgress(group: StepGroup): { completed: number; total: number } {
  const steps = group.nodes.filter((n) => n.state !== "skipped");
  return { completed: steps.filter((n) => n.state === "passed").length, total: steps.length };
}

/* "Needs you: Write the tests, 2 working". */
export function groupLine(task: Task, group: StepGroup): string {
  const by = (states: NodeState[]) => group.nodes.filter((n) => states.includes(shownState(task, n)));
  const asks = by(["needs_input"]);
  const failed = by(["failed"]);
  const live = by(["running", "reviewing"]);
  const parts = [
    asks.length === 1 ? "Needs you: " + asks[0]!.title : asks.length ? asks.length + " need you" : "",
    failed.length === 1 ? "Failed: " + failed[0]!.title : failed.length ? failed.length + " failed" : "",
    live.length ? live.length + " working" : "",
  ].filter(Boolean);
  if (parts.length) return parts.join(", ");
  const waiting = by(["pending", "queued"]).length;
  return waiting ? waiting + " waiting" : "Finished";
}

/* The step to look at first when a group opens. */
export function firstStep(task: Task, group: StepGroup): TaskNode | undefined {
  for (const state of LOUDEST) {
    const found = group.nodes.find((n) => shownState(task, n) === state);
    if (found) return found;
  }
  return group.nodes[0];
}

/* The plan as it is drawn: a collapsed group is one box, and a line to or from
   one of its steps goes to that box. */
export function shownPlan(task: Task, groups: StepGroup[], open: ReadonlySet<string>): TaskPlan {
  const closed = groups.filter((g) => !open.has(g.id));
  if (!closed.length) return task.plan;
  const home = new Map(closed.flatMap((g) => g.nodes.map((n) => [n.id, g] as const)));
  const deps = dependenciesOf(task.plan);
  const nodes: TaskNode[] = [];
  const boxes = new Map<string, TaskNode>();
  for (const node of task.plan.nodes) {
    const group = home.get(node.id);
    const id = group?.id ?? node.id;
    let box = boxes.get(id);
    if (!box) {
      box = group ? { ...node, id, title: group.title, state: groupState(task, group), depends_on: [] } : { ...node, depends_on: [] };
      boxes.set(id, box);
      nodes.push(box);
    }
    for (const dep of deps.get(node.id) ?? []) {
      const from = home.get(dep)?.id ?? dep;
      if (from !== id && !box.depends_on.includes(from)) box.depends_on.push(from);
    }
  }
  return { ...task.plan, nodes, edges: [] };
}

/* ------------------------------------------------------------------ */
/* Selection                                                           */
/* ------------------------------------------------------------------ */

export function consumersOf(plan: TaskPlan, id: string): TaskNode[] {
  const deps = dependenciesOf(plan);
  return plan.nodes.filter((n) => deps.get(n.id)?.includes(id));
}

/* Where to go when the open step left the plan: the closest step before it that
   is still there, else the coordinator. */
export function survivor(before: TaskPlan, after: TaskPlan, id: string): string {
  const deps = dependenciesOf(before);
  const left = new Set(after.nodes.map((n) => n.id));
  const seen = new Set([id]);
  const queue = [id];
  for (let at = queue.shift(); at !== undefined; at = queue.shift()) {
    for (const from of deps.get(at) ?? []) {
      if (left.has(from)) return from;
      if (seen.has(from)) continue;
      seen.add(from);
      queue.push(from);
    }
  }
  return COORDINATOR_ID;
}

export function activeSteps(task: Task): TaskNode[] {
  return stepOrder(task.plan).filter((n) => nodeLook(n.state).live);
}

/* ------------------------------------------------------------------ */
/* Plan changes                                                        */
/* ------------------------------------------------------------------ */

export type PlanOp = PlanEdit["op"];

/* What can change about a step. Work that is over keeps its definition; new
   steps can still go next to it. */
export function planOps(task: Task, node: TaskNode): PlanOp[] {
  if (!task.allowed_actions.includes("edit_plan")) return [];
  const over = node.state === "passed" || node.state === "skipped" || node.state === "canceled";
  if (over) return ["add_after", "add_parallel"];
  /* The server never lets go of a review. */
  const review = node.kind === "review" || node.role === "reviewer";
  return [
    "edit", "reassign", "set_dependencies",
    ...(review ? (["add_before"] as const) : (["add_before", "add_after", "add_parallel", "remove"] as const)),
  ];
}

export interface ImpactSection {
  key: string;
  title: string;
  items: string[];
  tone: "" | "warn";
  /* Shown as a count until the owner opens it. */
  quiet: boolean;
}

const IMPACT_TITLE: Record<(typeof PLAN_IMPACT_LISTS)[number], string> = {
  added: "New steps",
  changed: "Steps that change",
  removed: "Steps that go away",
  dependencies: "Steps that wait for other steps than before",
  stopped: "Running work that stops",
  rechecked: "Finished steps that Lana compares again",
  checks: "Approvals and checks that no longer count",
  kept: "Work that stays as it is",
};

export function impactSections(impact: PlanImpact): ImpactSection[] {
  const sections: ImpactSection[] = [];
  if (impact.needs_owner.length) {
    sections.push({ key: "needs_owner", title: "Only you can allow this", items: impact.needs_owner.map(plainReason), tone: "warn", quiet: false });
  }
  for (const key of PLAN_IMPACT_LISTS) {
    if (!impact[key].length) continue;
    sections.push({
      key,
      title: IMPACT_TITLE[key],
      items: impact[key].map((s) => s.title + (s.note ? ": " + s.note : "")),
      tone: key === "stopped" ? "warn" : "",
      quiet: key === "kept",
    });
  }
  return sections;
}

/* Work that only stays as it is is no change. */
export function changesNothing(impact: PlanImpact): boolean {
  return PLAN_IMPACT_LISTS.every((key) => key === "kept" || !impact[key].length);
}

/* What a proposed plan does, from the two plans alone. */
export function planDiff(now: TaskPlan, next: TaskPlan): PlanImpact {
  const ref = (n: TaskNode, note = ""): StepRef => ({ id: n.id, title: n.title, note });
  const old = new Map(now.nodes.map((n) => [n.id, n]));
  const kept = new Set(next.nodes.map((n) => n.id));
  const depsNow = dependenciesOf(now);
  const depsNext = dependenciesOf(next);
  const titles = new Map([...now.nodes, ...next.nodes].map((n) => [n.id, n.title]));
  const same = (a: string[] = [], b: string[] = []) => a.length === b.length && a.every((v) => b.includes(v));
  const changed = next.nodes.filter((n) => {
    const was = old.get(n.id);
    return (
      was &&
      (was.title !== n.title ||
        was.goal !== n.goal ||
        (was.instructions ?? "") !== (n.instructions ?? "") ||
        was.assignee !== n.assignee ||
        !same(was.outputs, n.outputs) ||
        !same(was.acceptance, n.acceptance))
    );
  });
  const removed = now.nodes.filter((n) => !kept.has(n.id));
  const live = (n: TaskNode) => nodeLook(old.get(n.id)?.state ?? "pending").live;
  return {
    added: next.nodes.filter((n) => !old.has(n.id)).map((n) => ref(n)),
    changed: changed.map((n) => ref(n)),
    removed: removed.map((n) => ref(n)),
    dependencies: next.nodes
      .filter((n) => old.has(n.id) && !same(depsNow.get(n.id), depsNext.get(n.id)))
      .map((n) => {
        const after = (depsNext.get(n.id) ?? []).map((id) => titles.get(id) ?? id);
        return ref(n, after.length ? "after " + after.join(", ") : "starts at once");
      }),
    stopped: [...changed, ...removed].filter(live).map((n) => ref(n)),
    rechecked: [],
    checks: [],
    kept: [],
    needs_owner: [],
  };
}

/* ------------------------------------------------------------------ */
/* Pause, priority and strategy                                        */
/* ------------------------------------------------------------------ */

/* The steps whose agent did not confirm the stop yet. */
export function pauseWaiting(task: Task): TaskNode[] {
  return task.plan.nodes.filter((n) => task.attempts.some((a) => a.node_id === n.id && a.open));
}

export function pauseText(task: Task): string {
  if (!task.pause) return "";
  if (task.pause.state === "paused") return "Paused. Nothing runs until you resume it.";
  const waiting = pauseWaiting(task).length;
  if (!waiting) return "Pausing. Nothing new starts.";
  return "Pausing. Waiting for " + waiting + (waiting === 1 ? " step" : " steps") + " to confirm.";
}

export const PRIORITIES: { value: TaskPriority; label: string; hint: string }[] = [
  { value: "high", label: "High", hint: "Gets the next free place first. Running work goes on." },
  { value: "normal", label: "Normal", hint: "" },
  { value: "low", label: "Low", hint: "Waits for other tasks, but still gets its turn." },
];

export const STRATEGIES: { value: TaskStrategy; label: string; hint: string }[] = [
  { value: "auto", label: "Auto", hint: "The lead decides how many agents the work needs." },
  { value: "single", label: "Single", hint: "One agent does the work, one step at a time." },
  { value: "swarm", label: "Swarm", hint: "Several agents work at the same time." },
];

export function strategyText(task: Pick<Task, "strategy" | "workers" | "workers_exact">): string {
  const name = STRATEGIES.find((s) => s.value === task.strategy)?.label ?? "Auto";
  if (!task.workers) return name;
  return name + ", " + (task.workers_exact ? "exactly " : "at most ") + task.workers + (task.workers === 1 ? " worker" : " workers");
}

/* ------------------------------------------------------------------ */
/* One step                                                            */
/* ------------------------------------------------------------------ */

/* Only what was counted. A share in percent would be made up. */
export function progressWords(progress: StepProgress): string {
  return progress.done + " of " + progress.total + (progress.unit ? " " + progress.unit : "");
}

export function stepProgress(task: Task, node: TaskNode): StepProgress | undefined {
  return nodeLook(node.state).live ? attemptsOf(task, node.id)[0]?.progress : undefined;
}

const ERROR_TEXT: Record<string, string> = {
  output_missing: "A result it named was not there",
  invalid_input: "It could not work with an input",
  out_of_scope: "It changed files outside this step",
  verification_failed: "The check of its result failed",
  quota_exhausted: "The agent has no quota left",
  connection_lost: "The connection to the agent was lost",
  timeout: "It took too long",
  run_time_limit: "It ran longer than one step may",
  interrupted: "It was interrupted",
  uncertain: "It is not known how it ended",
  worker_failed: "The agent could not finish the work",
};

export function errorText(code: string): string {
  const words = code.replace(/_/g, " ");
  return ERROR_TEXT[code] ?? words.charAt(0).toUpperCase() + words.slice(1);
}

/* Why the last run of a step failed. */
export function failureText(attempt: TaskAttempt | undefined): string {
  if (!attempt || attempt.state === "passed") return "";
  const code = attempt.error_code ? errorText(attempt.error_code) : "";
  const why = plainReason(summaryText(attempt.result?.reason || attempt.error || ""));
  return code && why && why !== code ? code + ". " + why : code || why;
}

/* "sha256:9f2c1e07ab…" is enough to compare as "9f2c1e0". */
export function shortDigest(digest: string): string {
  return digest.slice(digest.indexOf(":") + 1).slice(0, 7);
}

/* Older versions of one result, newest first. */
/* The owner's own file from before the task counts as the first version. */
export function earlierVersions(task: Task, item: TaskArtifact): TaskArtifact[] {
  const same = (a: TaskArtifact) =>
    a.kind === "original" ? Boolean(a.path) && a.path === item.path : a.node_id === item.node_id && (a.name || a.title) === (item.name || item.title);
  return (task.artifact_history ?? [])
    .filter((a) => !a.current && a.id !== item.id && same(a))
    .sort((a, b) => (b.version ?? 0) - (a.version ?? 0));
}

export function versionName(item: TaskArtifact): string {
  const name = item.name || item.title;
  return item.kind === "original" ? "your own " + name : "version " + (item.version || "unknown") + " of " + name;
}

/* The types that serveAgentFile in web/orchestration_evidence.go opens in the
 * browser. A page or an SVG can run code, so it is only a download. */
const PREVIEW = /\.(pdf|png|jpe?g|gif|webp|mp4|webm|mov|mp3|wav|m4a|txt|md|csv|json|log)$/i;

export function canPreview(item: TaskArtifact): boolean {
  return PREVIEW.test(item.path || item.name || item.title);
}

/* ------------------------------------------------------------------ */
/* The final report                                                    */
/* ------------------------------------------------------------------ */

export interface Report {
  summary: string;
  /* What Lana confirmed, as short facts. */
  facts: string[];
}

export function finalReport(task: Task, labelOf: (name: string) => string): Report {
  const order = stepOrder(task.plan).filter((n) => n.state === "passed");
  /* The last step that made something says what the whole task delivered. */
  const last = order.filter((n) => !isReview(n) && n.kind !== "plan").at(-1);
  const run = last ? attemptsOf(task, last.id).find((a) => a.state === "passed") : undefined;
  const summary = (summaryText(task.outcome) || run?.result?.summary || summaryText(run?.summary ?? "")).trim();
  const facts: string[] = [];
  const goals = task.done_when ?? [];
  if (goals.length) facts.push(goals.filter((i) => i.status === "met").length + " of " + goals.length + " results met");
  const accepted = goals.filter((i) => i.status === "accepted").length;
  if (accepted) facts.push(accepted + " accepted by you");
  const passed = task.checks.filter((c) => c.state === "passed").length;
  if (passed) facts.push(passed + (passed === 1 ? " check passed" : " checks passed"));
  const reviewers = Array.from(new Set(order.filter(isReview).map((n) => n.assignee).filter(Boolean)));
  if (reviewers.length) facts.push("Reviewed by " + reviewers.map(labelOf).join(" and "));
  if (task.usage) facts.push("Used " + task.usage);
  return { summary, facts };
}

export function followUpsOf(tasks: Task[], id: string): Task[] {
  return tasks.filter((t) => t.follow_up_of === id).sort((a, b) => a.created_at.localeCompare(b.created_at));
}
