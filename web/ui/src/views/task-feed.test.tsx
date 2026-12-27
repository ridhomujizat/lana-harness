import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";

vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTasks: vi.fn(),
  listTaskEvents: vi.fn(),
  runTaskAction: vi.fn(),
  createTask: vi.fn(),
  getOrchestrationSettings: vi.fn(),
}));

import { ApiError } from "../api/client";
import {
  createTask,
  getOrchestrationSettings,
  listTaskEvents,
  listTasks,
  normalizeSettings,
  normalizeTask,
  runTaskAction,
} from "../api/orchestration";
import type { Task, TaskScope } from "../api/orchestration";
import { mergeEvents, mergeTasks, useTaskFeed } from "./task-feed";

const SCOPE: TaskScope = { kind: "workbench", spaceId: "sp" };

function task(id: string, revision = 1, state = "running"): Task {
  return normalizeTask({ id, title: id, state, revision });
}

const event = (id: string, cursor: number) => ({
  id,
  cursor,
  type: "task.moved",
  task_id: "a",
  node_id: "",
  actor: "",
  message: "",
  at: "",
});

async function settle(ms = 0): Promise<void> {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.mocked(listTasks).mockReset();
  vi.mocked(listTaskEvents).mockReset();
  vi.mocked(runTaskAction).mockReset();
  vi.mocked(createTask).mockReset();
  vi.mocked(getOrchestrationSettings).mockReset();
  vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings({ revision: 1 }));
  vi.mocked(listTasks).mockResolvedValue({ tasks: [task("a")], cursor: 5 });
  vi.mocked(listTaskEvents).mockResolvedValue({ events: [], cursor: 5 });
});

afterEach(() => {
  vi.useRealTimers();
});

describe("merging", () => {
  it("never replaces a task with an older revision", () => {
    expect(mergeTasks([task("a", 9)], [task("a", 3), task("b")]).map((t) => [t.id, t.revision])).toEqual([
      ["a", 9],
      ["b", 1],
    ]);
  });

  it("keeps a task the list is too old to have, and only that one", () => {
    const known = [task("new"), task("gone"), task("a")];
    expect(mergeTasks(known, [task("a")], new Set(["new"])).map((t) => t.id)).toEqual(["new", "a"]);
  });

  it("drops a repeated event", () => {
    const first = [event("1", 1)];
    expect(mergeEvents(first, [event("1", 1)])).toBe(first);
    expect(mergeEvents(first, [event("1", 1), event("2", 2)]).map((e) => e.id)).toEqual(["1", "2"]);
  });
});

