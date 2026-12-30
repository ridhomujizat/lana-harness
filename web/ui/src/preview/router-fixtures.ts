import type {
  AntigravityStatus,
  ClaudeAccount,
  ClaudeAgentStatus,
  CodexStatus,
  LimitSnapshot,
  ListProvidersResponse,
  ProviderModels,
  ProviderRow,
  ProxyKey,
  RouterCall,
  RouterChoice,
  RouterModel,
  RouterOverview,
  RouterRange,
  RouterUsage,
  UsageStats,
} from "../api/router";

/* Preview data of the Router pages (specs 37, 39, 74, 75, 79, 80, 87): the
   providers with their keys, the subscription accounts, models, calls, usage
   and limits. Every name, address and key name is invented. */

const NOW = Date.now();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const VERSION = "sha256:9f2c1a7de4b8";
const HOME = "/Users/preview";

const at = (offset: number): string => new Date(NOW + offset).toISOString();

/* ------------------------------------------------------------- providers */

const OPENAI_POOL = "openai|https://api.openai.com/v1";

const providerRows: ProviderRow[] = [
  {
    name: "openai",
    kind: "openai",
    base_url: "",
    default_base_url: "https://api.openai.com/v1",
    api_key_env: "OPENAI_API_KEY",
    key_state: "set",
    used_by: ["lana", "default", "combo:smart"],
    models_count: 5,
    priority: 10,
    pool: true,
    pool_group: OPENAI_POOL,
    keys: [
      { name: "OPENAI_API_KEY", present: true, cooling_until: null },
      { name: "OPENAI_API_KEY_2", present: true, cooling_until: at(14 * MIN) },
      { name: "OPENAI_API_KEY_3", present: false, cooling_until: null },
    ],
  },
  {
    name: "openai-backup",
    kind: "openai",
    base_url: "",
    default_base_url: "https://api.openai.com/v1",
    api_key_env: "OPENAI_BACKUP_KEY",
    key_state: "set",
    used_by: [],
    models_count: 5,
    priority: 20,
    pool: true,
    pool_group: OPENAI_POOL,
    keys: [{ name: "OPENAI_BACKUP_KEY", present: true, cooling_until: null }],
  },
  {
    name: "anthropic",
    kind: "anthropic",
    base_url: "",
    default_base_url: "https://api.anthropic.com",
    api_key_env: "ANTHROPIC_API_KEY",
    key_state: "set",
    used_by: ["researcher"],
    models_count: 3,
    keys: [{ name: "ANTHROPIC_API_KEY", present: true, cooling_until: null }],
  },
  {
    name: "deepseek",
    kind: "deepseek",
    base_url: "",
    default_base_url: "https://api.deepseek.com/v1",
    api_key_env: "DEEPSEEK_API_KEY",
    key_state: "missing",
    used_by: ["combo:cheap"],
    models_count: 2,
    keys: [{ name: "DEEPSEEK_API_KEY", present: false, cooling_until: null }],
  },
  {
    name: "openrouter",
    kind: "openrouter",
    base_url: "",
    default_base_url: "https://openrouter.ai/api/v1",
    api_key_env: "OPENROUTER_API_KEY",
    key_state: "set",
    used_by: [],
    models_count: 214,
    disabled: true,
    keys: [{ name: "OPENROUTER_API_KEY", present: true, cooling_until: null }],
  },
  {
    name: "office-gateway",
    kind: "openai_compat",
    base_url: "https://llm.example.com/v1",
    api_key_env: "OFFICE_GATEWAY_KEY",
    key_state: "set",
    used_by: ["combo:cheap"],
    models_count: 2,
    keys: [{ name: "OFFICE_GATEWAY_KEY", present: true, cooling_until: null }],
  },
];

export const providersFixture: ListProvidersResponse = {
  version: VERSION,
  restart_required: false,
  providers: providerRows,
};

/* --------------------------------------------------------- subscriptions */

const noSignIn = { state: "idle" as const, error: "", started_at: null, finished_at: null };

