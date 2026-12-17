import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

/* REQ-ROOM-011: the roster pulse and the cards. The agent list and the live
   rooms store are mocked so the pulse counts and the context action can be
   observed (AC-ROOM-019). */
vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return { ...actual, listAgents: vi.fn(), createAgent: vi.fn() };
});
vi.mock("../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/router")>();
  return { ...actual, getRouter: vi.fn(), getClaudeAgent: vi.fn() };
});
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return { ...actual, listRooms: vi.fn(), openRoomsStream: vi.fn() };
});
vi.mock("../api/workbench", () => ({ listWorkbenchFolders: vi.fn() }));

import { createAgent, listAgents } from "../api/agents";
import { listWorkbenchFolders } from "../api/workbench";
import type { Agent } from "../api/agents";
import { listRooms, openRoomsStream } from "../api/rooms";
import { getRouter } from "../api/router";
import type { RoomRow } from "../api/rooms";
import { AgentsPage, CreateAgentDialog } from "./agents";

function agent(overrides: Partial<Agent> = {}): Agent {
  return {
    name: "dana",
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

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Active 2 min ago",
      since: 0,
      session_id: "",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function installRows(rows: RoomRow[]): void {
  vi.mocked(openRoomsStream).mockImplementation((handlers) => {
    handlers.onRooms(rows);
    handlers.onState?.(true);
    return { close: () => {} };
  });
}

beforeEach(() => {
  vi.mocked(listAgents).mockResolvedValue({ agents: [] });
  installRows([]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Agents roster (AC-ROOM-019)", () => {
  it("shows the pulse counts and links the waiting action to its room", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [
        agent({ name: "dana", title: "Finance", color: "success" }),
        agent({ name: "cody", title: "Coding", color: "blue" }),
        agent({ name: "lana", title: "Assistant", color: "brand", default: true }),
        agent({ name: "opi", title: "Ops", color: "gray" }),
      ],
    });
    installRows([
      room({
        name: "dana",
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since: 0,
          session_id: "s1",
        },
        turns_7d: 64,
      }),
      room({
        name: "cody",
        presence: {
          state: "working",
          label: "Running bash",
          since: 0,
          session_id: "s2",
        },
        turns_7d: 23,
      }),
      room({
        name: "lana",
        presence: {
          state: "online",
          label: "Active 2 min ago",
          since: 0,
          session_id: "s3",
        },
        turns_7d: 41,
      }),
      room({
        name: "opi",
        presence: {
          state: "online",
          label: "Active 5 min ago",
          since: 0,
          session_id: "s4",
        },
        turns_7d: 7,
      }),
    ]);

    render(<AgentsPage />);

    expect(await screen.findByText("1 working")).toBeTruthy();
    expect(screen.getByText("1 waiting for you")).toBeTruthy();
    expect(screen.getByText("2 online")).toBeTruthy();
    expect(screen.getByText("Team did 135 tasks this week")).toBeTruthy();

    const answer = screen.getByRole("link", {
      name: "Answer dana",
    }) as HTMLAnchorElement;
    expect(answer.getAttribute("href")).toBe("#/chats/dana");
  });

  it("renders a card per agent and the hire card", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [agent({ name: "dana", title: "Finance" })],
    });
    installRows([room({ name: "dana" })]);

    render(<AgentsPage />);

    expect(await screen.findByRole("link", { name: "dana" })).toBeTruthy();
    expect(screen.getByText("Finance")).toBeTruthy();
    expect(screen.getByText("Hire a new agent")).toBeTruthy();
  });
});

/* The create dialog splits the human name from the ID: the name people see is
   free text and the ID is filled in from it until the owner edits the ID. */
