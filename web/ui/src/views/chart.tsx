import { useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, PointerEvent, ReactElement } from "react";
import type {
  CartesianChartSpec,
  ChartSpec,
  FunnelChartSpec,
  GaugeChartSpec,
  HeatmapChartSpec,
  PieChartSpec,
  RadarChartSpec,
  ScatterChartSpec,
} from "../lib/chart-spec";
import { chartSeriesColor } from "../lib/chart-spec";
import { niceMax } from "./usage-chart";

/* General-purpose hand-drawn SVG chart component for fenced ```chart blocks.
   Matches the visual grammar of lana's Daily tokens usage chart: warm pastel
   editorial palette, translucent vertical gradients, solid hairline gridlines,
   monospace uppercase ticks, dashed crosshair hover guide, and crisp floating
   tooltip cards with bold tabular numbers. */

const PAD_L = 56;
const PAD_R = 14;
const PAD_T = 12;
const AXIS_H = 24;
const MIN_W = 240;

export function formatCompact(value: number, unit?: string): string {
  const abs = Math.abs(value);
  let text: string;
  if (abs === 0) {
    text = "0";
  } else if (abs >= 1_000_000_000) {
    const n = value / 1_000_000_000;
    text = n.toFixed(abs >= 10_000_000_000 ? 1 : 2) + "B";
  } else if (abs >= 1_000_000) {
    const n = value / 1_000_000;
    text = (abs >= 10_000_000 ? n.toFixed(1) : n.toFixed(2)).replace(/\.00$/, "") + "M";
  } else if (abs >= 1_000) {
    const n = value / 1_000;
    text = (abs >= 10_000 ? n.toFixed(1) : n.toFixed(2)).replace(/\.00$/, "") + "K";
  } else if (Number.isInteger(value)) {
    text = String(value);
  } else {
    text = value.toFixed(2).replace(/\.?0+$/, "");
  }
  return unit ? `${text} ${unit}` : text;
}

function formatAxisTick(value: number): string {
  if (value === 0) return "0";
  const abs = Math.abs(value);
  if (abs >= 1_000_000_000) {
    return (value / 1_000_000_000).toFixed(2).replace(/\.?0+$/, (m) => (value >= 1e9 && !m.includes(".") ? "" : m)) + "B";
  }
  if (abs >= 1_000_000) {
    return (value / 1_000_000).toFixed(1).replace(/\.0$/, "") + "M";
  }
  if (abs >= 1_000) {
    return (value / 1_000).toFixed(1).replace(/\.0$/, "") + "K";
  }
  return Number.isInteger(value) ? String(value) : value.toFixed(1).replace(/\.0$/, "");
}

function smoothPath(points: Array<[number, number]>, base: number): string {
  if (points.length === 0) {
    return "";
  }
  const at = (index: number): [number, number] =>
    points[Math.max(0, Math.min(points.length - 1, index))] ?? [0, base];
  const start = at(0);
  let d = "M" + start[0].toFixed(1) + " " + start[1].toFixed(1);
  for (let i = 0; i < points.length - 1; i += 1) {
    const p0 = at(i - 1);
    const p1 = at(i);
    const p2 = at(i + 1);
    const p3 = at(i + 2);
    const c1x = p1[0] + (p2[0] - p0[0]) / 6;
    const c1y = Math.min(base, p1[1] + (p2[1] - p0[1]) / 6);
    const c2x = p2[0] - (p3[0] - p1[0]) / 6;
    const c2y = Math.min(base, p2[1] - (p3[1] - p1[1]) / 6);
    d +=
      " C" +
      [c1x, c1y, c2x, c2y, p2[0], p2[1]]
        .map((value) => value.toFixed(1))
        .join(" ");
  }
  return d;
}

