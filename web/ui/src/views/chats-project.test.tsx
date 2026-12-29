import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

/* Spec 94 REQ-PJ-036: a room whose agent is busy in a project shows that
   project as a chip in the row subtitle, never as "in <project>" text. */
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(async () => ({ read_at: 0 })),
    archiveRoom: vi.fn(),
    clearRoom: vi.fn(),
  };
});
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn() };
});
vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn() };
});
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});
vi.mock("../api/attachments", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/attachments")>();
  return { ...actual, uploadAttachments: vi.fn() };
});

import { listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import { openRoomsStream } from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { ChatsPage, resetProjectNamesCache } from "./chats";

const NO_ROOM = "__none__";

function project(): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "rocket",
    color: "blue",
    folder: "/Users/me/Projects/postmen",
    linked: false,
    lead: "postman-creater",
    members: [],
    groups: [],
    instructions: { source: "folder" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1,
    updated_at: 2,
    folder_info: {
      exists: true,
      git: true,
      git_root: "/Users/me/Projects/postmen",
      branch: "main",
      head: "abc1234",
      agents_md: true,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/postmen",
    stats: { chats: 1, needs_you: 0, working: 0, last_active: 5 },
  };
}

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: { state: "online", label: "Active 2 min ago", since: 0, session_id: "" },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function installRows(rows: RoomRow[]): void {
  vi.mocked(openRoomsStream).mockImplementation((handlers) => {
    handlers.onRooms(rows);
    handlers.onState?.(true);
    return { close: () => {} };
  });
}

beforeEach(() => {
  resetProjectNamesCache();
  vi.mocked(listProjects).mockResolvedValue([project()]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Chat list project subtitle (REQ-PJ-036)", () => {
  it("shows the project the agent is busy in as a chip in the row subtitle", async () => {
    installRows([
      room({
        name: "dana",
        title: "Finance",
        presence: {
          state: "working",
          label: "Running bash",
          since: 1,
          session_id: "s_proj",
          project: "postmen",
        },
      }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);

    expect(await screen.findByText("Postmen")).toBeTruthy();
    const row = screen.getByText("Finance").closest(".rooms-row") as HTMLElement;
    expect(row.querySelector(".rooms-row-title .project-chip")?.textContent).toBe("Postmen");
    expect(row.querySelector(".rooms-row-title-text")?.textContent).toBe("Finance");
    expect(screen.queryByText(/in Postmen/)).toBeNull();
  });
});
