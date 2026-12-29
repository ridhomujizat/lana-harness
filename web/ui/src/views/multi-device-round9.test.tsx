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
    getAgentOverview: vi.fn(),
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
    listProjectChats: vi.fn(),
    listProjectAttachments: vi.fn(),
    listProjectGroups: vi.fn(),
    getProjectInstructions: vi.fn(),
  };
});

vi.mock("../api/workbench-git", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-git")>();
  return {
    ...actual,
    getGitFile: vi.fn(),
    readTextFile: vi.fn(),
    listRootFiles: vi.fn().mockResolvedValue({ entries: [] }),
    listGitFiles: vi.fn().mockResolvedValue({ entries: [] }),
  };
});

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return { ...actual, openDesktopFile: vi.fn() };
});

vi.mock("../api/teams", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/teams")>();
  return {
    ...actual,
    getTeam: vi.fn().mockResolvedValue({
      name: "finance",
      display_name: "Finance",
      purpose: "Ops",
      lead: "dana",
      members: ["ops"],
      discussion: { enabled: true, max_rounds: 3, max_turns_per_round: 4 },
    }),
  };
});

import { openStream, request } from "../api/client";
import {
  getProjectInstructions,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  listProjects,
} from "../api/projects";
import type { Project } from "../api/projects";
import {
  getAgentOverview,
  listRooms,
  markRoomRead,
  openRoomsStream,
  roomSegments,
  sendToRoom,
} from "../api/rooms";
import type { RoomRow, RoomsStreamHandlers } from "../api/rooms";
import { listEvents } from "../api/sessions";
import { openDesktopFile } from "../api/workbench";
import { getGitFile, readTextFile } from "../api/workbench-git";
import { resetFloating } from "../app/floating-agent-store";
import { getAgentAvatar, resetAvatarStore } from "../lib/avatar-store";
import { FloatingAgent } from "./floating-agent";
import { resetRoomsStore, useRooms } from "./presence";
import { ProjectPanel } from "./project-panel";
import { RoomSettings } from "./room-settings";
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
    folder: `/home/nixos/${id}`,
    icon: "folder",
    color: "violet",
    lead: "dana",
    members: ["ops"],
    archived: false,
    folder_info: {
      exists: true,
      git: true,
      git_root: `/home/nixos/${id}`,
      branch: "main",
      head: "abc123",
      agents_md: true,
      claude_md: false,
      project_md: false,
    },
    stats: { chats: 1, needs_you: 0, working: 0, files: 1 },
    instructions: { text: "", from_file: "AGENTS.md" },
  } as unknown as Project;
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

const remoteStreamHandlers = new Map<string, RoomsStreamHandlers>();

beforeEach(() => {
  vi.clearAllMocks();
  remoteStreamHandlers.clear();
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  resetFloating();
  resetAvatarStore();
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
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(listProjectAttachments).mockResolvedValue([]);
  vi.mocked(listProjectGroups).mockResolvedValue([]);
  vi.mocked(getProjectInstructions).mockResolvedValue({ text: "", exists: false } as never);
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_1",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
  resetAvatarStore();
});

