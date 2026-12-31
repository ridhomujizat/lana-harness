import { act, render, fireEvent } from "@testing-library/react";
import { createElement as h } from "react";
import { describe, expect, it, vi } from "vitest";
import { parseChartSpec, MAX_CHART_POINTS, MAX_CHART_SERIES } from "./chart-spec";
import { Markdown } from "./markdown";
import { formatCompact } from "../views/chart";

function chartFence(payload: string): string {
  return "```chart\n" + payload + "\n```";
}

describe("formatCompact", () => {
  it("formats billions, millions, thousands, and zero cleanly", () => {
    expect(formatCompact(0)).toBe("0");
    expect(formatCompact(100_200)).toBe("100.2K");
    expect(formatCompact(513_400_000)).toBe("513.4M");
    expect(formatCompact(3_590_000)).toBe("3.59M");
    expect(formatCompact(1_000_000_000)).toBe("1.00B");
  });
});

describe("parseChartSpec", () => {
  it("parses all 10+ supported chart types", () => {
    const cases: unknown[] = [
      {
        type: "area",
        title: "Daily tokens",
        labels: ["DEC 16", "DEC 17", "DEC 18"],
        series: [
          { name: "Claude Code", values: [180, 240, 513] },
          { name: "Command Code", values: [150, 0, 838] },
        ],
      },
      {
        type: "line",
        labels: ["Mon", "Tue"],
        points: true,
        series: [{ name: "p95", values: [120, 95] }],
      },
      {
        type: "bar",
        stacked: true,
        labels: ["A", "B"],
        series: [
          { name: "s1", values: [4, 7] },
          { name: "s2", values: [2, 5] },
        ],
      },
      {
        type: "hbar",
        title: "Top tools",
        items: [
          { label: "read_file", value: 84 },
          { label: "bash", value: 42 },
        ],
      },
      {
        type: "donut",
        title: "Share",
        items: [
          { label: "Go", value: 60 },
          { label: "TS", value: 40 },
        ],
      },
      {
        type: "pie",
        title: "Solid",
        items: [
          { label: "Web", value: 70 },
          { label: "CLI", value: 30 },
        ],
      },
      {
        type: "gauge",
        value: 72,
        min: 0,
        max: 100,
        target: 80,
        unit: "%",
      },
      {
        type: "scatter",
        x_label: "Latency",
        y_label: "Cost",
        series: [
          {
            name: "Models",
            points: [
              { x: 100, y: 0.2, r: 6, label: "Fast" },
              { x: 400, y: 1.5, r: 10, label: "Smart" },
            ],
          },
        ],
      },
      {
        type: "radar",
        labels: ["Speed", "Quality", "Cost", "Context", "Tools"],
        series: [{ name: "Model A", values: [90, 80, 95, 70, 85] }],
      },
      {
        type: "heatmap",
        rows: ["Mon", "Tue"],
        cols: ["AM", "PM"],
        values: [
          [12, 48],
          [32, 90],
        ],
      },
      {
        type: "funnel",
        items: [
          { label: "Visited", value: 1000 },
          { label: "Tried", value: 420 },
          { label: "Converted", value: 120 },
        ],
      },
    ];

    for (const c of cases) {
      const res = parseChartSpec(JSON.stringify(c));
      expect(res.ok, JSON.stringify(c)).toBe(true);
    }
  });

  it("rejects malformed JSON and invalid specs without throwing", () => {
    expect(parseChartSpec("")).toMatchObject({ ok: false });
    expect(parseChartSpec("{not json")).toMatchObject({ ok: false });
    expect(parseChartSpec("[]")).toMatchObject({ ok: false });
    expect(parseChartSpec(JSON.stringify({ type: "unknown" }))).toMatchObject({ ok: false });
    expect(
      parseChartSpec(JSON.stringify({ type: "radar", labels: ["A", "B"], series: [] }))
    ).toMatchObject({ ok: false });
    expect(
      parseChartSpec(
        JSON.stringify({ type: "heatmap", rows: ["r1"], cols: ["c1", "c2"], values: [[1]] })
      )
    ).toMatchObject({ ok: false });
  });

  it("enforces point and series limits", () => {
    const tooManyLabels = Array.from({ length: MAX_CHART_POINTS + 1 }, (_, i) => String(i));
    const tooManyValues = tooManyLabels.map((_, i) => i);
    expect(
      parseChartSpec(
        JSON.stringify({
          type: "line",
          labels: tooManyLabels,
          series: [{ name: "x", values: tooManyValues }],
        })
      )
    ).toMatchObject({ ok: false });

    const tooManySeries = Array.from({ length: MAX_CHART_SERIES + 1 }, (_, i) => ({
      name: `s${i}`,
      values: [1, 2],
    }));
    expect(
      parseChartSpec(
        JSON.stringify({
          type: "bar",
          labels: ["a", "b"],
          series: tooManySeries,
        })
      )
    ).toMatchObject({ ok: false });
  });
});