const claudeAccounts: ClaudeAccount[] = [
  {
    name: "claude-code",
    builtin: true,
    config_dir: "",
    binary: "/usr/local/bin/claude",
    version: "2.1.360",
    version_ok: true,
    logged_in: true,
    email: "owner@example.com",
    plan: "max",
    auth_method: "oauth",
    error: "",
    running: 1,
    queued: 0,
    login_command: "claude",
    windows: [
      { type: "five_hour", status: "allowed", utilization: 0.42, resets_at: at(2 * HOUR + 10 * MIN), source: "usage_probe" },
      { type: "seven_day", status: "allowed", utilization: 0.68, resets_at: at(3 * DAY), source: "usage_probe" },
      { type: "seven_day_opus", label: "Weekly · Opus", status: "allowed", utilization: 0.21, resets_at: at(3 * DAY), source: "usage_probe" },
    ],
    agents: ["lana"],
    combos: ["smart"],
    label: "",
    display_name: "owner@example.com",
    sign_in: noSignIn,
    priority: 10,
    pool: true,
    cooling_until: null,
  },
  {
    name: "claude-2",
    builtin: false,
    config_dir: HOME + "/.lana/claude/claude-2",
    binary: "/usr/local/bin/claude",
    version: "2.1.360",
    version_ok: true,
    logged_in: true,
    email: "studio@example.com",
    plan: "pro",
    auth_method: "oauth",
    error: "",
    running: 0,
    queued: 0,
    login_command: "CLAUDE_CONFIG_DIR=" + HOME + "/.lana/claude/claude-2 claude",
    windows: [
      { type: "five_hour", status: "rejected", utilization: 0.97, resets_at: at(38 * MIN), source: "usage_probe" },
      { type: "seven_day", status: "allowed", utilization: 0.54, resets_at: at(5 * DAY), source: "usage_probe" },
    ],
    agents: [],
    combos: [],
    label: "Studio",
    display_name: "Studio",
    sign_in: noSignIn,
    priority: 20,
    pool: true,
    cooling_until: at(38 * MIN),
  },
];

export const claudeAgentFixture: ClaudeAgentStatus = {
  configured_agents: ["lana", "combo:smart"],
  binary: "/usr/local/bin/claude",
  version: "2.1.360",
  version_ok: true,
  logged_in: true,
  auth_method: "oauth",
  error: "",
  running: 1,
  queued: 0,
  max_concurrent: 2,
  accounts: claudeAccounts,
  pool_warning: false,
};

const antigravityFixture: AntigravityStatus = {
  installed: true,
  binary: "/usr/local/bin/agy",
  version: "1.6.2",
  version_ok: true,
  min_version: "1.5.17",
  accounts: [
    {
      name: "antigravity",
      builtin: true,
      label: "",
      display_name: "owner@example.com",
      email: "owner@example.com",
      home: HOME,
      binary: "/usr/local/bin/agy",
      disabled: false,
      allow_scheduled: true,
      signed_in: true,
      error: "",
      tier: "Pro",
      models_count: 6,
      running: 0,
      queued: 0,
      windows: [
        { group: "Gemini", type: "5h", remaining: 0.76, resets_at: at(3 * HOUR) },
        { group: "Gemini", type: "weekly", remaining: 0.38, resets_at: at(4 * DAY) },
        { group: "Claude", type: "weekly", remaining: 0.09, resets_at: at(4 * DAY) },
      ],
      windows_updated_at: at(-6 * MIN),
      windows_error: "",
      usage_24h: { calls: 34, input_tokens: 812_000, output_tokens: 41_200 },
      agents: [],
      combos: [],
      sign_in: { state: "idle", url: "", error: "", started_at: null, finished_at: null },
      priority: 10,
      pool: true,
      cooling_until: null,
    },
  ],
  pool_warning: false,
};

