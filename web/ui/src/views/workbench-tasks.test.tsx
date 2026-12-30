import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTasks: vi.fn(),
  listBoards: vi.fn(),
  listTaskEvents: vi.fn(),
  listChoices: vi.fn(),
  createTask: vi.fn(),
  getOrchestrationSettings: vi.fn(),
  listTriggers: vi.fn(),
  readAttemptOutput: vi.fn(),
}));

import { ApiError } from "../api/client";
import {
  createTask,
  getOrchestrationSettings,
  listBoards,
  listChoices,
  listTaskEvents,
  listTasks,
  listTriggers,
  normalizeSettings,
  normalizeTask,
  readAttemptOutput,
} from "../api/orchestration";
import { chatSay } from "../api/workbench-chat";
import { SessionTaskBar, tasksCountText, WbTasksContext, useWorkbenchTasks } from "./workbench-tasks";
import type { UseWorkbenchTasksInput } from "./workbench-tasks";
import { setTaskFolders } from "./workbench-task-folder";
import { TaskStrip } from "./workbench-task-strip";

vi.mock("../api/workbench-chat", async (original) => ({ ...(await original<object>()), chatSay: vi.fn() }));

const TASK = normalizeTask({
  id: "task_csv",
  title: "Export CSV",
  state: "running",
  revision: 1,
  source_session_id: "s1",
  coordinator: "claude-code",
  plan: { nodes: [{ id: "q", title: "Filtered query", state: "running", assignee: "claude-code", depends_on: [] }], edges: [] },
  attempts: [{ id: "a1", node_id: "q", state: "running", session_id: "s1", branch: "csv" }],
  progress: { completed: 0, total: 1 },
});

/* The page's part: one side panel with the Tasks tab. */
function Page({ onOpenChange, ...props }: Partial<UseWorkbenchTasksInput> & { chat?: string; onOpenChange?: (open: boolean) => void }) {
  const [open, setOpen] = useState(false);
  const [maximized, setMaximized] = useState(false);
  const change = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };
  const tasks = useWorkbenchTasks({
    spaceId: "sp",
    phone: false,
    dir: "",
    focused: { id: "s2", title: "Fix login", agent: true },
    hasSession: () => true,
    hasAgent: () => true,
    openSession: () => {},
    panelOpen: open,
    open,
    maximized,
    onShow: () => change(true),
    onClose: () => change(false),
    ...props,
  });
  return (
    <WbTasksContext.Provider value={tasks.context}>
      <button type="button" aria-label={["Tasks", tasksCountText(tasks.tab)].filter(Boolean).join(", ")} onClick={() => change(!open)} />
      {props.dir ? <TaskStrip dir={props.dir} /> : null}
      <SessionTaskBar sessionId={props.chat ?? "s1"} />
      {open ? (
        <aside aria-label="Session panel">
          <button type="button" onClick={() => setMaximized(!maximized)}>{maximized ? "Restore panel" : "Maximize panel"}</button>
          {tasks.tab.content}
        </aside>
      ) : null}
      {tasks.dialog}
    </WbTasksContext.Provider>
  );
}

/* The bar above the chat, then the graph of the task in the panel. */
const bar = () => screen.findByRole("button", { name: /Export CSV/ });
const openGraph = async () => {
  fireEvent.click(await bar());
  fireEvent.click(await within(panel()).findByRole("button", { name: "View graph" }));
};
const panel = () => screen.getByRole("complementary", { name: "Session panel" });

beforeEach(() => {
  for (const fn of [listTasks, listTaskEvents, listChoices, createTask, getOrchestrationSettings, listTriggers]) {
    vi.mocked(fn as () => unknown).mockReset();
  }
  vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings({ revision: 1, coordinator: "claude-code" }));
  vi.mocked(listTriggers).mockResolvedValue([]);
  vi.mocked(listTasks).mockResolvedValue({ tasks: [TASK], cursor: 1 });
  vi.mocked(listTaskEvents).mockResolvedValue({ events: [], cursor: 1 });
  vi.mocked(listChoices).mockResolvedValue([]);
  vi.mocked(listBoards).mockResolvedValue([]);
});

