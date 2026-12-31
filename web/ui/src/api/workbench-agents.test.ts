import { beforeEach, describe, expect, it, vi } from "vitest";
import { request } from "./client";
import { isSharedEventBusEnabled, subscribeEventTopic, type TopicSubscriptionHandlers } from "./event-bus";
import {
  answerCodingAgent,
  getCodingAgent,
  listCodingAgents,
  resumeCodingAgent,
  stopCodingAgent,
  subscribeCodingAgents,
  type CodingAgentAsk,
  type CodingAgentsList,
} from "./workbench-agents";

vi.mock("./client", () => ({ request: vi.fn() }));
vi.mock("./event-bus", () => ({
  isSharedEventBusEnabled: vi.fn(() => true),
  subscribeEventTopic: vi.fn(() => () => {}),
}));

const requestMock = vi.mocked(request);
const topicMock = vi.mocked(subscribeEventTopic);
const enabledMock = vi.mocked(isSharedEventBusEnabled);

beforeEach(() => {
  vi.clearAllMocks();
  enabledMock.mockReturnValue(true);
  topicMock.mockReturnValue(() => {});
});

describe("api/workbench-agents", () => {
  it("reads the list of a chat and fills null arrays", async () => {
    requestMock.mockResolvedValue({
      core: "running",
      max_agents: 3,
      active: 1,
      can_control: true,
      items: [
        {
          id: "ca_7k2m",
          name: "Import cURL",
          agent: "claude-code",
          workbench_session: "wb_1",
          chat: "s1",
          repo: "~/coding/project/apikit",
          folder: "~/coding/project/apikit",
          worktree: true,
          branch: "feat/import-curl",
          state: "needs_owner",
          now: "Wants to push a branch",
          full_auto: false,
          answers: 4,
          ask: {
            ask_id: "ask_1",
            kind: "permission",
            title: "Codex wants to push a branch",
            body: "git push",
            options: null,
            class: "heavy",
            reason: "publishes code",
            asked_at: "2026-12-29T14:18:00Z",
          },
          error: "",
          can_resume: false,
          started_at: "2026-12-29T14:00:00Z",
          ended_at: null,
        },
      ],
    } as unknown as CodingAgentsList);
    const list = await listCodingAgents("ses 1");
    expect(requestMock).toHaveBeenCalledWith("GET", "/v1/sessions/ses%201/coding-agents");
    expect(list.items[0]?.ask?.options).toEqual([]);
    expect(list.items[0]?.ask?.ask_id).toBe("ask_1");
    expect(list.items[0]?.worktree).toBe(true);
  });

  it("reads one coding agent with its assignment and answer log", async () => {
    requestMock.mockResolvedValue({
      id: "ca_1",
      name: "Import cURL",
      agent: "codex",
      state: "done",
      log: [{ at: "2026-12-29T14:09:00Z", ask_id: "a1", by: "rule", who: "postman-creater", asked: "go build ./...", answer: "Yes, this once", class: "light", reason: "build", quote: "" }],
    });
    const detail = await getCodingAgent("s1", "ca/1");
    expect(requestMock).toHaveBeenCalledWith("GET", "/v1/sessions/s1/coding-agents/ca%2F1");
    expect(detail.assignment).toBe("");
    expect(detail.log[0]?.answer).toBe("Yes, this once");
  });

  it("answers with an option or a text and drops empty fields", async () => {
    requestMock.mockResolvedValue({ id: "ca_1" });
    await answerCodingAgent("s1", "ca_1", { ask_id: "ask_1", option: "1" });
    expect(requestMock).toHaveBeenCalledWith("POST", "/v1/sessions/s1/coding-agents/ca_1/answer", {
      ask_id: "ask_1",
      option: "1",
    });
    await answerCodingAgent("s1", "ca_1", { ask_id: "ask_1", option: "2", text: "Do this" });
    expect(requestMock).toHaveBeenLastCalledWith("POST", "/v1/sessions/s1/coding-agents/ca_1/answer", {
      ask_id: "ask_1",
      option: "2",
      text: "Do this",
    });
  });

  it("stops and resumes through the two API-WBA-007 routes", async () => {
    requestMock.mockResolvedValue({ id: "ca_1", state: "stopped" });
    await stopCodingAgent("s1", "ca_1");
    expect(requestMock).toHaveBeenCalledWith("POST", "/v1/sessions/s1/coding-agents/ca_1/stop");
    requestMock.mockResolvedValue({ id: "ca_1", state: "starting" });
    await resumeCodingAgent("s1", "ca_1");
    expect(requestMock).toHaveBeenLastCalledWith("POST", "/v1/sessions/s1/coding-agents/ca_1/resume");
  });

  it("subscribes to coding_agents:<chat id> and accepts the full list payload", () => {
    let handlers: TopicSubscriptionHandlers | null = null;
    topicMock.mockImplementation((_topic, h) => {
      handlers = h;
      return () => {};
    });
    const seen: CodingAgentsList[] = [];
    const stop = subscribeCodingAgents("s1", (list) => seen.push(list));
    expect(topicMock).toHaveBeenCalledWith("coding_agents:s1", expect.any(Object));
    handlers!.onEvent("coding_agents", {
      core: "running",
      max_agents: 3,
      active: 1,
      can_control: true,
      items: [{ id: "ca_1", name: "Import cURL", state: "working", ask: { ask_id: "a1", options: null } }],
    });
    expect(seen).toHaveLength(1);
    expect(seen[0]?.items[0]?.name).toBe("Import cURL");
    expect((seen[0]?.items[0]?.ask as CodingAgentAsk).options).toEqual([]);
    stop();
  });

  it("does nothing when the shared event bus is off", () => {
    enabledMock.mockReturnValue(false);
    const stop = subscribeCodingAgents("s1", () => {});
    expect(topicMock).not.toHaveBeenCalled();
    stop();
  });
});