const codexFixture: CodexStatus = {
  installed: true,
  accounts: [
    {
      name: "codex",
      label: "",
      home: "",
      builtin: true,
      signed_in: true,
      email: "owner@example.com",
      plan: "plus",
      priority: 10,
      disabled: false,
      pool: true,
      windows: [
        { label: "5h", used_percent: 31, resets_at: at(90 * MIN) },
        { label: "Weekly", used_percent: 57, resets_at: at(2 * DAY) },
      ],
      error: "",
    },
    {
      name: "codex-2",
      label: "Team",
      home: HOME + "/.lana/codex/codex-2",
      builtin: false,
      signed_in: false,
      email: "",
      plan: "",
      priority: 20,
      disabled: false,
      pool: true,
      windows: [],
      error: "",
    },
  ],
};

/* --------------------------------------------------- models and overview */

function model(
  provider: string,
  id: string,
  name: string,
  context: number,
  price: [number, number, number] | null,
  extra: Partial<RouterModel> = {}
): RouterModel {
  return {
    id,
    address: provider + "/" + id,
    name,
    context_window: context,
    max_output: 64_000,
    vision: true,
    thinking: true,
    price: price ? { input: price[0], cached_input: price[1], output: price[2] } : null,
    source: "provider",
    ...extra,
  };
}

const EFFORTS = { efforts: ["low", "medium", "high"], default_effort: "medium" };

const openaiModels = (provider: string): RouterModel[] => [
  model(provider, "gpt-5", "GPT-5", 400_000, [1.25, 0.125, 10], { ...EFFORTS, used_by: { agents: ["lana"], combos: ["smart"] } }),
  model(provider, "gpt-5-mini", "GPT-5 mini", 400_000, [0.25, 0.025, 2], { ...EFFORTS, used_by: { agents: ["default"] } }),
  model(provider, "gpt-5-nano", "GPT-5 nano", 400_000, [0.05, 0.005, 0.4], EFFORTS),
  model(provider, "gpt-4.1", "GPT-4.1", 1_000_000, [2, 0.5, 8], { thinking: false }),
  model(provider, "text-embedding-3-small", "Embedding 3 small", 8_191, null, { max_output: 0, vision: false, thinking: false }),
];

const modelsByProvider: Record<string, RouterModel[]> = {
  openai: openaiModels("openai"),
  "openai-backup": openaiModels("openai-backup"),
  anthropic: [
    model("anthropic", "claude-opus-4-8", "Claude Opus 4.8", 200_000, [5, 0.5, 25], EFFORTS),
    model("anthropic", "claude-sonnet-4-5", "Claude Sonnet 4.5", 200_000, [3, 0.3, 15], { ...EFFORTS, used_by: { agents: ["researcher"] } }),
    model("anthropic", "claude-haiku-4-5", "Claude Haiku 4.5", 200_000, [1, 0.1, 5]),
  ],
  deepseek: [
    model("deepseek", "deepseek-chat", "DeepSeek Chat", 128_000, [0.27, 0.07, 1.1], { vision: false, used_by: { combos: ["cheap"] } }),
    model("deepseek", "deepseek-reasoner", "DeepSeek Reasoner", 128_000, [0.55, 0.14, 2.19], { vision: false }),
  ],
  "claude-code": [
    model("claude-code", "opus", "Opus", 200_000, null, { efforts: ["low", "medium", "high", "max"], default_effort: "high", used_by: { combos: ["smart"] } }),
    model("claude-code", "sonnet", "Sonnet", 200_000, null, EFFORTS),
    model("claude-code", "haiku", "Haiku", 200_000, null),
    model("claude-code", "claude-opus-4-1", "claude-opus-4-1", 200_000, null, { source: "custom" }),
  ],
  "office-gateway": [
    model("office-gateway", "small-chat", "Small chat", 32_000, null, { vision: false, thinking: false, used_by: { combos: ["cheap"] } }),
    model("office-gateway", "large-chat", "Large chat", 128_000, null, { vision: false }),
  ],
};

function providerModels(provider: string): ProviderModels {
  return {
    provider,
    fetched_at: at(-2 * HOUR),
    fetch_error: "",
    models: modelsByProvider[provider] || [],
  };
}

