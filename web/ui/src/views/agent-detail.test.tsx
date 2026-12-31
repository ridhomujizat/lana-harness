import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

/* The network calls of the General tab are mocked so the model picker, the
   Thinking select, and the legacy banner can be observed (REQ-MDL-012,
   REQ-MDL-020). */
vi.mock("../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/agents")>();
  return {
    ...actual,
    listAgents: vi.fn(),
    loadAgentTab: vi.fn(),
    duplicateAgent: vi.fn(),
    deleteAgent: vi.fn(),
    updateAgent: vi.fn(),
  };
});
vi.mock("../api/settings", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/settings")>();
  return { ...actual, getConfig: vi.fn(), listProviders: vi.fn() };
});
vi.mock("../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/router")>();
  return { ...actual, getRouter: vi.fn(), getClaudeAgent: vi.fn() };
});
vi.mock("../api/models", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/models")>();
  return { ...actual, getModels: vi.fn() };
});
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, createSession: vi.fn() };
});
vi.mock("../api/teams", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/teams")>();
  return { ...actual, configVersion: vi.fn() };
});
vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return {
    ...actual,
    getAgentOverview: vi.fn(),
    listRooms: vi.fn(),
    openRoomsStream: vi.fn(),
  };
});
vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    getAgentDesk: vi.fn(),
    listProjects: vi.fn(),
    createProject: vi.fn(),
    updateProject: vi.fn(),
  };
});
vi.mock("../api/workbench-options", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-options")>();
  return { ...actual, getWorkbenchOptions: vi.fn() };
});

import { deleteAgent, duplicateAgent, listAgents, loadAgentTab, updateAgent } from "../api/agents";
import { configVersion } from "../api/teams";
import type { Agent } from "../api/agents";
import { getAgentDesk, listProjects } from "../api/projects";
import { getModels } from "../api/models";
import { createSession } from "../api/sessions";
import type { ModelsResponse } from "../api/models";
import { getAgentOverview, openRoomsStream } from "../api/rooms";
import type { AgentOverview as AgentOverviewData } from "../api/rooms";
import { getConfig } from "../api/settings";
import type { GetConfigResponse } from "../api/settings";
import { getClaudeAgent, getRouter } from "../api/router";
import type { ClaudeAccount, RouterOverview } from "../api/router";
import { getWorkbenchOptions } from "../api/workbench-options";
import { AgentDetailPage } from "./agent-detail";
import { resetAvatarStore, setAgentAvatar } from "../lib/avatar-store";
import { sampleAvatar } from "../test/pixel-sample";

