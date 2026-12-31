import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";
import {
  listCodingAgents,
  resumeCodingAgent,
  subscribeCodingAgents,
  type CodingAgentsList,
} from "../api/workbench-agents";
import { restartWorkbenchCore } from "../api/workbench";
import { TooltipLayer } from "../ui/gr8r/tooltip-layer";
import { makeAsk, makeItem, makeList } from "./coding-agent-fixtures";
import { CodingAgentsTray } from "./coding-agent-tray";
import { resetCodingAgentsStore } from "./coding-agent-store";

vi.mock("../api/workbench-agents", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-agents")>()),
  listCodingAgents: vi.fn(),
  getCodingAgent: vi.fn(),
  answerCodingAgent: vi.fn(),
  stopCodingAgent: vi.fn(),
  resumeCodingAgent: vi.fn(),
  subscribeCodingAgents: vi.fn(),
}));

vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  restartWorkbenchCore: vi.fn(async () => ({ running: true })),
}));

vi.mock("./workbench-chat", () => ({
  ChatPane: (props: { sessionId: string; active: boolean; readOnly: boolean }) => (
    <div
      data-testid="chat-pane"
      data-session={props.sessionId}
      data-active={String(props.active)}
      data-readonly={String(props.readOnly)}
    />
  ),
}));

