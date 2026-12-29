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

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjects: vi.fn(),
    listProjectChats: vi.fn().mockResolvedValue([]),
    listProjectAttachments: vi.fn().mockResolvedValue([]),
    listProjectGroups: vi.fn().mockResolvedValue([]),
  };
});

vi.mock("../api/teams", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/teams")>();
  return {
    ...actual,
    getTeam: vi.fn(),
    createTeam: vi.fn(),
  };
});

import { openStream, request } from "../api/client";
import { listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import { listRooms, markRoomRead, openRoomsStream, roomSegments, sendToRoom } from "../api/rooms";
import type { RoomRow, RoomsStreamHandlers } from "../api/rooms";
import { listEvents } from "../api/sessions";
import { getTeam } from "../api/teams";
import { openRoom, resetFloating } from "../app/floating-agent-store";
import { PhoneChatRow } from "./chat-archive";
import { FloatingAgent } from "./floating-agent";
import { NewGroupRoom } from "./new-group-room";
import { refreshRooms, resetRoomsStore, useRooms } from "./presence";
import { ProjectPanel } from "./project-panel";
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

function makeProject(id: string, name: string): Project {
  return {
    id,
    name,
    folder: `/tmp/${id}`,
    icon: "folder",
    color: "violet",
    lead: "dana",
    members: [],
    archived: false,
    folder_info: {
      exists: true,
      git: false,
      branch: "",
      head: "",
      agents_md: false,
      claude_md: false,
      project_md: false,
    },
    stats: { chats: 0, needs_you: 0, working: 0, files: 0 },
    instructions: { text: "", from_file: "" },
  } as unknown as Project;
}

const remoteStreamHandlers = new Map<string, RoomsStreamHandlers>();

beforeEach(() => {
  vi.clearAllMocks();
  remoteStreamHandlers.clear();
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  resetFloating();
  vi.mocked(openRoomsStream).mockImplementation((handlers) => {
    if (handlers.device) {
      remoteStreamHandlers.set(handlers.device, handlers);
    }
    return { close: vi.fn() };
  });
  vi.mocked(openStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(request).mockRejectedValue(new Error("unused"));
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_1",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Round 8 multi-device regressions", () => {
  it("pins Floating Agent when opened without a saved room and keeps draft on local dana", async () => {
    const localDana = makeRoom({ name: "dana", title: "Local Desk", last_active_at: 1000 });
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [makeRoom({ name: "dana", title: "Remote Desk", last_active_at: 9000 })];
      }
      return [localDana];
    });

    resetFloating({ current: "", open: true, view: "room" });
    render(
      <FloatingAgent
        route={{ section: "workbench", view: "workbench", params: {}, hash: "#/workbench" } as never}
      />
    );

    const textarea = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "draft before connect" } });

    act(() => {
      setOnlineDevices([
        { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
      ]);
    });
    await waitFor(() => {
      expect(listRooms).toHaveBeenCalledWith(DEVICE_ID);
    });

    expect(screen.queryByText("Remote Desk")).toBeNull();
    expect((screen.getByLabelText("Message dana") as HTMLTextAreaElement).value).toBe(
      "draft before connect"
    );
    fireEvent.click(screen.getByLabelText("Send message"));
    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith("dana", { text: "draft before connect", project: "" });
    });
  });

  it("keeps an open remote room in Floating Agent readable and offline instead of switching to local dana", async () => {
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [makeRoom({ name: "dana", title: "Remote Desk", last_active_at: 5000 })];
      }
      return [makeRoom({ name: "dana", title: "Local Desk", last_active_at: 1000 })];
    });
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        {
          session_id: "s_remote",
          channel: "web",
          address: "owner",
          created_at: 1000,
          updated_at: 2000,
          turn_count: 1,
          status: "idle",
        },
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [
        {
          seq: 1,
          kind: "user/message",
          created_at: 1000,
          turn_id: "t1",
          payload: { content: [{ type: "text", text: "remote transcript" }] },
        },
      ],
      last_seq: 1,
    });

    openRoom(`${DEVICE_ID}~dana`);
    render(
      <FloatingAgent
        route={{ section: "workbench", view: "workbench", params: {}, hash: "#/workbench" } as never}
      />
    );

    await waitFor(() => {
      expect(screen.getByText("remote transcript")).toBeTruthy();
    });

    act(() => {
      setOnlineDevices([]);
    });

    await waitFor(() => {
      expect(screen.getByText(`${DEVICE_NAME} is offline`)).toBeTruthy();
    });
    expect(screen.getByText("remote transcript")).toBeTruthy();
    expect((screen.getByLabelText("Message dana") as HTMLTextAreaElement).disabled).toBe(true);
    expect(screen.queryByText("Local Desk")).toBeNull();
  });

  it("streams remote room updates and refreshes remote rooms via refreshRooms()", async () => {
    let remoteOnlineRow = makeRoom({
      name: "ops",
      presence: { state: "online", label: "Online", since: 0, session_id: "" },
    });
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [remoteOnlineRow];
      }
      return [];
    });

    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    const { result } = renderHook(() => useRooms());

    await waitFor(() => {
      expect(result.current.rows.some((r) => r.name === "ops" && r.device === DEVICE_ID)).toBe(true);
    });
    expect(remoteStreamHandlers.has(DEVICE_ID)).toBe(true);

    // Live SSE update changes status from online -> waiting
    act(() => {
      remoteStreamHandlers.get(DEVICE_ID)?.onRoom(
        makeRoom({
          name: "ops",
          presence: { state: "waiting", label: "Waiting on approval", since: 100, session_id: "s1" },
        })
      );
    });
    expect(result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("waiting");

    // refreshRooms() also refetches remote rooms
    remoteOnlineRow = makeRoom({
      name: "ops",
      presence: { state: "working", label: "Running bash", since: 200, session_id: "s1" },
    });
    await act(async () => {
      await refreshRooms();
    });
    await waitFor(() => {
      expect(result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("working");
    });
  });

  it("opens read-only remote profile and disables local team Members for remote rooms", async () => {
    window.location.hash = "#/chats/d_91be04aa~dana";
    const remoteAgent = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });
    const { unmount } = render(<RoomView room={remoteAgent} project="" />);

    fireEvent.click(screen.getByLabelText("Chat actions"));
    const viewProfile = await screen.findByRole("menuitem", { name: "View profile" });
    fireEvent.click(viewProfile);
    expect(await screen.findByText(`Edit on ${DEVICE_NAME}.`)).toBeTruthy();
    expect(window.location.hash).toBe("#/chats/d_91be04aa~dana");
    unmount();

    const remoteTeam = makeRoom({
      name: "finance",
      kind: "team",
      members: ["dana", "ops"],
      lead: "dana",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
    });
    render(<RoomView room={remoteTeam} project="" />);
    fireEvent.click(screen.getByLabelText("Chat actions"));
    expect(await screen.findByText(`Team on ${DEVICE_NAME} (read-only)`)).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Members" })).toBeNull();
    expect(getTeam).not.toHaveBeenCalled();
  });

  it("loads remote projects in RoomView and ProjectPanel instead of local projects", async () => {
    vi.mocked(listProjects).mockImplementation(async (_opts?: unknown, device?: string) => {
      if (device === DEVICE_ID) {
        return [makeProject("remote-proj", "Remote Project")];
      }
      return [makeProject("local-only", "Local Only Project")];
    });

    const remoteRoom = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });
    render(<RoomView room={remoteRoom} project="" />);

    await waitFor(() => {
      expect(listProjects).toHaveBeenCalledWith(undefined, DEVICE_ID);
    });
    expect(listProjects).not.toHaveBeenCalledWith();

    render(
      <ProjectPanel
        open
        chooseAnother
        device={DEVICE_ID}
        agent="dana"
        onClose={vi.fn()}
        onMention={vi.fn()}
        onPick={vi.fn()}
      />
    );
    await waitFor(() => {
      expect(screen.getByText("Remote Project")).toBeTruthy();
    });
    expect(screen.queryByText("Local Only Project")).toBeNull();
  });

  it("excludes remote agents from local NewGroupRoom and hides phone remote actions", () => {
    const localDana = makeRoom({ name: "dana", title: "Local Dana" });
    const remoteOnly = makeRoom({
      name: "nixos-agent",
      title: "Remote Only",
      device: DEVICE_ID,
      deviceName: DEVICE_NAME,
    });

    render(<NewGroupRoom rows={[localDana, remoteOnly]} defaultLead="dana" onClose={vi.fn()} />);
    expect(screen.queryByText("Remote Only")).toBeNull();

    const { container } = render(
      <PhoneChatRow
        row={remoteOnly}
        colors={{}}
        href={`#/chats/${encodeURIComponent(`${DEVICE_ID}~nixos-agent`)}`}
      />
    );
    expect(container.querySelector(".phone-act")).toBeNull();
  });
});
