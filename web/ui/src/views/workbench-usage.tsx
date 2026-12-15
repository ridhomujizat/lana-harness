/* eslint-disable react-hooks/set-state-in-effect -- the popover loads its data on open; state lands after the await. */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import {
  CLAUDE_AGENT_PROVIDER,
  getAntigravity,
  getClaudeAgent,
  getRouter,
  getRouterLimits,
  refreshRouterLimits,
  type AntigravityAccount,
  type ClaudeAccount,
  type LimitSnapshot,
  type PlanWindow,
} from "../api/router";
import { getUsage, type Usage } from "../api/usage";
import { Popover } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentLogo } from "./agent-logo";
import { SOURCES, tokensText } from "./home";
import { ANTIGRAVITY_KIND, CLAUDE_CODE_KIND, familyLabel, type ProviderShape } from "./router/presets";
import { PlanWindows, accountWindows, balanceText, creditText, planLabel, planLine } from "./router/limits";
import { ProviderMark, providerIndex } from "./router/provider-logo";
import { useTick } from "./router/limits-refresh";
import { UsageChart } from "./usage-chart";
import { MaskEmailsToggle } from "./mask-emails-toggle";
import { useEmailText } from "../lib/mask-email";

/* Workbench usage (owner, 2026-12-15): a button beside Files and Changes
   that opens the plan limits of every coding-agent account and a chart of
   the tokens used in the last 24 hours (hourly) or 7 days (daily). The data
   is the Home → Usage dashboard's (spec 86) and the Router quota's. */

type Range = "24h" | "7d";

const RANGE_KEY = "lana.workbench.usage.range";

function readRange(): Range {
  try {
    return localStorage.getItem(RANGE_KEY) === "7d" ? "7d" : "24h";
  } catch {
    return "24h";
  }
}

/* A row's mark: a coding agent's logo, or a Router provider's logo. */
type RowMark = { agent: string } | { provider: ProviderShape };

interface LimitRow {
  key: string;
  /* The sort group: subscriptions first, then Command Code, then the rest. */
  rank: number;
  mark: RowMark;
  name: string;
  sub: string;
  windows: PlanWindow[];
  note: string;
  error: string;
}

const CODEX_KIND = "codex";
const COMMANDCODE_KIND = "commandcode";

/* Owner, 2026-12-15: the subscriptions first (Claude Code, Codex,
   Antigravity), then Command Code, then every other provider. */
function rankOf(kind: string): number {
  switch (kind) {
    case CLAUDE_CODE_KIND:
      return 0;
    case CODEX_KIND:
      return 1;
    case ANTIGRAVITY_KIND:
      return 2;
    case COMMANDCODE_KIND:
      return 3;
    default:
      return 4;
  }
}

function sourceMeta(id: string) {
  return SOURCES[id] || { label: id, color: "#9A968F" };
}

/* One row per account with something to show: Claude Code accounts that
   are signed in, Codex and Antigravity accounts, then other providers with
   plan windows, credit or a balance, in the rankOf order. */
function limitRows(
  limits: LimitSnapshot[],
  claude: ClaudeAccount[],
  agy: AntigravityAccount[],
  providers: Record<string, ProviderShape>
): LimitRow[] {
  const rows: LimitRow[] = [];
  const claudeNames = new Set(claude.map((a) => a.name));
  for (const a of claude) {
    const own =
      limits.find((l) => l.provider === a.name) ||
      (a.builtin ? limits.find((l) => l.provider === CLAUDE_AGENT_PROVIDER) || null : null);
    const windows = accountWindows(a, own);
    if (!a.logged_in && windows.length === 0) continue;
    rows.push({
      key: "claude:" + a.name,
      rank: rankOf(CLAUDE_CODE_KIND),
      mark: { agent: "claude" },
      name: a.display_name || a.label || a.email || a.name,
      sub: ["Claude Code", planLabel(a.plan)].filter(Boolean).join(" · "),
      windows,
      note: "",
      error: own?.error || "",
    });
  }
  for (const l of limits) {
    if (l.provider === CLAUDE_AGENT_PROVIDER || l.kind === CLAUDE_CODE_KIND || claudeNames.has(l.provider)) continue;
    const windows = Array.isArray(l.windows) ? l.windows : [];
    const provider = providers[l.provider] || { name: l.provider, kind: l.kind || "" };
    const kind = l.kind || provider.kind;
    if (kind === ANTIGRAVITY_KIND) {
      const acc = agy.find((a) => a.name === l.provider);
      rows.push({
        key: "agy:" + l.provider,
        rank: rankOf(kind),
        mark: { agent: "agy" },
        name: acc?.display_name || acc?.label || acc?.email || l.provider,
        sub: "Antigravity",
        windows,
        note: "",
        error: l.error || "",
      });
      continue;
    }
    const note = l.credit ? creditText(l.credit) : l.balance ? balanceText(l.balance) : "";
    if (windows.length === 0 && !note && !l.plan?.name) continue;
    const family = kind === CODEX_KIND ? "Codex" : familyLabel(provider);
    rows.push({
      key: "p:" + l.provider,
      rank: rankOf(kind),
      mark: kind === CODEX_KIND ? { agent: "codex" } : { provider },
      name: family || l.provider,
      sub: [family && family !== l.provider ? l.provider : "", l.plan?.name ? planLine(l.plan) : ""]
        .filter(Boolean)
        .join(" · "),
      windows,
      note,
      error: l.error || "",
    });
  }
  /* A stable sort keeps the accounts of one group in their Router order. */
  return rows.map((r, i) => ({ r, i })).sort((x, y) => x.r.rank - y.r.rank || x.i - y.i).map((x) => x.r);
}

