import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTasks: vi.fn(),
  listTaskEvents: vi.fn(),
  listBoards: vi.fn(),
  listChoices: vi.fn(),
  createTask: vi.fn(),
  createBoard: vi.fn(),
  importBoard: vi.fn(),
  previewTaskAction: vi.fn(),
  runTaskAction: vi.fn(),
  getOrchestrationSettings: vi.fn(),
}));

vi.mock("../api/projects", async (orig) => ({
  ...(await orig<typeof import("../api/projects")>()),
  listProjectChats: vi.fn(),
}));
vi.mock("../api/turns", async (orig) => ({
  ...(await orig<typeof import("../api/turns")>()),
  sendMessage: vi.fn(),
}));

import { ApiError } from "../api/client";
import { sendMessage } from "../api/turns";
import {
  createBoard,
  createTask,
  getOrchestrationSettings,
  importBoard,
  listBoards,
  listChoices,
  listTaskEvents,
  listTasks,
  normalizeBoard,
  normalizeSettings,
  normalizeTask,
  previewTaskAction,
  runTaskAction,
} from "../api/orchestration";
import type { Impact } from "../api/orchestration";
import { listProjectChats } from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { ProjectSessionTask, ProjectTasks } from "./project-tasks";
import { DEFAULT_STAGES } from "./task-model";

const PROJECT = { id: "postmen", name: "Postmen", folder: "/code/postmen", lead: "lana", members: [] } as unknown as Project;
const BOARD = normalizeBoard({ id: "b1", name: "Main", revision: 1, is_default: true, stages: DEFAULT_STAGES });

const task = (id: string, title: string, over: object = {}) =>
  normalizeTask({
    id,
    title,
    state: "running",
    stage_id: "in_progress",
    board_id: "b1",
    revision: 2,
    coordinator: "lana",
    allowed_actions: ["move"],
    progress: { completed: 1, total: 3 },
    ...over,
  });

const clean: Impact = { preview_id: "p1", summary: "", consequences: [], blockers: [], permissions: [], tasks: [], removed_stages: [] };

function phone(on: boolean): void {
  vi.stubGlobal(
    "matchMedia",
    vi.fn((query: string) => ({ matches: on, media: query, addEventListener: () => {}, removeEventListener: () => {} }))
  );
}

beforeEach(() => {
  vi.unstubAllGlobals();
  window.location.hash = "#/projects/postmen/tasks";
  for (const fn of [listTasks, listTaskEvents, listBoards, listChoices, createTask, createBoard, importBoard, previewTaskAction, runTaskAction, getOrchestrationSettings]) {
    vi.mocked(fn as () => unknown).mockReset();
  }
  vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings({ revision: 1 }));
  vi.mocked(listTasks).mockResolvedValue({
    tasks: [
      task("t1", "Export CSV", { key: "PM-1" }),
      task("t2", "Old idea", { key: "PM-2", state: "canceled", stage_id: "todo" }),
      task("t3", "Write the tests", { key: "PM-3", parent_task_id: "t1" }),
      task("t4", "Pick a logo", { key: "PM-4", state: "needs_input", stage_id: "need_you" }),
    ],
    cursor: 1,
  });
  vi.mocked(listTaskEvents).mockResolvedValue({ events: [], cursor: 1 });
  vi.mocked(listBoards).mockResolvedValue([BOARD]);
  vi.mocked(listChoices).mockResolvedValue([]);
  vi.mocked(previewTaskAction).mockResolvedValue(clean);
  vi.mocked(runTaskAction).mockImplementation((_scope, t) => Promise.resolve({ ...t, revision: t.revision + 1, stage_id: "review" }));
});