describe("Create agent dialog", () => {
  beforeEach(() => {
    window.location.hash = "#/agents";
    /* jsdom has no modal dialog implementation. */
    HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
      this.open = true;
    };
    HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
      this.open = false;
    };
    vi.mocked(listAgents).mockResolvedValue({ agents: [] });
    installRows([]);
  });

  it("slugs the name into the ID and sends both", async () => {
    vi.mocked(createAgent).mockResolvedValue({
      name: "omnix-lead",
      restart_required: true,
    });
    render(<AgentsPage />);

    fireEvent.click(await screen.findByRole("button", { name: "Hire an agent" }));

    const name = screen.getByLabelText(/^Name/) as HTMLInputElement;
    fireEvent.change(name, { target: { value: "Omnix Lead" } });
    expect(screen.queryByLabelText(/^ID/)).toBeNull();
    expect(screen.queryByRole("group", { name: "Working style" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Working folder" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));

    await waitFor(() => {
      expect(vi.mocked(createAgent)).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "omnix-lead",
          display_name: "Omnix Lead",
          template: "assistant",
          permission: "ask",
        })
      );
    });
    await waitFor(() => expect(window.location.hash).toBe("#/chats/omnix-lead?restart=1"));
  });

  it("shows examples for each style and only saves the folder the user confirms", async () => {
    const onClose = vi.fn();
    vi.mocked(createAgent).mockResolvedValue({ name: "dev", restart_required: false });
    vi.mocked(listWorkbenchFolders).mockImplementation(async (path) => path === "/home/me/site" ? {
      path, display: "~/site", parent: "/home/me", entries: [],
    } : {
      path: "/home/me", display: "~", parent: "",
      entries: [{ name: "site", path: "/home/me/site", git: true }],
    });
    render(<CreateAgentDialog onClose={onClose} />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "dev" } });
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    const roles = within(screen.getByRole("group", { name: "Working style" }));
    expect(roles.getByRole("radio", { name: /Everyday help.*draft messages/, checked: true })).toBeTruthy();
    expect(roles.getByRole("radio", { name: /Step-by-step tasks.*report back/ })).toBeTruthy();
    fireEvent.click(roles.getByRole("radio", { name: /Coding.*run tests/ }));
    expect(screen.getByText(/choose the folder that contains your code/)).toBeTruthy();
    expect(screen.getByText(/Lana creates a separate folder/)).toBeTruthy();
    expect(listWorkbenchFolders).not.toHaveBeenCalled();
    const browse = screen.getByRole("button", { name: "Choose folder" });
    fireEvent.click(browse);
    fireEvent.click(await screen.findByRole("button", { name: "site" }));
    await screen.findByText("~/site");
    fireEvent.click(screen.getByRole("button", { name: "Go to parent folder" }));
    await screen.findByText("Home");
    fireEvent.click(screen.getByRole("button", { name: "site" }));
    await screen.findByText("No subfolders here.");
    fireEvent.click(screen.getByRole("button", { name: "Use folder" }));
    expect(screen.getByText("~/site")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Change folder" }));
    const picker = screen.getByRole("dialog", { name: "Choose a working folder" });
    fireEvent.click(within(picker).getByText("Enter path"));
    fireEvent.change(screen.getByLabelText("Folder path"), { target: { value: "~/other" } });
    fireEvent(picker, new Event("cancel", { cancelable: true }));
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog", { name: "Choose a working folder" })).toBeNull();
    expect(createAgent).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({
      name: "dev", template: "coder", workspace: "~/site", permission: "ask",
    })));
  });

  it("supports a manual path when browsing fails and can restore the automatic folder", async () => {
    vi.mocked(createAgent).mockResolvedValue({ name: "writer", restart_required: false });
    vi.mocked(listWorkbenchFolders).mockRejectedValue(new Error("Unavailable"));
    render(<CreateAgentDialog onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "writer" } });
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    fireEvent.click(screen.getByRole("button", { name: "Choose folder" }));
    await screen.findByText(/Can’t open this folder/);
    fireEvent.click(screen.getByRole("button", { name: "Enter path" }));
    const path = screen.getByLabelText("Folder path");
    fireEvent.change(path, { target: { value: " /Volumes/Reports " } });
    fireEvent.keyDown(path, { key: "Enter" });
    expect(screen.getByText("/Volumes/Reports")).toBeTruthy();
    expect(createAgent).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    expect(screen.getByText("Automatic")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({ workspace: "" })));
  });

  it("previews the built-in instructions and edits a copy without losing the draft", async () => {
    vi.mocked(createAgent).mockResolvedValue({ name: "editor", restart_required: false });
    render(<CreateAgentDialog onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Editor" } });
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    fireEvent.click(screen.getByRole("button", { name: "View instructions" }));
    expect(screen.getByText(/You are Editor, a personal assistant/)).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: /Coding/ }));
    expect(screen.getByText(/You are Editor, a coding assistant/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Customize" }));
    const field = screen.getByLabelText("Custom instructions") as HTMLTextAreaElement;
    expect(field.value).toContain("Read the relevant code");
    fireEvent.change(field, { target: { value: "You are {{name}}. Always explain your tests." } });
    fireEvent.click(screen.getByRole("radio", { name: /Everyday help/ }));
    expect(screen.getByText(/You are Editor, a personal assistant/)).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: /Custom/ }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Reviewer" } });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/editor"));
    expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({
      name: "reviewer", template: "assistant", instructions: "You are Reviewer. Always explain your tests.",
    }));
  });

  it("requires instructions for a custom style and never sends unused drafts", async () => {
    vi.mocked(createAgent).mockResolvedValue({ name: "writer", restart_required: false });
    render(<CreateAgentDialog onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Writer" } });
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    fireEvent.click(screen.getByRole("radio", { name: /Custom/ }));
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    expect(screen.getByText(/Write some instructions/)).toBeTruthy();
    expect(createAgent).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("Custom instructions"), { target: { value: "Draft only." } });
    fireEvent.click(screen.getByRole("radio", { name: /Step-by-step tasks/ }));
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/writer"));
    expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({ template: "worker" }));
    expect(vi.mocked(createAgent).mock.calls[0]?.[0]).not.toHaveProperty("instructions");
  });

  it("routes a second agent with the same display name to its own room", async () => {
    vi.mocked(listAgents).mockResolvedValue({ agents: [agent({ name: "writer" })] });
    vi.mocked(createAgent).mockResolvedValue({ name: "writer-2", restart_required: false });
    render(<AgentsPage />);
    await screen.findByText("Hire a new agent");
    vi.mocked(listRooms).mockClear();
    fireEvent.click(screen.getByRole("button", { name: "Hire an agent" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Writer" } });
    fireEvent.change(screen.getByLabelText(/What should this agent do/), { target: { value: "  Edit news. " } });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/writer-2"));
    expect(listRooms).toHaveBeenCalled();
    expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({
      name: "writer-2", display_name: "Writer", job: "Edit news.",
    }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

/* Spec 39 (REQ-CCT-009, AC-CCT-011): no engine choice; a Claude Code model
   is picked like any other model. */
describe("Claude Code models", () => {
  beforeEach(() => {
    HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
      this.open = true;
    };
    HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
      this.open = false;
    };
    vi.mocked(getRouter).mockResolvedValue({
      version: "v1",
      providers: [],
      combos: [],
      cooling: [],
      proxy: { enabled: false, base_url: "" },
      choices: [
        { value: "deepseek/deepseek-flash", label: "DeepSeek Flash", group: "deepseek" },
        { value: "claude-code/opus", label: "Claude Code · Opus (latest)", group: "Claude Code" },
      ],
    });
  });

  it("creates a lana agent with a Claude Code model and no runtime or provider", async () => {
    vi.mocked(createAgent).mockResolvedValue({ name: "claude", restart_required: false });
    const onCreated = vi.fn();
    render(<CreateAgentDialog onClose={() => {}} onCreated={onCreated} />);

    fireEvent.change(screen.getByRole("textbox", { name: /Name/ }), {
      target: { value: "claude" },
    });
    expect(screen.queryByRole("radio", { name: "Claude Agent" })).toBeNull();
    expect(screen.queryByText("Runtime")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    expect(screen.getByRole("group", { name: "Working style" })).toBeTruthy();
    expect(screen.queryByText(/Runs in Claude Code/)).toBeNull();
    fireEvent.click(screen.getByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "Claude Code · Opus (latest)" }));
    expect(screen.getByText(/Runs in Claude Code with your Claude plan/)).toBeTruthy();
    expect(screen.getByRole("radiogroup", { name: "Reasoning effort" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));

    await waitFor(() => {
      expect(onCreated).toHaveBeenCalledWith("claude", false);
    });
    const body = vi.mocked(createAgent).mock.calls[0]?.[0];
    expect(body).toEqual({
      name: "claude",
      permission: "ask",
      template: "assistant",
      workspace: "",
      model: "claude-code/opus",
    });
    expect(screen.queryByText(/Login with Claude/i)).toBeNull();
  });

  it("marks an agent that runs in Claude Code with the Claude logo", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [agent({ name: "claude", provider: "claude-code", model: "claude-code/opus", claude_code: true })],
    });
    installRows([room({ name: "claude" })]);
    render(<AgentsPage />);
    expect(await screen.findByText("claude-code/opus")).toBeTruthy();
    const badge = document.querySelector(".rt-cc-badge") as HTMLElement;
    expect(badge.textContent).toBe("Claude Code");
    expect(badge.querySelector('[data-logo="claude"]')).toBeTruthy();
    expect(screen.queryByText(/Claude Agent/)).toBeNull();
  });
});