const choices: RouterChoice[] = [
  { value: "smart", label: "smart", group: "Combos" },
  { value: "cheap", label: "cheap", group: "Combos" },
  { value: "claude-code/opus", label: "Opus", group: "claude-code", efforts: ["low", "medium", "high", "max"], default_effort: "high" },
  { value: "claude-code/sonnet", label: "Sonnet", group: "claude-code", efforts: ["low", "medium", "high"], default_effort: "medium" },
  ...["openai", "anthropic", "deepseek", "office-gateway"].flatMap((name) =>
    (modelsByProvider[name] || [])
      .filter((entry) => entry.max_output > 0)
      .map((entry): RouterChoice => ({
        value: entry.address,
        label: entry.name,
        group: name,
        efforts: entry.efforts,
        default_effort: entry.default_effort,
      }))
  ),
];

const routerFixture: RouterOverview = {
  version: VERSION,
  providers: providerRows.map(({ name, kind, base_url, key_state, used_by, disabled }) => ({
    name,
    kind,
    base_url,
    key_state,
    used_by,
    disabled,
  })),
  combos: [
    {
      name: "smart",
      description: "Best answer first, then the next plan that has quota.",
      models: ["claude-code/opus", "openai/gpt-5", "anthropic/claude-sonnet-4-5"],
      used_by: ["lana"],
    },
    {
      name: "cheap",
      description: "Summaries, titles and other small work.",
      models: ["deepseek/deepseek-chat", "office-gateway/small-chat"],
      used_by: ["default"],
    },
  ],
  cooling: [{ target: "claude-2", until: at(38 * MIN) }],
  proxy: { enabled: true, base_url: "http://127.0.0.1:18300/router/v1" },
  choices,
};

/* ----------------------------------------------------------------- usage */

function stats(calls: number, errors: number, input: number, output: number, cost: number | null): UsageStats {
  return {
    calls,
    errors,
    input_tokens: input,
    output_tokens: output,
    cached_tokens: Math.round(input * 0.62),
    cost_usd: cost,
    cost_partial: cost === null,
    ttft_p50_ms: 640,
    ttft_p95_ms: 2_180,
  };
}

function usage(range: RouterRange): RouterUsage {
  const hourly = range === "24h";
  const points = hourly ? 24 : range === "7d" ? 7 : 30;
  const step = hourly ? HOUR : DAY;
  const scale = hourly ? 1 : range === "7d" ? 6 : 24;
  return {
    range,
    totals: stats(318 * scale, 9 * scale, 4_820_000 * scale, 268_000 * scale, 7.84 * scale),
    series: Array.from({ length: points }, (_, i) => {
      const wave = 0.35 + 0.65 * Math.abs(Math.sin((i + 2) / 3.4));
      const size = hourly ? 1 : 20;
      return {
        t: at(-(points - 1 - i) * step),
        calls: Math.round(20 * wave * size),
        errors: i % 7 === 3 ? 2 : 0,
        input_tokens: Math.round(310_000 * wave * size),
        output_tokens: Math.round(17_000 * wave * size),
        cached_tokens: Math.round(190_000 * wave * size),
        cost_usd: Number((0.5 * wave * size).toFixed(2)),
      };
    }),
    by_provider: [
      { provider: "claude-code", ...stats(142 * scale, 2 * scale, 2_900_000 * scale, 151_000 * scale, 4.12 * scale) },
      { provider: "openai", ...stats(121 * scale, 5 * scale, 1_420_000 * scale, 88_000 * scale, 2.94 * scale) },
      { provider: "anthropic", ...stats(38 * scale, 1 * scale, 420_000 * scale, 24_000 * scale, 0.78 * scale) },
      { provider: "office-gateway", ...stats(17 * scale, 1 * scale, 80_000 * scale, 5_000 * scale, null) },
    ],
    by_model: [
      { address: "claude-code/opus", provider: "claude-code", model: "opus", ...stats(142 * scale, 2 * scale, 2_900_000 * scale, 151_000 * scale, 4.12 * scale) },
      { address: "openai/gpt-5", provider: "openai", model: "gpt-5", ...stats(64 * scale, 3 * scale, 1_080_000 * scale, 61_000 * scale, 2.31 * scale) },
      { address: "openai/gpt-5-mini", provider: "openai", model: "gpt-5-mini", ...stats(57 * scale, 2 * scale, 340_000 * scale, 27_000 * scale, 0.63 * scale) },
      { address: "anthropic/claude-sonnet-4-5", provider: "anthropic", model: "claude-sonnet-4-5", ...stats(38 * scale, 1 * scale, 420_000 * scale, 24_000 * scale, 0.78 * scale) },
      { address: "office-gateway/small-chat", provider: "office-gateway", model: "small-chat", ...stats(17 * scale, 1 * scale, 80_000 * scale, 5_000 * scale, null) },
    ],
    by_source: [
      { source: "turn", calls: 201 * scale, errors: 6 * scale, cost_usd: 6.12 * scale },
      { source: "workflow", calls: 54 * scale, errors: 2 * scale, cost_usd: 1.04 * scale },
      { source: "knowledge", calls: 38 * scale, errors: 1 * scale, cost_usd: 0.52 * scale },
      { source: "title", calls: 25 * scale, errors: 0, cost_usd: null, cost_partial: true },
    ],
  };
}

