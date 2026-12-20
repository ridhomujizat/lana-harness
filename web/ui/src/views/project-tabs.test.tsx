import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import type { Agent } from "../api/agents";
import type { Project, ProjectChat } from "../api/projects";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    getProjectInstructions: vi.fn(),
    saveProjectInstructions: vi.fn(),
    listProjectAttachments: vi.fn(),
    listProjectChats: vi.fn(),
    listProjectGroups: vi.fn(),
    createProjectGroup: vi.fn(),
    removeProjectGroup: vi.fn(),
    updateProject: vi.fn(),
    removeProject: vi.fn(),
    projectAttachmentURL: vi.fn(),
  };
});

vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});

vi.mock("../api/workbench-git", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-git")>();
  const readPlainFile = vi.fn();
  return {
    ...actual,
    getGitStatus: vi.fn(),
    getGitTree: vi.fn(),
    listFolder: vi.fn(),
    readPlainFile,
    readTextFile: async (path: string) => {
      const content = await readPlainFile(path);
      if (content.size > 262144) throw new Error("too large");
      if ("text" in content && typeof content.text === "string") return content.text;
      if ("raw_url" in content && content.raw_url) {
        const res = await fetch(content.raw_url, { credentials: "same-origin" });
        if (!res.ok) throw new Error("not text");
        return res.text();
      }
      throw new Error("not text");
    },
  };
});

vi.mock("../api/turns", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/turns")>();
  return { ...actual, cancelTurn: vi.fn() };
});

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return { ...actual, listWorkbenchFolders: vi.fn() };
});

vi.mock("./workbench-files", () => ({
  FilesTab: (props: {
    worktree: string;
    selected: string | null;
    onSelect: (path: string | null) => void;
  }) => (
    <div
      data-testid="files-tab"
      data-worktree={props.worktree}
      data-selected={props.selected ?? ""}
    >
      <button type="button" onClick={() => props.onSelect("src/app.ts")}>
        pick file
      </button>
    </div>
  ),
}));

vi.mock("./workbench-root", () => ({
  RootFilesTab: (props: {
    root: { path: string; name: string; repos: number };
    selected: string | null;
    onSelect: (path: string | null) => void;
  }) => (
    <div
      data-testid="root-files-tab"
      data-path={props.root.path}
      data-name={props.root.name}
      data-repos={String(props.root.repos)}
      data-selected={props.selected ?? ""}
    >
      <button type="button" onClick={() => props.onSelect("/plain/file.txt")}>
        pick root file
      </button>
    </div>
  ),
}));

import { listAgents } from "../api/agents";
import { ApiError } from "../api/client";
import {
  createProjectGroup,
  getProjectInstructions,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  projectAttachmentURL,
  removeProject,
  removeProjectGroup,
  saveProjectInstructions,
  updateProject,
} from "../api/projects";
import type { ProjectInstructionsFile } from "../api/projects";
import { cancelTurn } from "../api/turns";
import { listWorkbenchFolders } from "../api/workbench";
import { getGitStatus, getGitTree, listFolder, readPlainFile } from "../api/workbench-git";
import { ToastProvider } from "../ui/gr8r";
import {
  ProjectAgentsTab,
  ProjectFilesTab,
  ProjectInstructionsTab,
  ProjectSettingsTab,
} from "./project-tabs";

function agent(name: string, overrides: Partial<Agent> = {}): Agent {
  return {
    name,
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
    provider: "",
    permission: "ask",
    workspace: "",
    disabled_tools: [],
    tools_count: 0,
    sessions_count: 0,
    last_active_at: null,
    ...overrides,
  };
}

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "p1",
    name: "Postmen",
    description: "",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Postmen",
    linked: true,
    lead: "postman",
    members: ["ui-designer", "qa-engineer"],
    groups: [],
    instructions: { source: "folder", text: "", notes: "" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1766000000,
    updated_at: 1766100000,
    folder_info: {
      exists: true,
      git: true,
      git_root: "/Users/me/Postmen",
      branch: "main",
      head: "abc1234",
      agents_md: true,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/p1",
    stats: { chats: 3, needs_you: 0, working: 0, last_active: 1766130000 },
    ...overrides,
  };
}

function chat(overrides: Partial<ProjectChat> & { session_id: string; agent: string }): ProjectChat {
  return {
    title: "Chat",
    status: "completed",
    updated_at: 1766120000,
    created_at: 1766110000,
    ...overrides,
  };
}

