import { doneChangeTitle, doneItems, reviewFields, type DoneInput, type DoneItem, type ProofKind, type ReviewFields } from "./done-when";
import { ApiError, queryString, request } from "./client";
import { devicePath } from "./devices";

/* Spec 99: project tasks and agent orchestration. The same task routes exist
   under a project and under a Workbench space; the scope picks the base. Every
   reply is normalized here, so the views never meet a missing list. */

export type TaskScope =
  | { kind: "project"; id: string; device?: string }
  | { kind: "workbench"; spaceId: string; device?: string };

export const TASK_STATES = [
  "todo",
  "queued",
  "running",
  "reviewing",
  "needs_input",
  "canceling",
  "canceled",
  "failed",
  "done",
] as const;
/* "unknown" is a state this version of the UI does not know. */
export type TaskState = (typeof TASK_STATES)[number] | "unknown";

export const NODE_STATES = [
  "pending",
  "queued",
  "running",
  "reviewing",
  "needs_input",
  "passed",
  "skipped",
  "failed",
  "canceling",
  "canceled",
] as const;
export type NodeState = (typeof NODE_STATES)[number] | "unknown";

export const TASK_ACTIONS = [
  "start",
  "move",
  "revise_plan",
  "set_done_when",
  "skip",
  "steer",
  "take_over",
  "give_back",
  "stop_attempt",
  "retry",
  "cancel",
  "reopen",
  "request_evidence",
  "use_result",
  "undo_result",
  "push_result",
  /* Project tasks only. */
  "edit_plan",
  "restore_plan",
  "set_strategy",
  "pause",
  "resume",
  "set_priority",
  "follow_up",
  "keep_workspace",
  "restore_artifact",
] as const;
export type TaskAction = (typeof TASK_ACTIONS)[number];

export type Autonomy = "ask_first" | "auto" | "full_auto";

/* Who answers a worker that stops with a question. auto: the lead, and the
   owner when the approval mode is Ask first. */
export type QuestionMode = "auto" | "lead" | "owner";

export type TaskPriority = "high" | "normal" | "low";
export type TaskStrategy = "auto" | "single" | "swarm";

/* Measured progress of a run, such as 12 of 40 scenes. */
export interface StepProgress {
  done: number;
  total: number;
  unit: string;
}

/* One version of an output or contract that a run worked from. */
export interface ConsumedInput {
  name: string;
  producer_node: string;
  artifact_id: string;
  version: number;
  /* Empty means unknown, never unchanged. */
  digest: string;
}

/* What a worker reported. Its checks are its own claim, not a passed gate. */
export interface StepResult {
  outcome: string;
  summary: string;
  reason: string;
  checks: { name: string; status: string; detail: string }[];
  input_problem?: { name: string; version: number; reason: string; evidence: string };
}

export interface TaskNode {
  id: string;
  title: string;
  state: NodeState;
  assignee: string;
  /* Id of the laptop that runs the step. */
  device?: string;
  role: string;
  reason: string;
  goal: string;
  /* What the agent is running right now, for example "go test ./...". */
  activity: string;
  depends_on: string[];
  inputs: string[];
  outputs: string[];
  acceptance: string[];
  /* The fields below come with Project tasks of a newer daemon. */
  kind?: string;
  stage_id?: string;
  /* A view of related steps. It adds no work and no dependency. */
  group?: string;
  instructions?: string;
  /* The names of the shared agreements this step works from. */
  contracts?: string[];
  /* What the current run reuses, and why the step runs again. */
  recovery?: string;
}

export interface TaskEdge {
  from: string;
  to: string;
}

export interface AttemptMetrics {
  turns: number;
  tools: number;
  reads: number;
  unique_reads: number;
  edits: number;
  commands: number;
  repeated_reads: number;
  files: number;
  context_tokens: number;
  wait_ms: number;
  wait_rounds: number;
  tool_ms: number;
  estimated_model_ms: number;
  check_ms: number;
  checks: number;
  reused_checks: number;
  stalled_turns: number;
  phase: string;
  warning: string;
  last_progress_at: string;
}

export interface TaskAttempt {
  metrics?: AttemptMetrics;
  id: string;
  node_id: string;
  sequence: number;
  state: NodeState;
  agent: string;
  provider: string;
  model: string;
  effort?: string;
  account: string;
  device: string;
  /* What Lana chose by itself: model, effort, account or device. */
  auto?: string[];
  /* Its calls cost money, apart from a plan. */
  paid?: boolean;
  /* It stopped without quota; when the quota is back. */
  quota_back?: string;
  /* Why the lead picked this assignment. */
  reason: string;
  session_id: string;
  session_kind: string;
  input_owner: string;
  worktree: string;
  branch: string;
  usage: string;
  /* What the agent said it did, once it ended. */
  summary?: string;
  started_at: string;
  ended_at: string;
  /* null: the server did not narrow the actions for this attempt. */
  allowed_actions: TaskAction[] | null;
  /* The daemon does not know yet that this run stopped. */
  open?: boolean;
  /* Only what the worker measured. */
  progress?: StepProgress;
  inputs?: ConsumedInput[];
  result?: StepResult;
  error_code?: string;
  error?: string;
  recovery?: string;
}

export interface DecisionChoice {
  id: string;
  label: string;
  detail: string;
}

export interface TaskDecision {
  done_when?: DoneItem[];
  open_item_ids: string[];
  id: string;
  title: string;
  reason: string;
  affects: string;
  kind: string;
  action: string;
  node_id: string;
  candidate: string;
  uncommitted_files: number;
  /* When Lana continues by itself, for an agent without quota. */
  resume_at?: string;
  pending: boolean;
  choices: DecisionChoice[];
  response: string;
  actor: string;
  at: string;
  /* stage_assignment: the stages that no agent may work in yet. */
  missing?: MissingAssignment[];
  /* plan_change: the plan that the lead proposes. */
  plan?: TaskPlan;
}

export interface MissingAssignment {
  stage_id: string;
  stage_name: string;
  role: StageRole;
  node_ids: string[];
}

export interface StageAssignment {
  stage_id: string;
  role: StageRole;
  choice_id: string;
  /* Also for later tasks; else for this task only. */
  persist: boolean;
  /* The owner saw that each call of this agent costs money. */
  paid?: boolean;
}

export interface TaskPlan {
  revision: number;
  nodes: TaskNode[];
  edges: TaskEdge[];
}

export interface TaskCheck {
  review_feedback?: boolean;
  id: string;
  title: string;
  state: "passed" | "failed" | "running" | "pending";
  node_id: string;
  attempt_id: string;
  /* The check no longer counts because the work changed. */
  invalidated: boolean;
  detail: string;
  candidate: string;
  reviewer: string;
}

export interface TaskArtifact {
  id: string;
  name?: string;
  title: string;
  kind: string;
  node_id: string;
  detail: string;
  attempt_id?: string;
  version?: number;
  digest?: string;
  /* verified: Lana saw the file. reported: only the worker says so. */
  validation?: "verified" | "reported" | "";
  path?: string;
  /* false: a newer version replaced it. */
  current?: boolean;
  /* Lana knows this exact file, so it can open it. */
  stored?: boolean;
  at?: string;
}

export const PROOF_KINDS = ["text", "image", "video", "file", "link"] as const;
export type EvidenceKind = typeof PROOF_KINDS[number];

export interface EvidenceRequest {
  id?: string;
  kind: EvidenceKind;
  description: string;
  node_id?: string;
  required: boolean;
  source?: "owner" | "agent" | "default";
}

export interface Evidence {
  id: string;
  request_id?: string;
  kind: EvidenceKind;
  title: string;
  node_id?: string;
  attempt_id?: string;
  candidate_ref?: string;
  media_type?: string;
  size?: number;
  sha256?: string;
  origin: "agent" | "runtime" | "owner";
  producer?: string;
  status: "valid" | "outdated" | "waived";
  created_at?: string;
  url?: string;
  excerpt?: string;
}

/* Preserve absence on older servers, including on a settings round trip. */
function proofList<T extends EvidenceRequest | Evidence>(value: unknown): T[] | undefined {
  return Array.isArray(value) ? value.filter((item) => PROOF_KINDS.includes(item?.kind)) : undefined;
}

export function evidenceURL(scope: TaskScope, taskId: string, item: Evidence, download = false): string {
  if (item.kind === "link") {
    try {
      const target = new URL(item.url ?? "");
      return ["https:", "http:"].includes(target.protocol) ? target.href : "";
    } catch {
      return "";
    }
  }
  return taskPath(scope, taskId) + "/evidence/" + enc(item.id) + (download ? "?download=1" : "");
}

