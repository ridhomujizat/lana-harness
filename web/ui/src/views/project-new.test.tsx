import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    createProject: vi.fn(),
    getFolderInfo: vi.fn(),
    listFolderCandidates: vi.fn(),
  };
});
vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});
vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return { ...actual, listWorkbenchFolders: vi.fn() };
});

import {
  createProject,
  getFolderInfo,
  listFolderCandidates,
} from "../api/projects";
import type { FolderInfo, Project, ProjectChat } from "../api/projects";
import { listAgents } from "../api/agents";
import type { Agent } from "../api/agents";
import { listWorkbenchFolders } from "../api/workbench";
import { NewProjectDialog } from "./project-new";

function agent(overrides: Partial<Agent> = {}): Agent {
  return {
    name: "lana",
    kind: "agent",
    title: "",
    color: "brand",
    model: null,
    policy: "ask",
    skills: [],
    mcp: [],
    mcp_status: [],
    description: "",
    default: false,
    provider: "deepseek",
    permission: "ask",
    workspace: "",
    disabled_tools: [],
    tools_count: 0,
    sessions_count: 0,
    last_active_at: null,
    ...overrides,
  };
}

function folderInfo(overrides: Partial<FolderInfo> = {}): FolderInfo {
  return {
    exists: true,
    git: false,
    agents_md: false,
    project_md: false,
    claude_md: false,
    ...overrides,
  };
}

function chat(overrides: Partial<ProjectChat> = {}): ProjectChat {
  return {
    session_id: "s1",
    agent: "lana",
    title: "Outline",
    status: "done",
    updated_at: 1766130000,
    created_at: 1766120000,
    ...overrides,
  };
}

function createdProject(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Lana Projects/postmen",
    linked: false,
    lead: "lana",
    members: [],
    groups: [],
    instructions: { source: "folder" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1,
    updated_at: 1,
    folder_info: folderInfo(),
    attach_root: "/Users/me/.lana/projects/postmen",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    ...overrides,
  };
}

beforeEach(() => {
  window.location.hash = "#/projects";
  /* jsdom has no modal dialog implementation. */
  HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
    this.open = false;
  };
  vi.mocked(listAgents).mockResolvedValue({
    agents: [
      agent({ name: "lana", display_name: "Lana", default: true }),
      agent({ name: "coder", display_name: "Coder", title: "Coding" }),
    ],
  });
  vi.mocked(getFolderInfo).mockResolvedValue(folderInfo());
  vi.mocked(listFolderCandidates).mockResolvedValue([]);
  vi.mocked(createProject).mockResolvedValue(createdProject());
  vi.mocked(listWorkbenchFolders).mockResolvedValue({
    path: "/Users/me",
    display: "~",
    parent: "",
    entries: [],
  });
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("NewProjectDialog create", () => {
  it("creates with only the name and sends the defaults", async () => {
    const onClose = vi.fn();
    const onCreated = vi.fn();
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={onClose}
        onCreated={onCreated}
      />
    );

    expect(screen.getByText("Only the name is required.")).toBeTruthy();
    const createButton = screen.getByRole("button", {
      name: "Create project",
    }) as HTMLButtonElement;
    expect(createButton.disabled).toBe(true);

    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Postmen" },
    });
    expect(screen.getByText("~/Lana Projects/postmen")).toBeTruthy();
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Lana")
    );

    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith({
        mode: "create",
        name: "Postmen",
        icon: "folder",
        color: "gray",
        lead: "lana",
      })
    );
    await waitFor(() =>
      expect(onCreated).toHaveBeenCalledWith(
        expect.objectContaining({ id: "postmen" })
      )
    );
    expect(onClose).toHaveBeenCalled();
  });

  it("picks an icon and color from the name field popover", async () => {
    vi.mocked(createProject).mockResolvedValue(
      createdProject({ icon: "rocket", color: "blue" })
    );
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.click(
      screen.getByRole("button", { name: "Change icon and color" })
    );
    fireEvent.click(await screen.findByRole("button", { name: "rocket" }));
    fireEvent.click(screen.getByRole("button", { name: "blue" }));
    expect(
      screen.getByText(
        "Optional. Pick anything that helps you spot the project."
      )
    ).toBeTruthy();

    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Postmen" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: "create",
          name: "Postmen",
          icon: "rocket",
          color: "blue",
        })
      )
    );
  });

  it("lets the owner change the parent location with the folder picker", async () => {
    vi.mocked(listWorkbenchFolders).mockImplementation(async (path) => {
      if (path === "/Users/me/projects" || path === "~/projects") {
        return {
          path: "/Users/me/projects",
          display: "~/projects",
          parent: "/Users/me",
          entries: [],
        };
      }
      return {
        path: "/Users/me",
        display: "~",
        parent: "",
        entries: [{ name: "projects", path: "/Users/me/projects", git: false }],
      };
    });
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Postmen" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    expect(
      screen.getByRole("dialog", { name: "Choose a working folder" })
    ).toBeTruthy();
    fireEvent.click(
      await screen.findByRole("button", { name: "projects" })
    );
    await screen.findByText("~/projects");
    fireEvent.click(screen.getByRole("button", { name: "Use folder" }));
    expect(screen.getByText("~/projects/postmen")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: "create",
          name: "Postmen",
          folder: "~/projects/postmen",
        })
      )
    );
  });
});