function baseAgent(overrides: Partial<Agent>): Agent {
  return {
    name: "coder",
    kind: "agent",
    title: "",
    color: "brand",
    model: "deepseek-flash",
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

const CATALOG: ModelsResponse = {
  models: [
    {
      id: "deepseek-flash",
      name: "DeepSeek Flash",
      description: "Fast DeepSeek model with thinking.",
      context_window: 1048576,
      legacy: false,
      replacement: "",
      thinking: "deepseek",
      default_effort: "high",
    },
    {
      id: "deepseek-chat",
      name: "DeepSeek Chat",
      description: "Legacy DeepSeek model served without thinking.",
      context_window: 128000,
      legacy: true,
      replacement: "deepseek-flash",
      thinking: "",
      default_effort: "",
    },
  ],
  efforts: [
    { value: "off", description: "Use for simple tasks that do not need reasoning." },
    { value: "low", description: "Prefer for routine or latency-sensitive tasks." },
    { value: "high", description: "The default balance for most tasks." },
    { value: "max", description: "Reserve for the hardest quality-first tasks." },
  ],
};

function configFor(model: string): GetConfigResponse {
  return {
    version: "v1",
    loaded_version: "v1",
    restart_required: false,
    validation: { ok: true, errors: [] },
    raw: "",
    settings: {
      providers: {
        deepseek: { kind: "openai_compat", base_url: "https://api.deepseek.com/v1" },
      },
      agents: { coder: { provider: "deepseek", model } },
      routes: [],
      channels: {},
      mcp: {},
      modules: [],
    },
  };
}

/* GET /v1/router (API-RTR-008): two combos and three providers. */
const ROUTER: RouterOverview = {
  version: "v1",
  providers: [],
  combos: [],
  cooling: [],
  proxy: { enabled: false, base_url: "" },
  choices: [
    { value: "anthropic/claude-sonnet-5-5", label: "Claude Sonnet 5.5", group: "anthropic" },
    { value: "coding", label: "coding", group: "Combos" },
    { value: "deepseek/deepseek-flash", label: "DeepSeek Flash", group: "deepseek" },
    { value: "deepseek/deepseek-chat", label: "DeepSeek Chat", group: "deepseek" },
    { value: "fast", label: "fast", group: "Combos" },
    { value: "openrouter/openai/gpt-5-mini", label: "GPT-5 mini", group: "openrouter" },
  ],
};

function mockAgent(model: string): void {
  vi.mocked(listAgents).mockResolvedValue({ agents: [baseAgent({ model })] });
  vi.mocked(getConfig).mockResolvedValue(configFor(model));
  vi.mocked(getRouter).mockResolvedValue(ROUTER);
  vi.mocked(getModels).mockResolvedValue(CATALOG);
}

function load(model: string): void {
  mockAgent(model);
  render(<AgentDetailPage name="coder" tab="general" />);
}

function overviewData(): AgentOverviewData {
  return {
    name: "coder",
    kind: "agent",
    title: "Coding",
    color: "brand",
    persona_line: "",
    created_at: Date.now() - 86400000,
    presence: { state: "resting", label: "Resting", since: 0, session_id: "" },
    now: null,
    activity: [],
    week: { days: [], turns: 0, questions: 0, notes: 0, tokens: 0 },
    memory: { entries: [], total: 0 },
    job: "",
    looks_after: { channels: [], teams: [] },
  };
}

afterEach(() => {
  vi.clearAllMocks();
});

describe("agent working folder", () => {
  it.each([false, true])("restores the default and respects restart_required=%s", async (restart) => {
    mockAgent("deepseek-flash");
    vi.mocked(loadAgentTab).mockResolvedValue({
      version: "v1", agent: { workspace: "~/website" }, row: {},
    });
    vi.mocked(getAgentDesk).mockResolvedValue({
      path: "/Users/ridho/.lana/workspaces/coder",
      items: [],
      detected: [],
      projects: [],
    });
    vi.mocked(listProjects).mockResolvedValue([]);
    vi.mocked(updateAgent).mockResolvedValue({ name: "coder", version: "v2", restart_required: restart });
    render(<AgentDetailPage name="coder" tab="workspace" />);
    expect(await screen.findByRole("tab", { name: "Desk & projects" })).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "Working folder" })).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: /Desk folder/ }));
    await screen.findByText("~/website");
    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    fireEvent.click(screen.getByRole("button", { name: "Revert" }));
    expect(screen.getByText("~/website")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText(/Working folder saved/);
    expect(updateAgent).toHaveBeenCalledWith("coder", { workspace: "" }, "v1");
    expect(Boolean(screen.queryByRole("link", { name: /Restart Lana/ }))).toBe(restart);
  });
});

describe("agent model settings", () => {
  /* REQ-MDL-012: a legacy model shows the banner and the one-click switch. */
  it("shows the legacy banner and switches the model field", async () => {
    load("deepseek-chat");

    expect(
      await screen.findByText("Legacy model — switch to deepseek-flash")
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Switch to deepseek-flash" })
    );
    expect(
      screen.queryByText("Legacy model — switch to deepseek-flash")
    ).toBeNull();
    /* The Gr8r Select is a combobox button; its label is the catalog name. */
    expect(
      screen.getByRole("combobox", { name: "Model" }).textContent
    ).toContain("DeepSeek Flash");
  });

  /* REQ-MDL-020 + spec 76: a legacy provider/model pair falls back to the
     catalog's Thinking levels, with the descriptions as tooltips. */
  it("shows the effort control with catalog levels for a thinking model", async () => {
    load("deepseek-flash");

    const group = await screen.findByRole("radiogroup", { name: "Reasoning effort" });
    const radios = Array.from(group.querySelectorAll('[role="radio"]'));
    expect(radios.map((node) => node.textContent)).toEqual([
      "Default (High)",
      "Off",
      "Low",
      "High",
      "Max",
    ]);
    expect(screen.getByRole("radio", { name: "Default (High)" }).getAttribute("aria-checked")).toBe("true");
    expect(screen.getByRole("radio", { name: "Low" }).getAttribute("title")).toBe(
      "Prefer for routine or latency-sensitive tasks."
    );
  });

  it("hides the effort control for a non-thinking model", async () => {
    load("deepseek-chat");

    await screen.findByText("Legacy model — switch to deepseek-flash");
    expect(screen.queryByRole("radiogroup", { name: "Reasoning effort" })).toBeNull();
  });

  /* REQ-MDL-020: a model outside the router choices stays selected in the
     free-text field instead of being dropped. */
  it("keeps an unknown model in the free-text field", async () => {
    mockRouterAgent("my-custom-model");
    render(<AgentDetailPage name="coder" tab="general" />);

    const input = (await screen.findByLabelText("Custom model id")) as HTMLInputElement;
    expect(input.value).toBe("my-custom-model");
  });

  /* A legacy agent (provider + raw model) keeps showing its saved pair. */
  it("shows a legacy provider and model as the current choice", async () => {
    load("my-custom-model");

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(model.textContent).toContain("my-custom-model · deepseek");
  });
});

