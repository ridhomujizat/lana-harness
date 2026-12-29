import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

/* Spec 94 wave 2: group room states, roster/header chips, handoff dividers,
   retry, the composer To chip and mention popover, invite and send-to-agent. */
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn().mockResolvedValue({ read_at: 0 }),
  };
});
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjects: vi.fn(),
    listProjectChats: vi.fn(),
    listProjectAttachments: vi.fn(),
  };
});
vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return { ...actual, openStream: vi.fn() };
});
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn(), getSessionUsage: vi.fn().mockResolvedValue(null) };
});
vi.mock("../api/secret-requests", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/secret-requests")>();
  return { ...actual, saveSecretRequest: vi.fn(), cancelSecretRequest: vi.fn() };
});
vi.mock("../api/attachments", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/attachments")>();
  return { ...actual, uploadAttachments: vi.fn() };
});
vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, cancelTurn: vi.fn(), compactSession: vi.fn() };
});
vi.mock("./project-invite", async (importOriginal) => ({
  ...await importOriginal<typeof import("./project-invite")>(),
  InviteDialog: (props: {
    open: boolean;
    invitee: string;
    inProject: boolean;
    fromAgent: string;
    onClose: () => void;
    onInvited: (room: string) => void;
  }) =>
    props.open ? (
      <div
        data-testid="invite-dialog"
        data-invitee={props.invitee}
        data-inproject={String(props.inProject)}
      >
        <button type="button" onClick={props.onClose}>
          Cancel invite
        </button>
        <button
          type="button"
          onClick={() => props.onInvited(props.fromAgent + "-" + props.invitee)}
        >
          Invite
        </button>
      </div>
    ) : null,
}));
vi.mock("./project-send", () => ({
  SendToAgentDialog: (props: {
    open: boolean;
    file: { path: string; name: string };
    fromAgent: string;
    onClose: () => void;
  }) =>
    props.open ? (
      <div
        data-testid="send-dialog"
        data-file={props.file.path}
        data-from={props.fromAgent}
      >
        <button type="button" onClick={props.onClose}>
          Close send
        </button>
      </div>
    ) : null,
}));

import { ApiError, openStream } from "../api/client";
import { uploadAttachments } from "../api/attachments";
import type { StreamHandlers } from "../api/client";
import { listProjectAttachments, listProjectChats, listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import {
  listRooms,
  markRoomRead,
  openRoomsStream,
  roomSegments,
  sendToRoom,
} from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { getSessionUsage, listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { cancelTurn, compactSession } from "../api/turns";
import { RoomView } from "./room-timeline";

const AGENT_ROWS: RoomRow[] = [
  agentRow("lana"),
  agentRow("karin"),
  agentRow("dana"),
  agentRow("milo"),
];

function agentRow(name: string): RoomRow {
  return {
    name,
    kind: "agent",
    title: "",
    color: "brand",
    members: [],
    lead: "",
    presence: { state: "online", label: "Online", since: 0, session_id: "" },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
  };
}

function teamRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "caretakers",
    kind: "team",
    mode: "group",
    title: "",
    color: "brand",
    members: ["karin", "dana"],
    lead: "lana",
    presence: { state: "online", label: "Online", since: 0, session_id: "" },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function agentRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return { ...agentRow("lana"), ...overrides };
}

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "rocket",
    color: "blue",
    folder: "/Users/me/Projects/postmen",
    linked: false,
    lead: "lana",
    members: ["karin", "dana", "zoe"],
    groups: ["caretakers"],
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
  payload: Record<string, unknown> = {},
  extra: Partial<SessionEvent> = {}
): SessionEvent {
  return {
    seq,
    kind,
    turn_id: turnId,
    created_at: seq * 1000,
    payload,
    ...extra,
  };
}

function userText(seq: number, turnId: string, text: string): SessionEvent {
  return ev(seq, "user/message", turnId, {
    content: [{ type: "text", text }],
  });
}

function agentReply(
  seq: number,
  turnId: string,
  agent: string,
  text: string,
  extra: Record<string, unknown> = {}
): SessionEvent {
  return ev(seq, "assistant/message", turnId, {
    source: "agent",
    source_name: agent,
    content: [{ type: "text", text }],
    ...extra,
  });
}

