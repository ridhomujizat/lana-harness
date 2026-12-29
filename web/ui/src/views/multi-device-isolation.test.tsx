import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";

const onlineState = {
  devices: [] as Array<{ id: string; name: string; status: "online" | "offline"; features: string[] }>,
  listeners: new Set<() => void>(),
};

function setOnlineDevices(
  next: Array<{ id: string; name: string; status: "online" | "offline"; features: string[] }>
) {
  onlineState.devices = next;
  for (const listener of onlineState.listeners) {
    listener();
  }
}

vi.mock("../api/devices", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/devices")>();
  return {
    ...actual,
    getOnlineDevicesSnapshot: () => onlineState.devices,
    subscribeOnlineDevices: (listener: () => void) => {
      onlineState.listeners.add(listener);
      return () => {
        onlineState.listeners.delete(listener);
      };
    },
    hasDeviceFeature: (device: { features?: string[] }, feature: string) =>
      Array.isArray(device.features) && device.features.includes(feature),
  };
});

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(),
  };
});

vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn(), request: vi.fn() };
});

vi.mock("../api/workflows", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workflows")>();
  return {
    ...actual,
    listWorkflows: vi.fn().mockResolvedValue({ workflows: [], attention: [] }),
    openWorkflowStream: vi.fn().mockReturnValue({ close: vi.fn() }),
  };
});

vi.mock("../api/usage", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/usage")>();
  return {
    ...actual,
    getUsage: vi.fn().mockResolvedValue({ totals: { cost_usd: 0 } }),
  };
});

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn().mockResolvedValue([]) };
});

import { openStream, request } from "../api/client";
import { listRooms, markRoomRead, openRoomsStream, roomSegments, sendToRoom } from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { listEvents } from "../api/sessions";
import { openRoom, setCurrent } from "../app/floating-agent-store";
import { FloatingAgent } from "./floating-agent";
import { attentionRooms, othersPending, pickCurrent } from "./floating-agent-panel";
import { HomePage } from "./home";
import { resetRoomsStore, roomKey, useRooms } from "./presence";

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

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

beforeEach(() => {
  vi.clearAllMocks();
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  vi.mocked(openRoomsStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(openStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(request).mockRejectedValue(new Error("unused"));
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_local",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Round 7 multi-device room identity isolation", () => {
  it("keeps Floating Agent draft on local dana when a newer remote dana connects", async () => {
    const localDana = makeRoom({ name: "dana", title: "Local Finance", last_active_at: 1000 });
    const remoteDana = makeRoom({
      name: "dana",
      title: "Remote Finance",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
      last_active_at: 9000,
    });

    expect(roomKey(pickCurrent([remoteDana, localDana], "dana")!)).toBe("dana");
    expect(roomKey(pickCurrent([remoteDana, localDana], `${DEVICE_ID}~dana`)!)).toBe(
      `${DEVICE_ID}~dana`
    );
    expect(attentionRooms([localDana, { ...remoteDana, presence: { state: "waiting", label: "Approval", since: 1, session_id: "s1" } }], "dana")).toHaveLength(1);
    expect(othersPending([localDana, { ...remoteDana, presence: { state: "waiting", label: "Approval", since: 1, session_id: "s1" } }], "dana")).toBe(1);

    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [{ ...remoteDana, device: undefined, deviceName: undefined }];
      }
      return [localDana];
    });

    setCurrent("dana");
    openRoom("dana");

    render(
      <FloatingAgent
        route={{ section: "workbench", view: "workbench", params: {}, hash: "#/workbench" } as never}
      />
    );

    const textarea = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "keep this local" } });
    expect(textarea.value).toBe("keep this local");

    // Remote laptop with same agent name and newer activity connects
    act(() => {
      setOnlineDevices([
        { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
      ]);
    });

    await waitFor(() => {
      expect(listRooms).toHaveBeenCalledWith(DEVICE_ID);
    });
    expect(screen.getAllByText("Local Finance").length).toBeGreaterThan(0);
    expect(screen.queryByText("Remote Finance")).toBeNull();
    expect((screen.getByLabelText("Message dana") as HTMLTextAreaElement).value).toBe(
      "keep this local"
    );

    fireEvent.click(screen.getByLabelText("Send message"));
    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith("dana", { text: "keep this local", project: "" });
    });
    // Must never send with a remote device id
    expect(vi.mocked(sendToRoom).mock.calls[0]?.[2]).toBeUndefined();
  });

  it("separates local and remote same-name agents on Home with device links and laptop chips", async () => {
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [
          makeRoom({
            name: "dana",
            title: "Remote Finance",
            presence: { state: "waiting", label: "Waiting on approval: bash", since: 1000, session_id: "sr" },
            last_message: { role: "assistant", preview: "remote reply text", at: 9000, session_id: "sr", agent: "dana", channel: "web" },
          }),
        ];
      }
      return [
        makeRoom({
          name: "dana",
          title: "Local Finance",
          presence: { state: "waiting", label: "Waiting on approval: write", since: 1000, session_id: "sl" },
          last_message: { role: "assistant", preview: "local reply text", at: 5000, session_id: "sl", agent: "dana", channel: "web" },
        }),
      ];
    });

    render(<HomePage />);

    await waitFor(() => {
      expect(screen.getAllByRole("link", { name: "Review →" })).toHaveLength(2);
    });

    const reviewLinks = screen
      .getAllByRole("link", { name: "Review →" })
      .map((el) => el.getAttribute("href"));
    expect(reviewLinks).toContain("#/chats/dana");
    expect(reviewLinks).toContain(`#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}`);

    const remoteReplyLink = screen.getByText("remote reply text").closest("a");
    expect(remoteReplyLink?.getAttribute("href")).toBe(
      `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}`
    );
    expect(screen.getAllByText(DEVICE_NAME).length).toBeGreaterThanOrEqual(2);
  });

  it("ignores stale listRooms responses after a fast disconnect and reconnect", async () => {
    const first = deferred<RoomRow[]>();
    const second = deferred<RoomRow[]>();
    let remoteCalls = 0;

    vi.mocked(listRooms).mockImplementation((device?: string) => {
      if (device === DEVICE_ID) {
        remoteCalls += 1;
        return remoteCalls === 1 ? first.promise : second.promise;
      }
      return Promise.resolve([]);
    });

    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    const { result } = renderHook(() => useRooms());
    expect(remoteCalls).toBe(1);

    act(() => {
      setOnlineDevices([]);
    });
    act(() => {
      setOnlineDevices([
        { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
      ]);
    });
    expect(remoteCalls).toBe(2);

    // Newer response arrives first
    await act(async () => {
      second.resolve([makeRoom({ name: "newroom" })]);
      await second.promise;
    });
    await waitFor(() => {
      expect(result.current.rows.map((r) => r.name)).toContain("newroom");
    });

    // Older response arrives late and must be ignored
    await act(async () => {
      first.resolve([makeRoom({ name: "oldroom" })]);
      await first.promise;
    });

    expect(result.current.rows.map((r) => r.name)).toContain("newroom");
    expect(result.current.rows.map((r) => r.name)).not.toContain("oldroom");
  });
});
