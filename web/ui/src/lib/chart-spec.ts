/* Declarative JSON spec for fenced ```chart blocks in markdown chat output.
   Hand-drawn SVG in views/chart.tsx without Electron, Chromium, or third-party
   chart libraries. Supports 10 chart types styled after lana's Usage chart:
   area, line, bar, hbar, pie/donut, gauge, scatter, radar, heatmap, funnel.
   Invalid JSON or specs fall back cleanly to a code block. */

export const CHART_TYPES = [
  "area",
  "line",
  "bar",
  "hbar",
  "pie",
  "donut",
  "gauge",
  "scatter",
  "radar",
  "heatmap",
  "funnel",
] as const;
export type ChartType = (typeof CHART_TYPES)[number];

export const MAX_CHART_BYTES = 48 * 1024;
export const MAX_CHART_POINTS = 400;
export const MAX_CHART_SERIES = 12;

export interface ChartDataSeries {
  name: string;
  values: number[];
  color?: string;
}

export interface ChartPieItem {
  label: string;
  value: number;
  color?: string;
}

export interface ChartScatterPoint {
  x: number;
  y: number;
  r?: number;
  label?: string;
}

export interface ChartScatterSeries {
  name: string;
  points: ChartScatterPoint[];
  color?: string;
}

export interface ChartSpecBase {
  title?: string;
  unit?: string;
}

export interface CartesianChartSpec extends ChartSpecBase {
  type: "line" | "area" | "bar" | "hbar";
  labels: string[];
  series: ChartDataSeries[];
  stacked?: boolean;
  showPoints?: boolean;
}

export interface PieChartSpec extends ChartSpecBase {
  type: "pie" | "donut";
  items: ChartPieItem[];
}

export interface GaugeChartSpec extends ChartSpecBase {
  type: "gauge";
  value: number;
  min: number;
  max: number;
  target?: number;
  label?: string;
}

export interface ScatterChartSpec extends ChartSpecBase {
  type: "scatter";
  xLabel?: string;
  yLabel?: string;
  series: ChartScatterSeries[];
}

export interface RadarChartSpec extends ChartSpecBase {
  type: "radar";
  labels: string[];
  series: ChartDataSeries[];
  max?: number;
}

export interface HeatmapChartSpec extends ChartSpecBase {
  type: "heatmap";
  rows: string[];
  cols: string[];
  values: number[][];
}

export interface FunnelChartSpec extends ChartSpecBase {
  type: "funnel";
  items: ChartPieItem[];
}

export type ChartSpec =
  | CartesianChartSpec
  | PieChartSpec
  | GaugeChartSpec
  | ScatterChartSpec
  | RadarChartSpec
  | HeatmapChartSpec
  | FunnelChartSpec;

export type ChartParseResult =
  | { ok: true; spec: ChartSpec }
  | { ok: false; error: string };

/* Editorial palette modeled on lana's Daily tokens usage chart. */
export const CHART_PALETTE = [
  "#d97c54", // terracotta
  "#e0b35e", // warm gold
  "#908be4", // periwinkle
  "#6ea1e6", // sky blue
  "#8ebd65", // sage green
  "#c86d9b", // dusty rose
  "#45a07a", // emerald
  "#6db8a8", // seafoam
  "#e08b6f", // peach
  "#7b8fb2", // slate blue
  "#b59469", // sand
  "#78716c", // warm stone
];

export function chartSeriesColor(index: number, custom?: string): string {
  if (custom && isSafeColor(custom)) {
    return custom;
  }
  return CHART_PALETTE[index % CHART_PALETTE.length] || "#d97c54";
}

function isSafeColor(value: string): boolean {
  const s = value.trim();
  if (/^#[0-9a-fA-F]{3,8}$/.test(s)) {
    return true;
  }
  if (/^var\(--[a-zA-Z0-9_-]+\)$/.test(s)) {
    return true;
  }
  if (/^rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}(\s*,\s*(?:0|1|0?\.\d+))?\s*\)$/.test(s)) {
    return true;
  }
  return false;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return null;
  }
  return value as Record<string, unknown>;
}

function optionalString(value: unknown): string | undefined {
  if (typeof value !== "string") {
    return undefined;
  }
  const trimmed = value.trim();
  return trimmed ? trimmed : undefined;
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function parseByteLength(text: string): number {
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(text).length;
  }
  return text.length;
}

