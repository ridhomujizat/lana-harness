import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

/* The room calls and the session stream are mocked so the list, the timeline,
   dividers, the older-page load, the live activity row and the composer can be
   observed (AC-ROOM-002, AC-ROOM-003, AC-ROOM-006). Spec 85 adds archive and
   clear, so those calls and cancelTurn are mocked too. */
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
vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, cancelTurn: vi.fn() };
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
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn() };
});

import { openStream } from "../api/client";
import type { StreamHandlers } from "../api/client";
import { listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import {
  archiveRoom,
  clearRoom,
  listRooms,
  openRoomsStream,
  roomSegments,
  sendToRoom,
} from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { cancelTurn } from "../api/turns";
import { PhoneChatRow } from "./chat-archive";
import { ChatsPage } from "./chats";
import { ChatList, ChatRoom } from "./floating-agent-panel";
import { resetRoomsStore, roomNeedsYou } from "./presence";
import { resetProjectNamesCache } from "./project-names";

/* A room name that matches no row keeps the list rendered without mounting the
   timeline, so the list assertions are unambiguous. */
const NO_ROOM = "__none__";

function presence(overrides: Partial<RoomRow["presence"]> = {}): RoomRow["presence"] {
  return {
    state: "online",
    label: "Active 2 min ago",
    since: 0,
    session_id: "",
    ...overrides,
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
    presence: presence(),
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function segment(overrides: Partial<Segment> = {}): Segment {
  return {
    session_id: "s_web",
    channel: "web",
    address: "owner",
    created_at: 5000,
    updated_at: 6000,
    turn_count: 1,
    status: "idle",
    ...overrides,
  };
}

function ev(
  seq: number,
  kind: string,
  turnId: string,
  payload: Record<string, unknown>
): SessionEvent {
  return { seq, kind, turn_id: turnId, created_at: seq, payload };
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
  vi.mocked(listProjects).mockResolvedValue([]);
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_web",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
  vi.mocked(archiveRoom).mockResolvedValue({ archived_at: 5000 });
  vi.mocked(clearRoom).mockResolvedValue({ cleared_at: 6000, previous: 0 });
  vi.mocked(cancelTurn).mockResolvedValue({ turn: "t1" });
  vi.mocked(openStream).mockImplementation(() => ({ close: () => {} }));
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Chats list (REQ-ROOM-001)", () => {
  it("explains when a newly created agent needs a restart before its room is ready", async () => {
    installRows([room()]);
    render(<ChatsPage roomName="new-agent" restartRequired />);
    expect(await screen.findByText(/Restart Lana to start chatting/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open settings" }).getAttribute("href")).toBe("#/settings/general");
  });

  it("renders rows with the presence label and the unread badge", async () => {
    installRows([
      room({
        name: "dana",
        title: "Finance",
        unread: 2,
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since: 0,
          session_id: "s1",
        },
      }),
      room({
        name: "cody",
        title: "Coding",
        presence: {
          state: "online",
          label: "Active 2 min ago",
          since: 0,
          session_id: "s2",
        },
        last_message: {
          role: "assistant",
          agent: "cody",
          preview: "All tests green.",
          at: Date.now(),
          session_id: "s2",
          channel: "web",
        },
      }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);

    expect(await screen.findByText("Waiting for your answer")).toBeTruthy();
    expect(screen.getByLabelText("2 unread")).toBeTruthy();
    expect(screen.getByText("cody")).toBeTruthy();
    expect(screen.getByText("All tests green.")).toBeTruthy();
  });

  it("shows the laptop chip beside the name for remote rows, never in the subtitle or on local rows", async () => {
    installRows([
      room({
        name: "dana",
        title: "Finance",
        device: "d_remote",
        deviceName: "NixOS laptop",
      }),
      room({ name: "cody", title: "Coding" }),
    ]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("dana")).toBeTruthy();

    const rows = Array.from(container.querySelectorAll(".rooms-rows .rooms-row"));
    const remote = rows.find((row) => row.textContent?.includes("dana")) as HTMLElement;
    const local = rows.find((row) => row.textContent?.includes("cody")) as HTMLElement;
    const chips = remote.querySelectorAll(".rooms-row-top .mdv-laptop-chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]?.textContent).toBe("NixOS laptop");
    expect(remote.querySelector(".rooms-row-title")?.textContent).not.toContain(
      "NixOS laptop"
    );
    expect(local.querySelectorAll(".mdv-laptop-chip")).toHaveLength(0);
  });

  it("still searches remote rows by device name", async () => {
    installRows([
      room({
        name: "dana",
        title: "Finance",
        device: "d_remote",
        deviceName: "NixOS laptop",
      }),
      room({ name: "cody", title: "Coding" }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("dana")).toBeTruthy();

    fireEvent.change(screen.getByLabelText("Search agents and messages"), {
      target: { value: "NixOS" },
    });
    expect(screen.getByText("dana")).toBeTruthy();
    expect(screen.queryByText("cody")).toBeNull();
  });

  it("shows the laptop chip on the phone row for remote rows only", () => {
    const remote = room({ name: "dana", device: "d_remote", deviceName: "NixOS laptop" });
    const local = room({ name: "cody" });
    const { container } = render(
      <>
        <PhoneChatRow row={remote} colors={{ dana: "success" }} href="#/chats/d_remote~dana" />
        <PhoneChatRow row={local} colors={{ cody: "success" }} href="#/chats/cody" />
      </>
    );
    const rows = container.querySelectorAll(".rooms-row");
    expect(rows[0]?.querySelectorAll(".rooms-row-top .mdv-laptop-chip")).toHaveLength(1);
    expect(rows[1]?.querySelectorAll(".mdv-laptop-chip")).toHaveLength(0);
  });

  it("narrows the rows when Needs you is picked", async () => {
    installRows([
      room({
        name: "dana",
        presence: { state: "waiting", label: "Waiting for your answer", since: 0, session_id: "s1" },
      }),
      room({
        name: "cody",
        presence: { state: "working", label: "Running bash", since: 0, session_id: "s2" },
      }),
      room({
        name: "opi",
        presence: { state: "problem", label: "provider returned 429", since: 0, session_id: "s3" },
      }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("cody")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Needs you 2" }));

    expect(screen.queryByText("cody")).toBeNull();
    expect(screen.getByText("dana")).toBeTruthy();
    expect(screen.getByText("opi")).toBeTruthy();
  });
});

describe("Room timeline (REQ-ROOM-002)", () => {
  it("joins two segments with a via Telegram divider and a compaction divider", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({
          session_id: "s_tg",
          channel: "telegram",
          address: "12345",
          created_at: 1000,
          updated_at: 2000,
        }),
        segment({
          session_id: "s_web",
          channel: "web",
          address: "owner",
          created_at: 5000,
          updated_at: 6000,
        }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_tg") {
        return {
          events: [
            ev(1, "user/message", "t1", {
              content: [{ type: "text", text: "hello from telegram" }],
            }),
          ],
          last_seq: 1,
        };
      }
      if (id === "s_web") {
        return {
          events: [
            ev(10, "turn/start", "t2", { turn_id: "t2" }),
            ev(11, "user/message", "t2", {
              content: [{ type: "text", text: "web message" }],
            }),
            ev(12, "compaction/summary", "t2", { summary: "earlier messages" }),
            ev(13, "assistant/message", "t2", {
              content: [{ type: "text", text: "web answer" }],
            }),
            ev(14, "turn/end", "t2", { reason: "end_turn" }),
          ],
          last_seq: 14,
        };
      }
      return { events: [], last_seq: 0 };
    });
    installRows([room({ name: "dana" })]);

    render(<ChatsPage roomName="dana" />);

    expect(await screen.findByText("hello from telegram")).toBeTruthy();
    expect(screen.getByText(/via Telegram/)).toBeTruthy();
    expect(screen.getByText(/summarized earlier messages/)).toBeTruthy();
    expect(screen.getByText("web message")).toBeTruthy();
    expect(screen.getByText("web answer")).toBeTruthy();
  });

  it("skips a segment whose events have no visible item", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({
          session_id: "s_a",
          channel: "web",
          created_at: 1000,
          updated_at: 2000,
        }),
        segment({
          session_id: "s_empty",
          channel: "cli",
          created_at: 3000,
          updated_at: 4000,
          turn_count: 0,
        }),
        segment({
          session_id: "s_c",
          channel: "telegram",
          created_at: 5000,
          updated_at: 6000,
        }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_a") {
        return {
          events: [
            ev(1, "user/message", "t1", {
              content: [{ type: "text", text: "first message" }],
            }),
          ],
          last_seq: 1,
        };
      }
      if (id === "s_empty") {
        /* A session with only runtime events makes no visible item. */
        return {
          events: [
            ev(5, "turn/start", "t9", { turn_id: "t9" }),
            ev(6, "turn/end", "t9", { reason: "end_turn" }),
          ],
          last_seq: 6,
        };
      }
      if (id === "s_c") {
        return {
          events: [
            ev(10, "user/message", "t2", {
              content: [{ type: "text", text: "second message" }],
            }),
          ],
          last_seq: 10,
        };
      }
      return { events: [], last_seq: 0 };
    });
    installRows([room({ name: "dana" })]);

    const { container } = render(<ChatsPage roomName="dana" />);

    expect(await screen.findByText("first message")).toBeTruthy();
    expect(screen.getByText("second message")).toBeTruthy();
    /* The empty CLI segment adds no divider, so one divider sits between the
       two visible segments and one opens the first. */
    expect(screen.queryByText(/via CLI/)).toBeNull();
    expect(container.querySelectorAll(".room-divider").length).toBe(2);
  });

  it("shows a lighter New topic divider between same-channel same-day segments", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({
          session_id: "s_one",
          channel: "web",
          created_at: 1000,
          updated_at: 2000,
        }),
        segment({
          session_id: "s_two",
          channel: "web",
          created_at: 5000,
          updated_at: 6000,
        }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_one") {
        return {
          events: [
            ev(1, "user/message", "t1", {
              content: [{ type: "text", text: "first topic" }],
            }),
          ],
          last_seq: 1,
        };
      }
      if (id === "s_two") {
        return {
          events: [
            ev(10, "user/message", "t2", {
              content: [{ type: "text", text: "second topic" }],
            }),
          ],
          last_seq: 10,
        };
      }
      return { events: [], last_seq: 0 };
    });
    installRows([room({ name: "dana" })]);

    const { container } = render(<ChatsPage roomName="dana" />);

    expect(await screen.findByText("first topic")).toBeTruthy();
    expect(screen.getByText("second topic")).toBeTruthy();
    /* The second segment keeps the lighter "New topic" divider instead of
       repeating "via Web · <date>". */
    expect(
      screen.getByText("New topic", { selector: ".room-divider-text" })
    ).toBeTruthy();
    expect(container.querySelector(".room-divider-light")).not.toBeNull();
    expect(screen.getAllByText(/via Web/).length).toBe(1);
  });
});

describe("Older segments (AC-ROOM-003)", () => {
  it("requests the previous page with before when the timeline scrolls to the top", async () => {
    vi.mocked(roomSegments).mockImplementation(async (_name, params) => {
      if (params && params.before) {
        return {
          segments: [
            segment({
              session_id: "s_old",
              created_at: 500,
              updated_at: 600,
              turn_count: 0,
            }),
          ],
          has_more: false,
        };
      }
      return {
        segments: [segment({ session_id: "s_new", created_at: 5000, updated_at: 6000 })],
        has_more: true,
      };
    });
    installRows([room({ name: "dana" })]);

    const { container } = render(<ChatsPage roomName="dana" />);
    await waitFor(() => {
      expect(vi.mocked(roomSegments)).toHaveBeenCalledWith("dana", {
        limit: 5,
        project: "none",
      });
    });

    const scroll = container.querySelector(".room-timeline-scroll") as HTMLElement;
    fireEvent.scroll(scroll, { target: { scrollTop: 0 } });

    await waitFor(() => {
      expect(vi.mocked(roomSegments)).toHaveBeenCalledWith("dana", {
        before: 6000,
        limit: 5,
        project: "none",
      });
    });
  });
});

describe("Live turn (AC-ROOM-006)", () => {
  it("shows the agent's avatar and the activity text while a turn runs", async () => {
    let handlers: StreamHandlers | null = null;
    vi.mocked(openStream).mockImplementation((_id, options) => {
      handlers = options || null;
      return { close: () => {} };
    });
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    installRows([room({ name: "dana" })]);

    render(<ChatsPage roomName="dana" />);
    await waitFor(() => {
      expect(vi.mocked(openStream)).toHaveBeenCalled();
    });

    act(() => {
      handlers?.onStatus?.({ turn_running: true });
      handlers?.onFrame?.({ kind: "tool_call", name: "bash", call_id: "c1", turn_id: "t1" });
    });

    expect((await screen.findAllByText(/running a command/)).length).toBeGreaterThan(0);
    /* An agent room shows the agent's avatar before the typing dots, in the
       running turn's foot (or the live row until that turn appears). */
    const row = document.querySelector(".turn-foot-live, .room-live.room-live-agent");
    expect(row?.textContent).toMatch(/running a command/);
    expect(row?.querySelector(".av, .agent-avatar, .agent-face")).not.toBeNull();
    expect(row?.querySelector(".typing-dots")).not.toBeNull();
    act(() => {
      handlers?.onFrame?.({ kind: "tool_call", name: "job_output", call_id: "c2", turn_id: "t1" });
    });
    expect(row?.textContent).toMatch(/checking task progress/);
  });
});

describe("Empty room (REQ-ROOM-002)", () => {
  /* A fresh room shows the face and an invitation instead of a blank timeline. */
  it("shows the room face and title for an agent room", async () => {
    installRows([room({ name: "nadia", title: "Finance" })]);

    const { container } = render(<ChatsPage roomName="nadia" />);

    expect(
      await screen.findByText("Start a conversation with nadia")
    ).toBeTruthy();
    const empty = container.querySelector(".room-empty");
    expect(empty).not.toBeNull();
    expect(empty?.querySelector(".av")).not.toBeNull();
    expect(empty?.textContent).toContain("Finance");
  });

  it("invites the team and names the lead for a team room", async () => {
    installRows([
      room({
        name: "research-squad",
        kind: "team",
        title: "",
        lead: "lana",
        members: ["rasya", "cody"],
      }),
    ]);

    render(<ChatsPage roomName="research-squad" />);

    expect(
      await screen.findByText(
        "research-squad is ready"
      )
    ).toBeTruthy();
  });
});

describe("Room composer (REQ-ROOM-003)", () => {
  it("starts a new session only with /new, like Hermes", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    installRows([room({ name: "dana" })]);

    render(<ChatsPage roomName="dana" />);
    const input = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    expect(screen.queryByRole("button", { name: "New topic" })).toBeNull();

    /* Typing "/" opens the command menu; Enter on /new arms the next message. */
    fireEvent.change(input, { target: { value: "/" } });
    expect(screen.getByRole("listbox", { name: "Commands" })).toBeTruthy();
    expect(screen.getByRole("option", { name: /New session/ })).toBeTruthy();
    fireEvent.change(input, { target: { value: "/ne" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(await screen.findByText(/won.t see the messages above/)).toBeTruthy();
    expect(input.value).toBe("");
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
        text: "halo",
        new_topic: true,
        project: "",
      });
    });

    /* "/new <message>" sends it in a fresh session at once. */
    vi.mocked(sendToRoom).mockClear();
    fireEvent.change(input, { target: { value: "/new rencana minggu depan" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
        text: "rencana minggu depan",
        new_topic: true,
        project: "",
      });
    });
  });
});

