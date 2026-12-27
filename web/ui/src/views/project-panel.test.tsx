import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

/* Spec 94 REQ-PJ-033/034: the Project panel opens as a slide-over, renders its
   tabs, can mention a file in the chat, and picks a project when the chat has
   none. The Workbench Files component and the API are mocked. */
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjects: vi.fn(),
    createProject: vi.fn(),
    listProjectChats: vi.fn(),
    listProjectAttachments: vi.fn(),
    listProjectGroups: vi.fn(),
  };
});
vi.mock("../api/workbench-git", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-git")>();
  const readPlainFile = vi.fn();
  return {
    ...actual,
    readPlainFile,
    readTextFile: async (path: string) => {
      const content = await readPlainFile(path);
      if (content && content.size > 262144) throw new Error("too large");
      if ("text" in content && typeof content.text === "string") {
        return content.text;
      }
      if ("raw_url" in content && content.raw_url) {
        const res = await fetch(content.raw_url, { credentials: "same-origin" });
        if (!res.ok) throw new Error("not text");
        return res.text();
      }
      throw new Error("not text");
    },
    getGitFile: vi.fn(),
  };
});
vi.mock("../api/agents", async (importOriginal) => ({
  ...await importOriginal<typeof import("../api/agents")>(),
  listAgents: async () => ({ agents: [{ name: "lana" }, { name: "postman-creater" }] }),
}));
vi.mock("./presence", () => ({
  gr8rColor: () => "blue",
  useRooms: () => ({
    rows: [],
    byName: {},
    connected: true,
    loading: false,
  }),
}));
vi.mock("./workbench-files", () => ({
  FilesTab: ({ onSelect }: { onSelect: (path: string | null) => void }) => (
    <div data-testid="files-tab">
      <button type="button" onClick={() => onSelect("src/app.ts")}>
        open file
      </button>
      <button type="button" onClick={() => onSelect("README.md")}>
        open readme
      </button>
    </div>
  ),
}));
vi.mock("./workbench-root", () => ({
  RootFilesTab: ({ onSelect }: { onSelect: (path: string | null) => void }) => (
    <button type="button" onClick={() => onSelect("/Users/me/Projects/postmen/src/app.ts")}>
      open root file
    </button>
  ),
}));

import {
  createProject,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  listProjects,
} from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { getGitFile, readPlainFile } from "../api/workbench-git";
import { ProjectPanel } from "./project-panel";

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
    stats: { chats: 4, needs_you: 1, working: 2, last_active: 5 },
    ...overrides,
  };
}

function chat(overrides: Partial<ProjectChat> = {}): ProjectChat {
  return {
    session_id: "s_this",
    agent: "postman-creater",
    title: "Ship the API",
    status: "waiting_input",
    updated_at: 10,
    created_at: 9,
    project: "postmen",
    ...overrides,
  };
}

beforeEach(() => {
  vi.mocked(listProjects).mockResolvedValue([project()]);
  vi.mocked(listProjectChats).mockResolvedValue([
    chat(),
    chat({ session_id: "s_other", agent: "ui-designer", title: "Design pass", status: "running" }),
  ]);
  vi.mocked(listProjectAttachments).mockResolvedValue([]);
  vi.mocked(listProjectGroups).mockResolvedValue([]);
  vi.mocked(readPlainFile).mockResolvedValue({
    text: "# Rules\nBe nice",
  } as unknown as Awaited<ReturnType<typeof readPlainFile>>);
  vi.mocked(getGitFile).mockResolvedValue({
    path: "src/app.ts",
    kind: "text",
    size: 42,
    lines: 3,
    language: "typescript",
    text: "const x = 1;\nconst y = 2;\n",
  });
});

afterEach(() => {
  vi.clearAllMocks();
});

function renderPanel(overrides: Partial<Parameters<typeof ProjectPanel>[0]> = {}) {
  const onClose = vi.fn();
  const onMention = vi.fn();
  const onPick = vi.fn();
  const view = render(
    <ProjectPanel
      open
      onClose={onClose}
      projectId="postmen"
      agent="postman-creater"
      onMention={onMention}
      onPick={onPick}
      {...overrides}
    />
  );
  return { ...view, onClose, onMention, onPick };
}

