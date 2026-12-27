import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

/* Spec 94 REQ-PJ-035/036: the room's project chip arms a new topic, a pinned
   chat locks it, the divider names the project, and a file mentioned from the
   panel becomes a composer chip. */
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
    roomSegments: vi.fn(),
    sendToRoom: vi.fn(),
    markRoomRead: vi.fn(async () => ({ read_at: 0 })),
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
vi.mock("./workbench-files", () => ({
  FilesTab: ({ onSelect }: { onSelect: (path: string | null) => void }) => (
    <div data-testid="files-tab">
      <button type="button" onClick={() => onSelect("src/app.ts")}>
        open file
      </button>
    </div>
  ),
}));
vi.mock("./workbench-root", () => ({
  RootFilesTab: () => <div data-testid="root-files" />,
}));

import { openStream } from "../api/client";
import {
  listProjectAttachments,
  listProjectChats,
  listProjects,
} from "../api/projects";
import type { Project } from "../api/projects";
import {
  listRooms,
  openRoomsStream,
  roomSegments,
  sendToRoom,
} from "../api/rooms";
import type { RoomRow, Segment } from "../api/rooms";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { RoomView } from "./room-timeline";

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

function userText(seq: number, turnId: string, text: string): SessionEvent {
  return {
    seq,
    kind: "user/message",
    turn_id: turnId,
    created_at: seq,
    payload: { content: [{ type: "text", text }] },
  };
}

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "rocket",
    color: "blue",
    folder: "/Users/me/Projects/postmen",
    linked: false,
    lead: "dana",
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
    ...overrides,
  };
}

