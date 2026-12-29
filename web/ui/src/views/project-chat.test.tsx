import { useState } from "react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

/* Spec 94 REQ-PJ-026/023: the project chat passes the project to the room and
   the standalone composer creates the first chat in it. */
vi.mock("./room-timeline", () => ({
  RoomView: (props: {
    room: { name: string; kind: string };
    project?: string;
    focusSession?: string;
    readOnlyReason?: string;
    sessionFooter?: (sessionId: string) => ReactNode;
  }) => (
    <div
      data-testid="room-view"
      data-project={props.project}
      data-session={props.focusSession}
      data-room={props.room?.name}
      data-kind={props.room?.kind}
      data-reason={props.readOnlyReason}
    >
      {props.sessionFooter && props.focusSession ? props.sessionFooter(props.focusSession) : null}
    </div>
  ),
}));
/* Spec 99: the card itself has its own tests; here only its place counts. */
vi.mock("./project-tasks", () => ({
  useProjectSessionTasks: (project: { id: string }) => (sessionId: string) => (
    <div data-testid="session-task" data-project={project.id} data-session={sessionId} />
  ),
}));
const presenceMock = vi.hoisted(() => ({
  byName: {} as Record<
    string,
    { presence?: { state?: string; session_id?: string; since?: number } }
  >,
}));
vi.mock("./presence", () => ({
  useRooms: () => ({
    rows: [],
    byName: presenceMock.byName,
    connected: true,
    loading: false,
  }),
}));
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjectChats: vi.fn(), listProjectGroups: vi.fn() };
});
vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return { ...actual, sendToRoom: vi.fn(), roomSegments: vi.fn() };
});

import { listAgents } from "../api/agents";
import { listProjectChats, listProjectGroups } from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { roomSegments, sendToRoom } from "../api/rooms";
import type { Segment } from "../api/rooms";
import { ProjectChatView, ProjectComposer } from "./project-chat";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "rocket",
    color: "blue",
    folder: "/Users/me/Projects/postmen",
    linked: false,
    lead: "postman-creater",
    members: ["ui-designer"],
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
    stats: { chats: 3, needs_you: 1, working: 1, last_active: 5 },
    ...overrides,
  };
}

function chat(overrides: Partial<ProjectChat> = {}): ProjectChat {
  return {
    session_id: "s1",
    agent: "ui-designer",
    title: "Needs a look",
    status: "waiting_input",
    updated_at: 10,
    created_at: 9,
    project: "postmen",
    ...overrides,
  };
}

function segment(overrides: Partial<Segment> = {}): Segment {
  return {
    session_id: "s_last",
    channel: "web",
    address: "owner",
    created_at: 1,
    updated_at: 2,
    turn_count: 1,
    status: "running",
    project: "postmen",
    ...overrides,
  };
}

function groupTitleText(group: Element | null | undefined): string {
  return group?.querySelector(".pcv-group-label")?.textContent || "";
}

function groupCountText(group: Element | null | undefined): string {
  return group?.querySelector(".pcv-group-count")?.textContent || "";
}