describe("useTaskFeed", () => {
  it("loads saved profiles once per scope, not on every tick", async () => {
    renderHook(() => useTaskFeed(SCOPE));
    await settle();
    await settle(2000);
    await settle(2000);
    expect(getOrchestrationSettings).toHaveBeenCalledTimes(1);
    expect(getOrchestrationSettings).toHaveBeenCalledWith(SCOPE);
  });

  it("reads a snapshot, then a new one only when an event arrives", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    expect(result.current.status).toBe("loading");
    await settle();
    expect(result.current.status).toBe("ready");
    await settle(2000);
    expect(listTasks).toHaveBeenCalledTimes(1);

    vi.mocked(listTaskEvents).mockResolvedValue({ events: [event("6", 6)], cursor: 6 });
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("a", 2, "done")], cursor: 6 });
    await settle(2000);
    expect(listTasks).toHaveBeenCalledTimes(2);
    expect(result.current.tasks[0]?.state).toBe("done");
    expect(result.current.events.map((e) => e.id)).toEqual(["6"]);
  });

  it("keeps the last known tasks when the connection drops, and recovers", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(listTaskEvents).mockRejectedValueOnce(new ApiError(0, "network_error", "x"));
    await settle(2000);
    expect(result.current.stale).toBe(true);
    expect(result.current.tasks).toHaveLength(1);
    expect(result.current.status).toBe("ready");
    await settle(10000);
    expect(result.current.stale).toBe(false);
  });

  it("reads a snapshot when the cursor expired", async () => {
    renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(listTaskEvents).mockRejectedValueOnce(new ApiError(410, "cursor_expired", "Old"));
    await settle(2000);
    expect(listTasks).toHaveBeenCalledTimes(2);
  });

  it("says so when the daemon has no tasks, and looks again on request", async () => {
    vi.mocked(listTasks).mockRejectedValueOnce(new ApiError(404, "not_found", "No route"));
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    expect(result.current.status).toBe("unavailable");
    act(() => result.current.refresh());
    await settle();
    expect(result.current.status).toBe("ready");
  });

  it("shows no task of the space before", async () => {
    const { result, rerender } = renderHook(({ scope }) => useTaskFeed(scope), { initialProps: { scope: SCOPE } });
    await settle();
    expect(result.current.tasks).toHaveLength(1);
    vi.mocked(listTasks).mockReturnValue(new Promise(() => {}));
    rerender({ scope: { kind: "workbench", spaceId: "other" } });
    expect(result.current.tasks).toEqual([]);
    expect(result.current.status).toBe("loading");
  });

  it("asks for the latest state after a conflict and passes the error on", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(runTaskAction).mockRejectedValueOnce(new ApiError(409, "stale_revision", "Changed"));
    await act(async () => {
      await expect(result.current.act(task("a"), { action: "retry" })).rejects.toMatchObject({ status: 409 });
    });
    await settle();
    expect(listTasks).toHaveBeenCalledTimes(2);
  });

  it("keeps a new task when an older list lands after it", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    /* This list was read before the task existed, and arrives after it. */
    let landOld: (reply: { tasks: Task[]; cursor: number }) => void = () => {};
    vi.mocked(listTasks).mockReturnValueOnce(new Promise((resolve) => (landOld = resolve)));
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("new", 2), task("a")], cursor: 6 });
    act(() => result.current.refresh());
    await settle();

    vi.mocked(createTask).mockResolvedValue(task("new", 1));
    await act(async () => {
      await result.current.create({ title: "New", brief: "" });
    });
    expect(result.current.tasks.map((t) => t.id)).toEqual(["new", "a"]);
    await act(async () => landOld({ tasks: [task("a")], cursor: 5 }));
    expect(result.current.tasks.map((t) => t.id)).toContain("new");
    await settle();
    expect(result.current.tasks.find((t) => t.id === "new")?.revision).toBe(2);
  });

  it("lets a task go when a list read after it no longer has it", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(createTask).mockResolvedValue(task("new", 1));
    await act(async () => {
      await result.current.create({ title: "New", brief: "" });
    });
    await settle();
    expect(result.current.tasks.map((t) => t.id)).toEqual(["a"]);
  });

  it("does not put a late reply of the space before into this one", async () => {
    const { result, rerender } = renderHook(({ scope }) => useTaskFeed(scope), { initialProps: { scope: SCOPE } });
    await settle();
    let answer: (task: Task) => void = () => {};
    vi.mocked(runTaskAction).mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
    const pending = result.current.act(task("a"), { action: "retry" });
    let landOld: (reply: { tasks: Task[]; cursor: number }) => void = () => {};
    vi.mocked(listTasks).mockReturnValueOnce(new Promise((resolve) => (landOld = resolve)));
    act(() => result.current.refresh());
    await settle();

    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("b")], cursor: 1 });
    rerender({ scope: { kind: "workbench", spaceId: "other" } });
    await settle();
    const calls = vi.mocked(listTasks).mock.calls.length;
    await act(async () => {
      answer(task("a", 9));
      landOld({ tasks: [task("a", 8)], cursor: 9 });
      await pending;
    });
    await settle();
    expect(result.current.tasks.map((t) => t.id)).toEqual(["b"]);
    expect(listTasks).toHaveBeenCalledTimes(calls);
  });

  it("goes on from the last event it got when there are more", async () => {
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(listTaskEvents)
      .mockResolvedValueOnce({ events: [event("6", 6), event("7", 7)], cursor: 9 })
      .mockResolvedValueOnce({ events: [event("8", 8), event("9", 9)], cursor: 9 });
    await settle(2000);
    await settle(1);
    expect(vi.mocked(listTaskEvents).mock.calls.map((c) => c[1]).slice(1, 3)).toEqual([5, 7]);
    expect(result.current.events.map((e) => e.id)).toEqual(["6", "7", "8", "9"]);
  });

  it("reads the tasks again for an event that came while they were read", async () => {
    renderHook(() => useTaskFeed(SCOPE));
    await settle();
    vi.mocked(listTaskEvents).mockResolvedValueOnce({ events: [event("6", 6)], cursor: 6 });
    /* The list already carries cursor 7, but maybe not the change of event 7. */
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("a", 2)], cursor: 7 });
    vi.mocked(listTaskEvents).mockResolvedValue({ events: [event("7", 7)], cursor: 7 });
    await settle(2000);
    expect(listTasks).toHaveBeenCalledTimes(2);
    await settle(2000);
    expect(listTasks).toHaveBeenCalledTimes(3);
  });

  it("reads live tasks again after a while without any event", async () => {
    renderHook(() => useTaskFeed(SCOPE));
    await settle();
    await settle(8000);
    expect(listTasks).toHaveBeenCalledTimes(1);
    await settle(4000);
    expect(listTasks).toHaveBeenCalledTimes(2);
  });

  it("reads everything again when a hidden tab comes back, without a false alarm", async () => {
    let visibility: DocumentVisibilityState = "visible";
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visibility });
    const { result } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    visibility = "hidden";
    document.dispatchEvent(new Event("visibilitychange"));
    await settle(60000);
    const calls = vi.mocked(listTasks).mock.calls.length;
    vi.mocked(listTasks).mockResolvedValue({ tasks: [task("a", 2, "done")], cursor: 5 });
    visibility = "visible";
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();
    expect(listTasks).toHaveBeenCalledTimes(calls + 1);
    expect(result.current.stale).toBe(false);
    expect(result.current.tasks[0]?.state).toBe("done");
  });

  it("stops asking after it is gone", async () => {
    const { unmount } = renderHook(() => useTaskFeed(SCOPE));
    await settle();
    unmount();
    const calls = vi.mocked(listTaskEvents).mock.calls.length;
    await settle(60000);
    expect(listTaskEvents).toHaveBeenCalledTimes(calls);
  });
});
