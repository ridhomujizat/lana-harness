import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import * as router from "../api/router";
import { ApiError } from "../api/client";
import * as workbench from "../api/workbench";
import type { WorkbenchSession } from "../api/workbench";
import { NewTerminalLauncher, resetLauncherCache, type NewTerminalLauncherProps } from "./workbench-launcher";
import type { WbLayout } from "./workbench-model";

/* Workbench UX r2: the new terminal launcher reads the Router's Claude Code,
   Antigravity and Codex accounts; the page creates the session. */
vi.mock("../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/router")>();
  return { ...actual, getClaudeAgent: vi.fn(), getAntigravity: vi.fn() };
});
vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return {
    ...actual,
    getCodex: vi.fn(),
    getNewSpaceSettings: vi.fn(),
    setNewSpaceSettings: vi.fn(),
    getRecentFolders: vi.fn(),
    listWorkbenchFolders: vi.fn(),
  };
});

const hour = 3_600_000;

function account(over: Partial<router.ClaudeAccount> & { name: string }): router.ClaudeAccount {
  return {
    builtin: false,
    config_dir: "",
    binary: "",
    version: "2.1.330",
    version_ok: true,
    logged_in: true,
    email: "",
    plan: "",
    auth_method: "claude.ai",
    error: "",
    running: 0,
    queued: 0,
    login_command: "",
    windows: [],
    agents: [],
    combos: [],
    label: "",
    display_name: over.name,
    sign_in: { state: "idle", error: "", started_at: null, finished_at: null },
    priority: 0,
    pool: true,
    cooling_until: null,
    ...over,
  };
}

function win(type: string, utilization: number): router.PlanWindow {
  return { type, status: "allowed", utilization, resets_at: new Date(Date.now() + 2 * hour).toISOString() };
}

const builtin = account({
  name: "claude-code",
  builtin: true,
  display_name: "Home",
  windows: [win("five_hour", 0.8), win("seven_day", 0.5)],
});
const work = account({
  name: "claude-work",
  config_dir: "/Users/me/.lana/claude/work",
  display_name: "Work",
  windows: [win("five_hour", 0.1), win("seven_day", 0.2)],
  priority: 100,
});
const spare = account({
  name: "claude-spare",
  config_dir: "/Users/me/.lana/claude/spare",
  display_name: "Spare",
  priority: 50,
  cooling_until: new Date(Date.now() + hour).toISOString(),
});

function claudeStatus(accounts: router.ClaudeAccount[]): router.ClaudeAgentStatus {
  return {
    configured_agents: [],
    binary: "claude",
    version: "2.1.330",
    version_ok: true,
    logged_in: true,
    auth_method: "",
    error: "",
    running: 0,
    queued: 0,
    max_concurrent: 2,
    accounts,
  };
}

function agyStatus(installed: boolean, accounts: router.AntigravityAccount[] = []): router.AntigravityStatus {
  return { installed, binary: "agy", version: "1.6.0", version_ok: true, min_version: "1.5.17", accounts, pool_warning: false };
}

const agyMain: router.AntigravityAccount = {
  name: "antigravity",
  builtin: true,
  label: "",
  display_name: "Agy Main",
  email: "",
  home: "",
  binary: "",
  disabled: false,
  allow_scheduled: false,
  signed_in: true,
  error: "",
  tier: "",
  models_count: 0,
  running: 0,
  queued: 0,
  windows: [{ group: "Gemini", type: "weekly", remaining: 0.7, resets_at: new Date(Date.now() + 3 * hour).toISOString() }],
  windows_updated_at: null,
  windows_error: "",
  usage_24h: { calls: 0, input_tokens: 0, output_tokens: 0 },
  agents: [],
  combos: [],
  sign_in: { state: "idle", url: "", error: "", started_at: null, finished_at: null },
  priority: 0,
  pool: true,
  cooling_until: null,
};

