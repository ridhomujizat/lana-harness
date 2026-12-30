import type { CodingAgents } from "../api/coding-agents";
import type { GoogleAccount, GoogleProduct } from "../api/google";
import type { AgentMemoryDetailResponse, MemoryOverviewResponse, MemoryReviewResponse } from "../api/memory";
import type { MemorySyncStatus, MemoryVersion } from "../api/memory-sync";
import type { RemoteAccess } from "../api/remote";
import type { SessionUsage } from "../api/sessions";

/* Preview data of Settings (Memory, Hooks, Remote access), of Connect ›
   Google, and of the context meter. Every value is invented. */

const NOW = Date.now();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

type Reply = { status: number; body?: unknown };

/* ---------------------------------------------------------------- Google */

function products(granted: string[], state: string, reasons: Record<string, string> = {}): GoogleProduct[] {
  return (
    [
      ["gmail", "Gmail", 14],
      ["drive", "Drive", 9],
      ["docs", "Docs", 6],
      ["sheets", "Sheets", 8],
    ] as const
  ).map(([id, label, tools]) => ({
    id,
    label,
    server: "google-" + id,
    granted: granted.includes(id),
    state: granted.includes(id) ? state : "off",
    tools: granted.includes(id) ? tools : 0,
    ...(reasons[id] ? { reason: reasons[id] } : {}),
  }));
}

const googleAccounts: GoogleAccount[] = [
  {
    alias: "personal",
    email: "owner@example.com",
    state: "linked",
    approval: "ask",
    signing_in: false,
    linked_at: NOW - 9 * DAY,
    products: products(["gmail", "drive", "docs"], "running"),
    calendar: true,
  },
  {
    alias: "studio",
    email: "studio@example.com",
    state: "needs_reauth",
    approval: "auto",
    error: "Google ended this sign-in.",
    signing_in: false,
    linked_at: NOW - 40 * DAY,
    products: products(["gmail", "drive", "docs", "sheets"], "stopped", { sheets: "The Sheets API is turned off for this account." }),
    calendar: false,
  },
];

export function mockGoogle(method: string, parts: string[]): Reply {
  if (parts[4] === "sign-in") return { status: 200, body: { auth_url: "https://accounts.example.com/sign-in" } };
  if (method === "DELETE") return { status: 200, body: { revoked: true } };
  return { status: 200, body: { accounts: googleAccounts } };
}

/* --------------------------------------------------------- coding agents */

const codingAgents: CodingAgents = {
  allowed: true,
  projects: 2,
  agents: [
    { id: "claude", state: "installed", missing: [] },
    { id: "codex", state: "outdated", missing: ["memory"] },
    { id: "agy", state: "none", missing: ["workbench", "memory"] },
  ],
};

export function mockCodingAgents(): Reply {
  return { status: 200, body: codingAgents };
}

/* ---------------------------------------------------------------- memory */

const aboutText = [
  "- Call me May.",
  "- I live in Jakarta and work from 09:00 to 17:00.",
  "- I prefer short answers with the reason first.",
  "- Write code comments in English.",
].join("\n");

const backups = [
  { name: "about-2026-12-20.md", size: 1_420, created_at: NOW - 3 * DAY },
  { name: "about-2026-12-02.md", size: 2_180, created_at: NOW - 21 * DAY },
];

const agentMemories: Record<string, string[]> = {
  lana: ["Keeps the release notes short.", "The nightly build starts at 02:00.", "Asks before it deletes a file."],
  default: ["Uses metric units."],
  researcher: ["Cites at least two sources.", "Saves papers in the research folder."],
};

const overview: MemoryOverviewResponse = {
  about_you: { content: aboutText, characters: aboutText.length, limit: 4_000, version: "mem-1", legacy_delimiters: false },
  agents: Object.entries(agentMemories).map(([name, entries]) => ({
    name,
    display_name: name,
    memory_count: entries.length,
    characters: entries.join("").length,
    limit: 4_000,
  })),
  backups,
};

function agentMemory(name: string): AgentMemoryDetailResponse {
  const entries = agentMemories[name] || [];
  return {
    name,
    display_name: name,
    version: "mem-" + name,
    characters: entries.join("").length,
    limit: 4_000,
    entries: entries.map((content, id) => ({ id, content })),
  };
}

const review: MemoryReviewResponse = {
  version: "mem-1",
  items: [
    { id: "r1", text: "Call me May.", category: "global_profile", proposed_action: "keep", reason: "Every agent needs it.", sensitive: false },
    { id: "r2", text: "The nightly build starts at 02:00.", category: "agent_specific", proposed_action: "move", reason: "Only one agent uses it.", sensitive: false },
    { id: "r3", text: "Remind me about the dentist on Friday.", category: "temporary", proposed_action: "remove", reason: "The date has passed.", sensitive: false },
  ],
  legacy_delimiters: false,
  characters_before: aboutText.length,
  estimated_tokens_before: Math.round(aboutText.length / 4),
  summary: { global_profile: 1, agent_specific: 1, temporary: 1 },
  backups,
};