export function WorkbenchUsagePanel() {
  const [range, setRange] = useState<Range>(readRange);
  const [usage, setUsage] = useState<Usage | null>(null);
  const [usageError, setUsageError] = useState("");
  const [limits, setLimits] = useState<LimitSnapshot[] | null>(null);
  const [claude, setClaude] = useState<ClaudeAccount[]>([]);
  const [agy, setAgy] = useState<AntigravityAccount[]>([]);
  const [providers, setProviders] = useState<Record<string, ProviderShape>>({});
  const [limitError, setLimitError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const emailText = useEmailText();
  useTick();

  const loadUsage = useCallback((r: Range) => {
    getUsage(r, "all", "all")
      .then((u) => {
        setUsage(u);
        setUsageError("");
      })
      .catch((err) => setUsageError(err instanceof Error ? err.message : String(err)));
  }, []);

  const loadLimits = useCallback(async (refresh: boolean) => {
    const [l, c, a, r] = await Promise.allSettled([
      refresh ? refreshRouterLimits() : getRouterLimits(false),
      getClaudeAgent(),
      getAntigravity(),
      getRouter(),
    ]);
    if (l.status === "fulfilled") {
      setLimits(l.value);
      setLimitError("");
    } else {
      setLimits((prev) => prev ?? []);
      setLimitError(l.reason instanceof Error ? l.reason.message : String(l.reason));
    }
    if (c.status === "fulfilled") setClaude(c.value.accounts || []);
    if (a.status === "fulfilled" && a.value && Array.isArray(a.value.accounts)) setAgy(a.value.accounts);
    if (r.status === "fulfilled" && r.value && Array.isArray(r.value.providers)) setProviders(providerIndex(r.value.providers));
  }, []);

  useEffect(() => {
    loadUsage(range);
    try {
      localStorage.setItem(RANGE_KEY, range);
    } catch {
      /* private mode: the range is not kept */
    }
  }, [range, loadUsage]);

  useEffect(() => {
    void loadLimits(false);
  }, [loadLimits]);

  /* While the history scan runs, poll until it finishes. */
  const scanning = Boolean(usage?.scan.running);
  useEffect(() => {
    if (!scanning) return;
    const timer = setInterval(() => loadUsage(range), 2000);
    return () => clearInterval(timer);
  }, [scanning, range, loadUsage]);

  const refresh = async () => {
    setRefreshing(true);
    loadUsage(range);
    try {
      await loadLimits(true);
    } finally {
      setRefreshing(false);
    }
  };

  const rows = useMemo(() => limitRows(limits || [], claude, agy, providers), [limits, claude, agy, providers]);
  const series = useMemo(
    () =>
      (usage?.sources || []).map((s) => ({
        id: s.source,
        label: sourceMeta(s.source).label,
        color: sourceMeta(s.source).color,
        values: (usage?.series || []).map((p) => p.sources[s.source]?.tokens || 0),
      })),
    [usage]
  );
  const starts = useMemo(() => (usage?.series || []).map((p) => p.start), [usage]);

  return (
    <div className="wbu">
      <div className="wbu-head">
        <Ic name="gauge" size={16} />
        <b>Usage</b>
        <span className="wb-spacer" />
        <span className="wbu-range" role="group" aria-label="Range">
          {(["24h", "7d"] as const).map((r) => (
            <button
              key={r}
              type="button"
              className={"wbu-range-seg" + (range === r ? " is-on" : "")}
              aria-pressed={range === r}
              onClick={() => setRange(r)}
            >
              {r === "24h" ? "24 hours" : "7 days"}
            </button>
          ))}
        </span>
        <MaskEmailsToggle compact />
        <button
          type="button"
          className="wb-icon-btn"
          aria-label="Refresh"
          data-tip="Refresh"
          onClick={() => void refresh()}
          disabled={refreshing}
        >
          <Ic name={refreshing ? "loader-circle" : "refresh-cw"} size={15} className={refreshing ? "spin" : ""} />
        </button>
      </div>

      <section className="wbu-sec" aria-label="Tokens">
        {usageError && !usage ? <p className="wbu-error">{usageError}</p> : null}
        {!usage && !usageError ? <p className="wbu-note">Reading usage…</p> : null}
        {usage ? (
          <>
            <div className="wbu-total">
              <b className="num">{tokensText(usage.totals.tokens)}</b>
              <span>tokens</span>
              <span className="wbu-total-sub">
                {tokensText(usage.totals.output_tokens)} output · {usage.totals.sessions}{" "}
                {usage.totals.sessions === 1 ? "session" : "sessions"}
              </span>
            </div>
            {scanning ? (
              <p className="wbu-note">
                Reading usage history… {usage.scan.files_done.toLocaleString("en-US")} of{" "}
                {usage.scan.files_total.toLocaleString("en-US")} files
              </p>
            ) : null}
            <div className="wbu-chart">
              <UsageChart
                title={range === "24h" ? "Hourly tokens" : "Daily tokens"}
                starts={starts}
                bucketMs={usage.bucket_ms}
                series={series}
                format={tokensText}
                axisFormat={tokensText}
                height={140}
              />
            </div>
            {usage.sources.length ? (
              <ul className="wbu-legend">
                {usage.sources.map((s) => (
                  <li key={s.source}>
                    <i style={{ background: sourceMeta(s.source).color }} />
                    <span>{sourceMeta(s.source).label}</span>
                    <b className="num">{tokensText(s.tokens)}</b>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="wbu-note">No usage in this range.</p>
            )}
          </>
        ) : null}
      </section>

      <section className="wbu-sec" aria-label="Limits">
        <h3 className="wbu-h">Limits</h3>
        {limitError ? <p className="wbu-error">{limitError}</p> : null}
        {limits === null ? <p className="wbu-note">Reading limits…</p> : null}
        {limits !== null && rows.length === 0 && !limitError ? (
          <p className="wbu-note">No account has reported limits yet.</p>
        ) : null}
        <div className="wbu-limits">
          {rows.map((r) => (
            <div key={r.key} className="wbu-acc">
              <div className="wbu-acc-top">
                {"agent" in r.mark ? <AgentLogo agent={r.mark.agent} size={16} /> : <ProviderMark provider={r.mark.provider} size={16} />}
                <b className="trunc" title={emailText(r.name)}>
                  {emailText(r.name)}
                </b>
                {r.sub ? <span className="wbu-acc-sub trunc">{emailText(r.sub)}</span> : null}
              </div>
              {r.windows.length ? <PlanWindows windows={r.windows} /> : null}
              {r.note ? <p className="wbu-note">{r.note}</p> : null}
              {r.error ? <p className="wbu-error">{r.error}</p> : null}
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}

/* The tab-bar button beside Files and Changes, with its popover. */
export function WorkbenchUsageButton() {
  const ref = useRef<HTMLButtonElement | null>(null);
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        ref={ref}
        type="button"
        className={"wbu-btn" + (open ? " is-on" : "")}
        aria-label="Usage"
        aria-haspopup="dialog"
        aria-expanded={open}
        data-tip="Usage limits and tokens"
        onClick={() => setOpen((o) => !o)}
      >
        <Ic name="gauge" size={15} />
      </button>
      {open ? (
        <Popover anchorRef={ref} open onClose={() => setOpen(false)} role="dialog" className="wbu-pop" width={440}>
          <WorkbenchUsagePanel />
        </Popover>
      ) : null}
    </>
  );
}
