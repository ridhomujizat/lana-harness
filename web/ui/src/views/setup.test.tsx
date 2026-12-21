import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AGENT_ID_HINT } from "./agent-label";

/* The Router onboarding (setup wizard): connect Claude Code and API key
   providers, pick a model with an optional fallback (the default combo) and
   a background model for Claude Code, and the ready summary. The API modules
   are mocked, so each test states the contract shapes it relies on. */

vi.mock("../api/setup", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/setup")>();
  return {
    ...actual,
    getSetup: vi.fn(),
    testProvider: vi.fn(),
    saveSetup: vi.fn(),
    getDaemonStartedAt: vi.fn(),
    pollDaemonRestart: vi.fn(),
  };
});

vi.mock("../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/router")>();
  return {
    ...actual,
    getClaudeAgent: vi.fn(),
    startClaudeSignIn: vi.fn(),
    getClaudeSignIn: vi.fn(),
    cancelClaudeSignIn: vi.fn(),
  };
});

import * as setupApi from "../api/setup";
import type { SetupStatus } from "../api/setup";
import * as routerApi from "../api/router";
import type { ClaudeAccount, ClaudeAgentStatus } from "../api/router";
import { SetupShell, SetupWizard } from "./setup";
import { resetSetupMemory } from "./setup-draft";

const DRAFT_KEY = "lana.setup";
const SUMMARY_KEY = "lana.setup.summary";

const STATUS: SetupStatus = {
  needed: true,
  reasons: ["config_missing"],
  provider_count: 0,
  agent_count: 0,
  models: {
    openai: [
      { id: "gpt-5.1", name: "GPT-5.1" },
      { id: "gpt-5-mini", name: "GPT-5 mini" },
    ],
    anthropic: [{ id: "claude-sonnet-5-5", name: "Claude Sonnet 5.5" }],
    deepseek: [
      { id: "deepseek-flash", name: "DeepSeek Flash" },
      { id: "deepseek-v4-pro", name: "DeepSeek V4 Pro" },
    ],
    openrouter: [{ id: "openai/gpt-5-mini", name: "GPT-5 mini" }],
  },
  claude_code_models: [
    { id: "opus", name: "Opus" },
    { id: "sonnet", name: "Sonnet" },
    { id: "haiku", name: "Haiku" },
  ],
};

function account(overrides: Partial<ClaudeAccount>): ClaudeAccount {
  return {
    name: "claude-code",
    builtin: true,
    config_dir: "",
    binary: "/usr/local/bin/claude",
    version: "2.1.319",
    version_ok: true,
    logged_in: true,
    email: "me@lana.dev",
    plan: "max",
    auth_method: "oauth",
    error: "",
    running: 0,
    queued: 0,
    login_command: "claude",
    windows: [],
    agents: [],
    combos: [],
    label: "",
    display_name: "me@lana.dev",
    sign_in: { state: "idle", error: "", started_at: null, finished_at: null },
    ...overrides,
  };
}

function claudeStatus(entry: ClaudeAccount | null): ClaudeAgentStatus {
  return {
    configured_agents: [],
    binary: entry ? entry.binary : "",
    version: entry ? entry.version : "",
    version_ok: true,
    logged_in: Boolean(entry && entry.logged_in),
    auth_method: "",
    error: "",
    running: 0,
    queued: 0,
    max_concurrent: 2,
    accounts: entry ? [entry] : [],
  };
}

function seedDraft(draft: Record<string, unknown>) {
  window.sessionStorage.setItem(
    DRAFT_KEY,
    JSON.stringify({
      agent: { name: "default", template: "assistant", workspace: "~/lana/workspace", permission: "ask" },
      persona: { agentMd: "", userMd: "" },
      ...draft,
    })
  );
}

function storedDraft(): Record<string, unknown> {
  return JSON.parse(window.sessionStorage.getItem(DRAFT_KEY) || "{}");
}

const OPENAI = { id: "openai", apiKey: "sk-openai", baseUrl: "", latencyMs: 120 };
const DEEPSEEK = { id: "deepseek", apiKey: "sk-deepseek", baseUrl: "", latencyMs: 90 };

