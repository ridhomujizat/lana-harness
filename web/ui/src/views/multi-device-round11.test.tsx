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

vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, cancelTurn: vi.fn() };
});

vi.mock("../api/jobs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/jobs")>();
  return { ...actual, listSessionJobs: vi.fn() };
});

vi.mock("../api/presence", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/presence")>();
  return { ...actual, reportPresence: vi.fn() };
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
    updateProject: vi.fn(),
    createProjectGroup: vi.fn(),
    listProjectChats: vi.fn().mockResolvedValue([]),
    listProjectAttachments: vi.fn().mockResolvedValue([]),
    listProjectGroups: vi.fn().mockResolvedValue([]),
  };
});

import { uploadAttachments } from "../api/attachments";
import { openStream, request } from "../api/client";
import type { StreamHandlers } from "../api/client";
import { listSessionJobs } from "../api/jobs";
import { reportPresence } from "../api/presence";
import { createProjectGroup, listProjects, updateProject } from "../api/projects";
import type { Project } from "../api/projects";
import {
  listRooms,
  markRoomRead,
  openRoomsStream,
  roomSegments,
  sendToRoom,
  uploadRoomAttachments,
} from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { getSessionUsage, listEvents } from "../api/sessions";
import { cancelTurn } from "../api/turns";
import { ChatsPage } from "./chats";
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

const openedStreams = new Map<string, StreamHandlers>();

beforeEach(() => {
  vi.clearAllMocks();
  openedStreams.clear();
  onlineState.devices = [];
  onlineState.listeners.clear();
  resetRoomsStore();
  window.location.hash = "";
  vi.mocked(openRoomsStream).mockReturnValue({ close: vi.fn() });
  vi.mocked(openStream).mockImplementation((id, handlers) => {
    if (handlers) openedStreams.set(id, handlers);
    return { close: vi.fn() };
  });
  vi.mocked(request).mockResolvedValue({ entries: [] } as never);
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(markRoomRead).mockResolvedValue(undefined as never);
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(listSessionJobs).mockResolvedValue([]);
  vi.mocked(getSessionUsage).mockResolvedValue(null as never);
  vi.mocked(reportPresence).mockResolvedValue(undefined);
  vi.mocked(cancelTurn).mockResolvedValue({ turn: "t1" });
  vi.mocked(uploadAttachments).mockResolvedValue([
    { path: "attachments/report.pdf", name: "report.pdf", media_type: "application/pdf", size: 12 },
  ]);
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_1",
    created: true,
    turn: "started",
    turn_id: "t1",
  });
});

afterEach(() => {
  resetRoomsStore();
});