function parseCartesian(
  type: "line" | "area" | "bar" | "hbar",
  obj: Record<string, unknown>
): ChartParseResult {
  let labels: string[] = [];
  let rawSeries: unknown[] = [];

  if (Array.isArray(obj.items) && obj.items.length > 0 && type === "hbar") {
    const vals: number[] = [];
    for (let i = 0; i < obj.items.length; i += 1) {
      const entry = asRecord(obj.items[i]);
      if (!entry) {
        return { ok: false, error: `items[${i}] must be an object` };
      }
      labels.push(optionalString(entry.label) || optionalString(entry.name) || `#${i + 1}`);
      if (!isFiniteNumber(entry.value)) {
        return { ok: false, error: `items[${i}].value must be a finite number` };
      }
      vals.push(entry.value);
    }
    rawSeries = [{ name: optionalString(obj.label) || "Value", values: vals }];
  } else {
    const rawLabels = obj.labels;
    if (!Array.isArray(rawLabels) || rawLabels.length === 0) {
      return { ok: false, error: "labels must be a non-empty array" };
    }
    labels = rawLabels.map((entry) => String(entry ?? ""));
    if (labels.length > MAX_CHART_POINTS) {
      return { ok: false, error: `too many data points (max ${MAX_CHART_POINTS})` };
    }
    if (Array.isArray(obj.series) && obj.series.length > 0) {
      rawSeries = obj.series;
    } else if (Array.isArray(obj.values)) {
      rawSeries = [{ name: optionalString(obj.label) || "Value", values: obj.values }];
    } else {
      return { ok: false, error: "series must be a non-empty array" };
    }
  }

  if (rawSeries.length > MAX_CHART_SERIES) {
    return { ok: false, error: `too many series (max ${MAX_CHART_SERIES})` };
  }

  const series: ChartDataSeries[] = [];
  let totalPoints = 0;
  for (let i = 0; i < rawSeries.length; i += 1) {
    const entry = asRecord(rawSeries[i]);
    if (!entry) {
      return { ok: false, error: `series[${i}] must be an object` };
    }
    if (!Array.isArray(entry.values) || entry.values.length === 0) {
      return { ok: false, error: `series[${i}].values must be a non-empty array` };
    }
    if (entry.values.length !== labels.length) {
      return {
        ok: false,
        error: `series[${i}].values length (${entry.values.length}) must match labels length (${labels.length})`,
      };
    }
    const values: number[] = [];
    for (let j = 0; j < entry.values.length; j += 1) {
      const point = entry.values[j];
      if (!isFiniteNumber(point)) {
        return { ok: false, error: `series[${i}].values[${j}] must be a finite number` };
      }
      values.push(point);
    }
    totalPoints += values.length;
    if (totalPoints > MAX_CHART_POINTS) {
      return { ok: false, error: `too many total points (max ${MAX_CHART_POINTS})` };
    }
    series.push({
      name: optionalString(entry.name) || optionalString(entry.label) || `Series ${i + 1}`,
      values,
      ...(optionalString(entry.color) ? { color: optionalString(entry.color) } : {}),
    });
  }

  return {
    ok: true,
    spec: {
      type,
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      labels,
      series,
      ...(obj.stacked === true ? { stacked: true } : {}),
      ...(obj.points === true ? { showPoints: true } : {}),
    },
  };
}

function parseItems(obj: Record<string, unknown>, kind: string): { items: ChartPieItem[] } | { error: string } {
  let items: ChartPieItem[] = [];
  if (Array.isArray(obj.items) && obj.items.length > 0) {
    for (let i = 0; i < obj.items.length; i += 1) {
      const entry = asRecord(obj.items[i]);
      if (!entry) {
        return { error: `items[${i}] must be an object` };
      }
      const label = optionalString(entry.label) || optionalString(entry.name);
      if (!label) {
        return { error: `items[${i}].label is required` };
      }
      if (!isFiniteNumber(entry.value) || entry.value < 0) {
        return { error: `items[${i}].value must be a non-negative number` };
      }
      items.push({
        label,
        value: entry.value,
        ...(optionalString(entry.color) ? { color: optionalString(entry.color) } : {}),
      });
    }
  } else if (Array.isArray(obj.labels) && Array.isArray(obj.series) && obj.series.length > 0) {
    const first = asRecord(obj.series[0]);
    if (!first || !Array.isArray(first.values)) {
      return { error: `${kind} requires items or labels with series[0].values` };
    }
    if (first.values.length !== obj.labels.length) {
      return { error: "labels and series[0].values must have the same length" };
    }
    items = [];
    for (let i = 0; i < obj.labels.length; i += 1) {
      const value = first.values[i];
      if (!isFiniteNumber(value) || value < 0) {
        return { error: `series[0].values[${i}] must be a non-negative number` };
      }
      items.push({ label: String(obj.labels[i] ?? ""), value });
    }
  } else if (Array.isArray(obj.labels) && Array.isArray(obj.values)) {
    if (obj.values.length !== obj.labels.length) {
      return { error: "labels and values must have the same length" };
    }
    items = [];
    for (let i = 0; i < obj.labels.length; i += 1) {
      const value = obj.values[i];
      if (!isFiniteNumber(value) || value < 0) {
        return { error: `values[${i}] must be a non-negative number` };
      }
      items.push({ label: String(obj.labels[i] ?? ""), value });
    }
  } else {
    return { error: `${kind} requires non-empty items (or labels and values)` };
  }

  if (items.length === 0) {
    return { error: `${kind} requires at least one item` };
  }
  if (items.length > MAX_CHART_POINTS) {
    return { error: `too many items (max ${MAX_CHART_POINTS})` };
  }
  const total = items.reduce((sum, item) => sum + item.value, 0);
  if (!(total > 0)) {
    return { error: `${kind} values must sum to more than 0` };
  }
  return { items };
}