function mockRouterAgent(model: string): void {
  vi.mocked(listAgents).mockResolvedValue({
    agents: [baseAgent({ model, provider: "" })],
  });
  vi.mocked(getConfig).mockResolvedValue({
    ...configFor(model),
    settings: { ...configFor(model).settings, agents: { coder: { model } } },
  });
  vi.mocked(getRouter).mockResolvedValue(ROUTER);
  vi.mocked(getModels).mockResolvedValue(CATALOG);
}

/* Spec 37 (AC-RTR-024): combos first, then models grouped by provider; the
   save writes model with no provider key. */
describe("agent router model picker (AC-RTR-024)", () => {
  it("lists combos first, then models grouped by provider", async () => {
    mockRouterAgent("coding");
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(model.textContent).toContain("coding");
    fireEvent.click(model);
    const listbox = await screen.findByRole("listbox");
    const groups = Array.from(listbox.querySelectorAll('[role="group"]')).map(
      (node) => node.getAttribute("aria-label")
    );
    expect(groups).toEqual(["Combos", "anthropic", "deepseek", "openrouter"]);
    const options = screen
      .getAllByRole("option")
      .map((node) => node.getAttribute("data-value"));
    expect(options.slice(0, 2)).toEqual(["coding", "fast"]);
    expect(options.indexOf("deepseek/deepseek-flash")).toBeGreaterThan(
      options.indexOf("anthropic/claude-sonnet-5-5")
    );
  });

  it("saves the picked address without a provider key", async () => {
    mockRouterAgent("coding");
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: false,
    });
    render(<AgentDetailPage name="coder" tab="general" />);

    fireEvent.click(await screen.findByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "DeepSeek Flash" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
        "coder",
        { model: "deepseek/deepseek-flash" },
        "v1"
      );
    });
    const patch = vi.mocked(updateAgent).mock.calls[0]?.[1] ?? {};
    expect("provider" in patch).toBe(false);
  });

  it("clears the provider of a legacy agent that picks a combo", async () => {
    load("deepseek-flash");
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: false,
    });

    fireEvent.click(await screen.findByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "fast" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
        "coder",
        { provider: "", model: "fast" },
        "v1"
      );
    });
  });
});

/* Spec 39 (REQ-CCT-009, AC-CCT-011): no engine choice; Claude Code models are
   router choices, and the agent form shows the Claude Code note. */
const CLAUDE_ROUTER: RouterOverview = {
  ...ROUTER,
  choices: [
    ...ROUTER.choices,
    { value: "claude-code/opus", label: "Claude Code · Opus (latest)", group: "Claude Code" },
    { value: "claude-code/claude-opus-5-5", label: "Claude Code · Opus 5.5", group: "Claude Code" },
  ],
};

function claudeAccount(name: string, email: string): ClaudeAccount {
  return {
    name,
    builtin: name === "claude-code",
    config_dir: "",
    binary: "/usr/local/bin/claude",
    version: "2.1.319",
    version_ok: true,
    logged_in: true,
    email,
    plan: "max",
    auth_method: "claude.ai",
    error: "",
    running: 0,
    queued: 0,
    login_command: "",
    windows: [],
    agents: [],
    combos: [],
    label: "",
    display_name: email || name,
    sign_in: { state: "idle", error: "", started_at: null, finished_at: null },
  };
}