/* The address of a stored result, or "" when Lana holds no file of it. */
export function artifactURL(scope: TaskScope, taskId: string, item: TaskArtifact, download = false): string {
  if (!item.stored || !item.id) return "";
  return taskPath(scope, taskId) + "/artifacts/" + enc(item.id) + (download ? "?download=1" : "");
}

export interface TaskPause {
  /* pausing: some agents did not confirm the stop yet. */
  state: "pausing" | "paused";
  by: string;
  reason: string;
  at: string;
}

/* One entry of the plan history: what made this version. */
export interface PlanChange {
  revision: number;
  actor: string;
  reason: string;
  summary: string;
  /* The version it went back to, or 0. */
  restored: number;
  at: string;
}

export interface Task extends ReviewFields {
  recovering?: boolean;
  evidence_requests?: EvidenceRequest[];
  evidence?: Evidence[];
  id: string;
  /* Stable human key per project or space, such as "NL-1". */
  key: string;
  title: string;
  brief: string;
  state: TaskState;
  reason: string;
  outcome: string;
  stage_id: string;
  revision: number;
  board_id: string;
  source_session_id: string;
  parent_id: string;
  coordinator: string;
  autonomy: string;
  /* Empty: the setting of the project or space counts. */
  questions?: QuestionMode | "";
  candidate_worktree: string;
  candidate_branch: string;
  candidate_ref: string;
  /* The project folder, and where the result of a finished task is. */
  workspace: string;
  result_place: "" | "project" | "branch";
  /* The parts of a result in a folder that holds many repositories. */
  result_repos: { repo: string; branch: string; files: string[] }[];
  /* The branches Lana pushed for this task. */
  pushed: { repo: string; remote: string; branch: string; url: string; pull_request: boolean; current: boolean }[];
  changed_files: string[];
  changed_added?: number;
  changed_deleted?: number;
  plan: TaskPlan;
  attempts: TaskAttempt[];
  decisions: TaskDecision[];
  checks: TaskCheck[];
  artifacts: TaskArtifact[];
  allowed_actions: TaskAction[];
  progress: { completed: number; total: number };
  created_at: string;
  updated_at: string;
  /* The fields below come with Project tasks of a newer daemon. */
  pause?: TaskPause;
  priority?: TaskPriority;
  strategy?: TaskStrategy;
  /* The most workers at once, or exactly that many; 0 leaves it to Lana. */
  workers?: number;
  workers_exact?: boolean;
  /* The Done task that this one continues. */
  follow_up_of?: string;
  plan_history?: PlanChange[];
  /* Every version of the results, also the replaced ones. */
  artifact_history?: TaskArtifact[];
  done_at?: string;
  keep_workspace?: boolean;
  /* When the temporary files were removed. */
  cleaned_at?: string;
  /* What all runs used together, or "". */
  usage?: string;
}

export interface TaskEvent {
  id: string;
  cursor: number;
  type: string;
  task_id: string;
  node_id: string;
  /* Some events name only the attempt, which belongs to one step. */
  attempt_id?: string;
  review_round?: number;
  actor: string;
  message: string;
  /* Why it happened, when the server recorded a reason. */
  detail?: string;
  /* Bookkeeping that tells the owner nothing. */
  quiet?: boolean;
  at: string;
}

/* "lead" is the coordinator role on the wire. */
export type StageRole = "lead" | "worker" | "reviewer";

export interface AccountBinding {
  mode: "auto" | "pinned";
  device_id?: string;
  ref?: string;
}

export interface AgentChoice {
  id: string;
  profile_id: string;
  provider_id?: string;
  model_id?: string;
  /* The reasoning effort of that model; the model's own level when empty. */
  effort?: string;
  account: AccountBinding;
  device_id?: string;
  use_for: string;
}

export interface StagePolicy {
  stage_id: string;
  role: StageRole;
  mode: "lead_chooses" | "fixed";
  fixed_choice_id?: string;
  choices: AgentChoice[];
}

export interface BoardStage {
  evidence_requests?: EvidenceRequest[];
  id: string;
  name: string;
  /* A task whose request contains these words skips the stage. */
  skip_when: string;
  /* The names of what must pass before a task leaves the stage. */
  gates: string[];
  /* The stage as the server sent it, so nothing this editor does not know
     (kind, skills, gate details) is lost when it goes back. */
  extra: Record<string, unknown>;
  /* Default Done when items for each task in this stage (REQ-OR-40). */
  done_when?: DoneWhenItem[];
}

export interface Board {
  evidence_requests?: EvidenceRequest[];
  id: string;
  name: string;
  revision: number;
  version: number;
  is_default: boolean;
  /* An imported board stays off until the owner enables it. */
  enabled: boolean;
  stages: BoardStage[];
  policies: StagePolicy[];
}

export interface BoardDraft {
  evidence_requests?: EvidenceRequest[];
  name: string;
  enabled: boolean;
  stages: BoardStage[];
  policies: StagePolicy[];
}

export interface Impact {
  preview_id: string;
  summary: string;
  consequences: string[];
  /* The change is refused while these are open. */
  blockers: string[];
  permissions: string[];
  tasks: { id: string; title: string; stage_id: string }[];
  removed_stages: { id: string; name: string }[];
  /* What a plan change does to the steps. */
  plan?: PlanImpact;
}

export interface StepRef {
  id: string;
  title: string;
  note: string;
}

export const PLAN_IMPACT_LISTS = ["added", "changed", "removed", "dependencies", "stopped", "rechecked", "checks", "kept"] as const;

export type PlanImpact = Record<(typeof PLAN_IMPACT_LISTS)[number], StepRef[]> & {
  /* Why only the owner can apply this. */
  needs_owner: string[];
};

export interface ChoiceModel {
  provider_id: string;
  model_id: string;
  label: string;
  /* The reasoning effort levels of the model; none when it has no levels. */
  efforts?: string[];
  default_effort?: string;
}

export interface ChoiceAccount {
  device_id: string;
  ref: string;
  label: string;
  available: boolean;
  reason: string;
  in_pool?: boolean;
  /* Each call costs money. Auto never uses it. */
  paid?: boolean;
  reset_at?: string;
}

/* A linked laptop that is online, as one agent sees it. */
export interface ChoiceLaptop {
  id: string;
  name: string;
  /* Why this agent cannot run there at all. */
  reason: string;
  /* Why it cannot change files there. */
  work_reason: string;
}

/* One authorized agent or tool profile the owner may put in a stage. */
export interface ProfileChoice {
  profile_id: string;
  name: string;
  kind: "agent" | "tool";
  executor: string;
  roles: string[];
  models: ChoiceModel[];
  accounts: ChoiceAccount[];
  auto_account: boolean;
  available: boolean;
  reason: string;
  /* Why this agent cannot change files on this laptop. */
  cannot_work?: string;
  laptops?: ChoiceLaptop[];
  /* Each call costs money: its model is paid by use. */
  paid?: boolean;
}

export interface AssignmentPreview {
  choice_id: string;
  reason: string;
  available: boolean;
  alternatives: { choice_id: string; reason: string; available: boolean }[];
}

export interface OrchestrationProfile {
  id: string;
  name: string;
  /* The tool or agent that runs this profile, for example "codex". */
  executor: string;
  /* The Lana agent of a native agent profile. */
  agent_name: string;
}

/* A schedule or another automatic start of a task. */
export interface TaskTrigger {
  id: string;
  name: string;
  kind: string;
  enabled: boolean;
  cron: string;
  run_at: string;
  /* The whole trigger: a change is saved by sending it back. */
  extra: Record<string, unknown>;
}

export interface OrchestrationSettings {
  evidence_requests?: EvidenceRequest[];
  revision: number;
  autonomy: Autonomy;
  questions: QuestionMode;
  /* The profiles that lead and check a task when nothing else names one. */
  coordinator: string;
  reviewer: string;
  /* The steps of a task without a board, and who can work at each. Only a
     Workbench space has them; a project keeps them in its boards. */
  stages: BoardStage[];
  policies: StagePolicy[];
  limits: Record<string, number | null>;
  /* Stop a task when its cost cannot be measured. */
  hard_budget: boolean;
  git: Record<string, string | boolean>;
  profiles: OrchestrationProfile[];
  /* Where each group comes from, for example limits: "chat". */
  sources: Record<string, string>;
  /* Default Done when items for each task of a Workbench space. */
  done_when?: DoneWhenItem[];
}

/* A default Done when item: one result with one way to check it. Test is
   "command", Proof "evidence", Review "review" and You "owner". */
export type DoneWhenKind = "command" | "evidence" | "review" | "owner";

export interface DoneWhenItem {
  id: string;
  text: string;
  kind: DoneWhenKind;
  /* Only for a Test; empty lets the lead choose the command. */
  command: string;
  /* Only for Proof without a request: what the owner will show. */
  evidence_kind?: ProofKind;
  /* The item as the server sent it, so unknown fields go back. */
  extra: Record<string, unknown>;
}

