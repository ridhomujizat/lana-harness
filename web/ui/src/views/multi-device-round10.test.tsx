import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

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
  return {
    ...actual,
    listEvents: vi.fn(),
    getSessionUsage: vi.fn(),
  };
});

vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, compactSession: vi.fn(), cancelTurn: vi.fn() };
});

vi.mock("../api/jobs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/jobs")>();
  return { ...actual, listSessionJobs: vi.fn(), stopSessionJob: vi.fn() };
});

vi.mock("../api/discussion", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/discussion")>();
  return { ...actual, stopDiscussion: vi.fn() };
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
    listProjectAttachments: vi.fn().mockResolvedValue([]),
    listProjectGroups: vi.fn().mockResolvedValue([]),
  };
});

import { openStream, request } from "../api/client";
import { stopDiscussion } from "../api/discussion";
import { listSessionJobs, stopSessionJob } from "../api/jobs";
import { listProjectChats, listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import {
  getAgentOverview,
  listRooms,
  markRoomRead,
  openRoomsStream,
  roomSegments,
  sendToRoom,
} from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { getSessionUsage, listEvents } from "../api/sessions";
import { compactSession } from "../api/turns";
import { resetFloating } from "../app/floating-agent-store";
import { agentLabel } from "./agent-label";
import { ChatsPage } from "./chats";
import { FloatingAgent } from "./floating-agent";
import { resetRoomsStore } from "./presence";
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
    folder: `/home/nixos/${id}`,
    icon: "folder",
    color: "violet",
    lead: "dana",
    members: ["ops"],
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
    stats: { chats: 2, needs_you: 0, working: 0, files: 0 },
    instructions: { text: "", from_file: "" },
  } as unknown as Project;
}

