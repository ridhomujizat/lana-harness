import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjectGroups: vi.fn(),
    createProjectGroup: vi.fn(),
    removeProjectGroup: vi.fn(),
  };
});

vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});

import { ApiError } from "../api/client";
import { listAgents } from "../api/agents";
import {
  createProjectGroup,
  listProjectGroups,
  removeProjectGroup,
} from "../api/projects";
import type { Agent } from "../api/agents";
import type { Project, ProjectGroup } from "../api/projects";
import { GroupList, NewGroupDialog } from "./project-groups";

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
    instructions: { source: "folder", notes: "" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1766000000,
    updated_at: 1766100000,
    folder_info: {
      exists: true,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/p1",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    ...overrides,
  };
}

const agents = [
  agent("postman", { display_name: "Postman", description: "Sorts the mail" }),
  agent("ui-designer", { display_name: "UI Designer", description: "Designs screens" }),
  agent("qa-engineer", { display_name: "QA Engineer" }),
];

const teamGroup: ProjectGroup = {
  name: "postmen-team",
  display_name: "Postmen team",
  lead: "postman",
  members: ["postman", "ui-designer"],
  chats: 2,
};

const squadGroup: ProjectGroup = {
  name: "release-squad",
  display_name: "",
  lead: "qa-engineer",
  members: ["qa-engineer", "postman", "ui-designer"],
  chats: 1,
};

beforeEach(() => {
  vi.mocked(listAgents).mockReset();
  vi.mocked(listProjectGroups).mockReset();
  vi.mocked(createProjectGroup).mockReset();
  vi.mocked(removeProjectGroup).mockReset();
  vi.mocked(listAgents).mockResolvedValue({ agents });
  vi.mocked(listProjectGroups).mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("NewGroupDialog", () => {
  it("defaults the name, pre-checks the lead and shows the group rules", async () => {
    render(
      <NewGroupDialog project={project()} open onClose={vi.fn()} onCreated={vi.fn()} />
    );
    const dialog = screen.getByRole("dialog");

    expect(within(dialog).getByText("New group chat")).toBeTruthy();
    expect((within(dialog).getByLabelText("Name") as HTMLInputElement).value).toBe(
      "Postmen team"
    );
    expect(
      within(dialog).getByText("Starts when you send the first message.")
    ).toBeTruthy();
    expect(
      within(dialog).getByText(
        "Without an @mention everyone may answer, lead first. Agents hand over with @mentions."
      )
    ).toBeTruthy();

    const lead = (await within(dialog).findByRole("checkbox", {
      name: "Include Postman",
    })) as HTMLInputElement;
    expect(lead.checked).toBe(true);
    expect(within(dialog).getByText("Lead")).toBeTruthy();
    expect(
      (within(dialog).getByRole("button", { name: "Create group" }) as HTMLButtonElement)
        .disabled
    ).toBe(true);
    expect(within(dialog).getByText("Pick at least 2 agents.")).toBeTruthy();
  });

  it("validates the name and member count and creates the group payload", async () => {
    const onCreated = vi.fn();
    const created: ProjectGroup = {
      name: "postmen-team",
      display_name: "Postmen squad",
      lead: "postman",
      members: ["postman", "qa-engineer"],
      chats: 0,
    };
    vi.mocked(createProjectGroup).mockResolvedValue({
      group: created,
      project: project({ groups: ["postmen-team"] }),
    });

    render(
      <NewGroupDialog project={project()} open onClose={vi.fn()} onCreated={onCreated} />
    );
    const dialog = screen.getByRole("dialog");
    const createButton = () =>
      within(dialog).getByRole("button", { name: "Create group" }) as HTMLButtonElement;

    const designer = await within(dialog).findByRole("checkbox", {
      name: "Include UI Designer",
    });
    fireEvent.click(designer);
    expect(createButton().disabled).toBe(false);

    const nameInput = within(dialog).getByLabelText("Name");
    fireEvent.change(nameInput, { target: { value: "   " } });
    expect(createButton().disabled).toBe(true);
    fireEvent.change(nameInput, { target: { value: "Postmen squad" } });

    fireEvent.click(within(dialog).getByRole("checkbox", { name: "Include QA Engineer" }));
    expect(within(dialog).getByText("3 selected")).toBeTruthy();
    fireEvent.click(designer);
    expect(within(dialog).getByText("2 selected")).toBeTruthy();

    fireEvent.click(createButton());
    await waitFor(() =>
      expect(createProjectGroup).toHaveBeenCalledWith("p1", {
        display_name: "Postmen squad",
        members: ["postman", "qa-engineer"],
      })
    );
    expect(onCreated).toHaveBeenCalledWith(created);
  });

  it("shows a server error and keeps the dialog open", async () => {
    vi.mocked(createProjectGroup).mockRejectedValue(
      new ApiError(400, "not_in_project", "Pick at least 2 project agents.")
    );
    const onCreated = vi.fn();
    render(
      <NewGroupDialog project={project()} open onClose={vi.fn()} onCreated={onCreated} />
    );
    const dialog = screen.getByRole("dialog");
    fireEvent.click(
      await within(dialog).findByRole("checkbox", { name: "Include UI Designer" })
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Create group" }));
    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("Pick at least 2 project agents.");
    expect(onCreated).not.toHaveBeenCalled();
  });
});

describe("GroupList", () => {
  it("lists groups with the 24 px avatar stack, counts and Open links", async () => {
    const onOpen = vi.fn();
    vi.mocked(listProjectGroups).mockResolvedValue([teamGroup, squadGroup]);
    render(<GroupList project={project()} onOpen={onOpen} onChanged={vi.fn()} />);

    const teamName = await screen.findByText("Postmen team");
    const teamRow = teamName.closest("li")!;
    expect(within(teamRow).getByText("2 agents · 2 chats")).toBeTruthy();
    expect(teamRow.querySelectorAll(".agent-avatar.avatar-24").length).toBe(2);
    const open = within(teamRow).getByRole("link", { name: "Open" });
    expect(open.getAttribute("href")).toBe("#/projects/p1/chats/postmen-team");
    fireEvent.click(open);
    expect(onOpen).toHaveBeenCalledWith(teamGroup);

    const squadRow = screen.getByText("release-squad").closest("li")!;
    expect(within(squadRow).getByText("3 agents · 1 chat")).toBeTruthy();
    expect(squadRow.querySelectorAll(".agent-avatar.avatar-24").length).toBe(3);
    expect(within(squadRow).getByRole("link", { name: "Open" }).getAttribute("href")).toBe(
      "#/projects/p1/chats/release-squad"
    );
  });

  it("removes a group after confirmation and notifies the parent", async () => {
    const onChanged = vi.fn();
    vi.mocked(listProjectGroups).mockResolvedValue([teamGroup]);
    vi.mocked(removeProjectGroup).mockResolvedValue(undefined);
    render(<GroupList project={project()} onChanged={onChanged} />);

    await screen.findByText("Postmen team");
    fireEvent.click(
      screen.getByRole("button", { name: "More actions for Postmen team" })
    );
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove group" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Remove Postmen team?")).toBeTruthy();
    expect(within(dialog).getByText("Its chats stay in the project.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));

    await waitFor(() =>
      expect(removeProjectGroup).toHaveBeenCalledWith("p1", "postmen-team")
    );
    expect(onChanged).toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText("Postmen team")).toBeNull());
    expect(screen.getByText("No group chats yet.")).toBeTruthy();
  });
});
