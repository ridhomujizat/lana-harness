import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { getUsage, normalizeUsage } from "../api/usage";
import type { Usage } from "../api/usage";
import { UsagePage, money, tokensText } from "./usage-page";

/* Home is the usage dashboard (spec 86). The endpoint module is mocked, and
   the Limits mode's Router quota view is stubbed: it has its own tests. */
vi.mock("../api/usage", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/usage")>();
  return { ...actual, getUsage: vi.fn() };
});

vi.mock("./router/quota", () => ({
  RouterQuota: () => <div>Router quota stub</div>,
}));

const DAY = 86400000;
const NO_DAYS = { from: "", to: "" };

function makeUsage(overrides: Partial<Usage> = {}): Usage {
  return normalizeUsage({
    range: "30d",
    env: "all",
    source: "all",
    from: 1764000000000,
    to: 1764000000000 + 2 * DAY,
    bucket_ms: DAY,
    scan: { running: false, files_done: 10, files_total: 10, finished_at: 1 },
    now: { sessions_running: 2, sessions_waiting_input: 1 },
    totals: {
      cost_usd: 1302.8,
      cost_partial: false,
      unpriced_tokens: 0,
      sessions: 442,
      tokens: 1800000000,
      input_tokens: 21600000,
      cache_read_tokens: 1710000000,
      cache_write_tokens: 54000000,
      output_tokens: 14200000,
      reasoning_tokens: 0,
      cache_savings_usd: 8412.06,
      fast_cost_usd: 118.4,
    },
    cost_by_type: { input: 64.8, cache_read: 702.14, cache_write: 281.7, output: 232.66, other: 21.5 },
    sources: [
      { source: "claude", sessions: 318, cost_usd: 1041.22, tokens: 1420000000, cached_tokens: 1380000000, first_at: 1 },
      { source: "lana", sessions: 84, cost_usd: 201.65, tokens: 312000000, cached_tokens: 280000000, first_at: 1 },
    ],
    environments: [
      { env: "workbench", sessions: 200, cost_usd: 660.58, tokens: 900000000 },
      { env: "lana", sessions: 84, cost_usd: 201.65, tokens: 312000000 },
      { env: "terminal", sessions: 158, cost_usd: 440.57, tokens: 588000000 },
    ],
    series: [
      { start: 1764000000000, sources: { claude: { cost_usd: 10, tokens: 1000 } } },
      { start: 1764000000000 + DAY, sources: { claude: { cost_usd: 30, tokens: 3000 }, lana: { cost_usd: 5, tokens: 500 } } },
    ],
    by_model: [
      { model: "claude-opus-5-5", source: "claude", cost_usd: 812.3, tokens: 1120000000, sessions: 200 },
      { model: "deepseek-v4", source: "lana", cost_usd: 96.12, tokens: 188000000, sessions: 40 },
    ],
    by_project: [{ project: "lana-harness", source: "claude", cost_usd: 498.2, tokens: 702000000, sessions: 90 }],
    by_day: [{ start: 1764000000000 + DAY, cost_usd: 35, tokens: 3500, sessions: 3 }],
    ...overrides,
  });
}

beforeEach(() => {
  window.location.hash = "#/usage";
});

afterEach(() => {
  vi.mocked(getUsage).mockReset();
});

describe("formatting", () => {
  it("formats money with cents and tokens with units", () => {
    expect(money(1302.8)).toBe("$1,302.80");
    expect(money(0)).toBe("$0.00");
    expect(tokensText(1800000000)).toBe("1.80B");
    expect(tokensText(21600000)).toBe("21.6M");
    expect(tokensText(1420)).toBe("1.4K");
  });
});