function parsePie(type: "pie" | "donut", obj: Record<string, unknown>): ChartParseResult {
  const res = parseItems(obj, type);
  if ("error" in res) {
    return { ok: false, error: res.error };
  }
  return {
    ok: true,
    spec: {
      type: obj.variant === "pie" ? "pie" : type,
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      items: res.items,
    },
  };
}

function parseFunnel(obj: Record<string, unknown>): ChartParseResult {
  const res = parseItems(obj, "funnel");
  if ("error" in res) {
    return { ok: false, error: res.error };
  }
  return {
    ok: true,
    spec: {
      type: "funnel",
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      items: res.items,
    },
  };
}

function parseGauge(obj: Record<string, unknown>): ChartParseResult {
  if (!isFiniteNumber(obj.value)) {
    return { ok: false, error: "gauge.value must be a finite number" };
  }
  const min = obj.min === undefined ? 0 : obj.min;
  const max = obj.max === undefined ? 100 : obj.max;
  if (!isFiniteNumber(min) || !isFiniteNumber(max) || max <= min) {
    return { ok: false, error: "gauge requires finite min < max" };
  }
  let target: number | undefined;
  if (obj.target !== undefined) {
    if (!isFiniteNumber(obj.target)) {
      return { ok: false, error: "gauge.target must be a finite number" };
    }
    target = obj.target;
  }
  return {
    ok: true,
    spec: {
      type: "gauge",
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      value: obj.value,
      min,
      max,
      ...(target !== undefined ? { target } : {}),
      ...(optionalString(obj.label) ? { label: optionalString(obj.label) } : {}),
    },
  };
}

function parseScatter(obj: Record<string, unknown>): ChartParseResult {
  const rawSeries = Array.isArray(obj.series)
    ? obj.series
    : Array.isArray(obj.points)
      ? [{ name: optionalString(obj.label) || "Points", points: obj.points }]
      : [];
  if (rawSeries.length === 0) {
    return { ok: false, error: "scatter requires non-empty series or points" };
  }
  if (rawSeries.length > MAX_CHART_SERIES) {
    return { ok: false, error: `too many series (max ${MAX_CHART_SERIES})` };
  }
  const series: ChartScatterSeries[] = [];
  let totalPoints = 0;
  for (let i = 0; i < rawSeries.length; i += 1) {
    const entry = asRecord(rawSeries[i]);
    if (!entry || !Array.isArray(entry.points) || entry.points.length === 0) {
      return { ok: false, error: `scatter series[${i}].points must be a non-empty array` };
    }
    const points: ChartScatterPoint[] = [];
    for (let j = 0; j < entry.points.length; j += 1) {
      const p = asRecord(entry.points[j]);
      if (!p || !isFiniteNumber(p.x) || !isFiniteNumber(p.y)) {
        return { ok: false, error: `scatter series[${i}].points[${j}] requires finite x and y` };
      }
      points.push({
        x: p.x,
        y: p.y,
        ...(isFiniteNumber(p.r) && p.r > 0 ? { r: p.r } : {}),
        ...(optionalString(p.label) ? { label: optionalString(p.label) } : {}),
      });
    }
    totalPoints += points.length;
    if (totalPoints > MAX_CHART_POINTS) {
      return { ok: false, error: `too many total points (max ${MAX_CHART_POINTS})` };
    }
    series.push({
      name: optionalString(entry.name) || `Series ${i + 1}`,
      points,
      ...(optionalString(entry.color) ? { color: optionalString(entry.color) } : {}),
    });
  }
  return {
    ok: true,
    spec: {
      type: "scatter",
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      xLabel: optionalString(obj.x_label) || optionalString(obj.xLabel),
      yLabel: optionalString(obj.y_label) || optionalString(obj.yLabel),
      series,
    },
  };
}

