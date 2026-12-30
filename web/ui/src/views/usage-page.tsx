/* eslint-disable react-hooks/set-state-in-effect -- the page loads its data on mount, like the other pages. */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import { getUsage } from "../api/usage";
import type { Usage, UsageEnv, UsageRange, UsageSource } from "../api/usage";
import { ErrorState, IconButton, Menu, MenuItem, MenuSeparator, Seg, Stackbar } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentLogo } from "./agent-logo";
import { RouterQuota } from "./router/quota";
import { UsageChart, bucketTick } from "./usage-chart";
import { RangePicker, validDayRange } from "./usage-range";
import type { ChartSeries } from "./usage-chart";

/* Home is the usage dashboard (spec 86, REQ-USG-010): what every coding agent
   on this Mac spent, from Claude Code, OMP and Antigravity history and the
   router's records of Lana agents. Cost is an API price estimate; Tokens shows
   the same blocks in tokens; Limits shows the plan windows and balances the
   Router knows. Range, environment, source, mode and breakdown live in the
   hash query, so a reload keeps them. */

type Mode = "cost" | "tokens" | "limits";
type Breakdown = "model" | "project" | "day";

const MODES: Array<{ value: Mode; label: string }> = [
  { value: "cost", label: "Cost" },
  { value: "tokens", label: "Tokens" },
  { value: "limits", label: "Limits" },
];

export const SOURCES: Record<string, { label: string; color: string }> = {
  claude: { label: "Claude Code", color: "#E07A55" },
  lana: { label: "Lana agents", color: "#9A93E6" },
  omp: { label: "OMP", color: "#5FB8A8" },
  agy: { label: "Antigravity", color: "#6FA8E8" },
  codex: { label: "Codex", color: "#10A37F" },
  cmd: { label: "Command Code", color: "#E5B567" },
  dsh: { label: "DeepSeek Harness", color: "#D46FA0" },
  proxy: { label: "Router proxy", color: "#8FBF6A" },
};

type EnvId = "workbench" | "lana" | "terminal";

export const ENVIRONMENTS: Record<EnvId, { label: string; detail: string; color: string }> = {
  workbench: { label: "Workbench", detail: "Coding agents in Lana panes", color: "#E07A55" },
  lana: { label: "Lana agents", detail: "Chats, rooms, workflows", color: "#9A93E6" },
  terminal: { label: "Terminal", detail: "Coding agents outside Lana", color: "#B5B2AB" },
};

const SOURCE_ORDER: UsageSource[] = ["claude", "lana", "omp", "agy", "codex", "cmd", "dsh", "proxy"];
const ENV_ORDER: EnvId[] = ["workbench", "lana", "terminal"];

const TYPE_PARTS: Array<{ key: "input" | "cache_read" | "cache_write" | "output" | "other"; label: string; color: string }> = [
  { key: "input", label: "Input", color: "#6B6964" },
  { key: "cache_read", label: "Cache read", color: "#45443F" },
  { key: "cache_write", label: "Cache write", color: "#9A968F" },
  { key: "output", label: "Output", color: "#E2DFD8" },
  { key: "other", label: "Other", color: "#55534E" },
];

const REFRESH_MS = 30000;
const SCAN_REFRESH_MS = 3000;

function sourceMeta(id: string) {
  return SOURCES[id] || { label: id, color: "#9A968F" };
}

/* A source's mark: the OpenAI logo for Codex (spec 88 REQ-WCX-006), the
   coloured dot for every other source. */
function SourceMark({ source, size = 12 }: { source: string; size?: number }) {
  if (source === "codex") return <AgentLogo agent="codex" size={size} />;
  return <i className="usage-dot" style={{ background: sourceMeta(source).color }} />;
}

/* $1,302.80; small amounts keep two significant digits. */
export function money(value: number): string {
  const number = Number(value) || 0;
  const abs = Math.abs(number);
  if (abs > 0 && abs < 0.01) {
    return "$" + number.toPrecision(2);
  }
  return "$" + number.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
}

function trim(value: number): string {
  const rounded = Math.round(value * 10) / 10;
  return Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1);
}

/* Axis money: $0, $30, $1.2k, $0.25. */
function moneyAxis(value: number): string {
  if (value >= 1000) {
    return "$" + trim(value / 1000) + "k";
  }
  if (value > 0 && value < 1) {
    return "$" + value.toFixed(2).replace(/0+$/, "").replace(/\.$/, "");
  }
  return "$" + trim(value);
}