describe("Project panel (REQ-PJ-033)", () => {
  it("opens as a dialog and closes on Escape and the scrim", async () => {
    const { onClose } = renderPanel();
    expect(await screen.findByRole("dialog", { name: "Project" })).toBeTruthy();
    await screen.findByText("Postmen");

    fireEvent.keyDown(document, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);

    const scrim = document.querySelector(".pj-panel-scrim") as HTMLElement;
    expect(scrim).not.toBeNull();
    fireEvent.click(scrim);
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it("renders the four tabs and the read-only instructions", async () => {
    renderPanel();
    expect(await screen.findByRole("tab", { name: "Files" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: /Chats/ })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Instructions" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: /Agents/ })).toBeTruthy();
    expect(await screen.findByTestId("files-tab")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Instructions" }));
    expect(
      await screen.findByText("Agents read this file at the start of every chat.")
    ).toBeTruthy();
    expect(await screen.findByText(/Be nice/)).toBeTruthy();
    expect(screen.getByText("postmen/AGENTS.md")).toBeTruthy();
    const edit = screen.getByRole("link", { name: "Edit" });
    expect(edit.getAttribute("href")).toBe("#/projects/postmen/instructions");
    expect(screen.queryByText("Using AGENTS.md from the folder")).toBeNull();
    expect(screen.queryByText("Written in Lana")).toBeNull();
    expect(screen.queryByText("Extra notes")).toBeNull();
    expect(screen.queryByRole("link", { name: /Edit in project/ })).toBeNull();

    fireEvent.click(screen.getByRole("tab", { name: /Agents/ }));
    expect(await screen.findByText("Lead")).toBeTruthy();
    expect(screen.getByText("Member")).toBeTruthy();
    expect(screen.getByText("This chat")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Chat" }).getAttribute("href")).toBe(
      "#/projects/postmen/chats/ui-designer"
    );
  });

  it("shows AGENTS.md text from a raw_url descriptor", async () => {
    vi.mocked(readPlainFile).mockResolvedValue({
      path: "/Users/me/Projects/postmen/AGENTS.md",
      name: "AGENTS.md",
      dir: "/Users/me/Projects/postmen",
      kind: "markdown",
      size: 28,
      line: 0,
      col: 0,
      url: "/v1/workbench/preview/tok/AGENTS.md?view=1",
      raw_url: "/v1/workbench/preview/tok/AGENTS.md?raw=1",
    });
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => "# Raw guide\n",
    } as Response);
    vi.stubGlobal("fetch", fetchMock);
    renderPanel();
    fireEvent.click(await screen.findByRole("tab", { name: "Instructions" }));
    expect(await screen.findByText("# Raw guide")).toBeTruthy();
    expect(fetchMock).toHaveBeenCalledWith(
      "/v1/workbench/preview/tok/AGENTS.md?raw=1",
      { credentials: "same-origin" }
    );
    vi.unstubAllGlobals();
  });

  it("shows the empty instructions state when the folder has no AGENTS.md", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      project({
        folder_info: {
          exists: true,
          git: false,
          agents_md: false,
          project_md: false,
          claude_md: false,
        },
      }),
    ]);
    renderPanel();
    fireEvent.click(await screen.findByRole("tab", { name: "Instructions" }));
    expect(
      await screen.findByText("No AGENTS.md in this folder yet.")
    ).toBeTruthy();
    expect(vi.mocked(readPlainFile)).not.toHaveBeenCalled();
  });

  it("shows markdown from a raw_url descriptor in the plain file preview", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      project({
        folder_info: {
          exists: true,
          git: false,
          agents_md: true,
          project_md: false,
          claude_md: false,
        },
      }),
    ]);
    vi.mocked(readPlainFile).mockResolvedValue({
      path: "/Users/me/Projects/postmen/README.md",
      name: "README.md",
      dir: "/Users/me/Projects/postmen",
      kind: "markdown",
      size: 18,
      line: 0,
      col: 0,
      url: "/v1/workbench/preview/tok/README.md?view=1",
      raw_url: "/v1/workbench/preview/tok/README.md?raw=1",
    });
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => "# Hello\nbody\n",
    } as Response);
    vi.stubGlobal("fetch", fetchMock);
    renderPanel();
    fireEvent.click(await screen.findByText("open root file"));
    expect(await screen.findByText(/Hello/)).toBeTruthy();
    await waitFor(() =>
      expect(document.querySelector(".pj-preview")?.textContent).toContain(
        "markdown · 2 lines · 18 B"
      )
    );
    vi.unstubAllGlobals();
  });

  it("shows the compact project header with the switch inline with the name", async () => {
    renderPanel();
    await screen.findByText("Postmen");
    const nameRow = document.querySelector(".pj-head-name-row") as HTMLElement;
    expect(nameRow).not.toBeNull();
    expect(nameRow.textContent).toContain("Postmen");
    expect(nameRow.querySelector("svg")).not.toBeNull();
    expect(screen.getByText("Project · postman-creater leads · 2 agents")).toBeTruthy();

    const actions = document.querySelector(".pj-head-actions") as HTMLElement;
    expect(within(actions).getByRole("button", { name: "Open project" })).toBeTruthy();
    expect(
      within(actions).getByRole("button", { name: "Close project panel" })
    ).toBeTruthy();

    const facts = document.querySelector(".pj-facts") as HTMLElement;
    expect(facts.textContent).toContain("main · abc1234");
    expect(facts.textContent).toContain("~/Projects/postmen");
  });

  it("keeps the tree full width and replaces it with the file preview", async () => {
    vi.mocked(listProjectAttachments).mockResolvedValue([
      {
        name: "notes.pdf",
        path: "attachments/2026-12-19/notes.pdf",
        size: 2048,
        mod_time: 1,
      },
    ]);
    renderPanel();
    await screen.findByText("Postmen");
    const tree = document.querySelector(".pj-files-tree") as HTMLElement;
    expect(tree).not.toBeNull();
    expect(within(tree).getByTestId("files-tab")).toBeTruthy();
    expect(await within(tree).findByRole("button", { name: /Attachments · 1/ })).toBeTruthy();
    expect(screen.queryByText("Pick a file to view it.")).toBeNull();

    fireEvent.click(screen.getByText("open file"));
    const preview = await waitFor(() => {
      const el = document.querySelector(".pj-preview");
      expect(el).not.toBeNull();
      return el as HTMLElement;
    });
    expect(tree.hasAttribute("hidden")).toBe(true);
    expect(preview.querySelector(".pj-preview-name")?.textContent).toBe("app.ts");
    expect(within(preview).getByRole("button", { name: "Back to files" })).toBeTruthy();
    expect(within(preview).getByRole("button", { name: "File" })).toBeTruthy();
    expect(within(preview).getByRole("button", { name: "Diff" })).toBeTruthy();
    expect(within(preview).getByRole("button", { name: "File actions" })).toBeTruthy();
    await waitFor(() =>
      expect(preview.textContent).toContain("typescript · 3 lines · 42 B")
    );
    expect(
      within(preview).getByRole("button", { name: "Mention in chat" })
    ).toBeTruthy();

    fireEvent.click(within(preview).getByRole("button", { name: "Back to files" }));
    expect(tree.hasAttribute("hidden")).toBe(false);
    expect(document.querySelector(".pj-preview")).toBeNull();
  });

  it("expands the attachments inside the tree list as rows", async () => {
    vi.mocked(listProjectAttachments).mockResolvedValue([
      {
        name: "notes.pdf",
        path: "attachments/2026-12-19/notes.pdf",
        size: 2048,
        mod_time: 1,
      },
    ]);
    renderPanel();
    await screen.findByText("Postmen");
    const tree = document.querySelector(".pj-files-tree") as HTMLElement;
    fireEvent.click(await within(tree).findByRole("button", { name: /Attachments · 1/ }));
    const link = await within(tree).findByRole("link", { name: /notes\.pdf/ });
    expect(link.getAttribute("href")).toContain("attachments");
    expect(within(tree).getByText("2 KB")).toBeTruthy();
  });

  it("lists this chat and the other chats of the project", async () => {
    renderPanel({ sessionId: "s_this" });
    fireEvent.click(await screen.findByRole("tab", { name: /Chats/ }));
    expect(await screen.findByText("This chat")).toBeTruthy();
    expect(screen.getByText("Other chats in Postmen")).toBeTruthy();
    expect(await screen.findByText("Ship the API")).toBeTruthy();
    expect(screen.getByText("Design pass")).toBeTruthy();
    expect(screen.getByText("Needs you")).toBeTruthy();
  });

  it("shows group chats with the group display name and member stack", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      project({ groups: ["landing-team"] }),
    ]);
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({
        session_id: "s_group",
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
    renderPanel({ sessionId: "s_group" });
    fireEvent.click(await screen.findByRole("tab", { name: /Chats/ }));
    const matches = await screen.findAllByText("Landing team");
    const row = matches[0]?.closest(".pj-chat-row");
    expect(row?.textContent).toContain("Landing team");
    expect(row?.textContent).not.toContain("landing-team");
    expect(row?.querySelector(".avs")).not.toBeNull();
  });

  it("renders a Markdown file as a preview by default and switches to source", async () => {
    vi.mocked(readPlainFile).mockResolvedValue({
      path: "/Users/me/Projects/postmen/README.md",
      name: "README.md",
      dir: "/Users/me/Projects/postmen",
      kind: "markdown",
      size: 120,
      line: 0,
      col: 0,
      url: "/v1/workbench/preview/tok/README.md?view=1",
      raw_url: "/v1/workbench/preview/tok/README.md?raw=1",
    });
    vi.mocked(getGitFile).mockResolvedValue({
      path: "README.md",
      kind: "text",
      size: 19,
      lines: 1,
      language: "markdown",
      text: "# Heading in source",
    });
    renderPanel();
    fireEvent.click(await screen.findByText("open readme"));

    const frame = await waitFor(() => {
      const el = document.querySelector('iframe[title="README.md"]');
      expect(el).not.toBeNull();
      return el as HTMLIFrameElement;
    });
    expect(frame.tagName).toBe("IFRAME");
    expect(vi.mocked(readPlainFile)).toHaveBeenCalledWith(
      "/Users/me/Projects/postmen/README.md",
      undefined
    );
    expect(screen.getByRole("button", { name: "Preview" }).className).toContain("is-on");
    await waitFor(() =>
      expect(document.querySelector(".pj-preview")?.textContent).toContain(
        "markdown · 0 lines · 120 B"
      )
    );

    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() =>
      expect(document.querySelector(".pj-preview-body")?.textContent).toContain(
        "# Heading in source"
      )
    );
    expect(document.querySelector('iframe[title="README.md"]')).toBeNull();
    await waitFor(() =>
      expect(document.querySelector(".pj-preview")?.textContent).toContain(
        "markdown · 1 lines · 19 B"
      )
    );
  });

  it("shows a non-Markdown file as source without the Markdown toggle", async () => {
    renderPanel();
    fireEvent.click(await screen.findByText("open file"));
    await waitFor(() =>
      expect(document.querySelector(".pj-preview-body")?.textContent).toContain(
        "const x = 1;"
      )
    );
    expect(screen.queryByRole("button", { name: "Preview" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Source" })).toBeNull();
  });

  it("falls back to source when a Markdown file is not a markdown descriptor", async () => {
    vi.mocked(readPlainFile).mockResolvedValue({
      path: "/Users/me/Projects/postmen/README.md",
      kind: "text",
      size: 19,
      lines: 1,
      language: "markdown",
      text: "# Heading in source",
    });
    vi.mocked(getGitFile).mockResolvedValue({
      path: "README.md",
      kind: "text",
      size: 19,
      lines: 1,
      language: "markdown",
      text: "# Heading in source",
    });
    renderPanel();
    fireEvent.click(await screen.findByText("open readme"));
    await waitFor(() =>
      expect(document.querySelector(".pj-preview-body")?.textContent).toContain(
        "# Heading in source"
      )
    );
    expect(document.querySelector('iframe[title="README.md"]')).toBeNull();
  });

  it("mentions the selected file in the chat and closes", async () => {
    const { onClose, onMention } = renderPanel();
    fireEvent.click(await screen.findByText("open file"));

    fireEvent.click(await screen.findByRole("button", { name: "File actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Mention in chat" }));

    await waitFor(() => expect(onMention).toHaveBeenCalledWith("src/app.ts"));
    expect(onClose).toHaveBeenCalled();
  });
});

describe("Project panel without a project (CP · 3)", () => {
  it("lists the agent's projects and picks one", async () => {
    const { onClose, onPick } = renderPanel({ projectId: "" });
    expect(screen.getByRole("dialog", { name: "Choose a project" })).toBeTruthy();
    expect(screen.getByText("postman-creater's Desk")).toBeTruthy();
    const row = await screen.findByRole("button", { name: /Postmen/ });
    expect(row.textContent).toContain("4 chats · 1 needs you");
    fireEvent.click(row);

    expect(onPick).toHaveBeenCalledWith(project());
    expect(onClose).toHaveBeenCalled();
  });

  it("retries a failed list and leaves out archived and unrelated projects", async () => {
    vi.mocked(listProjects).mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce([
      project({ stats: { chats: 1, needs_you: 0, working: 0, last_active: 1 } }),
      project({ id: "old", name: "Archived", archived_at: 1 }),
      project({ id: "other", name: "Private", lead: "someone-else" }),
    ]);
    renderPanel({ projectId: "" });
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText("1 chat")).toBeTruthy();
    expect(screen.queryByText(/0 needs you|Archived|Private/)).toBeNull();
  });

  it("filters a long project list by name and recovers from no matches", async () => {
    vi.mocked(listProjects).mockResolvedValueOnce(
      Array.from({ length: 6 }, (_, i) => project({ id: String(i), name: "Site " + i }))
    );
    renderPanel({ projectId: "" });
    const search = await screen.findByLabelText("Search projects");
    fireEvent.change(search, { target: { value: "missing" } });
    expect(screen.getByText("No matching projects.")).toBeTruthy();
    fireEvent.change(search, { target: { value: "site 3" } });
    expect(screen.getByText("Site 3")).toBeTruthy();
    expect(screen.queryByText("Site 4")).toBeNull();
  });

  it("only shows projects that include the group and never assigns a group as lead", async () => {
    vi.mocked(listProjects).mockResolvedValueOnce([
      project({ groups: ["team"] }),
      project({ id: "other", name: "Other" }),
    ]);
    renderPanel({ projectId: "", team: true, agent: "team" });
    expect(await screen.findByText("Postmen")).toBeTruthy();
    expect(screen.queryByText("Other")).toBeNull();
    expect(screen.queryByRole("button", { name: "New project" })).toBeNull();
  });

  it("returns from linking and creates a project with the chat agent as lead", async () => {
    vi.mocked(createProject).mockResolvedValue(project({ id: "new", name: "New" }));
    const { onPick, onClose } = renderPanel({ projectId: "" });
    fireEvent.click(await screen.findByRole("button", { name: "Use existing folder" }));
    expect(screen.getByRole("button", { name: "Link project" })).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "New project" }));
    const input = screen.getByRole("textbox");
    fireEvent.change(input, { target: { value: "New" } });
    fireEvent.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() => expect(onPick).toHaveBeenCalledWith(expect.objectContaining({ id: "new" })));
    expect(createProject).toHaveBeenCalledWith(expect.objectContaining({
      lead: "postman-creater", name: "New", mode: "create",
    }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
