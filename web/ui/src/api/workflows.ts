import { queryString, request } from "./client";
import { isSharedEventBusEnabled, subscribeEventTopic } from "./event-bus";
import { watchVisibility } from "./visibility";

/* Workflow calls of API-WF-001 to API-WF-019 (spec #33). Types are written by
   hand from the Go JSON structs of internal/workflow. */

export type WorkflowStatus = "draft" | "active" | "paused" | "error";
export type RunStatus =
  | "queued"
  | "running"
  | "waiting"
  | "succeeded"
  | "failed"
  | "cancelled";
export type NodeStatus =
  | "pending"
  | "running"
  | "succeeded"
  | "failed"
  | "skipped"
  | "waiting"
  | "fallback";

export interface Position {
  x: number;
  y: number;
}

export interface FailurePolicy {
  mode?: string;
  retries?: number;
  backoff_secs?: number[];
  fallback?: unknown;
}

export interface WfNode {
  id: string;
  type: string;
  name: string;
  parent?: string;
  disabled?: boolean;
  position: Position;
  params: Record<string, unknown>;
  on_failure?: FailurePolicy;
}

export interface WfEdge {
  id: string;
  from: string;
  from_port?: string;
  to: string;
}

export interface Graph {
  nodes: WfNode[];
  edges: WfEdge[];
}

export interface LockTool {
  tool: string;
  used_by: string[];
  risk: string;
}

export interface Lock {
  version: number;
  locked_at: number;
  tools: LockTool[];
}

export interface Workflow {
  id: string;
  name: string;
  description: string;
  guardian: string;
  status: WorkflowStatus;
  version: number;
  version_author: string;
  version_summary: string;
  version_at: number;
  graph: Graph;
  lock: Lock | null;
  lock_current: boolean;
  failure_default: FailurePolicy;
  webhook: { path: string; token: string };
  consecutive_failures: number;
  created_at: number;
  updated_at: number;
  /* Per script_parse node (spec #44, API-SP-009). */
  script_stats?: Record<string, ScriptStat>;
  /* Spec 51 REQ-WFC-001: the guardian chat session, "" until first use. */
  assistant_session?: string;
}

export interface ScriptStat {
  script_runs: number;
  fallback_runs: number;
  tokens_saved: number;
  last_update: number;
  /* Spec #45: runs whose script output an audit fallback confirmed. */
  audit_runs?: number;
  events: Decision[];
}

export interface TriggerInfo {
  type: string;
  label: string;
  detail: string;
  enabled: boolean;
}

export interface Run {
  id: string;
  workflow_id: string;
  number: number;
  version: number;
  trigger: string;
  input: unknown;
  status: RunStatus;
  waiting_reason: string;
  wake_at: number;
  error: string;
  tokens: number;
  nodes_done: number;
  nodes_total: number;
  summary: string;
  started_at: number;
  ended_at: number;
}

export interface WorkflowSummary {
  id: string;
  name: string;
  description: string;
  guardian: string;
  status: WorkflowStatus;
  version: number;
  node_count: number;
  triggers: TriggerInfo[];
  runs_7d: number;
  success_7d: number | null;
  running: boolean;
  waiting: boolean;
  last_run: Run | null;
  bots: string[];
  updated_at: number;
}

export interface WorkflowStats {
  total: number;
  active: number;
  paused: number;
  error: number;
  waiting_on_you: number;
  approvals: number;
  decisions: number;
  success_7d: number | null;
  success_prev_7d: number | null;
  runs_today: number;
  runs_today_ok: number;
  runs_today_failed: number;
  runs_today_running: number;
}

export interface Decision {
  id: string;
  workflow_id: string;
  run_id: string;
  run_number: number;
  node_id: string;
  item_index: number;
  kind: string;
  action: string;
  reason: string;
  fix?: Record<string, unknown> | null;
  persistent: boolean;
  confidence: number;
  tokens: number;
  status: string;
  choice: string;
  created_at: number;
  expires_at: number;
  resolved_at: number;
}

export interface Attention extends Decision {
  workflow_name: string;
  node_name: string;
  /* tool_approval rows also carry the tool and its argument. */
  tool?: string;
  argument?: string;
}