/* ----------------------------------------------------------------- calls */

const callSeeds: [string, string, string, string, string, string, string][] = [
  /* source, agent, requested, provider, model, outcome, error */
  ["turn", "lana", "smart", "claude-code", "opus", "ok", ""],
  ["turn", "lana", "smart", "claude-2", "opus", "rate_limit", "The 5-hour window is used up."],
  ["title", "default", "cheap", "office-gateway", "small-chat", "ok", ""],
  ["knowledge", "lana", "openai/gpt-5-mini", "openai", "gpt-5-mini", "ok", ""],
  ["turn", "researcher", "anthropic/claude-sonnet-4-5", "anthropic", "claude-sonnet-4-5", "ok", ""],
  ["workflow", "default", "openai/gpt-5-mini", "openai", "gpt-5-mini", "timeout", "No answer within 60 s."],
  ["workflow", "default", "openai/gpt-5-mini", "openai", "gpt-5-mini", "ok", ""],
  ["proxy", "", "smart", "openai", "gpt-5", "ok", ""],
  ["title", "lana", "cheap", "deepseek", "deepseek-chat", "auth", "DEEPSEEK_API_KEY is not set."],
  ["compaction", "lana", "openai/gpt-5", "openai", "gpt-5", "ok", ""],
];

const calls: RouterCall[] = Array.from({ length: 30 }, (_, i) => {
  const [source, agent, requested, provider, name, outcome, error] = callSeeds[i % callSeeds.length]!;
  const ok = outcome === "ok";
  const input = ok ? 8_400 + ((i * 3_137) % 42_000) : 0;
  return {
    id: 4_210 - i,
    at: at(-(i * 7 + 2) * MIN),
    source,
    agent,
    session_id: source === "turn" ? "sess-lana-tools" : "",
    requested,
    provider,
    model: name,
    attempt: outcome === "timeout" ? 2 : 1,
    outcome,
    input_tokens: input,
    output_tokens: ok ? 320 + ((i * 97) % 1_900) : 0,
    cached_tokens: Math.round(input * 0.6),
    cost_usd: !ok || provider === "office-gateway" ? null : Number((input * 0.0000031).toFixed(4)),
    ttft_ms: ok ? 420 + ((i * 131) % 1_600) : 0,
    duration_ms: ok ? 2_400 + ((i * 977) % 14_000) : 60_000,
    error,
  };
});

function callsPage(url: URL): { calls: RouterCall[]; next_before: number } {
  const provider = url.searchParams.get("provider");
  const status = url.searchParams.get("status");
  const source = url.searchParams.get("source");
  const before = Number(url.searchParams.get("before")) || Infinity;
  const limit = Number(url.searchParams.get("limit")) || 50;
  const rows = calls.filter(
    (call) =>
      call.id < before &&
      (!provider || call.provider === provider) &&
      (!source || call.source === source) &&
      (!status || (status === "ok") === (call.outcome === "ok"))
  );
  const page = rows.slice(0, limit);
  return { calls: page, next_before: rows.length > limit ? page[page.length - 1]!.id : 0 };
}

