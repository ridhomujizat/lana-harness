import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjects: vi.fn(),
    updateProject: vi.fn(),
    removeProject: vi.fn(),
  };
});
vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});

import { listProjects, removeProject, updateProject } from "../api/projects";
import type { Project } from "../api/projects";
import { listAgents } from "../api/agents";
import { ProjectsPage } from "./projects";

function makeProject(overrides: Partial<Project> = {}): Project {
  const base: Project = {
    id: "project",
    name: "Project",
    description: "",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Project",
    linked: false,
    lead: "lana",
    members: [],
    groups: [],
    instructions: { source: "folder" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 100,
    updated_at: 100,
    folder_info: {
      exists: true,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/project",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
  };
  return {
    ...base,
    ...overrides,
    stats: { ...base.stats, ...(overrides.stats || {}) },
  };
}

beforeEach(() => {
  window.location.hash = "#/projects";
  vi.mocked(listAgents).mockResolvedValue({ agents: [] });
  vi.mocked(updateProject).mockImplementation(async (id, patch) => ({
    ...makeProject({ id }),
    ...(patch as Partial<Project>),
  }));
  vi.mocked(removeProject).mockResolvedValue(undefined);
});

afterEach(() => {
  vi.clearAllMocks();
});

function cardFor(name: string): HTMLElement {
  const link = screen.getByRole("link", { name });
  const card = link.closest("article");
  if (!card) {
    throw new Error("no card for " + name);
  }
  return card as HTMLElement;
}

describe("ProjectsPage", () => {
  it("renders cards, filters by needs/working, searches and sorts with pinned first", async () => {
    const active = [
      makeProject({
        id: "beta",
        name: "Beta",
        description: "Build the book",
        updated_at: 300,
        stats: { chats: 2, needs_you: 0, working: 2, last_active: 1766130000 },
      }),
      makeProject({
        id: "alpha",
        name: "Alpha",
        description: "Website",
        updated_at: 200,
        stats: { chats: 1, needs_you: 1, working: 0, last_active: 1766130000 },
      }),
      makeProject({
        id: "pinned",
        name: "Pinned",
        updated_at: 100,
        pinned: true,
      }),
    ];
    const archived = [
      makeProject({
        id: "old",
        name: "Old work",
        updated_at: 50,
        archived_at: 60,
      }),
    ];
    vi.mocked(listProjects).mockImplementation(async (opts) =>
      opts && opts.archived ? archived : active
    );

    render(<ProjectsPage />);

    expect(await screen.findByText("Beta")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Projects" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "New project" })).toBeTruthy();

    const needsTab = screen.getByRole("tab", { name: /Needs you/ });
    const workingTab = screen.getByRole("tab", { name: /Working/ });
    expect(needsTab.textContent).toContain("1");
    expect(workingTab.textContent).toContain("2");

    const order = () =>
      screen.getAllByRole("link").map((link) => link.textContent);
    expect(order()).toEqual(["Pinned", "Beta", "Alpha"]);

    const pinnedCard = cardFor("Pinned");
    expect(within(pinnedCard).queryByText(/Needs you/)).toBeNull();
    expect(within(pinnedCard).queryByText(/Working/)).toBeNull();
    expect(within(pinnedCard).getByLabelText("Pinned")).toBeTruthy();
    expect(within(cardFor("Alpha")).getByText("1 Needs you")).toBeTruthy();
    expect(within(cardFor("Beta")).getByText("2 Working")).toBeTruthy();
    expect(within(cardFor("Alpha")).getByText(/1 chat/)).toBeTruthy();

    fireEvent.change(screen.getByLabelText("Search projects"), {
      target: { value: "book" },
    });
    expect(order()).toEqual(["Beta"]);
    fireEvent.change(screen.getByLabelText("Search projects"), {
      target: { value: "" },
    });

    fireEvent.click(needsTab);
    expect(order()).toEqual(["Alpha"]);
    fireEvent.click(screen.getByRole("tab", { name: "All" }));
    fireEvent.click(workingTab);
    expect(order()).toEqual(["Beta"]);
    fireEvent.click(screen.getByRole("tab", { name: "All" }));

    fireEvent.click(screen.getByRole("button", { name: "Recent" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Name" }));
    expect(order()).toEqual(["Pinned", "Alpha", "Beta"]);

    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(await screen.findByText("Old work")).toBeTruthy();
    expect(vi.mocked(listProjects)).toHaveBeenCalledWith({ archived: true });
    expect(order()).toEqual(["Old work"]);
  });

  it("runs the card menu actions against the API", async () => {
    let current = makeProject({
      id: "postmen",
      name: "Postmen",
      updated_at: 300,
      lead: "postman",
      members: ["designer", "qa"],
    });
    const other = makeProject({ id: "other", name: "Other", updated_at: 200 });
    vi.mocked(listProjects).mockResolvedValue([current, other]);
    vi.mocked(updateProject).mockImplementation(async (id, patch) => {
      if (id === current.id) {
        current = { ...current, ...(patch as Partial<Project>) };
        return current;
      }
      return { ...other, ...(patch as Partial<Project>) };
    });

    render(<ProjectsPage />);
    await screen.findByText("Postmen");

    const openMenu = () =>
      fireEvent.click(
        within(cardFor(current.name)).getByRole("button", {
          name: "Project actions",
        })
      );

    openMenu();
    fireEvent.click(await screen.findByRole("menuitem", { name: "Pin" }));
    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenCalledWith("postmen", {
        pinned: true,
      })
    );

    openMenu();
    fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const renameDialog = screen.getByRole("dialog", { name: "Rename project" });
    const nameInput = within(renameDialog).getByLabelText("Name") as HTMLInputElement;
    expect(nameInput.value).toBe("Postmen");
    fireEvent.change(nameInput, { target: { value: "Postmen 2" } });
    fireEvent.click(within(renameDialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenLastCalledWith("postmen", {
        name: "Postmen 2",
      })
    );

    openMenu();
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Icon & color" })
    );
    fireEvent.click(await screen.findByRole("button", { name: "rocket" }));
    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenLastCalledWith("postmen", {
        icon: "rocket",
        color: "gray",
      })
    );

    openMenu();
    fireEvent.click(await screen.findByRole("menuitem", { name: "Archive" }));
    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenLastCalledWith("postmen", {
        archived: true,
      })
    );
    expect(screen.queryByText("Postmen 2")).toBeNull();

    const otherCard = cardFor("Other");
    fireEvent.click(
      within(otherCard).getByRole("button", { name: "Project actions" })
    );
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Remove from Lana" })
    );
    const removeDialog = screen.getByRole("dialog", {
      name: "Remove from Lana",
    });
    expect(
      within(removeDialog).getByText(
        "The folder stays on disk. Its chats stay as No project."
      )
    ).toBeTruthy();
    fireEvent.click(
      within(removeDialog).getByRole("button", { name: "Remove from Lana" })
    );
    await waitFor(() =>
      expect(vi.mocked(removeProject)).toHaveBeenCalledWith("other")
    );
  });

  it("restores an archived project", async () => {
    const archived = [
      makeProject({ id: "old", name: "Old work", archived_at: 100 }),
    ];
    vi.mocked(listProjects).mockImplementation(async (opts) =>
      opts && opts.archived ? archived : []
    );

    render(<ProjectsPage />);
    await screen.findByText("Start your first project");
    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(await screen.findByText("Old work")).toBeTruthy();

    const card = cardFor("Old work");
    fireEvent.click(
      within(card).getByRole("button", { name: "Project actions" })
    );
    fireEvent.click(await screen.findByRole("menuitem", { name: "Restore" }));
    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenCalledWith("old", {
        archived: false,
      })
    );
  });

  it("shows the empty state and opens the dialog in link mode", async () => {
    vi.mocked(listProjects).mockResolvedValue([]);
    render(<ProjectsPage />);

    expect(await screen.findByText("Start your first project")).toBeTruthy();
    expect(
      screen.getByText(
        "A project keeps one piece of work together: its chats, files and instructions."
      )
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Use existing folder" }));
    expect(screen.getByRole("dialog", { name: "New project" })).toBeTruthy();
    expect(
      screen.getByRole("tab", { name: "Use existing folder" }).getAttribute(
        "aria-selected"
      )
    ).toBe("true");
    expect(
      (screen.getByRole("button", { name: "Link project" }) as HTMLButtonElement)
        .disabled
    ).toBe(true);
  });

  it("opens a project when its card is clicked", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      makeProject({ id: "postmen", name: "Postmen" }),
    ]);
    render(<ProjectsPage />);
    await screen.findByText("Postmen");

    fireEvent.click(screen.getByText("Postmen"));
    expect(window.location.hash).toBe("#/projects/postmen");

    window.location.hash = "#/projects";
    fireEvent.click(cardFor("Postmen"));
    expect(window.location.hash).toBe("#/projects/postmen");
  });

  it("starts the footer with the chats count when a project has no lead", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      makeProject({
        id: "lone",
        name: "Lone",
        lead: "",
        members: [],
        updated_at: 0,
        stats: { chats: 3, needs_you: 0, working: 0, last_active: 0 },
      }),
    ]);

    render(<ProjectsPage />);
    await screen.findByText("Lone");

    const card = cardFor("Lone");
    expect(card.querySelector(".pj-card-agents")).toBeNull();
    const meta = card.querySelector(".pj-card-meta");
    expect(meta?.textContent).toBe("3 chats");
    expect(card.querySelector(".pj-card-foot")?.textContent).toBe("3 chats");
  });

  it("shows an error state when the list fails", async () => {
    vi.mocked(listProjects).mockRejectedValue(
      new ApiError(500, "internal_error", "boom")
    );
    render(<ProjectsPage />);

    expect(await screen.findByText("Could not load projects")).toBeTruthy();
    expect(screen.getByText("boom")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });
});