export interface WorkflowList {
  workflows: WorkflowSummary[];
  stats: WorkflowStats;
  attention: Attention[];
}

export interface Attempt {
  n: number;
  started_at: number;
  ended_at: number;
  error?: string;
}

export interface NodeRun {
  node_id: string;
  item_index: number;
  status: NodeStatus;
  attempts: Attempt[];
  input: unknown;
  output: unknown;
  port?: string;
  error: string;
  logs: string[];
  tokens: number;
  session_id: string;
  /* How a script_parse node produced its output (spec #44). */
  via?: "" | "script" | "fallback" | "audit";
  started_at: number;
  ended_at: number;
}

export interface RunDetail {
  run: Run;
  graph: Graph;
  nodes: NodeRun[];
  decisions: Decision[];
}

export interface StateEntry {
  key: string;
  value: unknown;
  updated_at: number;
}

export interface GraphChange {
  from_version: number;
  to_version: number;
  summary: string;
  added: string[];
  removed: string[];
  changed: string[];
}

export interface Issue {
  node_id: string;
  code: string;
  message: string;
}

export interface ChatMessage {
  id: number;
  role: "owner" | "guardian";
  text: string;
  change?: GraphChange | null;
  issues?: Issue[] | null;
  created_at: number;
  /* Spec 51: a change card the guardian published from its chat session
     points at the session and the turn that published it. Messages from
     before spec 51 have neither. */
  session_id?: string;
  turn_id?: string;
}

export interface VersionInfo {
  version: number;
  author: string;
  summary: string;
  created_at: number;
  node_count?: number;
}

/* Read-side normalization. Older servers sent nil Go slices as JSON null
   (a new workflow had "edges": null), and versions stored before that fix
   still can. Every list a view iterates is made an array here, once, so the
   views can trust the types above. */

/* Loose is T as it may arrive on the wire: any field null or missing. */
type Loose<T> = { [K in keyof T]?: T[K] | null };

function list<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

export function normalizeGraph(raw: Loose<Graph> | null | undefined): Graph {
  return {
    nodes: list(raw?.nodes).map((node) => ({ ...node, params: node.params ?? {} })),
    edges: list(raw?.edges),
  };
}

function normalizeLock(raw: Lock | null | undefined): Lock | null {
  return raw ? { ...raw, tools: normalizeLockTools(raw.tools) } : null;
}

function normalizeLockTools(raw: LockTool[] | null | undefined): LockTool[] {
  return list(raw).map((tool) => ({ ...tool, used_by: list(tool.used_by) }));
}

export function normalizeWorkflow(raw: Workflow): Workflow {
  return {
    ...raw,
    graph: normalizeGraph(raw.graph),
    lock: normalizeLock(raw.lock),
    failure_default: raw.failure_default ?? {},
  };
}

export function normalizeRunDetail(raw: RunDetail): RunDetail {
  return {
    ...raw,
    graph: normalizeGraph(raw.graph),
    nodes: list(raw.nodes).map((row) => ({
      ...row,
      attempts: list(row.attempts),
      logs: list(row.logs),
    })),
    decisions: list(raw.decisions),
  };
}

export function normalizeWorkflowList(raw: WorkflowList): WorkflowList {
  return {
    ...raw,
    workflows: list(raw.workflows).map((row) => ({
      ...row,
      triggers: list(row.triggers),
      bots: list(row.bots),
    })),
    attention: list(raw.attention),
  };
}

export function normalizeChatMessage(raw: ChatMessage): ChatMessage {
  if (!raw.change) {
    return raw;
  }
  return {
    ...raw,
    change: {
      ...raw.change,
      added: list(raw.change.added),
      removed: list(raw.change.removed),
      changed: list(raw.change.changed),
    },
  };
}

function workflowRequest(
  method: string,
  path: string,
  body?: unknown
): Promise<Workflow> {
  return request<Workflow>(method, path, body).then(normalizeWorkflow);
}

const base = "/v1/workflows";

function wf(id: string): string {
  return base + "/" + encodeURIComponent(id);
}