/* 412, 21.6K, 1.42M, 1.80B. */
export function tokensText(value: number): string {
  const number = Number(value) || 0;
  const abs = Math.abs(number);
  if (abs < 1000) {
    return String(Math.round(number));
  }
  if (abs < 1e6) {
    return trim(number / 1e3) + "K";
  }
  if (abs < 1e9) {
    return (abs < 1e7 ? (number / 1e6).toFixed(2) : trim(number / 1e6)) + "M";
  }
  return (number / 1e9).toFixed(2) + "B";
}

function percent(part: number, whole: number): string {
  if (!(whole > 0)) {
    return "0%";
  }
  const value = (part / whole) * 100;
  if (value > 0 && value < 0.1) {
    return "<0.1%";
  }
  return value.toFixed(1) + "%";
}

function plural(value: number, word: string): string {
  return value.toLocaleString("en-US") + " " + word + (value === 1 ? "" : "s");
}

/* ------------------------------------------------------------------ */
/* Hash query state                                                   */
/* ------------------------------------------------------------------ */

interface ViewState {
  range: UsageRange;
  /* First and last day of a custom range (YYYY-MM-DD), "" for a preset. */
  from: string;
  to: string;
  env: UsageEnv;
  source: UsageSource;
  mode: Mode;
  breakdown: Breakdown;
}

const DEFAULT_VIEW: ViewState = { range: "30d", from: "", to: "", env: "all", source: "all", mode: "cost", breakdown: "model" };

function readView(): ViewState {
  if (typeof window === "undefined") {
    return DEFAULT_VIEW;
  }
  const hash = window.location.hash || "";
  const at = hash.indexOf("?");
  const query = new URLSearchParams(at < 0 ? "" : hash.slice(at + 1));
  const pick = <T extends string>(key: string, allowed: readonly T[], fallback: T): T => {
    const value = query.get(key) as T | null;
    return value && allowed.includes(value) ? value : fallback;
  };
  /* A custom range needs two valid days; otherwise the default range. */
  let range: UsageRange = pick("range", ["24h", "7d", "30d", "90d", "custom"] as const, DEFAULT_VIEW.range);
  const from = query.get("from") || "";
  const to = query.get("to") || "";
  const custom = range === "custom" && validDayRange(from, to);
  if (range === "custom" && !custom) {
    range = DEFAULT_VIEW.range;
  }
  return {
    range,
    from: custom ? from : "",
    to: custom ? to : "",
    env: pick("env", ["all", "workbench", "lana", "terminal"] as const, DEFAULT_VIEW.env),
    source: pick("source", ["all", "claude", "lana", "omp", "agy", "codex", "cmd", "dsh", "proxy"] as const, DEFAULT_VIEW.source),
    mode: pick("mode", ["cost", "tokens", "limits"] as const, DEFAULT_VIEW.mode),
    breakdown: pick("by", ["model", "project", "day"] as const, DEFAULT_VIEW.breakdown),
  };
}

function writeView(view: ViewState) {
  if (typeof window === "undefined") {
    return;
  }
  const query = new URLSearchParams();
  if (view.range !== DEFAULT_VIEW.range) query.set("range", view.range);
  if (view.range === "custom") {
    query.set("from", view.from);
    query.set("to", view.to);
  }
  if (view.env !== DEFAULT_VIEW.env) query.set("env", view.env);
  if (view.source !== DEFAULT_VIEW.source) query.set("source", view.source);
  if (view.mode !== DEFAULT_VIEW.mode) query.set("mode", view.mode);
  if (view.breakdown !== DEFAULT_VIEW.breakdown) query.set("by", view.breakdown);
  const suffix = query.toString();
  window.history.replaceState(null, "", "#/home" + (suffix ? "?" + suffix : ""));
}

/* ------------------------------------------------------------------ */
/* Data                                                               */
/* ------------------------------------------------------------------ */