beforeEach(() => {
  vi.clearAllMocks();
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  resetFloating();
  vi.mocked(openRoomsStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(openStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(listSessionJobs).mockResolvedValue([]);
  vi.mocked(stopSessionJob).mockResolvedValue({
    id: "j1",
    command: "sleep 10",
    status: "killed",
    exit_code: 0,
    pid: 42,
    started_at: 1000,
    ended_at: 2000,
    tail: "",
  });
  vi.mocked(getSessionUsage).mockResolvedValue({
    context_tokens: 1000,
    context_window: 10000,
    compact_at: 8000,
  } as never);
  vi.mocked(compactSession).mockResolvedValue({ tokens_before: 1000, tokens_after: 200 });
  vi.mocked(stopDiscussion).mockResolvedValue({ stopped: true });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_peer",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Round 10 multi-device regressions", () => {
  it("routes compact, background jobs, stop job, usage, and discussion stop through the device proxy", async () => {
    const actualTurns = await vi.importActual<typeof import("../api/turns")>("../api/turns");
    const actualJobs = await vi.importActual<typeof import("../api/jobs")>("../api/jobs");
    const actualDisc = await vi.importActual<typeof import("../api/discussion")>("../api/discussion");
    const actualSessions = await vi.importActual<typeof import("../api/sessions")>("../api/sessions");
    vi.mocked(request).mockResolvedValue({} as never);

    await actualTurns.compactSession("s_peer", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith("POST", `/v1/devices/${DEVICE_ID}/api/sessions/s_peer/compact`);
    await actualJobs.listSessionJobs("s_peer", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith("GET", `/v1/devices/${DEVICE_ID}/api/sessions/s_peer/jobs`);
    await actualJobs.stopSessionJob("s_peer", "j1", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith("POST", `/v1/devices/${DEVICE_ID}/api/sessions/s_peer/jobs/j1/stop`);
    await actualDisc.stopDiscussion("s_peer", "stop", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith(
      "POST",
      `/v1/devices/${DEVICE_ID}/api/sessions/s_peer/discussion/stop`,
      { mode: "stop" }
    );
    await actualSessions.getSessionUsage("s_peer", DEVICE_ID);
    expect(request).toHaveBeenLastCalledWith("GET", `/v1/devices/${DEVICE_ID}/api/sessions/s_peer/usage`);

    // End-to-end through RoomView for remote agent
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        {
          session_id: "s_peer",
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
    vi.mocked(listSessionJobs).mockResolvedValue([
      {
        id: "j1",
        command: "nix build",
        status: "running",
        exit_code: 0,
        pid: 99,
        started_at: Date.now() - 5000,
        ended_at: null,
        tail: "",
      },
    ]);

    render(<RoomView room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })} project="" />);

    await waitFor(() => {
      expect(listSessionJobs).toHaveBeenCalledWith("s_peer", DEVICE_ID);
      expect(getSessionUsage).toHaveBeenCalledWith("s_peer", DEVICE_ID);
    });

    // Open tasks drawer and stop job -> routed to DEVICE_ID
    fireEvent.click(await screen.findByRole("button", { name: /Background tasks/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Stop$/ }));
    await waitFor(() => {
      expect(stopSessionJob).toHaveBeenCalledWith("s_peer", "j1", DEVICE_ID);
    });

    // Trigger /compact -> routed to DEVICE_ID
    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "/compact" } });
    fireEvent.click(screen.getByLabelText(/Send message|Run command/));
    await waitFor(() => {
      expect(compactSession).toHaveBeenCalledWith("s_peer", DEVICE_ID);
    });
  });

  it("lets explicit openRoom() click switch Floating Agent to reconnected remote even when it matches saved current", async () => {
    vi.mocked(listRooms).mockImplementation(async (device?: string) => {
      if (device === DEVICE_ID) {
        return [
          makeRoom({
            name: "dana",
            title: "Remote Ops",
            presence: { state: "waiting", label: "Waiting on approval: bash", since: 100, session_id: "sr" },
            last_active_at: 9000,
          }),
        ];
      }
      return [makeRoom({ name: "dana", title: "Local Finance", last_active_at: 1000 })];
    });

    resetFloating({ current: `${DEVICE_ID}~dana`, open: true, view: "room" });
    render(
      <FloatingAgent
        route={{ section: "workbench", view: "workbench", params: {}, hash: "#/workbench" } as never}
      />
    );

    // Initially shows local dana while remote is offline
    expect(await screen.findByLabelText("Message dana")).toBeTruthy();
    expect(screen.getAllByText("Local Finance").length).toBeGreaterThan(0);

    // Remote reconnects with needs-you approval -> stays pinned on local until user clicks
    act(() => {
      setOnlineDevices([
        { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
      ]);
    });
    const viewRemoteBtn = await screen.findByRole("button", { name: /Waiting on approval: bash/i });
    expect(screen.getAllByText("Local Finance").length).toBeGreaterThan(0);

    // User explicitly clicks the Needs you strip to switch to remote dana
    fireEvent.click(viewRemoteBtn);

    await waitFor(() => {
      expect(screen.queryByText("Local Finance")).toBeNull();
    });

    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "check remote approval" } });
    fireEvent.click(screen.getByLabelText("Send message"));
    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith(
        "dana",
        { text: "check remote approval", project: "" },
        DEVICE_ID
      );
    });
  });

  it("preserves remote project and session_id in ProjectPanel links and ChatsPage forwarding", async () => {
    vi.mocked(listProjects).mockResolvedValue([makeProject("remote-proj", "Remote App")]);
    vi.mocked(listProjectChats).mockResolvedValue([
      { session_id: "s_alpha", agent: "dana", title: "Topic Alpha", status: "idle", updated_at: 2000 } as never,
      { session_id: "s_beta", agent: "dana", title: "Topic Beta", status: "idle", updated_at: 1000 } as never,
    ]);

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

    // Also verifies P2 #5: agentLabel does not expose internal device ID
    expect(await screen.findByText("Project · dana leads · 2 agents")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: /Chats/ }));
    const alphaLink = (await screen.findByText("Topic Alpha")).closest("a");
    const betaLink = (await screen.findByText("Topic Beta")).closest("a");
    expect(alphaLink?.getAttribute("href")).toBe(
      `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}?project=remote-proj&session=s_alpha`
    );
    expect(betaLink?.getAttribute("href")).toBe(
      `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}?project=remote-proj&session=s_beta`
    );

    // ChatsPage forwards project and focusSession into RoomView
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    vi.mocked(listRooms).mockImplementation(async (device?: string) =>
      device === DEVICE_ID ? [makeRoom({ name: "dana" })] : []
    );
    render(<ChatsPage roomName={`${DEVICE_ID}~dana`} project="remote-proj" focusSession="s_beta" />);
    await waitFor(() => {
      expect(roomSegments).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({ project: "remote-proj" }),
        DEVICE_ID
      );
    });
  });

  it("closes remote project picker and disables View profile when the laptop goes offline", async () => {
    vi.mocked(listProjects).mockResolvedValue([makeProject("remote-proj", "Remote App")]);
    const remoteRoom = makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME });

    const { rerender } = render(<RoomView room={remoteRoom} project="" offline={false} />);

    fireEvent.click(screen.getByLabelText("Chat actions"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Choose a project…" }));
    expect(await screen.findByText("Remote App")).toBeTruthy();

    // Laptop goes offline -> picker closes immediately
    rerender(<RoomView room={remoteRoom} project="" offline={true} />);
    await waitFor(() => {
      expect(screen.queryByText("Remote App")).toBeNull();
    });
    expect(screen.getByText(`${DEVICE_NAME} is offline`)).toBeTruthy();

    // View profile and Choose a project are disabled when offline
    fireEvent.click(screen.getByLabelText("Chat actions"));
    const profileItem = (await screen.findByRole("menuitem", { name: "View profile" })) as HTMLButtonElement;
    const projectItem = screen.getByRole("menuitem", { name: "Choose a project…" }) as HTMLButtonElement;
    expect(profileItem.disabled).toBe(true);
    expect(projectItem.disabled).toBe(true);
    fireEvent.click(profileItem);
    expect(getAgentOverview).not.toHaveBeenCalled();
  });

  it("never exposes internal device IDs as agent display names", () => {
    expect(agentLabel(`${DEVICE_ID}~dana`, {})).toBe("dana");
    expect(
      agentLabel(`${DEVICE_ID}~dana`, {
        [`${DEVICE_ID}~dana`]: makeRoom({ name: "dana", device: DEVICE_ID }),
      })
    ).toBe("dana");
    expect(
      agentLabel(`${DEVICE_ID}~dana`, {
        [`${DEVICE_ID}~dana`]: makeRoom({
          name: "dana",
          display_name: "Dana Nix",
          device: DEVICE_ID,
        }),
      })
    ).toBe("Dana Nix");
  });
});