const agents = [
  agent("postman", { color: "brand" }),
  agent("ui-designer", { color: "blue" }),
  agent("qa-engineer", { color: "success" }),
  agent("newbie"),
  agent("writer", { display_name: "Writer" }),
];

function renderSettings(p: Project) {
  const onChange = vi.fn();
  const view = render(
    <ToastProvider>
      <ProjectSettingsTab project={p} onChange={onChange} />
    </ToastProvider>
  );
  return { onChange, view };
}

beforeEach(() => {
  /* jsdom has no modal dialog implementation; showModal only needs to set open here. */
  HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
    this.open = false;
  };
  vi.mocked(listProjectAttachments).mockReset();
  vi.mocked(listProjectChats).mockReset();
  vi.mocked(listProjectGroups).mockReset();
  vi.mocked(createProjectGroup).mockReset();
  vi.mocked(removeProjectGroup).mockReset();
  vi.mocked(getProjectInstructions).mockReset();
  vi.mocked(saveProjectInstructions).mockReset();
  vi.mocked(listProjectAttachments).mockResolvedValue([]);
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(listProjectGroups).mockResolvedValue([]);
  vi.mocked(removeProjectGroup).mockResolvedValue(undefined);
  vi.mocked(listAgents).mockResolvedValue({ agents: [] });
  vi.mocked(projectAttachmentURL).mockImplementation(
    (id, path) => "/v1/projects/" + id + "/attachments/" + path
  );
  vi.mocked(updateProject).mockImplementation(async (_id, patch) => {
    const next = project({ ...(patch as Partial<Project>) });
    if (patch.archived === true) next.archived_at = 1766200000;
    if (patch.archived === false) delete next.archived_at;
    return next;
  });
  vi.mocked(removeProject).mockResolvedValue(undefined);
  vi.mocked(cancelTurn).mockResolvedValue({ turn: "t1" });
  vi.mocked(getGitStatus).mockResolvedValue({
    worktree: "/Users/me/Postmen",
    branch: "main",
    ahead: 0,
    behind: 0,
    scope: "uncommitted",
    files: [],
    totals: { files: 0, add: 0, del: 0 },
  });
  vi.mocked(getGitTree).mockResolvedValue({ dir: "", truncated: false, entries: [] });
  vi.mocked(listFolder).mockResolvedValue({ dir: "/", entries: [], truncated: false });
  vi.mocked(readPlainFile).mockResolvedValue({
    path: "",
    kind: "text",
    size: 0,
    lines: 0,
    language: "markdown",
    text: "",
  });
  vi.mocked(listWorkbenchFolders).mockResolvedValue({
    path: "~",
    display: "Home",
    parent: "",
    entries: [],
  });
  window.location.hash = "";
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  window.location.hash = "";
});

/* ------------------------------------------------------------------ */
/* Files                                                              */
/* ------------------------------------------------------------------ */