/* Tolerant readers */

type Json = Record<string, unknown>;

function rec(value: unknown): Json {
  return typeof value === "object" && value !== null && !Array.isArray(value) ? (value as Json) : {};
}

function list(value: unknown): unknown[] {
  return Array.isArray(value) ? value : [];
}

function str(...values: unknown[]): string {
  for (const value of values) {
    if (typeof value === "string" && value) return value;
    if (typeof value === "number" && Number.isFinite(value)) return String(value);
  }
  return "";
}

function num(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

/* A list of plain strings, or of objects that carry a readable field. */
function texts(value: unknown): string[] {
  return list(value)
    .map((item) => {
      if (typeof item === "string") return item;
      const r = rec(item);
      return str(r.message, r.title, r.name, r.reason, r.id);
    })
    .filter(Boolean);
}

function actionsOf(value: unknown): TaskAction[] {
  return list(value).filter((v): v is TaskAction => (TASK_ACTIONS as readonly unknown[]).includes(v));
}

function taskState(value: unknown): TaskState {
  return (TASK_STATES as readonly unknown[]).includes(value) ? (value as TaskState) : "unknown";
}

function nodeState(value: unknown): NodeState {
  return (NODE_STATES as readonly unknown[]).includes(value) ? (value as NodeState) : "unknown";
}

function normalizeNode(value: unknown): TaskNode {
  const r = rec(value);
  return {
    id: str(r.id),
    title: str(r.title, r.goal, r.id),
    state: nodeState(r.state),
    assignee: str(r.assignee),
    device: str(r.device_id),
    role: str(r.role),
    reason: str(r.reason),
    goal: str(r.goal),
    activity: str(r.activity, r.running_tool, r.tool),
    depends_on: list(r.depends_on).filter((v): v is string => typeof v === "string"),
    inputs: texts(r.inputs),
    outputs: texts(r.expected_outputs),
    acceptance: texts(r.acceptance_criteria),
    kind: str(r.kind),
    stage_id: str(r.stage_id),
    group: str(r.group).trim(),
    instructions: str(r.instructions),
    contracts: texts(r.contracts),
    recovery: str(r.recovery),
  };
}

function progressOf(value: unknown): StepProgress | undefined {
  const r = rec(value);
  const total = num(r.total);
  /* Without a total nothing was measured that a bar could show. */
  if (total <= 0) return undefined;
  return { done: Math.min(total, Math.max(0, num(r.done))), total, unit: str(r.unit) };
}

function resultOf(value: unknown): StepResult | undefined {
  const r = rec(value);
  if (!str(r.outcome)) return undefined;
  const problem = rec(r.input_problem);
  return {
    outcome: str(r.outcome),
    summary: str(r.summary),
    reason: str(r.reason),
    checks: list(r.checks).map(rec).map((c) => ({ name: str(c.name), status: str(c.status), detail: str(c.detail) })).filter((c) => c.name),
    ...(str(problem.name, problem.reason)
      ? { input_problem: { name: str(problem.name), version: num(problem.version), reason: str(problem.reason), evidence: str(problem.evidence) } }
      : {}),
  };
}

/* A run whose end Lana did not see yet. Only these hold a pause open. */
const OPEN_ATTEMPT = ["queued", "starting", "running", "reviewing", "canceling", "uncertain"];

/* An attempt has its own words for the states a step also knows. */
function attemptState(value: unknown): NodeState {
  if (value === "completed") return "passed";
  if (value === "superseded") return "canceled";
  if (value === "uncertain") return "needs_input";
  return nodeState(value);
}

/* A Lana agent is "lana-rina" as a profile and "rina" as an agent. */
function agentOf(profile: string): string {
  return profile.startsWith("lana-") ? profile.slice(5) : profile;
}

function actorOf(value: unknown): string {
  const actor = str(value);
  const kind = actor.split(":")[0] ?? "";
  if (kind === "owner") return "You";
  if (kind === "system") return "Lana";
  if (kind === "scheduler" || kind === "trigger") return "Schedule";
  if (kind === "peer") return "Linked laptop";
  if (kind === "lead") return "The lead";
  return actor;
}

function usageText(value: unknown): string {
  if (typeof value === "string") return value;
  const r = rec(value);
  const parts: string[] = [];
  const tokens = num(r.input_tokens) + num(r.output_tokens);
  if (tokens > 0) parts.push(tokens.toLocaleString("en-US") + " tokens");
  const cost = num(r.cost_usd);
  if (cost > 0) parts.push("$" + cost.toFixed(2));
  return parts.join(", ");
}

/* Some tools report nothing: then the sum is only the least that was used. */
function taskUsage(value: unknown): string {
  const known = usageText(value);
  return known && num(rec(value).unknown) > 0 ? "at least " + known : known;
}

function metricsOf(value: unknown): AttemptMetrics | undefined {
  const m = rec(value);
  if (!Object.keys(m).length) return undefined;
  return {
    turns: num(m.turns),
    tools: num(m.tools),
    reads: num(m.reads),
    unique_reads: num(m.unique_reads),
    edits: num(m.edits),
    commands: num(m.commands),
    repeated_reads: num(m.repeated_reads),
    files: num(m.files),
    context_tokens: num(m.context_tokens),
    wait_ms: num(m.wait_ms),
    wait_rounds: num(m.wait_rounds),
    tool_ms: num(m.tool_ms),
    estimated_model_ms: num(m.estimated_model_ms),
    check_ms: num(m.check_ms),
    checks: num(m.checks),
    reused_checks: num(m.reused_checks),
    stalled_turns: num(m.stalled_turns),
    phase: str(m.phase),
    warning: str(m.warning),
    last_progress_at: str(m.last_progress_at),
  };
}

function normalizeAttempt(value: unknown): TaskAttempt {
  const r = rec(value);
  const profile = str(r.agent, r.profile_id, r.executor);
  return {
    id: str(r.id),
    node_id: str(r.node_id),
    sequence: num(r.sequence, 1),
    state: attemptState(r.state),
    agent: r.executor === "lana" ? agentOf(profile) : r.executor === "owner" ? "You" : profile,
    provider: str(r.provider, r.provider_id),
    model: str(r.model, r.model_id),
    effort: str(r.effort),
    account: str(r.account_label),
    device: str(r.device_name, r.device_id),
    auto: texts(r.auto),
    paid: r.paid === true,
    quota_back: str(r.quota_back),
    reason: str(r.assignment_reason, r.reason),
    session_id: str(r.external_session_id, r.session_id),
    /* Coding tools run in Workbench terminals, Lana agents in chats. */
    session_kind: str(r.session_kind, r.executor === "lana" ? "chat" : r.executor ? "workbench" : ""),
    input_owner: str(r.input_owner),
    worktree: str(r.worktree_path, r.worktree, r.workspace),
    branch: str(r.branch, r.worktree_branch),
    usage: usageText(r.usage),
    summary: str(r.summary),
    started_at: str(r.started_at),
    ended_at: str(r.ended_at),
    allowed_actions: Array.isArray(r.allowed_actions) ? actionsOf(r.allowed_actions) : null,
    open: OPEN_ATTEMPT.includes(str(r.state)) && !str(r.ended_at),
    metrics: metricsOf(r.metrics),
    progress: progressOf(r.progress ?? rec(r.result).progress),
    inputs: list(r.inputs).map(rec).map((i) => ({
      name: str(i.name),
      producer_node: str(i.producer_node),
      artifact_id: str(i.artifact_id),
      version: num(i.version),
      digest: str(i.digest),
    })),
    result: resultOf(r.result),
    error_code: str(r.error_code),
    error: str(r.error),
    recovery: str(r.recovery),
  };
}

/* The server names decisions and answers with codes. */
const DECISION_TITLE: Record<string, string> = {
  approve_plan: "Approve the plan",
  review_not_converging: "Review needs your decision",
  owner_takeover: "You took over this work",
  done_when_change: "Change the Done when list?",
  done_when_owner: "Confirm these results",
  confirm_disposition: "No step applies to this task",
  increase_budget_or_stop: "The budget is used up",
  reassign_step: "No agent can do this step",
  resolve_unavailable_tool: "The agent for this step is not available",
  reconcile_uncertain_effect: "Check what the last attempt did",
  reconcile_before_retry: "Check what the last attempt did",
  reconcile_after_restart: "Check what the last attempt did",
  approve_gate: "Approve the result",
  step_stopped: "This step is stopped",
  resolve_failure: "A step failed again",
  quota_reached: "An agent has no quota left",
  dependency_lost: "The task before this one is gone",
  propose_done_when: "Change the Done when list?",
  review_unclear: "The review gave no result",
  resolve_review_verdict: "The review gave no clear result",
  resolve_review_rejection: "The review asked for changes",
  resolve_restart_interruption: "Lana restarted during this step",
  resolve_git_integration: "The result could not be added",
  use_result: "Result is ready",
  push_result: "Push the result?",
  push_failed: "The result is not on the remote yet",
  save_owner_changes: "You have unsaved changes",
  resolve_result_conflict: "You and the agents changed the same lines",
  resolve_candidate_conflict: "Two steps changed the same lines",
  resume_after_sign_in: "Sign in to continue",
  worker_question: "A step has a question",
  verify_candidate: "Review needs evidence",
  review_repair: "Review needs a repair plan",
  stage_assignment: "Who does this work?",
  plan_change: "Change the plan?",
  allow_external: "Act outside the project?",
  resolve_input: "A step got an input it cannot use",
};

const CHOICE_LABEL: Record<string, string> = {
  approve: "Approve",
  reject: "Request changes",
  retry: "Try again",
  continue: "Continue",
  wait: "Wait",
  sign_in: "I signed in",
  cancel: "Cancel task",
  close: "Close the task",
  revise_plan: "Change the plan",
  accept: "Accept as it is",
  take_over: "Take over",
  give_back: "Give back",
  waive: "Continue without it",
  save: "Save mine and add the result",
  keep: "Not now",
  repair: "Let an agent combine them",
};

/* What a choice means for one kind of decision. */
const KIND_CHOICE: Record<string, Record<string, string>> = {
  result_approval: { approve: "Use this result", reject: "Ask for changes" },
  push_approval: { approve: "Push" },
  quota: { retry: "Try now" },
  step_stopped: { retry: "Continue", reject: "Change something" },
  plan_change: { approve: "Approve change", reject: "Keep the plan" },
  publish_approval: { approve: "Allow this step" },
  reconcile_uncertain: { approve: "It happened, go on", retry: "Do it again" },
};

function roleOf(value: unknown): StageRole {
  const role = str(value);
  return role === "coordinator" || role === "lead" ? "lead" : role === "reviewer" ? "reviewer" : "worker";
}

function normalizeDecision(value: unknown): TaskDecision {
  const r = rec(value);
  const response = str(r.resolution, r.response);
  const state = str(r.status, r.state);
  return {
    id: str(r.id),
    title: str(r.title, r.kind === "stage_assignment" || r.kind === "plan_change" ? DECISION_TITLE[r.kind] : "", /^.+? has no quota left/.exec(r.kind === "quota" ? str(r.reason) : "")?.[0], DECISION_TITLE[str(r.action, r.kind)], r.action === "evidence_missing" ? "Proof is missing" : r.action, "Decision needed"),
    reason: str(r.reason),
    affects: str(r.affected_output, r.affects),
    kind: r.action === "review_not_converging" || r.action === "done_when_change" || r.action === "done_when_owner" || r.action === "evidence_missing"
      ? r.action : str(r.kind, r.type, r.action),
    action: str(r.action),
    done_when: doneItems(r.done_when ?? rec(r.details).done_when),
    open_item_ids: list(r.open_item_ids ?? rec(r.details).open_item_ids).filter((value): value is string => typeof value === "string"),
    node_id: str(r.node_id),
    candidate: str(r.candidate_ref, r.candidate),
    uncommitted_files: Math.max(0, Math.floor(num(r.uncommitted_files, num(rec(r.details).uncommitted_files)))),
    resume_at: str(r.resume_at),
    pending: state ? state === "pending" || state === "open" : !response,
    choices: list(r.choices)
      /* "reassign" needs a chosen agent. Without one the server just runs the
         same agent again, so the button would not do what it says. */
      .filter((item) => item !== "reassign")
      .map((item) => {
        if (typeof item === "string") return { id: item, label: KIND_CHOICE[str(r.kind)]?.[item] ?? CHOICE_LABEL[item] ?? item, detail: "" };
        const c = rec(item);
        return { id: str(c.id, c.value), label: str(c.label, c.title, c.id), detail: str(c.detail, c.description) };
      }),
    response,
    actor: actorOf(r.actor),
    at: str(r.resolved_at, r.created_at),
    ...(r.kind === "stage_assignment"
      ? {
          missing: list(r.missing).map(rec).map((m) => ({
            stage_id: str(m.stage_id),
            stage_name: str(m.stage_name, m.stage_id),
            role: roleOf(m.role),
            node_ids: texts(m.node_ids),
          })),
        }
      : {}),
    ...(r.kind === "plan_change" && r.plan ? { plan: planOf(r.plan) } : {}),
  };
}

function normalizeCheck(value: unknown): TaskCheck {
  const r = rec(value);
  const state = str(r.state, r.status, r.result);
  const name = str(r.name);
  const title = str(r.title, r.name, r.type, "Check");
  const invalidated = state === "invalidated";
  return {
    id: str(r.id),
    ...(name === "review_feedback" ? { review_feedback: true } : {}),
    title:
      name === "review_feedback"
        ? "Review asked for changes"
        : name === "execution_verification" || title === "execution_verification"
          ? "The run"
          : title,
    state:
      state === "passed" || state === "pass"
        ? "passed"
        : state === "failed" || state === "fail" || state === "rejected"
          ? "failed"
          : state === "running"
            ? "running"
            : "pending",
    node_id: str(r.node_id),
    attempt_id: str(r.attempt_id),
    invalidated,
    detail: invalidated
      ? "The work changed after this check, so it must run again."
      : str(r.detail, r.diagnostic, r.observed, r.message),
    candidate: str(r.candidate_ref, r.candidate),
    reviewer: str(r.reviewer),
  };
}

/* A check that the work outgrew is history once the same check ran again, or
   once the repair it asked for is done. */
function currentChecks(value: unknown): TaskCheck[] {
  const rows = list(value).map(rec);
  return rows
    .filter((r, i) => str(r.state, r.status, r.result) !== "invalidated" ||
      (r.name !== "review_feedback" && !rows.slice(i + 1).some((next) => next.node_id === r.node_id && next.name === r.name)))
    .map(normalizeCheck);
}

const OUTCOME: Record<string, string> = {
  completed: "",
  canceled: "",
  accepted: "Accepted as it is.",
  failed: "",
  closed_no_applicable_steps: "Closed, because no step applied.",
};

function normalizeArtifact(value: unknown): TaskArtifact {
  const r = rec(value);
  const name = str(r.name);
  return {
    id: str(r.id),
    ...(name ? { name } : {}),
    title: str(r.title, r.name, r.id),
    kind: str(r.kind, r.type),
    node_id: str(r.producer_node, r.node_id),
    detail: str(r.detail, r.summary, r.path),
    attempt_id: str(r.attempt_id),
    version: num(r.version),
    digest: str(r.digest),
    validation: r.validation === "verified" || r.validation === "reported" ? r.validation : "",
    path: str(r.path),
    current: r.valid !== false,
    /* The code of a task is a commit, not a file. */
    stored: Boolean(r.path) && Boolean(r.digest) && r.kind !== "code",
    at: str(r.created_at),
  };
}

function planOf(value: unknown, revision = 0): TaskPlan {
  const plan = rec(value);
  return {
    revision: num(plan.revision, revision),
    nodes: list(plan.nodes)
      /* A run in which the lead answers a question. The step that asked says so. */
      .filter((n) => rec(n).kind !== "answer")
      .map(normalizeNode)
      .filter((n) => n.id),
    edges: list(plan.edges)
      .map((e) => ({ from: str(rec(e).from), to: str(rec(e).to) }))
      .filter((e) => e.from && e.to),
  };
}

function pauseOf(value: unknown): TaskPause | undefined {
  const r = rec(value);
  if (r.state !== "pausing" && r.state !== "paused") return undefined;
  return { state: r.state, by: actorOf(r.by), reason: str(r.reason), at: str(r.at) };
}

/* Work that counts: a skipped step is neither done nor left to do. */
function countedProgress(nodes: TaskNode[]): { completed: number; total: number } {
  const applicable = nodes.filter((n) => n.state !== "skipped");
  return { completed: applicable.filter((n) => n.state === "passed").length, total: applicable.length };
}

export function normalizeTask(value: unknown): Task {
  const r = rec(value);
  const plan = planOf(r.plan, num(r.plan_revision));
  const artifacts = list(r.artifacts).map(normalizeArtifact);
  const progress = rec(r.progress);
  return {
    id: str(r.id),
    key: str(r.key),
    title: str(r.title, "Untitled task"),
    ...reviewFields(r),
    ...((r.repair_pending === true && r.state !== "reviewing") ||
      list(r.decisions).some(d => rec(d).status === "with_lead") ||
      list(rec(r.plan).nodes).map(rec).some(n =>
        ["pending", "queued", "running", "reviewing"].includes(str(n.state)) &&
        (num(n.retry_count) > 0 || n.retry_at || n.recovery))
      ? { recovering: true } : {}),
    brief: str(r.brief),
    state: taskState(r.state),
    reason: str(r.reason),
    outcome: OUTCOME[str(r.outcome)] ?? str(r.outcome),
    stage_id: str(r.stage_id),
    revision: num(r.revision),
    board_id: str(r.board_id),
    source_session_id: str(r.source_session_id),
    parent_id: str(r.parent_task_id),
    coordinator: agentOf(str(r.coordinator)),
    autonomy: str(r.autonomy),
    questions: r.questions === "lead" || r.questions === "owner" || r.questions === "auto" ? r.questions : "",
    candidate_worktree: str(r.candidate_worktree),
    candidate_branch: str(r.candidate_branch),
    candidate_ref: str(r.candidate_ref),
    workspace: str(r.workspace),
    result_place: r.result_place === "project" || r.result_place === "branch" ? r.result_place : "",
    result_repos: list(r.result_repos).map(rec).map((p) => ({ repo: str(p.repo), branch: str(p.branch), files: texts(p.files) })),
    pushed: list(r.pushed).map(rec).map((p) => ({
      repo: str(p.repo),
      remote: str(p.remote),
      branch: str(p.branch),
      url: /^https?:\/\//.test(str(p.url)) ? str(p.url) : "",
      pull_request: p.pull_request === true,
      current: str(p.candidate_ref) === str(r.candidate_ref),
    })),
    changed_files: texts(r.changed_files),
    ...(typeof r.changed_added === "number" && Number.isFinite(r.changed_added) ? { changed_added: r.changed_added } : {}),
    ...(typeof r.changed_deleted === "number" && Number.isFinite(r.changed_deleted) ? { changed_deleted: r.changed_deleted } : {}),
    plan,
    attempts: list(r.attempts).map(normalizeAttempt),
    decisions: list(r.decisions).map(normalizeDecision).map((d) =>
      d.kind === "done_when_change" ? { ...d, title: doneChangeTitle(doneItems(r.done_when), d.done_when) } : d),
    checks: currentChecks(r.checks),
    evidence: proofList<Evidence>(r.evidence)?.filter((item) => item.id),
    evidence_requests: proofList(r.evidence_requests),
    /* A replaced version is history, not a result. */
    artifacts: artifacts.filter((a) => a.current),
    allowed_actions: actionsOf(r.allowed_actions),
    progress:
      typeof progress.total === "number"
        ? { completed: num(progress.completed), total: progress.total }
        : countedProgress(plan.nodes),
    created_at: str(r.created_at),
    updated_at: str(r.updated_at),
    pause: pauseOf(r.pause),
    priority: r.priority === "high" || r.priority === "low" ? r.priority : "normal",
    strategy: r.strategy === "single" || r.strategy === "swarm" ? r.strategy : "auto",
    workers: num(r.workers),
    workers_exact: r.workers_exact === true,
    follow_up_of: str(r.follow_up_of),
    plan_history: list(r.plan_history).map(rec).map((c) => ({
      revision: num(c.revision),
      actor: actorOf(c.actor),
      reason: str(c.reason),
      summary: str(c.summary),
      restored: num(c.restored),
      at: str(c.at),
    })).filter((c) => c.revision > 0),
    artifact_history: artifacts,
    done_at: str(r.done_at),
    keep_workspace: r.keep_workspace === true,
    cleaned_at: str(r.cleaned_at),
    usage: taskUsage(r.usage),
  };
}

const EVENT_VALUE: Record<string, string> = { high: "High", normal: "Normal", low: "Low", auto: "Auto", single: "Single", swarm: "Swarm" };

/* The part of an event that says more than its type. */
function eventDetail(type: string, data: Json): string {
  const reason = str(data.reason);
  switch (type) {
    case "plan.revised": {
      const summary = str(data.summary);
      return summary && reason && summary !== reason ? summary.replace(/\.$/, "") + ". " + reason : summary || reason;
    }
    case "task.priority_changed":
      return EVENT_VALUE[str(data.priority)] ?? reason;
    case "task.strategy_changed": {
      const workers = num(data.workers);
      const name = EVENT_VALUE[str(data.strategy, "auto")] ?? "";
      return name && workers > 0 ? name + (data.workers_exact === true ? ", exactly " : ", at most ") + workers + (workers === 1 ? " worker" : " workers") : name || reason;
    }
    case "input.rejected":
    case "input.replaced": {
      const input = str(data.input) + (num(data.version) ? " (version " + num(data.version) + ")" : "");
      return [input, reason].filter(Boolean).join(": ");
    }
    case "artifact.recorded":
    case "artifact.restored":
      return str(data.name) + (num(data.version) ? " (version " + num(data.version) + ")" : "");
    case "task.keep_workspace":
      return data.keep === false ? "Lana removes them seven days after Done" : "They stay";
    case "knowledge.saved": {
      const notes = list(data.notes).length;
      return notes ? notes + (notes === 1 ? " note" : " notes") + " of this project" : "";
    }
    default:
      return reason;
  }
}

function normalizeEvent(value: unknown): TaskEvent {
  const r = rec(value);
  const data = rec(r.data);
  const cursor = num(r.cursor);
  return {
    id: str(r.id, cursor),
    cursor,
    type: str(r.type),
    task_id: str(r.task_id),
    node_id: str(data.node_id),
    attempt_id: str(data.attempt_id),
    actor: actorOf(r.actor),
    ...(r.type === "review.blocked" ? { review_round: num(data.review_round) } : {}),
    message: r.type === "decision.resolved" && data.kind === "review_not_converging" && data.response === "retry"
      ? "Requested another repair" : str(r.message),
    detail: eventDetail(str(r.type), data),
    quiet: r.type === "attempt.session_bound" || (r.type === "evidence.collected" && data.count === 0 && !list(data.errors).length),
    at: str(r.created_at),
  };
}

function normalizeStage(value: unknown): BoardStage {
  const r = rec(value);
  /* The policies are edited on their own; see normalizeBoard. */
  const extra: Json = { ...r };
  delete extra.role_policies;
  return {
    id: str(r.id),
    name: str(r.name, r.id),
    evidence_requests: proofList(r.evidence_requests),
    skip_when: str(rec(list(r.applicability_rules).find((rule) => rec(rule).allow_skip === true)).skip_when),
    gates: texts(r.gates),
    extra,
    done_when: doneWhenOf(r.done_when),
  };
}

/* A stage as the server wants it back. */
function stageBody(stage: BoardStage, policies: StagePolicy[]): Json {
  const known = list(stage.extra.gates).map(rec);
  const gates = stage.gates.map((name, index) => {
    const same = known.find((g) => str(g.name, g.id) === name);
    if (same) return same;
    /* The same number of lines: this one was renamed, and keeps its rule. */
    const renamed = known.length === stage.gates.length ? known[index] : undefined;
    if (renamed) return { ...renamed, name };
    /* Words alone cannot be checked by a program, so the owner confirms. */
    const id = name.toLowerCase().replace(/[^a-z0-9]+/g, "_");
    return { id: "gate_" + id, kind: "human_approval", name, required: true };
  });

  let rules = list(stage.extra.applicability_rules).map(rec);
  const rule = rules.find((r) => r.allow_skip === true);
  const skip = stage.skip_when.trim();
  if (skip !== str(rule?.skip_when)) {
    rules = rules.filter((r) => r !== rule);
    if (skip) {
      rules.push({
        ...rule,
        id: str(rule?.id, stage.id + "_skip"),
        description: "The request says “" + skip + "”",
        skip_when: skip,
        allow_skip: true,
      });
    }
  }

  const own = policies.filter((p) => p.stage_id === stage.id);
  return {
    ...stage.extra,
    evidence_requests: stage.evidence_requests,
    id: stage.id,
    name: stage.name,
    gates,
    applicability_rules: rules,
    role_policies: own.length ? Object.fromEntries(own.map((p) => [wireRole(p.role), policyBody(p)])) : undefined,
    done_when: doneWhenBody(stage.done_when ?? [], stage.extra.done_when),
  };
}

function proofKindOf(value: unknown): ProofKind {
  return typeof value === "string" && (PROOF_KINDS as readonly string[]).includes(value)
    ? (value as ProofKind)
    : "image";
}

export function doneWhenOf(value: unknown): DoneWhenItem[] {
  return list(value).map((item, index) => {
    const r = rec(item);
    const check = rec(r.check);
    const kind = str(check.kind);
    const itemKind = kind === "command" || kind === "evidence" || kind === "owner" ? kind : "review";
    return {
      id: str(r.id, "dw_" + (index + 1)),
      text: str(r.text),
      kind: itemKind,
      command: str(check.command),
      ...(itemKind === "evidence" ? { evidence_kind: proofKindOf(check.evidence_kind) } : {}),
      extra: r,
    };
  });
}

/* Blank items are left out. A server that never sent the field gets none
   unless the owner added an item. */
export function doneWhenBody(items: DoneWhenItem[], sent: unknown): Json[] | undefined {
  const kept = items.filter((item) => item.text.trim());
  if (!kept.length && !Array.isArray(sent)) return undefined;
  return kept.map((item) => {
    const known = rec(item.extra.check);
    const command = item.command.trim();
    const check: Json = { ...(str(known.kind) === item.kind ? known : {}), kind: item.kind };
    if (item.kind === "command") check.command = command || undefined;
    if (item.kind === "evidence" && !str(check.request_id)) {
      check.evidence_kind = proofKindOf(item.evidence_kind);
    }
    return { ...item.extra, id: item.id, text: item.text.trim(), source: "default", check };
  });
}

function wireRole(role: StageRole): string {
  return role === "lead" ? "coordinator" : role;
}

function policyBody(policy: StagePolicy): Json {
  return {
    stage_id: policy.stage_id,
    role: wireRole(policy.role),
    mode: policy.mode,
    fixed_choice_id: policy.fixed_choice_id,
    choices: policy.choices.map((c) => ({
      ...c,
      /* Without an account the server picks one; a tool without an account
         pool refuses the word "auto". */
      account: c.account.mode === "pinned" ? c.account : undefined,
    })),
  };
}

function normalizePolicy(value: unknown): StagePolicy {
  const r = rec(value);
  const role = str(r.role);
  return {
    stage_id: str(r.stage_id),
    role: role === "coordinator" || role === "lead" ? "lead" : role === "reviewer" ? role : "worker",
    mode: r.mode === "fixed" ? "fixed" : "lead_chooses",
    fixed_choice_id: str(r.fixed_choice_id) || undefined,
    choices: list(r.choices).map((item) => {
      const c = rec(item);
      const account = rec(c.account);
      return {
        id: str(c.id),
        profile_id: str(c.profile_id),
        provider_id: str(c.provider_id) || undefined,
        model_id: str(c.model_id) || undefined,
        effort: str(c.effort) || undefined,
        account:
          account.mode === "pinned"
            ? { mode: "pinned", device_id: str(account.device_id), ref: str(account.ref) }
            : { mode: "auto" },
        device_id: str(c.device_id) || undefined,
        use_for: str(c.use_for),
      };
    }),
  };
}

/* The server keeps the policies inside their stage; here they are one list. */
function policiesOf(stages: unknown): StagePolicy[] {
  return list(stages).flatMap((stage) => {
    const s = rec(stage);
    return Object.entries(rec(s.role_policies))
      .filter(([, policy]) => list(rec(policy).choices).length)
      .map(([role, policy]) => normalizePolicy({ ...rec(policy), role, stage_id: s.id }));
  });
}

export function normalizeBoard(value: unknown): Board {
  const r = rec(value);
  return {
    id: str(r.id),
    name: str(r.name, "Board"),
    revision: num(r.revision),
    version: num(r.version, num(r.revision)),
    is_default: r.is_default === true || r.default === true,
    evidence_requests: proofList(r.evidence_requests),
    enabled: r.inactive !== true,
    stages: list(r.stages)
      .map(normalizeStage)
      .filter((s) => s.id),
    policies: policiesOf(r.stages),
  };
}

/* A warning names tasks, attempts and steps by ID; the title says enough. */
function warningText(text: string): string {
  const plain = text
    .replace(/\btask \S+ \((.*?)\)(?= (?:is|has|will)\b)/, "“$1”")
    .replace(/^active attempt \S+ on node (\S+)/, "the running step $1");
  return plain.charAt(0).toUpperCase() + plain.slice(1);
}

/* The summary of the server only counts what the lists below it show. */
function normalizeImpact(value: unknown): Impact {
  const r = rec(value);
  const warnings = texts(r.warnings).map(warningText);
  /* The server refuses this move until the gate in the first warning passes. */
  const blocked = Object.keys(rec(rec(r.details).blocked_by)).length > 0;
  return {
    preview_id: str(r.preview_id),
    summary: "",
    consequences: blocked ? warnings.slice(1) : warnings,
    blockers: blocked ? [warnings[0] ?? "A required check has not passed yet."] : [],
    permissions: texts(r.new_permissions),
    tasks: texts(r.affected_tasks).map((id) => ({ id, title: id, stage_id: "" })),
    removed_stages: texts(r.removed_stages).map((id) => ({ id, name: id })),
    ...(r.impact ? { plan: planImpactOf(r.impact) } : {}),
  };
}

function planImpactOf(value: unknown): PlanImpact {
  const r = rec(value);
  const lists = Object.fromEntries(
    PLAN_IMPACT_LISTS.map((key) => [
      key,
      list(r[key]).map(rec).map((s) => ({ id: str(s.id), title: str(s.title, s.id), note: str(s.note) })).filter((s) => s.title),
    ])
  ) as Record<(typeof PLAN_IMPACT_LISTS)[number], StepRef[]>;
  return { ...lists, needs_owner: texts(r.needs_owner) };
}

function normalizeProfileChoice(value: unknown): ProfileChoice {
  const r = rec(value);
  const kind = str(r.kind, r.type);
  const modes = list(r.account_modes);
  return {
    profile_id: str(r.profile_id, r.id),
    name: str(r.name, r.label, r.profile_id, r.id),
    kind: kind === "native_agent" || kind === "agent" ? "agent" : "tool",
    executor: str(r.executor, r.profile_id, r.id),
    roles: texts(r.roles).map((role) => (role === "coordinator" ? "lead" : role)),
    models: list(r.models).map((item) => {
      if (typeof item === "string") return { provider_id: "", model_id: item, label: item };
      const m = rec(item);
      const id = str(m.model_id, m.id);
      return {
        provider_id: str(m.provider_id), model_id: id, label: str(m.label, m.name, id),
        efforts: texts(m.efforts), default_effort: str(m.default_effort),
      };
    }),
    accounts: list(r.accounts).map((item) => {
      const a = rec(item);
      return {
        device_id: str(a.device_id),
        ref: str(a.ref, a.id),
        label: str(a.label, a.ref, a.id),
        available: a.available !== false,
        reason: str(a.reason),
        in_pool: a.in_pool === true,
        paid: a.paid === true,
        reset_at: str(a.reset_at),
      };
    }),
    auto_account: modes.length ? modes.includes("auto") : r.auto_account !== false,
    available: r.available !== false,
    reason: str(r.reason, r.unavailable_reason),
    cannot_work: str(r.cannot_work),
    paid: r.paid === true,
  };
}

/* The account that costs money, when the agent has no plan left to use. */
export function paidAccount(agent: ProfileChoice): ChoiceAccount | undefined {
  const pool = agent.accounts.filter((a) => a.in_pool);
  return pool.some((a) => !a.paid && (a.available || a.reset_at)) ? undefined : pool.find((a) => a.paid && a.available);
}

function laptopsFor(choice: ProfileChoice, laptops: unknown): ChoiceLaptop[] {
  return list(laptops).map((item) => {
    const l = rec(item);
    const name = str(l.name, l.id);
    const reason =
      str(l.reason) ||
      (choice.kind === "agent"
        ? choice.name + " is an agent of this laptop. Choose a tool such as Claude Code for " + name + "."
        : texts(l.tools).includes(choice.executor)
          ? ""
          : choice.name + " is not installed on " + name + ".");
    return { id: str(l.id), name, reason, work_reason: reason || str(rec(l.cannot_work)[choice.executor]) };
  });
}

function normalizeTrigger(value: unknown): TaskTrigger {
  const r = rec(value);
  return {
    id: str(r.id),
    name: str(r.name, r.id),
    kind: str(r.kind, "manual"),
    enabled: r.enabled === true,
    cron: str(r.cron),
    run_at: str(r.run_at),
    extra: r,
  };
}

export function normalizeSettings(value: unknown): OrchestrationSettings {
  const r = rec(value);
  const limits: Record<string, number | null> = {};
  for (const [key, v] of Object.entries(rec(r.limits))) {
    if (typeof v === "number" || v === null) limits[key] = v;
  }
  /* 0 is no limit here, so the field shows empty with its placeholder. */
  if (limits.max_runtime_seconds === 0) limits.max_runtime_seconds = null;
  const git: Record<string, string | boolean> = {};
  for (const [key, v] of Object.entries(rec(r.git))) {
    if (typeof v === "string" || typeof v === "boolean") git[key] = v;
  }
  const sources: Record<string, string> = {};
  for (const [key, v] of Object.entries(rec(r.effective_sources))) {
    if (typeof v === "string") sources[key] = v;
  }
  const autonomy = str(r.autonomy);
  return {
    revision: num(r.revision),
    evidence_requests: proofList(r.evidence_requests),
    autonomy: autonomy === "ask_first" || autonomy === "full_auto" ? autonomy : "auto",
    questions: r.questions === "lead" || r.questions === "owner" ? r.questions : "auto",
    coordinator: str(r.coordinator),
    reviewer: str(r.reviewer),
    stages: list(r.stages)
      .map(normalizeStage)
      .filter((s) => s.id),
    policies: policiesOf(r.stages),
    limits,
    hard_budget: rec(r.limits).hard_budget === true,
    git,
    profiles: list(r.profiles).map((item) => {
      const p = rec(item);
      return {
        id: str(p.id),
        name: str(p.name, p.id),
        executor: str(p.executor),
        agent_name: str(p.agent_name),
      };
    }),
    sources,
    done_when: doneWhenOf(r.done_when),
  };
}

/* Commands */

export function newCommandId(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return "ui-" + crypto.randomUUID();
  }
  return "ui-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 12);
}