function installEvents(events: SessionEvent[]): void {
  vi.mocked(roomSegments).mockResolvedValue({
    segments: [segment()],
    has_more: false,
  });
  vi.mocked(listEvents).mockResolvedValue({ events, last_seq: events.length });
}

function captureStream(): { current: StreamHandlers | null } {
  const ref: { current: StreamHandlers | null } = { current: null };
  vi.mocked(openStream).mockImplementation((_id, options) => {
    ref.current = options || null;
    return { close: () => {} };
  });
  return ref;
}

beforeEach(() => {
  window.location.hash = "";
  vi.mocked(listRooms).mockResolvedValue(AGENT_ROWS);
  vi.mocked(openRoomsStream).mockImplementation((handlers) => {
    handlers.onRooms(AGENT_ROWS);
    handlers.onState?.(true);
    return { close: () => {} };
  });
  vi.mocked(roomSegments).mockResolvedValue({
    segments: [],
    has_more: false,
  });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_web",
    created: false,
    turn: "started",
    turn_id: "t1",
  });
  vi.mocked(cancelTurn).mockResolvedValue({ turn: "cancelled" });
  vi.mocked(openStream).mockImplementation(() => ({ close: () => {} }));
  vi.mocked(listProjects).mockResolvedValue([project()]);
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(listProjectAttachments).mockResolvedValue([]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Group room roster and header (Spec 94 wave 2)", () => {
  it("derives working/waiting from live speaker and queue frames", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Fix the bug"),
    ]);
    const stream = captureStream();

    render(<RoomView room={teamRoom()} project="postmen" />);
    await screen.findByText("Fix the bug");
    await waitFor(() => expect(stream.current).not.toBeNull());

    act(() => {
      stream.current?.onStatus?.({ turn_running: true });
      stream.current?.onFrame?.({ kind: "speaker", name: "karin" });
      stream.current?.onFrame?.({ kind: "queue", queue: ["dana"] });
    });

    expect(await screen.findByText("Working · karin")).toBeTruthy();
    const roster = document.querySelector(".gc-roster");
    expect(roster).not.toBeNull();
    const karin = roster?.querySelector('[data-member="karin"]');
    const dana = roster?.querySelector('[data-member="dana"]');
    const lana = roster?.querySelector('[data-member="lana"]');
    expect(karin?.getAttribute("data-state")).toBe("working");
    expect(dana?.getAttribute("data-state")).toBe("waiting");
    expect(lana).toBeNull();
    expect(karin?.textContent).toContain("Working");
    expect(dana?.textContent).toContain("Waiting");
    expect(karin?.querySelector(".agent-face.size-18")).not.toBeNull();

    const running = document.querySelector(
      '.gc-running-part[data-agent="karin"]'
    );
    expect(running).not.toBeNull();

    act(() => {
      stream.current?.onFrame?.({ kind: "queue", queue: [] });
      stream.current?.onFrame?.({ kind: "speaker_end", name: "karin" });
    });
    await waitFor(() => {
      expect(
        document
          .querySelector('.gc-roster [data-member="dana"]')
          ?.getAttribute("data-state")
      ).toBeUndefined();
    });

    act(() => {
      stream.current?.onFrame?.({ kind: "speaker", name: "karin" });
    });
    const stop = await screen.findByRole("button", { name: "Stop" });
    fireEvent.click(stop);
    await waitFor(() => expect(vi.mocked(cancelTurn)).toHaveBeenCalledWith("s_web"));
  });

  it("puts Members first in the chat actions menu on a group room", async () => {
    render(<RoomView room={teamRoom()} project="postmen" />);
    await screen.findByRole("button", { name: "Project · Postmen" });
    expect(screen.queryByRole("button", { name: "Members" })).toBeNull();
    expect(
      document.querySelectorAll(
        ".room-head-actions button"
      )
    ).toHaveLength(2);

    fireEvent.click(screen.getByRole("button", { name: "Chat actions" }));
    const items = await screen.findAllByRole("menuitem");
    expect((items[0] as HTMLElement).textContent).toContain("Members");
  });

  it("shows N failed and Done in the header chip", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Fix the bug"),
      agentReply(3, "t1", "dana", "($dana could not answer: boom)", {
        failed: true,
      }),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);

    const { unmount } = render(<RoomView room={teamRoom()} project="" />);
    await screen.findByText(/could not answer/);
    expect(document.querySelector(".gc-header-chip")?.textContent).toBe("1 failed");
    unmount();

    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Fix the bug"),
      agentReply(3, "t1", "dana", "All done."),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    render(<RoomView room={teamRoom()} project="" />);
    await screen.findByText("All done.");
    expect(document.querySelector(".gc-header-chip")?.textContent).toBe("Done");
  });
});

