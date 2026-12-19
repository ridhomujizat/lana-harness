import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/agents")>();
  return { ...actual, loadAgentTab: vi.fn(), updateAgent: vi.fn() };
});
vi.mock("../../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/projects")>();
  return {
    ...actual,
    getAgentDesk: vi.fn(),
    listProjects: vi.fn(),
    createProject: vi.fn(),
    updateProject: vi.fn(),
  };
});

import { loadAgentTab, updateAgent } from "../../api/agents";
import {
  createProject,
  getAgentDesk,
  listProjects,
  updateProject,
} from "../../api/projects";
import type { AgentDesk, DeskFolder, Project } from "../../api/projects";
import { WorkspaceTab } from "./workspace";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "folder",
    color: "gray",
    folder: "/home/me/postmen",
    linked: true,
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
      agents_md: false,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/home/me/.lana/projects/postmen",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    ...overrides,
  };
}

function agentDesk(overrides: Partial<AgentDesk> = {}): AgentDesk {
  return {
    path: "/Users/ridho/.lana/workspaces/lana",
    items: [],
    detected: [],
    projects: [],
    ...overrides,
  };
}

function folder(overrides: Partial<DeskFolder> = {}): DeskFolder {
  return {
    name: "thursday-app",
    path: "/Users/ridho/.lana/workspaces/lana/thursday-app",
    branch: "main",
    chats: 0,
    ...overrides,
  };
}