function useMeasuredWidth(defaultWidth = 520): {
  ref: React.RefObject<HTMLDivElement | null>;
  width: number;
} {
  const ref = useRef<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(defaultWidth);

  useLayoutEffect(() => {
    const box = ref.current;
    if (!box) {
      return undefined;
    }
    const measure = () => {
      const next = Math.round(box.clientWidth);
      if (next > 0) {
        setWidth(Math.max(MIN_W, next));
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") {
      return undefined;
    }
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, []);

  return { ref, width };
}

function LegendRow({
  items,
}: {
  items: Array<{ name: string; color: string }>;
}): ReactElement | null {
  if (items.length <= 1) {
    return null;
  }
  return (
    <div className="md-chart-legend" role="list">
      {items.map((item, idx) => (
        <span key={item.name + idx} className="md-chart-legend-item" role="listitem">
          <i style={{ background: item.color }} />
          {item.name}
        </span>
      ))}
    </div>
  );
}

function CartesianChart({
  spec,
  height,
}: {
  spec: CartesianChartSpec;
  height: number;
}): ReactElement {
  const gradPrefix = useId().replace(/[^A-Za-z0-9_-]/g, "");
  const { ref, width } = useMeasuredWidth(520);
  const [hover, setHover] = useState<number | null>(null);

  const count = spec.labels.length;
  const plotW = Math.max(80, width - PAD_L - PAD_R);
  const plotH = Math.max(90, height - PAD_T - AXIS_H);
  const base = PAD_T + plotH;
  const isStacked = spec.stacked === true && spec.series.length > 1;
  const isBar = spec.type === "bar";

  const { top, step, stackedRows } = useMemo(() => {
    const rows: number[][] = [];
    let maxVal = 0;
    if (isStacked) {
      for (let sIdx = 0; sIdx < spec.series.length; sIdx += 1) {
        const cur: number[] = [];
        const s = spec.series[sIdx]!;
        for (let i = 0; i < count; i += 1) {
          const prev = sIdx > 0 ? rows[sIdx - 1]![i] ?? 0 : 0;
          const total = prev + Math.max(0, s.values[i] ?? 0);
          cur.push(total);
          maxVal = Math.max(maxVal, total);
        }
        rows.push(cur);
      }
    } else {
      for (const s of spec.series) {
        for (const v of s.values) {
          maxVal = Math.max(maxVal, v);
        }
      }
    }
    const nice = niceMax(maxVal);
    return { top: nice.top, step: nice.step, stackedRows: rows };
  }, [spec.series, count, isStacked]);

  const ticks: number[] = [];
  for (let v = 0; v <= top + step / 2; v += step) {
    ticks.push(v);
  }

  const xOf = (index: number) => {
    if (isBar) {
      const slot = plotW / Math.max(1, count);
      return PAD_L + slot * index + slot / 2;
    }
    return PAD_L + (count <= 1 ? plotW / 2 : (plotW * index) / (count - 1));
  };
  const yOf = (value: number) => {
    const clamped = Math.max(0, Math.min(value, top));
    return PAD_T + plotH - (plotH * clamped) / top;
  };

  const labelEvery = Math.max(
    1,
    Math.ceil(count / Math.max(2, Math.floor(plotW / 86)))
  );
  const labelIndexes: number[] = [];
  for (let i = 0; i < count; i += labelEvery) {
    labelIndexes.push(i);
  }
  const lastIdx = labelIndexes[labelIndexes.length - 1] ?? 0;
  if (count > 1 && lastIdx !== count - 1) {
    if (labelIndexes.length > 1 && xOf(count - 1) - xOf(lastIdx) < 56) {
      labelIndexes.pop();
    }
    labelIndexes.push(count - 1);
  }

  const pick = (clientX: number) => {
    const box = ref.current;
    if (!box || count === 0) {
      return;
    }
    const rect = box.getBoundingClientRect();
    const relX = clientX - rect.left - PAD_L;
    if (isBar) {
      const idx = Math.floor((relX / plotW) * count);
      setHover(Math.max(0, Math.min(count - 1, idx)));
      return;
    }
    const idx = count <= 1 ? 0 : Math.round((relX / plotW) * (count - 1));
    setHover(Math.max(0, Math.min(count - 1, idx)));
  };

  const onKey = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
      event.preventDefault();
      const delta = event.key === "ArrowLeft" ? -1 : 1;
      setHover((current) =>
        Math.max(0, Math.min(count - 1, (current ?? count - 1) + delta))
      );
    } else if (event.key === "Escape") {
      setHover(null);
    }
  };

  const hoverLeft = hover === null ? 0 : xOf(hover);
  const tipOnLeft = hover !== null && hoverLeft > width / 2;
  const seriesCount = Math.max(1, spec.series.length);
  const barSlot = plotW / Math.max(1, count);
  const groupW = isStacked
    ? Math.min(barSlot * 0.62, 54)
    : Math.min(barSlot * 0.76, 42 * seriesCount);
  const barW = isStacked
    ? groupW
    : Math.max(3, (groupW - (seriesCount - 1) * 2.5) / seriesCount);

  return (
    <div className="md-chart-inner" data-chart-type={spec.type}>
      <LegendRow
        items={spec.series.map((s, idx) => ({
          name: s.name,
          color: chartSeriesColor(idx, s.color),
        }))}
      />
      <div
        ref={ref}
        className="md-chart-plot"
        style={{ height }}
        tabIndex={0}
        role="img"
        aria-label={spec.title || `${spec.type} chart`}
        onPointerMove={(e: PointerEvent<HTMLDivElement>) => pick(e.clientX)}
        onPointerLeave={() => setHover(null)}
        onBlur={() => setHover(null)}
        onKeyDown={onKey}
      >
        <svg viewBox={`0 0 ${width} ${height}`} aria-hidden="true">
          {spec.type === "area" ? (
            <defs>
              {spec.series.map((s, idx) => {
                const color = chartSeriesColor(idx, s.color);
                return (
                  <linearGradient
                    key={idx}
                    id={`${gradPrefix}-fill-${idx}`}
                    x1="0"
                    y1="0"
                    x2="0"
                    y2="1"
                  >
                    <stop offset="0" stopColor={color} stopOpacity={isStacked ? "0.42" : "0.26"} />
                    <stop offset="1" stopColor={color} stopOpacity="0.01" />
                  </linearGradient>
                );
              })}
            </defs>
          ) : null}

          {ticks.map((value, idx) => (
            <g key={value}>
              <line
                className={idx === 0 ? "md-chart-base" : "md-chart-grid"}
                x1={PAD_L}
                x2={width - PAD_R}
                y1={Math.round(yOf(value)) + 0.5}
                y2={Math.round(yOf(value)) + 0.5}
              />
              <text
                className="md-chart-tick"
                x={PAD_L - 8}
                y={yOf(value) + 3.5}
                textAnchor="end"
              >
                {formatAxisTick(value)}
              </text>
            </g>
          ))}

          {isBar
            ? spec.labels.map((_, rowIdx) =>
                spec.series.map((s, sIdx) => {
                  const color = chartSeriesColor(sIdx, s.color);
                  if (isStacked) {
                    const cumTop = stackedRows[sIdx]![rowIdx] ?? 0;
                    const cumBot = sIdx > 0 ? stackedRows[sIdx - 1]![rowIdx] ?? 0 : 0;
                    const yTop = yOf(cumTop);
                    const yBot = yOf(cumBot);
                    return (
                      <rect
                        key={`${rowIdx}-${sIdx}`}
                        x={xOf(rowIdx) - groupW / 2}
                        y={yTop}
                        width={barW}
                        height={Math.max(0, yBot - yTop)}
                        rx={sIdx === spec.series.length - 1 ? 3 : 0}
                        fill={color}
                        opacity={hover === null || hover === rowIdx ? 0.94 : 0.45}
                      />
                    );
                  }
                  const val = s.values[rowIdx] ?? 0;
                  const topY = yOf(val);
                  const barH = Math.max(0, base - topY);
                  const x = xOf(rowIdx) - groupW / 2 + sIdx * (barW + 2.5);
                  return (
                    <rect
                      key={`${rowIdx}-${sIdx}`}
                      x={x}
                      y={topY}
                      width={barW}
                      height={barH}
                      rx={3}
                      fill={color}
                      opacity={hover === null || hover === rowIdx ? 0.94 : 0.45}
                    />
                  );
                })
              )
            : (isStacked ? [...spec.series].map((s, i) => ({ s, i })).reverse() : spec.series.map((s, i) => ({ s, i }))).map(
                ({ s, i: sIdx }) => {
                  const color = chartSeriesColor(sIdx, s.color);
                  const pts = (isStacked ? stackedRows[sIdx]! : s.values).map(
                    (v, idx) => [xOf(idx), yOf(v)] as [number, number]
                  );
                  const curve = smoothPath(pts, base);
                  if (!curve) {
                    return null;
                  }
                  let area = "";
                  if (spec.type === "area") {
                    if (isStacked && sIdx > 0) {
                      const prevPts = stackedRows[sIdx - 1]!
                        .map((v, idx) => [xOf(idx), yOf(v)] as [number, number])
                        .reverse();
                      area = `${curve} L${prevPts.map((p) => `${p[0].toFixed(1)} ${p[1].toFixed(1)}`).join(" L")} Z`;
                    } else {
                      area = `${curve} L${xOf(count - 1).toFixed(1)} ${base} L${xOf(0).toFixed(1)} ${base} Z`;
                    }
                  }
                  return (
                    <g key={sIdx}>
                      {area ? (
                        <path d={area} fill={`url(#${gradPrefix}-fill-${sIdx})`} />
                      ) : null}
                      <path
                        d={curve}
                        fill="none"
                        stroke={color}
                        strokeWidth={1.85}
                        strokeLinejoin="round"
                        strokeLinecap="round"
                      />
                      {(spec.showPoints || count === 1)
                        ? pts.map((p, idx) => (
                            <circle key={idx} cx={p[0]} cy={p[1]} r={3} fill={color} stroke="var(--bg-primary, #fff)" strokeWidth={1.2} />
                          ))
                        : null}
                    </g>
                  );
                }
              )}

          {hover !== null && !isBar ? (
            <>
              <line
                className="md-chart-guide"
                x1={hoverLeft}
                x2={hoverLeft}
                y1={PAD_T}
                y2={base}
              />
              {spec.series.map((s, sIdx) => {
                const yVal = isStacked ? stackedRows[sIdx]![hover] ?? 0 : s.values[hover] ?? 0;
                return (
                  <circle
                    key={sIdx}
                    cx={hoverLeft}
                    cy={yOf(yVal)}
                    r={3.5}
                    fill={chartSeriesColor(sIdx, s.color)}
                    stroke="var(--bg-primary, #fff)"
                    strokeWidth={1.5}
                  />
                );
              })}
            </>
          ) : null}

          {labelIndexes.map((idx) => (
            <text
              key={idx}
              className="md-chart-tick"
              x={xOf(idx)}
              y={height - 6}
              textAnchor={
                !isBar && idx === 0 && count > 1
                  ? "start"
                  : !isBar && idx === count - 1 && count > 1
                    ? "end"
                    : "middle"
              }
            >
              {(spec.labels[idx] || "").toUpperCase().slice(0, 14)}
            </text>
          ))}
        </svg>

        {hover !== null ? (
          <div
            className="md-chart-tip"
            style={
              tipOnLeft
                ? { right: Math.max(8, width - hoverLeft + 12) }
                : { left: Math.max(8, hoverLeft + 12) }
            }
          >
            <div className="md-chart-tip-h">{(spec.labels[hover] || "").toUpperCase()}</div>
            {spec.series.map((s, sIdx) => (
              <div key={sIdx} className="md-chart-tip-row">
                <i style={{ background: chartSeriesColor(sIdx, s.color) }} />
                <span>{s.name}</span>
                <b className="num">{formatCompact(s.values[hover] ?? 0, spec.unit)}</b>
              </div>
            ))}
          </div>
        ) : null}
      </div>
    </div>
  );
}

