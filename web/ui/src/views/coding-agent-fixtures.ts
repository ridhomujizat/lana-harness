import type { JobNoticePayload } from "../api/sessions";
import type {
  CodingAgentAsk,
  CodingAgentDetail,
  CodingAgentItem,
  CodingAgentLogEntry,
  CodingAgentsList,
} from "../api/workbench-agents";

/* Spec 101 test doubles: the answers of API-WBA-004 to API-WBA-009. */

const NOW = "2026-12-29T10:00:00Z";

export function makeAsk(over: Partial<CodingAgentAsk> = {}): CodingAgentAsk {
  return {
    ask_id: "ask_1",
    kind: "permission",
    title: "Codex wants to push a branch",
    body: "git push -u origin feat/import-insomnia",
    options: [
      { key: "1", label: "Yes, this once" },
      { key: "2", label: "No, and tell Codex what to do" },
    ],
    class: "heavy",
    reason: "publishes code",
    asked_at: new Date(Date.now() - 2 * 60_000).toISOString(),
    ...over,
  };
}

export function makeItem(over: Partial<CodingAgentItem> = {}): CodingAgentItem {
  return {
    id: "ca_import_curl",
    name: "Import cURL",
    agent: "claude-code",
    workbench_session: "wb_import_curl",
    chat: "s1",
    repo: "~/coding/project/apikit",
    folder: "~/coding/project/apikit",
    worktree: true,
    branch: "feat/import-curl",
    state: "working",
    now: "Running go test ./importer/...",
    full_auto: false,
    answers: 4,
    ask: null,
    error: "",
    can_resume: false,
    started_at: NOW,
    ended_at: null,
    ...over,
  };
}

export function makeList(
  over: Partial<CodingAgentsList> = {},
  items?: CodingAgentItem[]
): CodingAgentsList {
  const list = items ?? [makeItem()];
  return {
    core: "running",
    max_agents: 3,
    active: list.filter((item) => ["starting", "working", "lana_answering", "needs_owner"].includes(item.state)).length,
    can_control: true,
    items: list,
    ...over,
  };
}

export function makeLogEntry(over: Partial<CodingAgentLogEntry> = {}): CodingAgentLogEntry {
  return {
    at: "2026-12-29T14:09:00Z",
    ask_id: "ask_1",
    by: "agent",
    who: "postman-creater",
    asked: "go build ./...",
    answer: "Yes, this once",
    class: "light",
    reason: "build",
    quote: "",
    ...over,
  };
}

export function makeDetail(
  item: CodingAgentItem,
  over: Partial<CodingAgentDetail> = {}
): CodingAgentDetail {
  return {
    ...item,
    assignment: "Add a cURL importer in curl.go.",
    log: [makeLogEntry()],
    ...over,
  };
}

export function makeJob(over: Partial<JobNoticePayload> = {}): JobNoticePayload {
  return {
    id: "ca_import_insomnia",
    command: "Import Insomnia",
    status: "needs_owner",
    exit_code: 0,
    tail: "",
    label: "Codex wants to push a branch",
    kind: "coding_agent",
    notices: ["ntc_1"],
    agents: [{ id: "ca_import_insomnia", event: "ask", ask_id: "ask_1" }],
    ...over,
  };
}