/* One command ID per intent. A lost reply is retried with the same ID, so the
   server returns the first result instead of doing the work twice. The key is
   the whole request, because the server refuses a reused ID with new content. */
const pendingCommands = new Map<string, string>();

async function command<T>(method: string, path: string, body: Json, idField = "command_id"): Promise<T> {
  const key = method + " " + path + " " + JSON.stringify(body);
  const id = pendingCommands.get(key) ?? newCommandId();
  pendingCommands.set(key, id);
  try {
    const reply = await request<T>(method, path, { ...body, [idField]: id });
    pendingCommands.delete(key);
    return reply;
  } catch (error) {
    /* The server answered: the command is settled. Otherwise its fate is
       unknown and a retry must carry the same ID. */
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) pendingCommands.delete(key);
    throw error;
  }
}

/* Routes */

const enc = encodeURIComponent;

export function scopeKey(scope: TaskScope): string {
  const id = scope.kind === "project" ? scope.id : scope.spaceId;
  return scope.kind + ":" + (scope.device || "") + ":" + id;
}

export function scopeBase(scope: TaskScope): string {
  return devicePath(
    scope.device,
    scope.kind === "project" ? "/v1/projects/" + enc(scope.id) : "/v1/workbench/spaces/" + enc(scope.spaceId)
  );
}

