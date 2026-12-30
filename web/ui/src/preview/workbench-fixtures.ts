import type {
  AgentHookState,
  NewSpaceSettings,
  WorkbenchClaudeAccount,
  WorkbenchCore,
  WorkbenchDropsRetention,
  WorkbenchFolderList,
  WorkbenchRecentFolders,
  WorkbenchRestore,
  WorkbenchSession,
} from "../api/workbench";
import type { ChatCommand, ChatItem, ChatPickerModel, ChatUpdate } from "../api/workbench-chat";
import type {
  FolderEntry,
  GitDiff,
  GitDiffLine,
  GitFileContent,
  GitInfo,
  GitRootSummary,
  GitSettings,
  GitStatus,
  GitTreeEntry,
  GitWorktree,
  GitWorktreeList,
} from "../api/workbench-git";
import type { WbLayout } from "../views/workbench-model";

/* Preview data of the Workbench (specs 55 to 91): three spaces with terminal
   and agent chat panes, plus one small repo that answers every git and file
   route, so the Files, Changes and Worktrees panels and the Files tab of a
   project have content. mock-socket.ts replays the terminal text below. */

const NOW = Date.now();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const HOME = "/Users/preview";
const SITE = HOME + "/Projects/Website";
const DASH = HOME + "/Projects/Dashboard";
const NOTES = HOME + "/Documents/notes";

const at = (offset: number): string => new Date(NOW + offset).toISOString();

/* -------------------------------------------------------------- sessions */

function session(id: string, dir: string, extra: Partial<WorkbenchSession> = {}): WorkbenchSession {
  return {
    id,
    title: "",
    command: ["/bin/zsh", "-l"],
    dir,
    cwd: dir,
    pid: 4000 + id.length,
    created: at(-3 * HOUR),
    cols: 90,
    rows: 34,
    program: "zsh",
    state: "idle",
    exit_code: 0,
    needs_you: false,
    last_output: at(-4 * MIN),
    attached: 1,
    ...extra,
  };
}

const sessions: WorkbenchSession[] = [
  session("wb-site-claude", SITE, {
    title: "Fix the sign-up form",
    program: "claude",
    agent: "claude",
    agent_state: "blocked",
    needs_you: true,
    last_output: at(-MIN),
    account_switch: "ready",
    conversation_agent: "claude",
    conversation_id: "conv-site-1",
  }),
  session("wb-site-shell", SITE),
  session("wb-site-server", SITE, { title: "npm run dev", program: "node", state: "working", last_output: at(-5_000) }),
  session("wb-dash-codex", DASH, {
    program: "codex",
    agent: "codex",
    agent_state: "working",
    agent_title: "Chart legend overlaps",
    state: "working",
    last_output: at(-2_000),
    account_switch: "ready",
    conversation_agent: "codex",
    conversation_id: "conv-dash-1",
  }),
  session("wb-dash-shell", DASH),
  session("wb-notes-agy", NOTES, {
    program: "agy",
    agent: "agy",
    agent_state: "idle",
    agent_title: "Weekly summary",
    account_switch: "ready",
    conversation_agent: "agy",
    conversation_id: "conv-notes-1",
    last_output: at(-2 * HOUR),
  }),
];

const pane = (id: string) => ({ type: "pane" as const, session: id });

let layout: WbLayout = {
  version: 1,
  grouping: "space",
  activeSpace: "sp_site",
  spaces: [
    {
      id: "sp_site",
      name: "Website",
      color: "#5B7BE0",
      dir: SITE,
      auto: false,
      icon: "globe",
      activeTab: "tb_site_1",
      tabs: [
        {
          id: "tb_site_1",
          focus: "wb-site-claude",
          root: {
            type: "split",
            dir: "row",
            children: [pane("wb-site-claude"), pane("wb-site-shell")],
            sizes: [0.56, 0.44],
          },
        },
        { id: "tb_site_2", title: "Dev server", focus: "wb-site-server", root: pane("wb-site-server") },
      ],
    },
    {
      id: "sp_dash",
      name: "Dashboard",
      color: "#D9824B",
      dir: DASH,
      auto: false,
      activeTab: "tb_dash_1",
      tabs: [
        {
          id: "tb_dash_1",
          focus: "wb-dash-codex",
          root: { type: "split", dir: "col", children: [pane("wb-dash-codex"), pane("wb-dash-shell")], sizes: [0.65, 0.35] },
        },
      ],
    },
    {
      id: "sp_notes",
      name: "Notes",
      color: "#3F8F3F",
      dir: NOTES,
      auto: false,
      activeTab: "tb_notes_1",
      tabs: [{ id: "tb_notes_1", focus: "wb-notes-agy", root: pane("wb-notes-agy") }],
    },
  ],
};

