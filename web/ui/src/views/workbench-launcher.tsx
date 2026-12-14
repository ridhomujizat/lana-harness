import { useEffect, useMemo, useState, type JSX, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent } from "react";
import { createPortal } from "react-dom";

import {
  getAntigravity,
  getClaudeAgent,
  type AntigravityAccount,
  type AntigravityStatus,
  type ClaudeAccount,
} from "../api/router";
import { getCodex, type CodexAccount, type CodexStatus, type WorkbenchSession } from "../api/workbench";
import { Ic } from "../ui/icons";
import { AgentLogo } from "./agent-logo";
import { agyMostRoom, agyUsed, codexTitle, mostRoom, sortAccounts, sortCodexAccounts } from "./workbench-accounts";
import { programName, sessionTitle, statusOf, tabSessions, type WbLayout } from "./workbench-model";

/* Workbench UX r2: the new terminal launcher (Cmd+T). One dialog picks what
   to start (a shell, Claude Code or Antigravity, optionally on a given
   account), the folder to start it in, or jumps to a terminal that is
   already open. The page creates the session (onLaunch) and focuses one
   (onJump); this component only chooses. */

export type LaunchProgram = "shell" | "claude" | "agy" | "codex";
export interface LaunchRequest {
  program: LaunchProgram;
  dir: string; // folder to start in
  account?: string; // claude or agy account name; undefined = default
  split?: "row" | "col"; // Cmd+Enter = "row" (split right), Alt+Enter = "col" (split down); undefined = new tab
}
export interface LauncherFolder {
  path: string;
  label: string;
  detail?: string;
  color?: string;
}
export interface NewTerminalLauncherProps {
  open: boolean;
  onClose: () => void;
  defaultDir: string; // the focused pane's folder ("" = home)
  folders: LauncherFolder[]; // worktrees/folders in use in the active space (first = default)
  sessions: Record<string, WorkbenchSession>;
  layout: WbLayout;
  onLaunch: (req: LaunchRequest) => void; // the page creates the session
  onJump: (sessionId: string) => void; // focus an existing terminal
  onNewWorktree: () => void;
  onAllWorktrees: () => void;
  /* A phone: a bottom sheet, no split launches (⌘⏎/⌥⏎), and the filter is
     not focused on open, so the on-screen keyboard stays down. */
  phone?: boolean;
}

const JUMP_MAX = 6;

type GroupId = "start" | "folder" | "jump";

type AccountProgram = "claude" | "agy" | "codex";

type Row =
  | { key: string; group: "start"; kind: "program"; program: LaunchProgram }
  | { key: string; group: "start"; kind: "account"; program: AccountProgram; account: string }
  | { key: string; group: "folder"; kind: "folder"; path: string }
  | { key: string; group: "folder"; kind: "all-worktrees" }
  | { key: string; group: "folder"; kind: "new-worktree" }
  | { key: string; group: "jump"; kind: "jump"; session: string };

/* The last account lists read, so a reopened launcher shows them at once
   while it rereads. */
let claudeCache: ClaudeAccount[] | null = null;
let agyCache: AntigravityStatus | null = null;
let codexCache: CodexStatus | null = null;

/* Whether closing gives focus back to the element focused before opening. */
let restoreFocus = true;

function skipFocusRestore(): void {
  restoreFocus = false;
}