function taskPath(scope: TaskScope, id: string): string {
  return scopeBase(scope) + "/tasks/" + enc(id);
}

/* The views hide canceled and child tasks themselves, so that a count or a
   link to one still works. */
export async function listTasks(scope: TaskScope): Promise<{ tasks: Task[]; cursor: number }> {
  const query = queryString({ include_canceled: 1, show_children: 1 });
  const data = rec(await request<unknown>("GET", scopeBase(scope) + "/tasks" + query));
  return {
    tasks: list(data.tasks)
      .map(normalizeTask)
      .filter((t) => t.id),
    cursor: num(data.cursor),
  };
}

export async function getTask(scope: TaskScope, id: string): Promise<Task> {
  return normalizeTask(await request<unknown>("GET", taskPath(scope, id)));
}

/* A mutation returns the task, or a receipt that names it. */
async function taskFrom(scope: TaskScope, reply: unknown, id?: string): Promise<Task> {
  const r = rec(reply);
  if (typeof r.id === "string" && r.plan) return normalizeTask(r);
  if (rec(r.task).id) return normalizeTask(r.task);
  const known = str(r.task_id, r.id, id);
  if (!known) throw new ApiError(502, "invalid_reply", "Lana did not confirm the task. Refresh to see its state.");
  return getTask(scope, known);
}

