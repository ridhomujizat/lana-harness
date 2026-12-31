import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";
import {
  getCodingAgent,
  listCodingAgents,
  resumeCodingAgent,
  stopCodingAgent,
  subscribeCodingAgents,
} from "../api/workbench-agents";
import { makeDetail, makeItem, makeList, makeLogEntry } from "./coding-agent-fixtures";
import { CodingAgentPanel } from "./coding-agent-panel";
import { openCodingAgent, resetCodingAgentsStore } from "./coding-agent-store";

vi.mock("../api/workbench-agents", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-agents")>()),
  listCodingAgents: vi.fn(),
  getCodingAgent: vi.fn(),
  answerCodingAgent: vi.fn(),
  stopCodingAgent: vi.fn(),
  resumeCodingAgent: vi.fn(),
  subscribeCodingAgents: vi.fn(() => () => {}),
}));

vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  restartWorkbenchCore: vi.fn(async () => ({ running: true })),
}));

vi.mock("./workbench-chat", () => ({
  ChatPane: (props: { sessionId: string; active: boolean; readOnly: boolean; compact: boolean; onOpenTerminal: () => void }) => (
    <div
      data-testid="chat-pane"
      data-session={props.sessionId}
      data-active={String(props.active)}
      data-readonly={String(props.readOnly)}
      data-compact={String(props.compact)}
    >
      <button type="button" onClick={props.onOpenTerminal}>
        Open terminal
      </button>
    </div>
  ),
}));

vi.mock("./workbench-term", () => ({
  TermPane: (props: { sessionId: string; mode: string; onControlLost?: () => void }) => (
    <div data-testid="term-pane" data-session={props.sessionId} data-mode={props.mode} />
  ),
}));