beforeEach(() => {
  vi.mocked(listRooms).mockResolvedValue([]);
  vi.mocked(openRoomsStream).mockImplementation(() => ({ close: () => {} }));
  vi.mocked(roomSegments).mockResolvedValue({ segments: [], has_more: false });
  vi.mocked(listEvents).mockResolvedValue({ events: [], last_seq: 0 });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_new",
    created: true,
    turn: "started",
    turn_id: "t1",
  });
  vi.mocked(openStream).mockImplementation(() => ({ close: () => {} }));
  vi.mocked(listProjects).mockResolvedValue([project()]);
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(listProjectAttachments).mockResolvedValue([]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Project chip (REQ-PJ-035)", () => {
  it("hides the agent and project chips on a Desk room and sends plain messages untouched", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} />);
    await screen.findByText("hello");

    expect(
      screen.queryByRole("button", { name: "Agent of this chat" })
    ).toBeNull();
    expect(document.querySelector(".gc-chat-chip")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Project of this chat" })
    ).toBeNull();
    expect(screen.queryByText(/No project/)).toBeNull();
    expect(document.querySelector(".pj-chip")).toBeNull();
    expect(screen.queryByText(/Files you send here/)).toBeNull();

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalled();
    });
    const payload = vi.mocked(sendToRoom).mock.calls[0]?.[1] ?? {};
    expect(payload).toEqual({ text: "halo" });
    expect(payload).not.toHaveProperty("project");
    expect(payload).not.toHaveProperty("new_topic");
  });

  it("continues the newest project topic on a plain send without project or new_topic", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "postmen" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} />);
    await screen.findByText("hello");

    const projectButton = await screen.findByRole("button", { name: "Project · Postmen" });
    expect(projectButton.closest(".room-head-sub")).toBeTruthy();
    expect(document.querySelector(".room-composer .pj-chip")).toBeNull();

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalled();
    });
    const payload = vi.mocked(sendToRoom).mock.calls[0]?.[1] ?? {};
    expect(payload).toEqual({ text: "halo" });
    expect(payload).not.toHaveProperty("project");
    expect(payload).not.toHaveProperty("new_topic");
  });

  it("offers /task in a project chat and leaves the draft ready for the work", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "postmen" })],
      has_more: false,
    });

    render(<RoomView room={room()} />);
    await screen.findByRole("button", { name: "Project · Postmen" });

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "/task" } });
    expect(await screen.findByRole("option", { name: "Lana task /task" })).toBeTruthy();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(input.value).toBe("/task ");
    expect(screen.queryByRole("listbox", { name: "Commands" })).toBeNull();

    fireEvent.change(input, { target: { value: "/task fix the export" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => {
      expect(vi.mocked(sendToRoom).mock.calls[0]?.[1]).toEqual({ text: "/task fix the export" });
    });
  });

  it("does not offer /task outside a project", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "" })],
      has_more: false,
    });

    render(<RoomView room={room()} />);
    const input = (await screen.findByLabelText("Message dana")) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "/task" } });
    expect(await screen.findByRole("option", { name: "Background tasks /tasks" })).toBeTruthy();
    expect(screen.queryByRole("option", { name: "Lana task /task" })).toBeNull();
  });

  it("arms the next topic for a project picked from the panel and sends its id with new_topic", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} />);
    await screen.findByText("hello");

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(await screen.findByRole("button", { name: "Chat actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Choose a project…" }));
    expect(await screen.findByText("Choose a project")).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: /Postmen/ }));

    await waitFor(() => {
      const chip = document.querySelector(".pj-chip.is-armed");
      expect(chip).not.toBeNull();
      expect(chip?.textContent).toContain("Postmen");
    });

    expect(document.querySelector(".room-head-project")).toBeNull();
    expect(document.querySelector(".pj-chip-open")?.getAttribute("aria-label")).toBe("Project · Postmen");
    expect(input.value).toBe("halo");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({
          text: "halo",
          new_topic: true,
          project: "postmen",
        })
      );
    });

    await waitFor(() => expect(document.querySelector(".pj-chip")).toBeNull());
    const projectButton = await screen.findByRole("button", { name: "Project · Postmen" });
    expect(projectButton.closest(".room-head-sub")).toBeTruthy();
  });

  it("cancels an armed project from its chip before sending", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} />);
    await screen.findByText("hello");

    fireEvent.click(await screen.findByRole("button", { name: "Chat actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Choose a project…" }));
    fireEvent.click(await screen.findByRole("button", { name: /Postmen/ }));
    const cancel = await screen.findByRole("button", {
      name: "Cancel project",
    });
    expect(document.querySelector(".pj-chip.is-armed")).not.toBeNull();

    fireEvent.click(cancel);
    await waitFor(() => {
      expect(document.querySelector(".pj-chip")).toBeNull();
    });
  });

  it("keeps the pinned project actions in the header and out of the composer", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "postmen" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} project="postmen" />);
    await screen.findByText("hello");

    expect(await screen.findByRole("button", { name: "Project · Postmen" })).toBeTruthy();
    expect(document.querySelector(".room-composer .pj-chip")).toBeNull();
    expect(screen.queryByText(/Files you send here/)).toBeNull();

    /* A pinned chat loads only that project's topics. */
    await waitFor(() => {
      expect(vi.mocked(roomSegments)).toHaveBeenCalledWith("dana", {
        limit: 5,
        project: "postmen",
      });
    });

    fireEvent.click(screen.getByRole("button", { name: "Chat actions" }));
    expect(
      screen.getByRole("menuitem", { name: /Open project/ })
    ).toBeTruthy();
    const later = screen.getByRole("menuitem", {
      name: /Continue in another project/,
    }) as HTMLButtonElement;
    /* Spec 94 wave 2: the continue-elsewhere item is live now (no "soon"). */
    expect(later.disabled).toBe(false);
    expect(later.textContent).not.toContain("soon");

    /* The same picker opens from an existing project. */
    fireEvent.click(
      screen.getByRole("menuitem", { name: /New chat in another project/ })
    );
    expect(await screen.findByText("Choose another project")).toBeTruthy();
  });
});

describe("Project divider (REQ-PJ-036)", () => {
  it("reads New topic in <project> when the topic's project changes", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({ session_id: "s_one", project: "", created_at: 1000, updated_at: 1000 }),
        segment({ session_id: "s_two", project: "postmen", created_at: 2000, updated_at: 2000 }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (id: string) => {
      if (id === "s_one") {
        return { events: [userText(1, "t1", "first topic")], last_seq: 1 };
      }
      if (id === "s_two") {
        return { events: [userText(2, "t2", "second topic")], last_seq: 2 };
      }
      return { events: [], last_seq: 0 };
    });

    const { container } = render(<RoomView room={room()} />);
    await screen.findByText("first topic");
    await screen.findByText("second topic");

    expect(screen.getByText("New topic in")).toBeTruthy();
    const chip = container.querySelector(".room-divider-project");
    expect(chip).not.toBeNull();
    expect(chip?.textContent).toContain("Postmen");
  });

  it("shows the project chip on the first full divider too", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({ session_id: "s_first", project: "postmen", created_at: 1000, updated_at: 1000 }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "first topic")],
      last_seq: 1,
    });

    const { container } = render(<RoomView room={room()} />);
    await screen.findByText("first topic");

    const divider = container.querySelector(".room-divider");
    expect(divider?.textContent).toContain("via Web");
    const chip = divider?.querySelector(".room-divider-project");
    expect(chip).not.toBeNull();
    expect(chip?.textContent).toContain("Postmen");
    expect(chip?.querySelector(".project-icon")).not.toBeNull();
  });
});