/* -------------------------------------------------------------- terminal */

const ESC = "\x1b[";
const dim = (text: string) => ESC + "2m" + text + ESC + "0m";
const tint = (color: number, text: string) => ESC + color + "m" + text + ESC + "0m";
const prompt = (folder: string, branch: string) => tint(34, folder) + " " + tint(35, branch) + " " + tint(32, "❯") + " ";

const terminalText: Record<string, string[]> = {
  "wb-site-shell": [
    prompt("Website", "main") + "git status --short",
    " " + tint(31, "M") + " src/signup.ts",
    " " + tint(31, "M") + " docs/forms.md",
    tint(31, "??") + " src/validate.ts",
    prompt("Website", "main") + "npm test",
    "",
    "> website@1.4.0 test",
    "> vitest run",
    "",
    " " + tint(32, "✓") + " tests/validate.test.ts " + dim("(6 tests)") + " 12ms",
    " " + tint(32, "✓") + " tests/signup.test.ts " + dim("(9 tests)") + " 48ms",
    " " + tint(31, "✗") + " tests/form.test.ts " + dim("(4 tests | 1 failed)") + " 31ms",
    "   " + tint(31, "→ expected the button to be enabled"),
    "",
    " Test Files  " + tint(31, "1 failed") + " | " + tint(32, "2 passed") + " (3)",
    "      Tests  " + tint(31, "1 failed") + " | " + tint(32, "18 passed") + " (19)",
    "",
    prompt("Website", "main"),
  ],
  "wb-site-server": [
    "  " + tint(32, "VITE") + " ready in 214 ms",
    "",
    "  " + tint(32, "➜") + "  Local:   http://localhost:5173/",
    "  " + tint(32, "➜") + "  Network: use --host to expose",
    dim("10:42:07") + " page reload src/signup.ts",
  ],
  "wb-dash-shell": [
    prompt("Dashboard", "fix/legend") + "git log --oneline -3",
    tint(33, "4be19c2") + " fix: keep the legend inside the chart",
    tint(33, "91aa0d7") + " feat: add the weekly chart",
    tint(33, "0c3f5e1") + " chore: update the packages",
    prompt("Dashboard", "fix/legend"),
  ],
};

/* What a pane shows on attach: a size marker, the text, the end marker
   (views/workbench-replay.ts). */
export function terminalReplay(id: string): string {
  const lines = terminalText[id] || [prompt("~", "main")];
  return "\x1b]7701;90;34\x07" + lines.join("\r\n") + "\x1b]7702\x07";
}

/* ------------------------------------------------------------ chat panes */

const tool = (
  id: string,
  name: string,
  offset: number,
  summary: ChatItem["summary"],
  extra: Partial<ChatItem> = {}
): ChatItem => ({ id, kind: "tool", at: at(offset), name, tool_use_id: "use-" + id, status: "done", summary, ...extra });

