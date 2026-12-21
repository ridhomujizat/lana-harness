import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

/* The Connect step of the setup wizard: the three empty-state choices,
   the single ready account highlight, signed-in vs selected, and the
   in-card error states. The API modules are mocked. */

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
import * as routerApi from "../api/router";
import type { ClaudeAccount, ClaudeAgentStatus } from "../api/router";
import { SetupWizard } from "./setup";
import { CLAUDE_CODE_DOCS } from "./setup-models";
import { SIGN_IN_POLL_MS } from "./router/claude-code-page";
import { resetSetupMemory } from "./setup-draft";

const DRAFT_KEY = "lana.setup";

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

const SIGNED_OUT = account({ logged_in: false, email: "", plan: "", display_name: "claude-code" });

function storedDraft(): Record<string, unknown> {
  return JSON.parse(window.sessionStorage.getItem(DRAFT_KEY) || "{}");
}

const EMPTY_BODY =
  "Lana needs an AI service to understand and answer you. Nothing is connected yet. Pick what you have.";
const REASON = "Choose a service to continue.";
const USE_FOR_LANA_REASON = "Choose a service to continue: tap “Use for Lana”, or connect a key.";
const PRIVACY =
  "Lana sends your messages, the files you share, and its own instructions to the service you pick.";

function continueButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: "Continue" }) as HTMLButtonElement;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.location.hash = "";
  resetSetupMemory();
  vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(SIGNED_OUT));
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Connect: empty state", () => {
  it("shows the three choices, a disabled Continue with its reason, and the privacy line", async () => {
    const { container } = render(<SetupWizard step="connect" />);

    expect(screen.getByRole("heading", { level: 1, name: "Connect an AI service" })).toBeTruthy();
    expect(screen.getByText(EMPTY_BODY)).toBeTruthy();
    await screen.findByRole("button", { name: "Sign in to Claude" });

    expect(screen.getByText("I pay for Claude")).toBeTruthy();
    expect(
      screen.getByText(
        "Sign in with that plan. Messages count toward the plan's limits; Lana adds no charge."
      )
    ).toBeTruthy();

    expect(screen.getByText("I have an API key")).toBeTruthy();
    expect(
      screen.getByText(
        "Paste a key from OpenAI, Anthropic, OpenRouter, Gemini, DeepSeek, or xAI. The provider bills you per use."
      )
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Paste a key" })).toBeTruthy();

    expect(screen.getByText("I have neither")).toBeTruthy();
    expect(
      screen.getByText(
        "Create an API key with any provider. You add credit to their account first, then pay as you use it."
      )
    ).toBeTruthy();
    const how = screen.getByRole("link", { name: "Show me how" });
    expect(how.getAttribute("href")).toBe("https://platform.openai.com/api-keys");
    expect(screen.getByText("Opens a short guide")).toBeTruthy();

    // Three 32 px icon tiles.
    expect(container.querySelectorAll(".setup-choice-ic").length).toBe(3);
    expect(container.querySelector('.setup-cc [data-logo="claude"]')).not.toBeNull();

    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
    expect(screen.queryByText(USE_FOR_LANA_REASON)).toBeNull();

    const privacy = container.querySelector(".setup-privacy");
    expect(privacy).not.toBeNull();
    expect(privacy?.textContent).toContain(PRIVACY);
    expect(privacy?.querySelector("svg")).not.toBeNull();
  });

  it("Paste a key opens the key form and a passing key selects the service", async () => {
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: true, latency_ms: 87 });
    render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Paste a key" });

    fireEvent.click(screen.getByRole("button", { name: "Paste a key" }));
    expect(screen.getByRole("button", { name: "OpenAI" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Anthropic" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Google Gemini" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "xAI Grok" })).toBeTruthy();

    const key = screen.getByLabelText("API key");
    fireEvent.change(key, { target: { value: "sk-openai-key" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    expect(await screen.findByText("✓ Selected")).toBeTruthy();
    expect(vi.mocked(setupApi.testProvider)).toHaveBeenCalledWith({
      kind: "openai",
      baseUrl: "",
      apiKey: "sk-openai-key",
    });
    expect(storedDraft().connections).toEqual([
      { id: "openai", apiKey: "sk-openai-key", baseUrl: "", latencyMs: 87 },
    ]);
    expect(continueButton().disabled).toBe(false);
    expect(screen.queryByText(REASON)).toBeNull();
    expect(screen.getByText(PRIVACY)).toBeTruthy();
  });

  it("tests a compatible preset with its base URL", async () => {
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: true, latency_ms: 50 });
    const { container } = render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Paste a key" });
    fireEvent.click(screen.getByRole("button", { name: "Paste a key" }));

    fireEvent.click(screen.getByRole("button", { name: /More:/ }));
    fireEvent.click(screen.getByRole("button", { name: "Groq" }));

    const base = screen.getByLabelText("Base URL") as HTMLInputElement;
    expect(base.value).toBe("https://api.groq.com/openai/v1");
    fireEvent.change(screen.getByLabelText("API key"), { target: { value: "gsk-key" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    expect(await screen.findByText("✓ Selected")).toBeTruthy();
    expect(vi.mocked(setupApi.testProvider)).toHaveBeenCalledWith({
      kind: "openai_compat",
      baseUrl: "https://api.groq.com/openai/v1",
      apiKey: "gsk-key",
    });
    const card = container.querySelector('.setup-acct.is-selected[aria-label="Groq"]') as HTMLElement;
    expect(card).not.toBeNull();
    expect(storedDraft().connections).toEqual([
      { id: "groq", apiKey: "gsk-key", baseUrl: "https://api.groq.com/openai/v1", latencyMs: 50 },
    ]);
  });
});

describe("Connect: Claude ready but not selected", () => {
  it("highlights the one signed-in account and keeps Continue disabled until chosen", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(
      claudeStatus(
        account({ email: "a-very-long-email-address-for-testing@subdomain.example.com", plan: "max" })
      )
    );
    const { container } = render(<SetupWizard step="connect" />);

    expect(await screen.findByText("Lana found one account ready on this Mac.")).toBeTruthy();
    const heading = screen.getByRole("heading", { level: 1, name: "Connect an AI service" });
    expect(heading.nextElementSibling?.textContent).toBe(
      "Lana found one account ready on this Mac."
    );
    expect(screen.queryByText(EMPTY_BODY)).toBeNull();
    expect(screen.getByText("Claude Code")).toBeTruthy();
    expect(screen.getByText("Signed in")).toBeTruthy();
    expect(screen.getByText("a-very-long-email-address-for-testing@subdomain.example.com")).toBeTruthy();
    expect(
      screen.getByText(
        "Uses your Claude plan. Messages count toward the plan's usage limits. Lana adds no charge."
      )
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Use Claude Code" })).toBeTruthy();
    expect(container.querySelector(".setup-ready-card .setup-cost svg")).not.toBeNull();

    // Signed in alone never enables Continue.
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
    expect(screen.queryByText(USE_FOR_LANA_REASON)).toBeNull();
    expect(storedDraft().claudeCode).toBeFalsy();

    fireEvent.click(screen.getByRole("button", { name: "Use Claude Code" }));
    expect(screen.getByText("✓ Selected")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Change" })).toBeTruthy();
    expect(container.querySelector(".setup-acct.is-selected")).not.toBeNull();
    expect(continueButton().disabled).toBe(false);
    expect(screen.queryByText(REASON)).toBeNull();
    expect(storedDraft().claudeCode).toBe(true);
    expect(storedDraft().claudeAccount).toEqual({
      email: "a-very-long-email-address-for-testing@subdomain.example.com",
      plan: "max",
    });

    // Change drops the explicit choice again.
    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    expect(await screen.findByText("Lana found one account ready on this Mac.")).toBeTruthy();
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
    expect(storedDraft().claudeCode).toBe(false);
  });

  it("does not select a freshly signed-in account automatically", async () => {
    vi.mocked(routerApi.getClaudeAgent)
      .mockResolvedValueOnce(claudeStatus(SIGNED_OUT))
      .mockResolvedValue(claudeStatus(account({})));
    vi.mocked(routerApi.startClaudeSignIn).mockResolvedValue({
      state: "succeeded",
      error: "",
      started_at: null,
      finished_at: null,
    });
    render(<SetupWizard step="connect" />);
    fireEvent.click(await screen.findByRole("button", { name: "Sign in to Claude" }));

    expect(await screen.findByText("Lana found one account ready on this Mac.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Use Claude Code" })).toBeTruthy();
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
    expect(storedDraft().claudeCode).toBeFalsy();
  });

  it("lists other services under Use a different service", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(account({})));
    render(<SetupWizard step="connect" />);
    await screen.findByText("Lana found one account ready on this Mac.");

    const toggle = screen.getByRole("button", { name: "Use a different service" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");

    expect(screen.getByText("OpenAI")).toBeTruthy();
    expect(screen.getByText("Pay per use, billed by OpenAI")).toBeTruthy();
    const more = screen.getByRole("button", { name: /More:/ });
    expect(more.textContent).toContain("Groq");
    expect(more.textContent).toContain("Cerebras");
    expect(screen.getAllByRole("button", { name: "Add key" }).length).toBe(6);

    // Add key opens the key form inline.
    fireEvent.click(screen.getAllByRole("button", { name: "Add key" })[0] as HTMLElement);
    expect(screen.getByLabelText("API key")).toBeTruthy();
  });
});

describe("Connect: inline key cards", () => {
  it("connects a key inline from Add key: paste, automatic test, selected card", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(account({})));
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: true, latency_ms: 87 });
    const { container } = render(<SetupWizard step="connect" />);
    await screen.findByText("Lana found one account ready on this Mac.");

    fireEvent.click(screen.getByRole("button", { name: "Use a different service" }));
    const row = screen.getByText("OpenAI").closest(".setup-svc-item") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Add key" }));

    const key = screen.getByLabelText("API key");
    fireEvent.paste(key, { clipboardData: { getData: () => " sk-openai-key " } });

    expect(await screen.findByText("✓ Selected")).toBeTruthy();
    expect(vi.mocked(setupApi.testProvider)).toHaveBeenCalledWith({
      kind: "openai",
      baseUrl: "",
      apiKey: "sk-openai-key",
    });
    expect(screen.queryByLabelText("API key")).toBeNull();
    const card = container.querySelector('.setup-acct.is-selected[aria-label="OpenAI"]') as HTMLElement;
    expect(card).not.toBeNull();
    expect(within(card).getByText("✓ Selected")).toBeTruthy();
    expect(card.textContent).toContain("Pay per use");
    expect(card.textContent).toContain("billed by OpenAI");
    expect(card.querySelector(".setup-acct-meta")?.textContent).toBe(
      "Pay per use · billed by OpenAI"
    );
    expect(storedDraft().connections).toEqual([
      { id: "openai", apiKey: "sk-openai-key", baseUrl: "", latencyMs: 87 },
    ]);
    expect(continueButton().disabled).toBe(false);
  });

  it("shows a rejected key on the Add key card and keeps it disconnected", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(account({})));
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: false, status: 401, message: "401 Unauthorized" });
    render(<SetupWizard step="connect" />);
    await screen.findByText("Lana found one account ready on this Mac.");

    fireEvent.click(screen.getByRole("button", { name: "Use a different service" }));
    const row = screen.getByText("DeepSeek").closest(".setup-svc-item") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Add key" }));
    const key = screen.getByLabelText("API key") as HTMLInputElement;
    fireEvent.change(key, { target: { value: "sk-bad" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    const error = await screen.findByText(/DeepSeek rejected this key\. Check that you copied all of it/);
    const wrap = error.closest(".err");
    expect(wrap?.textContent).toContain(
      "DeepSeek rejected this key. Check that you copied all of it, and that it isn't revoked."
    );
    expect(wrap?.querySelector('a.link[href="https://platform.deepseek.com/api_keys"]')).not.toBeNull();
    expect(key.getAttribute("aria-invalid")).toBe("true");
    expect(screen.queryByText("✓ Selected")).toBeNull();
    expect(storedDraft().connections || []).toEqual([]);
    expect(storedDraft().claudeCode).toBeFalsy();
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
  });
});