describe("Room header actions", () => {
  it("keeps only Chat actions on the Desk and opens the project picker from it", async () => {
    render(<RoomView room={room()} />);
    const actions = await screen.findByRole("button", { name: "Chat actions" });
    expect(document.querySelectorAll(".room-head-actions button")).toHaveLength(1);
    fireEvent.click(actions);
    fireEvent.click(screen.getByRole("menuitem", { name: "Choose a project…" }));
    expect(screen.queryByRole("menu")).toBeNull();
    expect(await screen.findByRole("dialog", { name: "Choose a project" })).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(actions);
  });

  it("labels the active project in the room header and opens its panel", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "postmen" })],
      has_more: false,
    });
    render(<RoomView room={room()} />);
    const project = await screen.findByRole("button", { name: "Project · Postmen" });
    expect(project.closest(".room-head-sub")).toBeTruthy();
    expect(within(project).getByText("Project")).toBeTruthy();
    expect(within(project).getByText("Postmen")).toBeTruthy();
    expect(project.title).toBe("Project · Postmen");
    expect(document.querySelectorAll(".room-head-actions button")).toHaveLength(1);
    fireEvent.click(project);
    expect(await screen.findByRole("dialog", { name: "Project" })).toBeTruthy();
  });

  it("puts View profile first in the chat actions menu and navigates there", async () => {
    window.location.hash = "";
    render(<RoomView room={room()} project="postmen" />);
    await screen.findByRole("button", { name: "Project · Postmen" });
    expect(screen.queryByRole("link", { name: "View profile" })).toBeNull();
    expect(screen.queryByRole("button", { name: "View profile" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Chat actions" }));
    const items = await screen.findAllByRole("menuitem");
    const first = items[0] as HTMLElement;
    expect(first.textContent).toContain("View profile");
    fireEvent.click(first);
    expect(window.location.hash).toBe("#/agents/dana");
    expect(screen.queryByRole("menuitem")).toBeNull();
  });
});

describe("Mentions from the panel (REQ-PJ-034)", () => {
  it("adds @path to the composer and prepends it on send", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s_web", project: "postmen" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "hello")],
      last_seq: 1,
    });

    render(<RoomView room={room()} project="postmen" />);
    await screen.findByText("hello");

    /* The header's Project toggle opens the panel; it is icon-only with a
       tip/label and a pressed state while the panel is open. */
    const toggle = await screen.findByRole("button", {
      name: "Project · Postmen",
    });
    expect(toggle.getAttribute("data-tip")).toBe("Project · Postmen");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    expect(toggle.querySelector("svg")?.getAttribute("width")).toBe("16");
    expect(
      document.querySelectorAll(
        ".room-head-actions button"
      )
    ).toHaveLength(2);
    fireEvent.click(toggle);
    expect(await screen.findByRole("dialog", { name: "Project" })).toBeTruthy();
    expect(toggle.getAttribute("aria-pressed")).toBe("true");

    fireEvent.click(await screen.findByText("open file"));
    fireEvent.click(await screen.findByRole("button", { name: "File actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Mention in chat" }));

    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Project" })).toBeNull();
    });
    const mention = document.querySelector(".pj-mention-chip");
    expect(mention?.textContent).toContain("src/app.ts");

    const input = screen.getByLabelText("Message dana") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith(
        "dana",
        expect.objectContaining({
          text: "@src/app.ts halo",
          project: "postmen",
        })
      );
    });
  });
});