const claudeItems: ChatItem[] = [
  { id: "c1", kind: "user", at: at(-14 * MIN), text: "The sign-up button stays disabled after a valid email. Find out why and fix it." },
  { id: "c2", kind: "turn_start", at: at(-14 * MIN) },
  { id: "c3", kind: "thinking", at: at(-14 * MIN + 4_000), text: "The button reads form.valid. I will look at where that is set." },
  tool("c4", "Read", -13 * MIN, { verb: "Read", target: "src/signup.ts", meta: "84 lines" }, {
    input: { file_path: SITE + "/src/signup.ts" },
    result: { text: "export function signUp(form) {\n  return form.valid;\n}", lines: 84, truncated: false, is_error: false },
  }),
  tool("c5", "Grep", -13 * MIN + 6_000, { verb: "Searched", target: "form.valid", meta: "3 files" }, {
    input: { pattern: "form.valid" },
    result: { text: "src/signup.ts:12\nsrc/form.ts:40\ntests/form.test.ts:18", lines: 3, truncated: false, is_error: false },
  }),
  {
    id: "c6",
    kind: "assistant",
    at: at(-12 * MIN),
    model: "claude-opus-4-8",
    text: "The form checks the email only on `blur`, so a pasted address never sets `form.valid`.\n\n**The fix**\n\n1. Check the address on every `input` event.\n2. Trim spaces before the check.\n3. Add a test for a pasted address.",
  },
  tool("c7", "Edit", -11 * MIN, { verb: "Edited", target: "src/signup.ts", meta: "+4 −1" }, {
    input: { file_path: SITE + "/src/signup.ts" },
    diff: {
      old: "  email.addEventListener(\"blur\", check);",
      new: "  email.addEventListener(\"input\", check);\n  email.addEventListener(\"blur\", check);\n\n  check();",
    },
    result: { text: "The file was updated.", lines: 1, truncated: false, is_error: false },
  }),
  { id: "c8", kind: "assistant", at: at(-10 * MIN), model: "claude-opus-4-8", text: "The form now reacts while you type. I would like to run the tests to confirm it." },
  tool("c9", "Bash", -MIN, { verb: "Run", target: "npm test" }, {
    status: "running",
    input: { command: "npm test", description: "Run the test suite" },
  }),
];

const codexItems: ChatItem[] = [
  { id: "x1", kind: "user", at: at(-6 * MIN), text: "The legend covers the last bar on small screens." },
  { id: "x2", kind: "turn_start", at: at(-6 * MIN) },
  tool("x3", "Read", -5 * MIN, { verb: "Read", target: "src/chart.ts" }, {
    result: { text: "export const legend = { position: \"right\" };", lines: 61, truncated: false, is_error: false },
  }),
  { id: "x4", kind: "commentary", at: at(-4 * MIN), text: "The legend has a fixed place on the right. I am moving it below the chart under 600 px." },
  tool("x5", "Edit", -3 * MIN, { verb: "Edited", target: "src/chart.ts", meta: "+6 −2" }, {
    diff: { old: "position: \"right\"", new: "position: narrow ? \"bottom\" : \"right\"" },
  }),
];

const agyItems: ChatItem[] = [
  { id: "g1", kind: "user", at: at(-2 * HOUR - 3 * MIN), text: "Summarize this week's notes in five lines." },
  { id: "g2", kind: "turn_start", at: at(-2 * HOUR - 3 * MIN) },
  {
    id: "g3",
    kind: "assistant",
    at: at(-2 * HOUR),
    text: "- The sign-up page goes live on Friday.\n- The dashboard gets a weekly chart.\n- Two suppliers sent a new price.\n- The team moves the review to Tuesday.\n- The backup runs every night at 02:00.",
  },
  { id: "g4", kind: "turn_end", at: at(-2 * HOUR), duration_ms: 21_000, output_tokens: 312 },
];

const meta = (model: string, effort: string, used: number, version: string): ChatUpdate["meta"] => ({
  model,
  effort,
  mode: "default",
  context: { used, window: 200_000, cache_read: Math.round(used * 0.8), input: 2_100, output: 940 },
  unknown_lines: 0,
  version,
  tasks: [],
});

const conversation = (id: string, dir: string) => ({ id, path: dir + "/.conversation.jsonl", started: at(-3 * HOUR) });