describe("ProjectFilesTab", () => {
  it("uses FilesTab rooted at the project folder when it is the git root", () => {
    render(<ProjectFilesTab project={project()} onChange={vi.fn()} />);
    const tree = screen.getByTestId("files-tab");
    expect(tree.getAttribute("data-worktree")).toBe("/Users/me/Postmen");
    expect(screen.queryByTestId("root-files-tab")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "pick file" }));
    expect(screen.getByTestId("files-tab").getAttribute("data-selected")).toBe("src/app.ts");
    expect(
      screen.getByText(
        "Same Files component as Workbench. Attachments sent in this project's chats show at the bottom of the tree."
      )
    ).toBeTruthy();
  });

  it("uses the repo root as the worktree when the project folder is inside a repo", () => {
    const p = project({
      folder: "/Users/me/Postmen/app",
      folder_info: {
        exists: true,
        git: true,
        git_root: "/Users/me/Postmen",
        agents_md: false,
        project_md: false,
        claude_md: false,
      },
    });
    render(<ProjectFilesTab project={p} onChange={vi.fn()} />);
    expect(screen.getByTestId("files-tab").getAttribute("data-worktree")).toBe("/Users/me/Postmen");
  });

  it("uses RootFilesTab for a folder that is not a git repo", () => {
    const p = project({
      folder: "/Users/me/Plain",
      folder_info: {
        exists: true,
        git: false,
        agents_md: false,
        project_md: false,
        claude_md: false,
      },
    });
    render(<ProjectFilesTab project={p} onChange={vi.fn()} />);
    const tree = screen.getByTestId("root-files-tab");
    expect(tree.getAttribute("data-path")).toBe("/Users/me/Plain");
    expect(tree.getAttribute("data-name")).toBe("Plain");
    expect(tree.getAttribute("data-repos")).toBe("0");
    expect(screen.queryByTestId("files-tab")).toBeNull();
  });

  it("lists project attachments in the collapsible group and links them", async () => {
    vi.mocked(listProjectAttachments).mockResolvedValue([
      {
        path: "attachments/2026-12-19/report.pdf",
        name: "report.pdf",
        size: 2048,
        mod_time: 1766130000,
      },
      {
        path: "attachments/2026-12-19/shot.png",
        name: "shot.png",
        size: 512,
        mod_time: 1766130000,
      },
    ]);
    render(<ProjectFilesTab project={project()} onChange={vi.fn()} />);
    const head = await screen.findByRole("button", { name: /Attachments · 2/ });
    expect(listProjectAttachments).toHaveBeenCalledWith("p1");
    fireEvent.click(head);
    const link = screen.getByRole("link", { name: /report\.pdf/ });
    expect(link.getAttribute("href")).toBe(
      "/v1/projects/p1/attachments/attachments/2026-12-19/report.pdf"
    );
    expect(link.getAttribute("target")).toBe("_blank");
    expect(screen.getByText("2 KB")).toBeTruthy();
    expect(screen.getByText("shot.png")).toBeTruthy();
    expect(screen.getByText("512 B")).toBeTruthy();
  });
});

/* ------------------------------------------------------------------ */
/* Instructions                                                       */
/* ------------------------------------------------------------------ */

function instructionsFile(
  overrides: Partial<ProjectInstructionsFile> = {}
): ProjectInstructionsFile {
  return {
    file: "AGENTS.md",
    exists: true,
    text: "# Project guide",
    size: 15,
    mod_time: 1766130000,
    ...overrides,
  };
}

