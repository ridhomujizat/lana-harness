import { useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";

/* The daily (or hourly) chart of the usage dashboard (spec 86, REQ-USG-010):
   one smooth area per source on a shared time axis, drawn over each other
   like the design, not stacked. Hover or the arrow keys show a guide and a
   small tooltip with every source of that bucket.

   The viewBox follows the measured width, so one SVG unit is one CSS pixel
   and the 10.5px axis text keeps its size on a phone. */

export interface ChartSeries {
  id: string;
  label: string;
  color: string;
  values: number[];
}

interface UsageChartProps {
  title: string;
  starts: number[];
  bucketMs: number;
  series: ChartSeries[];
  format: (value: number) => string;
  axisFormat: (value: number) => string;
  /* The least plot height; the plot grows with its box (the hero row is as
     tall as the source list beside it). */
  height?: number;
}

const PAD_L = 52;
const PAD_R = 8;
const PAD_T = 8;
const AXIS_H = 22;
const MIN_W = 240;

const MONTHS = ["JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"];

function pad2(value: number): string {
  return value < 10 ? "0" + value : String(value);
}

/* "NOV 25" for days, "14:00" for hours. */
export function bucketTick(start: number, bucketMs: number): string {
  const date = new Date(start);
  if (bucketMs < 86400000) {
    return pad2(date.getHours()) + ":00";
  }
  return MONTHS[date.getMonth()] + " " + date.getDate();
}

/* A round step for about four ticks: 1, 2, 2.5 or 5 times a power of ten. */
export function niceMax(max: number): { top: number; step: number } {
  if (!(max > 0)) {
    return { top: 1, step: 0.25 };
  }
  const raw = max / 4;
  const power = Math.pow(10, Math.floor(Math.log10(raw)));
  const steps = [1, 2, 2.5, 5, 10];
  let step = power * 10;
  for (const factor of steps) {
    if (raw <= factor * power) {
      step = factor * power;
      break;
    }
  }
  return { top: step * 4, step };
}

/* Catmull-Rom through the points, as cubic Bezier segments. Control points
   are kept between the baseline and the top so a curve never dips below 0. */
function smoothPath(points: Array<[number, number]>, base: number): string {
  if (points.length === 0) {
    return "";
  }
  const at = (index: number): [number, number] => points[Math.max(0, Math.min(points.length - 1, index))] ?? [0, base];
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
      [c1x, c1y, c2x, c2y, p2[0], p2[1]].map((value) => value.toFixed(1)).join(" ");
  }
  return d;
}