const chats: Record<string, ChatUpdate> = {
  "wb-site-claude": {
    available: true,
    agent: "claude",
    conversation: conversation("conv-site-1", SITE),
    reset: true,
    items: claudeItems,
    meta: meta("claude-opus-4-8", "high", 74_000, "2.1.360"),
    live: {
      state: "blocked",
      status: "",
      mode: "default",
      input_empty: true,
      dialog: {
        kind: "permission",
        title: "Bash command",
        lines: ["npm test", "Run the test suite"],
        options: [
          { key: "1", label: "Yes", selected: true },
          { key: "2", label: "Yes, and don't ask again for npm test in this project", selected: false },
          { key: "3", label: "No, and tell Claude what to do differently", selected: false },
        ],
      },
    },
  },
  "wb-dash-codex": {
    available: true,
    agent: "codex",
    conversation: conversation("conv-dash-1", DASH),
    reset: true,
    items: codexItems,
    meta: {
      ...meta("gpt-5-codex", "medium", 38_000, "0.180.0")!,
      tasks: [
        { id: "bg-1", kind: "shell", title: "npm test", status: "completed", started: at(-9 * MIN), ended: at(-8 * MIN) },
        { id: "bg-2", kind: "shell", title: "npm run dev -- --port 4100", status: "running", started: at(-6 * MIN) },
        { id: "bg-3", kind: "agent", agent_type: "explorer", title: "Find every chart that reads the weekly totals", status: "running", started: at(-2 * MIN) },
        { id: "bg-4", kind: "agent", agent_type: "reviewer", title: "Check the empty state of the chart", status: "completed", summary: "The empty state is missing on the phone.", started: at(-5 * MIN), ended: at(-3 * MIN) },
      ],
    },
    live: { state: "working", status: "Working (42s)", mode: "default", input_empty: true, dialog: null },
  },
  "wb-notes-agy": {
    available: true,
    agent: "agy",
    conversation: conversation("conv-notes-1", NOTES),
    reset: true,
    items: agyItems,
    meta: meta("gemini-3-pro-high", "high", 12_000, "1.6.2"),
    live: { state: "idle", status: "", mode: "default", model: "Gemini 3 Pro", input_empty: true, dialog: null },
  },
};

export function chatSnapshot(id: string): ChatUpdate {
  return chats[id] || { available: false, reason: "no_agent" };
}

const chatCommandList: ChatCommand[] = [
  { name: "/clear", description: "Start a new conversation", source: "builtin" },
  { name: "/compact", description: "Shorten the conversation", source: "builtin" },
  { name: "/review", description: "Review the current changes", source: "builtin" },
];

const pickerModels: ChatPickerModel[] = [
  { label: "Gemini 3 Pro", current: true, efforts: ["low", "high"], effort: "high" },
  { label: "Gemini 3 Flash", current: false, efforts: ["low", "high"], effort: "low" },
];

/* --------------------------------------------------------------- git repo */

const files: Record<string, string> = {
  "README.md": "# Website\n\nThe public site and its sign-up form.\n\n## Start\n\n```sh\nnpm install\nnpm run dev\n```\n",
  "AGENTS.md": "# Rules\n\n- Keep the form usable without a mouse.\n- Run `npm test` before you finish.\n",
  "package.json": '{\n  "name": "website",\n  "version": "1.4.0",\n  "scripts": { "dev": "vite", "test": "vitest run" }\n}\n',
  "src/signup.ts":
    'import { validEmail } from "./validate";\n\nexport function watchEmail(email: HTMLInputElement, button: HTMLButtonElement) {\n  const check = () => {\n    button.disabled = !validEmail(email.value);\n  };\n  email.addEventListener("input", check);\n  email.addEventListener("blur", check);\n\n  check();\n}\n',
  "src/validate.ts": 'export function validEmail(value: string): boolean {\n  return /^\\S+@\\S+\\.\\S+$/.test(value.trim());\n}\n',
  "src/form.ts": "export interface Form {\n  valid: boolean;\n}\n",
  "docs/forms.md": "# Forms\n\nThe form checks the address while the visitor types.\n",
  "tests/signup.test.ts": 'import { expect, it } from "vitest";\n\nit("enables the button", () => {\n  expect(true).toBe(true);\n});\n',
};

const languages: Record<string, string> = { ts: "typescript", md: "markdown", json: "json" };

const changed: GitStatus["files"] = [
  { path: "src/signup.ts", status: "M", add: 4, del: 1, binary: false },
  { path: "docs/forms.md", status: "M", add: 1, del: 1, binary: false },
  { path: "src/validate.ts", status: "U", add: 3, del: 0, binary: false },
  { path: "src/old-form.ts", status: "D", add: 0, del: 42, binary: false },
];