beforeEach(() => {
  window.location.hash = "#/agents/lana/workspace";
  vi.mocked(loadAgentTab).mockResolvedValue({ version: "v1", agent: {}, row: {} });
  vi.mocked(getAgentDesk).mockResolvedValue(agentDesk());
  vi.mocked(listProjects).mockResolvedValue([]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Desk & projects tab (REQ-PJ-032)", () => {
  it("lists the agent's projects with stats, roles and Open links", async () => {
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({
        projects: [
          { id: "postmen", name: "Postmen", role: "lead" },
          { id: "skripsi", name: "Skripsi Analisis Sentimen", role: "member" },
        ],
      })
    );
    vi.mocked(listProjects).mockResolvedValue([
      project({
        id: "postmen",
        name: "Postmen",
        icon: "briefcase",
        color: "blue",
        stats: { chats: 14, needs_you: 1, working: 2, last_active: 1 },
      }),
      project({
        id: "skripsi",
        name: "Skripsi Analisis Sentimen",
        lead: "postman-creater",
        members: ["lana"],
        stats: { chats: 3, needs_you: 0, working: 0, last_active: 1 },
      }),
      project({ id: "other", name: "Other", lead: "coder", members: [] }),
    ]);

    render(<WorkspaceTab name="lana" />);

    const postmenRow = (await screen.findByText("Postmen")).closest("li")!;
    expect(within(postmenRow).getByText("14 chats · 1 needs you")).toBeTruthy();
    expect(within(postmenRow).getByText("Lead")).toBeTruthy();
    expect(
      within(postmenRow).getByRole("link", { name: "Open" }).getAttribute("href")
    ).toBe("#/projects/postmen");

    const skripsiRow = screen.getByText("Skripsi Analisis Sentimen").closest("li")!;
    expect(within(skripsiRow).getByText("3 chats")).toBeTruthy();
    expect(within(skripsiRow).queryByText(/needs you/)).toBeNull();
    expect(within(skripsiRow).getByText("Member")).toBeTruthy();
    expect(
      within(skripsiRow).getByRole("link", { name: "Open" }).getAttribute("href")
    ).toBe("#/projects/skripsi");
  });

  it("shows the empty projects state and keeps the add row", async () => {
    render(<WorkspaceTab name="lana" />);

    expect(await screen.findByText("No projects yet.")).toBeTruthy();
    const addRow = screen.getByRole("button", { name: "Add to project" });
    expect(addRow.querySelector("svg")).toBeTruthy();
  });

  it("adds the agent to a project the menu offers", async () => {
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({
        projects: [{ id: "postmen", name: "Postmen", role: "lead" }],
      })
    );
    const bisnis = project({
      id: "bisnis",
      name: "Bisnis 2027",
      lead: "coder",
      members: ["researcher"],
    });
    vi.mocked(listProjects).mockResolvedValue([
      project({ id: "postmen", name: "Postmen" }),
      bisnis,
    ]);
    vi.mocked(updateProject).mockResolvedValue({
      ...bisnis,
      members: ["researcher", "lana"],
    });

    render(<WorkspaceTab name="lana" />);

    fireEvent.click(
      await screen.findByRole("button", { name: "Add to project" })
    );
    const menu = await screen.findByRole("menu");
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual(["Bisnis 2027"]);

    fireEvent.click(items[0]!);

    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenCalledWith("bisnis", {
        members: ["researcher", "lana"],
      })
    );
    const addedRow = (await screen.findByText("Bisnis 2027")).closest("li")!;
    expect(within(addedRow).getByText("Member")).toBeTruthy();
    expect(
      within(addedRow).getByRole("link", { name: "Open" }).getAttribute("href")
    ).toBe("#/projects/bisnis");
  });

  it("creates a linked project from a suggestion and opens it", async () => {
    const thursday = folder();
    const notes = folder({
      name: "notes",
      path: "/Users/ridho/.lana/workspaces/lana/notes",
      branch: "master",
      chats: 0,
    });
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({ detected: [folder({ chats: 3 }), notes] })
    );
    vi.mocked(createProject).mockResolvedValue(
      project({ id: "thursday-app", name: "thursday-app" })
    );

    render(<WorkspaceTab name="lana" />);

    expect(
      await screen.findByText("Create a project from thursday-app?")
    ).toBeTruthy();
    expect(
      screen.getByText(
        "This folder has 3 related conversations. Keep its files and chats together."
      )
    ).toBeTruthy();
    expect(screen.getByText("Create a project from notes?")).toBeTruthy();
    expect(
      screen.getByText(
        "It's a git repo on master. Keep its files and chats together."
      )
    ).toBeTruthy();

    const card = screen
      .getByText("Create a project from thursday-app?")
      .closest("section")!;
    fireEvent.click(within(card).getByRole("button", { name: "Create project" }));

    await waitFor(() =>
      expect(vi.mocked(createProject)).toHaveBeenCalledWith({
        mode: "link",
        folder: thursday.path,
        name: "thursday-app",
        lead: "lana",
      })
    );
    await waitFor(() =>
      expect(window.location.hash).toBe("#/projects/thursday-app")
    );
  });

  it("hides a suggestion after Not now and persists it per agent", async () => {
    const notes = folder({
      name: "notes",
      path: "/Users/ridho/.lana/workspaces/lana/notes",
      branch: "master",
      chats: 0,
    });
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({ detected: [folder(), notes] })
    );

    const first = render(<WorkspaceTab name="lana" />);
    expect(
      await screen.findByText("Create a project from notes?")
    ).toBeTruthy();

    const notesCard = screen
      .getByText("Create a project from notes?")
      .closest("section")!;
    fireEvent.click(within(notesCard).getByRole("button", { name: "Not now" }));

    expect(screen.queryByText("Create a project from notes?")).toBeNull();
    expect(
      window.localStorage.getItem("lana.desk.dismissed.lana")
    ).toBe(JSON.stringify([notes.path]));
    first.unmount();

    render(<WorkspaceTab name="lana" />);
    expect(
      await screen.findByText("Create a project from thursday-app?")
    ).toBeTruthy();
    expect(screen.queryByText("Create a project from notes?")).toBeNull();
  });

  it("shows the Desk item counts and Open folder actions", async () => {
    const path = "/Users/ridho/.lana/workspaces/lana";
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({
        path,
        items: [
          { kind: "attachments", files: 12, bytes: 100 },
          { kind: "tmp", files: 3, bytes: 50 },
          { kind: "scripts", files: 1, bytes: 10 },
        ],
      })
    );

    render(<WorkspaceTab name="lana" />);

    expect(await screen.findByText("Attachments")).toBeTruthy();
    expect(screen.getByText("12 files")).toBeTruthy();
    expect(screen.getByText("Temporary files")).toBeTruthy();
    expect(screen.getByText("3 files")).toBeTruthy();
    expect(screen.getByText("Helper scripts")).toBeTruthy();
    expect(screen.getByText("1 files")).toBeTruthy();
    expect(screen.getByText("Private to this agent")).toBeTruthy();

    const href = "#/workbench?dir=" + encodeURIComponent(path);
    expect(
      screen.getByRole("link", { name: "Open folder" }).getAttribute("href")
    ).toBe(href);
    expect(
      screen.getByRole("link", { name: "Manage storage" }).getAttribute("href")
    ).toBe(href);
  });

  it("hides missing Desk kinds and shows the empty Desk text", async () => {
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({
        items: [{ kind: "attachments", files: 2, bytes: 10 }],
      })
    );
    const partial = render(<WorkspaceTab name="lana" />);
    expect(await screen.findByText("Attachments")).toBeTruthy();
    expect(screen.queryByText("Temporary files")).toBeNull();
    expect(screen.queryByText("Helper scripts")).toBeNull();
    partial.unmount();

    vi.mocked(getAgentDesk).mockResolvedValue(agentDesk({ items: [] }));
    render(<WorkspaceTab name="lana" />);
    expect(
      await screen.findByRole("heading", { name: "Agent desk" })
    ).toBeTruthy();
    expect(screen.getByText("The Desk is empty")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open folder" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Manage storage" })).toBeTruthy();
    expect(screen.queryByText("Attachments")).toBeNull();
  });

  it("keeps the folder setting under Change and saves with expected_version", async () => {
    vi.mocked(loadAgentTab).mockResolvedValue({
      version: "v1",
      agent: { workspace: "~/website" },
      row: {},
    });
    vi.mocked(getAgentDesk).mockResolvedValue(
      agentDesk({ path: "/Users/ridho/.lana/workspaces/coder" })
    );
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: false,
    });

    render(<WorkspaceTab name="coder" />);

    const toggle = await screen.findByRole("button", { name: /Desk folder/ });
    expect(toggle.textContent).toContain("/Users/ridho/.lana/workspaces/coder");
    expect(toggle.textContent).toContain("Change");
    expect(screen.queryByText("~/website")).toBeNull();

    fireEvent.click(toggle);
    await screen.findByText("~/website");
    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    fireEvent.click(screen.getByRole("button", { name: "Revert" }));
    expect(screen.getByText("~/website")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByText("Working folder saved for new chats.");
    expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
      "coder",
      { workspace: "" },
      "v1"
    );
  });

  it("shows a load error with a retry", async () => {
    vi.mocked(getAgentDesk).mockRejectedValueOnce(new Error("offline"));

    render(<WorkspaceTab name="lana" />);

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText(/Could not reach the daemon/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });
});
