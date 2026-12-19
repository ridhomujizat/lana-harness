import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

/* Spec 94 REQ-PJ-033/034: the Project panel opens as a slide-over, renders its
   tabs, can mention a file in the chat, and picks a project when the chat has
   none. The Workbench Files component and the API are mocked. */
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjects: vi.fn(),
    listProjectChats: vi.fn(),
    listProjectAttachments: vi.fn(),
    listProjectGroups: vi.fn(),
  };
});
vi.mock("../api/workbench-git", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-git")>();
  return { ...actual, readPlainFile: vi.fn() };
});
vi.mock("./presence", () => ({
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
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  listProjects,
} from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { readPlainFile } from "../api/workbench-git";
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
      await screen.findByText("Using AGENTS.md from the folder")
    ).toBeTruthy();
    expect(await screen.findByText(/Be nice/)).toBeTruthy();
    expect(screen.getByRole("link", { name: /Edit in project/ })).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: /Agents/ }));
    expect(await screen.findByText("Lead")).toBeTruthy();
    expect(screen.getByText("Member")).toBeTruthy();
    const invite = screen.getAllByRole("button", {
      name: "Invite to this chat",
    })[0] as HTMLButtonElement;
    expect(invite.disabled).toBe(true);
    expect(screen.getAllByText("soon").length).toBeGreaterThan(0);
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
    expect(await screen.findByText("Work on a project")).toBeTruthy();
    expect(
      screen.getByText(/Right now this chat runs on postman-creater's Desk\./)
    ).toBeTruthy();

    const row = await screen.findByRole("button", { name: /Postmen/ });
    expect(row.textContent).toContain("4 chats · 1 needs you");
    fireEvent.click(row);

    expect(onPick).toHaveBeenCalledWith("postmen");
    expect(onClose).toHaveBeenCalled();
  });
});