function parseRadar(obj: Record<string, unknown>): ChartParseResult {
  if (!Array.isArray(obj.labels) || obj.labels.length < 3) {
    return { ok: false, error: "radar requires at least 3 labels" };
  }
  const labels = obj.labels.map((l) => String(l ?? ""));
  const rawSeries = Array.isArray(obj.series) ? obj.series : [];
  if (rawSeries.length === 0) {
    return { ok: false, error: "radar requires non-empty series" };
  }
  if (rawSeries.length > MAX_CHART_SERIES) {
    return { ok: false, error: `too many series (max ${MAX_CHART_SERIES})` };
  }
  const series: ChartDataSeries[] = [];
  for (let i = 0; i < rawSeries.length; i += 1) {
    const entry = asRecord(rawSeries[i]);
    if (!entry || !Array.isArray(entry.values) || entry.values.length !== labels.length) {
      return { ok: false, error: `radar series[${i}].values must match labels length (${labels.length})` };
    }
    const values: number[] = [];
    for (let j = 0; j < entry.values.length; j += 1) {
      if (!isFiniteNumber(entry.values[j])) {
        return { ok: false, error: `radar series[${i}].values[${j}] must be a finite number` };
      }
      values.push(entry.values[j] as number);
    }
    series.push({
      name: optionalString(entry.name) || `Series ${i + 1}`,
      values,
      ...(optionalString(entry.color) ? { color: optionalString(entry.color) } : {}),
    });
  }
  return {
    ok: true,
    spec: {
      type: "radar",
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      labels,
      series,
      ...(isFiniteNumber(obj.max) && obj.max > 0 ? { max: obj.max } : {}),
    },
  };
}

function parseHeatmap(obj: Record<string, unknown>): ChartParseResult {
  if (!Array.isArray(obj.rows) || obj.rows.length === 0) {
    return { ok: false, error: "heatmap.rows must be a non-empty array" };
  }
  if (!Array.isArray(obj.cols) || obj.cols.length === 0) {
    return { ok: false, error: "heatmap.cols must be a non-empty array" };
  }
  const rows = obj.rows.map((r) => String(r ?? ""));
  const cols = obj.cols.map((c) => String(c ?? ""));
  if (rows.length * cols.length > MAX_CHART_POINTS) {
    return { ok: false, error: `heatmap exceeds max ${MAX_CHART_POINTS} cells` };
  }
  if (!Array.isArray(obj.values) || obj.values.length !== rows.length) {
    return { ok: false, error: `heatmap.values must have ${rows.length} rows` };
  }
  const values: number[][] = [];
  for (let r = 0; r < rows.length; r += 1) {
    const row = obj.values[r];
    if (!Array.isArray(row) || row.length !== cols.length) {
      return { ok: false, error: `heatmap.values[${r}] must have ${cols.length} columns` };
    }
    const nums: number[] = [];
    for (let c = 0; c < cols.length; c += 1) {
      if (!isFiniteNumber(row[c])) {
        return { ok: false, error: `heatmap.values[${r}][${c}] must be a finite number` };
      }
      nums.push(row[c] as number);
    }
    values.push(nums);
  }
  return {
    ok: true,
    spec: {
      type: "heatmap",
      title: optionalString(obj.title),
      unit: optionalString(obj.unit),
      rows,
      cols,
      values,
    },
  };
}

export function parseChartSpec(raw: string): ChartParseResult {
  const source = typeof raw === "string" ? raw.trim() : "";
  if (!source) {
    return { ok: false, error: "empty chart spec" };
  }
  if (parseByteLength(source) > MAX_CHART_BYTES) {
    return { ok: false, error: `chart spec exceeds ${MAX_CHART_BYTES} bytes` };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(source);
  } catch (err) {
    const message = err instanceof Error ? err.message : "invalid JSON";
    return { ok: false, error: `invalid JSON: ${message}` };
  }
  const obj = asRecord(parsed);
  if (!obj) {
    return { ok: false, error: "chart spec must be a JSON object" };
  }
  const rawType = typeof obj.type === "string" ? obj.type.trim().toLowerCase() : "";
  switch (rawType) {
    case "line":
    case "area":
    case "bar":
    case "hbar":
      return parseCartesian(rawType, obj);
    case "pie":
    case "donut":
      return parsePie(rawType, obj);
    case "gauge":
      return parseGauge(obj);
    case "scatter":
      return parseScatter(obj);
    case "radar":
      return parseRadar(obj);
    case "heatmap":
      return parseHeatmap(obj);
    case "funnel":
      return parseFunnel(obj);
    default:
      return {
        ok: false,
        error: rawType
          ? `unsupported chart type "${rawType}" (use ${CHART_TYPES.join(", ")})`
          : `chart type is required (${CHART_TYPES.join(", ")})`,
      };
  }
}