describe("Group timeline parts (Spec 94 wave 2)", () => {
  it("keeps the handoff and shows completion only once", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Fix the bug"),
      agentReply(3, "t1", "karin", "@dana take over the tests."),
      agentReply(4, "t1", "dana", "Tests are green."),
      ev(5, "turn/end", "t1", { reason: "end_turn" }),
    ]);

    render(<RoomView room={teamRoom()} project="" />);
    await screen.findByText("Tests are green.");

    const handoff = document.querySelector(".gc-handoff");
    expect(handoff).not.toBeNull();
    expect(handoff?.textContent).toContain("→ Handed off to dana");
    expect(handoff?.getAttribute("aria-label")).toBe("Handed off to dana");

    expect(document.querySelector(".gc-roster")).toBeNull();
    expect(screen.getAllByText("Done")).toHaveLength(1);
    expect(document.querySelector(".gc-part-state")).toBeNull();
  });

  it("shows the failed part box and Retry sends the retry text into the project", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Fix the bug"),
      agentReply(3, "t1", "dana", "($dana could not answer: boom)", {
        failed: true,
      }),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);

    render(<RoomView room={teamRoom()} project="postmen" />);
    await screen.findByText(/could not answer/);

    const box = document.querySelector(".gc-failed-box");
    expect(box).not.toBeNull();
    expect(
      screen.getByText("Only dana runs again. The others keep their work.")
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Retry dana" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("caretakers", {
        text: "@dana Retry your last step.",
        project: "postmen",
        session_id: "s_web",
      });
    });
  });

  it("shows the Send to agent action on file cards in a project room", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Send the report"),
      ev(3, "file/sent", "t1", {
        path: "attachments/report.md",
        name: "report.md",
        media_type: "text/markdown",
        size: 1200,
        caption: "Report",
      }),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);

    render(<RoomView room={agentRoom({ name: "lana" })} project="postmen" />);
    await screen.findByText("Send the report");

    const button = await screen.findByRole("button", {
      name: /Send to agent/,
    });
    fireEvent.click(button);

    const dialog = await screen.findByTestId("send-dialog");
    expect(dialog.getAttribute("data-file")).toBe("attachments/report.md");
    expect(dialog.getAttribute("data-from")).toBe("lana");
  });
});