const SELF = { id: "d_example_self", name: "Studio laptop" };
const PEER = { id: "d_example_linux", name: "Linux laptop" };

const memorySync: MemorySyncStatus = {
  enabled: true,
  self: SELF,
  devices: [{ ...PEER, online: true }],
  projects: [
    {
      id: "website",
      sync: true,
      held: [],
      conflicts: [],
      devices: [{ ...PEER, state: "synced", pending: 0, last_sync: new Date(NOW - 2 * MIN).toISOString(), message: "" }],
    },
    {
      id: "dashboard",
      sync: true,
      held: [{ id: "deploy-key", reason: "credential" }],
      conflicts: [{ id: "chart-colors", description: "Which colors the charts use" }],
      devices: [{ ...PEER, state: "conflict", pending: 1, last_sync: new Date(NOW - 3 * HOUR).toISOString(), message: "1 note has two versions." }],
    },
    { id: "notes", sync: false, held: [], conflicts: [], devices: [] },
  ],
};

const versions: MemoryVersion[] = [
  { revision: "v1", device_name: SELF.name, time: new Date(NOW - 4 * HOUR).toISOString(), deleted: false, current: true, description: "Which colors the charts use", body: "Use blue for this year and grey for last year." },
  { revision: "v2", device_name: PEER.name, time: new Date(NOW - 3 * HOUR).toISOString(), deleted: false, current: false, description: "Which colors the charts use", body: "Use green for this year and grey for last year." },
];

/* Routes /v1/memory*. */
export function mockMemory(method: string, parts: string[]): Reply {
  const part = (index: number): string => decodeURIComponent(parts[index] || "");
  switch (part(2)) {
    case "sync":
      if (part(3) === "conflict") return { status: 200, body: { versions } };
      return { status: 200, body: memorySync };
    case "about":
      return { status: 200, body: { version: "mem-2", characters: aboutText.length, limit: 4_000 } };
    case "agents":
      return { status: 200, body: agentMemory(part(3)) };
    case "promote": {
      const lana = agentMemory("lana");
      return {
        status: 200,
        body: {
          about_version: "mem-2",
          about_content: aboutText,
          about_characters: aboutText.length,
          agent_version: lana.version,
          agent_entries: lana.entries,
          agent_characters: lana.characters,
          already_in_about: false,
        },
      };
    }
    case "review":
      if (part(3) === "preview") {
        return {
          status: 200,
          body: {
            version: "mem-1",
            about_you_after: "Call me May.",
            characters_before: aboutText.length,
            characters_after: 12,
            estimated_tokens_before: 40,
            estimated_tokens_after: 3,
            kept: 1,
            moved: { lana: ["The nightly build starts at 02:00."] },
            removed: 1,
          },
        };
      }
      if (method === "GET") return { status: 200, body: review };
      return { status: 200, body: { version: "mem-2", backup: backups[0]!.name, kept: 1, moved: 1, removed: 1, characters_before: aboutText.length, characters_after: 12 } };
    default:
      return { status: 200, body: overview };
  }
}

/* --------------------------------------------------------- remote access */

const remote: RemoteAccess = {
  config: {
    version: "sha256:9f2c1a7de4b8",
    enabled: true,
    host: "studio-laptop.example.ts.net",
    require_identity: true,
    allowed_logins: ["owner@example.com", "may@example.com"],
    terminal: "confirm",
    confirm_with: "password_or_telegram",
    control_minutes: 15,
    idle_minutes: 60,
    max_age_hours: 24,
    notify_sign_in: true,
  },
  status: {
    installed: true,
    path: "/Applications/Tailscale.app",
    version: "1.92.0",
    running: true,
    dns_name: "studio-laptop.example.ts.net",
    login: "owner@example.com",
    tailnet: "example.com",
    magic_dns: true,
    https_certs: true,
    serving: true,
    serve_other: false,
  },
  url: "https://studio-laptop.example.ts.net",
  checked_at: NOW - MIN,
};

/* Routes /v1/web/remote*. */
export function mockRemote(parts: string[]): Reply {
  if (parts[3] === "open-app") return { status: 204 };
  if (parts[3] === "disable") {
    return { status: 200, body: { ...remote, config: { ...remote.config, enabled: false }, status: { ...remote.status, serving: false }, url: "" } };
  }
  return { status: 200, body: remote };
}

/* --------------------------------------------------------- context meter */

/* GET /v1/sessions/{id}/usage. */
export const sessionUsageFixture: SessionUsage = {
  input_tokens: 412_000,
  output_tokens: 18_600,
  cached_input_tokens: 301_000,
  context_tokens: 86_400,
  context_window: 400_000,
  compact_at: 320_000,
  breakdown: {
    system_tokens: 6_200,
    tool_definitions_tokens: 11_800,
    memory_tokens: 1_400,
    conversation_tokens: 41_000,
    tool_results_tokens: 26_000,
    cache_hit_pct: 73.1,
    uncached_input_tokens: 23_200,
    tool_output_saved_tokens: 9_800,
  },
};