export function listWorkflows(): Promise<WorkflowList> {
  return request<WorkflowList>("GET", base).then(normalizeWorkflowList);
}

export function getWorkflow(id: string): Promise<Workflow> {
  return workflowRequest("GET", wf(id));
}

/* API-WF-001: one delivery channel of the Message node. The server lists them
   in a stable order (web, telegram, then the rest by id); more (Discord,
   Slack) may appear later, so the UI renders whatever it returns. */
export interface MessageChannel {
  id: string;
  label: string;
  needs_agent: boolean;
  available: boolean;
  reason?: string;
}

export function getWorkflowChannels(): Promise<MessageChannel[]> {
  return request<{ channels: MessageChannel[] }>("GET", base + "/channels").then(
    (res) => list(res.channels)
  );
}

export function createWorkflow(body: {
  name: string;
  description?: string;
  guardian: string;
  graph?: Graph;
}): Promise<Workflow> {
  return workflowRequest("POST", base, body);
}

export interface UpdateWorkflowBody {
  base_version: number;
  name?: string;
  description?: string;
  guardian?: string;
  graph?: Graph;
  failure_default?: FailurePolicy;
  summary?: string;
}

export function updateWorkflow(
  id: string,
  body: UpdateWorkflowBody
): Promise<Workflow> {
  return workflowRequest("PUT", wf(id), body);
}

export function deleteWorkflow(id: string): Promise<void> {
  return request<void>("DELETE", wf(id));
}

export function listVersions(id: string): Promise<{ versions: VersionInfo[] }> {
  return request<{ versions: VersionInfo[] }>("GET", wf(id) + "/versions").then(
    (res) => ({ versions: list(res.versions) })
  );
}

export function restoreVersion(id: string, version: number): Promise<Workflow> {
  return workflowRequest("POST", wf(id) + "/restore", { version });
}

export function lockPreview(id: string): Promise<{ tools: LockTool[] }> {
  return request<{ tools: LockTool[] }>("GET", wf(id) + "/lock").then((res) => ({
    tools: normalizeLockTools(res.tools),
  }));
}

export function activateWorkflow(id: string, version: number): Promise<Workflow> {
  return workflowRequest("POST", wf(id) + "/activate", { version });
}

export function pauseWorkflow(id: string): Promise<Workflow> {
  return workflowRequest("POST", wf(id) + "/pause");
}

export function resumeWorkflow(id: string): Promise<Workflow> {
  return workflowRequest("POST", wf(id) + "/resume");
}

export function startRun(id: string, input?: unknown): Promise<Run> {
  return request<Run>(
    "POST",
    wf(id) + "/runs",
    input === undefined ? {} : { input }
  );
}

export function listRuns(
  id: string,
  options?: { limit?: number; before?: number }
): Promise<{ runs: Run[] }> {
  return request<{ runs: Run[] }>(
    "GET",
    wf(id) + "/runs" + queryString(options)
  ).then((res) => ({ runs: list(res.runs) }));
}

export function getRun(id: string, run: string | number): Promise<RunDetail> {
  return request<RunDetail>(
    "GET",
    wf(id) + "/runs/" + encodeURIComponent(String(run))
  ).then(normalizeRunDetail);
}

export function cancelRun(id: string, run: string | number): Promise<Run> {
  return request<Run>(
    "POST",
    wf(id) + "/runs/" + encodeURIComponent(String(run)) + "/cancel"
  );
}

export function answerDecision(
  id: string,
  decision: string,
  choice: string
): Promise<Run> {
  return request<Run>(
    "POST",
    wf(id) + "/decisions/" + encodeURIComponent(decision),
    { choice }
  );
}

export function getState(id: string): Promise<{ entries: StateEntry[] }> {
  return request<{ entries: StateEntry[] }>("GET", wf(id) + "/state").then(
    (res) => ({ entries: list(res.entries) })
  );
}

export function setState(
  id: string,
  key: string,
  value: unknown
): Promise<StateEntry> {
  return request<StateEntry>(
    "PUT",
    wf(id) + "/state/" + encodeURIComponent(key),
    { value }
  );
}

