import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

/* Spec 94 REQ-PJ-026/023: the project chat passes the project to the room and
   the standalone composer creates the first chat in it. */
vi.mock("./room-timeline", () => ({
  RoomView: (props: {
    room: { name: string };
    project?: string;
    focusSession?: string;
  }) => (
    <div
      data-testid="room-view"
      data-project={props.project}
      data-session={props.focusSession}
      data-room={props.room?.name}
    />
  ),
}));
vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjectChats: vi.fn(), listProjectGroups: vi.fn() };
});
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return { ...actual, sendToRoom: vi.fn(), roomSegments: vi.fn() };
});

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

beforeEach(() => {
  vi.mocked(listProjectChats).mockResolvedValue([
    chat(),
    chat({ session_id: "s2", agent: "postman-creater", title: "API work", status: "running" }),
    chat({ session_id: "s3", agent: "ui-designer", title: "Older pass", status: "idle" }),
  ]);
  vi.mocked(listProjectGroups).mockResolvedValue([]);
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
  it("passes the project and the focused session to the room and groups the chats", async () => {
    render(<ProjectChatView project={project()} agent="ui-designer" sessionId="s1" />);

    const room = screen.getByTestId("room-view");
    expect(room.getAttribute("data-project")).toBe("postmen");
    expect(room.getAttribute("data-session")).toBe("s1");
    expect(room.getAttribute("data-room")).toBe("ui-designer");

    expect(await screen.findByText("Needs you")).toBeTruthy();
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText("Recent")).toBeTruthy();
    expect(screen.getByText("Needs a look")).toBeTruthy();

    const active = screen.getByText("Needs a look").closest(".pcv-chat");
    expect(active?.className).toContain("is-on");
    expect(active?.className).not.toContain("is-agent");

    const tabs = screen.getByRole("link", { name: /Instructions/ });
    expect(tabs.getAttribute("href")).toBe("#/projects/postmen/instructions");
    expect(tabs.querySelector("svg")).toBeNull();
    expect(screen.getAllByRole("link", { name: /^(Chats|Files|Instructions|Agents)$/ })).toHaveLength(4);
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
describe("Project chat rail groups (Spec 94 wave 2)", () => {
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
    expect(link.textContent).toContain("2 agents · 2 chats");
    expect(link.querySelector(".avs")).not.toBeNull();
    expect(link.closest(".pcv-group")?.textContent).toContain("Recent");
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
    expect(link.getAttribute("href")).toBe(
      "#/projects/postmen/chats/caretakers?session=s_care"
    );
    expect(link.textContent).toContain("2 agents");
    expect(link.textContent).not.toContain("caretakers");
    expect(link.querySelector(".avs")).not.toBeNull();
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
