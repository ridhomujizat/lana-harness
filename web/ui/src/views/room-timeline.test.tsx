import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

/* The room timeline orders segments by last activity (API-ROOM-002 returns them
   ascending by updated_at). These cases cover the ordering, the send target and
   the last_message reload of BUG 2. The API client is mocked like the other
   view tests. */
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
vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn() };
});
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});
vi.mock("../api/secret-requests", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/secret-requests")>();
  return { ...actual, saveSecretRequest: vi.fn(), cancelSecretRequest: vi.fn() };
});
vi.mock("../api/attachments", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/attachments")>();
  return { ...actual, uploadAttachments: vi.fn() };
});

import { openStream } from "../api/client";
import type { StreamHandlers } from "../api/client";
import { cancelSecretRequest } from "../api/secret-requests";
import { openRoomsStream, roomSegments, sendToRoom } from "../api/rooms";
import type { RoomRow, RoomsStreamHandlers, Segment } from "../api/rooms";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { ChatsPage } from "./chats";
import { collapseSummaries, RoomView } from "./room-timeline";

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Active 2 min ago",
      since: 0,
      session_id: "",
    },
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
    created_at: 1000,
    updated_at: 1000,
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

function userText(seq: number, turnId: string, text: string): SessionEvent {
  return ev(seq, "user/message", turnId, {
    content: [{ type: "text", text }],
  });
}

function installRows(rows: RoomRow[]): void {
  vi.mocked(openRoomsStream).mockImplementation((handlers) => {
    handlers.onRooms(rows);
    handlers.onState?.(true);
    return { close: () => {} };
  });
}

beforeEach(() => {
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_web",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
  vi.mocked(openStream).mockImplementation(() => ({ close: () => {} }));
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Segment order (BUG 2)", () => {
  it("keeps the segments ascending by updated_at, not created_at", async () => {
    /* The page arrives in the wrong order on purpose: the telegram segment was
       created later but updated earlier, so it must render first. */
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({
          session_id: "s_cli",
          channel: "cli",
          created_at: 1000,
          updated_at: 5000,
        }),
        segment({
          session_id: "s_tg",
          channel: "telegram",
          created_at: 5000,
          updated_at: 1000,
        }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_tg") {
        return { events: [userText(1, "t1", "alpha")], last_seq: 1 };
      }
      if (id === "s_cli") {
        return { events: [userText(2, "t2", "beta")], last_seq: 2 };
      }
      return { events: [], last_seq: 0 };
    });
    installRows([room({ name: "dana" })]);

    const { container } = render(<ChatsPage roomName="dana" />);

    await screen.findByText("alpha");
    const text = container.querySelector(".room-timeline")?.textContent || "";
    expect(text.indexOf("alpha")).toBeGreaterThan(-1);
    expect(text.indexOf("alpha")).toBeLessThan(text.indexOf("beta"));

    const dividers = Array.from(
      container.querySelectorAll(".room-divider-text")
    ).map((node) => node.textContent || "");
    expect(dividers[0]).toContain("Telegram");
    expect(dividers[1]).toContain("CLI");
  });
});

describe("Send target (BUG 2)", () => {
  it("moves an older-created session to the end and streams it after send", async () => {
    const streamIds: string[] = [];
    vi.mocked(openStream).mockImplementation((id) => {
      streamIds.push(String(id));
      return { close: () => {} };
    });
    /* The most recent web session is the older-created s_old; the telegram
       segment is newer-created and currently has the latest activity. */
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({
          session_id: "s_old",
          channel: "web",
          created_at: 1000,
          updated_at: 2000,
        }),
        segment({
          session_id: "s_new",
          channel: "telegram",
          created_at: 5000,
          updated_at: 3000,
        }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_old") {
        return { events: [userText(1, "t1", "from old")], last_seq: 1 };
      }
      if (id === "s_new") {
        return { events: [userText(2, "t2", "from new")], last_seq: 2 };
      }
      return { events: [], last_seq: 0 };
    });
    vi.mocked(sendToRoom).mockResolvedValue({
      session_id: "s_old",
      created: false,
      turn: "started",
      turn_id: "t9",
    });
    installRows([room({ name: "dana" })]);

    const { container } = render(<ChatsPage roomName="dana" />);
    await screen.findByText("from old");

    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalled();
    });
    /* The stream subscription follows the session that just got the message. */
    await waitFor(() => {
      expect(streamIds[streamIds.length - 1]).toBe("s_old");
    });

    const text = container.querySelector(".room-timeline")?.textContent || "";
    expect(text.indexOf("from old")).toBeGreaterThan(text.indexOf("from new"));
  });
});