async function pick(label: string, option: string) {
  fireEvent.click(screen.getByRole("combobox", { name: label }));
  fireEvent.click(await screen.findByRole("option", { name: option }));
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.location.hash = "";
  resetSetupMemory();
  vi.mocked(setupApi.getSetup).mockResolvedValue(STATUS);
  vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(account({})));
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Pick a model", () => {
  it("groups the connected providers with logos and refers to the Router", async () => {
    seedDraft({ connections: [OPENAI, DEEPSEEK] });
    render(<SetupWizard step="model" />);
    expect(screen.getByRole("heading", { level: 1, name: "Pick a model" })).toBeTruthy();
    expect(screen.getByText(/Change it later in Router → Providers or in the agent's settings\./)).toBeTruthy();
    expect(document.body.textContent).not.toContain("in Settings");

    const main = screen.getByRole("combobox", { name: "Main model" });
    await waitFor(() => expect(main.textContent).toContain("GPT-5 mini"));
    fireEvent.click(main);
    const listbox = await screen.findByRole("listbox");
    expect(within(listbox).getByText("OpenAI")).toBeTruthy();
    expect(within(listbox).getByText("DeepSeek")).toBeTruthy();
    expect(listbox.querySelector('[data-logo="deepseek"]')).not.toBeNull();
    expect(within(listbox).queryByText("Claude Code")).toBeNull();
  });

  it("saves main + fallback as the default combo", async () => {
    seedDraft({ connections: [OPENAI, DEEPSEEK] });
    render(<SetupWizard step="model" />);
    await waitFor(() => expect(screen.getByRole("combobox", { name: "Main model" }).textContent).toContain("GPT-5 mini"));
    await pick("Main model", "GPT-5.1");
    // The fallback lists the other providers only.
    fireEvent.click(screen.getByRole("combobox", { name: "Fallback when it fails" }));
    const listbox = await screen.findByRole("listbox");
    expect(within(listbox).queryByText("GPT-5 mini")).toBeNull();
    fireEvent.click(within(listbox).getByRole("option", { name: "DeepSeek V4 Pro" }));
    expect(screen.getByText(/saves the pair as the combo default/)).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(window.location.hash).toBe("#/setup/agent");
    const draft = storedDraft();
    expect(draft.model).toBe("openai/gpt-5.1");
    expect(draft.fallback).toBe("deepseek/deepseek-v4-pro");
    expect(draft.background).toBe("");
  });

  it("asks for a model ID under Other model ID", async () => {
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="model" />);
    await pick("Main model", "Other model ID…");
    const field = screen.getByLabelText("Model ID on OpenAI");
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(window.location.hash).toBe("");
    expect(screen.getByText("Pick a model or enter its ID.")).toBeTruthy();
    fireEvent.change(field, { target: { value: "gpt-6-preview" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(storedDraft().model).toBe("openai/gpt-6-preview");
  });

  it("gives a Claude Code main model a background model", async () => {
    seedDraft({ connections: [OPENAI], claudeCode: true, claudeAccount: { email: "me@lana.dev", plan: "max" } });
    render(<SetupWizard step="model" />);
    const main = screen.getByRole("combobox", { name: "Main model" });
    await waitFor(() => expect(main.textContent).toContain("Sonnet"));
    expect(main.querySelector('[data-logo="claude"]')).not.toBeNull();
    const note = screen.getByRole("note");
    expect(note.textContent).toContain("Background tasks (session titles, memory, and knowledge) never run on Claude Code");
    const background = screen.getByRole("combobox", { name: "Background model" });
    expect(background.textContent).toContain("GPT-5 mini");
    expect(storedDraft().background).toBe("openai/gpt-5-mini");

    // A main API model needs no background model.
    await pick("Main model", "GPT-5.1");
    expect(screen.queryByRole("combobox", { name: "Background model" })).toBeNull();
    expect(screen.queryByRole("note")).toBeNull();
    expect(storedDraft().background).toBe("");
  });

  it("says background tasks are skipped without an API key", () => {
    seedDraft({ connections: [], claudeCode: true, claudeAccount: { email: "", plan: "" } });
    render(<SetupWizard step="model" />);
    expect(screen.getByRole("note").textContent).toContain("Connect an API key to run them; until then they are skipped.");
    expect(screen.queryByRole("combobox", { name: "Background model" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Fallback when it fails" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    expect(window.location.hash).toBe("#/setup/agent");
    expect(storedDraft().model).toBe("claude-code/sonnet");
  });
});

describe("Save and ready", () => {
  it("posts the providers, model, fallback, and background model", async () => {
    seedDraft({
      connections: [OPENAI, { id: "gemini", apiKey: "g-key", baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai", latencyMs: 1 }],
      claudeCode: true,
      claudeAccount: { email: "me@lana.dev", plan: "max" },
      model: "claude-code/sonnet",
      fallback: "openai/gpt-5.1",
      background: "openai/gpt-5-mini",
    });
    vi.mocked(setupApi.getDaemonStartedAt).mockResolvedValue(1);
    vi.mocked(setupApi.saveSetup).mockResolvedValue({ restart: "scheduled", pid: 1 });
    vi.mocked(setupApi.pollDaemonRestart).mockReturnValue(new Promise(() => {}));
    render(<SetupWizard step="agent" />);
    expect(screen.queryByText(/persona|\.md/i)).toBeNull();
    expect(screen.queryByLabelText("ID")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await screen.findByText("Restarting lana…");
    expect(vi.mocked(setupApi.saveSetup)).toHaveBeenCalledWith({
      providers: [
        { name: "openai", kind: "openai", apiKey: "sk-openai", baseUrl: "", apiKeyEnv: "OPENAI_API_KEY" },
        {
          name: "gemini",
          kind: "openai_compat",
          apiKey: "g-key",
          baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai",
          apiKeyEnv: "GEMINI_API_KEY",
        },
      ],
      model: "claude-code/sonnet",
      fallback: "openai/gpt-5.1",
      backgroundModel: "openai/gpt-5-mini",
      agent: { name: "default", template: "assistant", workspace: "~/lana/workspace", permission: "ask" },
    });
    expect(window.sessionStorage.getItem(DRAFT_KEY)).toBeNull();
    expect(JSON.parse(window.sessionStorage.getItem(SUMMARY_KEY) || "{}").providers).toEqual(["openai", "gemini"]);
  });

  it("keeps a custom working style across setup steps and opens the new room after restart", async () => {
    seedDraft({ model: "openai/gpt-5.1", connections: [OPENAI] });
    vi.mocked(setupApi.getDaemonStartedAt).mockResolvedValue(1);
    vi.mocked(setupApi.saveSetup).mockResolvedValue({ restart: "scheduled", pid: 1 });
    vi.mocked(setupApi.pollDaemonRestart).mockResolvedValue({ csrf: "test", expires_at: 2 });
    const view = render(<SetupWizard step="agent" />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Daily editor" } });
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    fireEvent.click(screen.getByRole("radio", { name: /Custom/ }));
    fireEvent.change(screen.getByLabelText("Custom instructions"), { target: { value: "Keep edits brief." } });
    view.unmount();
    resetSetupMemory();
    render(<SetupWizard step="agent" />);
    expect((screen.getByLabelText("Custom instructions") as HTMLTextAreaElement).value).toBe("Keep edits brief.");
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(window.location.hash).toBe("#/chats/daily-editor"));
    expect(setupApi.saveSetup).toHaveBeenCalledWith(expect.objectContaining({
      agent: expect.objectContaining({ name: "daily-editor", template: "assistant" }),
      persona: { agentMd: "Keep edits brief.", userMd: "" },
    }));
  });

  it("keeps the optional job and a custom ID when returning from model selection", async () => {
    seedDraft({ model: "openai/gpt-5.1", connections: [OPENAI] });
    vi.mocked(setupApi.getDaemonStartedAt).mockResolvedValue(1);
    vi.mocked(setupApi.saveSetup).mockResolvedValue({ restart: "scheduled", pid: 1 });
    vi.mocked(setupApi.pollDaemonRestart).mockReturnValue(new Promise(() => {}));
    const view = render(<SetupWizard step="agent" />);
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    fireEvent.change(screen.getByLabelText("ID"), { target: { value: "weekly" } });
    fireEvent.change(screen.getByLabelText(/What should this agent do/), { target: { value: "  Write updates.  " } });
    view.unmount();
    render(<SetupWizard step="persona" />);
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Editor" } });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await screen.findByText("Restarting lana…");
    expect(setupApi.saveSetup).toHaveBeenCalledWith(expect.objectContaining({
      agent: expect.objectContaining({ name: "weekly", display_name: "Editor", job: "Write updates." }),
    }));
  });

  it("summarizes providers, models, the combo, and the Claude Code account", () => {
    window.sessionStorage.setItem(
      SUMMARY_KEY,
      JSON.stringify({
        providers: ["openai", "deepseek"],
        claudeCode: true,
        claudeAccount: { email: "me@lana.dev", plan: "max" },
        model: "claude-code/sonnet",
        fallback: "deepseek/deepseek-flash",
        background: "openai/gpt-5-mini",
        agentName: "lana",
        template: "coder",
        permission: "ask",
        workspace: "~/code",
      })
    );
    const { container } = render(<SetupWizard step="ready" />);
    expect(screen.getByRole("heading", { level: 1, name: "lana is ready" })).toBeTruthy();
    const row = (label: string) => screen.getByText(label).closest(".ready-row") as HTMLElement;

    const connected = row("Connected");
    expect(connected.textContent).toContain("Claude Code");
    expect(connected.textContent).toContain("OpenAI");
    expect(connected.textContent).toContain("DeepSeek");
    for (const logo of ["claude", "openai", "deepseek"]) {
      expect(connected.querySelector('[data-logo="' + logo + '"]')).not.toBeNull();
    }
    expect(row("Main model").textContent).toContain("Claude Code · sonnet");
    expect(row("Fallback · combo default").textContent).toContain("DeepSeek · deepseek-flash");
    expect(row("Background model").textContent).toContain("OpenAI · gpt-5-mini");
    expect(row("Claude Code account").textContent).toContain("Signed in · me@lana.dev · Max");
    expect(row("Agent").textContent).toContain("lana · Coding");
    expect(row("Working folder").textContent).toContain("~/code");
    expect(container.textContent).toContain("Router → Providers");

    expect(screen.getByRole("link", { name: "Chat with lana" }).getAttribute("href")).toBe("#/chats/lana");
    expect(screen.getByRole("link", { name: "Open Router" }).getAttribute("href")).toBe("#/router/providers");
    expect(screen.getByRole("link", { name: "Open agent lana" }).getAttribute("href")).toBe("#/agents/lana");
  });
});

describe("Set up your agent", () => {
  it("shows the agent validation messages and stays on the step", () => {
    render(<SetupWizard step="agent" />);

    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    const name = screen.getByLabelText("Name");
    const id = screen.getByLabelText("ID");
    expect(screen.getByText("~/lana/workspace")).toBeTruthy();
    expect(screen.queryByLabelText("Folder path")).toBeNull();
    fireEvent.change(name, { target: { value: "Omnix Lead" } });
    /* The ID fills in from the name until the owner edits it by hand. */
    expect((id as HTMLInputElement).value).toBe("omnix-lead");
    fireEvent.change(id, { target: { value: "Bad Name" } });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));

    expect(
      screen.getByText("The ID is not valid. " + AGENT_ID_HINT)
    ).toBeTruthy();
    expect(screen.queryByText("Enter a workspace path.")).toBeNull();
    expect(window.location.hash).toBe("");
    expect(screen.queryByText(/API key|Base URL|provider/i)).toBeNull();
  });

  it("goes back to the model step", () => {
    render(<SetupWizard step="agent" />);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(window.location.hash).toBe("#/setup/model");
  });
});

describe("setup shell", () => {
  it("shows the Lana brand and the step progress for the wizard", () => {
    const { container } = render(
      <SetupShell step="connect">
        <p>Connect a provider.</p>
      </SetupShell>
    );

    expect(container.querySelector(".auth")).not.toBeNull();
    const brand = container.querySelector(".auth-top .brand");
    expect(brand).not.toBeNull();
    expect(brand?.querySelector("img.lana-mark")).not.toBeNull();
    expect(brand?.textContent).toContain("LΛNΛ");

    // Step 2 of 5: two bars filled, the second one current.
    const bars = container.querySelectorAll(".auth-card .steps i");
    expect(bars.length).toBe(5);
    expect(container.querySelectorAll(".steps i.on").length).toBe(2);
    expect(container.querySelectorAll(".steps i.cur").length).toBe(1);
  });

  it("counts Pick a model as step 3", () => {
    const { container } = render(<SetupShell step="model" />);
    expect(container.querySelectorAll(".steps i.on").length).toBe(3);
    expect(container.textContent).toContain("Step 3 of 5");
  });

  it("drops the step progress on the door variant", () => {
    const { container } = render(
      <SetupShell step="unlock" variant="door">
        <p>Unlock lana.</p>
      </SetupShell>
    );

    expect(container.querySelector(".auth-card.fx-auth")).not.toBeNull();
    expect(container.querySelector(".steps")).toBeNull();
  });
});