describe("Markdown chart fence", () => {
  it("renders all chart types cleanly", () => {
    const specs = [
      { type: "area", title: "Area", labels: ["A", "B"], series: [{ name: "s", values: [1, 2] }] },
      { type: "line", title: "Line", labels: ["A", "B"], series: [{ name: "s", values: [1, 2] }] },
      { type: "bar", title: "Bar", labels: ["A", "B"], series: [{ name: "s", values: [1, 2] }] },
      { type: "hbar", title: "HBar", items: [{ label: "A", value: 10 }, { label: "B", value: 5 }] },
      { type: "donut", title: "Donut", items: [{ label: "A", value: 6 }, { label: "B", value: 4 }] },
      { type: "pie", title: "Pie", items: [{ label: "A", value: 6 }, { label: "B", value: 4 }] },
      { type: "gauge", title: "Gauge", value: 80, min: 0, max: 100 },
      { type: "scatter", title: "Scatter", series: [{ name: "s", points: [{ x: 1, y: 2 }, { x: 3, y: 4 }] }] },
      { type: "radar", title: "Radar", labels: ["A", "B", "C"], series: [{ name: "s", values: [5, 7, 6] }] },
      { type: "heatmap", title: "Heat", rows: ["r1"], cols: ["c1", "c2"], values: [[1, 9]] },
      { type: "funnel", title: "Funnel", items: [{ label: "In", value: 100 }, { label: "Out", value: 40 }] },
    ];

    for (const spec of specs) {
      const { container } = render(h(Markdown, { text: chartFence(JSON.stringify(spec)) }));
      expect(container.querySelector(`[data-chart-type="${spec.type}"]`)).not.toBeNull();
    }
  });

  it("toggles between chart view and source view", () => {
    const raw = JSON.stringify({
      type: "area",
      title: "Traffic",
      labels: ["a", "b"],
      series: [{ name: "hits", values: [5, 12] }],
    });
    const { container } = render(h(Markdown, { text: chartFence(raw) }));
    const toggle = container.querySelector<HTMLButtonElement>(".md-chart-toggle");
    expect(toggle).not.toBeNull();
    fireEvent.click(toggle!);
    expect(container.querySelector(".md-chart-source")?.textContent).toBe(raw);
    fireEvent.click(toggle!);
    expect(container.querySelector(".md-chart-source")).toBeNull();
  });

  it("falls back to a code block when JSON is invalid", () => {
    const bad = "{ invalid json";
    const { container } = render(h(Markdown, { text: chartFence(bad) }));
    expect(container.querySelector(".md-chart")).toBeNull();
    expect(container.querySelector(".md-chart-fallback .md-code-text")?.textContent).toBe(bad);
  });
});

it("delays chart parsing until near the viewport, then releases the observer", () => {
  let notify!: (entries: Partial<IntersectionObserverEntry>[]) => void;
  const unobserve = vi.fn();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(callback: typeof notify) { notify = callback; }
    observe() {}
    unobserve = unobserve;
    disconnect() {}
  });
  try {
    const { container } = render(h(Markdown, { text: chartFence("invalid") }));
    const target = container.querySelector(".md-code")!.parentElement!;
    expect(container.querySelector(".md-chart-error")).toBeNull();
    act(() => notify([{ target, isIntersecting: true }]));
    expect(container.querySelector(".md-chart-error")).toBeTruthy();
    expect(unobserve).toHaveBeenCalledWith(target);
  } finally {
    vi.unstubAllGlobals();
  }
});
