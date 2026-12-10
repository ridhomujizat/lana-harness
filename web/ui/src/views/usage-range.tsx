import { useMemo, useRef, useState } from "react";
import type { UsagePreset } from "../api/usage";
import { MenuItem, Popover } from "../ui/gr8r";
import { Ic } from "../ui/icons";

/* The Home range picker (spec 86, REQ-USG-010 r3, REQ-USG-017): one button
   that opens a panel with the four presets and a month calendar. Two clicks
   on the calendar choose a custom first and last day (both included); the
   order of the clicks does not matter. Days after today cannot be picked. */

export interface DayRange {
  from: string; // YYYY-MM-DD
  to: string; // YYYY-MM-DD
}

export const PRESETS: Array<{ value: UsagePreset; label: string; short: string }> = [
  { value: "24h", label: "Past 24 hours", short: "Past 24h" },
  { value: "7d", label: "Last 7 days", short: "7 days" },
  { value: "30d", label: "Last 30 days", short: "30 days" },
  { value: "90d", label: "Last 90 days", short: "90 days" },
];

const WEEKDAYS = ["Mo", "Tu", "We", "Th", "Fr", "Sa", "Su"];
const MAX_DAYS = 400;

/* ------------------------------------------------------------------ */
/* Dates                                                              */
/* ------------------------------------------------------------------ */

export function dayKey(date: Date): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function parseDay(key: string): Date | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(key);
  if (!match) {
    return null;
  }
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]));
  return dayKey(date) === key ? date : null;
}

/* A valid custom range: two real days, in order, at most 400 days. */
export function validDayRange(from: string, to: string): boolean {
  const first = parseDay(from);
  const last = parseDay(to);
  if (!first || !last || last < first) {
    return false;
  }
  const limit = new Date(first);
  limit.setDate(limit.getDate() + MAX_DAYS - 1);
  return last <= limit;
}

/* "9 Dec 2026", "1 – 9 Dec 2026", "28 Nov – 9 Dec 2026", "28 Dec 2025 – 3 Jan 2026". */
export function dayRangeLabel(range: DayRange): string {
  const first = parseDay(range.from);
  const last = parseDay(range.to);
  if (!first || !last) {
    return "Custom range";
  }
  const day = (date: Date) => String(date.getDate());
  const month = (date: Date) => date.toLocaleString("en-US", { month: "short" });
  const year = (date: Date) => String(date.getFullYear());
  if (range.from === range.to) {
    return `${day(last)} ${month(last)} ${year(last)}`;
  }
  if (first.getFullYear() !== last.getFullYear()) {
    return `${day(first)} ${month(first)} ${year(first)} – ${day(last)} ${month(last)} ${year(last)}`;
  }
  if (first.getMonth() !== last.getMonth()) {
    return `${day(first)} ${month(first)} – ${day(last)} ${month(last)} ${year(last)}`;
  }
  return `${day(first)} – ${day(last)} ${month(last)} ${year(last)}`;
}

function startOfMonth(date: Date): Date {
  return new Date(date.getFullYear(), date.getMonth(), 1);
}

function addMonths(date: Date, months: number): Date {
  return new Date(date.getFullYear(), date.getMonth() + months, 1);
}

/* The 6×7 grid of a month, Monday first, with the neighbour months' days. */
function monthGrid(month: Date): Date[] {
  const first = startOfMonth(month);
  const lead = (first.getDay() + 6) % 7;
  const start = new Date(first.getFullYear(), first.getMonth(), 1 - lead);
  return Array.from({ length: 42 }, (_, i) => new Date(start.getFullYear(), start.getMonth(), start.getDate() + i));
}

/* ------------------------------------------------------------------ */
/* Picker                                                             */
/* ------------------------------------------------------------------ */

export function RangePicker({
  preset,
  custom,
  onPreset,
  onCustom,
  today = new Date(),
}: {
  preset: UsagePreset | null;
  custom: DayRange | null;
  onPreset: (value: UsagePreset) => void;
  onCustom: (range: DayRange) => void;
  today?: Date;
}) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const label = custom ? dayRangeLabel(custom) : PRESETS.find((item) => item.value === preset)?.label || "Last 30 days";

  return (
    <>
      <button
        ref={ref}
        type="button"
        className="btn btn-secondary btn-sm usage-range-btn"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <Ic name="calendar" size={13} />
        <span className="usage-range-label">{label}</span>
        <Ic name="chevron-down" size={13} />
      </button>
      <Popover anchorRef={ref} open={open} onClose={() => setOpen(false)} role="dialog" className="usage-range-pop">
        <RangePanel
          preset={custom ? null : preset}
          custom={custom}
          today={today}
          onPreset={(value) => {
            setOpen(false);
            onPreset(value);
          }}
          onCustom={(range) => {
            setOpen(false);
            onCustom(range);
          }}
        />
      </Popover>
    </>
  );
}