describe("Connect: Claude Code sign-in", () => {
  it("signs in, shows the Signed in pill, and Use for Lana selects the account", async () => {
    const RUNNING = { state: "running" as const, error: "", started_at: "2026-12-21T10:00:00Z", finished_at: null };
    vi.mocked(routerApi.getClaudeAgent)
      .mockResolvedValueOnce(claudeStatus(SIGNED_OUT))
      .mockResolvedValue(claudeStatus(account({})));
    vi.mocked(routerApi.startClaudeSignIn).mockResolvedValue(RUNNING);
    vi.mocked(routerApi.getClaudeSignIn).mockResolvedValue(RUNNING);
    const { container } = render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Sign in to Claude" });

    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      fireEvent.click(screen.getByRole("button", { name: "Sign in to Claude" }));
      const panel = await screen.findByRole("status", { name: "Claude Code sign-in" });
      expect(panel.textContent).toContain("Opening Claude Code sign-in in your browser");
      expect(vi.mocked(routerApi.startClaudeSignIn)).toHaveBeenCalledWith("claude-code");

      vi.mocked(routerApi.getClaudeSignIn).mockResolvedValue({
        state: "succeeded",
        error: "",
        started_at: null,
        finished_at: null,
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(SIGN_IN_POLL_MS);
      });
      expect(await screen.findByText("Lana found one account ready on this Mac.")).toBeTruthy();
      const ready = container.querySelector(".setup-ready-card") as HTMLElement;
      expect(within(ready).getByText("Signed in")).toBeTruthy();
      expect(within(ready).getByRole("button", { name: "Use Claude Code" })).toBeTruthy();
      expect(storedDraft().claudeCode).toBeFalsy();
    } finally {
      vi.useRealTimers();
    }

    // With another service connected, the signed-in account sits in the list
    // with Use for Lana.
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: true, latency_ms: 12 });
    fireEvent.click(screen.getByRole("button", { name: "Use a different service" }));
    const row = screen.getByText("OpenAI").closest(".setup-svc-item") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Add key" }));
    fireEvent.change(screen.getByLabelText("API key"), { target: { value: "sk-openai-key" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("✓ Selected");
    expect(screen.getByText("Signed in")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Use for Lana" }));
    const selected = container.querySelector('.setup-acct.is-selected[aria-label="Claude Code"]') as HTMLElement;
    expect(selected).not.toBeNull();
    expect(within(selected).getByText("✓ Selected")).toBeTruthy();
    expect(selected.textContent).toContain("me@lana.dev");
    expect(storedDraft().claudeCode).toBe(true);
    expect(storedDraft().claudeAccount).toEqual({ email: "me@lana.dev", plan: "max" });
  });

  it("shows the failed sign-in state with Show error and retries with Try again", async () => {
    vi.mocked(routerApi.getClaudeAgent)
      .mockResolvedValueOnce(
        claudeStatus(account({ logged_in: false, email: "", plan: "", login_command: "claude auth login" }))
      )
      .mockResolvedValue(claudeStatus(account({})));
    vi.mocked(routerApi.startClaudeSignIn)
      .mockResolvedValueOnce({
        state: "failed",
        error: "browser did not open",
        started_at: null,
        finished_at: null,
      })
      .mockResolvedValue({
        state: "succeeded",
        error: "",
        started_at: null,
        finished_at: null,
      });
    render(<SetupWizard step="connect" />);
    fireEvent.click(await screen.findByRole("button", { name: "Sign in to Claude" }));

    const alert = await screen.findByRole("alert", { name: "Claude Code sign-in" });
    expect(alert.textContent).toContain("Sign-in failed");
    expect(alert.textContent).toContain("The sign-in did not finish. Try again.");
    expect(alert.textContent).not.toContain("claude auth login");
    const details = screen.getByText("Show error").closest("details") as HTMLDetailsElement;
    expect(details.querySelector("pre")?.textContent).toBe("browser did not open");
    expect(within(alert).getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(storedDraft().claudeCode).toBeFalsy();

    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Lana found one account ready on this Mac.")).toBeTruthy();
    expect(vi.mocked(routerApi.startClaudeSignIn)).toHaveBeenCalledTimes(2);
    expect(screen.getByText("Signed in")).toBeTruthy();
  });

  it("notes when Claude Code is not installed", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(claudeStatus(null));
    render(<SetupWizard step="connect" />);
    expect(await screen.findByText(/Claude Code is not installed\./)).toBeTruthy();
    const link = screen.getByRole("link", { name: /Get Claude Code/ });
    expect(link.getAttribute("href")).toBe(CLAUDE_CODE_DOCS);
    expect(screen.queryByRole("button", { name: "Sign in to Claude" })).toBeNull();
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
  });
});

describe("Connect: error states", () => {
  it("shows a cancelled sign-in inside the Claude choice", async () => {
    vi.mocked(routerApi.startClaudeSignIn).mockResolvedValue({
      state: "cancelled",
      error: "",
      started_at: null,
      finished_at: null,
    });
    render(<SetupWizard step="connect" />);
    fireEvent.click(await screen.findByRole("button", { name: "Sign in to Claude" }));
    expect(await screen.findByText("Sign-in was cancelled. Nothing was connected.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(storedDraft().connections || []).toEqual([]);
    expect(storedDraft().claudeCode).toBeFalsy();
  });

  it("shows a failed sign-in with the raw error under Show error", async () => {
    vi.mocked(routerApi.startClaudeSignIn).mockResolvedValue({
      state: "failed",
      error: "browser did not open: token exchange refused",
      started_at: null,
      finished_at: null,
    });
    render(<SetupWizard step="connect" />);
    fireEvent.click(await screen.findByRole("button", { name: "Sign in to Claude" }));

    const alert = await screen.findByRole("alert", { name: "Claude Code sign-in" });
    expect(alert.textContent).toContain("Sign-in failed");
    expect(alert.textContent).toContain("The sign-in did not finish. Try again.");
    expect(alert.textContent).toContain("browser did not open: token exchange refused");
    expect(screen.getByText("Show error")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  it("shows a failed sign-in reported by the Claude Code status", async () => {
    vi.mocked(routerApi.getClaudeAgent).mockResolvedValue(
      claudeStatus(
        account({
          logged_in: false,
          email: "",
          plan: "",
          sign_in: {
            state: "failed",
            error: "claude auth login exited with status 1",
            started_at: "2026-12-21T10:00:00Z",
            finished_at: "2026-12-21T10:00:02Z",
          },
        })
      )
    );
    render(<SetupWizard step="connect" />);
    const alert = await screen.findByRole("alert", { name: "Claude Code sign-in" });
    expect(alert.textContent).toContain("Sign-in failed");
    expect(alert.textContent).toContain("claude auth login exited with status 1");
  });

  it("shows a rejected key with a red input border and a link to get a key", async () => {
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: false, status: 401, message: "401 Unauthorized" });
    const { container } = render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Paste a key" });
    fireEvent.click(screen.getByRole("button", { name: "Paste a key" }));

    const key = screen.getByLabelText("API key") as HTMLInputElement;
    fireEvent.change(key, { target: { value: "sk-bad" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    const error = await screen.findByText(/OpenAI rejected this key\. Check that you copied all of it/);
    const wrap = error.closest(".err");
    expect(wrap?.textContent).toContain(
      "OpenAI rejected this key. Check that you copied all of it, and that it isn't revoked."
    );
    expect(wrap?.querySelector('a.link[href="https://platform.openai.com/api-keys"]')).not.toBeNull();
    expect(key.getAttribute("aria-invalid")).toBe("true");
    expect(container.querySelector(".input.is-error")).not.toBeNull();
    expect(storedDraft().connections || []).toEqual([]);
    expect(continueButton().disabled).toBe(true);
    expect(screen.getByText(REASON)).toBeTruthy();
  });

  it("shows connected but no models and Check again retries the key", async () => {
    vi.mocked(setupApi.testProvider).mockResolvedValueOnce({ ok: false, status: 404, message: "model not found" });
    vi.mocked(setupApi.testProvider).mockResolvedValueOnce({ ok: true, latency_ms: 40 });
    render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Paste a key" });
    fireEvent.click(screen.getByRole("button", { name: "Paste a key" }));
    fireEvent.change(screen.getByLabelText("API key"), { target: { value: "sk-no-models" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    expect(
      await screen.findByText(
        "Connected, but this key has no models Lana can use. Often the account has no credit yet, or the key's project has no model access."
      )
    ).toBeTruthy();
    const billing = screen.getByRole("link", { name: /Open OpenAI billing/ });
    expect(billing.getAttribute("href")).toBe(
      "https://platform.openai.com/settings/organization/billing/overview"
    );
    expect(screen.getByRole("button", { name: "Use another service" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    expect(await screen.findByText("✓ Selected")).toBeTruthy();
    await waitFor(() =>
      expect(storedDraft().connections).toEqual([
        { id: "openai", apiKey: "sk-no-models", baseUrl: "", latencyMs: 40 },
      ])
    );
  });

  it("Use another service closes the key form and returns to the choices", async () => {
    vi.mocked(setupApi.testProvider).mockResolvedValue({ ok: false, status: 404, message: "model not found" });
    render(<SetupWizard step="connect" />);
    await screen.findByRole("button", { name: "Paste a key" });
    fireEvent.click(screen.getByRole("button", { name: "Paste a key" }));
    fireEvent.change(screen.getByLabelText("API key"), { target: { value: "sk-no-models" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByRole("button", { name: "Use another service" });

    fireEvent.click(screen.getByRole("button", { name: "Use another service" }));
    expect(screen.queryByLabelText("API key")).toBeNull();
    expect(screen.getByText("I have an API key")).toBeTruthy();
    expect(continueButton().disabled).toBe(true);
  });
});