describe("Chats and project sessions", () => {
  it("lists and sends to no-project sessions even when the agent works in a project", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_chat" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [ev(1, "user/message", "t1", { content: [{ type: "text", text: "chat words" }] })],
      last_seq: 1,
    });
    installRows([
      room({
        name: "dana",
        presence: {
          state: "working",
          label: "Running bash",
          since: 1,
          session_id: "s_proj",
          project: "postmen",
        },
      }),
    ]);

    render(<ChatsPage roomName="dana" />);
    expect(await screen.findByText("chat words")).toBeTruthy();
    await waitFor(() => {
      expect(vi.mocked(roomSegments)).toHaveBeenCalledWith("dana", {
        limit: 5,
        project: "none",
      });
    });

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "to chats" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("dana", {
        text: "to chats",
        project: "",
      });
    });
  });
});

describe("Chat archive and clear (spec 85)", () => {
  it("keeps archived rows out of the list and the All count, and shows the Archived row", async () => {
    installRows([room({ name: "dana" }), room({ name: "zoe", archived_at: 5000 })]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);

    /* Only dana is active, so All counts one and the list holds one row. */
    expect(await screen.findByRole("tab", { name: "All 1" })).toBeTruthy();
    expect(container.querySelectorAll(".rooms-rows .rooms-row").length).toBe(1);

    /* The Archived row shows the names; the count is only in its label. */
    const archived = container.querySelector(".archived-row");
    expect(archived).not.toBeNull();
    expect(archived?.textContent).toContain("Archived");
    expect(archived?.getAttribute("aria-label")).toBe("Archived, 1 chat");
    expect(archived?.textContent).toContain("zoe");
  });

  it("offers Archive chat for other agents but not lana, and archives with a toast", async () => {
    installRows([room({ name: "lana" }), room({ name: "dana" })]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("lana")).toBeTruthy();

    function openRowMenu(name: string) {
      const row = screen.getByText(name).closest(".rooms-row") as HTMLElement;
      fireEvent.click(row.querySelector(".rooms-row-more") as HTMLElement);
    }

    /* lana (the main agent) has no Archive item. */
    openRowMenu("lana");
    expect(await screen.findByRole("menuitem", { name: /Clear chat/ })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Archive chat" })).toBeNull();

    /* Toggle lana's menu shut, then archive dana from its own menu. */
    openRowMenu("lana");
    await waitFor(() => {
      expect(screen.queryByRole("menuitem", { name: /Clear chat/ })).toBeNull();
    });
    openRowMenu("dana");
    fireEvent.click(await screen.findByRole("menuitem", { name: "Archive chat" }));

    expect(vi.mocked(archiveRoom)).toHaveBeenCalledWith("dana", true);
    expect(await screen.findByText("Chat archived")).toBeTruthy();
  });

  it("lists only archived rows in the archived view and never opens an active room", async () => {
    installRows([room({ name: "dana" }), room({ name: "zoe", archived_at: 5000 })]);
    window.location.hash = "";

    const { container } = render(<ChatsPage archived />);

    expect(await screen.findByText("Archived")).toBeTruthy();
    expect(screen.getByText("zoe")).toBeTruthy();
    expect(screen.queryByText("dana")).toBeNull();
    expect(container.querySelectorAll(".archived-view .rooms-row").length).toBe(1);
    /* Bug 1: it must not jump to the first active room. */
    expect(window.location.hash).not.toBe("#/chats/dana");
    expect(window.location.hash).toBe("#/chats/zoe");
  });

  it("cancels the running turn before clearing a working room", async () => {
    const order: string[] = [];
    vi.mocked(cancelTurn).mockImplementation(async () => {
      order.push("cancel");
      return { turn: "t1" };
    });
    vi.mocked(clearRoom).mockImplementation(async () => {
      order.push("clear");
      return { cleared_at: 6000, previous: 0 };
    });
    installRows([
      room({
        name: "dana",
        presence: { state: "working", label: "Running bash", since: 0, session_id: "s_work" },
      }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("dana")).toBeTruthy();

    const row = screen.getByText("dana").closest(".rooms-row") as HTMLElement;
    fireEvent.click(row.querySelector(".rooms-row-more") as HTMLElement);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Clear chat/ }));
    expect(await screen.findByText(/is working/)).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: "Clear chat" }));

    await waitFor(() => {
      expect(vi.mocked(clearRoom)).toHaveBeenCalledWith("dana");
    });
    expect(vi.mocked(cancelTurn)).toHaveBeenCalledWith("s_work");
    expect(order).toEqual(["cancel", "clear"]);
  });

  it("clears a working room in a project without cancelling its turn", async () => {
    installRows([
      room({
        name: "dana",
        presence: {
          state: "working",
          label: "Running bash",
          since: 0,
          session_id: "s_work",
          project: "postmen",
        },
      }),
    ]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("dana")).toBeTruthy();

    const row = screen.getByText("dana").closest(".rooms-row") as HTMLElement;
    fireEvent.click(row.querySelector(".rooms-row-more") as HTMLElement);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Clear chat/ }));
    expect(screen.queryByText(/is working/)).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "Clear chat" }));

    await waitFor(() => {
      expect(vi.mocked(clearRoom)).toHaveBeenCalledWith("dana");
    });
    expect(vi.mocked(cancelTurn)).not.toHaveBeenCalled();
  });

  it("clears an idle room without cancelling a turn", async () => {
    installRows([room({ name: "cody" })]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("cody")).toBeTruthy();

    const row = screen.getByText("cody").closest(".rooms-row") as HTMLElement;
    fireEvent.click(row.querySelector(".rooms-row-more") as HTMLElement);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Clear chat/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Clear chat" }));

    await waitFor(() => {
      expect(vi.mocked(clearRoom)).toHaveBeenCalledWith("cody");
    });
    expect(vi.mocked(cancelTurn)).not.toHaveBeenCalled();
  });

  it("shows Chat cleared for a cleared room with no newer message", async () => {
    installRows([room({ name: "dana", last_message: null, cleared_at: 5000 })]);

    render(<ChatsPage roomName={NO_ROOM} />);

    expect(await screen.findByText("Chat cleared")).toBeTruthy();
  });
});