describe("Claude Code as a model (AC-CCT-011)", () => {
  it("has no engine choice and saves the Claude Code address alone", async () => {
    mockRouterAgent("coding");
    vi.mocked(getRouter).mockResolvedValue(CLAUDE_ROUTER);
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: false,
    });
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(screen.queryByRole("radio", { name: "Claude Agent" })).toBeNull();
    expect(screen.queryByText("Engine")).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "Reasoning effort" })).toBeNull();
    fireEvent.click(model);
    fireEvent.click(await screen.findByRole("option", { name: "Claude Code · Opus (latest)" }));

    expect(
      screen.getByText(/Runs in Claude Code with your Claude plan\. Claude Code uses its own file and shell tools; lana's memory, knowledge, calendar, workflow and other tools come in through MCP\. Max steps and compaction settings don't apply\./)
    ).toBeTruthy();
    expect(screen.getByRole("radiogroup", { name: "Reasoning effort" })).toBeTruthy();
    expect(screen.getByRole("link", { name: /Allow scheduled runs on claude-code/ }).getAttribute("href")).toBe(
      "#/router/providers/claude-code"
    );
    expect(screen.queryByText(/Login with Claude/i)).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith("coder", { model: "claude-code/opus" }, "v1");
    });
    const patch = vi.mocked(updateAgent).mock.calls[0]?.[1] ?? {};
    expect("runtime" in patch).toBe(false);
    expect("provider" in patch).toBe(false);
  });

  it("shows a legacy runtime agent as its address with every tab, and saves the address", async () => {
    vi.mocked(listAgents).mockResolvedValue({
      agents: [
        baseAgent({
          model: "claude-code/opus",
          provider: "claude-code",
          runtime: "claude-code",
          claude_code: true,
        }),
      ],
    });
    vi.mocked(getConfig).mockResolvedValue({
      ...configFor("opus"),
      settings: {
        ...configFor("opus").settings,
        agents: { coder: { runtime: "claude-code", model: "opus" } },
      },
    });
    vi.mocked(getRouter).mockResolvedValue(CLAUDE_ROUTER);
    vi.mocked(updateAgent).mockResolvedValue({ name: "coder", version: "v2", restart_required: false });
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(model.textContent).toContain("Claude Code · Opus (latest)");
    expect(screen.getByRole("tab", { name: "Tools" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Instructions & memory" })).toBeTruthy();
    expect(screen.getByText("Claude Code", { selector: ".rt-cc-badge span" })).toBeTruthy();
    expect(screen.queryByText("Claude Agent")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith("coder", { model: "claude-code/opus" }, "v1");
    });
  });

  it("lists each Claude Code model once and picks the account under it", async () => {
    mockRouterAgent("claude-code/opus");
    vi.mocked(getRouter).mockResolvedValue({
      ...CLAUDE_ROUTER,
      choices: [
        ...CLAUDE_ROUTER.choices,
        { value: "claude-work/opus", label: "Claude Code (claude-work) · Opus (latest)", group: "Claude Code" },
      ],
    });
    vi.mocked(getClaudeAgent).mockResolvedValue({
      configured_agents: [],
      binary: "/usr/local/bin/claude",
      version: "2.1.319",
      version_ok: true,
      logged_in: true,
      auth_method: "claude.ai",
      error: "",
      running: 0,
      queued: 0,
      max_concurrent: 2,
      accounts: [claudeAccount("claude-code", "me@home.dev"), claudeAccount("claude-work", "me@work.dev")],
    });
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    await waitFor(() => expect(vi.mocked(getClaudeAgent)).toHaveBeenCalled());
    fireEvent.click(model);
    const listbox = await screen.findByRole("listbox");
    await waitFor(() => {
      const groups = Array.from(listbox.querySelectorAll('[role="group"]')).map((node) =>
        node.getAttribute("aria-label")
      );
      expect(groups.filter((group) => String(group).startsWith("Claude Code"))).toEqual(["Claude Code"]);
    });
    const claude = listbox.querySelector('[aria-label="Claude Code"]') as HTMLElement;
    expect(claude.querySelector('[data-logo="claude"]')).toBeTruthy();
    expect(within(claude).getAllByRole("option", { name: /Opus \(latest\)/ })).toHaveLength(1);
    fireEvent.keyDown(document.activeElement || document.body, { key: "Escape" });

    const account = await screen.findByRole("combobox", { name: "Account" });
    expect(account.textContent).toContain("me@home.dev");
    fireEvent.click(account);
    fireEvent.click(await screen.findByRole("option", { name: /me@work\.dev/ }));
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Account" }).textContent).toContain("me@work.dev")
    );
  });
});

/* The save footer always states when the changes land; the restart notice is
   driven by the save response's restart_required flag. */