describe("NewProjectDialog link", () => {
  it("shows folder facts, picks chats and links with the chosen session ids", async () => {
    const onCreated = vi.fn();
    vi.mocked(getFolderInfo).mockResolvedValue(
      folderInfo({
        git: true,
        branch: "main",
        agents_md: true,
        project_md: false,
      })
    );
    vi.mocked(listFolderCandidates).mockResolvedValue([
      chat({ session_id: "s1", title: "Outline", agent: "lana" }),
      chat({ session_id: "s2", title: "Draft", agent: "coder" }),
    ]);
    render(
      <NewProjectDialog
        open
        initialMode="link"
        onClose={() => {}}
        onCreated={onCreated}
      />
    );

    expect(
      screen.getByRole("tab", { name: "Use existing folder" }).getAttribute(
        "aria-selected"
      )
    ).toBe("true");

    fireEvent.change(screen.getByLabelText("Folder"), {
      target: { value: "/Users/me/thesis" },
    });
    expect(
      (screen.getByLabelText("Project name") as HTMLInputElement).value
    ).toBe("thesis");
    expect(screen.getByText("from the folder name")).toBeTruthy();
    expect(vi.mocked(getFolderInfo)).toHaveBeenCalledWith("/Users/me/thesis");

    expect(await screen.findByText("Found in this folder")).toBeTruthy();
    expect(screen.getByText(".git")).toBeTruthy();
    expect(screen.getByText("· main")).toBeTruthy();
    expect(screen.getByText("AGENTS.md")).toBeTruthy();
    expect(screen.queryByText("Use as instructions")).toBeNull();
    expect(
      screen.queryByRole("checkbox", { name: "Use as instructions" })
    ).toBeNull();
    expect(
      screen.getByText(
        "Linking doesn't change this folder. Lana keeps its own data in ~/.lana/projects."
      )
    ).toBeTruthy();

    expect(
      await screen.findByText(
        "2 earlier chats worked in this folder · None are added unless you pick them."
      )
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Choose chats…" }));
    const picker = screen.getByRole("dialog", { name: "Choose chats" });
    const first = within(picker).getByRole("checkbox", {
      name: "Outline",
    }) as HTMLInputElement;
    const second = within(picker).getByRole("checkbox", {
      name: "Draft",
    }) as HTMLInputElement;
    expect(first.checked).toBe(false);
    expect(second.checked).toBe(false);
    expect(within(picker).getByText("0 selected")).toBeTruthy();

    fireEvent.click(first);
    expect(within(picker).getByText("1 selected")).toBeTruthy();
    fireEvent.click(within(picker).getByRole("button", { name: "Select all" }));
    expect(within(picker).getByText("2 selected")).toBeTruthy();
    fireEvent.click(within(picker).getByRole("button", { name: "Add 2 chats" }));
    expect(screen.queryByRole("dialog", { name: "Choose chats" })).toBeNull();

    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Lana")
    );
    fireEvent.click(screen.getByRole("button", { name: "Link project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: "link",
          name: "thesis",
          folder: "/Users/me/thesis",
          sessions: ["s1", "s2"],
          lead: "lana",
        })
      )
    );
    expect(vi.mocked(createProject).mock.calls[0]?.[0]).not.toHaveProperty(
      "instructions"
    );
    await waitFor(() =>
      expect(onCreated).toHaveBeenCalledWith(
        expect.objectContaining({ id: "postmen" })
      )
    );
  });

  it("shows found files as plain facts and sends no instructions", async () => {
    vi.mocked(getFolderInfo).mockResolvedValue(
      folderInfo({ agents_md: true, project_md: true })
    );
    render(
      <NewProjectDialog
        open
        initialMode="link"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.change(screen.getByLabelText("Folder"), {
      target: { value: "/Users/me/thesis" },
    });
    await screen.findByText("Found in this folder");
    expect(screen.getByText("AGENTS.md")).toBeTruthy();
    expect(screen.getByText("PROJECT.md")).toBeTruthy();
    expect(screen.queryByText("Use as instructions")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Link project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith(
        expect.objectContaining({
          mode: "link",
          name: "thesis",
          folder: "/Users/me/thesis",
          sessions: [],
        })
      )
    );
    expect(vi.mocked(createProject).mock.calls[0]?.[0]).not.toHaveProperty(
      "instructions"
    );
  });

  it("shows advanced options without an instructions editor", async () => {
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.click(screen.getByRole("button", { name: "Advanced options" }));
    expect(screen.getByLabelText("Description")).toBeTruthy();
    expect(screen.queryByLabelText("Instructions")).toBeNull();
    expect(screen.queryByText("Write them in Lana")).toBeNull();

    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Postmen" },
    });
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Lana")
    );
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith({
        mode: "create",
        name: "Postmen",
        icon: "folder",
        color: "gray",
        lead: "lana",
      })
    );
    expect(vi.mocked(createProject).mock.calls[0]?.[0]).not.toHaveProperty(
      "instructions"
    );
  });

  it("shows taken_by inline and disables linking", async () => {
    vi.mocked(getFolderInfo).mockResolvedValue(
      folderInfo({ git: true, branch: "main", taken_by: "postmen" })
    );
    render(
      <NewProjectDialog
        open
        initialMode="link"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.change(screen.getByLabelText("Folder"), {
      target: { value: "/Users/me/postmen" },
    });
    expect(await screen.findByText("Already linked to postmen")).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Link project" }) as HTMLButtonElement)
        .disabled
    ).toBe(true);
  });

  it("shows API errors inline with friendly text", async () => {
    vi.mocked(createProject).mockRejectedValue(
      new ApiError(409, "folder_exists", "folder exists")
    );
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );

    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Postmen" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    expect((await screen.findByRole("alert")).textContent).toMatch(
      /already exists/i
    );
    expect(
      (screen.getByRole("button", { name: "Create project" }) as HTMLButtonElement)
        .disabled
    ).toBe(false);

    vi.mocked(createProject).mockRejectedValue(
      new ApiError(404, "folder_not_found", "missing")
    );
    fireEvent.click(screen.getByRole("tab", { name: "Use existing folder" }));
    fireEvent.change(screen.getByLabelText("Folder"), {
      target: { value: "/Users/me/ghost" },
    });
    fireEvent.change(screen.getByLabelText("Project name"), {
      target: { value: "Ghost" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Link project" }));
    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toMatch(
        /doesn't exist/i
      )
    );
  });
});

describe("NewProjectDialog default lead (Spec 94)", () => {
  it("prefers the default agent flag, then lana, then the first agent", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [
        agent({ name: "alpha", display_name: "Alpha" }),
        agent({ name: "lana", display_name: "Lana" }),
      ],
    });
    const first = render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Lana")
    );
    first.unmount();

    vi.mocked(listAgents).mockResolvedValue({
      agents: [
        agent({ name: "lana", display_name: "Lana" }),
        agent({ name: "coder", display_name: "Coder", default: true }),
      ],
    });
    const second = render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Coder")
    );
    second.unmount();

    vi.mocked(listAgents).mockResolvedValue({
      agents: [
        agent({ name: "alpha", display_name: "Alpha" }),
        agent({ name: "beta", display_name: "Beta" }),
      ],
    });
    render(
      <NewProjectDialog
        open
        initialMode="create"
        onClose={() => {}}
        onCreated={() => {}}
      />
    );
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Lead agent" }).textContent
      ).toContain("Alpha")
    );
  });
});