function session(over: Partial<WorkbenchSession> & { id: string }): WorkbenchSession {
  return {
    title: "",
    command: ["zsh"],
    dir: "/repo",
    pid: 1,
    created: new Date().toISOString(),
    cols: 80,
    rows: 24,
    program: "zsh",
    state: "running",
    exit_code: 0,
    needs_you: false,
    last_output: "",
    attached: 0,
    ...over,
  } as WorkbenchSession;
}

const sessions: Record<string, WorkbenchSession> = {
  s1: session({ id: "s1", title: "✳ Fix login bug", agent: "claude", program: "claude", dir: "/repo/wt-login", needs_you: true }),
  s2: session({ id: "s2", title: "npm run dev", program: "npm", dir: "/repo" }),
  s3: session({ id: "s3", title: "off screen", program: "zsh", dir: "/elsewhere" }),
};

const layout: WbLayout = {
  version: 1,
  activeSpace: "sp1",
  spaces: [
    {
      id: "sp1",
      name: "lana",
      color: "#3E9C8F",
      dir: "/repo",
      tabs: [
        { id: "t1", root: { type: "split", dir: "row", children: [{ type: "pane", session: "s1" }, { type: "pane", session: "s2" }] } },
      ],
    },
  ],
};

const folders = [
  { path: "/repo", label: "lana-harness", detail: "development" },
  { path: "/repo/wt-login", label: "wt-login", detail: "feature/login", color: "#5B7BE0" },
];

function setup(over: Partial<NewTerminalLauncherProps> = {}) {
  const props: NewTerminalLauncherProps = {
    open: true,
    onClose: vi.fn(),
    defaultDir: "/repo",
    folders,
    sessions,
    layout,
    onLaunch: vi.fn(),
    onJump: vi.fn(),
    onNewWorktree: vi.fn(),
    onAllWorktrees: vi.fn(),
    ...over,
  };
  render(<NewTerminalLauncher {...props} />);
  return props;
}

function input(): HTMLInputElement {
  return screen.getByRole("textbox", { name: "Filter" }) as HTMLInputElement;
}

function selected(): HTMLElement {
  const row = screen.getAllByRole("option").find((el) => el.getAttribute("aria-selected") === "true");
  if (!row) throw new Error("no selected row");
  return row;
}

function key(k: string, mods: Partial<KeyboardEventInit> = {}) {
  fireEvent.keyDown(input(), { key: k, ...mods });
}