describe("Chats list History and load error (UX 4-0, 2B)", () => {
  beforeEach(() => {
    resetRoomsStore();
    vi.mocked(listRooms).mockReset();
  });

  it("renders a History row pinned at the end of the list and links to sessions", async () => {
    installRows([room()]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("dana")).toBeTruthy();

    const history = screen.getByRole("link", { name: /Older and archived conversations/ });
    expect(history.getAttribute("href")).toBe("#/sessions");
    expect(history.textContent).toContain("History");
    expect(history.textContent).toContain("Older and archived conversations");
    expect(history.querySelectorAll("svg.i").length).toBe(2);
    const body = container.querySelector(".rooms-list-body");
    expect(body?.lastElementChild?.querySelector(".rooms-history")).toBe(history);
  });

  it("shows the load error card only after loading fails, and Try again retries", async () => {
    vi.mocked(openRoomsStream).mockImplementation(() => ({ close: () => {} }));
    vi.mocked(listRooms).mockRejectedValueOnce(new Error("offline"));

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(screen.queryByRole("alert")).toBeNull();

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("Couldn't load chats")).toBeTruthy();
    expect(
      screen.getByText("The list didn't load. Try again, or reload the page.")
    ).toBeTruthy();
    expect(screen.queryByText("dana")).toBeNull();

    vi.mocked(listRooms).mockResolvedValueOnce([room({ name: "dana" })]);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("dana")).toBeTruthy();
    expect(screen.queryByText("Couldn't load chats")).toBeNull();
    expect(vi.mocked(listRooms)).toHaveBeenCalledTimes(2);
  });

  it("uses the exported Needs you rule for the filter count and the rows", async () => {
    const rows = [
      room({
        name: "dana",
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since: 0,
          session_id: "s1",
        },
      }),
      room({
        name: "opi",
        presence: {
          state: "problem",
          label: "provider returned 429",
          since: 0,
          session_id: "s2",
        },
      }),
      room({
        name: "cody",
        presence: {
          state: "working",
          label: "Running bash",
          since: 0,
          session_id: "s3",
        },
      }),
      room({
        name: "ada",
        presence: {
          state: "online",
          label: "Active 1 min ago",
          since: 0,
          session_id: "s4",
        },
      }),
    ];
    installRows(rows);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByRole("tab", { name: "Needs you 2" })).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Needs you 2" }));
    const shown = Array.from(container.querySelectorAll(".rooms-rows .rooms-row-name")).map(
      (node) => node.textContent
    );
    expect(shown).toEqual(rows.filter(roomNeedsYou).map((row) => row.name));
    expect(shown).toEqual(["dana", "opi"]);
  });
});