describe("agent save notice", () => {
  it("always says changes apply from the next turn, with no restart notice", async () => {
    load("deepseek-flash");

    expect(
      await screen.findByText("Changes apply from the next turn.")
    ).toBeTruthy();
    expect(screen.queryByText(/Some changes need a daemon restart/)).toBeNull();
  });

  it("shows the restart notice only after a save that needs a restart", async () => {
    load("deepseek-flash");

    const model = await screen.findByRole("combobox", { name: "Model" });
    fireEvent.click(model);
    fireEvent.click(await screen.findByRole("option", { name: "DeepSeek Chat" }));
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: true,
    });

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(
      await screen.findByText(/Some changes need a daemon restart/)
    ).toBeTruthy();
    expect(
      screen.getByRole("link", {
        name: "Restart the daemon in Settings › General",
      })
    ).toBeTruthy();
    expect(screen.getByText("Changes saved.")).toBeTruthy();
  });
});

/* REQ-ROOM-009: the General tab writes the title and the color (AC-ROOM-014). */
describe("agent profile fields", () => {
  it("respects the roster's saved memory switch even when the config view omits it", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(listAgents).mockResolvedValue({
      agents: [baseAgent({ toolset: "standard", memory_capture: false })],
    });
    vi.mocked(updateAgent).mockResolvedValue({ name: "coder", version: "v2", restart_required: false });
    render(<AgentDetailPage name="coder" tab="general" />);
    const toggle = await screen.findByRole("checkbox", { name: "Remember automatically" });
    expect((toggle as HTMLInputElement).checked).toBe(false);
    fireEvent.click(toggle);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(updateAgent).toHaveBeenCalledWith("coder", { memory_capture: true }, "v1"));
  });

  it("sends the title and the color in the PUT", async () => {
    load("deepseek-flash");

    const title = (await screen.findByLabelText("Title")) as HTMLInputElement;
    fireEvent.change(title, { target: { value: "Finance" } });
    fireEvent.click(screen.getByRole("radio", { name: "success" }));
    vi.mocked(updateAgent).mockResolvedValue({
      name: "coder",
      version: "v2",
      restart_required: false,
    });

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
        "coder",
        { title: "Finance", color: "success" },
        "v1"
      );
    });
  });
});

/* REQ-WEB-047: the Overview tab shows only the hero, so the legacy header must
   not duplicate the agent above it. The other tabs keep the header, and its
   avatar uses the new AgentFace with the agent's resolved color. */
describe("agent detail header (REQ-WEB-047)", () => {
  it("hides the legacy header on the Overview tab and keeps it on General", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(openRoomsStream).mockImplementation((handlers) => {
      handlers.onRooms([]);
      handlers.onState?.(true);
      return { close: () => {} };
    });
    vi.mocked(getAgentOverview).mockResolvedValue(overviewData());

    const overviewRender = render(
      <AgentDetailPage name="coder" tab="overview" />
    );
    await screen.findByRole("tab", { name: "Overview" });
    const overviewHeader = overviewRender.container.querySelector(
      ".agent-detail-header"
    );
    expect(overviewHeader).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Start session" })
    ).toBeNull();
    overviewRender.unmount();

    const generalRender = render(
      <AgentDetailPage name="coder" tab="general" />
    );
    await screen.findByLabelText("Title");
    const generalHeader = generalRender.container.querySelector(
      ".agent-detail-header"
    );
    expect(generalHeader).toBeTruthy();
    expect(generalHeader?.querySelector(".av")).toBeTruthy();
    expect(generalHeader?.querySelector(".agent-avatar")).toBeNull();
  });

  it("keeps chat visible and groups secondary actions in a keyboard-accessible menu", async () => {
    load("deepseek-flash");
    const chat = await screen.findByRole("link", { name: "Chat with coder" });
    expect(chat.getAttribute("href")).toBe("#/chats/coder");
    expect(screen.queryByRole("link", { name: "Settings" })).toBeNull();
    expect(screen.queryByRole("menu")).toBeNull();
    const more = screen.getByRole("button", { name: "More agent actions" });
    fireEvent.click(more);
    const items = within(screen.getByRole("menu")).getAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual(["Start session", "Duplicate agent", "Pin to sidebar", "Delete agent"]);
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(items[0]!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(items[1]);
    fireEvent.keyDown(items[1]!, { key: "Escape" });
    expect(document.activeElement).toBe(more);
    expect(screen.queryByRole("menu")).toBeNull();
    vi.mocked(createSession).mockRejectedValueOnce(new Error("Session unavailable"));
    fireEvent.click(more);
    fireEvent.click(screen.getByRole("menuitem", { name: "Start session" }));
    expect(screen.queryByRole("menu")).toBeNull();
    expect(await screen.findByText("Could not start a session")).toBeTruthy();
    expect(createSession).toHaveBeenCalledWith("coder", "deepseek:deepseek-flash");
  });
});