describe("Group composer and mentions", () => {
  it("sends Discuss to the selected project topic even when a newer topic exists", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment(), segment({ session_id: "newer", updated_at: 2000 })],
      has_more: false,
    });
    render(<RoomView room={teamRoom()} project="postmen" focusSession="s_web" />);
    fireEvent.change(await screen.findByLabelText("Message the team"), { target: { value: "Check this" } });
    fireEvent.click(screen.getByRole("button", { name: "Commands" }));
    fireEvent.click(screen.getByRole("option", { name: /\/discuss/ }));
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => expect(sendToRoom).toHaveBeenCalledWith("caretakers", {
      text: "Check this", project: "postmen", session_id: "s_web", discuss: true,
    }));
  });

  it("leaves the timeline readable without send or retry controls", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "Check earlier notes"),
      agentReply(3, "t1", "dana", "($dana could not answer: boom)", { failed: true }),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    render(<RoomView room={teamRoom()} project="postmen" readOnlyReason="Archived project" />);
    expect(await screen.findByText(/could not answer/)).toBeTruthy();
    expect(screen.getByText("Archived project")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry dana" })).toBeNull();
    expect(screen.queryByLabelText("Message the team")).toBeNull();
  });

  it("keeps navigation in the header and only suggests current group members", async () => {
    render(<RoomView room={teamRoom()} project="postmen" />);
    await screen.findByRole("button", { name: "Project · Postmen" });
    expect(screen.getByText("Lead: lana · 3 agents")).toBeTruthy();
    expect(document.querySelector(".room-composer .gc-chat-chip")).toBeNull();
    expect(document.querySelector(".room-composer .pj-chip")).toBeNull();
    expect(screen.queryByRole("button", { name: "@karin" })).toBeNull();
    const input = screen.getByLabelText("Message the team") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "/mention" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(await screen.findByRole("option", { name: "@karin" })).toBeTruthy();
    expect(document.activeElement).toBe(input);
    expect(input.getAttribute("aria-activedescendant")).toBe(screen.getByRole("option", { selected: true }).id);
    expect(screen.queryByRole("option", { name: "@zoe" })).toBeNull();
    fireEvent.keyDown(input, { key: "Escape" });
    expect(input.value).toBe("");
    fireEvent.click(screen.getByRole("button", { name: "Chat actions" }));
    expect(await screen.findByRole("menuitem", { name: /Switch chat/ })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: /another project/ })).toBeNull();
  });

  it("offers invitations in a direct project chat", async () => {
    render(<RoomView room={agentRoom()} project="postmen" />);
    await screen.findByRole("button", { name: "Project · Postmen" });
    const input = screen.getByLabelText("Message lana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "@" } });
    expect(await screen.findByText("IN THIS CHAT")).toBeTruthy();
    expect(screen.getByText("NOT IN THIS CHAT")).toBeTruthy();
    expect(screen.getByText("NOT IN THIS PROJECT")).toBeTruthy();
    const zoe = screen.getByRole("option", { name: "@zoe" });
    expect(zoe.textContent).toContain("Invite to this chat");
    expect(screen.getByRole("option", { name: "@milo" }).textContent).toContain("Add to Postmen & invite");
    fireEvent.click(zoe);
    expect(input.value).toBe("@zoe ");
  });

  it("keeps messages unread until the room is visible", async () => {
    vi.useFakeTimers();
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    try {
      const view = render(<RoomView room={teamRoom({ unread: 1 })} project="" />);
      await act(() => vi.advanceTimersByTimeAsync(1100));
      expect(markRoomRead).not.toHaveBeenCalled();
      hidden.mockReturnValue(false);
      fireEvent(document, new Event("visibilitychange"));
      await act(() => vi.advanceTimersByTimeAsync(1100));
      expect(markRoomRead).toHaveBeenCalledWith("caretakers");
      view.unmount();
    } finally {
      hidden.mockRestore();
      vi.useRealTimers();
    }
  });

  it("shows compact progress immediately, keeps drafts and refreshes the meter", async () => {
    installEvents([userText(1, "t1", "Earlier question")]);
    vi.mocked(getSessionUsage).mockResolvedValueOnce({
      context_tokens: 800, context_window: 1000, compact_at: 900,
      input_tokens: 800, output_tokens: 0, cached_input_tokens: 0,
    });
    let finish!: (result: { tokens_before: number; tokens_after: number }) => void;
    vi.mocked(compactSession).mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    render(<RoomView room={teamRoom()} project="" />);
    const meter = await screen.findByRole("button", { name: /Context window 80%/ });
    expect(meter.textContent).toBe("80%");
    fireEvent.click(meter);
    fireEvent.click(screen.getByRole("button", { name: "Compact context" }));
    expect(screen.queryByRole("dialog", { name: "Context window" })).toBeNull();
    expect(screen.getByText("Compacting context…")).toBeTruthy();
    const input = screen.getByLabelText("Message the team") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "Draft during compact" } });
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.click(screen.getByRole("button", { name: "Commands" }));
    fireEvent.click(screen.getByRole("option", { name: "Compact /compact" }));
    expect(compactSession).toHaveBeenCalledTimes(1);
    expect(compactSession).toHaveBeenCalledWith("s_web");
    expect(sendToRoom).not.toHaveBeenCalled();
    await act(async () => finish({ tokens_before: 800, tokens_after: 150 }));
    expect(screen.getByText(/800 → 150 tokens/)).toBeTruthy();
    expect(input.value).toBe("Draft during compact");
    expect(getSessionUsage).toHaveBeenCalledTimes(2);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(sendToRoom).toHaveBeenCalledTimes(1);
  });

  it("keeps compact locked only in the pending session across navigation", async () => {
    installEvents([userText(1, "t1", "Earlier question")]);
    const usage = {
      context_tokens: 800, context_window: 1000, compact_at: 900,
      input_tokens: 800, output_tokens: 0, cached_input_tokens: 0,
    };
    vi.mocked(getSessionUsage).mockResolvedValueOnce(usage).mockResolvedValueOnce(usage)
      .mockResolvedValueOnce(usage).mockResolvedValueOnce({ ...usage, context_tokens: 150 });
    let finish!: (result: { tokens_before: number; tokens_after: number }) => void;
    vi.mocked(compactSession).mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    const first = render(<RoomView room={teamRoom()} project="" />);
    fireEvent.click(await screen.findByRole("button", { name: /Context window 80%/ }));
    fireEvent.click(screen.getByRole("button", { name: "Compact context" }));
    first.unmount();

    vi.mocked(roomSegments).mockResolvedValueOnce({
      segments: [segment({ session_id: "s_other" })], has_more: false,
    });
    const other = render(<RoomView room={agentRoom()} project="" />);
    fireEvent.click(await screen.findByRole("button", { name: /Context window 80%/ }));
    expect(screen.queryByText("Compacting context…")).toBeNull();
    expect((screen.getByRole("button", { name: "Compact context" }) as HTMLButtonElement).disabled).toBe(false);
    other.unmount();

    render(<RoomView room={teamRoom()} project="" />);
    fireEvent.click(await screen.findByRole("button", { name: /Context window 80%/ }));
    expect(screen.getByText("Compacting context…")).toBeTruthy();
    const button = screen.getByRole("button", { name: /Compact/ }) as HTMLButtonElement;
    expect(button.disabled).toBe(true);
    fireEvent.click(button);
    fireEvent.click(screen.getByRole("button", { name: "Commands" }));
    fireEvent.click(screen.getByRole("option", { name: "Compact /compact" }));
    expect(compactSession).toHaveBeenCalledTimes(1);
    await act(async () => finish({ tokens_before: 800, tokens_after: 150 }));
    expect(screen.getByText(/800 → 150 tokens/)).toBeTruthy();
    const refreshed = await screen.findByRole("button", { name: /Context window 15%/ });
    if (!screen.queryByRole("dialog", { name: "Context window" })) fireEvent.click(refreshed);
    expect((screen.getByRole("button", { name: "Compact context" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("runs /compact in a direct room and recovers after an API failure", async () => {
    installEvents([userText(1, "t1", "Earlier question")]);
    vi.mocked(compactSession).mockRejectedValueOnce(new ApiError(409, "busy", "Could not compact"));
    render(<RoomView room={agentRoom()} project="" />);
    await screen.findByText("Earlier question");
    const input = screen.getByLabelText("Message lana");
    fireEvent.change(input, { target: { value: "/compact" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("Compacting context…")).toBeTruthy();
    expect(await screen.findByText("Could not compact")).toBeTruthy();
    expect(screen.queryByText("Compacting context…")).toBeNull();
    expect(sendToRoom).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss compact status" }));
    expect(screen.queryByText("Could not compact")).toBeNull();
  });

  it("uses a single group command menu and can cancel the next discussion", async () => {
    render(<RoomView room={teamRoom()} project="" />);
    const input = await screen.findByLabelText("Message the team") as HTMLTextAreaElement;
    expect(screen.queryByRole("button", { name: "Discuss" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Mention an agent" })).toBeNull();
    fireEvent.click(input.closest(".cx-shell")!);
    expect(document.activeElement).toBe(input);
    fireEvent.change(input, { target: { value: "/" } });
    expect(screen.getAllByRole("option")).toHaveLength(4);
    fireEvent.change(input, { target: { value: "/di" } });
    expect(input.getAttribute("aria-activedescendant")).toBe(screen.getByRole("option").id);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input.value).toBe("");
    expect(sendToRoom).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: "Keep this draft" } });
    fireEvent.click(screen.getByRole("button", { name: "Cancel discussion mode" }));
    expect(input.value).toBe("Keep this draft");
    expect(screen.queryByRole("button", { name: "Cancel discussion mode" })).toBeNull();
  });

  it("highlights real members without changing the message or sending /discuss as text", async () => {
    render(<RoomView room={teamRoom()} project="" />);
    const input = await screen.findByLabelText("Message the team");
    const message = "@karin, check with @dana. @stranger, name@lana.com";
    fireEvent.change(input, { target: { value: "/discuss " + message } });
    const tags = document.querySelectorAll(".gc-draft .gc-tag");
    expect(Array.from(tags, (tag) => tag.textContent)).toEqual(["/discuss", "@karin", "@dana"]);
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(sendToRoom).toHaveBeenCalledWith("caretakers", {
      text: message, discuss: true, project: "",
    }));
  });

  it("decorates group handles in history but leaves inline code and ordinary text intact", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "@karin please review @dana"),
      agentReply(3, "t1", "karin", "@dana take over. Keep `@lana` as code."),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    render(<RoomView room={teamRoom()} project="" />);
    await waitFor(() => expect(document.querySelector(".group-msg-text .gc-tag")?.textContent).toBe("@dana"));
    expect(document.querySelector(".chat-bubble-text")?.textContent).toBe("@karin please review @dana");
    expect(document.querySelectorAll(".chat-bubble-text .gc-tag")).toHaveLength(2);
    expect(document.querySelectorAll(".group-msg-text .gc-tag")).toHaveLength(1);
    expect(document.querySelector(".group-msg-text code")?.textContent).toBe("@lana");
  });

  it("picks a mention with Enter", async () => {
    render(<RoomView room={teamRoom()} project="" />);
    const input = (await screen.findByLabelText(
      "Message the team"
    )) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "@ka" } });
    expect(screen.getByRole("option", { name: "@karin" })).toBeTruthy();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input.value).toBe("@karin ");
  });
});