function useUsage(view: ViewState) {
  const [data, setData] = useState<Usage | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const seq = useRef(0);
  const limits = view.mode === "limits";

  const load = useCallback(async () => {
    const mine = ++seq.current;
    setLoading(true);
    try {
      const next = await getUsage(view.range, view.env, view.source, { from: view.from, to: view.to });
      if (mine === seq.current) {
        setData(next);
        setError("");
      }
    } catch (err) {
      if (mine === seq.current) {
        setError(errorMessage(err));
      }
    } finally {
      if (mine === seq.current) {
        setLoading(false);
      }
    }
  }, [view.range, view.from, view.to, view.env, view.source]);

  useEffect(() => {
    if (!limits) {
      void load();
    }
  }, [load, limits]);

  /* While the first scan runs the page follows it every 3 s
     (REQ-USG-011); otherwise every 30 s while the tab is visible. */
  const scanning = Boolean(data?.scan.running);
  useEffect(() => {
    if (limits) {
      return undefined;
    }
    const timer = window.setInterval(
      () => {
        if (typeof document === "undefined" || !document.hidden) {
          void load();
        }
      },
      scanning ? SCAN_REFRESH_MS : REFRESH_MS
    );
    return () => window.clearInterval(timer);
  }, [load, scanning, limits]);

  return { data, error, loading, reload: load };
}

/* ------------------------------------------------------------------ */
/* Page                                                               */
/* ------------------------------------------------------------------ */

export function UsagePage() {
  const [view, setView] = useState<ViewState>(readView);
  const update = (patch: Partial<ViewState>) => {
    setView((current) => {
      const next = { ...current, ...patch };
      writeView(next);
      return next;
    });
  };
  const { data, error, loading, reload } = useUsage(view);
  const limits = view.mode === "limits";

  return (
    <main id="main" className="page home-page usage-page">
      <header className="ph">
        <div>
          <h1>Usage &amp; cost</h1>
          <p>What agents and coding tools used, and what it cost.</p>
        </div>
      </header>
      <div className="usage-bar">
        <nav className="usage-crumb" aria-label="Usage filters">
          {!limits ? (
            <>
              <EnvMenu value={view.env} data={data} onChange={(env) => update({ env })} />
              <SourceMenu value={view.source} data={data} onChange={(source) => update({ source })} />
            </>
          ) : (
            <span className="usage-crumb-cur">Limits</span>
          )}
        </nav>
        <span className="usage-sp" />
        <div className="usage-controls">
          {!limits ? (
            <RangePicker
              preset={view.range === "custom" ? null : view.range}
              custom={view.range === "custom" ? { from: view.from, to: view.to } : null}
              onPreset={(range) => update({ range, from: "", to: "" })}
              onCustom={(days) => update({ range: "custom", ...days })}
            />
          ) : null}
          <Seg options={MODES} value={view.mode} onChange={(value) => update({ mode: value as Mode })} />
          {!limits ? (
            <IconButton
              icon="refresh-cw"
              tip="Refresh"
              className={loading ? "usage-spinning" : undefined}
              onClick={() => void reload()}
            />
          ) : null}
        </div>
      </div>
      <div className="usage-body">
        {limits ? (
          <div className="usage-content">
            <RouterQuota />
          </div>
        ) : error && !data ? (
          <div className="usage-content">
            <ErrorState title="Could not load usage" text={error} />
          </div>
        ) : !data ? (
          <div className="usage-content">
            <div className="home-empty">Loading usage…</div>
          </div>
        ) : (
          <UsageView data={data} view={view} onBreakdown={(breakdown) => update({ breakdown })} />
        )}
      </div>
    </main>
  );
}