vi.mock("./workbench-term", () => ({
  TermPane: (props: { sessionId: string; mode: string }) => (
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

let pushList: ((list: CodingAgentsList) => void) | null = null;

beforeEach(() => {
  vi.clearAllMocks();
  setPhone(false);
  resetCodingAgentsStore();
  pushList = null;
  window.history.replaceState(null, "", "/");
  vi.mocked(listCodingAgents).mockResolvedValue(makeList());
  vi.mocked(subscribeCodingAgents).mockImplementation((_chatId, onList) => {
    pushList = onList;
    return () => {};
  });
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("CodingAgentsTray", () => {
  it("renders nothing when the chat has no coding agents", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, []));
    const { container } = render(<CodingAgentsTray chatId="s1" />);
    await waitFor(() => expect(listCodingAgents).toHaveBeenCalledWith("s1"));
    expect(container.querySelector(".cga-tray")).toBeNull();
  });

  it("lists the agents with the state words, counts and Needs you first", async () => {
    const working = makeItem({ id: "ca_1", name: "Import cURL", state: "working", branch: "feat/import-curl" });
    const needs = makeItem({
      id: "ca_2",
      name: "Import Insomnia",
      agent: "codex",
      state: "needs_owner",
      branch: "feat/import-insomnia",
      now: "Wants to push a branch",
      ask: makeAsk(),
    });
    const done = makeItem({ id: "ca_3", name: "Importer tests", agent: "omp", state: "done", branch: "feat/importer-tests", now: "14 tests added, all pass" });
    const failed = makeItem({ id: "ca_4", name: "Settings page", agent: "command-code", state: "failed", branch: "feat/settings", now: "Exited with code 1 while it was working" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({ core: "running" }, [working, needs, done, failed]));
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);

    expect(await screen.findByText("Coding agents")).toBeTruthy();
    expect(screen.getByText("1 working · 1 failed · 1 done")).toBeTruthy();
    expect(screen.getByText("1 needs you")).toBeTruthy();
    const names = Array.from(document.querySelectorAll(".cga-row-name")).map((node) => node.textContent);
    expect(names).toEqual(["Import Insomnia", "Import cURL", "Importer tests", "Settings page"]);
    expect(screen.getByText("Wants to push a branch")).toBeTruthy();
    expect(screen.getByText("Running go test ./importer/...")).toBeTruthy();
    expect(screen.getByText("Needs you")).toBeTruthy();
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText("Done")).toBeTruthy();
    expect(screen.getByText("Failed")).toBeTruthy();
    const branch = document.querySelector(".cga-branch");
    expect(branch?.getAttribute("data-tip")).toBe("feat/import-insomnia");
  });

  it("shows the overlap error of a working agent woken over another agent", async () => {
    const item = makeItem({
      id: "ca_overlap",
      name: "Claude One",
      state: "working",
      error: "another coding agent (Active B) is already working in /tmp/repo",
      now: "Working on new message",
    });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("another coding agent (Active B) is already working in /tmp/repo")).toBeTruthy();
  });

  it("folds to one line and opens again", async () => {
    render(<CodingAgentsTray chatId="s1" />);
    expect(await screen.findByText("Import cURL")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Fold coding agents" }));
    expect(screen.queryByText("Import cURL")).toBeNull();
    expect(screen.getByRole("button", { name: "Show coding agents" }).getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(screen.getByRole("button", { name: "Show coding agents" }));
    expect(screen.getByText("Import cURL")).toBeTruthy();
  });

  it("starts folded on a phone when more than three are at work", async () => {
    setPhone(true);
    const items = Array.from({ length: 4 }, (_, index) =>
      makeItem({ id: "ca_" + index, name: "Agent " + index, state: "working" })
    );
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, items));
    render(<CodingAgentsTray chatId="s1" />);
    expect(await screen.findByText("Coding agents")).toBeTruthy();
    expect(screen.queryByText("Agent 0")).toBeNull();
    expect(screen.getByRole("button", { name: "Show coding agents" }).getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(screen.getByRole("button", { name: "Show coding agents" }));
    expect(screen.getByText("Agent 0")).toBeTruthy();
  });

  it("starts open on a phone with three at work", async () => {
    setPhone(true);
    const items = Array.from({ length: 3 }, (_, index) =>
      makeItem({ id: "ca_" + index, name: "Agent " + index, state: "working" })
    );
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, items));
    render(<CodingAgentsTray chatId="s1" />);
    expect(await screen.findByText("Agent 0")).toBeTruthy();
  });

  it("opens the panel when a row is clicked and shows the chat view of its Workbench session", async () => {
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);
    fireEvent.click(await screen.findByRole("button", { name: /Open Import cURL, Claude Code, Working/ }));
    const panel = await screen.findByRole("dialog", { name: "Import cURL" });
    expect(within(panel).getByTestId("chat-pane").getAttribute("data-session")).toBe("wb_import_curl");
    expect(screen.getByRole("tab", { name: "Chat" }).getAttribute("aria-selected")).toBe("true");
  });

  it("shows the header button with the count and needs dot and opens the list", async () => {
    const slot = document.createElement("span");
    document.body.appendChild(slot);
    try {
      const items = [
        makeItem({ id: "ca_1", name: "Import cURL", state: "working" }),
        makeItem({ id: "ca_2", name: "Import Insomnia", state: "needs_owner", ask: makeAsk() }),
      ];
      vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, items));
      render(<CodingAgentsTray chatId="s1" agentSlot={slot} />);
      const button = await screen.findByRole("button", { name: "2 coding agents" });
      expect(slot.contains(button)).toBe(true);
      expect(button.querySelector(".cga-head-dot")).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Fold coding agents" }));
      fireEvent.click(button);
      expect(screen.getByText("Import Insomnia")).toBeTruthy();
    } finally {
      slot.remove();
    }
  });

  it("resumes a failed agent from the list and shows a refusal", async () => {
    const failed = makeItem({ id: "ca_1", name: "Settings page", state: "failed", can_resume: true });
    const resumed = makeItem({ id: "ca_1", name: "Settings page", state: "working", can_resume: false });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [failed]));
    vi.mocked(resumeCodingAgent).mockResolvedValue(resumed);
    const first = render(<CodingAgentsTray chatId="s1" />);
    fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [resumed]));
    await waitFor(() => expect(resumeCodingAgent).toHaveBeenCalledWith("s1", "ca_1"));
    expect(await screen.findByText("Working")).toBeTruthy();
    first.unmount();

    resetCodingAgentsStore();
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [failed]));
    vi.mocked(resumeCodingAgent).mockRejectedValue(new ApiError(409, "limit_reached", "All places taken"));
    render(<CodingAgentsTray chatId="s2" />);
    fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
    expect(await screen.findByText("All coding agent places are at work.")).toBeTruthy();
  });

  it("shows the core, locked and limit messages and starts the core", async () => {
    const items = [
      makeItem({ id: "ca_1", name: "A", state: "working" }),
      makeItem({ id: "ca_2", name: "B", state: "working" }),
      makeItem({ id: "ca_3", name: "C", state: "working" }),
    ];
    vi.mocked(listCodingAgents).mockResolvedValue(
      makeList({ core: "stopped", max_agents: 3, active: 3, can_control: false }, items)
    );
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("Control is locked on this device")).toBeTruthy();
    expect(screen.getByText("The Workbench is not running")).toBeTruthy();
    expect(screen.getByText("3 of 3 coding agents are at work")).toBeTruthy();
    expect(screen.getByText("postman-creater waits until one is done, or you stop one.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    await waitFor(() => expect(restartWorkbenchCore).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("button", { name: "Unlock" }));
    expect(window.location.hash).toBe("#/workbench");
  });

  it("shows the folder message with a link to the agent settings", async () => {
    const item = makeItem({ id: "ca_1", name: "A", state: "failed", error: "folder_not_allowed", folder: "~/coding/project/apikit" });
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [item]));
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);
    expect(await screen.findByText("apikit is not an allowed folder")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open settings" }).getAttribute("href")).toBe(
      "#/agents/postman-creater/workbench"
    );
  });

  it("announces a new Needs you once", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, [makeItem({ id: "ca_1", name: "Import cURL", state: "working" })]));
    render(<CodingAgentsTray chatId="s1" />);
    expect(await screen.findByText("Import cURL")).toBeTruthy();
    const live = document.querySelector('[aria-live="polite"]');
    expect(live?.textContent).toBe("");
    const next = makeList({}, [
      makeItem({ id: "ca_1", name: "Import cURL", state: "working" }),
      makeItem({ id: "ca_2", name: "Import Insomnia", state: "needs_owner", ask: makeAsk() }),
    ]);
    act(() => pushList?.(next));
    expect(live?.textContent).toBe("Import Insomnia needs you");
    if (live) live.textContent = "";
    act(() => pushList?.(next));
    expect(live?.textContent).toBe("");
  });

  it("does not announce a Needs you that was already there on load", async () => {
    vi.mocked(listCodingAgents).mockResolvedValue(
      makeList({}, [makeItem({ id: "ca_2", name: "Import Insomnia", state: "needs_owner", ask: makeAsk() })])
    );
    render(<CodingAgentsTray chatId="s1" />);
    expect(await screen.findByText("Import Insomnia")).toBeTruthy();
    expect(document.querySelector('[aria-live="polite"]')?.textContent).toBe("");
  });

  it("keeps the branch tooltip on screen at the window edge", async () => {
    const long = "feat/very-long-branch-name-that-should-be-shortened-before-buttons";
    vi.mocked(listCodingAgents).mockResolvedValue(
      makeList({}, [makeItem({ id: "ca_1", name: "Import cURL", branch: long })])
    );
    vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
    vi.spyOn(window, "innerHeight", "get").mockReturnValue(600);
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.getAttribute("role") === "tooltip") {
        return { left: 0, top: 0, right: 60, bottom: 20, width: 60, height: 20, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      }
      return { left: 760, top: 100, right: 800, bottom: 120, width: 40, height: 20, x: 760, y: 100, toJSON: () => ({}) } as DOMRect;
    });
    render(
      <>
        <CodingAgentsTray chatId="s1" />
        <TooltipLayer />
      </>
    );
    const branch = await waitFor(() => {
      const node = document.querySelector(".cga-branch");
      if (!node) throw new Error("no branch");
      return node as HTMLElement;
    });
    expect(branch.getAttribute("data-tip")).toBe(long);
    vi.useFakeTimers();
    const event = new Event("pointerover", { bubbles: true, cancelable: true });
    Object.defineProperty(event, "pointerType", { value: "mouse" });
    fireEvent(branch, event);
    act(() => {
      vi.advanceTimersByTime(400);
    });
    const tip = screen.getByRole("tooltip");
    const left = parseFloat(tip.style.left);
    expect(left).toBeGreaterThanOrEqual(8);
    expect(left + 60).toBeLessThanOrEqual(800 - 8);
  });

  it("renders all seven states across all six tools and navigates rows with arrow keys", async () => {
    const items = [
      makeItem({ id: "ca_1", name: "Release 0.2", agent: "codex", state: "needs_owner", now: "Wants to push a branch", ask: makeAsk() }),
      makeItem({ id: "ca_2", name: "Import cURL", agent: "claude-code", state: "starting", now: "Opening the worktree" }),
      makeItem({ id: "ca_3", name: "Import Insomnia", agent: "codex", state: "working", now: "Editing insomnia.go" }),
      makeItem({ id: "ca_4", name: "README examples", agent: "antigravity", state: "lana_answering", now: "Asked: which language?" }),
      makeItem({ id: "ca_5", name: "Settings page", agent: "command-code", state: "failed", now: "Exited with code 1" }),
      makeItem({ id: "ca_6", name: "Importer tests", agent: "omp", state: "done", now: "14 tests added, all pass" }),
      makeItem({ id: "ca_7", name: "Changelog", agent: "dsh", state: "stopped", now: "Stopped by you" }),
    ];
    vi.mocked(listCodingAgents).mockResolvedValue(makeList({}, items));
    render(<CodingAgentsTray chatId="s1" lanaAgent="postman-creater" />);

    expect(await screen.findByText("Lana is answering")).toBeTruthy();
    expect(screen.getByText("Starting")).toBeTruthy();
    const stoppedBadge = screen.getByText("Stopped").closest(".badge");
    expect(stoppedBadge?.querySelector(".dot")).toBeNull();
    const workingBadge = screen.getByText("Working").closest(".badge");
    expect(workingBadge?.querySelector(".dot")).toBeTruthy();
    expect(screen.getAllByRole("button", { name: "Resume" })).toHaveLength(1);

    const rows = Array.from(document.querySelectorAll<HTMLButtonElement>(".cga-row-open"));
    rows[0]?.focus();
    fireEvent.keyDown(screen.getByRole("list", { name: "Coding agents" }), { key: "ArrowDown" });
    expect(document.activeElement).toBe(rows[1]);
    fireEvent.keyDown(screen.getByRole("list", { name: "Coding agents" }), { key: "End" });
    expect(document.activeElement).toBe(rows[6]);
  });
});
