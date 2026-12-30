import type { BoardStage, Evidence, EvidenceRequest, NodeState, TaskState } from "../api/orchestration";
import type { DoneItem, Finding } from "../api/done-when";

/* Preview data of project tasks (spec 99): one board with a task in every
   stage, for the project "postmen", and one task in the first Workbench
   space. api/orchestration.ts normalizes the wire form, so the rows here have
   the field names of internal/orchestration/types.go. */

const NOW = Date.now();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const FOLDER = "/Users/preview/Projects/Website";

const at = (offset: number): string => new Date(NOW + offset).toISOString();

type Wire = Record<string, unknown>;

interface NodeSeed {
  id: string;
  title: string;
  state: NodeState;
  assignee: string;
  depends_on?: string[];
  extra?: Wire;
}

function node({ id, title, state, assignee, depends_on = [], extra = {} }: NodeSeed): Wire {
  return {
    id,
    title,
    state,
    assignee,
    role: "worker",
    kind: "work",
    stage_id: "in_progress",
    depends_on,
    expected_outputs: [],
    acceptance_criteria: [],
    ...extra,
  };
}

function plan(revision: number, nodes: Wire[]): Wire {
  return {
    revision,
    nodes,
    edges: nodes.flatMap((item) => (item.depends_on as string[]).map((from) => ({ from, to: item.id }))),
  };
}

function attempt(id: string, nodeId: string, state: string, agent: string, started: number, extra: Wire = {}): Wire {
  const native = agent.startsWith("lana-");
  return {
    id,
    node_id: nodeId,
    sequence: 1,
    state,
    executor: native ? "lana" : agent,
    profile_id: agent,
    provider_id: native ? "openai" : "",
    model_id: native ? "gpt-5" : "opus",
    effort: "medium",
    account_label: native ? "" : "owner@example.com",
    assignment_reason: "Best fit for this kind of step.",
    external_session_id: native ? "sess-postmen-api" : "wb-site-claude",
    input_owner: "agent",
    worktree_path: FOLDER,
    worktree_branch: "task/send-api",
    usage: { input_tokens: 184_000, output_tokens: 9_200, cost_usd: 0.84 },
    started_at: at(started),
    ...extra,
  };
}

interface TaskSeed {
  id: string;
  key: string;
  title: string;
  brief: string;
  state: TaskState;
  stage_id: string;
  extra?: Wire;
}

const TODO_ACTIONS = ["start", "revise_plan", "edit_plan", "set_done_when", "cancel", "set_priority", "set_strategy"];
const OPEN_ACTIONS = ["revise_plan", "edit_plan", "set_done_when", "steer", "pause", "cancel", "set_priority", "set_strategy", "request_evidence"];

function task({ id, key, title, brief, state, stage_id, extra = {} }: TaskSeed): Wire {
  return {
    id,
    key,
    title,
    brief,
    state,
    stage_id,
    revision: 4,
    board_id: "brd_default",
    coordinator: "lana-postman-creater",
    autonomy: "auto",
    plan_revision: 1,
    plan: plan(1, []),
    attempts: [],
    artifacts: [],
    checks: [],
    decisions: [],
    evidence: [],
    evidence_requests: [],
    allowed_actions: state === "todo" ? TODO_ACTIONS : OPEN_ACTIONS,
    workspace: FOLDER,
    review_round: 0,
    priority: "normal",
    strategy: "auto",
    created_at: at(-DAY),
    updated_at: at(-10 * MIN),
    ...extra,
  };
}

/* ------------------------------------------------------- the detailed task */

const proofRequest: EvidenceRequest = {
  id: "proof_preview",
  kind: "image",
  description: "A picture of the finished send page",
  node_id: "page",
  required: true,
  source: "owner",
};

const doneWhen: DoneItem[] = [
  { id: "dw_1", text: "A letter can be sent with one request", source: "owner", check: { kind: "command", command: "npm test -- send" }, status: "met" },
  { id: "dw_2", text: "The page shows the price before sending", source: "owner", check: { kind: "evidence", request_id: "proof_preview" }, status: "open" },
  { id: "dw_3", text: "The docs explain every error", source: "agent", check: { kind: "review" }, status: "not_met", reason: "Error 422 is missing in the docs." },
  { id: "dw_4", text: "The wording fits our letters", source: "owner", check: { kind: "owner" }, status: "needs_owner" },
];