function tree(dir: string): GitTreeEntry[] {
  const base = dir ? dir.replace(/\/+$/, "") + "/" : "";
  const seen = new Map<string, GitTreeEntry>();
  for (const [path, text] of Object.entries(files)) {
    if (!path.startsWith(base)) continue;
    const [name = "", ...rest] = path.slice(base.length).split("/");
    const full = base + name;
    if (rest.length) {
      seen.set(name, { name, kind: "dir", ignored: false, changed: changed.some((file) => file.path.startsWith(full + "/")) });
    } else {
      seen.set(name, { name, kind: "file", ignored: false, size: text.length, status: changed.find((file) => file.path === full)?.status });
    }
  }
  if (!base) seen.set("node_modules", { name: "node_modules", kind: "dir", ignored: true });
  return [...seen.values()].sort((a, b) => (a.kind === b.kind ? a.name.localeCompare(b.name) : a.kind === "dir" ? -1 : 1));
}

function fileContent(path: string): GitFileContent {
  const key = Object.keys(files).find((name) => path === name || path.endsWith("/" + name)) || "README.md";
  const text = files[key]!;
  return {
    path,
    kind: "text",
    size: text.length,
    lines: text.split("\n").length - 1,
    language: languages[key.split(".").pop() || ""] || "",
    text,
  };
}

function gitInfo(dir: string): GitInfo {
  const branch = dir.startsWith(DASH) ? "fix/legend" : "main";
  return { repo: dir, worktree: dir, branch, short: branch, head: "4be19c2", color: "#5B7BE0", detached: false, main: true };
}

function gitStatus(worktree: string, scope: string): GitStatus {
  const { branch } = gitInfo(worktree);
  return {
    worktree,
    branch,
    upstream: "origin/" + branch,
    ahead: 2,
    behind: 0,
    scope,
    base: "main",
    merge_base: "91aa0d7",
    commits: [
      { sha: "4be19c2", subject: "fix: keep the legend inside the chart", time: at(-3 * HOUR) },
      { sha: "91aa0d7", subject: "feat: add the weekly chart", time: at(-DAY) },
    ],
    files: changed,
    totals: {
      files: changed.length,
      add: changed.reduce((sum, file) => sum + file.add, 0),
      del: changed.reduce((sum, file) => sum + file.del, 0),
    },
  };
}

function gitDiff(path: string): GitDiff {
  const file = changed.find((entry) => entry.path === path);
  const added = file?.status === "U" || file?.status === "A";
  const lines: GitDiffLine[] = added
    ? (files[path] || "").trimEnd().split("\n").map((text, i) => ({ kind: "add", new: i + 1, text }))
    : [
        { kind: "ctx", old: 4, new: 4, text: "  const check = () => {" },
        { kind: "ctx", old: 5, new: 5, text: "    button.disabled = !validEmail(email.value);" },
        { kind: "ctx", old: 6, new: 6, text: "  };" },
        { kind: "del", old: 7, text: '  email.addEventListener("blur", check);' },
        { kind: "add", new: 7, text: '  email.addEventListener("input", check);' },
        { kind: "add", new: 8, text: '  email.addEventListener("blur", check);' },
        { kind: "add", new: 9, text: "" },
        { kind: "add", new: 10, text: "  check();" },
        { kind: "ctx", old: 8, new: 11, text: "}" },
      ];
  return {
    path,
    status: file?.status || "M",
    binary: false,
    truncated: false,
    hunks: [{ header: added ? "@@ -0,0 +1," + lines.length + " @@" : "@@ -4,5 +4,8 @@", old_start: added ? 0 : 4, new_start: added ? 1 : 4, lines }],
  };
}

function worktree(repo: string, name: string, branch: string, extra: Partial<GitWorktree> = {}): GitWorktree {
  return {
    path: HOME + "/Projects/worktrees/" + name,
    name,
    branch,
    head: "4be19c2",
    head_time: at(-3 * HOUR),
    main: false,
    locked: false,
    prunable: false,
    dirty: 0,
    ahead: 0,
    merged: false,
    agent: false,
    location: "container",
    color: "#D9824B",
    error: "",
    ...extra,
    ...(extra.main ? { path: repo } : {}),
  };
}