beforeEach(() => {
  presenceMock.byName = {};
  vi.mocked(listProjectChats).mockResolvedValue([
    chat(),
    chat({ session_id: "s2", agent: "postman-creater", title: "API work", status: "running" }),
    chat({ session_id: "s3", agent: "ui-designer", title: "Older pass", status: "idle" }),
  ]);
  vi.mocked(listProjectGroups).mockResolvedValue([]);
  vi.mocked(listAgents).mockResolvedValue({ agents: [] });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s_new",
    created: true,
    turn: "started",
  });
  vi.mocked(roomSegments).mockResolvedValue({ segments: [segment()], has_more: false });
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Project chat view (REQ-PJ-026)", () => {
  it("marks old direct and group chats read-only after an agent leaves", async () => {
    const reduced = project({ members: [], groups: ["pair"] });
    vi.mocked(listProjectGroups).mockResolvedValue([{
      name: "pair", display_name: "Pair", lead: reduced.lead,
      members: [reduced.lead, "ui-designer"], chats: 1,
    }]);
    const view = render(<ProjectChatView project={reduced} agent="ui-designer" />);
    const reason = () => screen.getByTestId("room-view").getAttribute("data-reason");
    expect(reason()).toContain("Add ui-designer");
    view.rerender(<ProjectChatView project={reduced} agent="pair" />);
    await waitFor(() => expect(reason()).toContain("Add ui-designer"));
    view.rerender(<ProjectChatView project={project({ groups: ["pair"] })} agent="pair" />);
    expect(reason()).toBeNull();
  });

  it("passes the project and the focused session to the room and groups the chats", async () => {
    const { container } = render(
      <ProjectChatView project={project()} agent="ui-designer" sessionId="s1" />
    );

    const room = screen.getByTestId("room-view");
    expect(room.getAttribute("data-project")).toBe("postmen");
    expect(room.getAttribute("data-session")).toBe("s1");
    expect(room.getAttribute("data-room")).toBe("ui-designer");
    const taskSlot = screen.getByTestId("session-task");
    expect(room.contains(taskSlot)).toBe(true);
    expect(taskSlot.getAttribute("data-project")).toBe("postmen");
    expect(taskSlot.getAttribute("data-session")).toBe("s1");

    expect(await screen.findByText("Needs a look")).toBeTruthy();
    const groups = Array.from(container.querySelectorAll(".pcv-group"));
    expect(groups.map(groupTitleText)).toEqual(["Needs you", "Working", "Recent"]);
    const [needsGroup, workingGroup, recentGroup] = groups;
    expect(groupCountText(needsGroup)).toBe("1");
    expect(groupCountText(workingGroup)).toBe("1");
    expect(recentGroup?.querySelector(".pcv-group-count")).toBeNull();
    expect(needsGroup?.querySelector(".pcv-chat-title")?.textContent).toBe("Needs a look");
    expect(workingGroup?.querySelector(".pcv-chat-title")?.textContent).toBe("API work");
    expect(recentGroup?.querySelector(".pcv-chat-title")?.textContent).toBe("Older pass");

    const active = screen.getByText("Needs a look").closest(".pcv-chat");
    expect(active?.className).toContain("is-on");
    expect(active?.className).not.toContain("is-agent");
    expect(active?.querySelector(".pcv-chip.needs")?.textContent).toBe("Needs you");
    expect(active?.querySelector(".pcv-chip.needs .pcv-chip-dot")).toBeTruthy();
    expect(active?.querySelector(".av.av-sm, .agent-avatar")).toBeTruthy();

    const working = screen.getByText("API work").closest(".pcv-chat");
    expect(working?.querySelector(".pcv-chip.working")?.textContent).toBe("Working");
    expect(working?.querySelector(".pcv-chip.working .pcv-chip-dot")).toBeTruthy();

    const recent = screen.getByText("Older pass").closest(".pcv-chat");
    expect(recent?.querySelector(".pcv-chip")).toBeNull();
    expect(container.querySelectorAll(".pcv-chat-dot")).toHaveLength(0);

    const tabs = screen.getByRole("link", { name: /Instructions/ });
    expect(tabs.getAttribute("href")).toBe("#/projects/postmen/instructions");
    expect(tabs.querySelector("svg")).toBeNull();
    expect(screen.getAllByRole("link", { name: /^(Chats|Files|Instructions|Agents)$/ })).toHaveLength(4);
  });

  it("shows waiting and failed chips in recent, newest first, with untitled fallback", async () => {
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s_old",
        agent: "postman-creater",
        title: "",
        status: "idle",
        updated_at: 1,
      }),
      chat({
        session_id: "s_wait",
        agent: "ui-designer",
        title: "Approval pending",
        status: "waiting_approval",
        updated_at: 3,
      }),
      chat({
        session_id: "s_fail",
        agent: "ui-designer",
        title: "Broke",
        status: "failed",
        updated_at: 2,
      }),
    ]);

    const { container } = render(
      <ProjectChatView project={project()} agent="ui-designer" />
    );

    await screen.findByText("Approval pending");
    const groups = Array.from(container.querySelectorAll(".pcv-group"));
    expect(groups).toHaveLength(1);
    expect(groupTitleText(groups[0])).toBe("Recent");
    expect(
      Array.from(groups[0]?.querySelectorAll(".pcv-chat-title") || []).map(
        (node) => node.textContent
      )
    ).toEqual(["Approval pending", "Broke", "Untitled chat"]);

    const waiting = screen.getByText("Approval pending").closest(".pcv-chat");
    const waitingChip = waiting?.querySelector(".pcv-chip.waiting");
    expect(waitingChip?.textContent).toBe("Waiting");
    expect(waitingChip?.querySelector("svg")).toBeTruthy();
    expect(waitingChip?.querySelector(".pcv-chip-dot")).toBeNull();

    const failed = screen.getByText("Broke").closest(".pcv-chat");
    const failedChip = failed?.querySelector(".pcv-chip.failed");
    expect(failedChip?.textContent).toBe("Failed");
    expect(failedChip?.querySelector("svg")).toBeTruthy();

    const untitled = screen.getByText("Untitled chat").closest(".pcv-chat");
    expect(untitled?.querySelector(".pcv-chat-agent")?.textContent).toBe(
      "postman-creater"
    );
    expect(untitled?.querySelector(".pcv-chip")).toBeNull();
    expect(container.querySelectorAll(".pcv-chat-dot")).toHaveLength(0);
  });

  it("renders a back chevron to the project for the phone room header", () => {
    const { container } = render(
      <ProjectChatView project={project()} agent="ui-designer" sessionId="s1" />
    );

    const back = container.querySelector(".pcv-back");
    expect(back?.getAttribute("href")).toBe("#/projects/postmen");
    expect(back?.getAttribute("aria-label")).toBe("Back to project");
    expect(container.querySelector(".pcv-rail")).toBeTruthy();
  });
});