const findings: Finding[] = [
  { id: "f_1", kind: "missing", status: "open", title: "Error 422 is not in the docs", file: "docs/send.md", line: 48, done_when_id: "dw_3", reason: "The API returns it for a wrong postcode." },
  { id: "f_2", kind: "bug", status: "fixed", title: "The price was rounded twice", file: "src/price.ts", line: 22 },
];

const proof: Evidence[] = [
  {
    id: "ev_1",
    kind: "text",
    title: "Test output of the send request",
    node_id: "api",
    attempt_id: "att_api_1",
    media_type: "text/plain",
    size: 1_240,
    origin: "runtime",
    producer: "postman-creater",
    status: "valid",
    created_at: at(-52 * MIN),
    excerpt: "18 passed, 0 failed\nsend: creates a letter\nsend: refuses a wrong postcode",
  },
  {
    id: "ev_2",
    kind: "link",
    title: "Draft of the API page",
    node_id: "docs",
    origin: "agent",
    producer: "ui-designer",
    status: "valid",
    created_at: at(-20 * MIN),
    url: "https://docs.example.com/send",
  },
];

const sendApi = task({
  id: "task-send-api",
  key: "POS-7",
  title: "Build the send API and its page",
  brief: "Customers send a printed letter with one request. The page shows the price first. Keep the old route working until March.",
  state: "running",
  stage_id: "in_progress",
  extra: {
    revision: 12,
    priority: "high",
    strategy: "swarm",
    workers: 3,
    plan_revision: 2,
    source_session_id: "sess-postmen-api",
    candidate_branch: "task/send-api",
    candidate_worktree: FOLDER,
    candidate_ref: "7c1e4b2",
    changed_files: ["src/send.ts", "src/price.ts", "docs/send.md", "tests/send.test.ts"],
    changed_added: 318,
    changed_deleted: 41,
    review_round: 1,
    review_limit: 3,
    done_when: doneWhen,
    findings,
    evidence: proof,
    evidence_requests: [proofRequest],
    plan: plan(2, [
      node({ id: "design", title: "Design the request", state: "passed", assignee: "lana-postman-creater", extra: { goal: "Decide the fields and the errors.", expected_outputs: ["API draft"], group: "API" } }),
      node({ id: "api", title: "Build the send route", state: "passed", assignee: "claude-code", depends_on: ["design"], extra: { goal: "Accept a letter and return its price and number.", acceptance_criteria: ["The tests of the route pass"], group: "API" } }),
      node({ id: "price", title: "Calculate the price", state: "passed", assignee: "claude-code", depends_on: ["design"], extra: { goal: "Price by weight, country and speed.", group: "API" } }),
      node({ id: "page", title: "Build the send page", state: "running", assignee: "lana-ui-designer", depends_on: ["api", "price"], extra: { goal: "A form with a price preview.", activity: "npm run dev", expected_outputs: ["Send page"] } }),
      node({ id: "docs", title: "Write the docs", state: "reviewing", assignee: "lana-ui-designer", depends_on: ["api"], extra: { goal: "One page with an example for every error.", expected_outputs: ["docs/send.md"] } }),
      node({ id: "old", title: "Move the old route", state: "skipped", assignee: "claude-code", depends_on: ["api"], extra: { reason: "The old route stays until March." } }),
      node({ id: "check", title: "Check the whole flow", state: "pending", assignee: "lana-qa-engineer", depends_on: ["page", "docs"], extra: { kind: "check", role: "reviewer", stage_id: "review", goal: "Send three letters in the sandbox." } }),
    ]),
    attempts: [
      attempt("att_design_1", "design", "completed", "lana-postman-creater", -3 * HOUR, { ended_at: at(-2.6 * HOUR), summary: "The request has five fields and four errors." }),
      attempt("att_api_1", "api", "completed", "claude-code", -2.5 * HOUR, { ended_at: at(-52 * MIN), summary: "The route creates a letter and returns the price.", changed_files: ["src/send.ts"], result: { outcome: "completed", summary: "The route works in the sandbox.", checks: [{ name: "npm test -- send", status: "passed", detail: "18 passed" }] } }),
      attempt("att_price_1", "price", "failed", "claude-code", -2.4 * HOUR, { ended_at: at(-2.1 * HOUR), error: "The price table has no entry for zone 4." }),
      attempt("att_price_2", "price", "completed", "claude-code", -2 * HOUR, { sequence: 2, ended_at: at(-1.4 * HOUR), summary: "Zone 4 uses the price of zone 3." }),
      attempt("att_page_1", "page", "running", "lana-ui-designer", -34 * MIN, { progress: { done: 3, total: 5, unit: "parts" }, allowed_actions: ["steer", "take_over", "stop_attempt"] }),
      attempt("att_docs_1", "docs", "reviewing", "lana-ui-designer", -40 * MIN, { summary: "The page has an example for three of the four errors." }),
    ],
    checks: [
      { id: "chk_1", node_id: "api", attempt_id: "att_api_1", kind: "automated_check", name: "Tests of the send route", reviewer: "system", status: "passed", observed: "18 passed", candidate_ref: "7c1e4b2", created_at: at(-52 * MIN) },
      { id: "chk_2", node_id: "docs", attempt_id: "att_docs_1", kind: "agent_review", name: "Independent review", reviewer: "lana-qa-engineer", status: "failed", observed: "Error 422 is missing.", candidate_ref: "7c1e4b2", created_at: at(-12 * MIN) },
      { id: "chk_3", node_id: "page", kind: "automated_check", name: "Page loads without errors", reviewer: "system", status: "pending", candidate_ref: "", created_at: at(-5 * MIN) },
    ],
    artifacts: [
      { id: "art_1", name: "API draft", kind: "report", producer_node: "design", attempt_id: "att_design_1", version: 2, path: "docs/api-draft.md", summary: "Fields, errors and two examples.", valid: true, validation: "verified", digest: "sha256:aa01", created_at: at(-2.6 * HOUR) },
      { id: "art_0", name: "API draft", kind: "report", producer_node: "design", attempt_id: "att_design_1", version: 1, path: "docs/api-draft.md", valid: false, superseded_by: "art_1", validation: "verified", digest: "sha256:aa00", created_at: at(-2.8 * HOUR) },
      { id: "art_2", name: "Price table", kind: "report", producer_node: "price", attempt_id: "att_price_2", version: 1, path: "src/price-table.json", summary: "Prices for four zones.", valid: true, validation: "reported", digest: "sha256:bb01", created_at: at(-1.4 * HOUR) },
    ],
    plan_history: [
      { revision: 1, actor: "lead:lana-postman-creater", summary: "First plan with six steps", at: at(-3 * HOUR) },
      { revision: 2, actor: "owner", summary: "Added the docs step", reason: "Customers ask for examples.", at: at(-2.2 * HOUR) },
    ],
    usage: { input_tokens: 1_240_000, output_tokens: 61_000, cost_usd: 4.62, unknown: 1 },
    updated_at: at(-MIN),
    created_at: at(-3.2 * HOUR),
  },
});

