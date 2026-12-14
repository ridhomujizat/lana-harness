import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";

import * as router from "../api/router";
import * as usageApi from "../api/usage";
import { WorkbenchUsageButton } from "./workbench-usage";

vi.mock("../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/router")>();
  return {
    ...actual,
    getRouterLimits: vi.fn(),
    refreshRouterLimits: vi.fn(),
    getClaudeAgent: vi.fn(),
    getAntigravity: vi.fn(),
    getRouter: vi.fn(),
  };
});

vi.mock("../api/usage", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/usage")>();
  return { ...actual, getUsage: vi.fn() };
});

const HOUR = 3600000;

function usage(range: "24h" | "7d") {
  return usageApi.normalizeUsage({
    range,
    bucket_ms: range === "24h" ? HOUR : 86400000,
    totals: { tokens: 1_500_000, output_tokens: 20_000, sessions: 3 } as usageApi.UsageTotals,
    sources: [{ source: "claude", sessions: 3, cost_usd: 1, tokens: 1_500_000, cached_tokens: 0, first_at: 0 }],
    series: [
      { start: 0, sources: { claude: { cost_usd: 0.5, tokens: 500_000 } } },
      { start: HOUR, sources: { claude: { cost_usd: 0.5, tokens: 1_000_000 } } },
    ],
  });
}

function setup() {
  vi.mocked(usageApi.getUsage).mockImplementation(async (range) => usage(range as "24h" | "7d"));
  vi.mocked(router.getRouterLimits).mockResolvedValue([
    { provider: "yeta", kind: "openai_compat", balance: { currency: "USD", total: 4, granted: 0, topped_up: 4 } },
    { provider: "cmd", kind: "commandcode", plan: { name: "Pro", status: "active" } },
    { provider: "agy1", kind: "antigravity", windows: [{ type: "weekly", status: "allowed", utilization: 0.1 }] },
    { provider: "codex", kind: "codex", windows: [{ type: "five_hour", status: "allowed", utilization: 0.2 }] },
    {
      provider: "work",
      kind: "claude-code",
      windows: [{ type: "five_hour", status: "allowed", utilization: 0.42 }],
    },
  ]);
  vi.mocked(router.getRouter).mockResolvedValue({
    providers: [
      { name: "cmd", kind: "commandcode" },
      { name: "yeta", kind: "openai_compat", base_url: "https://example.invalid/v1" },
    ],
  } as unknown as router.RouterOverview);
  vi.mocked(router.getClaudeAgent).mockResolvedValue({
    accounts: [
      {
        name: "work",
        builtin: false,
        logged_in: true,
        display_name: "Work",
        label: "Work",
        email: "",
        plan: "max",
        windows: [],
      },
    ],
  } as unknown as router.ClaudeAgentStatus);
  vi.mocked(router.getAntigravity).mockResolvedValue({
    accounts: [{ name: "agy1", display_name: "Agy Main" }],
  } as unknown as router.AntigravityStatus);
  render(<WorkbenchUsageButton />);
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  localStorage.clear();
});

describe("Workbench usage button", () => {
  it("opens the tokens of the last 24 hours and the plan limits", async () => {
    setup();
    expect(usageApi.getUsage).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Usage" }));
    expect((await screen.findAllByText("1.50M")).length).toBeGreaterThan(0);
    expect(usageApi.getUsage).toHaveBeenCalledWith("24h", "all", "all");
    expect(screen.getByText("Hourly tokens")).toBeTruthy();
    await screen.findByText("Work");
    expect(screen.getByText("Claude Code · Max")).toBeTruthy();
    expect(screen.getByText(/42 % used/)).toBeTruthy();
  });

  it("orders the limits: Claude Code, Codex, Antigravity, Command Code, then the rest", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "Usage" }));
    await screen.findByText("Command Code");
    const names = Array.from(document.querySelectorAll(".wbu-acc-top b")).map((b) => b.textContent);
    expect(names).toEqual(["Work", "Codex", "Agy Main", "Command Code", "yeta"]);
    /* The Command Code row carries its own logo, not a monogram. */
    const cmd = document.querySelectorAll(".wbu-acc-top")[3]!;
    expect(cmd.querySelector("[data-monogram]")).toBeNull();
  });

  it("switches to daily tokens for 7 days", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "Usage" }));
    await screen.findByText("Hourly tokens");
    fireEvent.click(screen.getByRole("button", { name: "7 days" }));
    await waitFor(() => expect(usageApi.getUsage).toHaveBeenCalledWith("7d", "all", "all"));
    await screen.findByText("Daily tokens");
  });
});