describe("Last message change (BUG 2)", () => {
  it("moves a loaded non-last session to the end and reloads its events", async () => {
    const stream = { handlers: null as RoomsStreamHandlers | null };
    vi.mocked(openRoomsStream).mockImplementation((handlers) => {
      stream.handlers = handlers;
      handlers.onRooms([room({ name: "dana", last_message: null })]);
      handlers.onState?.(true);
      return { close: () => {} };
    });
    let page = 0;
    vi.mocked(roomSegments).mockImplementation(async () => {
      page += 1;
      if (page === 1) {
        return {
          segments: [
            segment({
              session_id: "s_a",
              channel: "web",
              created_at: 1000,
              updated_at: 1000,
            }),
            segment({
              session_id: "s_b",
              channel: "telegram",
              created_at: 5000,
              updated_at: 5000,
            }),
          ],
          has_more: false,
        };
      }
      /* After the new activity, s_a is the most recently updated. */
      return {
        segments: [
          segment({
            session_id: "s_b",
            channel: "telegram",
            created_at: 5000,
            updated_at: 5000,
          }),
          segment({
            session_id: "s_a",
            channel: "web",
            created_at: 1000,
            updated_at: 9000,
          }),
        ],
        has_more: false,
      };
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_a") {
        return { events: [userText(1, "t1", "alpha")], last_seq: 1 };
      }
      if (id === "s_b") {
        return { events: [userText(2, "t2", "beta")], last_seq: 2 };
      }
      return { events: [], last_seq: 0 };
    });
    const streamIds: string[] = [];
    vi.mocked(openStream).mockImplementation((id) => {
      streamIds.push(String(id));
      return { close: () => {} };
    });

    const { container } = render(<ChatsPage roomName="dana" />);
    await screen.findByText("alpha");
    const before = container.querySelector(".room-timeline")?.textContent || "";
    expect(before.indexOf("alpha")).toBeLessThan(before.indexOf("beta"));

    act(() => {
      stream.handlers?.onRooms([
        room({
          name: "dana",
          last_message: {
            role: "user",
            agent: "dana",
            preview: "alpha again",
            at: Date.now(),
            session_id: "s_a",
            channel: "web",
          },
        }),
      ]);
    });

    await waitFor(() => {
      const text = container.querySelector(".room-timeline")?.textContent || "";
      expect(text.indexOf("alpha")).toBeGreaterThan(text.indexOf("beta"));
    });

    /* The new last session was reloaded and the stream follows it. */
    const reloads = vi
      .mocked(listEvents)
      .mock.calls.filter((call) => call[0] === "s_a").length;
    expect(reloads).toBeGreaterThan(1);
    await waitFor(() => {
      expect(streamIds[streamIds.length - 1]).toBe("s_a");
    });
  });
});

/* API reply: replying to a workflow message threads reply_to on the room send
   and clears the chip after a successful send. */
describe("Reply to a workflow message (API reply)", () => {
  it("sends reply_to and clears the chip", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [
        ev(1, "assistant/message", "t1", {
          content: [{ type: "text", text: "Your brief is ready." }],
          source: "workflow",
          source_name: "Daily brief",
        }),
        ev(2, "turn/end", "t1", { reason: "end_turn" }),
      ],
      last_seq: 2,
    });
    installRows([room({ name: "dana" })]);

    render(<ChatsPage roomName="dana" />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Reply to Daily brief" })
    );
    expect(await screen.findByText("Replying to workflow Daily brief")).toBeTruthy();

    const input = (await screen.findByLabelText(
      "Message dana"
    )) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "thanks" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({ text: "thanks", reply_to: 1 })
      );
    });
    await waitFor(() => {
      expect(screen.queryByText("Replying to workflow Daily brief")).toBeNull();
    });
  });
});