function worktrees(repo: string): GitWorktreeList {
  return {
    repo,
    base: "main",
    root: HOME + "/Projects/worktrees",
    worktrees: [
      worktree(repo, repo.split("/").pop() || "repo", "main", { main: true, location: "main", dirty: 4, ahead: 2, color: "#5B7BE0" }),
      worktree(repo, "signup-form", "feature/signup-form", { agent: true, dirty: 1, ahead: 3 }),
      worktree(repo, "old-banner", "feature/banner", { merged: true, head_time: at(-12 * DAY), color: "#3F8F3F" }),
    ],
  };
}

function rootSummary(dir: string): GitRootSummary {
  return {
    root: dir,
    name: dir.split("/").pop() || dir,
    repos: [
      { name: "Website", display: "Website", worktree: SITE, branch: "main", short: "main", head: "4be19c2", color: "#5B7BE0", changed: 4, additions: 8, deletions: 44, ahead: 2, behind: 0 },
      { name: "Dashboard", display: "Dashboard", worktree: DASH, branch: "fix/legend", short: "fix/legend", head: "91aa0d7", color: "#D9824B", changed: 0, additions: 0, deletions: 0, ahead: 0, behind: 1 },
    ],
    other: [{ name: "shared", kind: "dir" }, { name: "notes.md", kind: "file" }],
    changed_repos: 1,
    changed_files: 4,
  };
}

const settings: GitSettings = { base: "main", worktree_root: HOME + "/Projects/worktrees", warn_shared: true };