/* Spec 94 wave 2: the rail lists the project's group chats with avatar stacks. */
describe("Project chat tasks (spec 99)", () => {
  it("slots the session task card inside the room conversation, not above it", () => {
    render(<ProjectChatView project={project()} agent="ui-designer" sessionId="s1" />);
    const room = screen.getByTestId("room-view");
    const card = screen.getByTestId("session-task");
    expect(room.contains(card)).toBe(true);
    expect(card.getAttribute("data-project")).toBe("postmen");
    expect(card.getAttribute("data-session")).toBe("s1");
    expect(screen.getByRole("link", { name: "Tasks" }).getAttribute("href")).toBe("#/projects/postmen/tasks");
  });

  it("reloads project chats when the room moves and selects the newest chat when the link names no session", async () => {
    vi.mocked(listProjectChats).mockResolvedValueOnce([]);
    presenceMock.byName = { "ui-designer": { presence: { state: "working" } } };
    const view = render(<ProjectChatView project={project()} agent="ui-designer" />);
    vi.mocked(listProjectChats).mockResolvedValueOnce([
      { session_id: "s9", agent: "ui-designer", title: "Fresh chat", status: "idle", updated_at: 9 },
      { session_id: "s8", agent: "ui-designer", title: "Older chat", status: "idle", updated_at: 8 },
    ] as unknown as ProjectChat[]);
    presenceMock.byName = { "ui-designer": { presence: { state: "idle" } } };
    view.rerender(<ProjectChatView project={project()} agent="ui-designer" />);
    const link = (await screen.findByText("Fresh chat")).closest("a");
    expect(link?.getAttribute("href")).toBe("#/projects/postmen/chats/ui-designer?session=s9");
    expect(link?.className).toContain("is-on");
  });

  it("reloads project chats when the presence session changes without a state change", async () => {
    vi.mocked(listProjectChats).mockResolvedValue([]);
    presenceMock.byName = {
      "ui-designer": { presence: { state: "working", since: 1, session_id: "s_a" } },
    };
    const view = render(<ProjectChatView project={project()} agent="ui-designer" />);
    await waitFor(() => {
      expect(vi.mocked(listProjectChats)).toHaveBeenCalledTimes(1);
    });

    presenceMock.byName = {
      "ui-designer": { presence: { state: "working", since: 1, session_id: "s_b" } },
    };
    view.rerender(<ProjectChatView project={project()} agent="ui-designer" />);
    await waitFor(() => {
      expect(vi.mocked(listProjectChats)).toHaveBeenCalledTimes(2);
    });
    presenceMock.byName = {};
  });
});