describe("Drop files (REQ-CHF-009)", () => {
  function dropOn(target: Element, files: File[]) {
    const dataTransfer = { types: ["Files"], files };
    fireEvent.dragEnter(target, { dataTransfer });
    fireEvent.drop(target, { dataTransfer });
  }

  it("adds dropped files to the composer", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "halo")],
      last_seq: 1,
    });
    installRows([room({ name: "dana" })]);
    const { container } = render(<ChatsPage roomName="dana" />);
    await screen.findByText("halo");
    const view = container.querySelector(".room-view") as Element;
    dropOn(view, [new File(["# hi"], "notes.md", { type: "text/markdown" })]);
    expect(await screen.findByText("notes.md")).toBeTruthy();
    expect(screen.getByText("Markdown · 4 B")).toBeTruthy();
  });

  it("asks for a first message in a room with no web session", async () => {
    installRows([room({ name: "dana" })]);
    const { container } = render(<ChatsPage roomName="dana" />);
    await screen.findByLabelText("Message dana");
    const view = container.querySelector(".room-view") as Element;
    dropOn(view, [new File(["x"], "a.txt", { type: "text/plain" })]);
    expect(await screen.findByText("Send a message first to attach files.")).toBeTruthy();
    expect(screen.queryByText("a.txt")).toBeNull();
  });
});

describe("Secret request card (spec 53)", () => {
  it("shows the card from the session log and from the stream, and cancels", async () => {
    let handlers: StreamHandlers | null = null;
    vi.mocked(openStream).mockImplementation((_id, options) => {
      handlers = options || null;
      return { close: () => {} };
    });
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", channel: "web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [
        userText(1, "t1", "connect my calendar"),
        ev(2, "secret/requested", "t1", {
          request_id: "sr1",
          call_id: "c1",
          name: "CAL_API_KEY",
          description: "Needed to read your calendar.",
          replaces: false,
          expires_at: Date.now() + 60_000,
        }),
      ],
      last_seq: 2,
    });
    vi.mocked(cancelSecretRequest).mockResolvedValue({ outcome: "cancelled", name: "CAL_API_KEY" });
    installRows([room({ name: "dana" })]);

    render(<ChatsPage roomName="dana" />);

    expect(await screen.findByText("Needed to read your calendar.")).toBeTruthy();
    expect((screen.getByLabelText("Value") as HTMLInputElement).type).toBe("password");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(cancelSecretRequest).toHaveBeenCalledWith("sr1"));
    expect((await screen.findByRole("status")).textContent).toContain("Cancelled");

    await waitFor(() => expect(handlers).not.toBeNull());
    act(() => {
      handlers!.onSecretRequest!({
        request_id: "sr2",
        name: "OTHER_KEY",
        description: "A second key.",
        replaces: true,
        expires_at: Date.now() + 60_000,
      });
    });
    expect(await screen.findByText("A second key.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Replace value" })).toBeTruthy();
  });
});

/* Perf: opening a chat used to download the newest session's log three times
   (the mount effect, the last-message effect on mount, and the stream replay).
   These cases pin the single load and the stream resume point. */
describe("Room open loads the log once (perf)", () => {
  it("loads the newest session's events once on mount, not twice", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_web") {
        return { events: [userText(1, "t1", "hello")], last_seq: 1 };
      }
      return { events: [], last_seq: 0 };
    });

    render(
      <RoomView
        room={room({
          name: "dana",
          last_message: {
            role: "user",
            agent: "dana",
            preview: "hello",
            at: 1000,
            session_id: "s_web",
            channel: "web",
          },
        })}
      />
    );

    await screen.findByText("hello");
    const loads = vi
      .mocked(listEvents)
      .mock.calls.filter((call) => call[0] === "s_web").length;
    expect(loads).toBe(1);
  });

  it("opens the live stream from the loaded last seq", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello"), userText(2, "t1", "again")],
      last_seq: 4,
    });
    const fromSeqs: number[] = [];
    vi.mocked(openStream).mockImplementation((_id, options) => {
      fromSeqs.push(Number(options?.fromSeq) || 0);
      return { close: () => {} };
    });

    render(<RoomView room={room({ name: "dana" })} />);
    await screen.findByText("hello");

    await waitFor(() => expect(fromSeqs.length).toBeGreaterThan(0));
    expect(fromSeqs[fromSeqs.length - 1]).toBe(4);
  });
});