function EnvMenu({ value, data, onChange }: { value: UsageEnv; data: Usage | null; onChange: (value: UsageEnv) => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const label = value === "all" ? "All environments" : ENVIRONMENTS[value].label;
  const costOf = (env: string) => data?.environments.find((row) => row.env === env)?.cost_usd || 0;
  const showCost = Boolean(data) && value === "all";
  const choose = (next: UsageEnv) => {
    setOpen(false);
    onChange(next);
  };
  return (
    <>
      <button
        ref={ref}
        type="button"
        className="btn btn-secondary btn-sm"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {label}
        <Ic name="chevron-down" size={14} />
      </button>
      <Menu anchorRef={ref} open={open} onClose={() => setOpen(false)} width={340} className="usage-menu">
        <div className="usage-menu-h">Environment</div>
        <MenuItem
          checked={value === "all"}
          right={showCost && data ? <span className="num">{money(data.totals.cost_usd)}</span> : undefined}
          onClick={() => choose("all")}
        >
          <span className="usage-menu-t">All environments</span>
          <span className="usage-menu-d">Everything on this Mac</span>
        </MenuItem>
        <MenuSeparator />
        {ENV_ORDER.map((env) => (
          <MenuItem
            key={env}
            checked={value === env}
            right={showCost ? <span className="num">{money(costOf(env))}</span> : undefined}
            onClick={() => choose(env)}
          >
            <span className="usage-menu-t">
              <i className="usage-dot" style={{ background: ENVIRONMENTS[env].color }} />
              {ENVIRONMENTS[env].label}
            </span>
            <span className="usage-menu-d">{ENVIRONMENTS[env].detail}</span>
          </MenuItem>
        ))}
        <p className="usage-menu-note">
          Workbench panes are told apart from the day this version first ran. Older history counts as Terminal.
        </p>
      </Menu>
    </>
  );
}

function SourceMenu({ value, data, onChange }: { value: UsageSource; data: Usage | null; onChange: (value: UsageSource) => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const label = value === "all" ? "All sources" : sourceMeta(value).label;
  const costOf = (source: string) => data?.sources.find((row) => row.source === source)?.cost_usd || 0;
  const showCost = Boolean(data) && value === "all";
  const choose = (next: UsageSource) => {
    setOpen(false);
    onChange(next);
  };
  return (
    <>
      <button
        ref={ref}
        type="button"
        className="btn btn-secondary btn-sm"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {label}
        <Ic name="chevron-down" size={14} />
      </button>
      <Menu anchorRef={ref} open={open} onClose={() => setOpen(false)} width={280} className="usage-menu">
        <div className="usage-menu-h">Source</div>
        <MenuItem checked={value === "all"} onClick={() => choose("all")}>
          <span className="usage-menu-t">All sources</span>
        </MenuItem>
        <MenuSeparator />
        {SOURCE_ORDER.map((source) => (
          <MenuItem
            key={source}
            checked={value === source}
            right={showCost ? <span className="num">{money(costOf(source))}</span> : undefined}
            onClick={() => choose(source)}
          >
            <span className="usage-menu-t">
              <SourceMark source={source} />
              {sourceMeta(source).label}
            </span>
          </MenuItem>
        ))}
      </Menu>
    </>
  );
}

function UsageView({
  data,
  view,
  onBreakdown,
}: {
  data: Usage;
  view: ViewState;
  onBreakdown: (value: Breakdown) => void;
}) {
  const cost = view.mode === "cost";
  const totals = data.totals;
  const amount = (row: { cost_usd: number; tokens: number }) => (cost ? row.cost_usd : row.tokens);
  const format = cost ? money : tokensText;
  const empty = totals.tokens === 0 && data.sources.length === 0;

  const series: ChartSeries[] = useMemo(
    () =>
      data.sources.map((row) => ({
        id: row.source,
        label: sourceMeta(row.source).label,
        color: sourceMeta(row.source).color,
        values: data.series.map((point) => {
          const value = point.sources[row.source];
          return value ? (cost ? value.cost_usd : value.tokens) : 0;
        }),
      })),
    [data, cost]
  );
  const starts = useMemo(() => data.series.map((point) => point.start), [data]);
  const whole = cost ? totals.cost_usd : totals.tokens;
  const hourly = data.bucket_ms < 86400000;

  return (
    <div className="usage-content">
      {data.scan.running ? (
        <div className="usage-scan" role="status">
          <Ic name="loader-circle" size={14} className="usage-spinning" />
          Reading usage history… {data.scan.files_done.toLocaleString("en-US")} of{" "}
          {data.scan.files_total.toLocaleString("en-US")} files
        </div>
      ) : null}
      <section className="usage-hero">
        <div className="usage-summary">
          <div className="usage-big">
            {cost ? (
              <b className="num">{money(totals.cost_usd)}</b>
            ) : (
              <b className="num">
                {tokensText(totals.tokens)} <small>tokens</small>
              </b>
            )}
            <p>
              {plural(totals.sessions, "session")} · {cost ? "API estimate" : tokensText(totals.output_tokens) + " output"}
            </p>
            {cost && totals.cost_partial ? (
              <p className="usage-partial">+ {tokensText(totals.unpriced_tokens)} unpriced tokens</p>
            ) : null}
            <NowLine running={data.now.sessions_running} waiting={data.now.sessions_waiting_input} />
          </div>
          <ul className="usage-sources">
            {data.sources.map((row) => (
              <li key={row.source}>
                <div className="usage-source-h">
                  <SourceMark source={row.source} />
                  <span className="usage-source-name">{sourceMeta(row.source).label}</span>
                  <span className="usage-source-n">{plural(row.sessions, "session")}</span>
                  <span className="usage-sp" />
                  <b className="num">{format(amount(row))}</b>
                </div>
                <p>
                  {percent(amount(row), whole)} of {cost ? "cost" : "tokens"} ·{" "}
                  {cost ? tokensText(row.tokens) + " tokens" : percent(row.cached_tokens, row.tokens) + " cached"}
                </p>
              </li>
            ))}
            {data.sources.length === 0 ? <li className="usage-none">No usage in this range.</li> : null}
          </ul>
        </div>
        <UsageChart
          title={(hourly ? "Hourly " : "Daily ") + (cost ? "cost" : "tokens")}
          starts={starts}
          bucketMs={data.bucket_ms}
          series={series}
          format={format}
          axisFormat={cost ? moneyAxis : tokensText}
        />
      </section>

      {!empty ? (
        <>
          <section className="usage-totals">
            <h2>Totals</h2>
            <div className="usage-stats">
              <Figure label="Processed tokens" value={tokensText(totals.tokens)} />
              <Figure label="Cached input" value={tokensText(totals.cache_read_tokens)} />
              <Figure label="Uncached input" value={tokensText(totals.input_tokens)} />
              <Figure label="Output" value={tokensText(totals.output_tokens + totals.reasoning_tokens)} />
              {cost ? (
                <Figure label="Cache savings" value={money(totals.cache_savings_usd)} />
              ) : (
                <Figure
                  label="Cache hit rate"
                  value={percent(
                    totals.cache_read_tokens,
                    totals.cache_read_tokens + totals.input_tokens + totals.cache_write_tokens
                  )}
                />
              )}
            </div>
          </section>

          <section className="usage-split">
            {cost ? <CostByType data={data} /> : <TokensByType data={data} />}
            <ByEnvironment data={data} cost={cost} />
          </section>

          <Breakdowns data={data} cost={cost} value={view.breakdown} onChange={onBreakdown} />
        </>
      ) : null}
    </div>
  );
}

function Figure({ label, value }: { label: string; value: string }) {
  return (
    <div className="usage-stat">
      <span>{label}</span>
      <b className="num">{value}</b>
    </div>
  );
}

function NowLine({ running, waiting }: { running: number; waiting: number }) {
  if (!running && !waiting) {
    return null;
  }
  return (
    <a href="#/sessions" className="usage-now">
      <i className="usage-dot usage-dot-live" />
      <span>{running} running</span>
      {waiting ? (
        <>
          <span className="usage-now-sep">·</span>
          <span className="usage-now-wait">{waiting} waiting for you</span>
        </>
      ) : null}
    </a>
  );
}

interface BarPart {
  label: string;
  value: number;
  color: string;
  text: string;
}

function BarBlock({ title, right, parts }: { title: string; right?: string; parts: BarPart[] }) {
  const shown = parts.filter((part) => part.value > 0);
  return (
    <div className="usage-bars">
      <div className="usage-bars-h">
        <h2>{title}</h2>
        <span className="usage-sp" />
        {right ? <span className="usage-bars-r">{right}</span> : null}
      </div>
      <Stackbar
        className="usage-stackbar"
        parts={shown.map((part) => ({ value: part.value, color: part.color, label: part.label + " " + part.text }))}
        height={8}
      />
      <ul className="usage-legend">
        {shown.map((part) => (
          <li key={part.label}>
            <i style={{ background: part.color }} />
            {part.label}
            <b className="num">{part.text}</b>
          </li>
        ))}
      </ul>
    </div>
  );
}

function CostByType({ data }: { data: Usage }) {
  const parts = TYPE_PARTS.map((part) => {
    const value = data.cost_by_type[part.key] || 0;
    return { label: part.label, value, color: part.color, text: money(value) };
  });
  return <BarBlock title="Cost by type" parts={parts} />;
}

function TokensByType({ data }: { data: Usage }) {
  const totals = data.totals;
  const parts: BarPart[] = [
    { label: "Cache read", value: totals.cache_read_tokens, color: "#45443F", text: tokensText(totals.cache_read_tokens) },
    { label: "Cache write", value: totals.cache_write_tokens, color: "#9A968F", text: tokensText(totals.cache_write_tokens) },
    { label: "Input", value: totals.input_tokens, color: "#6B6964", text: tokensText(totals.input_tokens) },
    { label: "Output", value: totals.output_tokens, color: "#E2DFD8", text: tokensText(totals.output_tokens) },
    { label: "Reasoning", value: totals.reasoning_tokens, color: "#55534E", text: tokensText(totals.reasoning_tokens) },
  ];
  return <BarBlock title="Tokens by type" parts={parts} />;
}

function ByEnvironment({ data, cost }: { data: Usage; cost: boolean }) {
  const parts = ENV_ORDER.map((env) => {
    const row = data.environments.find((item) => item.env === env);
    const value = row ? (cost ? row.cost_usd : row.tokens) : 0;
    return {
      label: env === "terminal" ? "Terminal (outside Lana)" : ENVIRONMENTS[env].label,
      value,
      color: ENVIRONMENTS[env].color,
      text: cost ? money(value) : tokensText(value),
    };
  });
  const right = cost && data.totals.fast_cost_usd > 0 ? "Fast mode " + money(data.totals.fast_cost_usd) : undefined;
  return <BarBlock title={cost ? "Cost by environment" : "Tokens by environment"} right={right} parts={parts} />;
}

interface TableRow {
  key: string;
  name: string;
  color: string;
  cost: number;
  tokens: number;
  mono: boolean;
}

function Breakdowns({
  data,
  cost,
  value,
  onChange,
}: {
  data: Usage;
  cost: boolean;
  value: Breakdown;
  onChange: (value: Breakdown) => void;
}) {
  const rows: TableRow[] = useMemo(() => {
    if (value === "project") {
      return data.by_project.map((row) => ({
        key: row.source + "/" + row.project,
        name: row.project || (row.source === "agy" ? "Antigravity" : "No project"),
        color: sourceMeta(row.source).color,
        cost: row.cost_usd,
        tokens: row.tokens,
        mono: Boolean(row.project),
      }));
    }
    if (value === "day") {
      return data.by_day
        .filter((row) => row.tokens > 0)
        .map((row) => ({
          key: String(row.start),
          name: bucketTick(row.start, data.bucket_ms),
          color: "#B5B2AB",
          cost: row.cost_usd,
          tokens: row.tokens,
          mono: true,
        }));
    }
    return data.by_model.map((row) => ({
      key: row.source + "/" + row.model,
      name: row.model || "unknown",
      color: sourceMeta(row.source).color,
      cost: row.cost_usd,
      tokens: row.tokens,
      mono: true,
    }));
  }, [data, value]);
  const whole = cost ? data.totals.cost_usd : data.totals.tokens;
  const first =
    value === "model" ? "Model" : value === "project" ? "Project" : data.bucket_ms < 86400000 ? "Hour" : "Day";

  return (
    <section className="usage-breakdown">
      <div className="usage-bars-h">
        <h2>Breakdown</h2>
        <span className="usage-sp" />
        <Seg
          options={[
            { value: "model", label: "Model" },
            { value: "project", label: "Project" },
            { value: "day", label: "Day" },
          ]}
          value={value}
          onChange={(next) => onChange(next as Breakdown)}
        />
      </div>
      <table className="usage-table">
        <thead>
          <tr>
            <th className="usage-col-n">#</th>
            <th>{first}</th>
            <th className="usage-col-v">Cost</th>
            <th className="usage-col-v usage-col-share">Share</th>
            <th className="usage-col-v">Tokens</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => {
            const part = cost ? row.cost : row.tokens;
            const share = whole > 0 ? part / whole : 0;
            return (
              <tr key={row.key}>
                <td className="usage-col-n num">{index + 1}</td>
                <td>
                  <div className={row.mono ? "usage-name mono" : "usage-name"}>
                    <i className="usage-dot" style={{ background: row.color }} />
                    <span className="trunc">{row.name}</span>
                  </div>
                  <div className="usage-share" style={{ width: Math.max(2, share * 100) + "%", background: row.color }} />
                </td>
                <td className="usage-col-v num usage-strong">{money(row.cost)}</td>
                <td className="usage-col-v num usage-col-share">{percent(part, whole)}</td>
                <td className="usage-col-v num">{tokensText(row.tokens)}</td>
              </tr>
            );
          })}
          {rows.length === 0 ? (
            <tr>
              <td colSpan={5} className="usage-none">
                Nothing in this range.
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </section>
  );
}
