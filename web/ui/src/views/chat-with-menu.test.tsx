import { useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjectGroups: vi.fn() };
});

vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn() };
});

import { listAgents } from "../api/agents";
import { listProjectGroups } from "../api/projects";
import type { Agent } from "../api/agents";
import type { Project, ProjectGroup } from "../api/projects";
import { ChatWithMenu } from "./chat-with-menu";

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

const projectAgents = [
  agent("postman", { display_name: "Postman", description: "Sorts the mail" }),
  agent("ui-designer", { display_name: "UI Designer", description: "Designs screens" }),
  agent("qa-engineer", { display_name: "QA Engineer" }),
  agent("writer", { display_name: "Writer" }),
];

const groups: ProjectGroup[] = [
  {
    name: "postmen-team",
    display_name: "Postmen team",
    lead: "postman",
    members: ["postman", "ui-designer"],
    chats: 2,
  },
  {
    name: "release-squad",
    display_name: "",
    lead: "qa-engineer",
    members: ["qa-engineer", "postman"],
    chats: 1,
  },
];

function setup(overrides: { current?: string; project?: Project } = {}) {
  const onPick = vi.fn();
  const onNewGroup = vi.fn();
  const onAddAgent = vi.fn();
  const onClose = vi.fn();
  const projectValue = overrides.project ?? project();

  function Wrap() {
    const anchorRef = useRef<HTMLButtonElement>(null);
    const [open, setOpen] = useState(true);
    return (
      <div>
        <button ref={anchorRef} type="button" onClick={() => setOpen(true)}>
          Open chat menu
        </button>
        <ChatWithMenu
          project={projectValue}
          current={overrides.current}
          onPick={onPick}
          onNewGroup={onNewGroup}
          onAddAgent={onAddAgent}
          open={open}
          onClose={() => {
            onClose();
            setOpen(false);
          }}
          anchorRef={anchorRef}
          align="end"
        />
      </div>
    );
  }

  render(<Wrap />);
  return { onPick, onNewGroup, onAddAgent, onClose };
}

beforeEach(() => {
  vi.mocked(listAgents).mockReset();
  vi.mocked(listProjectGroups).mockReset();
  vi.mocked(listAgents).mockResolvedValue({ agents: projectAgents });
  vi.mocked(listProjectGroups).mockResolvedValue(groups);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ChatWithMenu", () => {
  it("lists the project's agents and groups with roles, descriptions and the current check mark", async () => {
    setup({ current: "ui-designer" });

    expect(screen.getByText("Chat with")).toBeTruthy();
    expect(screen.getByText("GROUPS")).toBeTruthy();

    const postman = await screen.findByRole("menuitem", { name: /Postman/ });
    expect(await within(postman).findByText("Postman")).toBeTruthy();
    expect(postman.querySelector(".agent-avatar.avatar-26")).toBeTruthy();
    expect(within(postman).getByText("Lead")).toBeTruthy();
    expect(postman.querySelector(".ck")).toBeNull();

    const designer = await screen.findByRole("menuitem", { name: /UI Designer/ });
    expect(await within(designer).findByText("UI Designer")).toBeTruthy();
    expect(within(designer).getByText("Designs screens")).toBeTruthy();
    expect(designer.getAttribute("aria-current")).toBe("true");
    expect(designer.querySelector(".ck")).toBeTruthy();

    expect(screen.queryByText("Writer")).toBeNull();

    const team = await screen.findByRole("menuitem", { name: /Postmen team/ });
    expect(within(team).getByText("Postmen team")).toBeTruthy();
    expect(within(team).getByText("2 agents · lead answers first")).toBeTruthy();
    expect(team.querySelectorAll(".agent-avatar.avatar-24").length).toBe(2);

    const squad = await screen.findByRole("menuitem", { name: /release-squad/ });
    expect(within(squad).getByText("release-squad")).toBeTruthy();
    expect(within(squad).getByText("2 agents · lead answers first")).toBeTruthy();

    expect(screen.getByRole("menuitem", { name: "New group chat…" })).toBeTruthy();
    expect(screen.getByRole("menuitem", { name: "Add agent to project…" })).toBeTruthy();
  });

  it("picks an agent with the agent payload and closes the menu", async () => {
    const { onPick, onClose } = setup();
    await screen.findByText("QA Engineer");
    fireEvent.click(screen.getByRole("menuitem", { name: /QA Engineer/ }));

    expect(onPick).toHaveBeenCalledWith({ kind: "agent", name: "qa-engineer" });
    expect(onClose).toHaveBeenCalled();
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("picks a group with the group payload and closes the menu", async () => {
    const { onPick } = setup();
    fireEvent.click(await screen.findByRole("menuitem", { name: /Postmen team/ }));

    expect(onPick).toHaveBeenCalledWith({ kind: "group", name: "postmen-team" });
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("runs the New group chat and Add agent actions", async () => {
    const { onNewGroup, onAddAgent } = setup();

    fireEvent.click(await screen.findByRole("menuitem", { name: "New group chat…" }));
    expect(onNewGroup).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Open chat menu" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add agent to project…" }));
    expect(onAddAgent).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("moves with the arrow keys, activates on Enter and closes on Escape", async () => {
    const { onPick, onClose } = setup();
    await screen.findByText("UI Designer");

    const menu = screen.getByRole("menu");
    const items = within(menu).getAllByRole("menuitem");
    expect(document.activeElement).toBe(items[0]);

    fireEvent.keyDown(items[0]!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(items[1]);
    fireEvent.keyDown(items[1]!, { key: "ArrowUp" });
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(items[0]!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(items[1]);

    fireEvent.keyDown(items[1]!, { key: "Enter" });
    expect(onPick).toHaveBeenCalledWith({ kind: "agent", name: "ui-designer" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Open chat menu" }));

    fireEvent.click(screen.getByRole("button", { name: "Open chat menu" }));
    await screen.findByRole("menu");
    const first = within(screen.getByRole("menu")).getAllByRole("menuitem")[0]!;
    fireEvent.keyDown(first, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("menu")).toBeNull();
  });
});
