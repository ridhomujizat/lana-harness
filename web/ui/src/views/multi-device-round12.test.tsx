import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(),
    uploadRoomAttachments: vi.fn(),
  };
});

vi.mock("../api/attachments", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/attachments")>();
  return { ...actual, uploadAttachments: vi.fn() };
});

vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn(), getSessionUsage: vi.fn() };
});

vi.mock("../api/jobs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/jobs")>();
  return { ...actual, listSessionJobs: vi.fn() };
});

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn(), request: vi.fn() };
});

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn() };
});

import { uploadAttachments } from "../api/attachments";
import { ApiError, openStream } from "../api/client";
import type { StreamHandlers } from "../api/client";
import { listSessionJobs } from "../api/jobs";
import { listProjects } from "../api/projects";
import {
  markRoomRead,
  openRoomsStream,
  roomSegments,
  sendToRoom,
  uploadRoomAttachments,
} from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { getSessionUsage, listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { resetRoomsStore } from "./presence";
import { RoomView } from "./room-timeline";

const DEVICE_ID = "d_91be04aa";
const DEVICE_NAME = "NixOS laptop";

function makeRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Online",
      since: 0,
      session_id: "",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 1000,
    ...overrides,
  };
}

function makeSegment(overrides: Partial<Segment> = {}): Segment {
  return {
    session_id: "s1",
    channel: "web",
    address: "owner",
    created_at: 1000,
    updated_at: 2000,
    turn_count: 1,
    status: "idle",
    project: "repo",
    ...overrides,
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const openedStreams = new Map<string, StreamHandlers>();

beforeEach(() => {
  vi.clearAllMocks();
  openedStreams.clear();
  resetRoomsStore();
  vi.mocked(openRoomsStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(openStream).mockImplementation((id, handlers) => {
    if (handlers) openedStreams.set(id, handlers);
    return { close: vi.fn() };
  });
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(listSessionJobs).mockResolvedValue([]);
  vi.mocked(getSessionUsage).mockResolvedValue(null as never);
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s1",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Round 12 multi-device network failure and recovery regressions", () => {
  it("stops auto-paging on error without spinning and allows manual Retry", async () => {
    let olderCalls = 0;
    let shouldFail = true;
    vi.mocked(roomSegments).mockImplementation(async (_name, params) => {
      if (params && params.before) {
        olderCalls += 1;
        if (shouldFail) {
          throw new ApiError(502, "timeout", "network timeout");
        }
        return {
          segments: [makeSegment({ session_id: "s_target", updated_at: 1000, project: "repo" })],
          has_more: false,
        };
      }
      return {
        segments: [makeSegment({ session_id: "s5", updated_at: 6000, project: "repo" })],
        has_more: true,
      };
    });

    render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
        focusSession="s_target"
      />
    );

    expect(await screen.findByText(/Could not load this topic: network timeout/i)).toBeTruthy();
    // Wait briefly to guarantee auto-paging does not spin
    await new Promise((r) => setTimeout(r, 150));
    expect(olderCalls).toBe(1);

    // Manual Retry succeeds and loads s_target
    shouldFail = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(openStream).toHaveBeenCalledWith(
        "s_target",
        expect.objectContaining({ device: DEVICE_ID })
      );
    });
    expect(screen.queryByText(/Could not load this topic/i)).toBeNull();
  });

  it("marks focusUnavailable and blocks upload/send when focusSession is not in the project", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s1", updated_at: 2000, project: "repo" })],
      has_more: false,
    });

    render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
        focusSession="moved"
      />
    );

    expect(
      await screen.findByText("This topic is no longer available in this project.")
    ).toBeTruthy();

    const attachBtn = screen.getByLabelText("Attach files") as HTMLButtonElement;
    expect(attachBtn.disabled).toBe(true);

    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "Review" } });
    const sendBtn = screen.getByLabelText("Send message") as HTMLButtonElement;
    expect(sendBtn.disabled).toBe(true);
    fireEvent.click(sendBtn);

    expect(uploadAttachments).not.toHaveBeenCalled();
    expect(uploadRoomAttachments).not.toHaveBeenCalled();
    expect(sendToRoom).not.toHaveBeenCalled();
  });

  it("merges events by seq when a slower GET finishes after SSE and preserves transcript on reconnect GET failure", async () => {
    const initialEvents: SessionEvent[] = [
      {
        seq: 1,
        kind: "user/message",
        created_at: 1000,
        turn_id: "t1",
        payload: { content: [{ type: "text", text: "existing transcript" }] },
      },
    ];
    let getCount = 0;
    const slowReconnectGet = deferred<{ events: SessionEvent[]; last_seq: number }>();

    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_peer", updated_at: 2000 })],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async () => {
      getCount += 1;
      if (getCount === 1) {
        return { events: initialEvents, last_seq: 1 };
      }
      if (getCount === 2) {
        return slowReconnectGet.promise;
      }
      throw new Error("temporary failure");
    });

    const remoteRoom = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });
    const { rerender } = render(<RoomView room={remoteRoom} project="" offline={false} />);

    expect(await screen.findByText("existing transcript")).toBeTruthy();

    // Offline -> Reconnect #1 starts slow GET #2
    rerender(<RoomView room={remoteRoom} project="" offline={true} />);
    rerender(<RoomView room={remoteRoom} project="" offline={false} />);

    await waitFor(() => {
      expect(getCount).toBe(2);
      expect(openedStreams.has("s_peer")).toBe(true);
    });

    // SSE delivers seq 2 before slow GET #2 resolves
    act(() => {
      openedStreams.get("s_peer")?.onEvent?.({
        seq: 2,
        kind: "user/message",
        created_at: 2000,
        turn_id: "t2",
        payload: { content: [{ type: "text", text: "live sse message" }] },
      });
    });
    expect(await screen.findByText("live sse message")).toBeTruthy();

    // Slow GET #2 resolves with only seq 1 -> seq 2 must NOT disappear
    await act(async () => {
      slowReconnectGet.resolve({ events: initialEvents, last_seq: 1 });
      await slowReconnectGet.promise;
    });
    expect(screen.getByText("existing transcript")).toBeTruthy();
    expect(screen.getByText("live sse message")).toBeTruthy();

    // Offline -> Reconnect #2 fails listEvents -> transcript stays visible
    rerender(<RoomView room={remoteRoom} project="" offline={true} />);
    rerender(<RoomView room={remoteRoom} project="" offline={false} />);
    await waitFor(() => {
      expect(getCount).toBe(3);
    });
    expect(screen.getByText("existing transcript")).toBeTruthy();
    expect(screen.getByText("live sse message")).toBeTruthy();
  });

  it("keeps Stop visible on active s_old when another topic s_new reports idle", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        makeSegment({ session_id: "s_old", updated_at: 1000, status: "running", project: "repo" }),
        makeSegment({ session_id: "s_new", updated_at: 5000, status: "idle", project: "repo" }),
      ],
      has_more: false,
    });

    const room1 = makeRoom({
      name: "dana",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
      presence: { state: "working", label: "Working", since: 1, session_id: "s_old", project: "repo" },
      last_message: { role: "assistant", agent: "dana", preview: "old", at: 1000, session_id: "s_old", channel: "web" },
    });
    const { rerender } = render(
      <RoomView room={room1} project="repo" focusSession="s_old" />
    );

    await waitFor(() => {
      expect(openedStreams.has("s_old")).toBe(true);
    });
    act(() => {
      openedStreams.get("s_old")?.onStatus?.({ turn_running: true } as never);
    });
    expect(await screen.findByLabelText("Stop the running turn")).toBeTruthy();

    // Room update arrives: another topic s_new started elsewhere (idle)
    const room2 = makeRoom({
      ...room1,
      presence: { ...room1.presence, since: 2, session_id: "s_new" },
      last_message: { role: "assistant", agent: "dana", preview: "other topic done", at: 5000, session_id: "s_new", channel: "web" },
    });
    rerender(<RoomView room={room2} project="repo" focusSession="s_old" />);

    await waitFor(() => {
      expect(vi.mocked(roomSegments).mock.calls.length).toBeGreaterThanOrEqual(2);
    });
    expect(screen.getByLabelText("Stop the running turn")).toBeTruthy();
  });

  it("aborts in-flight uploads when laptop goes offline and never calls sendToRoom afterwards", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_peer", updated_at: 2000 })],
      has_more: false,
    });
    let capturedSignal: AbortSignal | undefined;
    const pendingUpload = deferred<Array<{ path: string; name: string; media_type: string; size: number }>>();
    vi.mocked(uploadAttachments).mockImplementation((_id, _files, options) => {
      capturedSignal = options?.signal;
      return pendingUpload.promise;
    });

    const remoteRoom = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });
    const { container, rerender } = render(<RoomView room={remoteRoom} project="" offline={false} />);

    await waitFor(() => {
      expect(openStream).toHaveBeenCalledWith("s_peer", expect.anything());
    });

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    const pdf = new File(["%PDF-1.4"], "report.pdf", { type: "application/pdf" });
    fireEvent.change(fileInput, { target: { files: [pdf] } });
    fireEvent.click(screen.getByLabelText("Send message"));

    await waitFor(() => {
      expect(uploadAttachments).toHaveBeenCalledTimes(1);
    });
    expect(capturedSignal?.aborted).toBe(false);

    // Laptop goes offline mid-upload
    rerender(<RoomView room={remoteRoom} project="" offline={true} />);
    await waitFor(() => {
      expect(capturedSignal?.aborted).toBe(true);
    });

    // Even if the upload promise resolves late, sendToRoom must NOT fire
    await act(async () => {
      pendingUpload.resolve([
        { path: "attachments/report.pdf", name: "report.pdf", media_type: "application/pdf", size: 10 },
      ]);
      await pendingUpload.promise;
    });
    expect(sendToRoom).not.toHaveBeenCalled();
  });

  it("clears stale loadError banner once a reconnect succeeds", async () => {
    let calls = 0;
    vi.mocked(roomSegments).mockImplementation(async () => {
      calls += 1;
      if (calls === 1) {
        throw new Error("Could not reach the daemon");
      }
      return {
        segments: [makeSegment({ session_id: "s_peer", updated_at: 2000 })],
        has_more: false,
      };
    });

    const remoteRoom = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });
    const { rerender } = render(<RoomView room={remoteRoom} project="" offline={false} />);

    expect(await screen.findByText(/Could not reach the daemon/i)).toBeTruthy();

    rerender(<RoomView room={remoteRoom} project="" offline={true} />);
    rerender(<RoomView room={remoteRoom} project="" offline={false} />);

    await waitFor(() => {
      expect(screen.queryByText(/Could not reach the daemon/i)).toBeNull();
    });
  });
});
