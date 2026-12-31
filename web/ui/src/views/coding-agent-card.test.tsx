import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ApiError } from "../api/client";
import { jobNoticeOf } from "../lib/format";
import {
  answerCodingAgent,
  getCodingAgent,
  listCodingAgents,
  subscribeCodingAgents,
} from "../api/workbench-agents";
import { makeAsk, makeDetail, makeItem, makeJob, makeList, makeLogEntry } from "./coding-agent-fixtures";
import { CodingAgentJobNotice } from "./coding-agent-card";
import { JobNoticeLine } from "./job-notice";
import { resetCodingAgentsStore, useCodingAgents } from "./coding-agent-store";
import { paneView, setPaneView } from "./workbench-chat-view";

vi.mock("../api/workbench-agents", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-agents")>()),
  listCodingAgents: vi.fn(),
  getCodingAgent: vi.fn(),
  answerCodingAgent: vi.fn(),
  stopCodingAgent: vi.fn(),
  resumeCodingAgent: vi.fn(),
  subscribeCodingAgents: vi.fn(() => () => {}),
}));

function insomniaAsk(over: Parameters<typeof makeAsk>[0] = {}) {
  return makeAsk({
    ask_id: "ask_1",
    title: "Codex wants to push a branch",
    body: "git push -u origin feat/import-insomnia",
    reason: "publishes code",
    ...over,
  });
}