function HorizontalBarChart({ spec }: { spec: CartesianChartSpec }): ReactElement {
  const [hover, setHover] = useState<number | null>(null);
  const s = spec.series[0]!;
  const maxVal = Math.max(1e-9, ...s.values.map((v) => Math.max(0, v)));
  return (
    <div className="md-chart-inner md-chart-hbar" data-chart-type="hbar">
      {spec.labels.map((label, idx) => {
        const val = Math.max(0, s.values[idx] ?? 0);
        const pct = Math.max(0, Math.min(100, (val / maxVal) * 100));
        const color = chartSeriesColor(idx, s.color);
        return (
          <div
            key={`${label}-${idx}`}
            className={"md-chart-hbar-row" + (hover === idx ? " is-active" : "")}
            onPointerEnter={() => setHover(idx)}
            onPointerLeave={() => setHover(null)}
          >
            <span className="md-chart-hbar-label">{label}</span>
            <span className="md-chart-hbar-track">
              <span
                className="md-chart-hbar-fill"
                style={{ width: `${pct}%`, background: color }}
              />
            </span>
            <b className="md-chart-hbar-val num">{formatCompact(val, spec.unit)}</b>
          </div>
        );
      })}
    </div>
  );
}

function PieChart({ spec }: { spec: PieChartSpec }): ReactElement {
  const [hover, setHover] = useState<number | null>(null);
  const total = spec.items.reduce((sum, item) => sum + item.value, 0) || 1;
  const isSolid = spec.type === "pie";
  const radius = isSolid ? 40 : 62;
  const strokeW = isSolid ? 80 : 24;
  const cx = 86;
  const cy = 86;
  const circumference = 2 * Math.PI * radius;

  const slices = spec.items.reduce<
    Array<{
      label: string;
      value: number;
      color: string;
      pct: number;
      dash: number;
      offset: number;
    }>
  >((acc, item, idx) => {
    const prevUsed = acc.reduce((sum, s) => sum + s.dash, 0);
    const pct = item.value / total;
    const dash = pct * circumference;
    acc.push({
      label: item.label,
      value: item.value,
      color: chartSeriesColor(idx, item.color),
      pct,
      dash,
      offset: -prevUsed,
    });
    return acc;
  }, []);

  const active = hover !== null ? slices[hover] : null;

  return (
    <div className="md-chart-inner md-chart-pie" data-chart-type={spec.type}>
      <div className="md-chart-pie-wrap">
        <svg
          className="md-chart-pie-svg"
          viewBox="0 0 172 172"
          width={172}
          height={172}
          role="img"
          aria-label={spec.title || `${spec.type} chart`}
        >
          <g transform={`rotate(-90 ${cx} ${cy})`}>
            {slices.map((slice, idx) => (
              <circle
                key={slice.label + idx}
                cx={cx}
                cy={cy}
                r={radius}
                fill="none"
                stroke={slice.color}
                strokeWidth={hover === idx && !isSolid ? strokeW + 3 : strokeW}
                strokeDasharray={`${Math.max(0, slice.dash)} ${circumference}`}
                strokeDashoffset={slice.offset}
                opacity={hover === null || hover === idx ? 1 : 0.42}
                onPointerEnter={() => setHover(idx)}
                onPointerLeave={() => setHover(null)}
              />
            ))}
          </g>
          {!isSolid ? (
            <>
              <text x={cx} y={cy - 2} textAnchor="middle" className="md-chart-pie-val">
                {active ? `${Math.round(active.pct * 100)}%` : formatCompact(total, spec.unit)}
              </text>
              <text x={cx} y={cy + 14} textAnchor="middle" className="md-chart-pie-sub">
                {active ? active.label.slice(0, 14) : "TOTAL"}
              </text>
            </>
          ) : null}
        </svg>
        <ul className="md-chart-pie-legend">
          {slices.map((slice, idx) => (
            <li
              key={slice.label + idx}
              className={hover === idx ? "is-active" : ""}
              onPointerEnter={() => setHover(idx)}
              onPointerLeave={() => setHover(null)}
            >
              <i style={{ background: slice.color }} />
              <span className="md-chart-pie-name">{slice.label}</span>
              <b className="num">
                {formatCompact(slice.value, spec.unit)}{" "}
                <small>({Math.round(slice.pct * 100)}%)</small>
              </b>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function GaugeChart({ spec }: { spec: GaugeChartSpec }): ReactElement {
  const span = Math.max(1e-9, spec.max - spec.min);
  const ratio = Math.max(0, Math.min(1, (spec.value - spec.min) / span));
  const cx = 116;
  const cy = 108;
  const r = 78;
  const arcLen = Math.PI * r;
  const filled = arcLen * ratio;
  const d = `M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${cx + r} ${cy}`;
  const accent = ratio >= 0.8 ? "#45a07a" : ratio >= 0.5 ? "#e0b35e" : "#d97c54";

  let targetPos: { x1: number; y1: number; x2: number; y2: number } | null = null;
  if (spec.target !== undefined) {
    const tRatio = Math.max(0, Math.min(1, (spec.target - spec.min) / span));
    const angle = Math.PI * (1 - tRatio);
    targetPos = {
      x1: cx + Math.cos(angle) * (r - 12),
      y1: cy - Math.sin(angle) * (r - 12),
      x2: cx + Math.cos(angle) * (r + 12),
      y2: cy - Math.sin(angle) * (r + 12),
    };
  }

  return (
    <div className="md-chart-inner md-chart-gauge" data-chart-type="gauge">
      <svg viewBox="0 0 232 138" width={232} height={138} role="img" aria-label={spec.title || "gauge chart"}>
        <path d={d} fill="none" stroke="var(--surface-3)" strokeWidth={14} strokeLinecap="round" />
        <path
          d={d}
          fill="none"
          stroke={accent}
          strokeWidth={14}
          strokeLinecap="round"
          strokeDasharray={`${filled} ${arcLen}`}
        />
        {targetPos ? (
          <line
            x1={targetPos.x1}
            y1={targetPos.y1}
            x2={targetPos.x2}
            y2={targetPos.y2}
            stroke="var(--text-primary)"
            strokeWidth={2}
            strokeLinecap="round"
          />
        ) : null}
        <text x={cx} y={cy - 14} textAnchor="middle" className="md-chart-gauge-val">
          {formatCompact(spec.value, spec.unit)}
        </text>
        {spec.label ? (
          <text x={cx} y={cy + 4} textAnchor="middle" className="md-chart-gauge-label">
            {spec.label}
          </text>
        ) : null}
        <text x={cx - r} y={cy + 20} textAnchor="middle" className="md-chart-tick">
          {formatAxisTick(spec.min)}
        </text>
        <text x={cx + r} y={cy + 20} textAnchor="middle" className="md-chart-tick">
          {formatAxisTick(spec.max)}
        </text>
      </svg>
    </div>
  );
}

function ScatterChart({ spec, height }: { spec: ScatterChartSpec; height: number }): ReactElement {
  const { ref, width } = useMeasuredWidth(520);
  const [hover, setHover] = useState<{ s: number; p: number } | null>(null);
  const plotW = Math.max(80, width - PAD_L - PAD_R);
  const plotH = Math.max(90, height - PAD_T - AXIS_H);

  const bounds = useMemo(() => {
    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    for (const s of spec.series) {
      for (const pt of s.points) {
        minX = Math.min(minX, pt.x);
        maxX = Math.max(maxX, pt.x);
        minY = Math.min(minY, pt.y);
        maxY = Math.max(maxY, pt.y);
      }
    }
    if (minX === maxX) { minX -= 1; maxX += 1; }
    if (minY === maxY) { minY -= 1; maxY += 1; }
    const padX = (maxX - minX) * 0.08;
    const padY = (maxY - minY) * 0.08;
    return { minX: minX - padX, maxX: maxX + padX, minY: Math.max(0, minY - padY), maxY: maxY + padY };
  }, [spec.series]);

  const xOf = (x: number) => PAD_L + ((x - bounds.minX) / (bounds.maxX - bounds.minX)) * plotW;
  const yOf = (y: number) => PAD_T + plotH - ((y - bounds.minY) / (bounds.maxY - bounds.minY)) * plotH;
  const yTicks = [0, 0.25, 0.5, 0.75, 1].map((t) => bounds.minY + t * (bounds.maxY - bounds.minY));
  const xTicks = [0, 0.25, 0.5, 0.75, 1].map((t) => bounds.minX + t * (bounds.maxX - bounds.minX));
  const active = hover ? spec.series[hover.s]?.points[hover.p] : null;

  return (
    <div className="md-chart-inner" data-chart-type="scatter">
      <LegendRow items={spec.series.map((s, idx) => ({ name: s.name, color: chartSeriesColor(idx, s.color) }))} />
      <div ref={ref} className="md-chart-plot" style={{ height }}>
        <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={spec.title || "scatter chart"}>
          {yTicks.map((val, i) => (
            <g key={`y-${i}`}>
              <line className={i === 0 ? "md-chart-base" : "md-chart-grid"} x1={PAD_L} x2={width - PAD_R} y1={yOf(val)} y2={yOf(val)} />
              <text className="md-chart-tick" x={PAD_L - 8} y={yOf(val) + 3.5} textAnchor="end">{formatAxisTick(val)}</text>
            </g>
          ))}
          {xTicks.map((val, i) => (
            <text key={`x-${i}`} className="md-chart-tick" x={xOf(val)} y={height - 6} textAnchor="middle">{formatAxisTick(val)}</text>
          ))}
          {spec.series.map((s, sIdx) => {
            const color = chartSeriesColor(sIdx, s.color);
            return s.points.map((pt, pIdx) => {
              const r = pt.r ? Math.max(4, Math.min(18, pt.r)) : 5;
              const isAct = hover?.s === sIdx && hover?.p === pIdx;
              return (
                <circle
                  key={`${sIdx}-${pIdx}`}
                  cx={xOf(pt.x)}
                  cy={yOf(pt.y)}
                  r={isAct ? r + 2 : r}
                  fill={color}
                  fillOpacity={0.72}
                  stroke={color}
                  strokeWidth={isAct ? 2 : 1.2}
                  onPointerEnter={() => setHover({ s: sIdx, p: pIdx })}
                  onPointerLeave={() => setHover(null)}
                />
              );
            });
          })}
        </svg>
        {active && hover ? (
          <div
            className="md-chart-tip"
            style={{
              left: Math.min(width - 140, Math.max(8, xOf(active.x) + 10)),
              top: Math.max(6, yOf(active.y) - 42),
            }}
          >
            <div className="md-chart-tip-h">{active.label || spec.series[hover.s]?.name}</div>
            <div className="md-chart-tip-row">
              <span>{spec.xLabel || "x"}</span>
              <b className="num">{formatCompact(active.x)}</b>
            </div>
            <div className="md-chart-tip-row">
              <span>{spec.yLabel || "y"}</span>
              <b className="num">{formatCompact(active.y, spec.unit)}</b>
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}

function RadarChart({ spec }: { spec: RadarChartSpec }): ReactElement {
  const n = spec.labels.length;
  const cx = 140;
  const cy = 128;
  const radius = 84;
  const maxVal = spec.max ?? Math.max(1e-9, ...spec.series.flatMap((s) => s.values));

  const pointAt = (axisIdx: number, ratio: number): [number, number] => {
    const angle = (Math.PI * 2 * axisIdx) / n - Math.PI / 2;
    return [cx + Math.cos(angle) * radius * ratio, cy + Math.sin(angle) * radius * ratio];
  };

  const rings = [0.25, 0.5, 0.75, 1];

  return (
    <div className="md-chart-inner md-chart-radar" data-chart-type="radar">
      <LegendRow items={spec.series.map((s, idx) => ({ name: s.name, color: chartSeriesColor(idx, s.color) }))} />
      <svg viewBox="0 0 280 256" width={280} height={256} role="img" aria-label={spec.title || "radar chart"}>
        {rings.map((ring) => {
          const d = spec.labels.map((_, i) => pointAt(i, ring).join(",")).join(" ");
          return <polygon key={ring} points={d} fill="none" stroke="var(--divider)" strokeWidth={1} />;
        })}
        {spec.labels.map((label, i) => {
          const [ax, ay] = pointAt(i, 1);
          const [lx, ly] = pointAt(i, 1.2);
          return (
            <g key={label + i}>
              <line x1={cx} y1={cy} x2={ax} y2={ay} stroke="var(--divider)" strokeWidth={1} />
              <text x={lx} y={ly + 3} textAnchor="middle" className="md-chart-tick">
                {label.slice(0, 12)}
              </text>
            </g>
          );
        })}
        {spec.series.map((s, sIdx) => {
          const color = chartSeriesColor(sIdx, s.color);
          const pts = s.values.map((v, i) => pointAt(i, Math.max(0, Math.min(1, v / maxVal))));
          return (
            <g key={s.name + sIdx}>
              <polygon
                points={pts.map((p) => `${p[0].toFixed(1)},${p[1].toFixed(1)}`).join(" ")}
                fill={color}
                fillOpacity={0.18}
                stroke={color}
                strokeWidth={1.85}
                strokeLinejoin="round"
              />
              {pts.map((p, i) => (
                <circle key={i} cx={p[0]} cy={p[1]} r={3} fill={color} />
              ))}
            </g>
          );
        })}
      </svg>
    </div>
  );
}

function HeatmapChart({ spec }: { spec: HeatmapChartSpec }): ReactElement {
  const [hover, setHover] = useState<{ r: number; c: number } | null>(null);
  const flat = spec.values.flat();
  const minVal = Math.min(...flat);
  const maxVal = Math.max(...flat);
  const span = Math.max(1e-9, maxVal - minVal);

  const cellColor = (v: number): string => {
    const t = Math.max(0, Math.min(1, (v - minVal) / span));
    return `color-mix(in srgb, #d97c54 ${Math.round(12 + t * 82)}%, var(--surface-3))`;
  };

  return (
    <div className="md-chart-inner md-chart-heatmap" data-chart-type="heatmap">
      <div className="md-chart-hm-grid" style={{ gridTemplateColumns: `auto repeat(${spec.cols.length}, minmax(32px, 1fr))` }}>
        <span />
        {spec.cols.map((col) => (
          <span key={col} className="md-chart-hm-col">{col}</span>
        ))}
        {spec.rows.map((row, rIdx) => (
          <div className="md-chart-hm-row-wrap" key={row + rIdx}>
            <span className="md-chart-hm-row">{row}</span>
            {spec.values[rIdx]!.map((val, cIdx) => (
              <div
                key={`${rIdx}-${cIdx}`}
                className={"md-chart-hm-cell" + (hover?.r === rIdx && hover?.c === cIdx ? " is-active" : "")}
                style={{ background: cellColor(val) }}
                title={`${row} · ${spec.cols[cIdx]}: ${formatCompact(val, spec.unit)}`}
                onPointerEnter={() => setHover({ r: rIdx, c: cIdx })}
                onPointerLeave={() => setHover(null)}
              >
                <span className="num">{formatAxisTick(val)}</span>
              </div>
            ))}
          </div>
        ))}
      </div>
      {hover ? (
        <div className="md-chart-hm-readout">
          {spec.rows[hover.r]} · {spec.cols[hover.c]}:{" "}
          <b className="num">{formatCompact(spec.values[hover.r]![hover.c]!, spec.unit)}</b>
        </div>
      ) : null}
    </div>
  );
}

function FunnelChart({ spec }: { spec: FunnelChartSpec }): ReactElement {
  const first = Math.max(1e-9, spec.items[0]?.value ?? 1);
  return (
    <div className="md-chart-inner md-chart-funnel" data-chart-type="funnel">
      {spec.items.map((item, idx) => {
        const pct = Math.max(8, Math.min(100, (item.value / first) * 100));
        const conv = Math.round((item.value / first) * 100);
        const color = chartSeriesColor(idx, item.color);
        return (
          <div className="md-chart-funnel-row" key={item.label + idx}>
            <div className="md-chart-funnel-bar-wrap">
              <div
                className="md-chart-funnel-bar"
                style={{ width: `${pct}%`, background: color }}
              >
                <span>{item.label}</span>
              </div>
            </div>
            <div className="md-chart-funnel-meta num">
              <b>{formatCompact(item.value, spec.unit)}</b>
              <small>{conv}%</small>
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function Chart({
  spec,
  height = 240,
}: {
  spec: ChartSpec;
  height?: number;
}): ReactElement {
  switch (spec.type) {
    case "pie":
    case "donut":
      return <PieChart spec={spec} />;
    case "gauge":
      return <GaugeChart spec={spec} />;
    case "hbar":
      return <HorizontalBarChart spec={spec} />;
    case "scatter":
      return <ScatterChart spec={spec} height={height} />;
    case "radar":
      return <RadarChart spec={spec} />;
    case "heatmap":
      return <HeatmapChart spec={spec} />;
    case "funnel":
      return <FunnelChart spec={spec} />;
    default:
      return <CartesianChart spec={spec} height={height} />;
  }
}