export interface NewTask {
  stage_overrides?: Record<string, string>;
  done_when?: DoneInput[];
  evidence_requests?: EvidenceRequest[];
  title: string;
  brief: string;
  board_id?: string;
  source_session_id?: string;
  parent_id?: string;
  autonomy?: Autonomy;
  questions?: QuestionMode;
  /* The agent that coordinates; omitted uses the default of the scope. */
  coordinator?: string;
  /* A model and reasoning effort for that agent in this task only. */
  coordinator_provider_id?: string;
  coordinator_model_id?: string;
  coordinator_effort?: string;
  /* false keeps it in the first stage until the owner starts it. */
  start?: boolean;
  priority?: TaskPriority;
  strategy?: TaskStrategy;
  workers?: number;
  workers_exact?: boolean;
}

/* A conversation becomes a task through "activate": only that route links the
   session, so an agent that asks for the same task at the same time gets this
   one and not a second one. It takes no approval mode or coordinator, so a
   request that names one is created directly and keeps what the owner chose. */
export interface AttemptOutput {
  available: boolean;
  text: string;
  /* Pass it back to read only what is new. */
  next: number;
  running: boolean;
}

/* What a background worker has shown since `after`. */
export async function readAttemptOutput(scope: TaskScope, taskId: string, attemptId: string, after: number): Promise<AttemptOutput> {
  const out = rec(await request<unknown>("GET", taskPath(scope, taskId) + "/attempts/" + enc(attemptId) + "/output?after=" + after));
  return { available: out.available === true, text: str(out.text), next: num(out.next, after), running: out.running === true };
}