const tasks: Wire[] = [
  sendApi,
  task({
    id: "task-webhooks",
    key: "POS-8",
    title: "Tell customers when a letter arrives",
    brief: "Send a webhook when the postal service confirms the delivery.",
    state: "needs_input",
    stage_id: "need_you",
    extra: {
      autonomy: "ask_first",
      plan: plan(1, [
        node({ id: "event", title: "Add the delivery event", state: "pending", assignee: "claude-code" }),
        node({ id: "retry", title: "Send it again after an error", state: "pending", assignee: "claude-code", depends_on: ["event"] }),
      ]),
      decisions: [
        { id: "dec_1", task_id: "task-webhooks", kind: "plan_approval", action: "approve_plan", reason: "The plan has two steps and changes the public API.", affected_output: "The webhook format", choices: ["approve", "reject"], status: "pending", created_at: at(-16 * MIN) },
      ],
      updated_at: at(-16 * MIN),
    },
  }),
  task({
    id: "task-search",
    key: "POS-9",
    title: "Search letters by address",
    brief: "Find a letter by name, street or postcode.",
    state: "reviewing",
    stage_id: "review",
    extra: {
      plan: plan(1, [
        node({ id: "index", title: "Build the index", state: "passed", assignee: "claude-code" }),
        node({ id: "search", title: "Add the search field", state: "reviewing", assignee: "lana-ui-designer", depends_on: ["index"] }),
      ]),
      updated_at: at(-26 * MIN),
    },
  }),
  task({
    id: "task-refund",
    key: "POS-10",
    title: "Refund a letter that was not printed",
    brief: "Give the money back when the print job fails.",
    state: "failed",
    stage_id: "need_you",
    extra: {
      reason: "The payment sandbox refused the refund twice.",
      plan: plan(1, [node({ id: "refund", title: "Call the refund route", state: "failed", assignee: "claude-code" })]),
      attempts: [attempt("att_refund_2", "refund", "failed", "claude-code", -5 * HOUR, { sequence: 2, ended_at: at(-4.8 * HOUR), error: "HTTP 403 from payments.example.com" })],
      decisions: [
        { id: "dec_2", task_id: "task-refund", node_id: "refund", kind: "escalation", action: "resolve_failure", reason: "The sandbox key has no right to refund.", choices: ["retry", "revise_plan", "cancel"], status: "pending", created_at: at(-4.8 * HOUR) },
      ],
      allowed_actions: ["retry", "revise_plan", "cancel"],
      updated_at: at(-4.8 * HOUR),
    },
  }),
  task({
    id: "task-stamps",
    key: "POS-11",
    title: "Let customers pick a stamp",
    brief: "Show the stamps of the season on the send page.",
    state: "todo",
    stage_id: "todo",
    extra: { priority: "low", updated_at: at(-DAY) },
  }),
  task({
    id: "task-invoice",
    key: "POS-12",
    title: "Add the tax number to invoices",
    brief: "Business customers need their tax number on the invoice.",
    state: "todo",
    stage_id: "todo",
    extra: { updated_at: at(-2 * DAY) },
  }),
  task({
    id: "task-address",
    key: "POS-4",
    title: "Check addresses before printing",
    brief: "Warn when a street or postcode does not exist.",
    state: "done",
    stage_id: "done",
    extra: {
      outcome: "completed",
      result_place: "project",
      candidate_ref: "91aa0d7",
      changed_files: ["src/address.ts", "tests/address.test.ts"],
      changed_added: 142,
      changed_deleted: 8,
      plan: plan(1, [
        node({ id: "rules", title: "Write the address rules", state: "passed", assignee: "claude-code" }),
        node({ id: "warn", title: "Show the warning", state: "passed", assignee: "lana-ui-designer", depends_on: ["rules"] }),
      ]),
      attempts: [attempt("att_warn_1", "warn", "completed", "lana-ui-designer", -2 * DAY, { ended_at: at(-2 * DAY + HOUR), summary: "The form shows a warning under the wrong field." })],
      allowed_actions: ["follow_up", "reopen", "keep_workspace"],
      done_at: at(-2 * DAY + HOUR),
      updated_at: at(-2 * DAY + HOUR),
      created_at: at(-3 * DAY),
    },
  }),
];