describe("Round 11 multi-device regressions", () => {
  it("disables remote invite and Send to agent mutations in remote project chats", async () => {
    vi.mocked(listProjects).mockResolvedValue([makeProject("repo", "Repo")]);
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_peer", project: "repo" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [
        {
          seq: 1,
          kind: "turn/start",
          created_at: 1000,
          turn_id: "t1",
          payload: {},
        },
        {
          seq: 2,
          kind: "file/sent",
          created_at: 1001,
          turn_id: "t1",
          payload: {
            path: "attachments/spec.pdf",
            name: "spec.pdf",
            media_type: "application/pdf",
            size: 100,
          },
        },
        {
          seq: 3,
          kind: "assistant/message",
          created_at: 1002,
          turn_id: "t1",
          payload: { content: [{ type: "text", text: "Here is the spec." }] },
        },
        {
          seq: 4,
          kind: "turn/end",
          created_at: 1003,
          turn_id: "t1",
          payload: {},
        },
      ],
      last_seq: 4,
    });

    render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
      />
    );

    await waitFor(() => {
      expect(screen.getByText("Here is the spec.")).toBeTruthy();
    });
    // No "Send to agent" button on remote project chat
    expect(screen.queryByRole("button", { name: /Send to agent/i })).toBeNull();

    // Mentioning another agent sends directly to remote room without opening local InviteDialog
    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "@ops please check" } });
    fireEvent.click(screen.getByLabelText("Send message"));

    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({ text: "@ops please check", project: "repo" }),
        DEVICE_ID
      );
    });
    expect(updateProject).not.toHaveBeenCalled();
    expect(createProjectGroup).not.toHaveBeenCalled();
  });

  it("preserves device prefix on /new and Switch Project from a remote project chat", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      makeProject("repo", "Repo"),
      makeProject("other", "Other Repo"),
    ]);
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [makeSegment({ session_id: "s_old", project: "repo" })],
      has_more: false,
    });
    vi.mocked(sendToRoom).mockResolvedValue({
      session_id: "s_1",
      created: true,
      turn: "started",
      turn_id: "t1",
    });

    render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
      />
    );

    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "/new first message" } });
    fireEvent.click(screen.getByLabelText(/Send message|Run command/));

    await waitFor(() => {
      expect(window.location.hash).toBe(
        `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}?project=repo&session=s_1`
      );
    });

    // Switch project from ProjectPanel keeps device prefix
    fireEvent.click(screen.getByLabelText("Chat actions"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Choose a project…" }));
    const projectPanel = await screen.findByRole("dialog", { name: "Project" });
    const switchBtn = projectPanel.querySelector("button.pj-head-project") as HTMLButtonElement;
    expect(switchBtn).not.toBeNull();
    fireEvent.click(switchBtn);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Other Repo" }));

    expect(window.location.hash).toBe(
      `#/chats/${encodeURIComponent(`${DEVICE_ID}~dana`)}?project=other`
    );
  });

  it("pages in an older focusSession before uploading attachments so files never land on s5", async () => {
    vi.mocked(roomSegments).mockImplementation(async (_name, params) => {
      if (params && params.before) {
        return {
          segments: [makeSegment({ session_id: "s_target", updated_at: 1000, project: "repo" })],
          has_more: false,
        };
      }
      return {
        segments: [
          makeSegment({ session_id: "s1", updated_at: 2000, project: "repo" }),
          makeSegment({ session_id: "s2", updated_at: 3000, project: "repo" }),
          makeSegment({ session_id: "s3", updated_at: 4000, project: "repo" }),
          makeSegment({ session_id: "s4", updated_at: 5000, project: "repo" }),
          makeSegment({ session_id: "s5", updated_at: 6000, project: "repo" }),
        ],
        has_more: true,
      };
    });

    const { container } = render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
        focusSession="s_target"
      />
    );

    // Wait for automatic paging to load s_target
    await waitFor(() => {
      expect(openStream).toHaveBeenCalledWith(
        "s_target",
        expect.objectContaining({ device: DEVICE_ID })
      );
    });

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    const pdf = new File(["%PDF-1.4"], "report.pdf", { type: "application/pdf" });
    fireEvent.change(fileInput, { target: { files: [pdf] } });

    const textarea = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "Review" } });
    fireEvent.click(screen.getByLabelText("Send message"));

    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({
          text: "Review",
          attachments: ["attachments/report.pdf"],
          session_id: "s_target",
          project: "repo",
        }),
        DEVICE_ID
      );
    });
    expect(uploadAttachments).toHaveBeenCalledWith(
      "s_target",
      [pdf],
      expect.anything(),
      DEVICE_ID
    );
    expect(uploadRoomAttachments).not.toHaveBeenCalled();
  });

  it("unifies SSE, background tasks, ContextMeter, and Stop on the focused session s_old", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        makeSegment({ session_id: "s_old", updated_at: 1000, project: "repo" }),
        makeSegment({ session_id: "s_new", updated_at: 5000, status: "running", project: "repo" }),
      ],
      has_more: false,
    });

    render(
      <RoomView
        room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })}
        project="repo"
        focusSession="s_old"
      />
    );

    await waitFor(() => {
      expect(openStream).toHaveBeenCalledWith("s_old", expect.objectContaining({ device: DEVICE_ID }));
      expect(listSessionJobs).toHaveBeenCalledWith("s_old", DEVICE_ID);
      expect(getSessionUsage).toHaveBeenCalledWith("s_old", DEVICE_ID);
    });
    expect(openStream).not.toHaveBeenCalledWith("s_new", expect.anything());

    // Only s_old status triggers Stop, and Stop cancels s_old
    act(() => {
      openedStreams.get("s_old")?.onStatus?.({ turn_running: true } as never);
    });
    const stopBtn = await screen.findByLabelText("Stop the running turn");
    fireEvent.click(stopBtn);
    await waitFor(() => {
      expect(cancelTurn).toHaveBeenCalledWith("s_old", DEVICE_ID);
    });
  });

  it("resets composer draft and pending attachments when switching topics on the same agent", async () => {
    setOnlineDevices([
      { id: DEVICE_ID, name: DEVICE_NAME, status: "online", features: ["chats"] },
    ]);
    vi.mocked(listRooms).mockImplementation(async (device?: string) =>
      device === DEVICE_ID ? [makeRoom({ name: "dana" })] : []
    );
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        makeSegment({ session_id: "s_old", updated_at: 1000, project: "repo" }),
        makeSegment({ session_id: "s_new", updated_at: 2000, project: "repo" }),
      ],
      has_more: false,
    });

    const { container, rerender } = render(
      <ChatsPage roomName={`${DEVICE_ID}~dana`} project="repo" focusSession="s_old" />
    );

    const textarea1 = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    fireEvent.change(textarea1, { target: { value: "draft for old" } });
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    const pdf = new File(["%PDF-1.4"], "old.pdf", { type: "application/pdf" });
    fireEvent.change(fileInput, { target: { files: [pdf] } });
    expect(screen.getByText("old.pdf")).toBeTruthy();

    // Switch to another topic on the same remote agent
    rerender(<ChatsPage roomName={`${DEVICE_ID}~dana`} project="repo" focusSession="s_new" />);

    const textarea2 = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    expect(textarea2.value).toBe("");
    expect(screen.queryByText("old.pdf")).toBeNull();

    fireEvent.change(textarea2, { target: { value: "fresh for new" } });
    fireEvent.click(screen.getByLabelText("Send message"));

    await waitFor(() => {
      expect(sendToRoom).toHaveBeenCalledWith(
        "dana",
        { text: "fresh for new", session_id: "s_new", project: "repo" },
        DEVICE_ID
      );
    });
    expect(uploadAttachments).not.toHaveBeenCalled();
  });

  it("never reports local session presence for remote rooms", async () => {
    const focusSpy = vi.spyOn(document, "hasFocus").mockReturnValue(true);
    try {
      vi.mocked(roomSegments).mockResolvedValue({
        segments: [makeSegment({ session_id: "s_peer" })],
        has_more: false,
      });

      const { unmount } = render(
        <RoomView room={makeRoom({ name: "dana", device: DEVICE_ID, deviceName: DEVICE_NAME })} project="" />
      );
      await waitFor(() => {
        expect(openStream).toHaveBeenCalledWith("s_peer", expect.objectContaining({ device: DEVICE_ID }));
      });
      expect(reportPresence).not.toHaveBeenCalled();
      unmount();

      // Local rooms still report presence as before
      vi.mocked(roomSegments).mockResolvedValue({
        segments: [makeSegment({ session_id: "s_local" })],
        has_more: false,
      });
      render(<RoomView room={makeRoom({ name: "dana" })} project="" />);
      await waitFor(() => {
        expect(reportPresence).toHaveBeenCalledWith("s_local", true);
      });
    } finally {
      focusSpy.mockRestore();
    }
  });
});