describe("ProjectInstructionsTab", () => {
  it("shows the instruction file read-only with an Edit button and no Workbench links", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(instructionsFile());
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);
    expect(
      screen.getByText("Agents read this file at the start of every chat.")
    ).toBeTruthy();
    expect(screen.getByText("Postmen/AGENTS.md")).toBeTruthy();
    expect(await screen.findByText("# Project guide")).toBeTruthy();
    expect(getProjectInstructions).toHaveBeenCalledWith("p1");
    expect(screen.getByRole("button", { name: "Edit" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Open" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Open folder" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.queryByText("Source")).toBeNull();
    expect(screen.queryByText("Extra notes")).toBeNull();
    expect(updateProject).not.toHaveBeenCalled();
  });

  it("edits in place and saves with the loaded mod time", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(instructionsFile());
    vi.mocked(saveProjectInstructions).mockResolvedValue(
      instructionsFile({ text: "# Updated", size: 9, mod_time: 1766130100 })
    );
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);
    await screen.findByText("# Project guide");

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    const box = screen.getByRole("textbox") as HTMLTextAreaElement;
    expect(box.value).toBe("# Project guide");
    expect(screen.getByText("Saved to Postmen/AGENTS.md")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeTruthy();

    fireEvent.change(box, { target: { value: "# Updated" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(saveProjectInstructions).toHaveBeenCalledWith("p1", {
        file: "AGENTS.md",
        text: "# Updated",
        expected_mod_time: 1766130000,
        expected_sha256: undefined,
        expected_exists: true,
      })
    );
    expect(await screen.findByText("# Updated")).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("creates AGENTS.md when the folder has no instruction file", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(
      instructionsFile({ exists: false, text: "", size: 0, mod_time: 0 })
    );
    vi.mocked(saveProjectInstructions).mockResolvedValue(
      instructionsFile({ text: "# New", size: 5, mod_time: 1766130200 })
    );
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);

    expect(await screen.findByText("No AGENTS.md in this folder yet.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Create AGENTS.md" }));
    const box = screen.getByRole("textbox") as HTMLTextAreaElement;
    expect(box.value).toBe("");

    fireEvent.change(box, { target: { value: "# New" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(saveProjectInstructions).toHaveBeenCalledWith("p1", {
        file: "AGENTS.md",
        text: "# New",
        expected_mod_time: 0,
        expected_sha256: undefined,
        expected_exists: false,
      })
    );
    expect(await screen.findByText("# New")).toBeTruthy();
  });

  it("shows the stale file message with a Reload button", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(instructionsFile());
    vi.mocked(saveProjectInstructions).mockRejectedValue(
      new ApiError(409, "stale_file", "file changed on disk")
    );
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);
    await screen.findByText("# Project guide");

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "# Mine" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(
      await screen.findByText("The file changed on disk. Reload it?")
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reload" })).toBeTruthy();
    expect(screen.getByRole("textbox")).toBeTruthy();
  });

  it("shows other save errors inline", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(instructionsFile());
    vi.mocked(saveProjectInstructions).mockRejectedValue(
      new ApiError(413, "too_large", "instructions file is larger than 256 KB")
    );
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);
    await screen.findByText("# Project guide");

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "# Big" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(
      await screen.findByText("instructions file is larger than 256 KB")
    ).toBeTruthy();
    expect(screen.queryByText("The file changed on disk. Reload it?")).toBeNull();
  });

  it("saves with Cmd/Ctrl+S and cancels with Escape, confirming when dirty", async () => {
    vi.mocked(getProjectInstructions).mockResolvedValue(instructionsFile());
    vi.mocked(saveProjectInstructions).mockResolvedValue(
      instructionsFile({ text: "# Via key", size: 8, mod_time: 1766130300 })
    );
    render(<ProjectInstructionsTab project={project()} onChange={vi.fn()} />);
    await screen.findByText("# Project guide");

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "# Via key" } });
    fireEvent.keyDown(window, { key: "s", ctrlKey: true });
    await waitFor(() =>
      expect(saveProjectInstructions).toHaveBeenCalledWith("p1", {
        file: "AGENTS.md",
        text: "# Via key",
        expected_mod_time: 1766130000,
        expected_sha256: undefined,
        expected_exists: true,
      })
    );
    expect(await screen.findByText("# Via key")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("textbox")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "# Dirty" } });
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    try {
      fireEvent.keyDown(window, { key: "Escape" });
      expect(confirm).toHaveBeenCalled();
      expect(screen.getByRole("textbox")).toBeTruthy();
      confirm.mockReturnValue(true);
      fireEvent.keyDown(window, { key: "Escape" });
      expect(screen.queryByRole("textbox")).toBeNull();
    } finally {
      confirm.mockRestore();
    }
  });
});

/* ------------------------------------------------------------------ */
/* Agents                                                             */
/* ------------------------------------------------------------------ */