describe("One project chat at a time (REQ-PJ-026)", () => {
  it("shows only the picked chat, not the project's other chats", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({ session_id: "s1", created_at: 1000, updated_at: 2000, project: "postmen" }),
        segment({ session_id: "s2", created_at: 3000, updated_at: 4000, project: "postmen" }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (sessionId) =>
      sessionId === "s1"
        ? { events: [userText(1, "t1", "Start the task")], last_seq: 1 }
        : { events: [userText(1, "t2", "Another chat")], last_seq: 1 }
    );

    render(<RoomView room={room()} project="postmen" focusSession="s1" />);

    expect(await screen.findByText("Start the task")).toBeTruthy();
    expect(screen.queryByText("Another chat")).toBeNull();
    expect(vi.mocked(listEvents).mock.calls.some(([id]) => id === "s2")).toBe(false);
  });
});

describe("Session footer slot (Spec 99)", () => {
  it("places a session footer at the end of its own session inside the timeline, before any later session", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [
        segment({ session_id: "s1", created_at: 1000, updated_at: 2000, project: "postmen" }),
        segment({ session_id: "s2", created_at: 3000, updated_at: 4000, project: "postmen" }),
      ],
      has_more: false,
    });
    vi.mocked(listEvents).mockImplementation(async (sessionId) =>
      sessionId === "s1"
        ? { events: [userText(1, "t1", "Start the task")], last_seq: 1 }
        : { events: [userText(1, "t2", "Later topic message")], last_seq: 1 }
    );

    const { container } = render(
      <RoomView
        room={room()}
        project="postmen"
        sessionFooter={(id) => (id === "s1" ? <div data-testid="task-card">CL-1 card</div> : null)}
      />
    );

    const msg1 = await screen.findByText("Start the task");
    const msg2 = await screen.findByText("Later topic message");
    const card = screen.getByTestId("task-card");
    const header = container.querySelector(".room-head") as HTMLElement;
    const timeline = container.querySelector(".room-timeline") as HTMLElement;

    expect(timeline.contains(card)).toBe(true);
    expect(header.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(msg1.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(card.compareDocumentPosition(msg2) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(container.querySelectorAll("[data-session-footer]")).toHaveLength(1);
  });

  it("leaves rooms without a sessionFooter unchanged and follows the bottom when the slot appears", async () => {
    vi.mocked(roomSegments).mockResolvedValue({
      segments: [segment({ session_id: "s1", created_at: 1000, updated_at: 2000, project: "postmen" })],
      has_more: false,
    });
    vi.mocked(listEvents).mockResolvedValue({
      events: [userText(1, "t1", "Run task")],
      last_seq: 1,
    });

    const { container, rerender } = render(<RoomView room={room()} project="postmen" />);
    await screen.findByText("Run task");
    expect(container.querySelector("[data-session-footer]")).toBeNull();

    const scroller = container.querySelector(".room-timeline-scroll") as HTMLElement;
    let height = 400;
    Object.defineProperty(scroller, "scrollHeight", { configurable: true, get: () => height });
    Object.defineProperty(scroller, "clientHeight", { configurable: true, value: 400 });
    scroller.scrollTop = 0;

    height = 680;
    rerender(
      <RoomView
        room={room()}
        project="postmen"
        sessionFooter={(id) => (id === "s1" ? <div data-testid="late-card">Task appeared</div> : null)}
      />
    );
    expect(screen.getByTestId("late-card")).toBeTruthy();
    expect(scroller.scrollTop).toBe(680);
  });

  it("opens the picked chat at its newest message", async () => {
    vi.mocked(roomSegments).mockResolvedValue({ segments: [segment({ session_id: "s1", project: "postmen" })], has_more: false });
    vi.mocked(listEvents).mockResolvedValue({ events: [userText(1, "t1", "First words")], last_seq: 1 });
    const jump = vi.fn();
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = jump;
    const height = vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(900);
    try {
      const { container } = render(<RoomView room={room()} project="postmen" focusSession="s1" />);
      await screen.findByText("First words");
      const scroller = container.querySelector(".room-timeline-scroll") as HTMLElement;
      await waitFor(() => expect(scroller.scrollTop).toBe(900));
      expect(jump).not.toHaveBeenCalled();
    } finally {
      height.mockRestore();
      Element.prototype.scrollIntoView = original;
    }
  });
});