export function UsageChart({ title, starts, bucketMs, series, format, axisFormat, height: minHeight = 220 }: UsageChartProps) {
  const boxRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(MIN_W);
  const [boxHeight, setBoxHeight] = useState(minHeight);
  const height = Math.max(minHeight, boxHeight);
  const [hover, setHover] = useState<number | null>(null);

  useLayoutEffect(() => {
    const box = boxRef.current;
    if (!box) {
      return undefined;
    }
    /* The svg is absolutely placed, so its size never feeds back into the
       box it is measured from. */
    const measure = () => {
      setWidth(Math.max(MIN_W, Math.round(box.clientWidth)));
      setBoxHeight(Math.round(box.clientHeight));
    };
    measure();
    if (typeof ResizeObserver === "undefined") {
      return undefined;
    }
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, []);

  const count = starts.length;
  const plotW = width - PAD_L - PAD_R;
  const plotH = height - PAD_T - AXIS_H;
  const base = PAD_T + plotH;
  const max = useMemo(() => {
    let value = 0;
    for (const line of series) {
      for (const point of line.values) {
        value = Math.max(value, point);
      }
    }
    return value;
  }, [series]);
  const { top, step } = niceMax(max);
  const xOf = (index: number) => PAD_L + (count <= 1 ? plotW / 2 : (plotW * index) / (count - 1));
  const yOf = (value: number = 0) => PAD_T + plotH - (plotH * Math.min(value, top)) / top;

  const ticks: number[] = [];
  for (let value = 0; value <= top + step / 2; value += step) {
    ticks.push(value);
  }
  /* About one time label per 90px, always the first and the last. */
  const labelEvery = Math.max(1, Math.ceil(count / Math.max(2, Math.floor(plotW / 90))));
  const timeLabels: number[] = [];
  for (let index = 0; index < count; index += labelEvery) {
    timeLabels.push(index);
  }
  const lastLabel = timeLabels[timeLabels.length - 1] ?? 0;
  if (count > 1 && lastLabel !== count - 1) {
    if (timeLabels.length > 1 && xOf(count - 1) - xOf(lastLabel) < 60) {
      timeLabels.pop();
    }
    timeLabels.push(count - 1);
  }

  const pick = (clientX: number) => {
    const box = boxRef.current;
    if (!box || count === 0) {
      return;
    }
    const rect = box.getBoundingClientRect();
    const x = clientX - rect.left - PAD_L;
    const index = count <= 1 ? 0 : Math.round((x / plotW) * (count - 1));
    setHover(Math.max(0, Math.min(count - 1, index)));
  };

  const onKey = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
      event.preventDefault();
      const delta = event.key === "ArrowLeft" ? -1 : 1;
      setHover((current) => Math.max(0, Math.min(count - 1, (current ?? count - 1) + delta)));
    } else if (event.key === "Escape") {
      setHover(null);
    }
  };

  const hoverLeft = hover === null ? 0 : xOf(hover);
  const tipOnLeft = hover !== null && hoverLeft > width / 2;

  return (
    <div className="usage-chart">
      <div className="usage-chart-h">{title}</div>
      <div
        ref={boxRef}
        className="usage-chart-plot"
        style={{ minHeight }}
        tabIndex={0}
        role="img"
        aria-label={title}
        onPointerMove={(event: PointerEvent<HTMLDivElement>) => pick(event.clientX)}
        onPointerLeave={() => setHover(null)}
        onBlur={() => setHover(null)}
        onKeyDown={onKey}
      >
        <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
          <defs>
            {series.map((line) => (
              <linearGradient key={line.id} id={"usage-fill-" + line.id} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" stopColor={line.color} stopOpacity="0.32" />
                <stop offset="1" stopColor={line.color} stopOpacity="0" />
              </linearGradient>
            ))}
          </defs>
          {ticks.map((value, index) => (
            <g key={value}>
              <line
                className={index === 0 ? "usage-chart-base" : "usage-chart-grid"}
                x1={PAD_L}
                x2={width - PAD_R}
                y1={Math.round(yOf(value)) + 0.5}
                y2={Math.round(yOf(value)) + 0.5}
              />
              <text className="usage-chart-tick" x={PAD_L - 8} y={yOf(value) + 3.5} textAnchor="end">
                {axisFormat(value)}
              </text>
            </g>
          ))}
          {series.map((line) => {
            const points = line.values.map((value, index) => [xOf(index), yOf(value)] as [number, number]);
            const curve = smoothPath(points, base);
            if (!curve) {
              return null;
            }
            const area = curve + ` L${xOf(count - 1).toFixed(1)} ${base} L${xOf(0).toFixed(1)} ${base} Z`;
            return (
              <g key={line.id}>
                <path d={area} fill={`url(#usage-fill-${line.id})`} />
                <path d={curve} fill="none" stroke={line.color} strokeWidth={1.75} strokeLinejoin="round" />
              </g>
            );
          })}
          {hover !== null ? (
            <line className="usage-chart-guide" x1={hoverLeft} x2={hoverLeft} y1={PAD_T} y2={base} />
          ) : null}
          {hover !== null
            ? series.map((line) => (
                <circle
                  key={line.id}
                  cx={hoverLeft}
                  cy={yOf(line.values[hover] || 0)}
                  r={3}
                  fill={line.color}
                />
              ))
            : null}
          {timeLabels.map((index) => (
            <text
              key={index}
              className="usage-chart-tick"
              x={xOf(index)}
              y={height - 6}
              textAnchor={index === 0 && count > 1 ? "start" : index === count - 1 && count > 1 ? "end" : "middle"}
            >
              {bucketTick(starts[index] ?? 0, bucketMs)}
            </text>
          ))}
        </svg>
        {hover !== null ? (
          <div
            className="usage-chart-tip"
            style={tipOnLeft ? { right: width - hoverLeft + 10 } : { left: hoverLeft + 10 }}
          >
            <div className="usage-chart-tip-h">{bucketTick(starts[hover] ?? 0, bucketMs)}</div>
            {series.map((line) => (
              <div key={line.id} className="usage-chart-tip-row">
                <i style={{ background: line.color }} />
                <span>{line.label}</span>
                <b className="num">{format(line.values[hover] || 0)}</b>
              </div>
            ))}
          </div>
        ) : null}
      </div>
    </div>
  );
}