beforeEach(() => {
  resetLauncherCache();
  vi.mocked(router.getClaudeAgent).mockResolvedValue(claudeStatus([work, spare, builtin]));
  vi.mocked(router.getAntigravity).mockResolvedValue(agyStatus(false));
  vi.mocked(workbench.getCodex).mockResolvedValue({ installed: false, accounts: [] });
  vi.mocked(workbench.getNewSpaceSettings).mockResolvedValue({ ...workbench.NEW_SPACE_DEFAULTS });
  vi.mocked(workbench.setNewSpaceSettings).mockResolvedValue({ ...workbench.NEW_SPACE_DEFAULTS });
  vi.mocked(workbench.getRecentFolders).mockResolvedValue({ folders: [] });
  vi.mocked(workbench.listWorkbenchFolders).mockRejectedValue(new Error("not mocked"));
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("NewTerminalLauncher", () => {
  it("renders nothing while closed", () => {
    setup({ open: false });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("opens as a dialog with the input focused, Shell selected and the chosen folder checked", async () => {
    setup();
    const dialog = screen.getByRole("dialog");
    expect(dialog.getAttribute("aria-modal")).toBe("true");
    expect(document.activeElement).toBe(input());
    expect(within(selected()).getByText("Shell")).toBeTruthy();
    expect(screen.getByText("Shell in lana-harness")).toBeTruthy();
    const folderGroup = screen.getByRole("group", { name: "Folder" });
    const checked = within(folderGroup).getByLabelText("Chosen folder").closest("[role=option]") as HTMLElement;
    expect(within(checked).getByText("lana-harness")).toBeTruthy();
    /* Account with most room: Work (20% weekly, tightest 20%). */
    await waitFor(() => expect(screen.getByText("Account Work · 20% used this week")).toBeTruthy());
    /* The launcher shows no "Most room" pill (owner, 2026-12-15). */
    expect(screen.queryByText("Most room")).toBeNull();
    /* Antigravity is not installed. */
    expect(screen.queryByText("Antigravity")).toBeNull();
  });

  it("starts in the folder matching defaultDir", () => {
    setup({ defaultDir: "/repo/wt-login" });
    expect(screen.getByText("Shell in wt-login")).toBeTruthy();
  });

  it("says Default account when the accounts cannot be read", async () => {
    vi.mocked(router.getClaudeAgent).mockRejectedValue(new Error("down"));
    setup();
    await waitFor(() => expect(router.getClaudeAgent).toHaveBeenCalled());
    expect(screen.getByText("Default account")).toBeTruthy();
  });

  it("Enter launches the selected program in the chosen folder and closes", () => {
    const props = setup();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "shell", dir: "/repo" });
    expect(props.onClose).toHaveBeenCalled();
  });

  it("arrow keys move the selection; Claude Code launches on the account with most room", async () => {
    const props = setup();
    await screen.findByText("Account Work · 20% used this week");
    key("ArrowDown");
    expect(within(selected()).getByText("Claude Code")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "claude", dir: "/repo", account: "claude-work" });
  });

  it("Cmd+Enter splits right and Alt+Enter splits down", () => {
    const props = setup();
    key("Enter", { metaKey: true });
    expect(props.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/repo", split: "row" });
    cleanup();
    const again = setup();
    key("Enter", { altKey: true });
    expect(again.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/repo", split: "col" });
    cleanup();
    const ctrl = setup();
    key("Enter", { ctrlKey: true });
    expect(ctrl.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/repo", split: "row" });
  });

  it("on a phone: a sheet with no split launches, the filter left unfocused", () => {
    const props = setup({ phone: true });
    const dialog = screen.getByRole("dialog");
    expect(dialog.className).toContain("is-phone");
    expect(document.activeElement).not.toBe(input());
    key("Enter", { metaKey: true });
    expect(props.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/repo" });
    cleanup();
    const again = setup({ phone: true });
    fireEvent.click(within(screen.getByRole("group", { name: "Start" })).getByText("Shell"), { altKey: true });
    expect(again.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/repo" });
  });

  it("ArrowRight on Claude Code lists its accounts to pick one", async () => {
    const props = setup();
    await screen.findByText("Account Work · 20% used this week");
    key("ArrowDown");
    key("ArrowRight");
    /* Built-in first, then pool order: Home, Spare (cooling, muted), Work. */
    const start = screen.getByRole("group", { name: "Start" });
    const subs = within(start)
      .getAllByRole("option")
      .filter((el) => el.className.includes("wbl-sub"));
    expect(subs.map((el) => el.querySelector(".wbl-sub-label")?.textContent)).toEqual(["Home", "Spare", "Work"]);
    expect(subs[1]!.className).toContain("is-muted");
    key("ArrowDown");
    key("ArrowDown");
    expect(within(selected()).getByText("Spare")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "claude", dir: "/repo", account: "claude-spare" });
  });

  it("filters every group by the typed text", async () => {
    setup();
    await screen.findByText("Account Work · 20% used this week");
    fireEvent.change(input(), { target: { value: "login" } });
    expect(screen.queryByText("Shell")).toBeNull();
    expect(screen.queryByText("Claude Code")).toBeNull();
    const folderGroup = screen.getByRole("group", { name: "Folder" });
    expect(within(folderGroup).getByText("wt-login")).toBeTruthy();
    expect(within(folderGroup).queryByText("lana-harness")).toBeNull();
    const jump = screen.getByRole("group", { name: "Jump to" });
    expect(within(jump).getByText("Fix login bug")).toBeTruthy();
    /* The selection lands on the first row left. */
    expect(within(selected()).getByText("wt-login")).toBeTruthy();
  });

  it("filters to an account by name", async () => {
    const props = setup();
    await screen.findByText("Account Work · 20% used this week");
    fireEvent.change(input(), { target: { value: "spare" } });
    expect(screen.getByText("Claude Code")).toBeTruthy();
    key("ArrowDown");
    expect(within(selected()).getByText("Spare")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "claude", dir: "/repo", account: "claude-spare" });
  });

  it("Enter on a folder picks it as the folder and returns to Start", () => {
    const props = setup();
    key("Tab");
    expect(within(selected()).getByText("lana-harness")).toBeTruthy();
    key("ArrowDown");
    expect(within(selected()).getByText("wt-login")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).not.toHaveBeenCalled();
    expect(screen.getByText("Shell in wt-login")).toBeTruthy();
    expect(within(selected()).getByText("Shell")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "shell", dir: "/repo/wt-login" });
  });

  it("asks only for the agent when the folder is already decided", () => {
    const props = setup({ defaultDir: "/repo/wt-login", fixedFolder: true });
    expect(screen.getByText("Start in wt-login")).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Folder" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Folder:/ })).toBeNull();
    fireEvent.click(screen.getByText("Claude Code"));
    expect(props.onLaunch).toHaveBeenCalledWith(expect.objectContaining({ program: "claude", dir: "/repo/wt-login" }));
  });

  it("the folder chip moves the selection to the Folder group", () => {
    setup({ defaultDir: "/repo/wt-login" });
    fireEvent.click(screen.getByRole("button", { name: "Folder: wt-login" }));
    expect(within(selected()).getByText("wt-login")).toBeTruthy();
  });

  it("New worktree and All worktrees call back and close", () => {
    const props = setup();
    fireEvent.click(screen.getByText("New worktree…"));
    expect(props.onNewWorktree).toHaveBeenCalled();
    expect(props.onClose).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByText("All worktrees…"));
    expect(props.onAllWorktrees).toHaveBeenCalled();
  });

  it("Esc and the scrim close it", () => {
    const props = setup();
    key("Escape");
    expect(props.onClose).toHaveBeenCalledTimes(1);
    fireEvent.click(document.querySelector(".wbl-scrim")!);
    expect(props.onClose).toHaveBeenCalledTimes(2);
  });

  it("shows blocked terminals under Needs you with an empty query", () => {
    setup();
    const needs = screen.getByRole("group", { name: "Needs you" });
    expect(within(needs).getByText("Fix login bug")).toBeTruthy();
    expect(within(needs).queryByText("npm run dev")).toBeNull();
    expect(within(needs).getByLabelText("Needs you")).toBeTruthy();
  });

  it("jumps to a matching terminal on screen", () => {
    const props = setup();
    fireEvent.change(input(), { target: { value: "npm" } });
    const jump = screen.getByRole("group", { name: "Jump to" });
    expect(within(jump).getByText("npm run dev")).toBeTruthy();
    expect(screen.queryByText("off screen")).toBeNull();
    key("Enter");
    expect(props.onJump).toHaveBeenCalledWith("s2");
    expect(props.onClose).toHaveBeenCalled();
    expect(props.onLaunch).not.toHaveBeenCalled();
  });

  it("offers Antigravity when installed, on its account with most room", async () => {
    vi.mocked(router.getAntigravity).mockResolvedValue(agyStatus(true, [agyMain]));
    const props = setup();
    await screen.findByText("Antigravity");
    expect(screen.getByText("Account Agy Main · 30% used this week")).toBeTruthy();
    key("ArrowDown");
    key("ArrowDown");
    key("Enter", { altKey: true });
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "agy", dir: "/repo", account: "antigravity", split: "col" });
  });

  it("offers Codex when installed, from the built-in or a named account", async () => {
    vi.mocked(workbench.getCodex).mockResolvedValue({
      installed: true,
      accounts: [
        {
          name: "codex",
          builtin: true,
          label: "",
          home: "",
          signed_in: true,
          plan: "plus",
          windows: [
            { label: "5h", used_percent: 10, resets_at: "2026-12-14T19:52:30Z" },
            { label: "weekly", used_percent: 2, resets_at: "2026-12-19T09:37:39Z" },
          ],
        },
        { name: "codex-work", builtin: false, label: "Work Codex", email: "me@work.dev", home: "/Users/me/.lana/codex/work", signed_in: true },
      ],
    });
    const props = setup();
    await screen.findByText("Codex");
    expect(screen.getByText("Built-in account")).toBeTruthy();

    /* Programs: Shell, Claude Code, Codex (Antigravity is not installed). */
    key("ArrowDown");
    key("ArrowDown");
    expect(within(selected()).getByText("Codex")).toBeTruthy();
    key("ArrowRight");
    const subs = within(screen.getByRole("group", { name: "Start" }))
      .getAllByRole("option")
      .filter((el) => el.className.includes("wbl-sub"));
    expect(subs.map((el) => el.querySelector(".wbl-sub-label")?.textContent)).toEqual(["codex", "Work Codex"]);
    /* Spec 87 REQ-CDX-007: the plan and the weekly window, like Antigravity's note. */
    expect(subs[0]?.querySelector(".wbl-desc")?.textContent).toContain("plus · 2% used this week");

    key("ArrowDown");
    key("ArrowDown");
    expect(within(selected()).getByText("Work Codex")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenLastCalledWith({ program: "codex", dir: "/repo", account: "codex-work" });
    cleanup();

    /* Spec 91 REQ-WNS-031: the reopened launcher selects Codex, the last
       program; with Account = Most room Enter runs the built-in account. */
    vi.mocked(workbench.getNewSpaceSettings).mockResolvedValue({
      ...workbench.NEW_SPACE_DEFAULTS,
      last_program: "codex",
      last_accounts: { codex: "codex-work" },
    });
    const again = setup();
    await screen.findByText("Last used");
    expect(within(selected()).getByText("Codex")).toBeTruthy();
    key("Enter");
    expect(again.onLaunch).toHaveBeenLastCalledWith({ program: "codex", dir: "/repo" });
  });
});

/* Spec 91: the same launcher in New space mode: step 1 the folder, step 2
   the agent. */
describe("NewTerminalLauncher · New space mode", () => {
  const recentFolders: workbench.WorkbenchRecentFolder[] = [
    { path: "/Users/me/code/lana", display: "~/code/lana", used_at: new Date(Date.now() - 2 * hour).toISOString(), git: true, branch: "development" },
    { path: "/Users/me/work/hub", display: "~/work/hub", used_at: new Date(Date.now() - 30 * hour).toISOString(), git: true, branch: "main" },
  ];
  const spaceFolders = [{ path: "/repo/wt-login", label: "wt-login", detail: "/repo/wt-login · space lana" }];

  function setupSpace(over: Partial<NewTerminalLauncherProps> = {}) {
    return setup({ mode: "space", defaultDir: "", folders: [], spaceFolders, ...over });
  }

  it("opens on the folder list with the newest recent folder selected; Enter goes to START, Enter launches", async () => {
    vi.mocked(workbench.getRecentFolders).mockResolvedValue({ folders: recentFolders });
    const props = setupSpace();
    expect(screen.getByRole("dialog", { name: "New space" })).toBeTruthy();
    expect(input().placeholder).toBe("Find a folder or type a path");
    expect(screen.queryByRole("group", { name: "Start" })).toBeNull();
    const recent = await screen.findByRole("group", { name: "Recent folders" });
    expect(within(recent).getByText("2h ago")).toBeTruthy();
    expect(within(screen.getByRole("group", { name: "In your spaces" })).getByText("wt-login")).toBeTruthy();
    expect(within(screen.getByRole("group", { name: "Elsewhere" })).getByText("Browse…")).toBeTruthy();
    expect(within(selected()).getByText("lana")).toBeTruthy();
    await screen.findByRole("button", { name: "Folder: lana" });
    key("Enter");
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
    expect(input().placeholder).toBe("Search agents and accounts");
    await screen.findByText("Account Work · 20% used this week");
    expect(within(selected()).getByText("Claude Code")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "claude", dir: "/Users/me/code/lana", account: "claude-work" });
    await waitFor(() =>
      expect(workbench.setNewSpaceSettings).toHaveBeenCalledWith({ last_program: "claude", last_accounts: { claude: "claude-work" } }, undefined),
    );
  });

  it("typing filters the folders; Esc steps back from START to the folders, then closes", async () => {
    vi.mocked(workbench.getRecentFolders).mockResolvedValue({ folders: recentFolders });
    const props = setupSpace();
    await screen.findByRole("group", { name: "Recent folders" });
    fireEvent.change(input(), { target: { value: "wt" } });
    expect(within(selected()).getByText("wt-login")).toBeTruthy();
    key("Enter");
    expect(screen.getByRole("button", { name: "Folder: wt-login" })).toBeTruthy();
    key("Escape");
    expect(props.onClose).not.toHaveBeenCalled();
    expect(screen.queryByRole("group", { name: "Start" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Folder: wt-login" }));
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
    key("Escape");
    key("Escape");
    expect(props.onClose).toHaveBeenCalled();
  });

  it("Agent + shell adds a shell beside the agent; Cmd+Enter flips it", async () => {
    vi.mocked(workbench.getNewSpaceSettings).mockResolvedValue({ ...workbench.NEW_SPACE_DEFAULTS, start: "agent_shell", agent: "claude" });
    const props = setupSpace();
    key("Enter");
    await screen.findByText("agent only");
    key("Enter");
    expect(props.onLaunch).toHaveBeenLastCalledWith(expect.objectContaining({ program: "claude", dir: "/repo/wt-login", shellBeside: true }));
    cleanup();
    const again = setupSpace();
    key("Enter");
    await screen.findByText("agent only");
    key("Enter", { metaKey: true });
    expect(again.onLaunch).toHaveBeenLastCalledWith(expect.not.objectContaining({ shellBeside: true }));
  });

  it("Account = Last used starts on the account picked last", async () => {
    vi.mocked(workbench.getNewSpaceSettings).mockResolvedValue({
      ...workbench.NEW_SPACE_DEFAULTS,
      account: "last",
      last_program: "claude",
      last_accounts: { claude: "claude-code" },
    });
    const props = setupSpace();
    await waitFor(() => expect(workbench.getNewSpaceSettings).toHaveBeenCalled());
    key("Enter");
    await screen.findByText("Account Home · 50% used this week");
    expect(within(selected()).getByText("Last used")).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenCalledWith({ program: "claude", dir: "/repo/wt-login", account: "claude-code" });
  });

  it("a typed path in START moves to the folder step", async () => {
    vi.mocked(workbench.listWorkbenchFolders).mockResolvedValue({ path: "/Users/me", display: "~", parent: "", entries: [] });
    setupSpace();
    key("Enter");
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
    fireEvent.change(input(), { target: { value: "~/" } });
    expect(screen.queryByRole("group", { name: "Start" })).toBeNull();
    expect(await screen.findByText("Use ~")).toBeTruthy();
  });

  it("a typed path lists the folders under it, Tab completes, and Use takes the typed folder", async () => {
    vi.mocked(workbench.listWorkbenchFolders).mockImplementation(async (path: string) => {
      if (path === "~/")
        return {
          path: "/Users/me",
          display: "~",
          parent: "",
          entries: [
            { name: "code", path: "/Users/me/code", git: false },
            { name: "Downloads", path: "/Users/me/Downloads", git: false },
          ],
        };
      if (path === "~/code/")
        return { path: "/Users/me/code", display: "~/code", parent: "/Users/me", entries: [{ name: "lana", path: "/Users/me/code/lana", git: true, branch: "main" }] };
      throw new Error("unexpected " + path);
    });
    const props = setupSpace();
    fireEvent.change(input(), { target: { value: "~/co" } });
    const typed = await screen.findByRole("group", { name: "In ~" });
    expect(within(typed).getByText("code/")).toBeTruthy();
    expect(within(typed).queryByText("Downloads/")).toBeNull();
    expect(within(selected()).getByText("code/")).toBeTruthy();
    key("Tab");
    expect(input().value).toBe("~/code/");
    await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    key("Enter");
    expect(screen.getByRole("button", { name: "Folder: code" })).toBeTruthy();
    fireEvent.click(within(screen.getByRole("group", { name: "Start" })).getByText("Shell"));
    expect(props.onLaunch).toHaveBeenLastCalledWith({ program: "shell", dir: "/Users/me/code" });
  });

  it("a path outside home says so", async () => {
    vi.mocked(workbench.listWorkbenchFolders).mockRejectedValue(new ApiError(403, "forbidden", "outside home"));
    setupSpace();
    fireEvent.change(input(), { target: { value: "/etc/" } });
    expect(await screen.findByText("Only folders inside your home folder")).toBeTruthy();
  });

  function mockPathTree() {
    vi.mocked(workbench.listWorkbenchFolders).mockImplementation(async (path: string) => {
      if (path === "~/")
        return {
          path: "/Users/me",
          display: "~",
          parent: "",
          entries: [
            { name: "code", path: "/Users/me/code", git: false },
            { name: "Downloads", path: "/Users/me/Downloads", git: false },
          ],
        };
      if (path === "~/code/")
        return {
          path: "/Users/me/code",
          display: "~/code",
          parent: "/Users/me",
          entries: [{ name: "infomedia", path: "/Users/me/code/infomedia", git: false }],
        };
      if (path === "~/code/infomedia/")
        return {
          path: "/Users/me/code/infomedia",
          display: "~/code/infomedia",
          parent: "/Users/me/code",
          entries: [{ name: "sub", path: "/Users/me/code/infomedia/sub", git: false }],
        };
      throw new Error("unexpected " + path);
    });
  }

  it("clicking a subfolder row opens that folder instead of picking it", async () => {
    mockPathTree();
    const props = setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/" } });
    const group = await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    fireEvent.click(within(group).getByText("infomedia/"));
    expect(input().value).toBe("~/code/infomedia/");
    await screen.findByRole("group", { name: "In ~/code/infomedia" });
    expect(within(selected()).getByText("Use ~/code/infomedia")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Folder: ~" })).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Start" })).toBeNull();
    expect(props.onLaunch).not.toHaveBeenCalled();
  });

  it("Enter on a subfolder row opens that folder instead of picking it", async () => {
    mockPathTree();
    const props = setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/" } });
    await screen.findByRole("group", { name: "In ~/code" });
    key("ArrowDown");
    expect(within(selected()).getByText("infomedia/")).toBeTruthy();
    key("Enter");
    expect(input().value).toBe("~/code/infomedia/");
    await screen.findByRole("group", { name: "In ~/code/infomedia" });
    expect(within(selected()).getByText("Use ~/code/infomedia")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Folder: ~" })).toBeTruthy();
    expect(props.onLaunch).not.toHaveBeenCalled();
  });

  it("the group heading back button goes up to the parent folder", async () => {
    mockPathTree();
    setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/infomedia/" } });
    await screen.findByRole("group", { name: "In ~/code/infomedia" });
    const back = screen.getByRole("button", { name: "Up to ~/code" });
    expect(within(back).getByText("In ~/code/infomedia")).toBeTruthy();
    fireEvent.click(back);
    expect(input().value).toBe("~/code/");
    await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Up to ~" }));
    expect(input().value).toBe("~/");
    const home = await screen.findByRole("group", { name: "In ~" });
    expect(within(home).queryByRole("button")).toBeNull();
  });

  it("ArrowLeft at the caret start goes up one folder", async () => {
    mockPathTree();
    setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/infomedia/" } });
    await screen.findByRole("group", { name: "In ~/code/infomedia" });
    input().setSelectionRange(1, 1);
    key("ArrowLeft");
    expect(input().value).toBe("~/code/infomedia/");
    input().setSelectionRange(0, 0);
    key("ArrowLeft");
    expect(input().value).toBe("~/code/");
    await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
  });

  it("the Use row still picks the folder", async () => {
    mockPathTree();
    const props = setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/" } });
    await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    key("Enter");
    expect(screen.getByRole("button", { name: "Folder: code" })).toBeTruthy();
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
    expect(input().value).toBe("");
    expect(props.onLaunch).not.toHaveBeenCalled();
    cleanup();
    mockPathTree();
    setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/" } });
    const group = await screen.findByRole("group", { name: "In ~/code" });
    fireEvent.click(within(group).getByText("Use ~/code"));
    expect(screen.getByRole("button", { name: "Folder: code" })).toBeTruthy();
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
  });

  it("the footer hint says open folder on a subfolder and choose folder on Use", async () => {
    mockPathTree();
    setupSpace();
    fireEvent.change(input(), { target: { value: "~/code/" } });
    await screen.findByRole("group", { name: "In ~/code" });
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    expect(screen.getByText("choose folder")).toBeTruthy();
    key("ArrowDown");
    expect(within(selected()).getByText("infomedia/")).toBeTruthy();
    expect(screen.getByText("open folder")).toBeTruthy();
    expect(screen.queryByText("choose folder")).toBeNull();
    key("ArrowUp");
    expect(within(selected()).getByText("Use ~/code")).toBeTruthy();
    expect(screen.getByText("choose folder")).toBeTruthy();
  });

  it("Browse… steps through folders: → opens, ← goes up, Enter uses one", async () => {
    vi.mocked(workbench.listWorkbenchFolders).mockImplementation(async (path: string) => {
      if (path === "~" || path === "/Users/me")
        return { path: "/Users/me", display: "~", parent: "", entries: [{ name: "code", path: "/Users/me/code", git: false }] };
      if (path === "/Users/me/code")
        return {
          path: "/Users/me/code",
          display: "~/code",
          parent: "/Users/me",
          entries: [{ name: "lana", path: "/Users/me/code/lana", git: true, branch: "main" }],
        };
      throw new Error("unexpected " + path);
    });
    const props = setupSpace();
    fireEvent.click(within(screen.getByRole("group", { name: "Elsewhere" })).getByText("Browse…"));
    await screen.findByRole("group", { name: "Folders in ~" });
    expect(within(selected()).getByText("code")).toBeTruthy();
    key("ArrowRight");
    await screen.findByRole("group", { name: "Folders in ~/code" });
    expect(within(selected()).getByText("lana")).toBeTruthy();
    expect(screen.getByText("git · main")).toBeTruthy();
    key("ArrowLeft");
    await screen.findByRole("group", { name: "Folders in ~" });
    key("ArrowRight");
    await screen.findByRole("group", { name: "Folders in ~/code" });
    key("Enter");
    expect(screen.getByRole("button", { name: "Folder: lana" })).toBeTruthy();
    key("Enter");
    expect(props.onLaunch).toHaveBeenLastCalledWith(expect.objectContaining({ program: "claude", dir: "/Users/me/code/lana" }));
  });

  it("Use <folder> in Browse takes the folder being shown", async () => {
    vi.mocked(workbench.listWorkbenchFolders).mockResolvedValue({
      path: "/Users/me",
      display: "~",
      parent: "",
      entries: [{ name: "code", path: "/Users/me/code", git: false }],
    });
    setupSpace();
    fireEvent.click(within(screen.getByRole("group", { name: "Elsewhere" })).getByText("Browse…"));
    fireEvent.click(await screen.findByText("Use ~"));
    expect(screen.getByRole("button", { name: "Folder: me" })).toBeTruthy();
    expect(screen.getByRole("group", { name: "Start" })).toBeTruthy();
  });
});