describe("ProjectAgentsTab", () => {
  it("shows roles, activity, status chips and Chat links", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "s1", agent: "postman", title: "Fix leak", status: "running" }),
      chat({ session_id: "done", agent: "ui-designer", title: "Later", status: "completed", updated_at: Date.now() }),
      chat({
        session_id: "s2",
        agent: "ui-designer",
        title: "Redesign",
        status: "waiting_input",
      }),
      chat({
        session_id: "s3",
        agent: "qa-engineer",
        title: "Tests",
        status: "completed",
        updated_at: Math.floor(Date.now() / 1000) - 300,
      }),
    ]);
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);

    expect(await screen.findByText("Fix leak")).toBeTruthy();
    expect(screen.getByText("Redesign")).toBeTruthy();
    expect(screen.getByText(/^Tests · /)).toBeTruthy();
    expect(screen.getByText("Lead")).toBeTruthy();
    expect(screen.getAllByText("Member")).toHaveLength(2);
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText("Needs you")).toBeTruthy();
    expect(screen.getByText("Idle")).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Redesign" }).getAttribute("href")
    ).toBe("#/projects/p1/chats/ui-designer?session=s2");

    const links = screen.getAllByRole("link", { name: "Chat" });
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      "#/projects/p1/chats/postman",
      "#/projects/p1/chats/ui-designer",
      "#/projects/p1/chats/qa-engineer",
    ]);
  });

  it("keeps the status chip, Chat and more actions in one right-side group", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "s1", agent: "postman", title: "Fix leak", status: "running" }),
    ]);
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);

    const activity = await screen.findByText("Fix leak");
    const row = activity.closest("li.pt-agent-row") as HTMLElement;
    expect(row).toBeTruthy();

    const title = row.querySelector(".pt-agent-title") as HTMLElement;
    expect(title).toBeTruthy();
    expect(within(title).queryByText("Working")).toBeNull();

    const actions = row.querySelector(".pt-agent-actions") as HTMLElement;
    expect(actions).toBeTruthy();
    expect(within(actions).getByText("Working")).toBeTruthy();
    expect(within(actions).getByRole("link", { name: "Chat" })).toBeTruthy();
    expect(
      within(actions).getByRole("button", { name: "More actions for postman" })
    ).toBeTruthy();
  });

  it("counts the project group chats a member took part in", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    vi.mocked(listProjectGroups).mockResolvedValue([
      {
        name: "landing-team",
        display_name: "Landing team",
        lead: "ui-designer",
        members: ["ui-designer"],
        chats: 1,
      },
    ]);
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "g1", agent: "landing-team", title: "", status: "running" }),
    ]);
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);

    const activity = await screen.findByRole("link", { name: "Landing team" });
    const row = activity.closest("li.pt-agent-row") as HTMLElement;
    expect(within(row).getByText("Working")).toBeTruthy();
    expect(listProjectGroups).toHaveBeenCalledWith("p1");
  });

  it("makes a member the lead and moves the old lead into members", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    const onChange = vi.fn();
    render(<ProjectAgentsTab project={project()} onChange={onChange} />);
    await screen.findAllByText("No chats yet");

    fireEvent.click(screen.getByRole("button", { name: "More actions for ui-designer" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Make lead" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Make ui-designer the lead?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "New chats in Postmen will start with ui-designer. Existing chats keep their agents."
      )
    ).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Make lead" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", {
        lead: "ui-designer",
        members: ["qa-engineer", "postman"],
      })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("removes a member after confirming and keeps chats", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);
    await screen.findAllByText("No chats yet");

    fireEvent.click(screen.getByRole("button", { name: "More actions for qa-engineer" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove from project" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Its chats and results stay in the project.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { members: ["ui-designer"] })
    );
  });

  it("warns about a running chat and stops it before removing the agent", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "s2", agent: "ui-designer", title: "Redesign", status: "running" }),
    ]);
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);
    await screen.findByText("Redesign");

    fireEvent.click(screen.getByRole("button", { name: "More actions for ui-designer" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove from project" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("ui-designer is working in “Redesign”.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Stop and remove" }));

    await waitFor(() => expect(cancelTurn).toHaveBeenCalledWith("s2"));
    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { members: ["qa-engineer"] })
    );
  });

  it("adds selected agents through the Add agent dialog", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [...agents, agent("field-team", { kind: "team" })],
    });
    const onChange = vi.fn();
    render(<ProjectAgentsTab project={project()} onChange={onChange} />);
    await screen.findAllByText("No chats yet");

    fireEvent.click(screen.getByRole("button", { name: "Add agent" }));
    const dialog = await screen.findByRole("dialog");
    await waitFor(() => expect(within(dialog).getAllByText("In project")).toHaveLength(3));
    expect(within(dialog).queryByText("field-team")).toBeNull();
    expect(within(dialog).getByRole("button", { name: "Add agents" }).hasAttribute("disabled")).toBe(true);

    fireEvent.change(within(dialog).getByLabelText("Search agents"), {
      target: { value: "new" },
    });
    expect(within(dialog).queryByText("postman")).toBeNull();
    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Add newbie" }));
    expect(within(dialog).getByText("1 selected")).toBeTruthy();

    fireEvent.change(within(dialog).getByLabelText("Search agents"), {
      target: { value: "" },
    });
    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Add Writer" }));
    expect(within(dialog).getByText("2 selected")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Add 2 agents" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", {
        members: ["ui-designer", "qa-engineer", "newbie", "writer"],
      })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("shows the Group chats section and creates a group from the Agents tab", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents });
    const created = {
      name: "postmen-team",
      display_name: "Postmen team",
      lead: "postman",
      members: ["postman", "ui-designer"],
      chats: 0,
    };
    vi.mocked(createProjectGroup).mockResolvedValue({
      group: created,
      project: project({ groups: ["postmen-team"] }),
    });
    vi.mocked(listProjectGroups).mockResolvedValueOnce([]).mockResolvedValue([created]);
    render(<ProjectAgentsTab project={project()} onChange={vi.fn()} />);
    await screen.findAllByText("No chats yet");

    expect(screen.getByRole("heading", { name: "Group chats" })).toBeTruthy();
    expect(
      screen.getByText(
        "Use @ to ask one agent. Otherwise, everyone in the group receives your message."
      )
    ).toBeTruthy();
    expect(await screen.findByText("No group chats yet.")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "New group chat" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("New group chat")).toBeTruthy();
    expect((within(dialog).getByLabelText("Name") as HTMLInputElement).value).toBe(
      "Postmen team"
    );
    fireEvent.click(
      await within(dialog).findByRole("checkbox", { name: "Include ui-designer" })
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Create group" }));

    await waitFor(() =>
      expect(createProjectGroup).toHaveBeenCalledWith("p1", {
        display_name: "Postmen team",
        members: ["postman", "ui-designer"],
      })
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("Postmen team")).toBeTruthy();
  });
});