/* Perf: the rows loaded with the chat mount without the entrance animation;
   only a row that arrives later (a streamed message) animates in. */
describe("Entrance animation (perf)", () => {
  it("does not animate the initially loaded rows but animates a streamed one", async () => {
    let handlers: StreamHandlers | null = null;
    vi.mocked(openStream).mockImplementation((_id, options) => {
      handlers = options || null;
      return { close: () => {} };
    });
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello"), userText(2, "t1", "world")],
      last_seq: 2,
    });

    const { container } = render(<RoomView room={room({ name: "dana" })} />);
    await screen.findByText("hello");
    await screen.findByText("world");

    expect(
      container.querySelectorAll(".room-timeline .msg-enter")
    ).toHaveLength(0);

    await waitFor(() => expect(handlers).not.toBeNull());
    act(() => {
      handlers!.onEvent!(userText(3, "t1", "streamed"));
    });

    const streamed = await screen.findByText("streamed");
    expect(streamed.closest(".msg-enter")).not.toBeNull();
    expect(screen.getByText("hello").closest(".msg-enter")).toBeNull();
    expect(screen.getByText("world").closest(".msg-enter")).toBeNull();
  });
});

/* Payload diet: the chat asks for the trimmed payloads (view=chat) on its
   event loads and its live stream. */
describe("Chat payload diet (view=chat)", () => {
  it("loads events and opens the stream with view chat", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });
    const views: Array<unknown> = [];
    vi.mocked(openStream).mockImplementation((_id, options) => {
      views.push(options?.view);
      return { close: () => {} };
    });

    render(<RoomView room={room({ name: "dana" })} />);
    await screen.findByText("hello");

    await waitFor(() => expect(views.length).toBeGreaterThan(0));
    expect(views[views.length - 1]).toBe("chat");
    const call = vi.mocked(listEvents).mock.calls[0];
    expect(call?.[0]).toBe("s_web");
    expect(call?.[2]).toEqual({ view: "chat" });
  });
});

/* Phone tidy (owner, 2026-12-18): compactions with no message in between
   leave back-to-back summary pills; collapseSummaries keeps only the newest
   one of each run and keeps runs split by a user or turn node. */
describe("Consecutive summary pills (phone tidy)", () => {
  it("collapses three summaries in a row into the newest one", () => {
    const result = collapseSummaries([
      { key: "sum-1", at: 1, kind: "summary", sessionId: "s_1" },
      { key: "sum-2", at: 2, kind: "summary", sessionId: "s_2" },
      { key: "sum-3", at: 3, kind: "summary", sessionId: "s_3" },
    ]);
    expect(result).toHaveLength(1);
    expect(result[0]).toMatchObject({
      key: "sum-3",
      kind: "summary",
      sessionId: "s_3",
    });
  });

  it("keeps summaries separated by a user or turn node", () => {
    const result = collapseSummaries([
      { key: "sum-1", at: 1, kind: "summary", sessionId: "s_1" },
      { key: "sum-2", at: 2, kind: "summary", sessionId: "s_2" },
      {
        key: "user-1",
        at: 3,
        kind: "user",
        sessionId: "s_2",
        item: { kind: "user", key: "user-1", text: "hello" },
      },
      { key: "sum-3", at: 4, kind: "summary", sessionId: "s_3" },
      { key: "sum-4", at: 5, kind: "summary", sessionId: "s_4" },
    ]);
    expect(result.map((node) => node.key)).toEqual([
      "sum-2",
      "user-1",
      "sum-4",
    ]);
    expect(result[result.length - 1]).toMatchObject({
      key: "sum-4",
      kind: "summary",
      sessionId: "s_4",
    });
  });
});