/* For tests: forget the cached account lists. */
export function resetLauncherCache(): void {
  claudeCache = null;
  agyCache = null;
  codexCache = null;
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

function firstFolder(folders: LauncherFolder[], defaultDir: string): string {
  if (folders.some((f) => f.path === defaultDir)) return defaultDir;
  return folders[0]?.path ?? defaultDir;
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
  onNewWorktree,
  onAllWorktrees,
  phone = false,
}: NewTerminalLauncherProps) {
  const [query, setQuery] = useState("");
  const [dir, setDir] = useState(() => firstFolder(folders, defaultDir));
  const [activeKey, setActiveKey] = useState<string>("p:shell");
  const [lastStart, setLastStart] = useState<string>("p:shell");
  const [expanded, setExpanded] = useState<Partial<Record<AccountProgram, boolean>>>({});
  const [claude, setClaude] = useState<ClaudeAccount[] | null>(claudeCache);
  const [agy, setAgy] = useState<AntigravityStatus | null>(agyCache);
  const [codex, setCodex] = useState<CodexStatus | null>(codexCache);
  const listId = "wbl-list";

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
    let alive = true;
    getClaudeAgent()
      .then((st) => {
        const list = sortAccounts(st.accounts || []);
        claudeCache = list;
        if (alive) setClaude(list);
      })
      .catch(() => {});
    getAntigravity()
      .then((st) => {
        const value = { ...st, accounts: sortAccounts(st.accounts || []) };
        agyCache = value;
        if (alive) setAgy(value);
      })
      .catch(() => {});
    getCodex()
      .then((st) => {
        const value = { ...st, accounts: sortCodexAccounts(st.accounts || []) };
        codexCache = value;
        if (alive) setCodex(value);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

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
  const agyInstalled = Boolean(agy?.installed);
  const codexInstalled = Boolean(codex?.installed);

  const folder = folders.find((f) => f.path === dir);
  const folderLabel = folder?.label || baseName(dir);

  const claudeDesc = claudeBest
    ? "Account " + claudeBest.display_name + (claudeWeekUsed(claudeBest) !== null ? " · " + claudeWeekUsed(claudeBest) + "% used this week" : "")
    : "Default account";
  const agyBestNote = agyBest ? agyWeekUsed(agyBest) : null;
  const agyDesc = agyBest
    ? "Account " + agyBest.display_name + (agyBestNote ? " · " + agyBestNote.pct + (agyBestNote.weekly ? "% used this week" : "% used") : "")
    : "Default account";
  const codexBuiltin = codexList.find((a) => a.builtin) ?? null;
  const codexDesc = codexBuiltin ? (codexBuiltin.signed_in ? "Built-in account" : "Sign in on the Router page") : "OpenAI Codex";

  const searching = query.trim() !== "";

  const programs: { program: LaunchProgram; label: string; desc: string; icon: string }[] = [
    { program: "shell", label: "Shell", desc: "Shell in " + folderLabel, icon: "square-terminal" },
    { program: "claude", label: "Claude Code", desc: claudeDesc, icon: "sparkles" },
  ];
  if (agyInstalled) programs.push({ program: "agy", label: "Antigravity", desc: agyDesc, icon: "zap" });
  if (codexInstalled) programs.push({ program: "codex", label: "Codex", desc: codexDesc, icon: "sparkles" });

  const accountsOf = (program: LaunchProgram): LauncherAccount[] =>
    program === "claude" ? claudeList : program === "agy" ? agyList : program === "codex" ? codexList : [];

  const jumpRows = useMemo(() => {
    const all = layoutSessions(layout).filter((x) => sessions[x.id]);
    if (!searching) return all.filter((x) => statusOf(sessions[x.id]) === "blocked").slice(0, JUMP_MAX);
    return all
      .filter((x) => {
        const s = sessions[x.id] as WorkbenchSession;
        return matches([sessionTitle(s), programName(s), s.agent, sessionFolder(s), baseName(sessionFolder(s)), x.space], query);
      })
      .slice(0, JUMP_MAX);
  }, [layout, sessions, searching, query]);

  /* The rows on screen, in order. */
  const rows: Row[] = [];
  for (const p of programs) {
    const accounts = accountsOf(p.program).filter((a) => matches(accountFields(a), query));
    const own = matches([p.label, p.desc, p.program], query);
    if (!own && !(searching && accounts.length)) continue;
    rows.push({ key: "p:" + p.program, group: "start", kind: "program", program: p.program });
    if (p.program === "shell") continue;
    const showAll = expanded[p.program];
    const list = showAll ? accountsOf(p.program) : searching && !own ? accounts : [];
    for (const a of list) {
      rows.push({ key: "a:" + p.program + ":" + a.name, group: "start", kind: "account", program: p.program, account: a.name });
    }
  }
  for (const f of folders) {
    if (matches([f.label, f.detail, f.path], query)) rows.push({ key: "f:" + f.path, group: "folder", kind: "folder", path: f.path });
  }
  if (matches(["All worktrees…"], query)) rows.push({ key: "x:all", group: "folder", kind: "all-worktrees" });
  if (matches(["New worktree…", "Branch from the base branch"], query)) rows.push({ key: "x:new", group: "folder", kind: "new-worktree" });
  for (const j of jumpRows) rows.push({ key: "j:" + j.id, group: "jump", kind: "jump", session: j.id });

  const active = rows.find((r) => r.key === activeKey) ?? rows[0];
  const activeIndex = active ? rows.indexOf(active) : -1;

  /* Keep the selected row in view. */
  useEffect(() => {
    if (!active) return;
    document.getElementById(rowId(active.key))?.scrollIntoView?.({ block: "nearest" });
  }, [active]);

  const select = (row: Row | undefined) => {
    if (!row) return;
    setActiveKey(row.key);
    if (row.group === "start") setLastStart(row.key);
  };

  const launch = (req: LaunchRequest) => {
    skipFocusRestore();
    onLaunch(req);
    onClose();
  };

  const splitOf = (e: { metaKey: boolean; ctrlKey: boolean; altKey: boolean }): LaunchRequest["split"] =>
    phone ? undefined : e.metaKey || e.ctrlKey ? "row" : e.altKey ? "col" : undefined;
  /* The filter takes the focus back after a pick, except on a phone, where
     that would raise the on-screen keyboard over the sheet. */
  const refocus = () => {
    if (!phone) focusInput();
  };

  const activate = (row: Row, mods: { metaKey: boolean; ctrlKey: boolean; altKey: boolean }) => {
    const split = splitOf(mods);
    switch (row.kind) {
      case "program": {
        const best = row.program === "claude" ? claudeBest?.name : row.program === "agy" ? agyBest?.name : undefined;
        const req: LaunchRequest = { program: row.program, dir };
        if (best) req.account = best;
        if (split) req.split = split;
        launch(req);
        return;
      }
      case "account": {
        const req: LaunchRequest = { program: row.program, dir, account: row.account };
        if (split) req.split = split;
        launch(req);
        return;
      }
      case "folder": {
        setDir(row.path);
        const back = rows.find((r) => r.key === lastStart) ?? rows.find((r) => r.group === "start");
        if (back) setActiveKey(back.key);
        refocus();
        return;
      }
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
        onJump(row.session);
        onClose();
        return;
    }
  };

  const groupOrder: GroupId[] = (["start", "folder", "jump"] as GroupId[]).filter((g) => rows.some((r) => r.group === g));

  const moveGroup = (step: 1 | -1) => {
    if (!groupOrder.length) return;
    const at = active ? groupOrder.indexOf(active.group) : -1;
    const next = groupOrder[(at + step + groupOrder.length) % groupOrder.length];
    if (next === "folder") {
      select(rows.find((r) => r.kind === "folder" && r.path === dir) ?? rows.find((r) => r.group === "folder"));
    } else {
      select(rows.find((r) => r.group === next));
    }
  };

  const toggleAccounts = (program: AccountProgram, open?: boolean) => {
    setExpanded((e) => ({ ...e, [program]: open ?? !e[program] }));
  };

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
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
      moveGroup(e.shiftKey ? -1 : 1);
      return;
    }
    if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
      const input = inputEl();
      const atEnd = !input || document.activeElement !== input || input.selectionStart === input.value.length;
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

  const renderRow = (row: Row) => {
    const on = row === active;
    if (row.kind === "program") {
      const p = programs.find((x) => x.program === row.program)!;
      const expandable = row.program !== "shell" && accountsOf(row.program).length > 0;
      const open = row.program !== "shell" && expanded[row.program];
      const showPill = row.program === "claude" ? Boolean(claudeBest) : row.program === "agy" ? Boolean(agyBest) : false;
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className={"wbl-tile wbl-tile-" + row.program}>
            {row.program === "shell" ? <Ic name={p.icon} size={15} /> : <AgentLogo agent={row.program} size={17} />}
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{p.label}</span>
            <span className="wbl-desc">{p.desc}</span>
          </span>
          {showPill ? <span className="wbl-pill">Most room</span> : null}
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
      const best = row.program === "claude" ? claudeBest?.name === a.name : row.program === "agy" ? agyBest?.name === a.name : false;
      const props = rowProps(row);
      return (
        <div key={row.key} {...props} className={props.className + " wbl-sub" + (muted ? " is-muted" : "")}>
          <span className="wbl-sub-label">{accountLabel(a)}</span>
          <span className="wbl-desc">{[parentLabel, note].filter(Boolean).join(" · ")}</span>
          {best ? <span className="wbl-pill">Most room</span> : null}
          {on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "folder") {
      const f = folders.find((x) => x.path === row.path)!;
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className="wbl-tile wbl-tile-folder" style={f.color ? { color: f.color } : undefined}>
            <Ic name="folder-git-2" size={15} />
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{f.label}</span>
            {f.detail ? <span className="wbl-desc">{f.detail}</span> : null}
          </span>
          {row.path === dir ? (
            <span className="wbl-check" aria-label="Chosen folder">
              <Ic name="check" size={14} />
            </span>
          ) : null}
          {on ? enterKbd : null}
        </div>
      );
    }
    if (row.kind === "all-worktrees" || row.kind === "new-worktree") {
      const all = row.kind === "all-worktrees";
      return (
        <div key={row.key} {...rowProps(row)}>
          <span className="wbl-tile">
            <Ic name={all ? "folder-git-2" : "plus"} size={15} />
          </span>
          <span className="wbl-text">
            <span className="wbl-label">{all ? "All worktrees…" : "New worktree…"}</span>
            {all ? null : <span className="wbl-desc">Branch from the base branch</span>}
          </span>
          {on ? enterKbd : null}
        </div>
      );
    }
    const s = sessions[row.session] as WorkbenchSession | undefined;
    const folderOf = s ? sessionFolder(s) : "";
    const space = layoutSessions(layout).find((x) => x.id === row.session)?.space;
    const blocked = statusOf(s) === "blocked";
    return (
      <div key={row.key} {...rowProps(row)}>
        <span className="wbl-tile">
          {s?.agent ? <AgentLogo agent={s.agent} size={17} /> : <Ic name="terminal" size={15} />}
        </span>
        <span className="wbl-text">
          <span className="wbl-label">{sessionTitle(s)}</span>
          <span className="wbl-desc">{[programName(s), folderOf ? baseName(folderOf) : "", space].filter(Boolean).join(" · ")}</span>
        </span>
        {blocked ? <span className="wbl-dot" aria-label="Needs you" /> : null}
        {on ? enterKbd : null}
      </div>
    );
  };

  const group = (id: GroupId, title: string) => {
    const list = rows.filter((r) => r.group === id);
    if (!list.length) return null;
    return (
      <div className="wbl-group" role="group" aria-label={title}>
        <div className="wbl-group-h">{title}</div>
        {list.map(renderRow)}
      </div>
    );
  };

  const focusFolders = () => {
    select(rows.find((r) => r.kind === "folder" && r.path === dir) ?? rows.find((r) => r.group === "folder"));
    refocus();
  };

  return createPortal(
    <>
      <div className="wbl-scrim" onClick={onClose} />
      <div
        className={"wbl-dialog" + (phone ? " is-phone" : "")}
        role="dialog"
        aria-modal="true"
        aria-label="New terminal"
        onKeyDown={onKeyDown}
      >
        <div className="wbl-input-row">
          <Ic name="terminal" size={16} className="wbl-input-ic" />
          <span className="wbl-in">New terminal in</span>
          <button type="button" className="wbl-folder-chip" onClick={focusFolders} aria-label={"Folder: " + folderLabel}>
            <span style={folder?.color ? { color: folder.color } : undefined}>
              <Ic name="folder-git-2" size={13} />
            </span>
            <span className="wbl-chip-label">{folderLabel}</span>
            <Ic name="chevron-down" size={12} />
          </button>
          <input
            id={INPUT_ID}
            className="wbl-input"
            type="text"
            value={query}
            placeholder="Search programs, folders, terminals"
            aria-label="Filter"
            aria-controls={listId}
            aria-activedescendant={active ? rowId(active.key) : undefined}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setQuery(e.target.value)}
          />
          <kbd className="wbl-kbd">esc</kbd>
        </div>
        <div className="wbl-list" id={listId} role="listbox" aria-label="New terminal">
          {group("start", "Start")}
          {group("folder", "Folder")}
          {group("jump", searching ? "Jump to" : "Needs you")}
          {rows.length ? null : <div className="wbl-empty">Nothing matches “{query.trim()}”</div>}
        </div>
        <div className="wbl-foot">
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
          <span className="wbl-hint wbl-muted">Tab: next group</span>
        </div>
      </div>
    </>,
    document.body,
  );
}