function RangePanel({
  preset,
  custom,
  today,
  onPreset,
  onCustom,
}: {
  preset: UsagePreset | null;
  custom: DayRange | null;
  today: Date;
  onPreset: (value: UsagePreset) => void;
  onCustom: (range: DayRange) => void;
}) {
  const todayKey = dayKey(today);
  const [month, setMonth] = useState(() => startOfMonth((custom && parseDay(custom.to)) || today));
  const [anchor, setAnchor] = useState<string | null>(null);
  const [hover, setHover] = useState<string | null>(null);
  const days = useMemo(() => monthGrid(month), [month]);
  const thisMonth = startOfMonth(today);
  const atLatest = month >= thisMonth;

  /* The highlighted span: the pending click to the hovered day, else the
     current custom range. */
  let low: string | null = null;
  let high: string | null = null;
  if (anchor) {
    const other = hover || anchor;
    [low, high] = anchor <= other ? [anchor, other] : [other, anchor];
  } else if (custom) {
    [low, high] = [custom.from, custom.to];
  }

  const pick = (key: string) => {
    if (!anchor) {
      setAnchor(key);
      return;
    }
    const [from, to] = anchor <= key ? [anchor, key] : [key, anchor];
    setAnchor(null);
    if (validDayRange(from, to)) {
      onCustom({ from, to });
    }
  };

  const title = month.toLocaleString("en-US", { month: "long", year: "numeric" });

  return (
    <div className="usage-range-panel">
      <div className="usage-range-presets" role="group" aria-label="Presets">
        {PRESETS.map((item) => (
          <MenuItem key={item.value} checked={preset === item.value} onClick={() => onPreset(item.value)}>
            {item.label}
          </MenuItem>
        ))}
      </div>
      <div className="usage-cal">
        <div className="usage-cal-h">
          <button
            type="button"
            className="ibtn usage-cal-nav"
            aria-label="Previous month"
            onClick={() => setMonth(addMonths(month, -1))}
          >
            <Ic name="chevron-left" size={15} />
          </button>
          <span className="usage-cal-title" aria-live="polite">
            {title}
          </span>
          <button
            type="button"
            className="ibtn usage-cal-nav"
            aria-label="Next month"
            disabled={atLatest}
            onClick={() => setMonth(addMonths(month, 1))}
          >
            <Ic name="chevron-right" size={15} />
          </button>
        </div>
        <div className="usage-cal-grid" role="grid" aria-label={title} onMouseLeave={() => setHover(null)}>
          {WEEKDAYS.map((name) => (
            <span key={name} className="usage-cal-wd" aria-hidden="true">
              {name}
            </span>
          ))}
          {days.map((date) => {
            const key = dayKey(date);
            const outside = date.getMonth() !== month.getMonth();
            const future = key > todayKey;
            const inRange = low !== null && high !== null && key >= low && key <= high;
            const edge = key === low || key === high;
            const classes = [
              "usage-cal-day",
              outside ? "is-outside" : "",
              inRange ? "is-in" : "",
              edge ? "is-edge" : "",
              key === low ? "is-start" : "",
              key === high ? "is-end" : "",
              key === todayKey ? "is-today" : "",
            ]
              .filter(Boolean)
              .join(" ");
            return (
              <button
                key={key}
                type="button"
                className={classes}
                disabled={future}
                aria-label={date.toLocaleDateString("en-US", { day: "numeric", month: "long", year: "numeric" })}
                aria-pressed={edge}
                onClick={() => pick(key)}
                onMouseEnter={() => setHover(key)}
                onFocus={() => setHover(key)}
              >
                {date.getDate()}
              </button>
            );
          })}
        </div>
        <p className="usage-cal-hint">
          {anchor ? "Pick the last day." : "Pick the first day, then the last day."}
        </p>
      </div>
    </div>
  );
}