describe("Room project chip (REQ-PJ-036)", () => {
  function project(id: string, name: string, device?: string): Project {
    return {
      id,
      name,
      icon: "folder",
      color: "blue",
      folder: "/Users/me/Projects/" + id,
      linked: false,
      lead: "lana",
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
        agents_root: undefined,
      } as unknown as Project["folder_info"],
      attach_root: "/Users/me/.lana/projects/" + id,
      stats: { chats: 1, needs_you: 0, working: 0, last_active: 5 },
      device,
    } as Project;
  }

  it("shows the local project chip with the local project's name", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("postmen", "Postmen")]);
    installRows([room({ name: "dana", title: "Finance", presence: presence({ project: "postmen" }) })]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Postmen")).toBeTruthy();
    const chip = container.querySelector(".rooms-row-title .project-chip");
    expect(chip?.textContent).toBe("Postmen");
    expect(container.querySelector(".rooms-row-title-text")?.textContent).toBe("Finance");
    expect(screen.queryByText(/in Postmen/)).toBeNull();
    expect(vi.mocked(listProjects)).toHaveBeenCalledWith();
  });

  it("loads the remote project name from its own laptop, not the local one", async () => {
    vi.mocked(listProjects).mockImplementation(async (_opts, device) =>
      device === "d_remote"
        ? [project("shared", "Remote Project", "d_remote")]
        : [project("shared", "Local Project")]
    );
    installRows([
      room({
        name: "dana",
        title: "Finance",
        device: "d_remote",
        deviceName: "NixOS laptop",
        presence: presence({ project: "shared" }),
      }),
      room({ name: "cody", title: "Coding", presence: presence({ project: "shared" }) }),
    ]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Remote Project")).toBeTruthy();
    const rows = Array.from(container.querySelectorAll(".rooms-rows .rooms-row"));
    const remote = rows.find((row) => row.textContent?.includes("dana")) as HTMLElement;
    const local = rows.find((row) => row.textContent?.includes("cody")) as HTMLElement;
    expect(remote.querySelector(".rooms-row-title .project-chip")?.textContent).toBe(
      "Remote Project"
    );
    expect(local.querySelector(".rooms-row-title .project-chip")?.textContent).toBe(
      "Local Project"
    );
    expect(vi.mocked(listProjects)).toHaveBeenCalledWith(undefined, "d_remote");
  });

  it("shows no badge and never the raw id when the project lookup fails", async () => {
    vi.mocked(listProjects).mockRejectedValue(new Error("offline"));
    installRows([room({ name: "dana", title: "Finance", presence: presence({ project: "secret-proj-id" }) })]);

    const { container } = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Finance")).toBeTruthy();
    expect(container.querySelector(".project-chip")).toBeNull();
    expect(container.textContent).not.toContain("secret-proj-id");
  });

  it("does not retry a failed lookup in a loop", async () => {
    vi.mocked(listProjects).mockRejectedValue(new Error("offline"));
    installRows([room({ name: "dana", title: "Finance", presence: presence({ project: "postmen" }) })]);

    render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Finance")).toBeTruthy();
    await act(async () => {
      await Promise.resolve();
    });
    expect(vi.mocked(listProjects)).toHaveBeenCalledTimes(1);
  });

  it("refetches a device once for a project the cache lacks and stops after that", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("alpha", "Alpha")]);
    installRows([room({ name: "dana", title: "Finance", presence: presence({ project: "alpha" }) })]);
    const first = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Alpha")).toBeTruthy();
    first.unmount();
    expect(vi.mocked(listProjects)).toHaveBeenCalledTimes(1);

    installRows([room({ name: "dana", title: "Ops", presence: presence({ project: "ghost" }) })]);
    const second = render(<ChatsPage roomName={NO_ROOM} />);
    expect(await screen.findByText("Ops")).toBeTruthy();
    await act(async () => {
      await Promise.resolve();
    });
    expect(vi.mocked(listProjects)).toHaveBeenCalledTimes(2);

    second.rerender(<ChatsPage roomName={NO_ROOM} />);
    await act(async () => {
      await Promise.resolve();
    });
    expect(vi.mocked(listProjects)).toHaveBeenCalledTimes(2);
    expect(second.container.querySelector(".project-chip")).toBeNull();
  });

  it("shows the badge in the floating agent's list", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("postmen", "Postmen")]);
    const rows = [room({ name: "dana", title: "Finance", presence: presence({ project: "postmen" }) })];

    const { container } = render(
      <ChatList rows={rows} colors={{ dana: "success" }} current="" onClose={() => {}} />
    );
    expect(await screen.findByText("Postmen")).toBeTruthy();
    expect(container.querySelector(".fa-list .project-chip")?.textContent).toBe("Postmen");
  });

  it("shows the badge as a project chat link in the floating agent's room head", async () => {
    vi.mocked(listProjects).mockResolvedValue([project("postmen", "Postmen")]);
    const row = room({
      name: "dana",
      title: "Finance",
      presence: presence({ project: "postmen", session_id: "s_proj" }),
    });

    const { container } = render(
      <ChatRoom row={row} rows={[row]} colors={{ dana: "success" }} onClose={() => {}} />
    );
    expect(await screen.findByText("Postmen")).toBeTruthy();
    const chip = container.querySelector<HTMLAnchorElement>(".fa-sub a.project-chip");
    expect(chip?.textContent).toBe("Postmen");
    expect(chip?.getAttribute("href")).toBe("#/projects/postmen/chats/dana?session=s_proj");
    expect(container.querySelector(".fa-name")?.textContent).not.toContain("Postmen");
  });

  it("links the asking strip to the waiting agent's project chat", () => {
    const row = room({ name: "dana" });
    const asking = room({
      name: "cody",
      presence: presence({
        state: "waiting",
        label: "Needs you",
        project: "postmen",
        session_id: "s_wait",
      }),
    });
    const { container } = render(
      <ChatRoom
        row={row}
        rows={[row, asking]}
        colors={{ dana: "success", cody: "success" }}
        onClose={() => {}}
      />
    );
    const link = container.querySelector<HTMLAnchorElement>("a.fa-strip");
    expect(link?.getAttribute("href")).toBe(
      "#/projects/postmen/chats/cody?session=s_wait"
    );
  });

  it("forwards the project chip through the phone row", () => {
    const row = room({ name: "dana", title: "Finance", presence: presence({ project: "postmen" }) });
    const { container } = render(
      <PhoneChatRow
        row={row}
        colors={{ dana: "success" }}
        href="#/chats/dana"
        projectName="Postmen"
      />
    );
    expect(container.querySelector(".rooms-row-title .project-chip")?.textContent).toBe(
      "Postmen"
    );
  });
});