describe("Project chat rail groups (Spec 94 wave 2)", () => {
  it("puts the chat that waits for an approval in Needs you", async () => {
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "s1", title: "Runs a command", status: "running", updated_at: 20 }),
      chat({ session_id: "s2", title: "Other chat", status: "idle", updated_at: 10 }),
    ]);
    presenceMock.byName = {
      "ui-designer": { presence: { state: "waiting", session_id: "s1" } },
    };
    render(<ProjectChatView project={project()} agent="ui-designer" sessionId="s2" />);

    const waiting = await screen.findByRole("link", { name: /Runs a command/ });
    expect(waiting.textContent).toContain("Needs you");
    expect(screen.getByRole("link", { name: /Other chat/ }).textContent).not.toContain("Needs you");
    presenceMock.byName = {};
  });

  it("lists a group chat with its avatar stack and links to the group room", async () => {
    vi.mocked(listProjectGroups).mockResolvedValue([
      {
        name: "caretakers",
        display_name: "Caretakers",
        lead: "postman-creater",
        members: ["postman-creater", "ui-designer"],
        chats: 2,
      },
    ]);

    render(
      <ProjectChatView project={project()} agent="ui-designer" sessionId="s1" />
    );

    const link = await screen.findByRole("link", { name: /Caretakers/ });
    expect(link.getAttribute("href")).toBe("#/projects/postmen/chats/caretakers");
    expect(link.className).toContain("pcv-groupchat");
    expect(link.textContent).toContain("Caretakers");
    expect(link.textContent).not.toContain("2 agents");
    expect(link.textContent).not.toContain("chats");
    const stackBox = link.querySelector(".pcv-group-avs");
    expect(stackBox).not.toBeNull();
    expect(stackBox?.querySelector(".avs")).not.toBeNull();
    expect(stackBox?.querySelectorAll(".av")).toHaveLength(2);
    expect(link.querySelector(".pcv-chat-agent")?.textContent).toBe("Group chat");
    expect(link.querySelector(".pcv-chip")).toBeNull();
    expect(groupTitleText(link.closest(".pcv-group"))).toBe("Recent");
  });

  it("shows a group chat once with the member stack and display name", async () => {
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s_care",
        agent: "caretakers",
        title: "",
        status: "idle",
      }),
    ]);
    vi.mocked(listProjectGroups).mockResolvedValue([
      {
        name: "caretakers",
        display_name: "Caretakers",
        lead: "postman-creater",
        members: ["postman-creater", "ui-designer"],
        chats: 1,
      },
    ]);

    const { container } = render(
      <ProjectChatView
        project={project({ groups: ["caretakers"] })}
        agent="caretakers"
        sessionId="s_care"
      />
    );

    const link = await screen.findByRole("link", { name: /Caretakers/ });
    expect(container.querySelectorAll(".pcv-groupchat")).toHaveLength(1);
    expect(screen.getByTestId("room-view").getAttribute("data-kind")).toBe("team");
    expect(link.getAttribute("href")).toBe(
      "#/projects/postmen/chats/caretakers?session=s_care"
    );
    expect(link.textContent).toContain("Caretakers");
    expect(link.textContent).not.toContain("2 agents");
    expect(link.textContent).not.toContain("caretakers");
    expect(link.querySelector(".pcv-group-avs .avs")).not.toBeNull();
    expect(link.querySelectorAll(".pcv-group-avs .av")).toHaveLength(2);
    expect(link.className).toContain("is-on");
    expect(container.querySelectorAll(".pcv-chat-dot")).toHaveLength(0);
  });

  it("counts a group chat whose live state is working in the working group", async () => {
    presenceMock.byName = {
      caretakers: { presence: { state: "working" } },
    };
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s_care",
        agent: "caretakers",
        title: "Group work",
        status: "idle",
        updated_at: 10,
      }),
      chat({ session_id: "older", agent: "caretakers", title: "Previous", status: "idle", updated_at: 1 }),
    ]);
    vi.mocked(listProjectGroups).mockResolvedValue([
      {
        name: "caretakers",
        display_name: "Caretakers",
        lead: "postman-creater",
        members: ["postman-creater", "ui-designer"],
        chats: 1,
      },
    ]);

    const { container } = render(
      <ProjectChatView project={project()} agent="ui-designer" sessionId="s_care" />
    );

    const link = await screen.findByText("Group work");
    expect(groupTitleText(screen.getByText("Previous").closest(".pcv-group"))).toBe("Recent");
    const row = link.closest(".pcv-chat");
    expect(groupTitleText(row?.closest(".pcv-group"))).toBe("Working");
    expect(row?.querySelector(".pcv-chip.working")?.textContent).toBe("Working");
    expect(row?.querySelector(".pcv-group-avs .avs")).not.toBeNull();
    expect(container.querySelectorAll(".pcv-chat-dot")).toHaveLength(0);
  });
});