/* One task for each question that only the owner can answer. */
function question(id: string, key: string, title: string, decision: Wire, extra: Wire = {}, step: Wire = {}): Wire {
  return task({
    id,
    key,
    title,
    brief: "Send a letter from the page and show the price first.",
    state: "needs_input",
    stage_id: "need_you",
    extra: {
      plan: plan(1, [
        node({ id: "build", title: "Build the page", state: "needs_input", assignee: "claude-code", extra: { goal: "A form with a price preview.", ...step } }),
        node({ id: "test", title: "Test the page", state: "pending", assignee: "lana-qa-engineer", depends_on: ["build"] }),
      ]),
      attempts: [attempt("att_" + id, "build", "failed", "claude-code", -HOUR, { ended_at: at(-22 * MIN), error: "The page did not load.", allowed_actions: ["retry"] })],
      decisions: [{ id: "dec_" + id, task_id: id, node_id: "build", status: "pending", created_at: at(-20 * MIN), ...decision }],
      updated_at: at(-20 * MIN),
      ...extra,
    },
  });
}

const questions: Wire[] = [
  question("task-ask-proof", "POS-20", "Show the finished page", { kind: "evidence_missing", action: "evidence_missing", reason: "The agent finished the step without the picture that you asked for." }),
  question("task-ask-quota", "POS-21", "Print the letters at night", { kind: "quota", action: "quota_reached", reason: "Claude Code has no quota left", resume_at: at(2 * HOUR), choices: ["retry", "cancel"] }),
  question("task-ask-worker", "POS-22", "Choose the paper size", { kind: "worker_question", action: "worker_question", title: "Which paper size is the default?", reason: "The printer takes A4 and Letter. Most customers are in Europe.", choices: ["A4", "Letter"] }),
  question("task-ask-review", "POS-23", "Write the error page", { kind: "escalation", action: "review_not_converging", reason: "The review asked for changes three times. Two results are still open.", choices: ["retry", "accept", "take_over", "cancel"] }, { done_when: doneWhen, findings, review_round: 3, review_limit: 3 }),
  question("task-ask-owner", "POS-24", "Check the wording", { kind: "escalation", action: "done_when_owner", reason: "Only you can confirm this result.", open_item_ids: ["dw_4"], choices: ["approve", "retry", "cancel"] }, { done_when: doneWhen }),
  question("task-ask-held", "POS-25", "Repair the address form", { kind: "owner_takeover", action: "owner_takeover", choices: ["give_back", "cancel"] }, { candidate_worktree: FOLDER, done_when: doneWhen }),
  question("task-ask-agent", "POS-26", "Translate the page", {
    kind: "stage_assignment",
    action: "stage_assignment",
    missing: [
      { stage_id: "in_progress", stage_name: "In Progress", role: "worker", node_ids: ["build"] },
      { stage_id: "review", stage_name: "Review", role: "reviewer", node_ids: ["test"] },
    ],
    choices: ["assign", "cancel"],
  }),
  question("task-ask-result", "POS-27", "Add the letter preview", { kind: "result_approval", action: "use_result", reason: "The preview is ready.", choices: ["approve", "reject"] }, { changed_files: ["src/preview.ts"], candidate_ref: "5d0c1aa" }),
  question("task-ask-stopped", "POS-28", "Sort the letters by date", { kind: "step_stopped", action: "step_stopped", reason: "You stopped this step.", choices: ["retry", "reject", "cancel"] }),
  question("task-ask-retry", "POS-29", "Load the page faster", { status: "resolved", kind: "escalation", action: "resolve_failure" }, { state: "running", stage_id: "in_progress", allowed_actions: [...OPEN_ACTIONS, "retry", "skip"] }, { state: "failed", reason: "The page did not load in ten seconds." }),
];