function mockGit(method: string, part: (index: number) => string, url: URL, body: unknown): { status: number; body?: unknown } {
  const query = (name: string): string => url.searchParams.get(name) || "";
  switch (part(3)) {
    case "resolve": {
      const dirs = (body as { dirs?: string[] } | undefined)?.dirs || [];
      return { status: 200, body: { dirs: Object.fromEntries(dirs.map((dir) => [dir, gitInfo(dir)])) } };
    }
    case "status":
      return { status: 200, body: gitStatus(query("worktree"), query("scope") || "uncommitted") };
    case "diff":
      return { status: 200, body: gitDiff(query("path")) };
    case "tree":
      return { status: 200, body: { dir: query("dir"), truncated: false, entries: tree(query("dir")) } };
    case "search": {
      const q = query("q").toLowerCase();
      return { status: 200, body: { files: Object.keys(files).filter((path) => path.toLowerCase().includes(q)) } };
    }
    case "file":
      return { status: 200, body: fileContent(query("path")) };
    case "settings":
      return { status: 200, body: settings };
    case "root":
      if (part(4)) return { status: 204 };
      return { status: 200, body: rootSummary(query("dir")) };
    case "worktrees":
      if (part(4) === "copy-candidates") return { status: 200, body: { files: [{ path: ".env.example", size: 120, default: true }] } };
      if (part(4) === "name") return { status: 200, body: { path: settings.worktree_root + "/" + query("branch").replace(/\//g, "-") } };
      if (part(4)) return { status: 200, body: { results: [], pruned: [], removed: true, branch_deleted: false } };
      if (method === "GET") return { status: 200, body: worktrees(query("repo")) };
      return { status: 200, body: worktree(SITE, "new-worktree", "feature/new") };
    default:
      return { status: 404, body: { error: { code: "not_found", message: "Unknown route." } } };
  }
}

/* --------------------------------------------------------------- settings */

const core: WorkbenchCore = {
  running: true,
  version: "0.9.3",
  commit: "1c2d3e4",
  daemon_version: "0.9.4",
  daemon_commit: "5f6a7b8",
  outdated: true,
  sessions: sessions.length,
};

const agentHook: AgentHookState = {
  enabled: true,
  state: "on",
  needs_install: false,
  folders: [
    { dir: HOME + "/.claude", account: "claude-code", kind: "claude", installed: true },
    { dir: HOME + "/.gemini", account: "antigravity", kind: "antigravity", installed: true },
    { dir: HOME + "/.codex", account: "codex", kind: "codex", installed: true },
  ],
};

const claudeAccount: WorkbenchClaudeAccount = { account: "claude-code", config_dir: "", supported: true };

const recent: WorkbenchRecentFolders = {
  folders: [
    { path: SITE, display: "~/Projects/Website", used_at: at(-HOUR), git: true, branch: "main" },
    { path: DASH, display: "~/Projects/Dashboard", used_at: at(-DAY), git: true, branch: "fix/legend" },
    { path: NOTES, display: "~/Documents/notes", used_at: at(-3 * DAY), git: false },
  ],
};

let newSpace: NewSpaceSettings = {
  start: "agent",
  agent: "last",
  account: "auto",
  last_program: "claude",
  last_accounts: { claude: "claude-code" },
};
let restore: WorkbenchRestore = { agents: "open" };
let retention: WorkbenchDropsRetention = { keep_days: 30 };

function folders(path: string): WorkbenchFolderList {
  const full = (path || "~").replace(/^~/, HOME);
  const names = full === HOME ? ["Documents", "Downloads", "Projects"] : full === HOME + "/Projects" ? ["Dashboard", "Website"] : [];
  return {
    path: full,
    display: full.replace(HOME, "~"),
    parent: full === HOME ? "" : full.slice(0, full.lastIndexOf("/")),
    entries: names.map((name) => ({ name, path: full + "/" + name, git: false })),
  };
}

function plainFolder(dir: string): { dir: string; entries: FolderEntry[]; truncated: boolean } {
  return {
    dir,
    truncated: false,
    entries: tree("")
      .filter((entry) => !entry.ignored)
      .map(({ name, kind, size }) => ({ name, kind, size, modified: at(-DAY) })),
  };
}

/* Routes /v1/workbench*, except /v1/workbench/spaces (tasks-fixtures.ts). */
export function mockWorkbench(
  method: string,
  parts: string[],
  url: URL,
  body?: unknown
): { status: number; body?: unknown } | null {
  const part = (index: number): string => decodeURIComponent(parts[index] || "");
  const isGet = method === "GET";
  switch (part(2)) {
    case "sessions": {
      const id = part(3);
      if (!id) return { status: 200, body: isGet ? { sessions } : session("wb-new", SITE) };
      if (part(4) !== "chat") {
        return { status: 200, body: sessions.find((item) => item.id === id) || session(id, SITE) };
      }
      switch (part(5)) {
        case "":
          return { status: 200, body: chatSnapshot(id) };
        case "commands":
          return { status: 200, body: { commands: chatCommandList } };
        case "models":
          return { status: 200, body: { models: pickerModels } };
        case "files":
          return { status: 200, body: { files: Object.keys(files), root: SITE } };
        case "mode":
          return { status: 200, body: { mode: "default" } };
        default:
          return { status: 204 };
      }
    }
    case "layout":
      if (method === "PUT") layout = body as WbLayout;
      return { status: 200, body: layout };
    case "core":
      return { status: 200, body: isGet ? core : { ...core, version: core.daemon_version, outdated: false } };
    case "agent-hook":
      return { status: 200, body: agentHook };
    case "claude-account":
      return { status: 200, body: claudeAccount };
    case "restore":
      if (!isGet) restore = body as WorkbenchRestore;
      return { status: 200, body: restore };
    case "newspace":
      if (!isGet) newSpace = { ...newSpace, ...(body as Partial<NewSpaceSettings>) };
      return { status: 200, body: newSpace };
    case "drops":
      if (part(3) !== "retention") return { status: 200, body: { paths: [] } };
      if (!isGet) retention = body as WorkbenchDropsRetention;
      return { status: 200, body: retention };
    case "folders":
      if (part(3) === "recent") return { status: 200, body: method === "DELETE" ? { folders: [] } : recent };
      return { status: 200, body: folders(url.searchParams.get("path") || "") };
    case "task-folders":
      return { status: 200, body: { folders: [] } };
    case "files":
      if (part(3) === "file") return { status: 200, body: fileContent(url.searchParams.get("path") || "") };
      return { status: 200, body: plainFolder(url.searchParams.get("dir") || "") };
    case "git":
      return mockGit(method, part, url, body);
    default:
      return null;
  }
}
