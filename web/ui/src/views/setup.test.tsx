import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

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
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { SetupShell, SetupWizard } from "./setup";
import { resetSetupMemory } from "./setup-draft";

const setupCss = readFileSync(
  join(process.cwd(), "src/styles/pages-gr8r/setup.css"),
  "utf8"
);
const homeCss = readFileSync(
  join(process.cwd(), "src/styles/pages-gr8r/home.css"),
  "utf8"
);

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
const COMMANDCODE = { id: "commandcode", apiKey: "sk-commandcode", baseUrl: "", latencyMs: 70 };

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

describe("Review step", () => {
  function reviewRow(label: string): HTMLElement {
    return screen.getByText(label).closest(".review-row") as HTMLElement;
  }

  it("shows the assistant, service, model, and permission defaults", async () => {
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="review" />);

    expect(screen.getByRole("heading", { level: 1, name: "Ready to start" })).toBeTruthy();
    expect(
      screen.getByText("Check this once. Everything can change later in Settings.")
    ).toBeTruthy();

    const assistant = reviewRow("Assistant");
    expect(assistant.textContent).toContain("lana · general assistant");
    expect(assistant.textContent).toContain("Ready to use. You can rename it later.");
    expect(within(assistant).getByRole("button", { name: "Rename" })).toBeTruthy();

    const service = reviewRow("AI service");
    expect(service.textContent).toContain("OpenAI · API key");
    expect(within(service).getByRole("button", { name: "Change" })).toBeTruthy();

    const model = reviewRow("Model");
    await waitFor(() => expect(model.textContent).toContain("GPT-5 mini"));
    expect(model.textContent).toContain("Recommended for OpenAI.");
    expect(within(model).getByRole("button", { name: "Change" })).toBeTruthy();

    const permissions = reviewRow("Permissions");
    expect(permissions.textContent).toContain("Asks you first");
    expect(permissions.textContent).toContain(
      "Before it changes files, runs commands, or sends messages for you."
    );
    expect(within(permissions).getByRole("button", { name: "Change" })).toBeTruthy();

    expect(
      (screen.getByRole("button", { name: /Start chatting/ }) as HTMLButtonElement).disabled
    ).toBe(false);
  });

  it("shows the Claude Code plan and recommended alias", async () => {
    seedDraft({
      connections: [],
      claudeCode: true,
      claudeAccount: { email: "me@lana.dev", plan: "max" },
    });
    render(<SetupWizard step="review" />);

    expect(reviewRow("AI service").textContent).toContain("Claude Code · Max");
    const model = reviewRow("Model");
    await waitFor(() => expect(model.textContent).toContain("Claude Code · Sonnet"));
    expect(model.textContent).toContain("Recommended for Claude Code.");
  });

  it("renames the assistant inline and updates its ID", () => {
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="review" />);

    fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    const input = screen.getByLabelText("Assistant name");
    fireEvent.change(input, { target: { value: "Daily editor" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(reviewRow("Assistant").textContent).toContain("Daily editor · general assistant");
    expect(storedDraft().agent).toEqual(
      expect.objectContaining({ name: "daily-editor", displayName: "Daily editor" })
    );
  });

  it("changes the model and permission from the rows", async () => {
    seedDraft({ connections: [OPENAI, DEEPSEEK] });
    render(<SetupWizard step="review" />);
    await waitFor(() =>
      expect(reviewRow("Model").textContent).toContain("GPT-5 mini")
    );

    fireEvent.click(
      within(reviewRow("Model")).getByRole("button", { name: "Change" })
    );
    const modelSelect = screen.getByRole("combobox", { name: "Model" });
    fireEvent.click(modelSelect);
    fireEvent.click(await screen.findByRole("option", { name: "GPT-5.1" }));
    await waitFor(() => expect(reviewRow("Model").textContent).toContain("GPT-5.1"));
    expect(storedDraft().model).toBe("openai/gpt-5.1");

    fireEvent.click(
      within(reviewRow("Permissions")).getByRole("button", { name: "Change" })
    );
    fireEvent.click(screen.getByRole("combobox", { name: "Permissions" }));
    fireEvent.click(await screen.findByRole("option", { name: "Run tools without asking" }));
    expect(reviewRow("Permissions").textContent).toContain("Run tools without asking");
    expect(storedDraft().agent).toEqual(
      expect.objectContaining({ permission: "trust" })
    );
  });

  it("opens the collapsed advanced settings with the old fields", () => {
    seedDraft({
      connections: [OPENAI, DEEPSEEK],
      claudeCode: true,
      claudeAccount: { email: "me@lana.dev", plan: "max" },
      model: "claude-code/sonnet",
      fallback: "deepseek/deepseek-flash",
      background: "openai/gpt-5-mini",
    });
    render(<SetupWizard step="review" />);

    expect(screen.queryByRole("combobox", { name: "Fallback when it fails" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Advanced settings" }));
    expect(screen.getByRole("combobox", { name: "Fallback when it fails" })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Background model" })).toBeTruthy();
    expect(screen.getByText("Working folder")).toBeTruthy();
    expect(screen.getByLabelText("ID")).toBeTruthy();
    expect(screen.getByText("~/lana/workspace")).toBeTruthy();
  });

  it("uses the preset default when the provider has no model list", async () => {
    seedDraft({ connections: [COMMANDCODE] });
    render(<SetupWizard step="review" />);

    const model = reviewRow("Model");
    await waitFor(() => expect(model.textContent).toContain("deepseek/deepseek-v4-flash"));
    expect(model.textContent).toContain("Recommended for Command Code.");
    expect(model.textContent).not.toContain("isn't offered by this account");
    expect(screen.queryByText("Choose one")).toBeNull();
    expect(storedDraft().model).toBe("commandcode/deepseek/deepseek-v4-flash");
    expect(
      (screen.getByRole("button", { name: /Start chatting/ }) as HTMLButtonElement).disabled
    ).toBe(false);
  });

  it("saves a typed model ID from Other model ID…", async () => {
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="review" />);
    await waitFor(() => expect(reviewRow("Model").textContent).toContain("GPT-5 mini"));

    fireEvent.click(within(reviewRow("Model")).getByRole("button", { name: "Change" }));
    fireEvent.click(screen.getByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "Other model ID…" }));

    const input = screen.getByLabelText("Model ID on OpenAI") as HTMLInputElement;
    expect(input.value).toBe("");
    fireEvent.change(input, { target: { value: "gpt-custom" } });
    await waitFor(() => expect(storedDraft().model).toBe("openai/gpt-custom"));
    expect(reviewRow("Model").textContent).toContain("gpt-custom");
    expect(
      (screen.getByRole("button", { name: /Start chatting/ }) as HTMLButtonElement).disabled
    ).toBe(false);
  });

  it("requires a model choice and disables Start chatting when the recommendation is missing", async () => {
    const restricted: SetupStatus = {
      ...STATUS,
      models: { ...STATUS.models, openai: [{ id: "gpt-5.1", name: "GPT-5.1" }] },
    };
    vi.mocked(setupApi.getSetup).mockResolvedValue(restricted);
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="review" />);

    expect(
      await screen.findByText(
        "GPT-5 mini isn't offered by this account. Pick a model to use."
      )
    ).toBeTruthy();
    expect(screen.getByText("Choose one")).toBeTruthy();
    const start = screen.getByRole("button", { name: /Start chatting/ }) as HTMLButtonElement;
    expect(start.disabled).toBe(true);

    fireEvent.click(screen.getByRole("combobox", { name: "Model" }));
    expect(await screen.findByRole("option", { name: "Other model ID…" })).toBeTruthy();
    fireEvent.click(await screen.findByRole("option", { name: "GPT-5.1" }));
    await waitFor(() => expect(start.disabled).toBe(false));
    expect(screen.queryByText("Choose one")).toBeNull();
    expect(storedDraft().model).toBe("openai/gpt-5.1");
  });

  it("saves a typed model ID from Other model ID… in the required-choice state", async () => {
    const restricted: SetupStatus = {
      ...STATUS,
      models: { ...STATUS.models, openai: [{ id: "gpt-5.1", name: "GPT-5.1" }] },
    };
    vi.mocked(setupApi.getSetup).mockResolvedValue(restricted);
    seedDraft({ connections: [OPENAI] });
    render(<SetupWizard step="review" />);

    await screen.findByText("GPT-5 mini isn't offered by this account. Pick a model to use.");
    expect(screen.getByText("Choose one")).toBeTruthy();
    const start = screen.getByRole("button", { name: /Start chatting/ }) as HTMLButtonElement;
    expect(start.disabled).toBe(true);

    fireEvent.click(screen.getByRole("combobox", { name: "Model" }));
    fireEvent.click(await screen.findByRole("option", { name: "Other model ID…" }));
    const input = screen.getByLabelText("Model ID on OpenAI") as HTMLInputElement;
    fireEvent.change(input, { target: { value: "gpt-manual" } });
    await waitFor(() => expect(storedDraft().model).toBe("openai/gpt-manual"));
    expect(screen.queryByText("Choose one")).toBeNull();
    expect(reviewRow("Model").textContent).toContain("gpt-manual");
    await waitFor(() => expect(start.disabled).toBe(false));
  });

  it("saves the old payloads and shows the restart block", async () => {
    seedDraft({
      connections: [
        OPENAI,
        {
          id: "gemini",
          apiKey: "g-key",
          baseUrl: "https://generativelanguage.googleapis.com/v1beta/openai",
          latencyMs: 1,
        },
      ],
      claudeCode: true,
      claudeAccount: { email: "me@lana.dev", plan: "max" },
      model: "claude-code/sonnet",
      fallback: "openai/gpt-5.1",
      background: "openai/gpt-5-mini",
    });
    vi.mocked(setupApi.getDaemonStartedAt).mockResolvedValue(1);
    vi.mocked(setupApi.saveSetup).mockResolvedValue({ restart: "scheduled", pid: 1 });
    vi.mocked(setupApi.pollDaemonRestart).mockReturnValue(new Promise(() => {}));
    render(<SetupWizard step="review" />);

    fireEvent.click(screen.getByRole("button", { name: /Start chatting/ }));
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
    expect(JSON.parse(window.sessionStorage.getItem(SUMMARY_KEY) || "{}").providers).toEqual([
      "openai",
      "gemini",
    ]);
  });

  it("loads the chat of the new assistant with a full page load after the restart", async () => {
    seedDraft({ connections: [OPENAI], model: "openai/gpt-5-mini" });
    vi.mocked(setupApi.getDaemonStartedAt).mockResolvedValue(1);
    vi.mocked(setupApi.saveSetup).mockResolvedValue({ restart: "scheduled", pid: 1 });
    vi.mocked(setupApi.pollDaemonRestart).mockResolvedValue({ csrf: "test", expires_at: 2 });
    const originalLocation = window.location;
    const assign = vi.fn();
    const reload = vi.fn();
    const base = originalLocation.href.split("#")[0];
    Object.defineProperty(window, "location", {
      configurable: true,
      value: {
        href: originalLocation.href,
        origin: originalLocation.origin,
        pathname: originalLocation.pathname,
        search: originalLocation.search,
        hash: originalLocation.hash,
        assign,
        reload,
      },
    });
    try {
      render(<SetupWizard step="review" />);

      fireEvent.click(screen.getByRole("button", { name: "Rename" }));
      fireEvent.change(screen.getByLabelText("Assistant name"), {
        target: { value: "Daily editor" },
      });
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      fireEvent.click(screen.getByRole("button", { name: /Start chatting/ }));
      await waitFor(() =>
        expect(assign).toHaveBeenCalledWith(base + "#/chats/daily-editor")
      );
      expect(reload).toHaveBeenCalled();
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      });
    }
  });
});