/* ------------------------------------------------------------------ */
/* Settings                                                           */
/* ------------------------------------------------------------------ */

describe("ProjectSettingsTab", () => {
  it("renames the project and saves the identity", async () => {
    const { onChange } = renderSettings(project());
    expect(screen.getByRole("button", { name: "Save changes" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Postmen 2" } });
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { name: "Postmen 2" })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("changes the icon from the icon grid and the color from the swatches", async () => {
    const { onChange } = renderSettings(project());
    fireEvent.click(screen.getByRole("button", { name: "Change icon" }));
    fireEvent.click(await screen.findByRole("button", { name: "rocket" }));
    fireEvent.click(screen.getByRole("button", { name: "Color blue" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { icon: "rocket", color: "blue" })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("toggles saving attachments inside the project folder", async () => {
    const { onChange } = renderSettings(project());
    expect(
      screen.getByText(
        "Off: Lana keeps them in /Users/me/.lana/projects/p1. On: they go to attachments/ in the folder."
      )
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("checkbox", { name: /Save attachments inside the project folder/ })
    );

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { attachments_in_folder: true })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("archives after confirmation", async () => {
    const { onChange } = renderSettings(project());
    fireEvent.click(screen.getByRole("button", { name: "Archive project" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Archive Postmen?")).toBeTruthy();
    expect(
      within(dialog).getByText(
        "It moves to Projects › Archived. Its chats become read-only until you restore it. Nothing on disk changes."
      )
    ).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Archive project" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { archived: true })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("restores an archived project", async () => {
    const { onChange } = renderSettings(project({ archived_at: 1766130000 }));
    expect(screen.queryByRole("button", { name: "Archive project" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Restore" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { archived: false })
    );
    expect(onChange).toHaveBeenCalled();
  });

  it("removes from Lana after confirming and returns to Projects", async () => {
    renderSettings(project());
    fireEvent.click(screen.getByRole("button", { name: "Remove from Lana" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Remove Postmen from Lana?")).toBeTruthy();
    expect(
      within(dialog).getByText("/Users/me/Postmen stays on disk with all its files.")
    ).toBeTruthy();
    expect(within(dialog).getByText("Its 3 chats stay as No project.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove from Lana" }));

    await waitFor(() => expect(removeProject).toHaveBeenCalledWith("p1"));
    await waitFor(() => expect(window.location.hash).toBe("#/projects"));
  });

  it("copies the folder path with a toast on Reveal", () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const original = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    try {
      renderSettings(project());
      fireEvent.click(screen.getByRole("button", { name: "Reveal" }));
      expect(writeText).toHaveBeenCalledWith("/Users/me/Postmen");
      expect(screen.getByText(/Folder path copied/)).toBeTruthy();
    } finally {
      if (original) Object.defineProperty(navigator, "clipboard", original);
      else Reflect.deleteProperty(navigator, "clipboard");
    }
  });

  it("relinks the project folder through the folder picker", async () => {
    const { onChange } = renderSettings(project());
    fireEvent.click(screen.getByRole("button", { name: "Relink…" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Relink project folder")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Enter path" }));
    fireEvent.change(within(dialog).getByLabelText("Folder path"), {
      target: { value: "/Users/me/Postmen2" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Use folder" }));

    await waitFor(() =>
      expect(updateProject).toHaveBeenCalledWith("p1", { folder: "/Users/me/Postmen2" })
    );
    expect(onChange).toHaveBeenCalled();
  });
});