function insomniaItem(over: Parameters<typeof makeItem>[0] = {}) {
  return makeItem({
    id: "ca_import_insomnia",
    name: "Import Insomnia",
    agent: "codex",
    workbench_session: "wb_import_insomnia",
    branch: "feat/import-insomnia",
    state: "needs_owner",
    now: "Wants to push a branch",
    ask: insomniaAsk(),
    ...over,
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  resetCodingAgentsStore();
  vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [insomniaItem()]));
  vi.mocked(subscribeCodingAgents).mockReturnValue(() => {});
  vi.mocked(getCodingAgent).mockResolvedValue(makeDetail(insomniaItem({ ask: null, state: "working" })));
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("CodingAgentJobNotice", () => {
  it("prevents answering when control is locked", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({ can_control: false }, [insomniaItem()]));
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" />);
    const answer = await screen.findByRole("button", { name: "1. Yes, this once" });
    expect(answer.hasAttribute("disabled")).toBe(true);
    fireEvent.click(answer);
    expect(answerCodingAgent).not.toHaveBeenCalled();
    expect(screen.getByText("Control is locked on this device.")).toBeTruthy();
  });

  it("does not claim a request was answered when its details fail to load", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [insomniaItem({ ask: null, state: "working" })]));
    vi.mocked(getCodingAgent).mockRejectedValue(new Error("unavailable"));
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" />);
    await waitFor(() => expect(getCodingAgent).toHaveBeenCalled());
    expect(screen.queryByText("Answered")).toBeNull();
  });

  it("draws the heavy request card from the live list", async () => {
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("git push -u origin feat/import-insomnia")).toBeTruthy();
    expect(screen.getByText("Codex wants to push a branch")).toBeTruthy();
    expect(screen.getAllByText(/Import Insomnia/).length).toBeGreaterThanOrEqual(1);
    expect(
      screen.getByText(
        "Passed to you because it publishes code. postman-creater may only answer light requests."
      )
    ).toBeTruthy();
    expect(screen.getByText("Needs you")).toBeTruthy();
    expect(await screen.findByRole("button", { name: "1. Yes, this once" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "2. No, and tell Codex what to do" })).toBeTruthy();
    expect(screen.getByText("Import Insomnia waits. The other agents go on.")).toBeTruthy();
    expect(screen.getByRole("button", { name: /Open Codex/ })).toBeTruthy();
  });

  it("answers option 1 and then shows who answered and what", async () => {
    const updated = insomniaItem({ ask: null, state: "working", now: "Running tests" });
    vi.mocked(answerCodingAgent).mockImplementation(async () => {
      vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [updated]));
      return updated;
    });
    vi.mocked(getCodingAgent).mockResolvedValue(
      makeDetail(updated, {
        log: [
          makeLogEntry({
            ask_id: "ask_1",
            by: "agent",
            who: "postman-creater",
            asked: "git push -u origin feat/import-insomnia",
            answer: "Yes, this once",
            class: "light",
            reason: "build",
          }),
        ],
      })
    );
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    fireEvent.click(await screen.findByRole("button", { name: "1. Yes, this once" }));
    await waitFor(() =>
      expect(answerCodingAgent).toHaveBeenCalledWith("s1", "ca_import_insomnia", {
        ask_id: "ask_1",
        option: "1",
      })
    );
    expect(await screen.findByText("postman-creater: Yes, this once")).toBeTruthy();
    expect(screen.getByText("Light: build")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "1. Yes, this once" })).toBeNull();
  });

  it("asks what to do for the second option and sends option and text", async () => {
    const updated = insomniaItem({ ask: null, state: "working" });
    vi.mocked(answerCodingAgent).mockImplementation(async () => {
      vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [updated]));
      return updated;
    });
    vi.mocked(getCodingAgent).mockResolvedValue(makeDetail(updated, { log: [] }));
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    fireEvent.click(await screen.findByRole("button", { name: "2. No, and tell Codex what to do" }));
    const box = await screen.findByPlaceholderText("Tell Codex what to do…");
    fireEvent.change(box, { target: { value: "Use a new branch" } });
    fireEvent.click(screen.getByRole("button", { name: "Send 2" }));
    await waitFor(() =>
      expect(answerCodingAgent).toHaveBeenCalledWith("s1", "ca_import_insomnia", {
        ask_id: "ask_1",
        option: "2",
        text: "Use a new branch",
      })
    );
  });

  it("takes a free answer for a question without options", async () => {
    const question = insomniaAsk({
      kind: "question",
      title: "Which language for the examples?",
      body: "README examples",
      options: [],
      reason: "scope choice",
    });
    const item = insomniaItem({ ask: question });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    const updated = insomniaItem({ ask: null, state: "working" });
    vi.mocked(answerCodingAgent).mockImplementation(async () => {
      vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [updated]));
      return updated;
    });
    vi.mocked(getCodingAgent).mockResolvedValue(makeDetail(updated, { log: [] }));
    render(<CodingAgentJobNotice job={makeJob({ label: "Which language for the examples?" })} chatId="s1" />);
    const box = await screen.findByPlaceholderText("Write your answer…");
    fireEvent.change(box, { target: { value: "Go" } });
    fireEvent.click(screen.getByRole("button", { name: "Send answer" }));
    await waitFor(() =>
      expect(answerCodingAgent).toHaveBeenCalledWith("s1", "ca_import_insomnia", {
        ask_id: "ask_1",
        text: "Go",
      })
    );
  });

  it("says when the ask is gone and refreshes the list", async () => {
    vi.mocked(answerCodingAgent).mockRejectedValue(new ApiError(409, "ask_gone", "The ask changed"));
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    fireEvent.click(await screen.findByRole("button", { name: "1. Yes, this once" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("That request was already answered or changed. The list is up to date.")).toBeTruthy();
    await waitFor(() => expect(listCodingAgents).toHaveBeenCalledTimes(2));
  });

  it("shows who answered and what when the ask is no longer open", async () => {
    const settled = insomniaItem({ ask: null, state: "working", answers: 1 });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [settled]));
    vi.mocked(getCodingAgent).mockResolvedValue(
      makeDetail(settled, {
        log: [
          makeLogEntry({
            ask_id: "ask_1",
            by: "owner",
            who: "",
            asked: "git push -u origin feat/import-insomnia",
            answer: "No",
            class: "heavy",
            reason: "publishes",
          }),
        ],
      })
    );
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("You answered: No")).toBeTruthy();
    expect(screen.getByText("Heavy: publishes")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "1. Yes, this once" })).toBeNull();
    expect(screen.getByRole("button", { name: /Open Codex/ })).toBeTruthy();
  });

  it("shows the Lana agent allowed for a rule answer in the card", async () => {
    const settled = insomniaItem({ ask: null, state: "working", answers: 1 });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [settled]));
    vi.mocked(getCodingAgent).mockResolvedValue(
      makeDetail(settled, {
        log: [
          makeLogEntry({
            ask_id: "ask_1",
            by: "rule",
            who: "",
            asked: "go build ./...",
            answer: "Yes, this once",
            class: "light",
            reason: "build",
          }),
        ],
      })
    );
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("postman-creater: Yes, this once")).toBeTruthy();
  });

  it("keeps finished, failed and wake limit notices as one line", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, []));
    const finished = makeJob({
      label: "OMP finished",
      command: "Importer tests · 14 tests added",
      status: "exited",
      agents: [{ id: "ca_1", event: "finished" }],
    });
    const first = render(<CodingAgentJobNotice job={finished} chatId="s1" />);
    expect(screen.getByText("OMP finished")).toBeTruthy();
    expect(screen.getByText("Importer tests · 14 tests added")).toBeTruthy();
    expect(first.container.querySelector(".job-notice.tone-ok")).toBeTruthy();
    first.unmount();

    const failed = makeJob({ label: "Codex failed", agents: [{ id: "ca_1", event: "failed" }] });
    const second = render(<CodingAgentJobNotice job={failed} chatId="s1" />);
    expect(second.container.querySelector(".job-notice.tone-err")).toBeTruthy();
    second.unmount();

    const wake = makeJob({ label: "Codex still needs you", agents: [{ id: "ca_1", event: "wake_limit" }] });
    const third = render(<CodingAgentJobNotice job={wake} chatId="s1" />);
    expect(third.container.querySelector(".job-notice.tone-wait")).toBeTruthy();
  });

  it("is reached from JobNoticeLine and keeps the API-WBA-009 fields", async () => {
    const parsed = jobNoticeOf({
      job: {
        id: "ca_import_insomnia",
        command: "Import Insomnia",
        status: "needs_owner",
        exit_code: 0,
        tail: "",
        label: "Codex wants to push a branch",
        kind: "coding_agent",
        notices: ["ntc_1"],
        agents: [{ id: "ca_import_insomnia", event: "ask", ask_id: "ask_1" }],
      },
    });
    expect(parsed?.kind).toBe("coding_agent");
    expect(parsed?.notices).toEqual(["ntc_1"]);
    expect(parsed?.agents).toEqual([{ id: "ca_import_insomnia", event: "ask", ask_id: "ask_1" }]);
    render(<JobNoticeLine job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("Codex wants to push a branch")).toBeTruthy();
    expect(screen.getByText("git push -u origin feat/import-insomnia")).toBeTruthy();
  });

  it("offers Open terminal for an unreadable permission screen and renders joined ask notices", async () => {
    setPaneView("wb_import_insomnia", "chat");
    const unreadable = insomniaItem({
      ask: insomniaAsk({
        ask_id: "ask_screen",
        kind: "permission",
        title: "Command Code waits in the terminal",
        options: [],
        reason: "could not read the screen",
      }),
    });
    const second = makeItem({
      id: "ca_2",
      name: "Import cURL",
      agent: "claude-code",
      workbench_session: "wb_2",
      state: "needs_owner",
      ask: makeAsk({ ask_id: "ask_2", title: "Claude wants to delete fixtures", body: "rm -rf testdata/old" }),
    });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [unreadable, second]));

    let opened: string | null = null;
    function Probe() {
      opened = useCodingAgents("s1").openId;
      return null;
    }

    render(
      <>
        <Probe />
        <CodingAgentJobNotice
          job={makeJob({
            label: "OMP finished · 2 requests need you",
            agents: [
              { id: "ca_omp", event: "finished" },
              { id: "ca_import_insomnia", event: "ask", ask_id: "ask_screen" },
              { id: "ca_2", event: "ask", ask_id: "ask_2" },
            ],
          })}
          chatId="s1"
          lanaAgent="postman-creater"
        />
      </>
    );

    expect(await screen.findByText("Command Code waits in the terminal")).toBeTruthy();
    expect(screen.getByText("Claude wants to delete fixtures")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Open terminal" }));
    expect(opened).toBe("ca_import_insomnia");
    expect(paneView("wb_import_insomnia", false)).toBe("terminal");
  });

  it("does not put 'it' before a noun reason", async () => {
    const item = insomniaItem({ ask: insomniaAsk({ reason: "git push" }) });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    render(<CodingAgentJobNotice job={makeJob()} chatId="s1" lanaAgent="postman-creater" />);
    expect(
      await screen.findByText(
        "Passed to you because of git push. postman-creater may only answer light requests."
      )
    ).toBeTruthy();
    expect(screen.queryByText(/because it git push/)).toBeNull();
  });
});
