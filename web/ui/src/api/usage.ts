import { queryString, request } from "./client";

/* Usage dashboard (spec 86, API-USG-001): cost and tokens of every coding
   agent on this Mac, from Claude Code, OMP, Antigravity, Command Code and
   DeepSeek Harness history plus the router's records of Lana agents. */

export type UsagePreset = "24h" | "7d" | "30d" | "90d";
/* "custom" is a first-to-last-day window (REQ-USG-017). */
export type UsageRange = UsagePreset | "custom";
export type UsageEnv = "all" | "workbench" | "lana" | "terminal";
export type UsageSource = "all" | "claude" | "lana" | "omp" | "agy" | "codex" | "cmd" | "dsh" | "proxy";

export interface UsageScan {
  running: boolean;
  files_done: number;
  files_total: number;
  finished_at: number;
}

export interface UsageTotals {
  cost_usd: number;
  cost_partial: boolean;
  unpriced_tokens: number;
  sessions: number;
  tokens: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  reasoning_tokens: number;
  cache_savings_usd: number;
  fast_cost_usd: number;
}

export interface UsageCostByType {
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  other: number;
}

export interface UsageSourceRow {
  source: string;
  sessions: number;
  cost_usd: number;
  tokens: number;
  cached_tokens: number;
  first_at: number;
}

export interface UsageEnvRow {
  env: string;
  sessions: number;
  cost_usd: number;
  tokens: number;
}

export interface UsageAmount {
  cost_usd: number;
  tokens: number;
}

export interface UsagePoint {
  start: number;
  sources: Record<string, UsageAmount>;
}

export interface UsageModelRow {
  model: string;
  source: string;
  cost_usd: number;
  tokens: number;
  sessions: number;
}

export interface UsageProjectRow {
  project: string;
  source: string;
  cost_usd: number;
  tokens: number;
  sessions: number;
}

export interface UsageDayRow {
  start: number;
  cost_usd: number;
  tokens: number;
  sessions: number;
}

export interface Usage {
  range: UsageRange;
  env: UsageEnv;
  source: UsageSource;
  from: number;
  to: number;
  bucket_ms: number;
  scan: UsageScan;
  now: { sessions_running: number; sessions_waiting_input: number };
  totals: UsageTotals;
  cost_by_type: UsageCostByType;
  sources: UsageSourceRow[];
  environments: UsageEnvRow[];
  series: UsagePoint[];
  by_model: UsageModelRow[];
  by_project: UsageProjectRow[];
  by_day: UsageDayRow[];
}

const EMPTY_TOTALS: UsageTotals = {
  cost_usd: 0,
  cost_partial: false,
  unpriced_tokens: 0,
  sessions: 0,
  tokens: 0,
  input_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
  output_tokens: 0,
  reasoning_tokens: 0,
  cache_savings_usd: 0,
  fast_cost_usd: 0,
};

function list<T>(value: unknown): T[] {
  return Array.isArray(value) ? (value as T[]) : [];
}

/* Fill the lists and blocks a partial body may lack, so the page never reads
   an undefined field. */
export function normalizeUsage(data: Partial<Usage> | null | undefined): Usage {
  const body = data || {};
  return {
    range: (body.range as UsageRange) || "30d",
    env: (body.env as UsageEnv) || "all",
    source: (body.source as UsageSource) || "all",
    from: Number(body.from) || 0,
    to: Number(body.to) || 0,
    bucket_ms: Number(body.bucket_ms) || 86400000,
    scan: {
      running: Boolean(body.scan?.running),
      files_done: Number(body.scan?.files_done) || 0,
      files_total: Number(body.scan?.files_total) || 0,
      finished_at: Number(body.scan?.finished_at) || 0,
    },
    now: {
      sessions_running: Number(body.now?.sessions_running) || 0,
      sessions_waiting_input: Number(body.now?.sessions_waiting_input) || 0,
    },
    totals: { ...EMPTY_TOTALS, ...(body.totals || {}) },
    cost_by_type: { input: 0, cache_read: 0, cache_write: 0, output: 0, other: 0, ...(body.cost_by_type || {}) },
    sources: list<UsageSourceRow>(body.sources),
    environments: list<UsageEnvRow>(body.environments),
    series: list<UsagePoint>(body.series).map((point) => ({
      start: Number(point.start) || 0,
      sources: point.sources || {},
    })),
    by_model: list<UsageModelRow>(body.by_model),
    by_project: list<UsageProjectRow>(body.by_project),
    by_day: list<UsageDayRow>(body.by_day),
  };
}

/* A custom range sends its first and last day (YYYY-MM-DD, both included). */
export async function getUsage(
  range: UsageRange,
  env: UsageEnv,
  source: UsageSource,
  days?: { from: string; to: string } | null
): Promise<Usage> {
  const custom = range === "custom" && days ? days : null;
  const data = await request<Partial<Usage> | null>(
    "GET",
    "/v1/usage" +
      queryString({
        range,
        from: custom ? custom.from : undefined,
        to: custom ? custom.to : undefined,
        env: env === "all" ? undefined : env,
        source: source === "all" ? undefined : source,
      })
  );
  return normalizeUsage(data);
}