describe("Project composer (REQ-PJ-023)", () => {
  it("sends the first message as a new topic in the project", async () => {
    const onSent = vi.fn();
    render(
      <ProjectComposer project={project()} agent="ui-designer" onSent={onSent} />
    );

    const input = screen.getByLabelText(
      "Message ui-designer in Postmen"
    ) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => {
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("ui-designer", {
        text: "halo",
        new_topic: true,
        project: "postmen",
      });
    });
    await waitFor(() => expect(onSent).toHaveBeenCalledWith("s_new"));
  });

  it("falls back to the room's newest segment when the send has no session id", async () => {
    vi.mocked(sendToRoom).mockResolvedValue({
      session_id: "",
      created: true,
      turn: "started",
    });
    const onSent = vi.fn();
    render(
      <ProjectComposer project={project()} agent="ui-designer" onSent={onSent} />
    );

    const input = screen.getByLabelText(
      "Message ui-designer in Postmen"
    ) as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "halo" } });
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() =>
      expect(vi.mocked(roomSegments)).toHaveBeenCalledWith("ui-designer", {
        project: "postmen",
        limit: 1,
      })
    );
    await waitFor(() => expect(onSent).toHaveBeenCalledWith("s_last"));
  });
});

describe("Project composer agent chip and tray (Spec 94)", () => {
  it("opens the Chat with menu from the agent chip and switches the agent", async () => {
    const onSent = vi.fn();
    function Harness() {
      const [agent, setAgent] = useState("postman-creater");
      return (
        <ProjectComposer
          project={project()}
          agent={agent}
          onSent={onSent}
          onPickAgent={setAgent}
        />
      );
    }

    render(<Harness />);

    const chip = screen.getByRole("button", { name: "Agent of this chat" });
    expect(chip.getAttribute("data-tip")).toBe("Answers this chat");
    expect(chip.querySelector(".gc-to-name")?.textContent).toBe("postman-creater");

    fireEvent.click(chip);
    const option = await screen.findByRole("menuitem", { name: /ui-designer/ });
    fireEvent.click(option);

    expect(
      await screen.findByLabelText("Message ui-designer in Postmen")
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Agent of this chat" })
        .querySelector(".gc-to-name")
        ?.textContent
    ).toBe("ui-designer");
  });

  it("only asks for a recipient when starting a chat in this project", () => {
    const { container } = render(
      <ProjectComposer project={project()} agent="ui-designer" onSent={vi.fn()} />
    );
    expect(screen.getByPlaceholderText("Write a message…")).toBeTruthy();
    expect(container.querySelector(".pj-chip")).toBeNull();
    expect(screen.queryByRole("button", { name: "Attach files" })).toBeNull();
    const recipient = screen.getByRole("button", { name: "Agent of this chat" });
    expect(recipient.textContent).toContain("ui-designer");
    expect(screen.getByRole("button", { name: "Send message" })).toBeTruthy();
  });
});