/* Spec 43: the General tab shows the agent's generated avatar with the
   Generate avatar button, and a hex color shows as the Custom swatch. */
describe("agent avatar on the General tab (spec 43)", () => {
  afterEach(() => {
    resetAvatarStore();
  });

  it("shows the sprite, the custom color, and opens the dialog", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(listAgents).mockResolvedValue({
      agents: [baseAgent({ model: "deepseek-flash", color: "#12b5a6", avatar: sampleAvatar() })],
    });
    setAgentAvatar("coder", sampleAvatar(), "#12b5a6", "saved");
    const { container } = render(<AgentDetailPage name="coder" tab="general" />);
    await screen.findByLabelText("Title");

    const row = container.querySelector(".agent-avatar-edit");
    expect(row?.querySelector(".av.has-pixel svg.px-sprite")).toBeTruthy();
    const custom = screen.getByRole("radio", { name: "#12b5a6" }) as HTMLInputElement;
    expect(custom.checked).toBe(true);

    /* The header and the General row each have a way into the dialog. */
    const buttons = screen.getAllByRole("button", { name: "Edit avatar" });
    expect(buttons.length).toBe(2);
    fireEvent.click(buttons[1] as HTMLElement);
    expect(await screen.findByRole("dialog", { name: "Agent avatar" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reset to default" })).toBeTruthy();
  });
});

/* Spec 76 (REQ-MES-005, REQ-MES-006): Antigravity lists base models with
   their effort levels; the effort control sits beside the model picker. */
const AGY_ROUTER: RouterOverview = {
  ...ROUTER,
  choices: [
    ...ROUTER.choices,
    {
      value: "antigravity/gemini-4-neon",
      label: "Gemini 4 Neon",
      group: "Antigravity",
      efforts: ["low", "medium", "high", "xhigh"],
      default_effort: "high",
    },
    {
      value: "antigravity/gpt-oss-120b",
      label: "GPT-OSS 120B",
      group: "Antigravity",
      efforts: ["medium"],
      default_effort: "medium",
    },
  ],
};

function mockAgyAgent(model: string, effort: string): void {
  vi.mocked(listAgents).mockResolvedValue({
    agents: [baseAgent({ model, provider: "", reasoning_effort: effort })],
  });
  vi.mocked(getConfig).mockResolvedValue({
    ...configFor(model),
    settings: {
      ...configFor(model).settings,
      agents: { coder: { model, reasoning_effort: effort } },
    },
  });
  vi.mocked(getRouter).mockResolvedValue(AGY_ROUTER);
  vi.mocked(getModels).mockResolvedValue({ models: [], efforts: [] });
  vi.mocked(updateAgent).mockResolvedValue({ name: "coder", version: "v2", restart_required: false });
}

function effortRadios(): string[] {
  const group = screen.getByRole("radiogroup", { name: "Reasoning effort" });
  return Array.from(group.querySelectorAll('[role="radio"]')).map((node) => node.textContent || "");
}

describe("model and effort as two choices (spec 76)", () => {
  it("shows an Antigravity base model with its levels", async () => {
    mockAgyAgent("antigravity/gemini-4-neon", "xhigh");
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(model.textContent).toContain("Gemini 4 Neon");
    expect(effortRadios()).toEqual(["Default (High)", "Low", "Medium", "High", "Extra high"]);
    expect(screen.getByRole("radio", { name: "Extra high" }).getAttribute("aria-checked")).toBe("true");
  });

  it("updates the levels on a model switch and resets a level the new model lacks", async () => {
    mockAgyAgent("antigravity/gemini-4-neon", "xhigh");
    render(<AgentDetailPage name="coder" tab="general" />);

    fireEvent.click(await screen.findByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "GPT-OSS 120B" }));
    expect(effortRadios()).toEqual(["Default (Medium)", "Medium"]);
    expect(screen.getByRole("radio", { name: "Default (Medium)" }).getAttribute("aria-checked")).toBe(
      "true"
    );

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
        "coder",
        { model: "antigravity/gpt-oss-120b", reasoning_effort: "" },
        "v1"
      );
    });
  });

  it("keeps a level the new model lists", async () => {
    mockAgyAgent("antigravity/gemini-4-neon", "medium");
    render(<AgentDetailPage name="coder" tab="general" />);

    fireEvent.click(await screen.findByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "GPT-OSS 120B" }));
    expect(screen.getByRole("radio", { name: "Medium" }).getAttribute("aria-checked")).toBe("true");

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => {
      expect(vi.mocked(updateAgent)).toHaveBeenCalledWith(
        "coder",
        { model: "antigravity/gpt-oss-120b" },
        "v1"
      );
    });
  });

  it("hides the control for a model without levels", async () => {
    mockAgyAgent("antigravity/gemini-4-neon", "");
    render(<AgentDetailPage name="coder" tab="general" />);

    fireEvent.click(await screen.findByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "GPT-5 mini" }));
    expect(screen.queryByRole("radiogroup", { name: "Reasoning effort" })).toBeNull();
  });

  it("shows a saved level the model does not list until it is changed", async () => {
    mockAgyAgent("antigravity/gpt-oss-120b", "xhigh");
    render(<AgentDetailPage name="coder" tab="general" />);

    const stale = await screen.findByRole("radio", {
      name: "Extra high (not offered by this model)",
    });
    expect(stale.getAttribute("aria-checked")).toBe("true");
    fireEvent.click(screen.getByRole("radio", { name: "Medium" }));
    expect(
      screen.queryByRole("radio", { name: "Extra high (not offered by this model)" })
    ).toBeNull();
  });

  it("keeps a legacy full variant id selected", async () => {
    mockAgyAgent("antigravity/gemini-4-neon-high", "");
    render(<AgentDetailPage name="coder" tab="general" />);

    const model = await screen.findByRole("combobox", { name: "Model" });
    expect(model.textContent).toContain("antigravity/gemini-4-neon-high");
    expect(screen.queryByLabelText("Custom model id")).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "Reasoning effort" })).toBeNull();
    expect(screen.getByText(/This id fixes the effort at High\. Pick Gemini 4 Neon/)).toBeTruthy();
  });
});

