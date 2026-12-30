import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    getProject: vi.fn(),
    listProjectChats: vi.fn(),
    listProjectAttachments: vi.fn(),
    listProjectGroups: vi.fn(),
    createProjectGroup: vi.fn(),
    updateProject: vi.fn(),
    removeProject: vi.fn(),
  };
});

vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return {
    ...actual,
    listWorkbenchFolders: vi.fn(),
  };
});

vi.mock("./project-chat", () => ({
  ProjectComposer: (props: {
    agent: string;
    onPickAgent?: (name: string) => void;
    onPickGroup?: (name: string) => void;
    onNewGroup?: () => void;
    onAddAgent?: () => void;
  }) => (
    <div data-testid="project-composer" data-agent={props.agent}>
      Composer
      <button
        type="button"
        onClick={() => props.onPickAgent?.("qa-engineer")}
      >
        stub pick agent
      </button>
      <button
        type="button"
        onClick={() => props.onPickGroup?.("postmen-team")}
      >
        stub pick group
      </button>
      <button type="button" onClick={() => props.onNewGroup?.()}>
        stub new group
      </button>
      <button type="button" onClick={() => props.onAddAgent?.()}>
        stub add agent
      </button>
    </div>
  ),
  ProjectChatView: ({ agent, sessionId }: { agent: string; sessionId?: string }) => (
    <div className="pj-stub-chat" data-agent={agent} data-session={sessionId ?? ""} />
  ),
}));

vi.mock("./project-tabs", () => ({
  ProjectFilesTab: () => <div className="pj-stub-files" />,
  ProjectInstructionsTab: () => <div className="pj-stub-instructions" />,
  ProjectAgentsTab: () => <div className="pj-stub-agents" />,
  ProjectSettingsTab: () => <div className="pj-stub-settings" />,
}));

vi.mock("./project-tasks", () => ({
  ProjectTasks: ({ project: owner }: { project: { id: string } }) => <div className="pj-stub-tasks" data-project={owner.id} />,
}));

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));

import { ApiError } from "../api/client";
import { listAgents } from "../api/agents";
import {
  createProjectGroup,
  getProject,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  removeProject,
  updateProject,
} from "../api/projects";
import type { Project, ProjectAttachment, ProjectChat } from "../api/projects";
import { listWorkbenchFolders } from "../api/workbench";
import { ProjectPage } from "./project-page";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    description: "",
    icon: "folder",
    color: "blue",
    folder: "/Users/me/Code/postmen",
    linked: true,
    lead: "postman-creater",
    members: ["ui-designer", "qa-engineer"],
    groups: [],
    instructions: { source: "folder", notes: "" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1760000000,
    updated_at: 1760000000,
    folder_info: {
      exists: true,
      git: true,
      branch: "main",
      head: "a1b2c3d",
      agents_md: true,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/postmen",
    stats: { chats: 3, needs_you: 1, working: 1, last_active: 1766130000 },
    ...overrides,
  };
}

function chat(overrides: Partial<ProjectChat> = {}): ProjectChat {
  const now = Math.floor(Date.now() / 1000);
  return {
    session_id: "s1",
    agent: "postman-creater",
    title: "Chat",
    status: "done",
    updated_at: now - 3600,
    created_at: now - 7200,
    ...overrides,
  };
}

function attachment(name: string): ProjectAttachment {
  return { path: "attachments/" + name, name, size: 100, mod_time: 1760000000 };
}

