import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import * as router from "../api/router";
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
  return { ...actual, getCodex: vi.fn() };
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

    const again = setup();
    await screen.findByText("Codex");
    key("ArrowDown");
    key("ArrowDown");
    key("Enter");
    expect(again.onLaunch).toHaveBeenLastCalledWith({ program: "codex", dir: "/repo" });
  });
});