export async function createTask(scope: TaskScope, input: NewTask): Promise<Task> {
  const { parent_id, ...rest } = input;
  if (input.source_session_id && !input.autonomy && !input.questions && !input.coordinator && !input.done_when?.length && !input.stage_overrides && !input.evidence_requests?.length && !input.priority && !input.strategy && !parent_id) {
    return taskFrom(
      scope,
      await command<unknown>("POST", scopeBase(scope) + "/tasks/activate", {
        source_session_id: input.source_session_id,
        title: input.title,
        goal: input.brief,
        board_id: input.board_id,
        manual_convert: true,
      })
    );
  }
  return taskFrom(
    scope,
    await command<unknown>("POST", scopeBase(scope) + "/tasks", { ...rest, ...(parent_id ? { parent_task_id: parent_id } : {}) })
  );
}

/* A step as the owner writes it in a plan change. */
export interface StepDraft {
  title: string;
  goal?: string;
  kind?: string;
  /* The profile that does it; empty lets the lead choose. */
  profile?: string;
  group?: string;
}

export interface PlanEdit {
  op: "add_before" | "add_after" | "add_parallel" | "edit" | "reassign" | "set_dependencies" | "remove";
  node_id: string;
  step?: StepDraft;
  depends_on?: string[];
  choice_id?: string;
}

export interface ActionInput {
  done_when?: DoneInput[];
  evidence_requests?: EvidenceRequest[];
  action: TaskAction;
  node_id?: string;
  attempt_id?: string;
  stage_id?: string;
  message?: string;
  reason?: string;
  edits?: PlanEdit[];
  plan_revision?: number;
  priority?: TaskPriority;
  strategy?: TaskStrategy;
  workers?: number;
  workers_exact?: boolean;
  keep?: boolean;
  /* The version to restore. */
  artifact?: { id: string };
}

/* A plan change in plain words has its own field on the wire. */
function actionBody(input: ActionInput & { preview_id?: string }): Json {
  if (input.action !== "revise_plan") return { ...input };
  const { message, ...rest } = input;
  return { ...rest, chat_instruction: message };
}

export async function previewTaskAction(scope: TaskScope, task: Task, input: ActionInput): Promise<Impact> {
  return normalizeImpact(
    await request<unknown>("POST", taskPath(scope, task.id) + "/preview", {
      ...actionBody(input),
      expected_revision: task.revision,
    })
  );
}

export async function runTaskAction(
  scope: TaskScope,
  task: Task,
  input: ActionInput & { preview_id?: string }
): Promise<Task> {
  const reply = await command<unknown>("POST", taskPath(scope, task.id) + "/actions", {
    ...actionBody(input),
    expected_revision: task.revision,
  });
  return taskFrom(scope, reply, task.id);
}

export async function decideTask(
  scope: TaskScope,
  task: Task,
  decision: TaskDecision,
  response: string,
  comment?: string,
  agent?: string,
  assignments?: StageAssignment[]
): Promise<Task> {
  const reply = await command<unknown>("POST", taskPath(scope, task.id) + "/decisions", {
    decision_id: decision.id,
    candidate_ref: decision.candidate || undefined,
    response,
    comment: comment || undefined,
    choice_override: agent || undefined,
    ...(assignments ? { assignments: assignments.map((a) => ({ ...a, role: wireRole(a.role) })) } : {}),
    expected_revision: task.revision,
  });
  return taskFrom(scope, reply, task.id);
}

export async function listTaskEvents(
  scope: TaskScope,
  after: number,
  signal?: AbortSignal
): Promise<{ events: TaskEvent[]; cursor: number }> {
  const data = rec(
    await request<unknown>("GET", scopeBase(scope) + "/tasks/events" + queryString({ after }), undefined, { signal })
  );
  if (data.resync_required === true || data.expired === true) {
    throw new ApiError(410, "cursor_expired", "The task history before this point is gone.");
  }
  return { events: list(data.events).map(normalizeEvent), cursor: num(data.cursor, after) };
}

