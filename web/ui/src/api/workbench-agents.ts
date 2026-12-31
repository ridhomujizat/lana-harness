import { request } from "./client";
import { isSharedEventBusEnabled, subscribeEventTopic } from "./event-bus";

/* Spec 101 API-WBA-004 to API-WBA-008: the coding agents a Lana agent runs in
   the Workbench. The routes live on the owning chat's daemon. */

export type CodingAgentTool =
  | "claude-code"
  | "codex"
  | "antigravity"
  | "command-code"
  | "omp"
  | "dsh"
  | string;

export type CodingAgentState =
  | "starting"
  | "working"
  | "lana_answering"
  | "needs_owner"
  | "done"
  | "failed"
  | "stopped";

export type CodingAgentClass = "light" | "heavy";

export interface CodingAgentOption {
  key: string;
  label: string;
  description?: string;
}

export interface CodingAgentAsk {
  ask_id: string;
  kind: "permission" | "question" | string;
  title: string;
  body: string;
  options: CodingAgentOption[];
  class: CodingAgentClass | string;
  reason: string;
  asked_at: string;
}

export interface CodingAgentItem {
  id: string;
  name: string;
  agent: CodingAgentTool;
  workbench_session: string;
  chat: string;
  repo: string;
  folder: string;
  worktree: boolean;
  branch: string;
  state: CodingAgentState;
  now: string;
  full_auto: boolean;
  answers: number;
  ask: CodingAgentAsk | null;
  error: string;
  can_resume: boolean;
  started_at: string;
  ended_at: string | null;
}

export interface CodingAgentsList {
  core: "running" | "stopped" | string;
  max_agents: number;
  active: number;
  can_control: boolean;
  items: CodingAgentItem[];
}

export interface CodingAgentLogEntry {
  at: string;
  ask_id: string;
  by: "rule" | "agent" | "owner" | "terminal" | string;
  who: string;
  asked: string;
  answer: string;
  class: CodingAgentClass | string;
  reason: string;
  quote: string;
}

export interface CodingAgentDetail extends CodingAgentItem {
  assignment: string;
  log: CodingAgentLogEntry[];
}

export interface CodingAgentAnswerInput {
  ask_id: string;
  option?: string;
  text?: string;
}

function base(chatId: string, agentId?: string): string {
  const root = "/v1/sessions/" + encodeURIComponent(chatId) + "/coding-agents";
  return agentId ? root + "/" + encodeURIComponent(agentId) : root;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function textOf(value: unknown): string {
  return typeof value === "string" ? value : value === undefined || value === null ? "" : String(value);
}

/* A Go nil slice arrives as null: the views read arrays. */
export function normalizeAsk(raw: unknown): CodingAgentAsk | null {
  if (!isRecord(raw)) {
    return null;
  }
  const options = Array.isArray(raw.options)
    ? raw.options.filter(isRecord).map((option) => ({
        key: textOf(option.key),
        label: textOf(option.label),
        description: option.description ? textOf(option.description) : undefined,
      }))
    : [];
  return {
    ask_id: textOf(raw.ask_id),
    kind: textOf(raw.kind),
    title: textOf(raw.title),
    body: textOf(raw.body),
    options,
    class: textOf(raw.class),
    reason: textOf(raw.reason),
    asked_at: textOf(raw.asked_at),
  };
}

export function normalizeCodingAgent(raw: unknown): CodingAgentItem {
  const value = isRecord(raw) ? raw : {};
  return {
    id: textOf(value.id),
    name: textOf(value.name),
    agent: textOf(value.agent),
    workbench_session: textOf(value.workbench_session),
    chat: textOf(value.chat),
    repo: textOf(value.repo),
    folder: textOf(value.folder),
    worktree: value.worktree === true,
    branch: textOf(value.branch),
    state: (textOf(value.state) || "starting") as CodingAgentState,
    now: textOf(value.now),
    full_auto: value.full_auto === true,
    answers: Number(value.answers) || 0,
    ask: normalizeAsk(value.ask),
    error: textOf(value.error),
    can_resume: value.can_resume === true,
    started_at: textOf(value.started_at),
    ended_at: value.ended_at ? textOf(value.ended_at) : null,
  };
}

export function normalizeCodingAgentsList(raw: unknown): CodingAgentsList {
  const value = isRecord(raw) ? raw : {};
  const items = Array.isArray(value.items) ? value.items.map(normalizeCodingAgent) : [];
  return {
    core: textOf(value.core) || "running",
    max_agents: Number(value.max_agents) || 0,
    active: Number(value.active) || 0,
    can_control: value.can_control !== false,
    items,
  };
}

export function normalizeCodingAgentDetail(raw: unknown): CodingAgentDetail {
  const item = normalizeCodingAgent(raw);
  const value = isRecord(raw) ? raw : {};
  const log = Array.isArray(value.log)
    ? value.log.filter(isRecord).map((entry) => ({
        at: textOf(entry.at),
        ask_id: textOf(entry.ask_id),
        by: textOf(entry.by),
        who: textOf(entry.who),
        asked: textOf(entry.asked),
        answer: textOf(entry.answer),
        class: textOf(entry.class),
        reason: textOf(entry.reason),
        quote: textOf(entry.quote),
      }))
    : [];
  return {
    ...item,
    assignment: textOf(value.assignment),
    log,
  };
}

/* API-WBA-004. */
export function listCodingAgents(chatId: string): Promise<CodingAgentsList> {
  return request<CodingAgentsList>("GET", base(chatId)).then(normalizeCodingAgentsList);
}

/* API-WBA-005. */
export function getCodingAgent(chatId: string, agentId: string): Promise<CodingAgentDetail> {
  return request<CodingAgentDetail>("GET", base(chatId, agentId)).then(normalizeCodingAgentDetail);
}

/* API-WBA-006. */
export function answerCodingAgent(
  chatId: string,
  agentId: string,
  input: CodingAgentAnswerInput
): Promise<CodingAgentItem> {
  const payload: CodingAgentAnswerInput = { ask_id: input.ask_id };
  if (input.option !== undefined) {
    payload.option = input.option;
  }
  if (input.text !== undefined) {
    payload.text = input.text;
  }
  return request<CodingAgentItem>("POST", base(chatId, agentId) + "/answer", payload).then(
    normalizeCodingAgent
  );
}

/* API-WBA-007. */
export function stopCodingAgent(chatId: string, agentId: string): Promise<CodingAgentItem> {
  return request<CodingAgentItem>("POST", base(chatId, agentId) + "/stop").then(
    normalizeCodingAgent
  );
}

/* API-WBA-007. */
export function resumeCodingAgent(chatId: string, agentId: string): Promise<CodingAgentItem> {
  return request<CodingAgentItem>("POST", base(chatId, agentId) + "/resume").then(
    normalizeCodingAgent
  );
}

function looksLikeList(payload: unknown): boolean {
  if (!isRecord(payload)) {
    return false;
  }
  return Array.isArray(payload.items) || typeof payload.core === "string";
}

/* API-WBA-008: topic coding_agents:<chat id> on /v1/events/ws. The payload is
   the full body of API-WBA-004. A reconnect sends the current body first. */
export function subscribeCodingAgents(
  chatId: string,
  onList: (list: CodingAgentsList) => void,
  onError?: () => void
): () => void {
  if (!chatId || !isSharedEventBusEnabled()) {
    return () => {};
  }
  return subscribeEventTopic("coding_agents:" + chatId, {
    onEvent(_eventName, payload) {
      if (looksLikeList(payload)) {
        onList(normalizeCodingAgentsList(payload));
      }
    },
    onError() {
      onError?.();
    },
  });
}
