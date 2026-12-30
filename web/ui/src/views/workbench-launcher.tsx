import { useEffect, useMemo, useRef, useState, type JSX, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";

import { hasDeviceFeature, useOnlineDevices } from "../api/devices";
import { LaptopChip } from "../components/laptop-chip";
import { Menu, MenuItem } from "../ui/gr8r";
import type { RemoteWorkbenchDevice } from "./workbench-panel";

import {
  getAntigravity,
  getClaudeAgent,
  type AntigravityAccount,
  type AntigravityStatus,
  type ClaudeAccount,
} from "../api/router";
import { ApiError } from "../api/client";
import {
  getCodex,
  getNewSpaceSettings,
  getRecentFolders,
  listWorkbenchFolders,
  NEW_SPACE_DEFAULTS,
  setNewSpaceSettings,
  type CodexAccount,
  type CodexStatus,
  type NewSpaceSettings,
  type WorkbenchFolderList,
  type WorkbenchRecentFolder,
  type WorkbenchSession,
} from "../api/workbench";
import { Ic } from "../ui/icons";
import { AgentLogo } from "./agent-logo";
import { agyMostRoom, agyUsed, codexTitle, mostRoom, sortAccounts, sortCodexAccounts } from "./workbench-accounts";
import { parentDir, useGitResolve } from "./workbench-git-hooks";
import { taskFolderLabel, taskWorktree } from "./workbench-task-folder";
import { activeSpace as pickSpace, programName, sessionTitle, shownAgent, spaceCwd, spaceLabel, statusOf, tabSessions, type WbLayout } from "./workbench-model";

/* Workbench UX r2: the new terminal launcher (Cmd+T). One dialog picks what
   to start (a shell, Claude Code or Antigravity, optionally on a given
   account), the folder to start it in, or jumps to a terminal that is
   already open. The page creates the session (onLaunch) and focuses one
   (onJump); this component only chooses.

   Spec 91: the same dialog in New space mode (⇧⌘T) picks the folder of a
   new space (recent folders, the folders of other spaces, Browse…, a typed
   path) and what it starts with. Both modes select the last program first
   and remember each launch. */

export type LaunchProgram = "shell" | "claude" | "agy" | "codex";
export interface LaunchRequest {
  program: LaunchProgram;
  dir: string; // folder to start in
  account?: string; // claude or agy account name; undefined = default
  split?: "row" | "col"; // Cmd+Enter = "row" (split right), Alt+Enter = "col" (split down); undefined = new tab
  shellBeside?: boolean; // New space mode: a shell split right of the agent (REQ-WNS-003)
  device?: string; // undefined = local device; set = remote device ID
}
export type LauncherMode = "terminal" | "space";
export interface LauncherFolder {
  path: string;
  label: string;
  detail?: string;
  color?: string;
}
export interface NewTerminalLauncherProps {
  open: boolean;
  onClose: () => void;
  defaultDir: string; // the folder a new tab opens in ("" = home)
  folders: LauncherFolder[]; // worktrees/folders in use in the active space (first = default)
  sessions: Record<string, WorkbenchSession>;
  layout: WbLayout;
  onLaunch: (req: LaunchRequest) => void; // the page creates the session
  onJump: (sessionId: string) => void; // focus an existing terminal
  onJumpRemote?: (deviceId: string, sessionId: string) => void; // focus an existing remote terminal
  onNewWorktree: () => void;
  onAllWorktrees: () => void;
  /* A phone: a bottom sheet, no split launches (⌘⏎/⌥⏎), and the filter is
     not focused on open, so the on-screen keyboard stays down. */
  phone?: boolean;
  /* Spec 91: "space" makes a new space; "terminal" (default) a new tab. */
  mode?: LauncherMode;
  /* The folder is already decided (an "Open in Workbench" link, a task's own
     folder): only the agent is asked (owner, 2026-12-26). */
  fixedFolder?: boolean;
  /* Spec 91 REQ-WNS-004: the folders of the open terminals in every space. */
  spaceFolders?: LauncherFolder[];
  /* Multi-device: default target device ID (undefined = local) and online
     remote devices for jump-to and folder suggestions. */
  defaultDevice?: string;
  /* Its name, for when it is offline. */
  defaultDeviceName?: string;
  /* The laptop on screen: `defaultDir`, `folders` and `spaceFolders` are its,
     while `sessions` and `layout` are always this laptop's. */
  foldersDevice?: string;
  remoteDevices?: RemoteWorkbenchDevice[];
}

const JUMP_MAX = 6;

type GroupId = "path" | "start" | "folder" | "recent" | "spaces" | "elsewhere" | "browse" | "jump";
const GROUP_ORDER: GroupId[] = ["path", "start", "folder", "recent", "spaces", "elsewhere", "browse", "jump"];

/* New space mode: everything, the folder list (chip), or Browse…. */
type LauncherView = "all" | "folders" | "browse";

type AccountProgram = "claude" | "agy" | "codex";

type Row =
  | { key: string; group: "start"; kind: "program"; program: LaunchProgram }
  | { key: string; group: "start"; kind: "account"; program: AccountProgram; account: string }
  | { key: string; group: "folder"; kind: "folder"; path: string }
  | { key: string; group: "folder"; kind: "all-worktrees" }
  | { key: string; group: "folder"; kind: "new-worktree" }
  | { key: string; group: "jump"; kind: "jump"; session: string; deviceId?: string }
  | { key: string; group: "recent" | "spaces" | "path"; kind: "pick"; path: string }
  | { key: string; group: "elsewhere"; kind: "browse" }
  | { key: string; group: "path"; kind: "path-use" }
  | { key: string; group: "elsewhere"; kind: "type-path" }
  | { key: string; group: "browse"; kind: "browse-use" }
  | { key: string; group: "browse"; kind: "browse-up" }
  | { key: string; group: "browse"; kind: "browse-entry"; path: string };

/* The last account lists read, so a reopened launcher shows them at once
   while it rereads. */
/* Per laptop: "" is this one. */
interface LauncherCache {
  claude: ClaudeAccount[] | null;
  agy: AntigravityStatus | null;
  codex: CodexStatus | null;
  settings: NewSpaceSettings | null;
  recent: WorkbenchRecentFolder[] | null;
}
const caches = new Map<string, LauncherCache>();
function cacheOf(device?: string): LauncherCache {
  const key = device ?? "";
  let cache = caches.get(key);
  if (!cache) {
    cache = { claude: null, agy: null, codex: null, settings: null, recent: null };
    caches.set(key, cache);
  }
  return cache;
}
/* Spec 91: the last settings and recent folders read. */

/* Whether closing gives focus back to the element focused before opening. */
let restoreFocus = true;

function skipFocusRestore(): void {
  restoreFocus = false;
}

/* Spec 91 REQ-WNS-032: the next launcher sees the last pick at once, before
   the daemon answers. */
function rememberLocally(patch: Partial<NewSpaceSettings>, device?: string): void {
  const base = cacheOf(device).settings ?? NEW_SPACE_DEFAULTS;
  cacheOf(device).settings = { ...base, ...patch, last_accounts: { ...base.last_accounts, ...(patch.last_accounts ?? {}) } };
}

/* For tests: forget the cached account lists. */
export function resetLauncherCache(): void {
  caches.clear();
}

function past(iso?: string | null): boolean {
  return Boolean(iso && Date.parse(iso) <= Date.now());
}

function cooling(a: { cooling_until?: string | null }): boolean {
  return Boolean(a.cooling_until && Date.parse(a.cooling_until) > Date.now());
}

/* Percent of the weekly window a Claude Code account has used; null when
   unknown. */
export function claudeWeekUsed(a: ClaudeAccount): number | null {
  const w = a.windows.find((x) => x.type === "seven_day");
  if (!w) return null;
  if (past(w.resets_at)) return 0;
  return typeof w.utilization === "number" ? Math.round(w.utilization * 100) : null;
}

/* The most an Antigravity account has used of its weekly windows (any
   window when it reports no weekly one); null when unknown. */
export function agyWeekUsed(a: AntigravityAccount): { pct: number; weekly: boolean } | null {
  const weekly = a.windows.filter((w) => w.type === "weekly");
  const list = weekly.length ? weekly : a.windows;
  const levels = list.map(agyUsed).filter((v): v is number => v !== null);
  if (!levels.length) return null;
  return { pct: Math.round(Math.max(...levels)), weekly: weekly.length > 0 };
}

function claudeLimited(a: ClaudeAccount): boolean {
  return a.windows.some((w) => !past(w.resets_at) && typeof w.utilization === "number" && w.utilization >= 1);
}

function agyLimited(a: AntigravityAccount): boolean {
  return a.windows.some((w) => !past(w.resets_at) && w.remaining !== null && w.remaining <= 0);
}

function claudeMuted(a: ClaudeAccount): boolean {
  return !a.logged_in || cooling(a) || claudeLimited(a);
}

function agyMuted(a: AntigravityAccount): boolean {
  return !a.signed_in || a.disabled || cooling(a) || agyLimited(a);
}

/* An added Antigravity account without its own HOME cannot start (it would
   run on the owner's own login), so it is not offered. */
function agyLaunchable(a: AntigravityAccount): boolean {
  return a.builtin || Boolean(a.home);
}

function claudeNote(a: ClaudeAccount): string {
  if (!a.logged_in) return "Signed out";
  if (cooling(a)) return "Cooling down";
  if (claudeLimited(a)) return "Limit reached";
  const pct = claudeWeekUsed(a);
  return pct === null ? "" : pct + "% used this week";
}

function agyNote(a: AntigravityAccount): string {
  if (!a.signed_in) return "Signed out";
  if (a.disabled) return "Disabled";
  if (cooling(a)) return "Cooling down";
  if (agyLimited(a)) return "Limit reached";
  const used = agyWeekUsed(a);
  if (!used) return "";
  return used.pct + (used.weekly ? "% used this week" : "% used");
}

/* Spec 87 REQ-CDX-007: the weekly window of a Codex account, else its first
   window; null before any usage was read. */
function codexWeekUsed(a: CodexAccount): { pct: number; weekly: boolean } | null {
  const windows = (a.windows || []).filter((w) => typeof w.used_percent === "number");
  const weekly = windows.find((w) => (w.label || "").toLowerCase() === "weekly");
  const w = weekly || windows[0];
  if (!w || typeof w.used_percent !== "number") return null;
  return { pct: Math.round(w.used_percent), weekly: Boolean(weekly) };
}

function codexLimited(a: CodexAccount): boolean {
  return (a.windows || []).some((w) => typeof w.used_percent === "number" && w.used_percent >= 100);
}

function codexMuted(a: CodexAccount): boolean {
  return !a.signed_in || Boolean(a.disabled) || codexLimited(a);
}

function codexNote(a: CodexAccount): string {
  if (!a.signed_in) return "Signed out";
  if (a.disabled) return "Disabled";
  if (codexLimited(a)) return "Limit reached";
  const used = codexWeekUsed(a);
  const usage = used ? used.pct + (used.weekly ? "% used this week" : "% used") : "";
  return [a.plan || "", usage].filter(Boolean).join(" · ");
}

/* A named Codex account without its own CODEX_HOME cannot start, so it is not
   offered (the built-in one runs plain codex). */
function codexLaunchable(a: CodexAccount): boolean {
  return a.builtin || Boolean(a.home);
}

function baseName(path: string): string {
  if (!path) return "~";
  const task = taskWorktree(path) === path ? taskFolderLabel(path) : "";
  if (task) return task;
  const parts = path.replace(/\/+$/, "").split("/");
  return parts[parts.length - 1] || path;
}

/* The three account kinds the launcher lists, read through one shape. */
type LauncherAccount = ClaudeAccount | AntigravityAccount | CodexAccount;

function accountLabel(a: LauncherAccount): string {
  return "display_name" in a ? a.display_name : codexTitle(a);
}

function accountFields(a: LauncherAccount): (string | undefined)[] {
  return [accountLabel(a), a.name, a.email, a.label, "plan" in a ? a.plan : "", "tier" in a ? a.tier : ""];
}

function accountOfKind(program: AccountProgram, a: LauncherAccount): string {
  if (program === "claude") return claudeNote(a as ClaudeAccount);
  if (program === "agy") return agyNote(a as AntigravityAccount);
  return codexNote(a as CodexAccount);
}

function accountMuted(program: AccountProgram, a: LauncherAccount): boolean {
  if (program === "claude") return claudeMuted(a as ClaudeAccount);
  if (program === "agy") return agyMuted(a as AntigravityAccount);
  return codexMuted(a as CodexAccount);
}

function matches(fields: (string | undefined | null)[], query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return fields.some((f) => (f || "").toLowerCase().includes(q));
}

/* The sessions on screen in the layout, each with its space's name, in
   layout order. */
function layoutSessions(layout: WbLayout): { id: string; space: string }[] {
  const out: { id: string; space: string }[] = [];
  const seen = new Set<string>();
  for (const space of layout.spaces) {
    for (const tab of space.tabs) {
      for (const id of tabSessions(tab)) {
        if (seen.has(id)) continue;
        seen.add(id);
        out.push({ id, space: space.name });
      }
    }
  }
  return out;
}

function sessionFolder(s: WorkbenchSession): string {
  return s.work_dir || s.cwd || s.dir || "";
}

/* The input is found by id, not a ref: the rows' handlers are built while
   rendering (react-hooks/refs). Only one launcher is open at a time. */
const INPUT_ID = "wbl-input";

function inputEl(): HTMLInputElement | null {
  return document.getElementById(INPUT_ID) as HTMLInputElement | null;
}

function focusInput(): void {
  inputEl()?.focus({ preventScroll: true });
}

function rowId(key: string): string {
  return "wbl-row-" + key.replace(/[^A-Za-z0-9_-]/g, "_");
}

function openFolders(layout: WbLayout, sessions: Record<string, WorkbenchSession>): LauncherFolder[] {
  const out = new Map<string, LauncherFolder>();
  for (const sp of layout.spaces) {
    for (const id of sp.tabs.flatMap(tabSessions)) {
      const path = sessions[id] ? sessionFolder(sessions[id]) : "";
      if (path && !out.has(path)) out.set(path, { path, label: baseName(path), detail: spaceLabel(sp, sessions), color: sp.color });
    }
  }
  return [...out.values()];
}

/* `path` leads the list, also when no terminal is open in it. */
function withFolder(folders: LauncherFolder[], path: string): LauncherFolder[] {
  if (!path) return folders;
  return [folders.find((f) => f.path === path) ?? { path, label: baseName(path) }, ...folders.filter((f) => f.path !== path)];
}

function firstFolder(folders: LauncherFolder[], defaultDir: string): string {
  if (folders.some((f) => f.path === defaultDir)) return defaultDir;
  return folders[0]?.path ?? defaultDir;
}

/* Spec 91: how long ago a recent folder was used. */
export function ago(iso: string, now = Date.now()): string {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return "";
  const min = Math.max(0, Math.round((now - t) / 60_000));
  if (min < 1) return "just now";
  if (min < 60) return min + "m ago";
  const h = Math.round(min / 60);
  if (h < 24) return h + "h ago";
  const d = Math.round(h / 24);
  if (d === 1) return "yesterday";
  if (d < 7) return d + "d ago";
  const w = Math.round(d / 7);
  if (w < 5) return w === 1 ? "last week" : w + " weeks ago";
  const m = Math.round(d / 30);
  return m <= 1 ? "last month" : m + " months ago";
}

/* Spec 91 REQ-WNS-006: a query starting with ~ or / is a path. */
export function isPathQuery(query: string): boolean {
  const q = query.trim();
  return q.startsWith("~") || q.startsWith("/");
}

/* The folder a typed path lists, and the start of the name to match there. */
export function splitPath(query: string): { parent: string; prefix: string } {
  const q = query.trim();
  if (q === "~") return { parent: "~", prefix: "" };
  const i = q.lastIndexOf("/");
  if (i < 0) return { parent: "~", prefix: q };
  return { parent: q.slice(0, i + 1), prefix: q.slice(i + 1) };
}

/* Spec 91 REQ-WNS-031: the row the launcher selects first. */
export function preferredProgram(s: NewSpaceSettings | null, mode: LauncherMode): LaunchProgram {
  if (mode === "space" && s?.start === "shell") return "shell";
  const pick = s ? (s.agent === "last" ? s.last_program : s.agent) : "";
  if (pick) return pick;
  return mode === "space" ? "claude" : "shell";
}

function childDisplay(list: WorkbenchFolderList, name: string): string {
  return (list.display === "~" ? "~/" : list.display.replace(/\/$/, "") + "/") + name;
}

/* The display path of the folder above a listed folder; "" when there is no
   parent (home or root). */
function parentDisplay(list: WorkbenchFolderList): string {
  if (!list.parent) return "";
  const display = list.display.replace(/\/+$/, "");
  if (!display || display === "~") return "";
  const i = display.lastIndexOf("/");
  if (i < 0) return "";
  return i === 0 ? "/" : display.slice(0, i);
}

function parentQuery(display: string): string {
  return display === "/" ? "/" : display + "/";
}

interface FolderInfo {
  label: string;
  detail?: string;
  meta?: string;
  git?: boolean;
  color?: string;
  display?: string;
}

export function NewTerminalLauncher(props: NewTerminalLauncherProps): JSX.Element | null {
  if (!props.open) return null;
  return <LauncherDialog {...props} />;
}

function LauncherDialog({
  onClose,
  defaultDir,
  folders,
  sessions,
  layout,
  onLaunch,
  onJump,
  onJumpRemote,
  onNewWorktree,
  onAllWorktrees,
  phone = false,
  mode = "terminal",
  fixedFolder = false,
  spaceFolders = [],
  defaultDevice,
  defaultDeviceName,
  foldersDevice,
  remoteDevices = [],
}: NewTerminalLauncherProps) {
  const space = mode === "space";
  const onlineDevices = useOnlineDevices().filter((d) => hasDeviceFeature(d, "workbench"));
  /* The laptop everything here acts on. It changes only when the owner picks
     another one: when it goes offline the launcher waits for it and starts
     nothing (REQ-MDV-032, REQ-MDV-033). */
  const [target, setTarget] = useState<{ id: string; name: string } | undefined>(
    defaultDevice ? { id: defaultDevice, name: defaultDeviceName || "Laptop" } : undefined
  );
  const effectiveDeviceId = target?.id;
  const targetOnline = target ? onlineDevices.find((d) => d.id === target.id) : undefined;
  const offline = Boolean(target) && !targetOnline;
  const targetName = targetOnline?.name || remoteDevices.find((d) => d.deviceId === target?.id)?.deviceName || target?.name || "";
  const [deviceMenuOpen, setDeviceMenuOpen] = useState(false);
  const deviceBtnRef = useRef<HTMLButtonElement>(null);
  /* The folders of a laptop: the page's own list for the one on screen, else
     those of its open terminals, the shown one first. */
  const foldersOf = (id: string | undefined): { first: string; cwd?: string; folders: LauncherFolder[]; spaces: LauncherFolder[] } => {
    if (id === foldersDevice) return { first: firstFolder(folders, defaultDir), folders, spaces: spaceFolders };
    const at = id ? remoteDevices.find((d) => d.deviceId === id) : { layout, sessions };
    if (!at) return { first: "", folders: [], spaces: [] };
    const sp = pickSpace(at.layout);
    const list = openFolders(at.layout, at.sessions);
    const cwd = sp ? spaceCwd(sp, at.sessions) : "";
    const first = parentDir(cwd, id) || sp?.dir || list[0]?.path || "";
    return { first, cwd, folders: withFolder(list, first), spaces: list };
  };
  const { first: firstDir, cwd: firstCwd, folders: activeFolders, spaces: activeSpaceFolders } = foldersOf(effectiveDeviceId);
  /* The page resolves the folders of the laptop on screen; another one's are
     resolved here, to know the main checkout of a worktree. */
  const elsewhere = effectiveDeviceId !== foldersDevice;
  useGitResolve(elsewhere && !offline && !space && firstCwd ? [firstCwd] : [], { device: effectiveDeviceId });

  const [query, setQuery] = useState("");
  const [dir, setDir] = useState(() => (space && cacheOf(defaultDevice).recent?.[0]?.path) || (space && !defaultDevice ? "" : foldersOf(defaultDevice).first));
  const [dirPicked, setDirPicked] = useState(false);
  const [settings, setSettings] = useState<NewSpaceSettings | null>(cacheOf(defaultDevice).settings);
  /* New space opens on the folder list (step 1); ⌘T on START. */
  const [activeKey, setActiveKey] = useState<string>(() => (space ? "" : "p:" + preferredProgram(settings, mode)));
  const [lastStart, setLastStart] = useState<string>(() => "p:" + preferredProgram(settings, mode));
  const [moved, setMoved] = useState(false); // any row picked by the owner
  const [startPicked, setStartPicked] = useState(false); // a START row picked
  const [expanded, setExpanded] = useState<Partial<Record<AccountProgram, boolean>>>({});
  const [claude, setClaude] = useState<ClaudeAccount[] | null>(cacheOf(defaultDevice).claude);
  const [agy, setAgy] = useState<AntigravityStatus | null>(cacheOf(defaultDevice).agy);
  const [codex, setCodex] = useState<CodexStatus | null>(cacheOf(defaultDevice).codex);
  const [recent, setRecent] = useState<WorkbenchRecentFolder[] | null>(cacheOf(defaultDevice).recent);
  const [view, setView] = useState<LauncherView>(space ? "folders" : "all");
  const [agyUnknown, setAgyUnknown] = useState<string>();
  const [codexUnknown, setCodexUnknown] = useState<string>();
  const [browse, setBrowse] = useState<WorkbenchFolderList | null>(null);
  const [pathList, setPathList] = useState<{ parent: string; list: WorkbenchFolderList | null; error: string } | null>(null);
  const listId = "wbl-list";

  const selectTargetDevice = (next: { id: string; name: string } | undefined) => {
    if (next?.id === target?.id) return;
    const cache = cacheOf(next?.id);
    setTarget(next);
    setBrowse(null);
    setPathList(null);
    setDirPicked(false);
    setDir((space && cache.recent?.[0]?.path) || (space && !next ? "" : foldersOf(next?.id).first));
    setClaude(cache.claude);
    setAgy(cache.agy);
    setCodex(cache.codex);
    setSettings(cache.settings);
    setRecent(cache.recent);
    setExpanded({});
    if (view === "browse") setView(space ? "folders" : "all");
    if (!phone) focusInput();
  };

  /* Focus the input, and give focus back to where it was when the launcher
     is dismissed (not after a launch or jump: the page focuses that pane). */
  useEffect(() => {
    const prev = document.activeElement;
    restoreFocus = true;
    if (!phone) focusInput();
    return () => {
      if (restoreFocus && prev instanceof HTMLElement && prev.isConnected) prev.focus({ preventScroll: true });
    };
    // Focus once, on open: the launcher closes before `phone` could change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (offline) return;
    let alive = true;
    const device = effectiveDeviceId;
    const cache = cacheOf(device);
    /* A linked laptop with an older Lana does not tell its accounts: every
       agent is offered there, on its default account. */
    const unknown = Boolean(device);
    getClaudeAgent(device)
      .then((st) => {
        cache.claude = sortAccounts(st.accounts || []);
        if (alive) setClaude(cache.claude);
      })
      .catch(() => {});
    getAntigravity(device)
      .then((st) => {
        cache.agy = { ...st, accounts: sortAccounts(st.accounts || []) };
        if (alive) setAgy(cache.agy);
      })
      .catch(() => {
        if (alive && unknown) setAgyUnknown(device);
      });
    getCodex(device)
      .then((st) => {
        cache.codex = { ...st, accounts: sortCodexAccounts(st.accounts || []) };
        if (alive) setCodex(cache.codex);
      })
      .catch(() => {
        if (alive && unknown) setCodexUnknown(device);
      });
    Promise.resolve()
      .then(() => getNewSpaceSettings(device))
      .then((st) => {
        if (!st || typeof st !== "object") return;
        const value: NewSpaceSettings = { ...NEW_SPACE_DEFAULTS, ...st, last_accounts: st.last_accounts || {} };
        cache.settings = value;
        if (alive) setSettings(value);
      })
      .catch(() => {});
    if (space) {
      Promise.resolve()
        .then(() => getRecentFolders(device))
        .then((st) => {
          cache.recent = Array.isArray(st?.folders) ? st.folders : [];
          if (alive) setRecent(cache.recent);
        })
        .catch(() => {
          if (alive) setRecent([]);
        });
    }
    return () => {
      alive = false;
    };
    // Read on open and when target device changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [effectiveDeviceId, offline]);

  /* REQ-WNS-031: once the settings arrive, select the preferred row unless
     the owner already moved. REQ-WNS-004: the newest recent folder is the
     first folder of a new space unless one was picked. */
  const preferredKey = "p:" + preferredProgram(settings, mode);
  if (!startPicked && lastStart !== preferredKey) setLastStart(preferredKey);
  if (!moved && view === "all" && activeKey !== preferredKey) setActiveKey(preferredKey);
  const newestRecent = recent?.[0]?.path ?? "";
  if (space && !dirPicked && newestRecent && dir !== newestRecent) setDir(newestRecent);
  if (!space && !dirPicked && elsewhere && firstDir && dir !== firstDir) setDir(firstDir);

  const pathMode = space && view !== "browse" && isPathQuery(query);
  const pathParts = pathMode ? splitPath(query) : null;
  const pathParent = pathParts?.parent ?? "";
  useEffect(() => {
    if (!pathParent) return;
    let alive = true;
    listWorkbenchFolders(pathParent, effectiveDeviceId)
      .then((list) => {
        if (alive) setPathList({ parent: pathParent, list, error: "" });
      })
      .catch((err: unknown) => {
        const status = err instanceof ApiError ? err.status : 0;
        const error = status === 403 ? "Only folders inside your home folder" : status === 404 ? "No such folder" : "Could not read this folder";
        if (alive) setPathList({ parent: pathParent, list: null, error });
      });
    return () => {
      alive = false;
    };
  }, [pathParent, effectiveDeviceId]);
  const pathNow = pathList && pathList.parent === pathParent ? pathList : null;
  const pathTitle = pathNow?.list ? "In " + pathNow.list.display : "Folders";
  const pathUpDisplay = pathNow?.list ? parentDisplay(pathNow.list) : "";

  const claudeList = useMemo(() => claude ?? [], [claude]);
  const agyList = useMemo(() => (agy?.accounts ?? []).filter(agyLaunchable), [agy]);
  const codexList = useMemo(() => (codex?.accounts ?? []).filter(codexLaunchable), [codex]);
  const claudeBest = useMemo(() => {
    const name = mostRoom(claudeList);
    return claudeList.find((a) => a.name === name) ?? null;
  }, [claudeList]);
  const agyBest = useMemo(() => {
    const name = agyMostRoom(agyList);
    return agyList.find((a) => a.name === name) ?? null;
  }, [agyList]);
  const agyInstalled = Boolean(agy?.installed) || Boolean(target && agyUnknown === target.id);
  const codexInstalled = Boolean(codex?.installed) || Boolean(target && codexUnknown === target.id);

  const accountsOf = (program: LaunchProgram): LauncherAccount[] =>
    program === "claude" ? claudeList : program === "agy" ? agyList : program === "codex" ? codexList : [];

  /* REQ-WNS-031: the account Enter on an agent row uses: the last one for
     "last" when it is still offered and usable, else the one with the most
     room (Codex: its built-in account). */
  const lastAccount = (program: AccountProgram): LauncherAccount | null => {
    if (settings?.account !== "last") return null;
    const name = settings.last_accounts?.[program];
    if (!name) return null;
    const a = accountsOf(program).find((x) => x.name === name);
    return a && !accountMuted(program, a) ? a : null;
  };
  const defaultAccount = (program: LaunchProgram): LauncherAccount | null => {
    if (program === "shell") return null;
    const last = lastAccount(program);
    if (last) return last;
    return program === "claude" ? claudeBest : program === "agy" ? agyBest : null;
  };

  /* Folder labels for every folder the launcher can show. */
  const info = new Map<string, FolderInfo>();
  for (const f of activeFolders) info.set(f.path, { label: f.label, detail: f.detail, color: f.color, git: true });
  for (const f of activeSpaceFolders) if (!info.has(f.path)) info.set(f.path, { label: f.label, detail: f.detail, color: f.color, git: true });
  for (const r of recent ?? []) {
    info.set(r.path, {
      label: baseName(r.path),
      detail: [r.display, r.branch].filter(Boolean).join(" · "),
      meta: ago(r.used_at),
      git: r.git,
      display: r.display,
    });
  }
  for (const list of [pathNow?.list, browse]) {
    if (!list) continue;
    for (const e of list.entries) {
      if (info.has(e.path) && !info.get(e.path)?.display) continue;
      info.set(e.path, { label: e.name, detail: e.git ? ["git", e.branch].filter(Boolean).join(" · ") : "", git: e.git, display: childDisplay(list, e.name) });
    }
  }
  const folderLabel = dir ? (info.get(dir)?.label ?? baseName(dir)) : "~";
  const folder = activeFolders.find((f) => f.path === dir);

  const descOf = (program: AccountProgram): string => {
    const a = defaultAccount(program);
    if (program === "codex") {
      if (a) return "Account " + accountLabel(a) + (codexNote(a as CodexAccount) ? " · " + codexNote(a as CodexAccount) : "");
      const builtin = codexList.find((x) => x.builtin) ?? null;
      return builtin ? (builtin.signed_in ? "Built-in account" : "Sign in on the Router page") : "OpenAI Codex";
    }
    if (!a) return "Default account";
    const note = program === "claude" ? claudeWeekUsed(a as ClaudeAccount) : null;
    if (program === "claude") return "Account " + accountLabel(a) + (note !== null ? " · " + note + "% used this week" : "");
    const used = agyWeekUsed(a as AntigravityAccount);
    return "Account " + accountLabel(a) + (used ? " · " + used.pct + (used.weekly ? "% used this week" : "% used") : "");
  };

  /* REQ-WNS-006: with a typed path, START launches in that folder when it
     exists. */
  const typedTarget = (() => {
    if (!pathMode || !pathNow?.list) return "";
    const q = query.trim();
    if (q === "~" || q.endsWith("/")) return pathNow.list.path;
    const name = pathParts?.prefix ?? "";
    return pathNow.list.entries.find((e) => e.name === name)?.path ?? "";
  })();
  const launchDir = typedTarget || dir;
  const launchLabel = typedTarget ? (info.get(typedTarget)?.label ?? baseName(typedTarget)) : folderLabel;

  const searching = query.trim() !== "";
  /* In path mode START stays unfiltered (REQ-WNS-006). */
  const startQuery = pathMode ? "" : query;
  const startSearching = startQuery.trim() !== "";

  const programs: { program: LaunchProgram; label: string; desc: string; icon: string }[] = [
    { program: "shell", label: "Shell", desc: "Shell in " + launchLabel, icon: "square-terminal" },
    { program: "claude", label: "Claude Code", desc: descOf("claude"), icon: "sparkles" },
  ];
  if (agyInstalled) programs.push({ program: "agy", label: "Antigravity", desc: descOf("agy"), icon: "zap" });
  if (codexInstalled) programs.push({ program: "codex", label: "Codex", desc: descOf("codex"), icon: "sparkles" });

  const jumpRows = useMemo(() => {
    const all: Array<{ id: string; space: string; deviceId?: string; deviceName?: string; session: WorkbenchSession }> = [
      ...layoutSessions(layout)
        .filter((x) => sessions[x.id])
        .map((x) => ({ id: x.id, space: x.space, session: sessions[x.id]! })),
      ...remoteDevices.flatMap((dev) =>
        layoutSessions(dev.layout)
          .filter((x) => dev.sessions[x.id])
          .map((x) => ({
            id: x.id,
            space: x.space,
            deviceId: dev.deviceId,
            deviceName: dev.deviceName,
            session: dev.sessions[x.id]!,
          }))
      ),
    ];
    if (!searching) return all.filter((x) => statusOf(x.session) === "blocked").slice(0, JUMP_MAX);
    return all
      .filter((x) => {
        const s = x.session;
        return matches(
          [sessionTitle(s), programName(s), s.agent, sessionFolder(s), baseName(sessionFolder(s)), x.space, x.deviceName],
          query
        );
      })
      .slice(0, JUMP_MAX);
  }, [layout, sessions, remoteDevices, searching, query]);

  /* The rows on screen, in order. */
  const rows: Row[] = [];
  if (view === "all") {
    for (const p of programs) {
      const accounts = accountsOf(p.program).filter((a) => matches(accountFields(a), startQuery));
      const own = matches([p.label, p.desc, p.program], startQuery);
      if (!own && !(startSearching && accounts.length)) continue;
      rows.push({ key: "p:" + p.program, group: "start", kind: "program", program: p.program });
      if (p.program === "shell") continue;
      const showAll = expanded[p.program];
      const list = showAll ? accountsOf(p.program) : startSearching && !own ? accounts : [];
      for (const a of list) {
        rows.push({ key: "a:" + p.program + ":" + a.name, group: "start", kind: "account", program: p.program, account: a.name });
      }
    }
  }
  if (!space) {
    for (const f of fixedFolder ? [] : activeFolders) {
      if (matches([f.label, f.detail, f.path], query)) rows.push({ key: "f:" + f.path, group: "folder", kind: "folder", path: f.path });
    }
    /* The Worktrees tab is the shown laptop's. */
    if (!fixedFolder && effectiveDeviceId === foldersDevice && !offline) {
      if (matches(["All worktrees…"], query)) rows.push({ key: "x:all", group: "folder", kind: "all-worktrees" });
      if (matches(["New worktree…", "Branch from the base branch"], query)) rows.push({ key: "x:new", group: "folder", kind: "new-worktree" });
    }
    for (const j of jumpRows) {
      rows.push({
        key: j.deviceId ? `j:${j.deviceId}:${j.id}` : "j:" + j.id,
        group: "jump",
        kind: "jump",
        session: j.id,
        deviceId: j.deviceId,
      });
    }
  } else if (pathMode) {
    if (typedTarget) rows.push({ key: "t:use", group: "path", kind: "path-use" });
    const prefix = (pathParts?.prefix ?? "").toLowerCase();
    for (const e of pathNow?.list?.entries ?? []) {
      if (e.name.toLowerCase().startsWith(prefix)) rows.push({ key: "t:" + e.path, group: "path", kind: "pick", path: e.path });
    }
  } else if (view === "browse") {
    if (browse) {
      if (!searching) {
        rows.push({ key: "b:use", group: "browse", kind: "browse-use" });
        if (browse.parent) rows.push({ key: "b:up", group: "browse", kind: "browse-up" });
      }
      for (const e of browse.entries) {
        if (matches([e.name], query)) rows.push({ key: "e:" + e.path, group: "browse", kind: "browse-entry", path: e.path });
      }
    }
  } else if (view === "folders") {
    /* Step 1 of New space (REQ-WNS-004/005): recent folders, the folders of
       the open spaces, Browse… and Type a path. */
    for (const r of recent ?? []) {
      if (matches([baseName(r.path), r.display, r.branch], query)) rows.push({ key: "r:" + r.path, group: "recent", kind: "pick", path: r.path });
    }
    const recentPaths = new Set((recent ?? []).map((r) => r.path));
    for (const f of activeSpaceFolders) {
      if (recentPaths.has(f.path) || !matches([f.label, f.detail, f.path], query)) continue;
      rows.push({ key: "s:" + f.path, group: "spaces", kind: "pick", path: f.path });
    }
    if (matches(["Browse…", target ? "Any folder on " + targetName : "Browse folders"], query)) {
      rows.push({ key: "x:browse", group: "elsewhere", kind: "browse" });
    }
    if (matches(["Type a path"], query)) rows.push({ key: "x:path", group: "elsewhere", kind: "type-path" });
  }

  const active = rows.find((r) => r.key === activeKey) ?? rows[0];
  const activeIndex = active ? rows.indexOf(active) : -1;

  /* Keep the selected row in view. */
  useEffect(() => {
    if (!active) return;
    document.getElementById(rowId(active.key))?.scrollIntoView?.({ block: "nearest" });
  }, [active]);

  const select = (row: Row | undefined) => {
    if (!row) return;
    setMoved(true);
    setActiveKey(row.key);
    if (row.group === "start") {
      setStartPicked(true);
      setLastStart(row.key);
    }
  };

  /* REQ-WNS-032: remember what was launched, for the next launcher. */
  const remember = (req: LaunchRequest) => {
    const device = req.device;
    const patch: Partial<NewSpaceSettings> = { last_program: req.program };
    if (req.program !== "shell" && req.account) patch.last_accounts = { [req.program]: req.account };
    rememberLocally(patch, device);
    Promise.resolve()
      .then(() => setNewSpaceSettings(patch, device))
      .catch(() => {});
  };

  const launch = (req: LaunchRequest) => {
    if (offline) return;
    skipFocusRestore();
    if (effectiveDeviceId) req.device = effectiveDeviceId;
    remember(req);
    onLaunch(req);
    onClose();
  };

  const splitOf = (e: { metaKey: boolean; ctrlKey: boolean; altKey: boolean }): LaunchRequest["split"] =>
    phone || space ? undefined : e.metaKey || e.ctrlKey ? "row" : e.altKey ? "col" : undefined;
  /* REQ-WNS-003: Agent + shell adds a shell beside the agent; ⌘⏎ flips it
     for one launch. */
  const besideOf = (program: LaunchProgram, e: { metaKey: boolean; ctrlKey: boolean }): boolean => {
    if (!space || program === "shell") return false;
    const setting = settings?.start === "agent_shell";
    return phone ? setting : setting !== (e.metaKey || e.ctrlKey);
  };
  /* The filter takes the focus back after a pick, except on a phone, where
     that would raise the on-screen keyboard over the sheet. */
  const refocus = () => {
    if (!phone) focusInput();
  };

  const backToStart = () => {
    const back = rows.find((r) => r.key === lastStart) ?? rows.find((r) => r.group === "start");
    setActiveKey(back ? back.key : lastStart);
  };

  /* Sets the space's folder and goes back to START (REQ-WNS-004). */
  const choose = (path: string) => {
    setDir(path);
    setDirPicked(true);
    setView("all");
    setQuery("");
    setActiveKey(lastStart);
    refocus();
  };

  const openBrowse = (path: string) => {
    listWorkbenchFolders(path || "~", effectiveDeviceId)
      .then((list) => {
        setBrowse(list);
        setView("browse");
        setQuery("");
        setActiveKey(list.entries[0] ? "e:" + list.entries[0].path : "b:use");
        refocus();
      })
      .catch(() => {});
  };

  /* Opens a listed folder in path mode: its subfolders are listed and the
     "Use" row of that folder is selected. */
  const openPathFolder = (path: string) => {
    const shown = info.get(path)?.display;
    if (!shown) return;
    setMoved(true);
    setQuery(shown + "/");
    setActiveKey("t:use");
    refocus();
  };

  const goUpPath = () => {
    if (!pathUpDisplay) return;
    setMoved(true);
    setQuery(parentQuery(pathUpDisplay));
    setActiveKey("t:use");
    refocus();
  };

  const activate = (row: Row, mods: { metaKey: boolean; ctrlKey: boolean; altKey: boolean }) => {
    const split = splitOf(mods);
    switch (row.kind) {
      case "program": {
        const req: LaunchRequest = { program: row.program, dir: launchDir };
        const acc = defaultAccount(row.program);
        if (acc) req.account = acc.name;
        if (split) req.split = split;
        if (besideOf(row.program, mods)) req.shellBeside = true;
        launch(req);
        return;
      }
      case "account": {
        const req: LaunchRequest = { program: row.program, dir: launchDir, account: row.account };
        if (split) req.split = split;
        if (besideOf(row.program, mods)) req.shellBeside = true;
        launch(req);
        return;
      }
      case "folder": {
        setDir(row.path);
        backToStart();
        refocus();
        return;
      }
      case "pick":
        if (row.group === "path") {
          openPathFolder(row.path);
          return;
        }
        choose(row.path);
        return;
      case "browse-entry":
        choose(row.path);
        return;
      case "browse-use":
        if (browse) choose(browse.path);
        return;
      case "path-use":
        if (typedTarget) choose(typedTarget);
        return;
      case "browse-up":
        if (browse?.parent) openBrowse(browse.parent);
        return;
      case "browse":
        openBrowse(dir || "~");
        return;
      case "type-path":
        setQuery("~/");
        refocus();
        return;
      case "all-worktrees":
        skipFocusRestore();
        onAllWorktrees();
        onClose();
        return;
      case "new-worktree":
        skipFocusRestore();
        onNewWorktree();
        onClose();
        return;
      case "jump":
        skipFocusRestore();
        if (row.deviceId) {
          onJumpRemote?.(row.deviceId, row.session);
        } else {
          onJump(row.session);
        }
        onClose();
        return;
    }
  };

  const groupOrder: GroupId[] = GROUP_ORDER.filter((g) => rows.some((r) => r.group === g));

  const moveGroup = (step: 1 | -1) => {
    if (!groupOrder.length) return;
    const at = active ? groupOrder.indexOf(active.group) : -1;
    const next = groupOrder[(at + step + groupOrder.length) % groupOrder.length];
    if (next === "folder") {
      select(rows.find((r) => r.kind === "folder" && r.path === dir) ?? rows.find((r) => r.group === "folder"));
    } else if (next === "recent") {
      select(rows.find((r) => r.kind === "pick" && r.path === dir) ?? rows.find((r) => r.group === "recent"));
    } else {
      select(rows.find((r) => r.group === next));
    }
  };

  const toggleAccounts = (program: AccountProgram, open?: boolean) => {
    setExpanded((e) => ({ ...e, [program]: open ?? !e[program] }));
  };

  const showView = (next: LauncherView) => {
    setView(next);
    setQuery("");
    if (next === "all") setActiveKey(lastStart);
    else setActiveKey("");
    refocus();
  };

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      /* New space: esc steps back (START → folders, Browse → folders, a
         query → none) before it closes. */
      if (space && (view !== "folders" || query)) {
        showView("folders");
        return;
      }
      onClose();
      return;
    }
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (!rows.length) return;
      const step = e.key === "ArrowDown" ? 1 : -1;
      select(rows[(activeIndex + step + rows.length) % rows.length]);
      return;
    }
    if (e.key === "Tab") {
      e.preventDefault();
      /* REQ-WNS-006: Tab completes a typed path. */
      if (pathMode && active?.kind === "pick") {
        const shown = info.get(active.path)?.display;
        if (shown) setQuery(shown + "/");
        return;
      }
      moveGroup(e.shiftKey ? -1 : 1);
      return;
    }
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      const input = inputEl();
      const atEnd = !input || document.activeElement !== input || input.selectionStart === input.value.length;
      const atStart = !input || document.activeElement !== input || input.selectionStart === 0;
      /* REQ-WNS-007: → opens a folder, ← goes up. */
      if (view === "browse") {
        if (e.key === "ArrowRight" && atEnd && active?.kind === "browse-entry") {
          e.preventDefault();
          openBrowse(active.path);
        } else if (e.key === "ArrowLeft" && atStart && browse?.parent) {
          e.preventDefault();
          openBrowse(browse.parent);
        }
        return;
      }
      /* Path mode: ← at the start of the input goes up one folder. */
      if (pathMode && e.key === "ArrowLeft" && atStart && pathUpDisplay) {
        e.preventDefault();
        goUpPath();
        return;
      }
      if (!active || !atEnd) return;
      if (e.key === "ArrowRight" && active.kind === "program" && active.program !== "shell") {
        e.preventDefault();
        toggleAccounts(active.program, true);
        return;
      }
      if (e.key === "ArrowLeft" && (active.kind === "account" || (active.kind === "program" && active.program !== "shell"))) {
        if (active.kind === "program" && !expanded[active.program as AccountProgram]) return;
        e.preventDefault();
        const program = active.program as AccountProgram;
        toggleAccounts(program, false);
        select(rows.find((r) => r.key === "p:" + program));
      }
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      if (active) activate(active, e);
    }
  };

  const rowProps = (row: Row) => ({
    id: rowId(row.key),
    "data-key": row.key,
    role: "option" as const,
    "aria-selected": row === active,
    className: "wbl-row" + (row === active ? " is-active" : ""),
    onMouseMove: () => {
      if (row !== active) select(row);
    },
    onMouseDown: (e: ReactMouseEvent) => e.preventDefault(),
    onClick: (e: ReactMouseEvent) => activate(row, e),
  });

  const enterKbd = <kbd className="wbl-kbd wbl-enter">⏎</kbd>;
  const checkMark = (
    <span className="wbl-check" aria-label="Chosen folder">
      <Ic name="check" size={14} />
    </span>
  );

  const renderRow = (row: Row) => {
    const on = row === active;
    if (row.kind === "program") {
      const p = programs.find((x) => x.program === row.program)!;
      const expandable = row.program !== "shell" && accountsOf(row.program).length > 0;
      const open = row.program !== "shell" && expanded[row.program];
      const last = settings?.last_program === row.program;
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className={"wbl-tile wbl-tile-" + row.program}>
            {row.program === "shell" ? <Ic name={p.icon} size={16} /> : <AgentLogo agent={row.program} size={17} />}
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{p.label}</span>
            <span className="wbl-desc">{p.desc}</span>
          </span>
          {last ? <span className="wbl-tag">Last used</span> : null}
          {on ? enterKbd : null}
          {expandable ? (
            <button
              type="button"
              className="wbl-chev"
              aria-label={(open ? "Hide " : "Choose ") + p.label + " account"}
              aria-expanded={Boolean(open)}
              tabIndex={-1}
              onClick={(e) => {
                e.stopPropagation();
                toggleAccounts(row.program as AccountProgram);
                select(row);
                refocus();
              }}
            >
              <Ic name={open ? "chevron-down" : "chevron-right"} size={14} />
            </button>
          ) : null}
        </div>
      );
    }
    if (row.kind === "account") {
      const a = accountsOf(row.program).find((x) => x.name === row.account);
      if (!a) return null;
      const parentLabel = row.program === "claude" ? "Claude Code" : row.program === "agy" ? "Antigravity" : "Codex";
      const muted = accountMuted(row.program, a);
      const note = accountOfKind(row.program, a);
      const best = (row.program === "claude" ? claudeBest : row.program === "agy" ? agyBest : null)?.name === a.name;
      const props = rowProps(row);
      return (
        <div key={row.key} {...props} className={props.className + " wbl-sub" + (muted ? " is-muted" : "")}>
          <span className="wbl-sub-label">{accountLabel(a)}</span>
          <span className="wbl-desc">{[parentLabel, note].filter(Boolean).join(" · ")}</span>
          {best && !muted ? <span className="wbl-tag wbl-tag-room">Most room</span> : null}
          {on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "folder") {
      const f = activeFolders.find((x) => x.path === row.path)!;
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className="wbl-tile wbl-tile-folder" style={f.color ? { color: f.color } : undefined}>
            <Ic name="folder-git-2" size={16} />
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{f.label}</span>
            {f.detail ? <span className="wbl-desc">{f.detail}</span> : null}
          </span>
          {row.path === dir ? checkMark : null}
          {on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "pick" || row.kind === "browse-entry") {
      const f = info.get(row.path) ?? { label: baseName(row.path) };
      const entry = row.kind === "browse-entry";
      const typed = row.group === "path";
      const props = rowProps(row);
      return (
        <div
          key={row.key}
          {...props}
          className={props.className + (typed ? " wbl-mono" : "")}
          onClick={entry ? () => openBrowse(row.path) : props.onClick}
        >
          <span className="wbl-tile wbl-tile-folder" style={f.color ? { color: f.color } : undefined}>
            {f.git ? <Ic name="folder-git-2" size={16} /> : <Ic name="folder" size={16} />}
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{typed ? f.label + "/" : f.label}</span>
            {f.detail ? <span className="wbl-desc">{f.detail}</span> : null}
          </span>
          {f.meta ? <span className="wbl-meta">{f.meta}</span> : null}
          {!entry && !typed && row.path === dir ? checkMark : null}
          {entry && on ? (
            <span className="wbl-meta">
              <kbd className="wbl-kbd">→</kbd> open <kbd className="wbl-kbd">⏎</kbd> use
            </span>
          ) : null}
          {entry && !on ? <Ic name="chevron-right" size={14} className="wbl-faint" /> : null}
          {typed && on ? <kbd className="wbl-kbd">⇥</kbd> : null}
          {!entry && on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "browse-use" || row.kind === "path-use" || row.kind === "browse-up" || row.kind === "browse" || row.kind === "type-path") {
      const usePath = row.kind === "path-use" ? (info.get(typedTarget)?.display ?? (pathNow?.list?.path === typedTarget ? pathNow.list.display : baseName(typedTarget))) : "";
      const label =
        row.kind === "path-use"
          ? "Use " + usePath
          : row.kind === "browse-use"
          ? "Use " + (browse?.display ?? "this folder")
          : row.kind === "browse-up"
            ? ".."
            : row.kind === "browse"
              ? "Browse…"
              : "Type a path";
      const desc =
        row.kind === "browse-use" || row.kind === "path-use"
          ? "Start the space in this folder"
          : row.kind === "browse-up"
            ? (browse?.display.replace(/\/[^/]+$/, "") || "~")
            : row.kind === "browse"
              ? target
                ? "Any folder on " + targetName
                : "Browse folders"
              : "Starts with ~ or /, Tab completes";
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className={"wbl-tile" + (row.kind === "browse-use" || row.kind === "path-use" ? " wbl-tile-use" : "")}>
            {row.kind === "browse-use" || row.kind === "path-use" ? (
              <Ic name="check" size={16} />
            ) : row.kind === "browse-up" ? (
              <Ic name="corner-left-up" size={16} />
            ) : row.kind === "browse" ? (
              <Ic name="folder-search" size={16} />
            ) : (
              <Ic name="text-cursor-input" size={16} />
            )}
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{label}</span>
            {desc ? <span className="wbl-desc">{desc}</span> : null}
          </span>
          {on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "all-worktrees" || row.kind === "new-worktree") {
      const all = row.kind === "all-worktrees";
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className="wbl-tile">
            <Ic name={all ? "folder-git-2" : "plus"} size={16} />
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{all ? "All worktrees…" : "New worktree…"}</span>
            {all ? null : <span className="wbl-desc">Branch from the base branch</span>}
          </span>
          {on ? enterKbd : null}
        </div>
      );
    }
    const jumpEntry = jumpRows.find((x) => x.id === row.session && x.deviceId === row.deviceId);
    const s = jumpEntry?.session ?? (sessions[row.session] as WorkbenchSession | undefined);
    const folderOf = s ? sessionFolder(s) : "";
    const spaceName = jumpEntry?.space ?? layoutSessions(layout).find((x) => x.id === row.session)?.space;
    const blocked = statusOf(s) === "blocked";
    return (
      <div key={row.key} {...rowProps(row)}>
        <span className="wbl-tile">
          {shownAgent(s) ? <AgentLogo agent={shownAgent(s)} size={17} /> : <Ic name="square-terminal" size={16} />}
        </span>
        <span className="wbl-text">
          <span className="wbl-label">{sessionTitle(s)}</span>
          <span className="wbl-desc">{[programName(s), folderOf ? baseName(folderOf) : "", spaceName].filter(Boolean).join(" · ")}</span>
        </span>
        {jumpEntry?.deviceName ? <LaptopChip name={jumpEntry.deviceName} /> : null}
        {blocked ? <span className="wbl-dot" aria-label="Needs you" /> : null}
        {on ? enterKbd : null}
      </div>
    );
  };

  const group = (id: GroupId, title: string, heading?: ReactNode) => {
    const list = rows.filter((r) => r.group === id);
    if (!list.length) return null;
    return (
      <div className="wbl-group" role="group" aria-label={title}>
        {heading !== undefined ? heading : title ? <div className="wbl-group-h">{title}</div> : null}
        {list.map(renderRow)}
      </div>
    );
  };

  const focusFolders = () => {
    select(rows.find((r) => r.kind === "folder" && r.path === dir) ?? rows.find((r) => r.group === "folder"));
    refocus();
  };

  const devicePicker =
    onlineDevices.length > 0 || target ? (
      <>
        {target ? (
          <button
            ref={deviceBtnRef}
            type="button"
            className={"wbl-folder-chip wbl-device-chip" + (deviceMenuOpen ? " is-open" : "")}
            aria-label={"Target device: on " + targetName}
            aria-haspopup="menu"
            aria-expanded={deviceMenuOpen}
            onClick={() => setDeviceMenuOpen((o) => !o)}
          >
            <Ic name="laptop" size={14} />
            <span className="wbl-chip-label">{"on " + targetName}</span>
            <Ic name="chevron-down" size={12} />
          </button>
        ) : (
          <button
            ref={deviceBtnRef}
            type="button"
            className={"wbl-device-btn" + (deviceMenuOpen ? " is-open" : "")}
            aria-label="Target device"
            aria-haspopup="menu"
            aria-expanded={deviceMenuOpen}
            data-tip="Target device"
            onClick={() => setDeviceMenuOpen((o) => !o)}
          >
            <Ic name="laptop" size={14} />
            <Ic name="chevron-down" size={12} />
          </button>
        )}
        {deviceMenuOpen ? (
          <Menu
            anchorRef={deviceBtnRef}
            open
            onClose={() => setDeviceMenuOpen(false)}
            className="wbl-device-menu"
            width={220}
          >
            <MenuItem
              checked={!effectiveDeviceId}
              onClick={() => {
                setDeviceMenuOpen(false);
                selectTargetDevice(undefined);
              }}
            >
              This device
            </MenuItem>
            {onlineDevices.map((dev) => (
              <MenuItem
                key={dev.id}
                icon="laptop"
                checked={effectiveDeviceId === dev.id}
                onClick={() => {
                  setDeviceMenuOpen(false);
                  selectTargetDevice({ id: dev.id, name: dev.name });
                }}
              >
                {dev.name}
              </MenuItem>
            ))}
          </Menu>
        ) : null}
      </>
    ) : null;

  const crumbs = browse ? browse.display.split("/").filter(Boolean) : [];
  const header = fixedFolder && !space ? (
    <>
      <Ic name="square-terminal" size={16} className="wbl-input-ic" />
      <span className="wbl-in is-fixed">{"Start in " + folderLabel}</span>
    </>
  ) : !space ? (
    <>
      <Ic name="square-terminal" size={16} className="wbl-input-ic" />
      <span className="wbl-in">New terminal in</span>
      <button type="button" className="wbl-folder-chip" onClick={focusFolders} aria-label={"Folder: " + folderLabel}>
        <span style={folder?.color ? { color: folder.color } : undefined}>
          <Ic name="folder-git-2" size={14} />
        </span>
        <span className="wbl-chip-label">{folderLabel}</span>
        <Ic name="chevron-down" size={12} />
      </button>
      {devicePicker}
    </>
  ) : view === "browse" ? (
    <>
      <Ic name="folder-search" size={16} className="wbl-input-ic" />
      <span className="wbl-in">Browse</span>
      <span className="wbl-crumbs" aria-label={"Folder: " + (browse?.display ?? "~")}>
        {crumbs.map((c, i) => (
          <span key={i} className={"wbl-crumb" + (i === crumbs.length - 1 ? " is-last" : "")}>
            {i ? <Ic name="chevron-right" size={12} /> : null}
            {c}
          </span>
        ))}
      </span>
      {devicePicker}
    </>
  ) : (
    <>
      <Ic name="folder-plus" size={16} className="wbl-input-ic" />
      <span className="wbl-in">New space in</span>
      <button
        type="button"
        className={"wbl-folder-chip" + (view === "folders" ? " is-open" : "")}
        onClick={() => showView(view === "folders" ? "all" : "folders")}
        aria-label={"Folder: " + folderLabel}
        aria-expanded={view === "folders"}
      >
        <Ic name="folder-git-2" size={14} />
        <span className="wbl-chip-label">{folderLabel}</span>
        <Ic name={view === "folders" ? "chevron-up" : "chevron-down"} size={12} />
      </button>
      {devicePicker}
    </>
  );

  const placeholder = fixedFolder && !space
    ? "Search agents and accounts"
    : !space
    ? "Search programs, folders, terminals"
    : view === "browse"
      ? "Filter folders"
      : view === "folders"
        ? "Find a folder or type a path"
        : "Search agents and accounts";

  const beside = settings?.start === "agent_shell";
  const enterHint = pathMode && active?.kind === "pick" && active.group === "path" ? "open folder" : view === "folders" ? "choose folder" : "create space";
  const foot = !space ? (
    <>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">↑↓</kbd> move
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">⏎</kbd> open
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">⌘⏎</kbd> split right
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">⌥⏎</kbd> split down
      </span>
      <span className="wbl-spacer" />
      {groupOrder.length > 1 ? <span className="wbl-hint wbl-muted">Tab: next group</span> : null}
    </>
  ) : view === "browse" ? (
    <>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">→</kbd> open
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">←</kbd> up
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">⏎</kbd> use folder
      </span>
      <span className="wbl-spacer" />
      <span className="wbl-hint wbl-muted">esc: back</span>
    </>
  ) : (
    <>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">↑↓</kbd> move
      </span>
      <span className="wbl-hint">
        <kbd className="wbl-kbd">⏎</kbd> {enterHint}
      </span>
      {view === "all" && !phone ? (
        <span className="wbl-hint">
          <kbd className="wbl-kbd">⌘⏎</kbd> {beside ? "agent only" : "+ shell beside"}
        </span>
      ) : null}
      {pathMode ? (
        <span className="wbl-hint">
          <kbd className="wbl-kbd">⇥</kbd> complete
        </span>
      ) : view === "all" ? (
        <span className="wbl-hint">
          <kbd className="wbl-kbd">→</kbd> accounts
        </span>
      ) : null}
      <span className="wbl-spacer" />
      <span className="wbl-hint wbl-muted">{view === "folders" ? "esc: close" : "esc: folder"}</span>
    </>
  );

  return createPortal(
    <>
      <div className="wbl-scrim" onClick={onClose} />
      <div
        className={"wbl-dialog" + (phone ? " is-phone" : "")}
        role="dialog"
        aria-modal="true"
        aria-label={space ? "New space" : "New terminal"}
        onKeyDown={onKeyDown}
      >
        <div className="wbl-input-row">
          {header}
          <input
            id={INPUT_ID}
            className={"wbl-input" + (pathMode ? " wbl-mono" : "")}
            type="text"
            value={query}
            placeholder={placeholder}
            aria-label="Filter"
            aria-controls={listId}
            aria-activedescendant={active ? rowId(active.key) : undefined}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => {
              setQuery(e.target.value);
              /* A typed path in START goes to the folder step. */
              if (space && view === "all" && isPathQuery(e.target.value)) setView("folders");
            }}
          />
          <kbd className="wbl-kbd">esc</kbd>
        </div>
        {offline ? (
          <div className="wbl-offline" role="alert">
            <Ic name="laptop" size={14} />
            <span>{targetName} is offline. Nothing starts until it is back.</span>
            <button type="button" className="btn btn-sm" onClick={() => selectTargetDevice(undefined)}>
              Use this device
            </button>
          </div>
        ) : null}
        <div className="wbl-list" id={listId} role="listbox" aria-label={space ? "New space" : "New terminal"}>
          {group(
            "path",
            pathTitle,
            pathNow?.list && pathUpDisplay ? (
              <div className="wbl-group-h">
                <button type="button" className="wbl-group-back" aria-label={"Up to " + pathUpDisplay} onClick={goUpPath}>
                  <Ic name="arrow-left" size={12} />
                  {pathTitle}
                </button>
              </div>
            ) : undefined,
          )}
          {group("start", "Start")}
          {group("folder", "Folder")}
          {group("recent", "Recent folders")}
          {group("spaces", "In your spaces")}
          {group("elsewhere", "Elsewhere")}
          {group("browse", browse ? "Folders in " + browse.display : "Folders")}
          {group("jump", searching ? "Jump to" : "Needs you")}
          {pathMode && pathNow?.error ? <div className="wbl-empty">{pathNow.error}</div> : null}
          {rows.length || (pathMode && pathNow?.error) ? null : (
            <div className="wbl-empty">{searching ? "Nothing matches “" + query.trim() + "”" : "No folders here"}</div>
          )}
        </div>
        <div className="wbl-foot">{foot}</div>
      </div>
    </>,
    document.body,
  );
}