export async function listBoards(scope: TaskScope): Promise<Board[]> {
  const data = rec(await request<unknown>("GET", scopeBase(scope) + "/boards"));
  return list(data.boards)
    .map(normalizeBoard)
    .filter((b) => b.id);
}

function boardPath(scope: TaskScope, id: string): string {
  return scopeBase(scope) + "/boards/" + enc(id);
}

function boardFrom(reply: unknown): Board {
  const r = rec(reply);
  return normalizeBoard(rec(r.board).id ? r.board : r);
}

/* A new board starts with the standard stages, almost empty, from the stages
   given here, or as a copy of another board. */
export interface NewBoard {
  name: string;
  source: "default" | "blank" | "draft" | "duplicate";
  stages?: { id: string; name: string; kind: string; gates?: { id: string; kind: string; name: string; required: boolean }[] }[];
  from_board_id?: string;
}

export async function createBoard(scope: TaskScope, input: NewBoard): Promise<Board> {
  return boardFrom(
    await command<unknown>("POST", scopeBase(scope) + "/boards", {
      name: input.name,
      mode: input.source,
      stages: input.stages,
      source_board_id: input.from_board_id,
    })
  );
}

/* The preview is bound to exactly this body, so apply sends the same one. */
function draftBody(draft: BoardDraft): Json {
  return {
    name: draft.name,
    evidence_requests: draft.evidence_requests,
    stages: draft.stages.map((stage) => stageBody(stage, draft.policies)),
    activate: draft.enabled,
  };
}

export async function previewBoard(scope: TaskScope, board: Board, draft: BoardDraft): Promise<Impact> {
  return normalizeImpact(
    await request<unknown>("POST", boardPath(scope, board.id) + "/preview", {
      ...draftBody(draft),
      expected_revision: board.revision,
    })
  );
}

export interface BoardMigration {
  migration: "future" | "active" | "selected";
  task_ids?: string[];
  /* Removed stage ID to the stage its active tasks move to. */
  stage_mapping?: Record<string, string>;
}

export async function applyBoard(
  scope: TaskScope,
  board: Board,
  draft: BoardDraft,
  previewId: string,
  migration: BoardMigration
): Promise<Board> {
  return boardFrom(
    await command<unknown>("POST", boardPath(scope, board.id) + "/apply", {
      ...draftBody(draft),
      migration_scope: migration.migration,
      selected_task_ids: migration.task_ids,
      stage_mappings: migration.stage_mapping,
      preview_id: previewId,
      expected_revision: board.revision,
    })
  );
}

export function exportBoard(scope: TaskScope, board: Board): Promise<unknown> {
  return request<unknown>("POST", boardPath(scope, board.id) + "/export", {});
}

/* An imported board stays off until the owner checked it. */
export async function importBoard(scope: TaskScope, template: unknown): Promise<Board> {
  return boardFrom(await command<unknown>("POST", scopeBase(scope) + "/boards/import", { template, enable: false }));
}

export async function listChoices(scope: TaskScope, role?: StageRole): Promise<ProfileChoice[]> {
  const query = queryString({ role: role ? wireRole(role) : undefined });
  const data = rec(await request<unknown>("GET", scopeBase(scope) + "/orchestration/choices" + query));
  return list(data.choices)
    .map(normalizeProfileChoice)
    .filter((c) => c.profile_id)
    .map((c) => ({ ...c, laptops: laptopsFor(c, data.laptops) }));
}

/* Read-only: no worker starts and no slot is reserved. */
export async function previewAssignment(
  scope: TaskScope,
  policy: StagePolicy,
  brief: string
): Promise<AssignmentPreview> {
  const r = rec(
    await request<unknown>("POST", scopeBase(scope) + "/orchestration/assignment-preview", {
      stage_id: policy.stage_id,
      role: wireRole(policy.role),
      brief,
      draft_policy: policyBody(policy),
    })
  );
  return {
    choice_id: str(r.recommended_choice_id),
    reason: str(r.reason),
    available: r.available !== false,
    alternatives: list(r.alternatives).map((item) => {
      const a = rec(item);
      return { choice_id: str(a.choice_id, a.id), reason: str(a.reason), available: a.available !== false };
    }),
  };
}

export async function getOrchestrationSettings(scope: TaskScope): Promise<OrchestrationSettings> {
  return normalizeSettings(await request<unknown>("GET", scopeBase(scope) + "/orchestration/settings"));
}

/* limits, git and routing replace the whole group on the server, so they
   always carry every value of the group. */
export interface SettingsPatch {
  evidence_requests?: EvidenceRequest[];
  autonomy?: Autonomy;
  questions?: QuestionMode;
  /* A profile ID. The server refuses an empty one. */
  coordinator?: string;
  reviewer?: string;
  /* Every step with its policies, also the steps that did not change. */
  routing?: { stages: BoardStage[]; policies: StagePolicy[] };
  limits?: Record<string, number | boolean | null>;
  git?: Record<string, string | boolean>;
  /* Adds a profile, or replaces the one with the same ID. */
  markdown_profile?: string;
  done_when?: DoneWhenItem[];
}

export async function patchOrchestrationSettings(
  scope: TaskScope,
  revision: number,
  patch: SettingsPatch
): Promise<OrchestrationSettings> {
  const { routing, done_when, ...rest } = patch;
  return normalizeSettings(
    await command<unknown>("PATCH", scopeBase(scope) + "/orchestration/settings", {
      ...rest,
      ...(routing ? { stages: routing.stages.map((stage) => stageBody(stage, routing.policies)) } : {}),
      ...(done_when ? { done_when: doneWhenBody(done_when, []) } : {}),
      expected_revision: revision,
    })
  );
}

export async function getProfileMarkdown(scope: TaskScope, id: string): Promise<string> {
  const query = queryString({ profile_id: id });
  return str(rec(await request<unknown>("GET", scopeBase(scope) + "/orchestration/profiles/markdown" + query)).markdown);
}

function triggersPath(scope: TaskScope, id?: string): string {
  return scopeBase(scope) + "/orchestration/triggers" + (id ? "/" + enc(id) : "");
}

export async function listTriggers(scope: TaskScope): Promise<TaskTrigger[]> {
  return list(rec(await request<unknown>("GET", triggersPath(scope))).triggers).map(normalizeTrigger);
}

export interface NewTrigger {
  name: string;
  kind: "recurring" | "one_shot";
  cron?: string;
  /* RFC 3339. */
  run_at?: string;
  title_template: string;
  brief_template: string;
  enabled: boolean;
}

/* The ID is made here, so a retry after a lost reply saves the same one. */
export async function createTrigger(scope: TaskScope, input: NewTrigger): Promise<TaskTrigger> {
  return normalizeTrigger(await command<unknown>("POST", triggersPath(scope), { ...input }, "id"));
}

/* The server replaces a trigger that comes back with its own ID. */
export async function setTriggerEnabled(scope: TaskScope, trigger: TaskTrigger, enabled: boolean): Promise<TaskTrigger> {
  return normalizeTrigger(await request<unknown>("POST", triggersPath(scope), { ...trigger.extra, enabled }));
}

/* One click starts one task, also when the reply is lost and sent again. */
export async function fireTrigger(scope: TaskScope, id: string): Promise<Task> {
  return taskFrom(scope, await command<unknown>("POST", triggersPath(scope, id) + "/fire", {}, "occurrence_key"));
}

export async function deleteTrigger(scope: TaskScope, id: string): Promise<void> {
  await request<unknown>("DELETE", triggersPath(scope, id));
}

/* Errors */

/* The daemon (or the linked laptop) has no task service, or the space or
   project is not there for this user. */
export function isTasksUnavailable(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    (error.status === 404 || error.status === 405 || error.status === 501 || error.code === "orchestration_unavailable")
  );
}

/* The plan change can mean more than one thing: what Lana asks back, or "". */
export function unclearQuestion(error: unknown): string {
  if (!(error instanceof ApiError) || error.code !== "edit_unclear") return "";
  return str(rec(error.details[0]).question, error.message);
}

const STALE_CODES = ["stale_revision", "stale_preview", "preview_mismatch", "stale_candidate", "already_resolved", "conflict"];

/* Someone else changed the task or board since it was read. Other conflicts,
   such as a pending gate, say in their message what to do. */
export function isStale(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409 && STALE_CODES.includes(error.code);
}

/* The event cursor is too old: read a snapshot and go on from its cursor. */
export function isCursorExpired(error: unknown): boolean {
  return error instanceof ApiError && (error.status === 410 || error.code === "cursor_expired");
}