const spaceTask = task({
  id: "task-space-form",
  key: "WEB-1",
  title: "Fix the sign-up form",
  brief: "The button stays disabled after a valid email.",
  state: "running",
  stage_id: "in_progress",
  extra: {
    coordinator: "claude-code",
    board_id: "",
    source_session_id: "wb-site-claude",
    plan: plan(1, [
      node({ id: "fix", title: "Fix the check", state: "running", assignee: "claude-code" }),
      node({ id: "test", title: "Test a pasted address", state: "pending", assignee: "codex", depends_on: ["fix"] }),
    ]),
    attempts: [attempt("att_fix_1", "fix", "running", "claude-code", -14 * MIN)],
  },
});

/* ------------------------------------------------------------------ events */

const eventSeeds: [string, string, number, Wire?][] = [
  ["task.created", "owner", -3.2 * HOUR],
  ["plan.revised", "lead:lana-postman-creater", -3 * HOUR, { summary: "First plan with six steps" }],
  ["attempt.started", "system", -3 * HOUR, { node_id: "design", attempt_id: "att_design_1" }],
  ["attempt.completed", "lana-postman-creater", -2.6 * HOUR, { node_id: "design", attempt_id: "att_design_1" }],
  ["plan.revised", "owner", -2.2 * HOUR, { summary: "Added the docs step", reason: "Customers ask for examples." }],
  ["attempt.failed", "claude-code", -2.1 * HOUR, { node_id: "price", attempt_id: "att_price_1", reason: "The price table has no entry for zone 4." }],
  ["attempt.completed", "claude-code", -1.4 * HOUR, { node_id: "price", attempt_id: "att_price_2" }],
  ["attempt.completed", "claude-code", -52 * MIN, { node_id: "api", attempt_id: "att_api_1" }],
  ["node.skipped", "owner", -50 * MIN, { node_id: "old", reason: "The old route stays until March." }],
  ["attempt.started", "system", -34 * MIN, { node_id: "page", attempt_id: "att_page_1" }],
  ["step.strategy_changed", "system", -30 * MIN, { node_id: "page", reason: "lana-ui-designer failed 1 times: The page did not load." }],
  ["question.asked", "lana-ui-designer", -30 * MIN, { node_id: "page", reason: "lana-ui-designer failed 1 times: The page did not load.\n\nWhat must the worker do differently? Identify the cause." }],
  ["resource.queued", "system", -29 * MIN, { node_id: "answer_dec_9", reason: "queued: this computer is busy" }],
  ["attempt.started", "lead", -28 * MIN, { node_id: "answer_dec_9" }],
  ["question.answered", "lead:lana-postman-creater", -26 * MIN, { node_id: "page", reason: "The server was not running. Start it first, then open the page." }],
  ["attempt.restarted_after_crash", "system", -25 * MIN, { node_id: "page" }],
  ["check.recorded", "lana-qa-engineer", -12 * MIN, { node_id: "docs", attempt_id: "att_docs_1", reason: "Error 422 is missing in the docs." }],
];