describe("usage dashboard (REQ-USG-010)", () => {
  it("renders the total, the sources, the live line and the model breakdown", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    expect(await screen.findByText("$1,302.80")).toBeTruthy();
    expect(getUsage).toHaveBeenCalledWith("30d", "all", "all", NO_DAYS);
    expect(screen.getByText("Claude Code")).toBeTruthy();
    expect(screen.getByText("$1,041.22")).toBeTruthy();
    expect(screen.getByText("2 running")).toBeTruthy();
    expect(screen.getByText("1 waiting for you")).toBeTruthy();
    expect(screen.getByText("claude-opus-5-5")).toBeTruthy();
    expect(screen.getByText("Fast mode $118.40")).toBeTruthy();
    expect(screen.getByText("Daily cost")).toBeTruthy();
  });

  it("switches to tokens without a new request", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    fireEvent.click(screen.getByRole("tab", { name: "Tokens" }));
    expect(await screen.findByText("Daily tokens")).toBeTruthy();
    expect(screen.getByText("Cache hit rate")).toBeTruthy();
    expect(getUsage).toHaveBeenCalledTimes(1);
    expect(window.location.hash).toBe("#/usage?mode=tokens");
  });

  it("shows projects in the breakdown", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    fireEvent.click(screen.getByRole("tab", { name: "Project" }));
    expect(await screen.findByText("lana-harness")).toBeTruthy();
  });

  it("refetches with the chosen environment and writes it to the hash", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    fireEvent.click(screen.getByRole("button", { name: /All environments/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Workbench/ }));
    await waitFor(() => expect(getUsage).toHaveBeenLastCalledWith("30d", "workbench", "all", NO_DAYS));
    expect(window.location.hash).toBe("#/usage?env=workbench");
  });

  it("restores the range and source from the hash", async () => {
    window.location.hash = "#/usage?range=7d&source=claude";
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    expect(getUsage).toHaveBeenCalledWith("7d", "all", "claude", NO_DAYS);
  });

  it("shows Router proxy calls as their own source (REQ-USG-014)", async () => {
    window.location.hash = "#/usage?source=proxy";
    const base = makeUsage();
    vi.mocked(getUsage).mockResolvedValue(
      makeUsage({
        sources: [
          ...base.sources,
          { source: "proxy", sessions: 0, cost_usd: 73.4, tokens: 707000000, cached_tokens: 600000000, first_at: 1 },
        ],
      })
    );
    render(<UsagePage />);
    expect(await screen.findAllByText("Router proxy")).not.toHaveLength(0);
    expect(screen.getByText("$73.40")).toBeTruthy();
    expect(getUsage).toHaveBeenCalledWith("30d", "all", "proxy", NO_DAYS);
  });

  it("lists the Codex source with the OpenAI logo (spec 88 REQ-WCX-006)", async () => {
    window.location.hash = "#/usage?source=codex";
    vi.mocked(getUsage).mockResolvedValue(
      makeUsage({
        sources: [
          { source: "codex", sessions: 4, cost_usd: 12.5, tokens: 900000, cached_tokens: 700000, first_at: 1 },
        ],
      }),
    );
    const { container } = render(<UsagePage />);
    expect(await screen.findAllByText("Codex")).not.toHaveLength(0);
    expect(container.querySelector('[data-agent="codex"]')).toBeTruthy();
    expect(getUsage).toHaveBeenCalledWith("30d", "all", "codex", NO_DAYS);

    fireEvent.click(screen.getByRole("button", { name: /Codex/ }));
    expect(await screen.findByRole("menuitem", { name: /Codex/ })).toBeTruthy();
  });

  it("picks a preset from the range picker", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    fireEvent.click(screen.getByRole("button", { name: /Last 30 days/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Last 7 days" }));
    await waitFor(() => expect(getUsage).toHaveBeenLastCalledWith("7d", "all", "all", NO_DAYS));
    expect(window.location.hash).toBe("#/usage?range=7d");
  });

  it("picks a custom range with two calendar clicks (REQ-USG-017)", async () => {
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    fireEvent.click(screen.getByRole("button", { name: /Last 30 days/ }));
    const month = new Date();
    const name = (day: number) =>
      new Date(month.getFullYear(), month.getMonth(), day).toLocaleDateString("en-US", {
        day: "numeric",
        month: "long",
        year: "numeric",
      });
    const key = (day: number) =>
      `${month.getFullYear()}-${String(month.getMonth() + 1).padStart(2, "0")}-${String(day).padStart(2, "0")}`;
    /* The later day first: the order of the clicks does not matter. */
    fireEvent.click(await screen.findByRole("button", { name: name(1) }));
    fireEvent.click(screen.getByRole("button", { name: name(1) }));
    await waitFor(() =>
      expect(getUsage).toHaveBeenLastCalledWith("custom", "all", "all", { from: key(1), to: key(1) })
    );
    expect(window.location.hash).toBe(`#/usage?range=custom&from=${key(1)}&to=${key(1)}`);
  });

  it("restores a custom range from the hash and drops a bad one", async () => {
    window.location.hash = "#/usage?range=custom&from=2026-12-01&to=2026-12-09";
    vi.mocked(getUsage).mockResolvedValue(makeUsage());
    const { unmount } = render(<UsagePage />);
    await screen.findByText("$1,302.80");
    expect(getUsage).toHaveBeenCalledWith("custom", "all", "all", { from: "2026-12-01", to: "2026-12-09" });
    expect(screen.getByRole("button", { name: /1 – 9 Dec 2026/ })).toBeTruthy();
    unmount();

    vi.mocked(getUsage).mockClear();
    window.location.hash = "#/usage?range=custom&from=2026-12-09&to=2026-12-01";
    render(<UsagePage />);
    await screen.findByText("$1,302.80");
    expect(getUsage).toHaveBeenCalledWith("30d", "all", "all", NO_DAYS);
  });

  it("shows the scan progress while the first scan runs (REQ-USG-011)", async () => {
    vi.mocked(getUsage).mockResolvedValue(
      makeUsage({ scan: { running: true, files_done: 120, files_total: 3312, finished_at: 0 } })
    );
    render(<UsagePage />);
    expect(await screen.findByText(/Reading usage history… 120 of 3,312 files/)).toBeTruthy();
  });

  it("notes unpriced tokens", async () => {
    vi.mocked(getUsage).mockResolvedValue(
      makeUsage({ totals: { ...makeUsage().totals, cost_partial: true, unpriced_tokens: 34600000 } })
    );
    render(<UsagePage />);
    expect(await screen.findByText("+ 34.6M unpriced tokens")).toBeTruthy();
  });

  it("shows the Router limits in Limits mode", async () => {
    window.location.hash = "#/usage?mode=limits";
    render(<UsagePage />);
    expect(await screen.findByText("Router quota stub")).toBeTruthy();
    expect(getUsage).not.toHaveBeenCalled();
  });

  it("shows an error when the first request fails", async () => {
    vi.mocked(getUsage).mockRejectedValue(new Error("boom"));
    render(<UsagePage />);
    expect(await screen.findByText("Could not load usage")).toBeTruthy();
  });
});