beforeEach(() => {
  window.history.replaceState(null, "", "/");
  /* jsdom has no modal dialog implementation; showModal only needs to set open here. */
  HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
    this.open = false;
  };
  vi.mocked(getProject).mockReset();
  vi.mocked(listProjectChats).mockReset();
  vi.mocked(listProjectAttachments).mockReset();
  vi.mocked(listProjectGroups).mockReset();
  vi.mocked(createProjectGroup).mockReset();
  vi.mocked(updateProject).mockReset();
  vi.mocked(removeProject).mockReset();
  vi.mocked(listAgents).mockReset();
  vi.mocked(listWorkbenchFolders).mockReset();
  vi.mocked(listAgents).mockResolvedValue({ agents: [] });
  vi.mocked(listProjectGroups).mockResolvedValue([
    {
      name: "postmen-team",
      display_name: "Postmen team",
      lead: "postman-creater",
      members: ["postman-creater", "ui-designer"],
      chats: 2,
    },
  ]);
  vi.mocked(listWorkbenchFolders).mockResolvedValue({
    path: "~",
    display: "/Users/me",
    parent: "",
    entries: [],
  } as never);
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
  vi.clearAllMocks();
});

describe("ProjectPage", () => {
  it("shows a chat that started since the first load on the way back to the page", async () => {
    vi.mocked(getProject).mockResolvedValue(project({ stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 } }));
    vi.mocked(listProjectChats).mockResolvedValue([]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    const { rerender } = render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByText("0 chats");
    await waitFor(() => expect(listProjectChats).toHaveBeenCalledTimes(1));
    await screen.findByTestId("project-composer");

    vi.mocked(getProject).mockResolvedValue(project({ name: "Not taken over", stats: { chats: 1, needs_you: 0, working: 0, last_active: 1 } }));
    vi.mocked(listProjectChats).mockResolvedValue([chat({ session_id: "s-new", title: "First chat", status: "done" })]);
    rerender(<ProjectPage id="postmen" agent="postman-creater" session="s-new" />);
    expect(listProjectChats).toHaveBeenCalledTimes(1);
    rerender(<ProjectPage id="postmen" tab="chats" />);
    expect(await screen.findByText("First chat")).toBeTruthy();
    expect(screen.getByText("1 chat")).toBeTruthy();
    expect(screen.queryByText("Not taken over")).toBeNull();

    vi.mocked(listProjectChats).mockRejectedValue(new Error("offline"));
    rerender(<ProjectPage id="postmen" tab="tasks" />);
    rerender(<ProjectPage id="postmen" tab="chats" />);
    await waitFor(() => expect(listProjectChats).toHaveBeenCalledTimes(4));
    expect(screen.getByText("First chat")).toBeTruthy();
  });

  it("renders the header, the chat sections and the summary card", async () => {
    const now = Math.floor(Date.now() / 1000);
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s-wait",
        agent: "ui-designer",
        title: "Review the copy",
        status: "waiting_input",
        updated_at: now - 300,
      }),
      chat({
        session_id: "s-work",
        agent: "postman-creater",
        title: "Build the landing page",
        status: "running",
        updated_at: now - 600,
      }),
      chat({
        session_id: "s-done",
        agent: "postman-creater",
        title: "",
        status: "done",
        updated_at: now - 86400,
      }),
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([attachment("a.png"), attachment("b.png")]);

    render(<ProjectPage id="postmen" tab="chats" />);

    expect(await screen.findByRole("heading", { level: 1, name: "Postmen" })).toBeTruthy();
    expect(await screen.findByText("NEEDS YOUR ATTENTION 1")).toBeTruthy();
    expect(await screen.findByText("WORKING 1")).toBeTruthy();
    expect(screen.getByText("RECENT")).toBeTruthy();
    expect(screen.getByText("Review the copy")).toBeTruthy();
    expect(screen.getByText("Untitled chat")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Answer" })).toBeTruthy();
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText(/postman-creater leads · 3 agents/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open in Workbench" })).toBeTruthy();

    expect(screen.getByText("Summary")).toBeTruthy();
    expect(screen.queryByText("Clean")).toBeNull();
    expect(screen.getAllByText("main").length).toBeGreaterThan(0);
    expect(screen.getAllByText("a1b2c3d").length).toBeGreaterThan(0);
    expect(screen.getByText("AGENTS.md from the folder")).toBeTruthy();
    expect(await screen.findByText("2 attachments")).toBeTruthy();
    expect(screen.getByText("~/Code/postmen")).toBeTruthy();
  });

  it("opens a chat when Answer or a row is clicked", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s-wait",
        agent: "ui-designer",
        title: "Review the copy",
        status: "waiting_input",
      }),
      chat({
        session_id: "s-plan",
        agent: "postman-creater",
        title: "Plan the launch",
        status: "done",
      }),
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    render(<ProjectPage id="postmen" tab="chats" />);

    const answer = await screen.findByRole("button", { name: "Answer" });
    fireEvent.click(answer);
    expect(window.location.hash).toBe("#/projects/postmen/chats/ui-designer?session=s-wait");

    fireEvent.click(screen.getByText("Plan the launch"));
    expect(window.location.hash).toBe("#/projects/postmen/chats/postman-creater?session=s-plan");
  });

  it("shows the empty state with the composer stub and no Add buttons", async () => {
    vi.mocked(getProject).mockResolvedValue(
      project({
        stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
        folder_info: {
          exists: true,
          git: false,
          agents_md: false,
          project_md: false,
          claude_md: false,
        },
        instructions: { source: "folder", notes: "" },
      })
    );
    vi.mocked(listProjectChats).mockResolvedValue([]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    render(<ProjectPage id="postmen" tab="chats" />);

    expect(await screen.findByText("What would you like to work on?")).toBeTruthy();
    expect(screen.getByRole("heading", { level: 2, name: "Postmen" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Add files" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add instructions" })).toBeNull();
    expect(screen.getByText("A chat is created when you send the first message.")).toBeTruthy();
    expect(screen.getAllByText("Not a git repo").length).toBe(2);
    expect(screen.getByText("No instructions yet")).toBeTruthy();
    expect(screen.getAllByText("~/Code/postmen").length).toBe(2);
    expect(screen.getByText("Composer").getAttribute("data-agent")).toBe("postman-creater");
  });

  it("wires the empty-state composer menu to the project page handlers", async () => {
    vi.mocked(getProject).mockResolvedValue(
      project({
        stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
      })
    );
    vi.mocked(listProjectChats).mockResolvedValue([]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const { container } = render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByText("What would you like to work on?");
    expect(screen.getByText("Composer").getAttribute("data-agent")).toBe("postman-creater");

    fireEvent.click(screen.getByRole("button", { name: "stub pick agent" }));
    expect(screen.getByText("Composer").getAttribute("data-agent")).toBe("qa-engineer");

    fireEvent.click(screen.getByRole("button", { name: "stub pick group" }));
    expect(window.location.hash).toBe("#/projects/postmen/chats/postmen-team");

    fireEvent.click(screen.getByRole("button", { name: "stub new group" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("New group chat")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    fireEvent.click(screen.getByRole("button", { name: "stub add agent" }));
    expect(window.location.hash).toBe("#/projects/postmen/agents?add=1");
    expect(container.querySelector(".pj-stub-agents")).toBeTruthy();
  });

  it("opens the composer from the rail without a second new-chat button on mobile", async () => {
    window.location.hash = "#/projects/postmen/chats?new=1";
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    render(<ProjectPage id="postmen" tab="chats" />);
    expect((await screen.findByText("Composer")).getAttribute("data-agent")).toBe("postman-creater");
    expect(screen.queryByRole("button", { name: "New chat in Postmen" })).toBeNull();
  });

  it("opens the new-chat composer for the lead and for an agent picked from the split menu", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s-wait",
        agent: "ui-designer",
        title: "Review the copy",
        status: "waiting_input",
      }),
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByText("NEEDS YOUR ATTENTION 1");

    fireEvent.click(screen.getByRole("button", { name: "New chat" }));
    expect(screen.queryByText("What would you like to work on?")).toBeNull();
    expect(screen.getByText("Composer").getAttribute("data-agent")).toBe("postman-creater");
    expect(screen.getByText("Review the copy")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Choose agent" }));
    expect(await screen.findByRole("menuitem", { name: /postman-creater/ })).toBeTruthy();
    expect(screen.getByText("Lead")).toBeTruthy();
    fireEvent.click(screen.getByRole("menuitem", { name: /qa-engineer/ }));
    expect(screen.getByText("Composer").getAttribute("data-agent")).toBe("qa-engineer");
  });

  it("picks a group chat, opens the New group dialog and routes Add agent to the Agents tab", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const { container } = render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByRole("heading", { level: 1, name: "Postmen" });

    fireEvent.click(screen.getByRole("button", { name: "Choose agent" }));
    const groupItem = await screen.findByRole("menuitem", { name: /Postmen team/ });
    expect(within(groupItem).getByText("2 agents · lead answers first")).toBeTruthy();
    fireEvent.click(groupItem);
    expect(window.location.hash).toBe("#/projects/postmen/chats/postmen-team");

    fireEvent.click(screen.getByRole("button", { name: "Choose agent" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "New group chat…" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("New group chat")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    fireEvent.click(screen.getByRole("button", { name: "Choose agent" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add agent to project…" }));
    expect(window.location.hash).toBe("#/projects/postmen/agents?add=1");
    expect(container.querySelector(".pj-stub-agents")).toBeTruthy();
  });

  it("creates a group from the page menu and opens its chat", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    const created = {
      name: "postmen-team",
      display_name: "Postmen team",
      lead: "postman-creater",
      members: ["postman-creater", "ui-designer"],
      chats: 0,
    };
    vi.mocked(createProjectGroup).mockResolvedValue({
      group: created,
      project: project({ groups: ["postmen-team"] }),
    });

    render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByRole("heading", { level: 1, name: "Postmen" });

    fireEvent.click(screen.getByRole("button", { name: "Choose agent" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "New group chat…" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(
      await within(dialog).findByRole("checkbox", { name: "Include ui-designer" })
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Create group" }));

    await waitFor(() =>
      expect(createProjectGroup).toHaveBeenCalledWith("postmen", {
        display_name: "Postmen team",
        members: ["postman-creater", "ui-designer"],
      })
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(window.location.hash).toBe("#/projects/postmen/chats/postmen-team");
  });

  it("shows the folder-missing banner, disables New chat and relinks the folder", async () => {
    const missing = project({
      folder_info: {
        exists: false,
        git: true,
        branch: "main",
        head: "a1b2c3d",
        agents_md: true,
        project_md: false,
        claude_md: false,
      },
      stats: { chats: 1, needs_you: 0, working: 1, last_active: 0 },
    });
    const fixed = project({
      folder: "/Users/me/Work/postmen",
      stats: { chats: 1, needs_you: 0, working: 1, last_active: 0 },
    });
    vi.mocked(getProject).mockResolvedValue(missing);
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s-work",
        agent: "postman-creater",
        title: "Fix the build",
        status: "running",
      }),
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    vi.mocked(updateProject).mockResolvedValue(fixed);

    render(<ProjectPage id="postmen" tab="chats" />);

    expect(await screen.findByText("Folder not found")).toBeTruthy();
    expect(screen.getByText(/moved or deleted/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "New chat" }).hasAttribute("disabled")).toBe(true);
    expect(await screen.findByText("Paused")).toBeTruthy();
    expect(screen.queryByText("Working")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Relink folder…" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Enter path" }));
    fireEvent.change(within(dialog).getByLabelText("Folder path"), {
      target: { value: "/Users/me/Work/postmen" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Use folder" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("postmen", { folder: "/Users/me/Work/postmen" })
    );
    await waitFor(() => expect(screen.queryByText("Folder not found")).toBeNull());
    expect(screen.getByRole("button", { name: "New chat" }).hasAttribute("disabled")).toBe(false);
    expect(screen.queryByText("Paused")).toBeNull();
  });

  it("removes the project from Lana after confirmation", async () => {
    vi.mocked(getProject).mockResolvedValue(
      project({
        folder_info: {
          exists: false,
          git: false,
          agents_md: false,
          project_md: false,
          claude_md: false,
        },
      })
    );
    vi.mocked(listProjectChats).mockResolvedValue([]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    vi.mocked(removeProject).mockResolvedValue(undefined);

    render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByText("Folder not found");

    fireEvent.click(screen.getByRole("button", { name: "Remove from Lana" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove from Lana" }));

    await waitFor(() => expect(removeProject).toHaveBeenCalledWith("postmen"));
    expect(window.location.hash).toBe("#/projects");
  });

  it("shows the archived banner and restores the project", async () => {
    const archived = project({
      archived_at: 1766100000,
      stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    });
    vi.mocked(getProject).mockResolvedValue(archived);
    vi.mocked(listProjectChats).mockResolvedValue([]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);
    vi.mocked(updateProject).mockResolvedValue(
      project({ stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 } })
    );

    render(<ProjectPage id="postmen" tab="chats" />);

    expect(await screen.findByText("Archived · chats are read-only")).toBeTruthy();
    expect(screen.getByRole("button", { name: "New chat" }).hasAttribute("disabled")).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Restore" }));
    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("postmen", { archived: false })
    );
    await waitFor(() => expect(screen.queryByText("Archived · chats are read-only")).toBeNull());
    expect(screen.getByRole("button", { name: "New chat" }).hasAttribute("disabled")).toBe(false);
  });

  it("switches tabs and updates the hash", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const { container } = render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByRole("heading", { level: 1, name: "Postmen" });

    fireEvent.click(screen.getByRole("tab", { name: "Tasks" }));
    expect(window.location.hash).toBe("#/projects/postmen/tasks");
    expect(container.querySelector(".pj-stub-tasks")?.getAttribute("data-project")).toBe("postmen");
    /* The board needs the width of the summary. */
    expect(screen.queryByText("Summary")).toBeNull();

    fireEvent.click(screen.getByRole("tab", { name: "Files" }));
    expect(window.location.hash).toBe("#/projects/postmen/files");
    expect(container.querySelector(".pj-stub-files")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Instructions" }));
    expect(window.location.hash).toBe("#/projects/postmen/instructions");
    expect(container.querySelector(".pj-stub-instructions")).toBeTruthy();

    const agentsTab = screen.getByRole("tab", { name: /^Agents/ });
    fireEvent.click(agentsTab);
    expect(window.location.hash).toBe("#/projects/postmen/agents");
    expect(container.querySelector(".pj-stub-agents")).toBeTruthy();
    expect(within(agentsTab).getByText("3")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Settings" }));
    expect(window.location.hash).toBe("#/projects/postmen/settings");
    expect(container.querySelector(".pj-stub-settings")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: /^Chats/ }));
    expect(window.location.hash).toBe("#/projects/postmen/chats");
    expect(await screen.findByText("RECENT")).toBeTruthy();
  });

  it("redirects a missing project to the not-found state", async () => {
    vi.mocked(getProject).mockRejectedValue(
      new ApiError(404, "project_not_found", "Project not found.")
    );

    render(<ProjectPage id="ghost" tab="chats" />);

    expect(await screen.findByText("Project not found")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to projects" }).getAttribute("href")).toBe(
      "#/projects"
    );
  });

  it("renders the project chat view as the full page body for an agent route", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    render(<ProjectPage id="postmen" tab="chats" agent="postman-creater" session="s9" />);

    const view = await waitFor(() => {
      const node = document.querySelector(".pj-stub-chat");
      expect(node).toBeTruthy();
      return node;
    });
    expect(view?.getAttribute("data-agent")).toBe("postman-creater");
    expect(view?.getAttribute("data-session")).toBe("s9");
    expect(screen.queryByRole("heading", { level: 1, name: "Postmen" })).toBeNull();
    expect(screen.queryByRole("tablist", { name: "Project sections" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Open in Workbench" })).toBeNull();
    expect(screen.queryByRole("button", { name: "New chat" })).toBeNull();
    expect(document.querySelector(".project-page")?.className).toContain("is-chat");
  });

  it("publishes the project and chat title for the topbar crumb on a chat route", async () => {
    const seen: { id: string; name: string }[] = [];
    const listener = (event: Event) => {
      seen.push((event as CustomEvent<{ id: string; name: string }>).detail);
    };
    window.addEventListener("lana:project-crumb", listener);
    try {
      vi.mocked(getProject).mockResolvedValue(project());
      vi.mocked(listProjectChats).mockResolvedValue([
        chat({
          session_id: "s9",
          agent: "ui-designer",
          title: "Review the copy",
        }),
      ]);
      vi.mocked(listProjectAttachments).mockResolvedValue([]);

      render(<ProjectPage id="postmen" tab="chats" agent="ui-designer" session="s9" />);
      await waitFor(() =>
        expect(seen).toContainEqual({ id: "postmen", name: "Postmen / Review the copy" })
      );
    } finally {
      window.removeEventListener("lana:project-crumb", listener);
    }
  });

  it("avoids repeating the room header in the crumb for an untitled group chat", async () => {
    const seen: { id: string; name: string }[] = [];
    const listener = (event: Event) => {
      seen.push((event as CustomEvent<{ id: string; name: string }>).detail);
    };
    window.addEventListener("lana:project-crumb", listener);
    try {
      vi.mocked(getProject).mockResolvedValue(project({ groups: ["postmen-team"] }));
      vi.mocked(listProjectChats).mockResolvedValue([
        chat({
          session_id: "s9",
          agent: "postmen-team",
          title: "",
        }),
      ]);
      vi.mocked(listProjectAttachments).mockResolvedValue([]);

      render(<ProjectPage id="postmen" tab="chats" agent="postmen-team" session="s9" />);
      await waitFor(() =>
        expect(seen).toContainEqual({ id: "postmen", name: "Postmen" })
      );
    } finally {
      window.removeEventListener("lana:project-crumb", listener);
    }
  });

  it("shows the chat preview and puts the time on the right of the row", async () => {
    const now = Math.floor(Date.now() / 1000);
    const previewChat = {
      ...chat({
        session_id: "s-done",
        agent: "ui-designer",
        title: "Plan the launch",
        status: "done",
        updated_at: now - 120,
      }),
      preview: "Draft the launch checklist",
    };
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([
      previewChat,
      chat({
        session_id: "s-work",
        agent: "postman-creater",
        title: "Build the landing page",
        status: "running",
        updated_at: now - 300,
      }),
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const { container } = render(<ProjectPage id="postmen" tab="chats" />);

    expect(await screen.findByText("Plan the launch")).toBeTruthy();
    const recent = container.querySelector(".pj-page-chat-row.is-recent") as HTMLElement;
    expect(recent.querySelector(".pj-chat-sub")?.textContent).toBe(
      "ui-designer · Draft the launch checklist"
    );
    expect(recent.querySelector(".pj-chat-time")).toBeTruthy();
    const working = container.querySelector(".pj-page-chat-row.is-working") as HTMLElement;
    expect(working.querySelector(".pj-working-chip")?.textContent).toBe("Working");
    expect(working.querySelector(".pj-chat-time")).toBeTruthy();
  });

  it("renders the phone compact bar, its menu and the sticky new-chat bar", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByRole("heading", { level: 1, name: "Postmen" });

    const back = screen.getByRole("link", { name: "Back to projects" });
    expect(back.getAttribute("href")).toBe("#/projects");

    const phoneBar = document.querySelector(".pj-phone-bar") as HTMLElement;
    expect(within(phoneBar).getByText("Postmen")).toBeTruthy();

    const newBar = document.querySelector(".pj-phone-newbar") as HTMLElement;
    const newChat = within(newBar).getByRole("button", { name: "New chat in Postmen" });
    fireEvent.click(newChat);
    expect((await screen.findByText("Composer")).getAttribute("data-agent")).toBe("postman-creater");
    fireEvent.click(screen.getByRole("tab", { name: /^Chats/ }));

    fireEvent.click(screen.getByRole("button", { name: "Project actions" }));
    const workbench = await screen.findByRole("menuitem", { name: "Open in Workbench" });
    fireEvent.click(workbench);
    expect(window.location.hash).toBe(
      "#/workbench?dir=" + encodeURIComponent("/Users/me/Code/postmen")
    );

    fireEvent.click(screen.getByRole("button", { name: "Project actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Settings" }));
    expect(window.location.hash).toBe("#/projects/postmen/settings");
  });

  it("publishes the loaded project name for the topbar crumb", async () => {
    const seen: { id: string; name: string }[] = [];
    const listener = (event: Event) => {
      seen.push((event as CustomEvent<{ id: string; name: string }>).detail);
    };
    window.addEventListener("lana:project-crumb", listener);
    try {
      vi.mocked(getProject).mockResolvedValue(project({ id: "landing", name: "Landing" }));
      vi.mocked(listProjectChats).mockResolvedValue([]);
      vi.mocked(listProjectAttachments).mockResolvedValue([]);

      const view = render(<ProjectPage id="landing" tab="chats" />);
      expect(await screen.findByRole("heading", { level: 1, name: "Landing" })).toBeTruthy();
      await waitFor(() =>
        expect(seen).toContainEqual({ id: "landing", name: "Landing" })
      );
      view.unmount();
      expect(seen[seen.length - 1]).toEqual({ id: "landing", name: "" });
    } finally {
      window.removeEventListener("lana:project-crumb", listener);
    }
  });

  it("remembers the collapsed summary in localStorage", async () => {
    vi.mocked(getProject).mockResolvedValue(project());
    vi.mocked(listProjectChats).mockResolvedValue([chat()]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const first = render(<ProjectPage id="postmen" tab="chats" />);
    await screen.findByText("Summary");
    expect(screen.getByText("Folder")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Hide summary" }));
    expect(screen.queryByText("Folder")).toBeNull();
    expect(window.localStorage.getItem("lana.projects.summaryCollapsed")).toBe("1");
    first.unmount();

    render(<ProjectPage id="postmen" tab="chats" />);
    expect(await screen.findByRole("button", { name: "Show summary" })).toBeTruthy();
    expect(screen.queryByText("Folder")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Show summary" }));
    expect(screen.getByText("Folder")).toBeTruthy();
  });

  it("shows group chat rows with the group display name and member avatars", async () => {
    vi.mocked(getProject).mockResolvedValue(
      project({ groups: ["landing-team"] })
    );
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s-group",
        agent: "landing-team",
        title: "",
        status: "done",
      }),
    ]);
    vi.mocked(listProjectGroups).mockResolvedValue([
      {
        name: "landing-team",
        display_name: "Landing team",
        lead: "postman-creater",
        members: ["postman-creater", "ui-designer"],
        chats: 1,
      },
    ]);
    vi.mocked(listProjectAttachments).mockResolvedValue([]);

    const { container } = render(<ProjectPage id="postmen" tab="chats" />);

    expect((await screen.findAllByText("Landing team")).length).toBeGreaterThan(0);
    expect(screen.queryByText("Untitled chat")).toBeNull();
    const row = container.querySelector(".pj-page-chat-row .pj-chat-hit");
    expect(row?.textContent?.match(/Landing team/g)).toHaveLength(1);
    expect(row?.querySelector(".pj-chat-sub")?.textContent).toContain("ui-designer");
    expect(row?.textContent).not.toContain("landing-team");
    expect(row?.querySelector(".avs")).not.toBeNull();
  });
});