/* Owner, 2026-12-16: an agent can be deleted from its header; the dialog
   lists what the delete detaches, and the lana agent has no Delete. */
describe("delete agent", () => {
  const detached = {
    routes: 1,
    teams_updated: ["studio"],
    teams_deleted: [],
    subagent_of: ["lana"],
    knowledge_agent: false,
    workflows: [{ id: "wf1", name: "Daily digest" }],
  };

  beforeEach(() => {
    /* jsdom has no modal dialog; showModal only needs to set open here. */
    const proto = HTMLDialogElement.prototype as unknown as Record<string, unknown>;
    if (typeof proto.showModal !== "function") proto.showModal = () => {};
    if (typeof proto.close !== "function") proto.close = () => {};
    vi.spyOn(HTMLDialogElement.prototype, "showModal").mockImplementation(function (this: HTMLDialogElement) {
      this.open = true;
    });
    vi.spyOn(HTMLDialogElement.prototype, "close").mockImplementation(function (this: HTMLDialogElement) {
      this.open = false;
    });
  });

  it("lists what is detached and deletes with the config version", async () => {
    load("deepseek-flash");
    vi.mocked(deleteAgent).mockResolvedValue({
      name: "coder",
      deleted: false,
      version: "v1",
      restart_required: false,
      detached,
    });
    vi.mocked(configVersion).mockResolvedValue("v1");

    fireEvent.click(await screen.findByRole("button", { name: "More agent actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Delete agent" }));
    expect(await screen.findByText("1 chat route stops pointing at it.")).toBeTruthy();
    expect(screen.getByText("It leaves the rooms studio.")).toBeTruthy();
    expect(screen.getByText("Lana guards the workflows Daily digest.")).toBeTruthy();
    expect(deleteAgent).toHaveBeenCalledWith("coder", { dryRun: true });

    fireEvent.click(screen.getByRole("button", { name: "Delete agent" }));
    await waitFor(() =>
      expect(deleteAgent).toHaveBeenLastCalledWith("coder", { expectedVersion: "v1" })
    );
    await waitFor(() => expect(window.location.hash).toBe("#/agents"));
  });

  it("copies the job and skills into a separate folder by default and opens the chat", async () => {
    load("deepseek-flash");
    vi.mocked(duplicateAgent).mockResolvedValue({ name: "coder-2", restart_required: false });
    fireEvent.click(await screen.findByRole("button", { name: "More agent actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Duplicate agent" }));
    const dialog = within(screen.getByRole("dialog", { name: "Duplicate agent" }));
    expect((dialog.getByLabelText("New name") as HTMLInputElement).value).toBe("coder 2");
    expect(dialog.queryByLabelText("ID")).toBeNull();
    expect(dialog.queryByLabelText("Custom avatar")).toBeNull();
    expect(dialog.getByText("Use a separate folder")).toBeTruthy();
    fireEvent.click(dialog.getByRole("button", { name: "Duplicate" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/coder-2"));
    expect(duplicateAgent).toHaveBeenCalledWith("coder", {
      name: "coder-2", display_name: "coder 2",
      copy: ["instructions", "job", "settings", "skills"], folder: "separate",
    });
  });

  it("allows explicit memory, avatar and folder sharing and a custom ID", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(listAgents).mockResolvedValue({
      agents: [baseAgent({ display_name: "Bima", avatar_source: "saved", workspace: "~/project" })],
    });
    vi.mocked(duplicateAgent).mockResolvedValue({ name: "writer", restart_required: true });
    render(<AgentDetailPage name="coder" tab="general" />);
    fireEvent.click(await screen.findByRole("button", { name: "More agent actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Duplicate agent" }));
    const dialog = within(screen.getByRole("dialog", { name: "Duplicate agent" }));
    fireEvent.change(dialog.getByLabelText("New name"), { target: { value: "My Writer" } });
    fireEvent.click(dialog.getByLabelText("Model, tools & permissions"));
    fireEvent.click(dialog.getByLabelText("Learned memories"));
    fireEvent.click(dialog.getByLabelText("Custom avatar"));
    fireEvent.click(dialog.getByText("Use a separate folder"));
    fireEvent.click(await screen.findByRole("option", { name: "Share the original folder" }));
    expect(dialog.getByText("~/project")).toBeTruthy();
    fireEvent.click(dialog.getByRole("button", { name: "Advanced settings" }));
    const id = dialog.getByLabelText("ID") as HTMLInputElement;
    expect(id.value).toBe("my-writer");
    fireEvent.change(id, { target: { value: "writer" } });
    fireEvent.click(dialog.getByRole("button", { name: "Duplicate" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/writer?restart=1"));
    expect(duplicateAgent).toHaveBeenCalledWith("coder", {
      name: "writer", display_name: "My Writer",
      copy: ["instructions", "job", "skills", "memory", "avatar"], folder: "shared",
    });
  });

  it("has no Delete for the lana agent", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(listAgents).mockResolvedValue({
      agents: [baseAgent({ name: "lana", model: "deepseek-flash" })],
    });
    render(<AgentDetailPage name="lana" tab="general" />);
    fireEvent.click(await screen.findByRole("button", { name: "More agent actions" }));
    expect(screen.queryByRole("menuitem", { name: "Delete agent" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Duplicate agent" }));
    expect(screen.getByRole("dialog", { name: "Duplicate agent" })).toBeTruthy();
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

/* Spec 101 T-010: the Workbench tab in the agent settings. */
describe("agent settings Workbench tab", () => {
  it("adds the Workbench tab after Desk & projects and navigates to it", async () => {
    mockAgent("deepseek-flash");
    render(<AgentDetailPage name="coder" tab="general" />);
    await screen.findByLabelText("Title");

    const tabs = screen.getAllByRole("tab").map((tab) => tab.textContent);
    expect(tabs).toContain("Workbench");
    expect(tabs.indexOf("Workbench")).toBe(tabs.length - 1);
    expect(tabs.indexOf("Desk & projects")).toBe(tabs.length - 2);

    fireEvent.click(screen.getByRole("tab", { name: "Workbench" }));
    expect(window.location.hash).toBe("#/agents/coder/workbench");
  });

  it("renders the Workbench tab of the agent", async () => {
    mockAgent("deepseek-flash");
    vi.mocked(loadAgentTab).mockResolvedValue({
      version: "v1",
      agent: {
        workbench: {
          enabled: true,
          max_agents: 3,
          answers: "light",
          folders: [],
          agents: [],
        },
      },
      row: { name: "coder" },
    });
    vi.mocked(getWorkbenchOptions).mockResolvedValue({
      agents: [
        {
          id: "claude-code",
          name: "Claude Code",
          installed: true,
          ready: "signed_in",
          accounts: [{ id: "main", label: "Main" }],
          models: [{ id: "opus", label: "Opus" }],
          permissions: [{ id: "ask", label: "Ask" }],
          fixed: { account: "" },
          limits: [],
        },
      ],
    });
    render(<AgentDetailPage name="coder" tab="workbench" />);

    expect(
      await screen.findByRole("switch", { name: "Run coding agents" })
    ).toBeTruthy();
    expect(screen.getByText("Claude Code")).toBeTruthy();
    expect(screen.getByText("Coding agents")).toBeTruthy();
  });
});