describe("ProjectTasks board", () => {
  it("shows the five default columns in order, with each card in its column", async () => {
    render(<ProjectTasks project={PROJECT} />);
    const board = await screen.findByRole("group", { name: "Main" });
    const columns = within(board).getAllByRole("region");
    expect(columns.map((c) => c.getAttribute("aria-label"))).toEqual(["Todo", "In Progress", "Review", "Need You", "Done"]);
    expect(within(columns[1]!).getByText("Export CSV")).toBeTruthy();
    expect(within(columns[1]!).getByText("PM-1")).toBeTruthy();
    expect(within(columns[1]!).getByText("1/3")).toBeTruthy();
    expect(within(columns[3]!).getByText("Pick a logo")).toBeTruthy();
    expect(within(columns[3]!).getByText("PM-4")).toBeTruthy();
    /* Board picker and Board settings are visible buttons even with one board. */
    expect(screen.getByRole("combobox", { name: "Board" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Board settings" })).toBeTruthy();
  });

  it("shows a table in List view on desktop and grouped sections on a phone", async () => {
    const { unmount } = render(<ProjectTasks project={PROJECT} />);
    await screen.findByText("Export CSV");
    fireEvent.click(screen.getByRole("tab", { name: "List" }));
    const table = screen.getByRole("table", { name: "Main tasks" });
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Task",
      "Assigned to",
      "Status",
      "Progress",
      "Actions",
    ]);
    expect(within(table).getByText("Export CSV")).toBeTruthy();
    expect(within(table).getByText("PM-1")).toBeTruthy();
    expect(within(table).getAllByText("1/3")).toHaveLength(2);
    unmount();

    phone(true);
    window.localStorage.removeItem("lana.tasks.view.phone");
    render(<ProjectTasks project={PROJECT} />);
    await screen.findByText("Export CSV");
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByRole("region", { name: "In Progress" })).toBeTruthy();
    expect(screen.getByText(/PM-1/)).toBeTruthy();
  });

  it("asks the lead in the task's own chat to change the plan, and opens that chat", async () => {
    vi.mocked(sendMessage).mockResolvedValue({ turn: "t" });
    vi.mocked(listProjectChats).mockResolvedValue([{ session_id: "chat-1", agent: "lana" }] as ProjectChat[]);
    vi.mocked(listTasks).mockResolvedValue({
      tasks: [task("t1", "Export CSV", { key: "PM-1", source_session_id: "chat-1", allowed_actions: ["revise_plan"] })],
      cursor: 1,
    });
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByText("Export CSV"));
    const box = await screen.findByRole("textbox", { name: "Change to the plan" });
    fireEvent.change(box, { target: { value: "Make the sidebar collapse" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => expect(window.location.hash).toBe("#/projects/postmen/chats/lana?session=chat-1"));
    expect(sendMessage).toHaveBeenCalledWith("chat-1", "Change the plan of Lana task PM-1 (plan version 0): Make the sidebar collapse");
    expect(runTaskAction).not.toHaveBeenCalled();
  });

  it("closes only the menu on Escape, not the task below it", async () => {
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("t1", "Export CSV", { key: "PM-1", allowed_actions: ["set_priority"] })], cursor: 1 });
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByText("Export CSV"));
    fireEvent.click(await screen.findByRole("button", { name: "Normal priority" }));
    expect(screen.getByRole("menuitemradio", { name: /High/ })).toBeTruthy();
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    expect(screen.queryByRole("menuitemradio", { name: /High/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Normal priority" })).toBe(document.activeElement);
  });

  it("hides canceled and child tasks until they are asked for", async () => {
    render(<ProjectTasks project={PROJECT} />);
    await screen.findByText("Export CSV");
    expect(screen.queryByText("Old idea")).toBeNull();
    expect(screen.queryByText("Write the tests")).toBeNull();
    expect(screen.getByText("1 child task")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Board actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Show canceled tasks/ }));
    expect(screen.getByText("Old idea")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Board actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Show child tasks/ }));
    expect(screen.getByText("Write the tests")).toBeTruthy();
  });

  it("moves a card from its menu: preview first, then the move", async () => {
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByRole("button", { name: "Move Export CSV" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Move to Review" }));
    await waitFor(() => expect(runTaskAction).toHaveBeenCalledTimes(1));
    expect(vi.mocked(previewTaskAction).mock.calls[0]?.[2]).toEqual({ action: "move", stage_id: "review" });
    expect(vi.mocked(runTaskAction).mock.calls[0]?.[2]).toEqual({ action: "move", stage_id: "review", preview_id: "p1" });
  });

  it("asks before a dropped card with consequences moves", async () => {
    vi.mocked(previewTaskAction).mockResolvedValue({ ...clean, consequences: ["The running step stops"] });
    render(<ProjectTasks project={PROJECT} />);
    const card = (await screen.findByText("Export CSV")).closest("li")!;
    const dataTransfer = { setData: vi.fn(), effectAllowed: "", dropEffect: "" };
    fireEvent.dragStart(card, { dataTransfer });
    const review = screen.getByRole("region", { name: "Review" });
    fireEvent.dragOver(review, { dataTransfer });
    fireEvent.drop(review, { dataTransfer });
    expect(await screen.findByText("The running step stops")).toBeTruthy();
    expect(runTaskAction).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Move to Review" }));
    await waitFor(() => expect(runTaskAction).toHaveBeenCalledTimes(1));
  });

  it("opens a task beside the board, names it in the link, and closes back", async () => {
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByText("Export CSV"));
    const panel = await screen.findByRole("dialog", { name: "Export CSV" });
    expect(window.location.hash).toBe("#/projects/postmen/tasks?task=t1");
    expect(within(panel).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Graph", "Activity"]);
    expect(screen.getByRole("group", { name: "Main" })).toBeTruthy();
    fireEvent.click(within(panel).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(window.location.hash).toBe("#/projects/postmen/tasks");
  });

  it("opens the task a link names", async () => {
    window.location.hash = "#/projects/postmen/tasks?task=t4";
    render(<ProjectTasks project={PROJECT} />);
    expect(await screen.findByRole("dialog", { name: "Pick a logo" })).toBeTruthy();
  });

  it("follows a link to another task while the page is open", async () => {
    window.location.hash = "#/projects/postmen/tasks";
    render(<ProjectTasks project={PROJECT} />);
    await screen.findByRole("button", { name: "New task" });
    expect(screen.queryByRole("dialog")).toBeNull();
    act(() => {
      window.location.hash = "#/projects/postmen/tasks?task=t4";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(await screen.findByRole("dialog", { name: "Pick a logo" })).toBeTruthy();
  });

  it("creates a task on the shown board", async () => {
    const made = task("t9", "Fix the parser");
    vi.mocked(createTask).mockResolvedValue(made);
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByRole("button", { name: "New task" }));
    fireEvent.change(screen.getByRole("textbox", { name: "What do you want done?" }), { target: { value: "Fix the parser\nIt drops commas" } });
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() =>
      expect(vi.mocked(createTask).mock.calls[0]?.[1]).toEqual({
        title: "Fix the parser",
        brief: "Fix the parser\nIt drops commas",
        board_id: "b1",
      })
    );
  });

  it("creates a board from the standard stages", async () => {
    vi.mocked(createBoard).mockResolvedValue(normalizeBoard({ id: "b2", name: "Bugs", stages: DEFAULT_STAGES }));
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByRole("button", { name: "Board actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "New board" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), { target: { value: "Bugs" } });
    fireEvent.click(screen.getByRole("button", { name: "Create board" }));
    await waitFor(() => expect(vi.mocked(createBoard).mock.calls[0]?.[1]).toEqual({ name: "Bugs", source: "default" }));
    expect((await screen.findByRole("combobox", { name: "Board" })).textContent).toContain("Bugs");
  });

  it("creates a video board whose publishing needs a brand review, the owner and a receipt", async () => {
    vi.mocked(createBoard).mockResolvedValue(normalizeBoard({ id: "b3", name: "Reels", stages: DEFAULT_STAGES }));
    render(<ProjectTasks project={PROJECT} />);
    fireEvent.click(await screen.findByRole("button", { name: "Board actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "New board" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), { target: { value: "Reels" } });
    fireEvent.click(screen.getByRole("radio", { name: /Video content/ }));
    fireEvent.click(screen.getByRole("button", { name: "Create board" }));
    await waitFor(() => expect(createBoard).toHaveBeenCalledTimes(1));
    const input = vi.mocked(createBoard).mock.calls[0]![1];
    expect(input.source).toBe("draft");
    expect(input.stages?.flatMap((s) => s.gates ?? []).map((g) => g.kind)).toEqual([
      "agent_review",
      "human_approval",
      "publication_receipt",
    ]);
  });

  it("refuses a file that is not a board without sending it", async () => {
    render(<ProjectTasks project={PROJECT} />);
    await screen.findByText("Export CSV");
    const file = new File(["not json"], "notes.json", { type: "application/json" });
    Object.defineProperty(file, "text", { value: () => Promise.resolve("not json") });
    fireEvent.change(document.querySelector('input[type="file"]')!, { target: { files: [file] } });
    expect(await screen.findByText(/notes.json is not a board file/)).toBeTruthy();
    expect(importBoard).not.toHaveBeenCalled();
  });

  it("keeps an imported board off until it is checked", async () => {
    vi.mocked(listBoards).mockResolvedValue([normalizeBoard({ id: "b1", name: "Main", inactive: true, is_default: true, stages: DEFAULT_STAGES })]);
    render(<ProjectTasks project={PROJECT} />);
    expect(await screen.findByText(/This board is off/)).toBeTruthy();
    expect((screen.getByRole("button", { name: "New task" }) as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("ProjectTasks view and states", () => {
  it("starts as a list on a phone and remembers a choice for that layout only", async () => {
    phone(true);
    const { unmount } = render(<ProjectTasks project={PROJECT} />);
    await screen.findByText("Export CSV");
    expect(screen.queryByRole("group", { name: "Main" })).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: "Board" }));
    expect(screen.getByRole("group", { name: "Main" })).toBeTruthy();
    expect(window.localStorage.getItem("lana.tasks.view.phone")).toBe("board");
    expect(window.localStorage.getItem("lana.tasks.view.desktop")).toBeNull();
    unmount();
  });

  it("explains a daemon without tasks and checks again", async () => {
    vi.mocked(listTasks).mockRejectedValueOnce(new ApiError(404, "not_found", "No route"));
    render(<ProjectTasks project={PROJECT} />);
    expect(await screen.findByText("Tasks are not available")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    expect(await screen.findByText("Export CSV")).toBeTruthy();
  });

  it("still places every task when the boards cannot load", async () => {
    vi.mocked(listBoards).mockRejectedValue(new ApiError(500, "internal_error", "Database is locked"));
    render(<ProjectTasks project={PROJECT} />);
    expect(await screen.findByText(/Database is locked/)).toBeTruthy();
    expect(screen.getByRole("region", { name: "In Progress" })).toBeTruthy();
  });
});

describe("ProjectSessionTask", () => {
  it("keeps the task compact and opens details without leaving the chat", async () => {
    window.location.hash = "#/projects/postmen/chats/lana?session=s1";
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("t1", "Export CSV", { key: "PM-1", source_session_id: "s1" })], cursor: 1 });
    render(<ProjectSessionTask project={PROJECT} sessionId="s1" />);
    const bar = await screen.findByRole("button", { name: /Export CSV/ });
    expect(bar.textContent).toContain("1/3");
    expect(screen.queryByRole("dialog")).toBeNull();
    bar.focus();
    fireEvent.click(bar);
    const drawer = screen.getByRole("dialog", { name: "Export CSV" });
    expect(within(drawer).getByText("Progress")).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(bar);
    expect(window.location.hash).toBe("#/projects/postmen/chats/lana?session=s1");
    fireEvent.click(bar);
    fireEvent.click(screen.getByRole("button", { name: "Open in Tasks" }));
    expect(window.location.hash).toBe("#/projects/postmen/tasks?task=t1&view=overview");
  });

  it("counts 20 chat tasks once each, even during lead recovery", async () => {
    const tasks = Array.from({ length: 20 }, (_, i) => task(String(i), "Job " + i, {
      source_session_id: "many", state: i < 7 ? "done" : i < 9 ? "needs_input" : "running",
      repair_pending: i < 10, decisions: i === 10 ? [{ id: "q", status: "with_lead" }] : [],
      plan: { nodes: [{ id: "a", state: i === 11 ? "queued" : "passed", retry_count: 1 }] },
    }));
    vi.mocked(listTasks).mockResolvedValue({ tasks, cursor: 1 });
    render(<ProjectSessionTask project={PROJECT} sessionId="many" />);
    const picker = await screen.findByRole("button", { name: /20 tasks in this chat, 2 need you · 3 recovering · 8 running · 7 done/ });
    fireEvent.click(picker);
    const menu = within(screen.getByRole("menu"));
    expect(menu.getAllByText("Recovering")).toHaveLength(3);
    expect(menu.getAllByRole("menuitemradio")).toHaveLength(13);
  });

  it("prioritizes pending decisions, folds finished tasks and remembers a choice for this chat", async () => {
    const mine = { source_session_id: "multi" };
    const tasks = [
      task("a", "New dashboard", { ...mine, created_at: "2026-12-30T10:00:00Z" }),
      task("b", "Approve access", { ...mine, decisions: [{ id: "d", kind: "plan_approval", status: "pending" }] }),
      task("c", "Finished export", { ...mine, state: "done" }),
      task("d", "Canceled import", { ...mine, state: "canceled" }),
      task("e", "Another chat", { source_session_id: "other" }),
    ];
    vi.mocked(listTasks).mockResolvedValue({ tasks, cursor: 1 });
    const view = render(<ProjectSessionTask project={PROJECT} sessionId="multi" />);
    const picker = await screen.findByRole("button", { name: /4 tasks in this chat/ });
    expect(screen.getByRole("button", { name: /Approve access/ }).textContent).toContain("Needs you");
    fireEvent.click(picker);
    const menu = within(screen.getByRole("menu"));
    const rows = menu.getAllByRole("menuitemradio");
    expect(rows).toHaveLength(2);
    expect(rows[0]?.textContent).toContain("Approve access");
    expect(menu.queryByText("Another chat")).toBeNull();
    fireEvent.click(menu.getByRole("menuitem", { name: /Finished \(2\)/ }));
    expect(menu.getAllByRole("menuitemradio")).toHaveLength(4);
    fireEvent.click(menu.getByRole("menuitemradio", { name: /New dashboard/ }));
    expect(screen.queryByRole("menu")).toBeNull();
    expect(screen.getByRole("dialog", { name: "New dashboard" })).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    view.unmount();
    render(<ProjectSessionTask project={PROJECT} sessionId="multi" />);
    expect(await screen.findByRole("button", { name: /New dashboard/ })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /4 tasks in this chat/ }));
    expect(screen.getByRole("menuitemradio", { name: /New dashboard/ }).getAttribute("aria-checked")).toBe("true");
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("shows nothing for an ordinary chat", async () => {
    const { container } = render(<ProjectSessionTask project={PROJECT} sessionId="s1" />);
    await waitFor(() => expect(listTaskEvents).toHaveBeenCalled());
    expect(container.innerHTML).toBe("");
  });
});