function setPhone(phone: boolean): void {
  window.matchMedia = ((query: string) => ({
    matches: phone && query.includes("max-width"),
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia;
}

beforeEach(() => {
  vi.clearAllMocks();
  setPhone(false);
  resetCodingAgentsStore();
  window.history.replaceState(null, "", "/");
  vi.mocked(listCodingAgents).mockResolvedValue(makeList());
  vi.mocked(subscribeCodingAgents).mockReturnValue(() => {});
  vi.mocked(getCodingAgent).mockResolvedValue(makeDetail(makeItem()));
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("CodingAgentPanel", () => {
  it("shows Chat, then the same Workbench session in Terminal without restarting it", async () => {
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-session")).toBe("wb_import_curl");
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-active")).toBe("true");
    expect(within(panel).queryByTestId("term-pane")).toBeNull();

    fireEvent.click(within(panel).getByRole("tab", { name: "Terminal" }));
    expect(within(panel).getByTestId("term-pane").getAttribute("data-session")).toBe("wb_import_curl");
    expect(within(panel).getByTestId("term-pane").getAttribute("data-mode")).toBe("control");
    expect(within(panel).getByText("Same session as Chat. Type here, or switch back at any time.")).toBeTruthy();
    expect(within(panel).queryByTestId("chat-pane")).toBeNull();
    expect(stopCodingAgent).not.toHaveBeenCalled();
    expect(resumeCodingAgent).not.toHaveBeenCalled();

    fireEvent.click(within(panel).getByRole("tab", { name: "Chat" }));
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-session")).toBe("wb_import_curl");
    expect(stopCodingAgent).not.toHaveBeenCalled();
  });

  it("switches between the coding agents of this chat with the tabs", async () => {
    const first = makeItem({ id: "ca_1", name: "Import cURL", workbench_session: "wb_1" });
    const second = makeItem({ id: "ca_2", name: "Import Insomnia", agent: "codex", workbench_session: "wb_2" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [first, second]));
    openCodingAgent("s1", "ca_1");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    await screen.findByRole("dialog", { name: "Import cURL" });
    fireEvent.click(screen.getByRole("tab", { name: "Import Insomnia" }));
    const panel = await screen.findByRole("dialog", { name: "Import Insomnia" });
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-session")).toBe("wb_2");
    expect(screen.getByRole("tab", { name: "Import Insomnia" }).getAttribute("aria-selected")).toBe("true");
  });

  it("stops the agent and then offers Resume", async () => {
    const working = makeItem();
    const stopped = makeItem({ state: "stopped", can_resume: true, now: "Stopped by you" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [working]));
    vi.mocked(stopCodingAgent).mockResolvedValue(stopped);
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" />);
    await screen.findByRole("dialog", { name: "Import cURL" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [stopped]));
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    await waitFor(() => expect(stopCodingAgent).toHaveBeenCalledWith("s1", "ca_import_curl"));
    expect(await screen.findByRole("button", { name: "Resume" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    expect(screen.getByText("Stopped")).toBeTruthy();
  });

  it("offers Stop for a Done agent", async () => {
    const done = makeItem({ state: "done", can_resume: false, now: "Finished" });
    const stopped = makeItem({ state: "stopped", can_resume: true, now: "Stopped by you" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [done]));
    vi.mocked(stopCodingAgent).mockResolvedValue(stopped);
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    const stopButton = within(panel).getByRole("button", { name: "Stop" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [stopped]));
    fireEvent.click(stopButton);
    await waitFor(() => expect(stopCodingAgent).toHaveBeenCalledWith("s1", "ca_import_curl"));
    expect(await screen.findByText("Stopped")).toBeTruthy();
  });

  it("shows the overlap to the owner when a Done agent is woken over another agent", async () => {
    const item = makeItem({
      state: "working",
      error: "another coding agent (Active B) is already working in /tmp/repo",
      now: "Working on new message",
    });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(within(panel).getByText("Another coding agent is working in this folder")).toBeTruthy();
    expect(within(panel).getByText("another coding agent (Active B) is already working in /tmp/repo")).toBeTruthy();
  });

  it("resumes a failed agent and shows the limit refusal", async () => {
    const failed = makeItem({ state: "failed", can_resume: true, error: "Exited with code 1" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [failed]));
    vi.mocked(resumeCodingAgent).mockRejectedValue(new ApiError(409, "limit_reached", "All places taken"));
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" />);
    await screen.findByRole("dialog", { name: "Import cURL" });
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(resumeCodingAgent).toHaveBeenCalledWith("s1", "ca_import_curl"));
    expect(await screen.findByText("All coding agent places are at work. Wait for one to finish, or stop one.")).toBeTruthy();
    expect(screen.getByText("That did not work")).toBeTruthy();
  });

  it("links Open in Workbench to the same session", async () => {
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" />);
    const link = await screen.findByRole("link", { name: "Open in Workbench" });
    expect(link.getAttribute("href")).toBe("#/workbench?session=wb_import_curl");
  });

  it("shows who answered what, with the Lana agent's name for rule and agent answers", async () => {
    const item = makeItem({ answers: 3 });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    vi.mocked(getCodingAgent).mockResolvedValue(
      makeDetail(item, {
        log: [
          makeLogEntry({ ask_id: "a1", by: "rule", who: "", asked: "Trust this folder", answer: "Yes, this once", class: "light", reason: "its own worktree" }),
          makeLogEntry({ ask_id: "a2", by: "agent", who: "postman-creater", asked: '"Keep the old format?"', answer: "jangan ubah format", quote: "jangan ubah format", class: "light", reason: "owner words" }),
          makeLogEntry({ ask_id: "a3", by: "owner", who: "", asked: "git push -u origin feat/import-insomnia", answer: "No", class: "heavy", reason: "publishes" }),
        ],
      })
    );
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    fireEvent.click(within(panel).getByRole("button", { name: /Answers 3/ }));
    await waitFor(() => expect(getCodingAgent).toHaveBeenCalledWith("s1", "ca_import_curl"));
    expect(await screen.findByRole("table", { name: "Answers for Import cURL" })).toBeTruthy();
    expect(screen.getAllByText("postman-creater").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText("You said: jangan ubah format")).toBeTruthy();
    expect(screen.getByText("You")).toBeTruthy();
    expect(screen.getByText("Light: its own worktree")).toBeTruthy();
    expect(screen.getByText("Heavy: publishes")).toBeTruthy();
    expect(screen.getByText("No")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Back to the agent" }));
    expect(within(panel).getByTestId("chat-pane")).toBeTruthy();
  });

  it("watches only when control is locked on this device", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({ can_control: false }));
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(within(panel).getByText("Control is locked on this device")).toBeTruthy();
    expect(within(panel).getByRole("button", { name: "Stop" }).hasAttribute("disabled")).toBe(true);
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-readonly")).toBe("true");
    fireEvent.click(within(panel).getByRole("tab", { name: "Terminal" }));
    expect(within(panel).getByTestId("term-pane").getAttribute("data-mode")).toBe("view");
  });

  it("shows the folder message with Open settings", async () => {
    const item = makeItem({ state: "failed", error: "folder_not_allowed", folder: "~/coding/project/apikit" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    openCodingAgent("s1", "ca_import_curl");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(within(panel).getByText("apikit is not an allowed folder")).toBeTruthy();
    expect(within(panel).getByRole("link", { name: "Open settings" }).getAttribute("href")).toBe(
      "#/agents/postman-creater/workbench"
    );
  });

  it("fills the screen on a phone with the back button, Stop icon, menu and key bar", async () => {
    setPhone(true);
    const first = makeItem({ id: "ca_1", name: "Import cURL", workbench_session: "wb_1", answers: 2 });
    const second = makeItem({ id: "ca_2", name: "Import Insomnia", agent: "codex", workbench_session: "wb_2" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [first, second]));
    openCodingAgent("s1", "ca_1");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(panel.className).toContain("is-phone");
    expect(within(panel).getByRole("button", { name: "Back" })).toBeTruthy();
    expect(within(panel).queryByRole("tab", { name: "Import Insomnia" })).toBeNull();
    expect(within(panel).getByRole("button", { name: "Stop" })).toBeTruthy();
    expect(within(panel).queryByRole("link", { name: "Open in Workbench" })).toBeNull();
    fireEvent.click(within(panel).getByRole("button", { name: "More actions" }));
    const open = await screen.findByRole("menuitem", { name: "Open in Workbench" });
    fireEvent.click(open);
    expect(window.location.hash).toBe("#/workbench?session=wb_1");

    fireEvent.click(within(panel).getByRole("tab", { name: "Terminal" }));
    expect(within(panel).getByTestId("term-pane").getAttribute("data-mode")).toBe("control");
    expect(document.querySelector(".wb-keybar")).toBeTruthy();
    expect(within(panel).queryByText("Same session as Chat. Type here, or switch back at any time.")).toBeNull();
    fireEvent.click(within(panel).getByRole("button", { name: "Back" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Import cURL" })).toBeNull());
  });

  it("supports keyboard arrow keys on the agent tabs and Chat/Terminal switch, plus switching agents on phone and dsh terminal note", async () => {
    const first = makeItem({ id: "ca_1", name: "Import cURL", workbench_session: "wb_1" });
    const second = makeItem({ id: "ca_2", name: "Changelog", agent: "dsh", workbench_session: "wb_2" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [first, second]));
    openCodingAgent("s1", "ca_1");
    const desktop = render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    let panel = await screen.findByRole("dialog", { name: "Import cURL" });

    const agentTabs = within(panel).getByRole("tablist", { name: "Coding agents in this chat" });
    fireEvent.keyDown(agentTabs, { key: "ArrowRight" });
    panel = await screen.findByRole("dialog", { name: "Changelog" });
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-session")).toBe("wb_2");

    const viewTabs = within(panel).getByRole("tablist", { name: "Coding agent view" });
    fireEvent.keyDown(viewTabs, { key: "ArrowRight" });
    expect(within(panel).getByTestId("term-pane").getAttribute("data-session")).toBe("wb_2");
    expect(within(panel).getByText(/Simple terminal view by Lana/)).toBeTruthy();
    desktop.unmount();

    setPhone(true);
    openCodingAgent("s1", "ca_1");
    render(<CodingAgentPanel chatId="s1" lanaAgent="postman-creater" />);
    const phonePanel = await screen.findByRole("dialog", { name: "Import cURL" });
    fireEvent.click(within(phonePanel).getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Changelog/ }));
    expect(await screen.findByRole("dialog", { name: "Changelog" })).toBeTruthy();
  });
});