export function deleteState(id: string, key?: string): Promise<void> {
  return request<void>(
    "DELETE",
    wf(id) + "/state" + (key ? "/" + encodeURIComponent(key) : "")
  );
}

/* Spec 51 API: the guardian chat of a workflow is a real agent session.
   GET returns the session id ("" until first use) and the stored chat
   messages (legacy messages and change cards). */
export interface AssistantChat {
  session_id: string;
  messages: ChatMessage[];
}

export function getAssistant(id: string): Promise<AssistantChat> {
  return request<{ session_id?: string | null; messages?: ChatMessage[] | null }>(
    "GET",
    wf(id) + "/assistant"
  ).then((res) => ({
    session_id: res.session_id || "",
    messages: list(res.messages).map(normalizeChatMessage),
  }));
}

/* Ensures the guardian session exists (lazy create), so the UI can upload
   attachments before the first message. */
export function ensureAssistantSession(id: string): Promise<{ session_id: string }> {
  return request<{ session_id: string }>("POST", wf(id) + "/assistant/session");
}

export interface SendAssistantResponse {
  session_id: string;
  /* "started" or "queued", as the session message route answers. */
  turn: string;
  turn_id?: string;
}

/* Starts (or queues) an owner turn on the guardian session. attachments are
   the paths returned by the session attachment upload; the key is sent only
   when there are paths. */
export function sendAssistant(
  id: string,
  message: string,
  attachments?: string[]
): Promise<SendAssistantResponse> {
  const body: { message: string; attachments?: string[] } = { message };
  if (attachments && attachments.length > 0) {
    body.attachments = attachments;
  }
  return request<SendAssistantResponse>("POST", wf(id) + "/assistant", body);
}

/* The /new command: a fresh guardian session; the old one stays in History. */
export function newAssistantSession(id: string): Promise<{ session_id: string }> {
  return request<{ session_id: string }>("POST", wf(id) + "/assistant/new");
}

export function rotateWebhook(id: string): Promise<{ token: string }> {
  return request<{ token: string }>("POST", wf(id) + "/webhook/rotate");
}

export interface WorkflowChange {
  workflow_id: string;
  run_id?: string;
  /* Set when the stream reconnects after a hidden pause: the tab missed every
     change while it was gone, so the view must refetch what it shows. */
  refresh?: boolean;
}

export interface WorkflowStream {
  close: () => void;
}

/* API-WF-019: GET /v1/workflows/stream. Every `changed` event names the
   workflow (and run) that changed; callers refetch what they show. The reader
   reconnects after 1 s and ignores `: ping` comments. */