const events: Wire[] = eventSeeds.map(([type, actor, offset, data = {}], index) => ({
  cursor: index + 1,
  id: "evt_" + (index + 1),
  task_id: "task-send-api",
  type,
  actor,
  data,
  created_at: at(offset),
}));

/* ------------------------------------------------------ board and settings */

function choice(id: string, profile: string, useFor: string): Wire {
  return { id, profile_id: profile, use_for: useFor };
}

const stages: (Pick<BoardStage, "id" | "name"> & Wire)[] = [
  { id: "todo", name: "Todo", kind: "todo", order: 0 },
  {
    id: "in_progress",
    name: "In Progress",
    kind: "in_progress",
    order: 1,
    role_policies: {
      worker: {
        mode: "lead_chooses",
        choices: [choice("ch_claude", "claude-code", "Code and tests"), choice("ch_design", "lana-ui-designer", "Pages and docs")],
      },
    },
  },
  {
    id: "review",
    name: "Review",
    kind: "review",
    order: 2,
    gates: [{ id: "independent_review", kind: "agent_review", name: "Independent review", required: true, reviewer_role: "reviewer" }],
    done_when: [{ id: "bd_1", text: "All tests pass", source: "default", check: { kind: "command", command: "npm test" } }],
    role_policies: { reviewer: { mode: "fixed", fixed_choice_id: "ch_qa", choices: [choice("ch_qa", "lana-qa-engineer", "Every result")] } },
  },
  { id: "need_you", name: "Need You", kind: "need_you", order: 3 },
  { id: "done", name: "Done", kind: "done", order: 4 },
];

const boards: Wire[] = [{ id: "brd_default", name: "Default", revision: 3, version: 3, is_default: true, stages }];

const profiles: Wire[] = [
  { id: "claude-code", name: "Claude Code", kind: "tool", executor: "claude-code" },
  { id: "codex", name: "Codex", kind: "tool", executor: "codex" },
  { id: "lana-postman-creater", name: "postman-creater", kind: "native_agent", executor: "lana", agent_name: "postman-creater" },
  { id: "lana-ui-designer", name: "ui-designer", kind: "native_agent", executor: "lana", agent_name: "ui-designer" },
  { id: "lana-qa-engineer", name: "qa-engineer", kind: "native_agent", executor: "lana", agent_name: "qa-engineer" },
];