describe("Round 9 multi-device regressions", () => {
  it("prevents a late GET listRooms() success or failure from clobbering newer SSE state", async () => {
    const initialGet = deferred<RoomRow[]>();
    vi.mocked(listRooms).mockImplementation((device?: string) => {
      if (device === DEVICE_ID) {
        return initialGet.promise;
      }
      return Promise.resolve([]);
    });

    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    const { result, unmount } = renderHook(() => useRooms());
    expect(remoteStreamHandlers.has(DEVICE_ID)).toBe(true);

    // SSE delivers waiting before initial GET settles
    act(() => {
      remoteStreamHandlers.get(DEVICE_ID)?.onRoom(
        makeRoom({
          name: "ops",
          presence: { state: "waiting", label: "Approval", since: 10, session_id: "s1" },
        })
      );
    });
    expect(result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("waiting");

    // Late GET resolves with stale "online" -> must be ignored
    await act(async () => {
      initialGet.resolve([
        makeRoom({
          name: "ops",
          presence: { state: "online", label: "Online", since: 0, session_id: "" },
        }),
      ]);
      await initialGet.promise;
    });
    expect(result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("waiting");
    unmount();

    // Second scenario: SSE delivers waiting, late GET fails -> room must stay
    resetRoomsStore();
    remoteStreamHandlers.clear();
    const failingGet = deferred<RoomRow[]>();
    vi.mocked(listRooms).mockImplementation((device?: string) => {
      if (device === DEVICE_ID) {
        return failingGet.promise;
      }
      return Promise.resolve([]);
    });
    const hook2 = renderHook(() => useRooms());
    act(() => {
      remoteStreamHandlers.get(DEVICE_ID)?.onRoom(
        makeRoom({
          name: "ops",
          presence: { state: "waiting", label: "Approval", since: 20, session_id: "s2" },
        })
      );
    });
    expect(hook2.result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("waiting");

    await act(async () => {
      failingGet.reject(new Error("timeout"));
      try {
        await failingGet.promise;
      } catch {
        // expected
      }
    });
    expect(hook2.result.current.byName[`${DEVICE_ID}~ops`]?.presence.state).toBe("waiting");
  });

  it("isolates remote ProjectPanel picker, files, instructions, chats, and attachments", async () => {
    const remoteProj = makeProject("remote-proj", "Remote App");
    vi.mocked(listProjects).mockResolvedValue([remoteProj]);
    vi.mocked(listProjectChats).mockResolvedValue([
      {
        session_id: "s_remote",
        agent: "dana",
        title: "Remote topic",
        status: "idle",
        updated_at: 1000,
      } as never,
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([
      { path: "spec.pdf", name: "spec.pdf", size: 2048 } as never,
    ]);
    vi.mocked(getProjectInstructions).mockResolvedValue({
      text: "Follow NixOS project rules.",
      exists: true,
    } as never);

    // Picker hides New project / Use existing folder when remote
    const { unmount } = render(
      <ProjectPanel
        open
        chooseAnother
        device={DEVICE_ID}
        deviceName={DEVICE_NAME}
        agent="dana"
        onClose={vi.fn()}
        onMention={vi.fn()}
        onPick={vi.fn()}
      />
    );
    await waitFor(() => {
      expect(screen.getByText("Remote App")).toBeTruthy();
    });
    expect(screen.queryByRole("button", { name: "New project" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Use existing folder" })).toBeNull();
    unmount();

    // Open remote project panel
    render(
      <ProjectPanel
        open
        device={DEVICE_ID}
        deviceName={DEVICE_NAME}
        projectId="remote-proj"
        agent="dana"
        onClose={vi.fn()}
        onMention={vi.fn()}
        onPick={vi.fn()}
      />
    );
    await waitFor(() => {
      expect(screen.getByText("Remote App")).toBeTruthy();
    });
    expect(screen.queryByRole("button", { name: "Open project" })).toBeNull();
    expect(getGitFile).not.toHaveBeenCalled();
    expect(openDesktopFile).not.toHaveBeenCalled();

    // Attachments use device proxy URL
    fireEvent.click(screen.getByRole("button", { name: /Attachments/ }));
    const attLink = await screen.findByRole("link", { name: /spec\.pdf/ });
    expect(attLink.getAttribute("href")).toBe(
      `/v1/devices/${DEVICE_ID}/api/projects/remote-proj/attachments/spec.pdf`
    );

    // Chats tab routes to remote chat with project & session query, not local /projects/
    fireEvent.click(screen.getByRole("tab", { name: /Chats/ }));
    const chatLink = (await screen.findByText("Remote topic")).closest("a");
    expect(chatLink?.getAttribute("href")).toBe(
      `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}?project=remote-proj&session=s_remote`
    );

    // Instructions tab uses getProjectInstructions(id, device) and hides Edit
    fireEvent.click(screen.getByRole("tab", { name: /Instructions/ }));
    await waitFor(() => {
      expect(getProjectInstructions).toHaveBeenCalledWith("remote-proj", DEVICE_ID);
    });
    expect(readTextFile).not.toHaveBeenCalled();
    expect(await screen.findByText("Follow NixOS project rules.")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Edit" })).toBeNull();
    expect(screen.getByText(`Edit on ${DEVICE_NAME}`)).toBeTruthy();
  });

  it("keeps Floating Agent draft on local dana when saved remote dana reconnects", async () => {
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [makeRoom({ name: "dana", title: "Remote Finance", last_active_at: 9000 })];
      }
      return [makeRoom({ name: "dana", title: "Local Finance", last_active_at: 1000 })];
    });

    // Saved current points to remote dana, but remote laptop is offline
    resetFloating({ current: `${DEVICE_ID}~dana`, open: true, view: "room" });
    render(
      <FloatingAgent
        route={{ section: "workbench", view: "workbench", params: {}, hash: "#/workbench" } as never}
      />
    );

    const textarea = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "local draft while remote offline" } });

    // Remote laptop reconnects
    act(() => {
      setOnlineDevices([
        { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
      ]);
    });
    await waitFor(() => {
      expect(listRooms).toHaveBeenCalledWith(DEVICE_ID);
    });

    expect(screen.queryByText("Remote Finance")).toBeNull();
    expect((screen.getByLabelText("Message dana") as HTMLTextAreaElement).value).toBe(
      "local draft while remote offline"
    );
    fireEvent.click(screen.getByLabelText("Send message"));
    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith("dana", {
        text: "local draft while remote offline",
        project: "",
      });
    });
    expect(vi.mocked(sendToRoom).mock.calls[0]?.[2]).toBeUndefined();
  });

  it("remembers remote avatars under their device without overwriting local cached avatars", async () => {
    const actualRooms = await vi.importActual<typeof import("../api/rooms")>("../api/rooms");
    const makeDoc = (hex: string) => ({
      kind: "drawn",
      sprite: {
        palette: { a: hex },
        head: Array.from({ length: 20 }, () => "aaaaaaaaaaaaaaaa"),
        body: Array.from({ length: 20 }, () => "aaaaaaaaaaaaaaaa"),
      },
    });
    const blueAvatar = makeDoc("#0000ff");
    const redAvatar = makeDoc("#ff0000");

    vi.mocked(request).mockImplementation(async (_method, path) => {
      if (path === "/v1/rooms") {
        return { rooms: [makeRoom({ name: "dana", color: "#0000ff", avatar: blueAvatar as never })] };
      }
      if (path === `/v1/devices/${DEVICE_ID}/api/rooms`) {
        return { rooms: [makeRoom({ name: "dana", color: "#ff0000", avatar: redAvatar as never })] };
      }
      if (path === `/v1/devices/${DEVICE_ID}/api/agents/dana/overview`) {
        return { name: "dana", color: "#ff0000", avatar: redAvatar };
      }
      return {};
    });

    await actualRooms.listRooms();
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", DEVICE_ID)).toBeUndefined();

    await actualRooms.listRooms(DEVICE_ID);
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", DEVICE_ID)?.color).toBe("#ff0000");

    await actualRooms.getAgentOverview("dana", DEVICE_ID);
    expect(getAgentAvatar("dana")?.color).toBe("#0000ff");
    expect(getAgentAvatar("dana", DEVICE_ID)?.color).toBe("#ff0000");
  });

  it("excludes remote agents from local RoomSettings member picker", async () => {
    const localTeam = makeRoom({ name: "finance", kind: "team", lead: "dana", members: ["ops"] });
    const rows = [
      makeRoom({ name: "dana", title: "Local Lead" }),
      makeRoom({ name: "ops", title: "Local Ops" }),
      makeRoom({ name: "peeronly", title: "Remote Peer Only", device: DEVICE_ID, deviceName: DEVICE_NAME }),
    ];

    render(<RoomSettings room={localTeam} rows={rows} initialTab="members" onClose={vi.fn()} />);
    await waitFor(() => {
      expect(screen.getByText("Local Ops")).toBeTruthy();
    });
    expect(screen.queryByText("peeronly")).toBeNull();
    expect(screen.queryByText("Remote Peer Only")).toBeNull();
  });

  it("shows a read-only profile modal with Edit on <laptop> for remote agents", async () => {
    vi.mocked(getAgentOverview).mockResolvedValue({
      name: "dana",
      kind: "agent",
      title: "Remote Ops",
      color: "success",
      persona_line: "Handles deployments on NixOS.",
      created_at: 1000,
      presence: { state: "online", label: "Online", since: 0, session_id: "" },
      now: null,
      activity: [],
      week: { days: [], turns: 12, questions: 0, notes: 0, tokens: 0 },
      memory: { entries: [], total: 5 },
      knowledge: { available: true, pages: 3, changed_7d: 1, weeks: [], recent: [] },
      job: "Infrastructure lead",
      looks_after: { channels: [], teams: ["infra"] },
    });

    window.location.hash = "#/chats/d_91be04aa~dana";
    render(<RoomView room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })} project="" />);

    fireEvent.click(screen.getByLabelText("Chat actions"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "View profile" }));

    await waitFor(() => {
      expect(getAgentOverview).toHaveBeenCalledWith("dana", DEVICE_ID);
    });
    expect(screen.getByText(`Edit on ${DEVICE_NAME}.`)).toBeTruthy();
    expect(screen.getByText("Handles deployments on NixOS.")).toBeTruthy();
    expect(screen.getByText("Infrastructure lead")).toBeTruthy();
    expect(window.location.hash).toBe("#/chats/d_91be04aa~dana");
  });
});