export function openWorkflowStream(
  onChange: (change: WorkflowChange) => void
): WorkflowStream {
  if (isSharedEventBusEnabled()) {
    const unsub = subscribeEventTopic("workflows", {
      onEvent(eventName, payload) {
        if (eventName !== "changed" || !payload || typeof payload !== "object") {
          return;
        }
        const change = payload as WorkflowChange;
        if (typeof change.workflow_id === "string") {
          onChange(change);
        }
      },
      onResume() {
        onChange({ workflow_id: "", refresh: true });
      },
    });
    return { close: unsub };
  }

  let closed = false;
  let controller: AbortController | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;

  /* A hidden tab releases its connection; on the next visible change the stream
     asks its view to refetch once (the pushed changes were missed) and
     reconnects. */
  const visibility = watchVisibility({
    onRelease: () => {
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
        retryTimer = null;
      }
      controller?.abort();
    },
    onResume: () => {
      onChange({ workflow_id: "", refresh: true });
      void connect();
    },
  });

  function scheduleReconnect(): void {
    if (!closed && !visibility.blocked()) {
      retryTimer = setTimeout(connect, 1000);
    }
  }

  function dispatchBlock(block: string): void {
    let eventName = "message";
    const dataLines: string[] = [];
    for (const rawLine of block.split("\n")) {
      const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
      if (!line || line.startsWith(":")) {
        continue;
      }
      const colon = line.indexOf(":");
      const field = colon >= 0 ? line.slice(0, colon) : line;
      let value = colon >= 0 ? line.slice(colon + 1) : "";
      if (value.startsWith(" ")) {
        value = value.slice(1);
      }
      if (field === "event") {
        eventName = value;
      } else if (field === "data") {
        dataLines.push(value);
      }
    }
    if (eventName !== "changed" || dataLines.length === 0) {
      return;
    }
    try {
      const payload = JSON.parse(dataLines.join("\n")) as WorkflowChange;
      if (payload && typeof payload.workflow_id === "string") {
        onChange(payload);
      }
    } catch {
      /* A broken frame is skipped; the next change refetches anyway. */
    }
  }

  async function connect(): Promise<void> {
    if (closed || visibility.blocked()) {
      return;
    }
    controller = new AbortController();
    let response: Response;
    try {
      response = await fetch(base + "/stream", {
        method: "GET",
        headers: { Accept: "text/event-stream" },
        credentials: "same-origin",
        signal: controller.signal,
      });
    } catch {
      scheduleReconnect();
      return;
    }
    if (!response.ok || !response.body) {
      scheduleReconnect();
      return;
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      while (!closed) {
        const result = await reader.read();
        if (result.done) {
          break;
        }
        buffer += decoder.decode(result.value, { stream: true });
        let index = buffer.indexOf("\n\n");
        while (index >= 0) {
          dispatchBlock(buffer.slice(0, index));
          buffer = buffer.slice(index + 2);
          index = buffer.indexOf("\n\n");
        }
      }
    } catch {
      /* Reconnect below. */
    }
    scheduleReconnect();
  }

  void connect();

  return {
    close() {
      closed = true;
      visibility.close();
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
      }
      if (controller) {
        controller.abort();
      }
    },
  };
}

/* Script Parse calls of spec #44 (API-SP-002..005). */

export interface ScriptProblem {
  code: string;
  message: string;
}

export interface ScriptTestResult {
  ok: boolean;
  output: unknown;
  problems: ScriptProblem[];
  logs: string[];
  duration_ms: number;
  sample: { source: "request" | "run"; run?: number };
}

export interface ScriptGenerateResult {
  feasible: boolean;
  reason: string;
  script: string;
  output: unknown;
  problems: ScriptProblem[];
  agreement?: number;
  tokens: number;
  /* Spec #45: the schemas with the guardian's kept rules merged in. */
  output_schema?: Record<string, unknown>;
  item_schema?: Record<string, unknown>;
}

export interface ScriptConvertCheck {
  run: number;
  ok: boolean;
  agreement: number;
  problems: ScriptProblem[];
}

export interface ScriptConvertResult {
  feasible: boolean;
  reason: string;
  node?: WfNode;
  checks: ScriptConvertCheck[];
  tokens: number;
}

export interface ScriptSuggestion {
  node_id: string;
  name: string;
  type: string;
  runs: number;
  avg_tokens: number;
  est_tokens_30d: number;
}

/* Sample source: a pasted input wins, else the node's input in run `run`,
   else the newest run that reached the node. */
export interface ScriptSample {
  input?: unknown;
  run?: number;
}

export function testScript(
  id: string,
  node: WfNode,
  sample: ScriptSample = {}
): Promise<ScriptTestResult> {
  return request<ScriptTestResult>("POST", wf(id) + "/script/test", { node, ...sample });
}

export function generateScript(
  id: string,
  node: WfNode,
  sample: ScriptSample = {},
  expected?: Record<string, unknown>
): Promise<ScriptGenerateResult> {
  return request<ScriptGenerateResult>("POST", wf(id) + "/script/generate", {
    node,
    ...sample,
    ...(expected ? { expected } : {}),
  });
}

export function convertNode(id: string, nodeId: string): Promise<ScriptConvertResult> {
  return request<ScriptConvertResult>("POST", wf(id) + "/script/convert", { node_id: nodeId });
}

export function scriptSuggestions(id: string): Promise<{ suggestions: ScriptSuggestion[] }> {
  return request<{ suggestions: ScriptSuggestion[] }>("GET", wf(id) + "/script/suggestions");
}