const agentChoices: Wire[] = profiles.map((profile) => ({
  profile_id: profile.id,
  name: profile.name,
  kind: profile.kind,
  executor: profile.executor,
  roles: ["coordinator", "worker", "reviewer"],
  models:
    profile.kind === "tool"
      ? [{ provider_id: "", model_id: "opus", label: "Opus", efforts: ["low", "medium", "high"], default_effort: "medium" }]
      : [{ provider_id: "openai", model_id: "gpt-5", label: "GPT-5", efforts: ["low", "medium", "high"], default_effort: "medium" }],
  accounts: profile.kind === "tool" ? [{ device_id: "", ref: "main", label: "owner@example.com", available: true, in_pool: true }] : [],
  account_modes: ["auto", "pinned"],
  available: true,
}));

function settings(space: boolean): Wire {
  return {
    revision: 2,
    autonomy: "auto",
    questions: "auto",
    coordinator: space ? "claude-code" : "lana-postman-creater",
    reviewer: space ? "codex" : "lana-qa-engineer",
    stages: space ? stages : [],
    limits: { max_scope_concurrent: 3, max_device_concurrent: 6, max_runtime_seconds: 0, max_tokens: 0, max_cost_usd: 20, hard_budget: false },
    git: { isolate_worktrees: true, auto_commit: true, auto_push: false, create_pr: false, direct_integrate: false, deliver: "ask", target_branch: "main", cleanup_worktrees: true },
    profiles,
    effective_sources: { autonomy: "default", coordinator: "ui", reviewer: "default", limits: "device_default", git: "default" },
  };
}

const triggers: Wire[] = [
  { id: "trg_1", name: "Check the sandbox every morning", kind: "recurring", enabled: true, cron: "0 7 * * *", title_template: "Check the sandbox", brief_template: "Send one letter and report the result." },
];

/* ------------------------------------------------------------------ routes */

/* The task routes under /v1/projects/{id} and /v1/workbench/spaces/{id};
   rest is what follows the id. null: not a task route. */
export function mockTasks(
  method: string,
  scope: { kind: "project" | "workbench"; id: string },
  rest: string[],
  url: URL
): { status: number; body?: unknown } | null {
  const space = scope.kind === "workbench";
  const own = space ? (scope.id === "sp_site" ? [spaceTask] : []) : scope.id === "postmen" ? [...tasks, ...questions] : [];
  const [area = "", id = "", detail = ""] = rest;

  if (area === "tasks") {
    if (id === "events") {
      const after = Number(url.searchParams.get("after")) || 0;
      const rows = scope.id === "postmen" ? events.filter((event) => Number(event.cursor) > after) : [];
      return { status: 200, body: { events: rows, cursor: Math.max(after, scope.id === "postmen" ? events.length : 0) } };
    }
    if (!id || id === "activate") {
      return { status: 200, body: method === "GET" ? { tasks: own, cursor: 0 } : own[0] || spaceTask };
    }
    const found = own.find((item) => item.id === id);
    if (!found) return { status: 404, body: { error: { code: "task_not_found", message: "Task not found." } } };
    if (detail === "preview") return { status: 200, body: { preview_id: "prev_1", warnings: [], affected_tasks: [] } };
    if (detail === "attempts") {
      return { status: 200, body: { available: true, text: "vite ready in 214 ms\npage reload src/send-page.ts\n", next: 50, running: true } };
    }
    if (detail === "evidence" || detail === "artifacts") return { status: 200, body: "" };
    return { status: 200, body: found };
  }
  if (area === "boards") {
    if (method === "GET") return { status: 200, body: { boards: space ? [] : boards } };
    if (detail === "preview") return { status: 200, body: { preview_id: "prev_2", warnings: [], affected_tasks: [] } };
    return { status: 200, body: boards[0] };
  }
  if (area === "orchestration") {
    if (id === "settings") return { status: 200, body: settings(space) };
    if (id === "choices") return { status: 200, body: { choices: agentChoices, laptops: [] } };
    if (id === "assignment-preview") return { status: 200, body: { recommended_choice_id: "ch_claude", reason: "Best fit for code.", available: true, alternatives: [] } };
    if (id === "triggers") return { status: 200, body: method === "GET" ? { triggers } : triggers[0] };
    if (id === "profiles") return { status: 200, body: { markdown: "" } };
  }
  return null;
}