describe("Old setup routes", () => {
  it.each(["model", "agent", "persona", "ready"])(
    "redirects #/setup/%s to Review",
    async (step) => {
      window.location.hash = "";
      render(<SetupWizard step={step} />);
      await waitFor(() => expect(window.location.hash).toBe("#/setup/review"));
    }
  );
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

    // Step 2 of 3: two bars filled, the second one current.
    const bars = container.querySelectorAll(".auth-card .steps i");
    expect(bars.length).toBe(3);
    expect(container.querySelectorAll(".steps i.on").length).toBe(2);
    expect(container.querySelectorAll(".steps i.cur").length).toBe(1);
    expect(container.textContent).toContain("Step 2 of 3");
  });

  it("counts old step names and Review as step 3", () => {
    for (const step of ["review", "model", "agent", "persona", "ready"]) {
      const { container, unmount } = render(<SetupShell step={step} />);
      expect(container.querySelectorAll(".steps i").length).toBe(3);
      expect(container.querySelectorAll(".steps i.on").length).toBe(3);
      expect(container.querySelectorAll(".steps i.cur").length).toBe(1);
      expect(container.textContent).toContain("Step 3 of 3");
      unmount();
    }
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

/* The phone rules keep every setup target at least 44 px tall. */
function mediaBlocks(css: string, query: string): string[] {
  const blocks: string[] = [];
  let at = css.indexOf(query);
  while (at >= 0) {
    const open = css.indexOf("{", at);
    if (open < 0) {
      break;
    }
    let depth = 0;
    let end = open;
    for (; end < css.length; end += 1) {
      if (css[end] === "{") {
        depth += 1;
      } else if (css[end] === "}") {
        depth -= 1;
        if (depth === 0) {
          break;
        }
      }
    }
    blocks.push(css.slice(open + 1, end));
    at = css.indexOf(query, end + 1);
  }
  return blocks;
}

function hasPhoneRule(
  blocks: string[],
  selector: string,
  declaration: RegExp
): boolean {
  return blocks.some(
    (block) => block.includes(selector) && declaration.test(block)
  );
}

describe("setup touch targets on phones", () => {
  const setupPhone = mediaBlocks(setupCss, "@media (max-width: 640px)");
  const homePhone = mediaBlocks(homeCss, "@media (max-width: 640px)");

  it("keeps the setup buttons and the Connect Change link at 44 px", () => {
    for (const selector of [
      ".setup-ready-card .btn",
      ".setup-svc-list .btn",
      ".setup-chosen .btn",
      ".auth .setup-change",
    ]) {
      expect(hasPhoneRule(setupPhone, selector, /min-height:\s*44px/)).toBe(
        true
      );
    }
  });

  it("grows the Review links' hit area without moving the text", () => {
    const review = setupPhone.filter((block) => block.includes(".review-link"));
    expect(review.length).toBeGreaterThan(0);
    expect(review.some((block) => /min-height:\s*44px/.test(block))).toBe(true);
    expect(review.some((block) => /padding:\s*12px 4px/.test(block))).toBe(true);
    expect(review.some((block) => /margin:\s*-12px -4px/.test(block))).toBe(
      true
    );
  });

  it("keeps the Home Review button at 44 px", () => {
    expect(
      hasPhoneRule(homePhone, ".hm-review", /(?:min-height|height):\s*44px/)
    ).toBe(true);
  });
});