/* ---------------------------------------------------------------- limits */

const limits: LimitSnapshot[] = [
  ...claudeAccounts.map((account) => ({
    provider: account.name,
    kind: "claude-code",
    updated_at: at(-4 * MIN),
    windows: account.windows,
    plan: { name: account.plan === "max" ? "Max" : "Pro", status: "active" },
  })),
  {
    provider: "openai",
    kind: "openai",
    updated_at: at(-9 * MIN),
    rate: {
      requests: { limit: 10_000, remaining: 9_412, reset_at: at(40_000) },
      tokens: { limit: 2_000_000, remaining: 612_000, reset_at: at(40_000) },
    },
  },
  {
    provider: "openrouter",
    kind: "openrouter",
    updated_at: at(-22 * MIN),
    credit: { limit_usd: 50, used_usd: 41.36, remaining_usd: 8.64 },
  },
  {
    provider: "deepseek",
    kind: "deepseek",
    updated_at: at(-HOUR),
    balance: { currency: "USD", total: 12.4, granted: 2, topped_up: 10.4 },
  },
];

const proxyKeys: ProxyKey[] = [
  { id: "key_1", name: "Editor", prefix: "lana_ed", created_at: at(-20 * DAY), last_used_at: at(-12 * MIN) },
  { id: "key_2", name: "Nightly script", prefix: "lana_ni", created_at: at(-6 * DAY), last_used_at: null },
];

/* ---------------------------------------------------------------- routes */

const write = { version: VERSION, restart_required: false };

/* Routes /v1/router*. */
export function mockRouter(method: string, parts: string[], url: URL): { status: number; body?: unknown } {
  const part = (index: number): string => decodeURIComponent(parts[index] || "");
  const isGet = method === "GET";
  switch (part(2)) {
    case "":
      return { status: 200, body: routerFixture };
    case "claude-agent":
      return { status: 200, body: claudeAgentFixture };
    case "claude-code":
      if (part(3) === "models") return { status: 200, body: { models: [], ...write } };
      if (part(5) === "sign-in") return { status: 200, body: noSignIn };
      if (part(5) === "sign-out") return { status: 200, body: { ...claudeAccounts[1], logged_in: false } };
      return { status: 200, body: { name: "claude-3", label: "", config_dir: HOME + "/.lana/claude/claude-3", login_command: "", sign_in: noSignIn, ...write } };
    case "antigravity":
      if (isGet && !part(3)) return { status: 200, body: antigravityFixture };
      return { status: 200, body: { name: "agy-2", home: "", label: "", state: "idle", ...write } };
    case "codex":
      if (isGet && !part(3)) return { status: 200, body: codexFixture };
      if (part(5) === "sign-in") return { status: 200, body: { state: "idle", url: "", code: "", error: "" } };
      return { status: 200, body: { ...codexFixture.accounts[1], ...write } };
    case "models": {
      const provider = url.searchParams.get("provider");
      return {
        status: 200,
        body: provider ? providerModels(provider) : { providers: Object.keys(modelsByProvider).map(providerModels) },
      };
    }
    case "test":
      return { status: 200, body: { ok: true, latency_ms: 412 } };
    case "usage": {
      const range = url.searchParams.get("range");
      return { status: 200, body: usage(range === "7d" || range === "30d" ? range : "24h") };
    }
    case "calls":
      return { status: 200, body: callsPage(url) };
    case "limits":
      return { status: 200, body: { limits } };
    case "keys":
      if (isGet) return { status: 200, body: { keys: proxyKeys } };
      if (method === "DELETE") return { status: 204 };
      return { status: 200, body: { id: "key_3", name: "New key", prefix: "lana_ex", key: "lana_example-only" } };
    case "pool-order":
      return { status: 200, body: { pool: [], ...write } };
    default:
      return { status: 200, body: write };
  }
}