describe("a terminal in the folder of a project's task", () => {
  const dir = "/p/.lana-worktrees/app/task_06hb-owner-17";
  beforeEach(() => {
    setTaskFolders([{ dir, project_id: "rutin", project: "Rutin", task_id: "task_timer", key: "RUT-2", title: "Timer fokus", taken_over: true }]);
    const timer = { ...TASK, id: "task_timer", title: "Timer fokus" };
    vi.mocked(listTasks).mockImplementation(async (scope) => ({ tasks: scope.kind === "project" ? [timer] : [TASK], cursor: 1 }));
  });

  it("shows the task beside the terminal as its project does, and hides it again", async () => {
    render(<Page dir={dir} />);
    expect(vi.mocked(listTasks).mock.calls.every(([scope]) => scope.kind === "workbench")).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Task details" }));
    expect(await within(panel()).findByRole("tab", { name: /Overview/, selected: true })).toBeTruthy();
    expect(within(panel()).getByRole("heading", { name: "Timer fokus" })).toBeTruthy();
    expect(vi.mocked(listTasks).mock.calls.at(-1)?.[0]).toEqual({ kind: "project", id: "rutin", device: undefined });
    expect(within(panel()).getByRole("link", { name: "Open in Rutin" }).getAttribute("href")).toBe("#/projects/rutin/tasks?task=task_timer");
    fireEvent.click(screen.getByRole("button", { name: "Hide details" }));
    expect(screen.queryByRole("complementary", { name: "Session panel" })).toBeNull();
  });

  it("goes back to the tasks of the space, and follows the focused terminal", async () => {
    const r = render(<Page dir={dir} />);
    fireEvent.click(screen.getByRole("button", { name: /^Tasks/ }));
    await within(panel()).findByRole("heading", { name: "Timer fokus" });
    r.rerender(<Page dir="/p/app" />);
    expect(await within(panel()).findByText("Export CSV")).toBeTruthy();
    r.rerender(<Page dir={dir} />);
    fireEvent.click(await within(panel()).findByRole("button", { name: "Tasks" }));
    expect(await within(panel()).findByText("Export CSV")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Task details" })).toBeTruthy();
  });
});

describe("Workbench tasks", () => {
  it("asks for the tasks of the space, never for a project", async () => {
    render(<Page />);
    await bar();
    expect(vi.mocked(listTasks).mock.calls[0]?.[0]).toEqual({ kind: "workbench", spaceId: "sp", device: undefined });
  });

  it("shows the bar only in the conversation that started the task", async () => {
    render(<Page chat="s2" />);
    await waitFor(() => expect(screen.getByRole("button", { name: "Tasks, 1 working" })).toBeTruthy());
    expect(screen.queryByRole("button", { name: /Export CSV/ })).toBeNull();
  });

  it("opens and closes the task from the bar, as in a project chat", async () => {
    render(<Page />);
    fireEvent.click(await bar());
    expect(within(panel()).getByRole("tab", { name: /Overview/, selected: true })).toBeTruthy();
    const summary = screen.getByRole("button", { name: /Export CSV/, expanded: true });
    fireEvent.click(summary);
    expect(screen.queryByRole("complementary", { name: "Session panel" })).toBeNull();
  });

  it("opens the task from the bar, with no session tab row, project or board", async () => {
    const onOpenChange = vi.fn();
    render(<Page onOpenChange={onOpenChange} />);
    await openGraph();
    expect(onOpenChange).toHaveBeenLastCalledWith(true);
    expect(within(panel()).getByRole("group", { name: "Graph of Export CSV" })).toBeTruthy();
    expect(within(panel()).queryByRole("tab", { name: /Chat|Terminal|Changes/ })).toBeNull();
    expect(panel().textContent).not.toMatch(/project|board/i);
  });

  it("shows the graph and the activity together when maximized", async () => {
    render(<Page />);
    await openGraph();
    fireEvent.click(within(panel()).getByRole("button", { name: "Maximize panel" }));
    expect(within(panel()).getByRole("group", { name: /Graph of/ })).toBeTruthy();
    expect(within(panel()).getByRole("region", { name: "Activity" })).toBeTruthy();
    fireEvent.click(within(panel()).getByRole("button", { name: "Restore panel" }));
    expect(within(panel()).queryByRole("region", { name: "Activity" })).toBeNull();
  });

  it("opens a worker's own session from its step", async () => {
    const openSession = vi.fn();
    render(<Page openSession={openSession} />);
    await openGraph();
    const graph = within(panel()).getByRole("group", { name: /Graph of/ });
    fireEvent.click(within(graph).getByRole("button", { name: /Filtered query/ }));
    fireEvent.click(within(panel()).getByRole("button", { name: "Go to terminal" }));
    expect(openSession).toHaveBeenCalledWith("s1");
  });

  it("shows a background worker's terminal in its step", async () => {
    vi.mocked(readAttemptOutput).mockResolvedValue({ available: true, text: "$ go test\n  ok\n", next: 15, running: true });
    render(<Page hasSession={() => false} />);
    await openGraph();
    const graph = within(panel()).getByRole("group", { name: /Graph of/ });
    fireEvent.click(within(graph).getByRole("button", { name: /Filtered query/ }));
    expect(readAttemptOutput).not.toHaveBeenCalled();
    fireEvent.click(within(panel()).getByRole("button", { name: "Show terminal" }));
    const terminal = await within(panel()).findByRole("region", { name: "Terminal" });
    expect(within(terminal).getByText("$ go test")).toBeTruthy();
    expect(within(terminal).getByText("Live")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Go to terminal" })).toBeNull();
  });

  it("turns the focused session into a task and stays in the conversation", async () => {
    vi.mocked(createTask).mockResolvedValue({ ...TASK, id: "t2", source_session_id: "s2" });
    render(<Page />);
    fireEvent.click(await screen.findByRole("button", { name: /^Tasks/ }));
    fireEvent.click(await within(panel()).findByRole("button", { name: "Make this a task" }));
    const dialog = screen.getByRole("dialog", { name: "Make this a task" });
    fireEvent.change(within(dialog).getByRole("textbox", { name: "What should be finished?" }), { target: { value: "Login works" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Make it a task" }));
    await waitFor(() =>
      expect(vi.mocked(createTask).mock.calls[0]?.[1]).toEqual({ title: "Fix login", brief: "Login works", source_session_id: "s2" })
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(within(panel()).queryByRole("group", { name: /Graph of/ })).toBeNull();
  });

  it("does not offer a second task for a session that has one", async () => {
    render(<Page focused={{ id: "s1", title: "CSV", agent: true }} />);
    fireEvent.click(await screen.findByRole("button", { name: "Tasks, 1 working" }));
    expect(within(panel()).queryByRole("button", { name: "Make this a task" })).toBeNull();
  });

  it("explains a missing task service and keeps the rest quiet", async () => {
    vi.mocked(listTasks).mockRejectedValue(new ApiError(404, "not_found", "No route"));
    render(<Page device="studio" deviceName="Studio" />);
    fireEvent.click(screen.getByRole("button", { name: "Tasks" }));
    expect(await screen.findByText("Tasks are not available on Studio")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "New task" })).toBeNull();
  });

  it("never carries an unsaved setting into another space", async () => {
    const { rerender } = render(<Page />);
    fireEvent.click(await screen.findByRole("button", { name: "Tasks, 1 working" }));
    fireEvent.click(within(panel()).getByRole("button", { name: "Task settings" }));
    fireEvent.click(await within(panel()).findByRole("radio", { name: /^Ask first/ }));
    expect(within(panel()).getByText("You have unsaved changes.")).toBeTruthy();

    /* The settings of the new space are still on their way. */
    vi.mocked(getOrchestrationSettings).mockReturnValue(new Promise(() => {}));
    rerender(<Page spaceId="other" />);
    expect(within(panel()).queryByRole("radio", { name: /^Ask first/ })).toBeNull();
    expect(within(panel()).queryByRole("button", { name: "Save settings" })).toBeNull();
    expect(vi.mocked(getOrchestrationSettings).mock.lastCall?.[0]).toMatchObject({ spaceId: "other" });
  });

  it("goes back to the list in another space", async () => {
    const { rerender } = render(<Page />);
    await openGraph();
    vi.mocked(listTasks).mockResolvedValue({ tasks: [], cursor: 0 });
    rerender(<Page spaceId="other" focused={undefined} />);
    expect(await within(panel()).findByText("No open tasks in this space")).toBeTruthy();
    expect(within(panel()).queryByRole("group", { name: /Graph of/ })).toBeNull();
  });

  it("sends a plan change to the leader's own session", async () => {
    vi.mocked(chatSay).mockReset().mockRejectedValueOnce(new Error("busy")).mockResolvedValue(undefined);
    vi.mocked(listTasks).mockResolvedValue({ tasks: [{ ...TASK, key: "SC-1", allowed_actions: ["revise_plan"] }], cursor: 1 });
    render(<Page device="studio" />);
    await openGraph();
    const box = within(panel()).getByRole("textbox", { name: "Change to the plan" }) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Skip the review" } });
    const send = within(panel()).getByRole("button", { name: "Send message" });
    fireEvent.click(send);
    await waitFor(() => expect(chatSay).toHaveBeenCalledTimes(1));
    /* A failed send keeps the text. */
    await waitFor(() => expect((send as HTMLButtonElement).disabled).toBe(false));
    expect(box.value).toBe("Skip the review");
    fireEvent.click(send);
    await waitFor(() => expect(box.value).toBe(""));
    expect(chatSay).toHaveBeenLastCalledWith("s1", "Change the plan of Lana task SC-1: Skip the review", undefined, undefined, "studio");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("previews a plan change when no agent runs in the leader's session", async () => {
    vi.mocked(listTasks).mockResolvedValue({ tasks: [{ ...TASK, allowed_actions: ["revise_plan"] }], cursor: 1 });
    render(<Page hasAgent={() => false} />);
    await openGraph();
    expect(within(panel()).getByRole("button", { name: "Preview the change" })).toBeTruthy();
  });
});