describe("Invite flow from a 1:1 project chat (Spec 94 wave 2)", () => {
  it("opens the invite dialog on a mention of another agent and blocks the send", async () => {
    installEvents([
      ev(1, "turn/start", "t1"),
      userText(2, "t1", "hello"),
      ev(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    render(<RoomView room={agentRoom({ name: "lana" })} project="postmen" />);
    await screen.findByText("hello");
    await screen.findByRole("button", { name: "Project · Postmen" });

    const input = screen.getByLabelText("Message lana") as HTMLTextAreaElement;
    const file = new File(["plan"], "plan.md", { type: "text/markdown" });
    vi.mocked(uploadAttachments).mockResolvedValue([
      { path: "attachments/plan.md", name: file.name, media_type: file.type, size: file.size },
    ]);
    fireEvent.change(document.querySelector<HTMLInputElement>('input[type="file"]')!, {
      target: { files: [file] },
    });
    fireEvent.change(input, {
      target: { value: "hello @dana please join us" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    const dialog = await screen.findByTestId("invite-dialog");
    expect(dialog.getAttribute("data-invitee")).toBe("dana");
    expect(dialog.getAttribute("data-inproject")).toBe("true");
    expect(vi.mocked(sendToRoom)).not.toHaveBeenCalled();
    expect(input.value).toBe("hello @dana please join us");

    fireEvent.click(screen.getByRole("button", { name: "Cancel invite" }));
    expect(screen.queryByTestId("invite-dialog")).toBeNull();
    expect(input.value).toBe("hello @dana please join us");

    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await screen.findByTestId("invite-dialog");
    fireEvent.click(screen.getByRole("button", { name: "Invite" }));
    await waitFor(() =>
      expect(window.location.hash).toBe("#/projects/postmen/chats/lana-dana?session=s_web")
    );
    expect(uploadAttachments).toHaveBeenCalledExactlyOnceWith("s_web", [file]);
    expect(sendToRoom).toHaveBeenCalledExactlyOnceWith("lana-dana", {
      attachments: ["attachments/plan.md"],
      project: "postmen",
      new_topic: true,
      text: "Context from your chat with lana:\n> hello\n\nhello @dana please join us",
    });
    expect(input.value).toBe("");
  });
});
