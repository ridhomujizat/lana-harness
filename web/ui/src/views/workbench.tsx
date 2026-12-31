import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type CSSProperties, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";

import { hasDeviceFeature, useOnlineDevices } from "../api/devices";
import { LaptopChip } from "../components/laptop-chip";
import { errorMessage, ApiError } from "../api/client";
import {
  addRecentFolder,
  createWorkbenchSession,
  getCodex,
  killWorkbenchSession,
  previewWorkbenchFile,
  restartWorkbenchSession,
  type CodexAccount,
  type WorkbenchPreview,
  type WorkbenchSession,
} from "../api/workbench";
import { Ic } from "../ui/icons";
import { useSheetDrag } from "../ui/sheet-drag";
import { useEmailText } from "../lib/mask-email";
import {
  STATUS_LABEL,
  STATUS_ORDER,
  activeSpace as pickSpace,
  activeTab as pickTab,
  addSpace,
  addTab,
  age,
  closeTab,
  focusPane,
  agentFinished,
  locate,
  paneSessions,
  removeSession,
  removeSpace,
  selectSpace,
  selectTab,
  sessionTitle,
  shownAgent,
  taskTitle,
  programName,
  canRunHere,
  spaceSessions,
  renameTab,
  renameSpace,
  setSpaceColor,
  setSpaceIcon,
  setSpacePinned,
  SPACE_COLORS,
  folderName,
  spaceCwd,
  spaceLabel,
  splitPane,
  movePane,
  type PaneDropSide,
  splitSizes,
  resizePair,
  setSplitSizes,
  statusOf,
  tabSessions,
  toggleZoom,
  paneInDirection,
  tabAtShortcut,
  workbenchShortcut,
  type PaneNode,
  type WbShortcut,
  type Status,
  type WbLayout,
  type WbTab,
} from "./workbench-model";
import { taskWorktree, useTaskFolders } from "./workbench-task-folder";
import { TaskStrip } from "./workbench-task-strip";
import { TermPane } from "./workbench-term";
import { TermKeyBar, paneKeyBarVisible, useCoarsePointer, useTermKeys } from "./workbench-keybar";
import { ChatPane } from "./workbench-chat";
import { chatSupport, setPaneView, togglePaneView, usePaneView } from "./workbench-chat-view";
import { markAgentStarting, startingAgent, usePaneChat, useStartingAgent, useStartingVersion, withStarting, type PaneChat } from "./workbench-chat-boot";
import { WbDeviceContext, useWbDevice, wbKey } from "./workbench-device";
import { WorkbenchHub, storeState, type Sessions, type SessionChange, type WorkbenchStore } from "./workbench-store";
import { parentDir } from "./workbench-git-hooks";
import { WbGitContext, useWbGit, useWorkbenchGit } from "./workbench-git-state";
import { baseName, isUnder, repoDisplay } from "./workbench-git-model";
import { ProgramTile, TabTiles, programKey } from "./workbench-tile";
import { WorkbenchUsageButton, WorkbenchUsagePanel } from "./workbench-usage";
import { AccountsPanel, AccountsPopover, AgentHookNotice, accountLine, agyLine, codexLine, createAccountSession, type AccountActions } from "./workbench-accounts";
import { FREE_TEXT_OPTION, WorkbenchPanel, cleanDialogText, useLiveDialog, type RemoteWorkbenchDevice } from "./workbench-panel";
import type { GitTab } from "./workbench-git-panel";
import { chatKeys, chatOption } from "../api/workbench-chat";
import { pickKeys } from "./workbench-chat-cards";
import { NewTerminalLauncher, type LaunchRequest, type LauncherFolder, type LauncherMode } from "./workbench-launcher";
import { getAntigravity, getClaudeAgent, type AntigravityAccount, type ClaudeAccount } from "../api/router";
import { useWorkbenchRestart } from "./workbench-core";
import { chime, setSoundEnabled, soundEnabled, unlockAudio } from "./workbench-sound";
import { ManageSpacesDialog } from "./workbench-spaces";
import { SpaceTile } from "./space-tile";
import { IconPicker } from "./icon-picker";
import { WbTasksContext, useWorkbenchTasks } from "./workbench-tasks";
import { ActionMenu, CloseSpaceDialog, RenameDialog, longPress, type DialogState, type MenuTarget } from "./workbench-actions";
import { Menu, MenuItem, MenuSeparator, Modal } from "../ui/gr8r";
import { LAYOUT_MOTION_MS, holdLayout, reducedMotion, withViewTransition } from "../app/layout-motion";
import { flushSync } from "react-dom";
import { PaneAccessContext, RemoteControlBar, usePaneAccess, useRemoteControl, type PaneAccess } from "./workbench-remote";

/* Spec 55: the Workbench page. Desktop: panel (Spaces + Agents), tab strip,
   split panes (REQ-WB-051..054). Phone: home, space view with one pane at a
   time, all-tabs sheet, read-only until Take over (REQ-WB-055). */

const PHONE_QUERY = "(max-width: 640px)";

/* Spec 61 REQ-WP-023: how long a pane fades in and out. The close delay is a
   little longer than the CSS fade, so the fade is seen before the kill goes. */
const ENTER_FADE_MS = 200;
const CLOSE_FADE_MS = 170;

/* The shell topbar is hidden on this page (App.tsx), so the phone drawer
   opens from here. */
function openNav(): void {
  window.dispatchEvent(new Event("lana:open-nav"));
}

function subscribePhone(onChange: () => void): () => void {
  if (typeof window.matchMedia !== "function") return () => {};
  const query = window.matchMedia(PHONE_QUERY);
  query.addEventListener?.("change", onChange);
  return () => query.removeEventListener?.("change", onChange);
}

function readPhone(): boolean {
  return typeof window.matchMedia === "function" && window.matchMedia(PHONE_QUERY).matches;
}

/* REQ-PJ-037: #/workbench?dir=<abs>. The route query arrives as a prop from
   App; reading the hash too keeps direct links working before it is passed. */
function deepLinkDir(prop?: string): string {
  if (prop) return prop;
  return deepLinkQuery("dir");
}

function deepLinkQuery(key: string): string {
  const hash = window.location.hash || "";
  const index = hash.indexOf("?");
  if (index < 0) return "";
  return new URLSearchParams(hash.slice(index + 1)).get(key) || "";
}

/* ------------------------------------------------------------------ */
/* Small pieces                                                        */
/* ------------------------------------------------------------------ */

function hashColor(text: string): string {
  const colors = ["#B21FB8", "#3B6FD8", "#7652C2", "#2F9E5B", "#D9824B", "#3E9C8F"];
  let h = 0;
  for (let i = 0; i < text.length; i++) h = (h * 31 + text.charCodeAt(i)) >>> 0;
  return colors[h % colors.length] ?? "#7652C2";
}

/* quiet: the parent already names the state (a pane header pill with its
   own tooltip), so the dot adds no native tooltip of its own. */
export function StatusDot({ status, quiet = false }: { status: Status; quiet?: boolean }) {
  return (
    <span
      className={"wb-status wb-status-" + status}
      aria-label={quiet ? undefined : STATUS_LABEL[status]}
      aria-hidden={quiet || undefined}
      title={quiet ? undefined : STATUS_LABEL[status]}
    />
  );
}

function LanaChip({ session, compact }: { session?: WorkbenchSession; compact?: boolean }) {
  const agent = session?.labels?.["lana.agent"];
  if (!agent) return null;
  const task = session?.labels?.["lana.task"];
  return (
    <span className="wb-lana-chip" title={"Run by Lana agent " + agent}>
      <span className="wb-lana-av" style={{ background: hashColor(agent) }}>
        {agent[0]?.toUpperCase()}
      </span>
      {compact ? null : <span>{task ? agent + " · " + task : agent}</span>}
    </span>
  );
}

/* Spec 60 REQ-WR-041: the session came back after a restart. */
function RestoredChip({ session }: { session?: WorkbenchSession }) {
  if (!session?.restored || session.state === "exited") return null;
  const tip = session.resume_pending && session.resumed_agent
    ? "Restored after restart · " + session.resumed_agent + " resumes when you open this pane"
    : session.resumed_agent
      ? "Restored after restart · resumed " + session.resumed_agent
      : "Restored after restart";
  return (
    <span className="wb-restored-chip" data-tip={tip} aria-label={tip}>
      <Ic name="history" size={11} />
      <span className="wb-restored-text">Restored</span>
    </span>
  );
}

/* Spec 69 REQ-WA-041: "Reported by claude at 14:32". */
function reportedTip(s: WorkbenchSession | undefined): string {
  const at = s?.work_dir_at ? new Date(s.work_dir_at) : null;
  const time = at && !Number.isNaN(at.getTime()) ? " at " + at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : "";
  return "Reported by " + (s?.agent || "the agent") + time;
}

/* Spec 66 REQ-WG-073: hovering a tab whose panes use more than one worktree
   shows which pane works where. Fixed, so the tab strip does not clip it. */
function TabWorktreeCard({ tabId, rect, tab, sessions }: { tabId: string; rect: DOMRect; tab: WbTab | undefined; sessions: Sessions }) {
  const git = useWbGit();
  if (!tab || tab.id !== tabId || !git) return null;
  const ids = tabSessions(tab);
  const groups = new Map<string, { color: string; short: string; items: string[] }>();
  for (const id of ids) {
    const info = git.gitOf(id);
    if (!info) continue;
    const g = groups.get(info.worktree) ?? { color: info.color, short: info.short, items: [] };
    const st = statusOf(sessions[id]);
    g.items.push(programName(sessions[id]) + " · " + (st === "blocked" ? "needs you" : st));
    groups.set(info.worktree, g);
  }
  if (groups.size < 2) return null;
  return (
    <div className="wbg-tab-card" style={{ left: rect.left, top: rect.bottom + 6 }} role="tooltip">
      <div className="wbg-tab-card-head">
        {ids.length} panes · {groups.size} worktrees
      </div>
      {Array.from(groups.entries()).map(([w, g]) => (
        <div key={w} className="wbg-tab-card-row">
          <i className="wbg-wt-dot" style={{ background: g.color }} />
          <span className="mono">{g.short}</span>
          <span className="wbg-tab-card-items">
            {g.items.map((it, i) => (
              <span key={i}>{it}</span>
            ))}
          </span>
        </div>
      ))}
    </div>
  );
}

/* The time an agent row sorts by: its last output, else its creation; 0 when
   neither parses. */
export function agentTime(s: WorkbenchSession): number {
  const t = Date.parse(s.last_output || s.created || "");
  return Number.isNaN(t) ? 0 : t;
}

function tabStatus(tab: WbTab, sessions: Sessions): Status {
  const statuses = tabSessions(tab).map((id) => statusOf(sessions[id]));
  return STATUS_ORDER.find((s) => statuses.includes(s)) || "idle";
}

/* The folder a session works in: the worktree its agent reported, else its
   live cwd, else the folder it started in. */
function sessionDirOf(s: WorkbenchSession | undefined): string {
  return s?.work_dir || s?.cwd || s?.dir || "";
}

/* The fallback name for a pane: "<program> · <folder>" ("claude · usage-proxy",
   "zsh · ui"), or the program alone when no folder is known. */
function paneLabel(s: WorkbenchSession | undefined): string {
  if (!s) return "Terminal";
  const program = programKey(s) || programName(s);
  const dir = sessionDirOf(s);
  return dir ? program + " · " + folderName(dir) : program;
}

/* Agent tabs use the task title (owner, 2026-12-18), matching the space list
   row; other panes keep "<program> · <folder>". A custom tab title still wins. */
function tabLabel(tab: WbTab, sessions: Sessions): string {
  if (tab.title) return tab.title;
  const focus = tab.focus || tabSessions(tab)[0];
  const s = focus ? sessions[focus] : undefined;
  if (s && shownAgent(s) && taskTitle(s)) return sessionTitle(s);
  return paneLabel(s);
}

function tabTip(tab: WbTab, sessions: Sessions): string {
  const focus = tab.focus || tabSessions(tab)[0];
  const s = focus ? sessions[focus] : undefined;
  const task = sessionTitle(s);
  const dir = sessionDirOf(s);
  let first = task;
  if (!tab.title && s && shownAgent(s) && taskTitle(s)) first = paneLabel(s);
  else if (tab.title && tab.title !== task) first = tab.title + " · " + task;
  const lines = [first];
  if (dir) lines.push(dir.replace(/^\/Users\/[^/]+/, "~"));
  return lines.join("\n");
}

/* ------------------------------------------------------------------ */
/* Desktop panes                                                       */
/* ------------------------------------------------------------------ */

interface PaneActions {
  onFocus: (id: string) => void;
  onSplit: (id: string, dir: "row" | "col") => void;
  onZoom: (id: string) => void;
  onClose: (id: string) => void;
  onRestart: (id: string) => void;
  /* Spec 61 REQ-WP-010: a file path was activated in a terminal. */
  onOpenFile: (id: string, link: string, fallback?: string) => void;
  /* Draggable pane sizes: the shares of the split at path, or undefined for
     equal shares. */
  onResize: (path: number[], sizes: number[] | undefined) => void;
  /* REQ-WG-078: a pane dragged by its header icon onto another pane. */
  onMove: (source: string, target: string, side: PaneDropSide) => void;
  /* Workbench UX r2: the account a claude or agy pane runs on (null for
     other programs), and the Accounts popup opened from that chip. */
  accountOf: (session: WorkbenchSession | undefined) => PaneAccount | null;
  onAccounts: (id: string, anchor: HTMLElement) => void;
  /* When the pane started working, if this page saw it start. */
  workingSince: (id: string) => number | undefined;
}

/* The account chip of a pane: the account's short name ("Account" when it
   cannot be known) and a longer tooltip. */
interface PaneAccount {
  name: string;
  tip: string;
}

/* One state pill: "Working · 4m", "Needs you", "Done", "Idle", "Exited 1". */
function paneStateText(status: Status, session: WorkbenchSession | undefined, since: number | undefined): string {
  if (status === "blocked") return "Needs you";
  if (status === "exited") return "Exited" + (session?.exit_code ? " " + session.exit_code : "");
  if (status === "working") {
    const took = since ? age(new Date(since).toISOString()) : "";
    return took ? "Working · " + took : "Working";
  }
  return STATUS_LABEL[status];
}

/* Spec 66 REQ-WG-078: drag a pane by its header icon onto another pane of the
   tab. Plain pointer events (no HTML drag and drop, which the terminals use
   for files); the drop marker and the label under the pointer are bare DOM
   nodes, so nothing re-renders while dragging. Esc cancels. */
const PANE_DRAG_SLOP = 4;
const PANE_DROP_EDGE = 0.3;

function startPaneDrag(event: ReactPointerEvent<HTMLElement>, id: string, label: string, onDrop: (target: string, side: PaneDropSide) => void) {
  if (event.button !== 0) return;
  event.preventDefault();
  event.stopPropagation();
  const grip = event.currentTarget;
  const source = grip.closest<HTMLElement>(".wb-pane");
  const page = grip.closest(".wb-workspace");
  if (!source || !page) return;
  /* No text selection from the first press (WebKit starts one on
     pointerdown even when it is prevented), and the pointer stays with the
     grip over terminals and iframes. */
  window.getSelection()?.removeAllRanges();
  document.body.classList.add("wb-pane-pressing");
  try {
    grip.setPointerCapture(event.pointerId);
  } catch {
    /* Synthetic events have no active pointer. */
  }
  const x0 = event.clientX;
  const y0 = event.clientY;
  let started = false;
  let drop: { target: string; side: PaneDropSide } | null = null;
  const marker = document.createElement("div");
  marker.className = "wb-drop-marker";
  /* What a release does here, in the middle of the marked area. */
  const hint = document.createElement("span");
  hint.className = "wb-drop-hint";
  marker.append(hint);
  const ghost = document.createElement("div");
  ghost.className = "wb-drag-ghost";
  ghost.textContent = label;
  const place = (x: number, y: number) => {
    /* Near the window's right or bottom edge the label goes to the other
       side of the pointer. */
    const gx = x + 14 + ghost.offsetWidth > window.innerWidth - 8 ? x - 14 - ghost.offsetWidth : x + 14;
    const gy = y + 12 + ghost.offsetHeight > window.innerHeight - 8 ? y - 12 - ghost.offsetHeight : y + 12;
    ghost.style.transform = "translate(" + gx + "px, " + gy + "px)";
    const el = document.elementFromPoint(x, y)?.closest<HTMLElement>(".wb-pane[data-session]");
    const target = el?.dataset.session;
    if (!el || !target || target === id || !page.contains(el)) {
      drop = null;
      marker.hidden = true;
      ghost.hidden = false;
      return;
    }
    const r = el.getBoundingClientRect();
    const fx = (x - r.left) / r.width;
    const fy = (y - r.top) / r.height;
    const edges: [PaneDropSide, number][] = [
      ["left", fx],
      ["right", 1 - fx],
      ["top", fy],
      ["bottom", 1 - fy],
    ];
    const near = edges.reduce((a, b) => (b[1] < a[1] ? b : a));
    const side: PaneDropSide = near[1] > PANE_DROP_EDGE ? "center" : near[0];
    drop = { target, side };
    const half = { w: r.width / 2, h: r.height / 2 };
    const box =
      side === "left"
        ? [r.left, r.top, half.w, r.height]
        : side === "right"
          ? [r.left + half.w, r.top, half.w, r.height]
          : side === "top"
            ? [r.left, r.top, r.width, half.h]
            : side === "bottom"
              ? [r.left, r.top + half.h, r.width, half.h]
              : [r.left, r.top, r.width, r.height];
    marker.hidden = false;
    /* Over a target the marker's hint says it all; the name under the
       pointer only shows between panes. */
    ghost.hidden = true;
    marker.dataset.side = side;
    hint.textContent = side === "center" ? "Swap" : "Move " + (side === "top" ? "above" : side === "bottom" ? "below" : side);
    marker.style.cssText = "left:" + box[0] + "px;top:" + box[1] + "px;width:" + box[2] + "px;height:" + box[3] + "px";
  };
  const move = (e: PointerEvent) => {
    if (!started) {
      if (Math.hypot(e.clientX - x0, e.clientY - y0) < PANE_DRAG_SLOP) return;
      started = true;
      marker.hidden = true;
      document.body.append(marker, ghost);
      document.body.classList.add("wb-pane-dragging");
      source.classList.add("is-drag-source");
    }
    place(e.clientX, e.clientY);
  };
  const end = (commit: boolean) => {
    window.removeEventListener("pointermove", move);
    window.removeEventListener("pointerup", up);
    window.removeEventListener("pointercancel", cancel);
    window.removeEventListener("keydown", key, true);
    marker.remove();
    ghost.remove();
    document.body.classList.remove("wb-pane-dragging", "wb-pane-pressing");
    window.getSelection()?.removeAllRanges();
    source.classList.remove("is-drag-source");
    if (commit && started && drop) onDrop(drop.target, drop.side);
  };
  const up = () => end(true);
  const cancel = () => end(false);
  const key = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    end(false);
  };
  window.addEventListener("pointermove", move);
  window.addEventListener("pointerup", up);
  window.addEventListener("pointercancel", cancel);
  window.addEventListener("keydown", key, true);
}

/* The terminal stays in front while a chat that replaces it loads. */
function chatBodyClass(chat: PaneChat): string {
  if (chat.view !== "chat") return "";
  return chat.waiting ? " is-chat-waiting" : " is-chat";
}

function chatHostClass(chat: PaneChat): string {
  return "wb-chat-host" + (chat.waiting ? " is-waiting" : chat.revealed ? " is-revealed" : "");
}

function PaneView({
  id,
  session,
  focused,
  zoomed,
  closing,
  entering,
  actions,
  fontSize,
  grow,
  cycle,
  movable,
}: {
  id: string;
  session?: WorkbenchSession;
  focused: boolean;
  zoomed: boolean;
  closing?: boolean;
  entering?: boolean;
  actions: PaneActions;
  fontSize?: number;
  /* Its share of the parent split. */
  grow?: number;
  /* Focus mode: which of the tab's panes this is, stepping to the others, and
     leaving focus mode (the pane's unexpand button). */
  cycle?: { index: number; total: number; go: (delta: number) => void; exit: () => void };
  /* REQ-WG-078: the pane can be dragged to another place in the tab (not
     while zoomed or in focus mode, nor when it is the tab's only pane). */
  movable?: boolean;
}) {
  const access = usePaneAccess();
  const device = useWbDevice();
  const status = statusOf(session);
  /* Spec 71: a Claude pane can show its terminal or a chat of the same
     process. */
  const phone = useSyncExternalStore(subscribePhone, readPhone, () => false);
  const chat = usePaneChat(id, session, phone);
  const { support, view } = chat;
  const coarse = useCoarsePointer();
  const keyBar = paneKeyBarVisible({
    coarse,
    focused,
    chat: view === "chat",
    hasSession: !!session,
    exited: status === "exited",
    mode: access.mode,
  });
  const keys = useTermKeys(keyBar);
  /* Spec 66 REQ-WG-071, 075: the pane's worktree, and a warning when another
     agent works in the same one. */
  const git = useWbGit();
  const info = git?.gitOf(id);
  const root = git?.rootOf(id);
  const rootChanged = root ? git?.rootChanged(root.path) : undefined;
  const shared = git?.shared.get(id);
  const dir = sessionDirOf(session);
  const account = actions.accountOf(session);
  return (
    <div
      className={"wb-pane" + (focused ? " is-focused" : "") + (closing ? " is-closing" : "") + (entering ? " is-entering" : "")}
      data-session={id}
      style={{ ...(grow !== undefined ? { flexGrow: grow } : {}), viewTransitionName: "wbpane-" + id.replace(/[^A-Za-z0-9_-]/g, "") } as CSSProperties}
    >
      <div className="wb-pane-head" onMouseDown={() => actions.onFocus(id)}>
        {movable ? (
          <span
            className="wb-pane-grip"
            data-tip="Drag to move"
            aria-label="Drag to move this pane"
            role="button"
            onPointerDown={(e) => startPaneDrag(e, id, programName(session), (target, side) => actions.onMove(id, target, side))}
          >
            <ProgramTile session={session} size="pane" />
            <span className="wb-pane-grip-ic" aria-hidden="true">
              <Ic name="move" size={14} />
            </span>
          </span>
        ) : (
          <ProgramTile session={session} size="pane" title={programName(session)} />
        )}
        {/* Workbench UX r2: the folder name, the full path in its tooltip. */}
        <span className="wb-pane-title" title={(dir ? dir + "\n" : "") + programName(session)}>
          {dir ? folderName(dir) : programName(session)}
        </span>
        {info ? (
          <span
            className={"wbg-pane-chip" + (shared?.length ? " is-shared" : "") + (session?.work_dir ? " is-reported" : "")}
            data-tip={info.branch + " · " + info.worktree + (session?.work_dir ? "\n" + reportedTip(session) : "")}
          >
            {root && isUnder(info.worktree, root.path) ? (
              <>
                <Ic name="folders" size={12} />
                <span className="wbg-pane-chip-root">{root.name} ›</span>
                <i className="wbg-wt-dot" style={{ background: info.color }} />
                <span className="wbg-pane-chip-label">{repoDisplay(root.name, baseName(info.worktree))}</span>
              </>
            ) : (
              <>
                <Ic name="git-branch" size={12} />
                <span className="wbg-pane-chip-label">{info.short}</span>
              </>
            )}
            {session?.work_dir ? <i className="wbg-reported" aria-label="reported by the agent" /> : null}
          </span>
        ) : root ? (
          <span className="wbg-pane-chip is-root" data-tip={root.path + " · " + root.repos + " repos"}>
            <Ic name="folders" size={12} />
            <span className="wbg-pane-chip-label">
              {root.name}
              {rootChanged ? " · " + rootChanged : ""}
            </span>
          </span>
        ) : null}
        {info && shared?.length && git ? (
          <button
            type="button"
            className="wbg-shared"
            data-tip={"Two agents are editing this worktree: shared with " + git.describe(shared[0] ?? "")}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={() => git.onShared(id)}
          >
            <Ic name="triangle-alert" size={12} />
            <span>shared with {git.describe(shared[0] ?? "")}</span>
          </button>
        ) : null}
        <span className={"wb-pane-state wb-pane-state-" + status} data-tip-compact={paneStateText(status, session, actions.workingSince(id))}>
          <StatusDot status={status} quiet />
          {paneStateText(status, session, actions.workingSince(id))}
        </span>
        <LanaChip session={session} />
        <RestoredChip session={session} />
        {cycle ? (
          <span className="wbg-cycle" onMouseDown={(e) => e.stopPropagation()}>
            <button type="button" aria-label="Previous pane" data-tip="Previous pane" onClick={() => cycle.go(-1)}>
              <Ic name="chevron-left" size={14} />
            </button>
            <span>
              {cycle.index + 1}/{cycle.total}
            </span>
            <button type="button" aria-label="Next pane" data-tip="Next pane" onClick={() => cycle.go(1)}>
              <Ic name="chevron-right" size={14} />
            </button>
          </span>
        ) : null}
        <span className="wb-pane-head-gap" />
        {account ? (
          <button
            type="button"
            className="wb-pane-account"
            data-tip={account.tip}
            aria-label={"Account: " + account.name}
            aria-haspopup="dialog"
            onClick={(e) => actions.onAccounts(id, e.currentTarget)}
          >
            <Ic name="users" size={13} />
            <span className="wb-pane-account-name">{account.name}</span>
            <Ic name="chevron-down" size={12} />
          </button>
        ) : canRunHere(session) ? (
          /* A shell at its prompt: pick an agent and account to start here
             (owner, 2026-12-16). */
          <button
            type="button"
            className="wb-pane-account"
            data-tip="Start an agent in this terminal: pick the account"
            aria-label="Run an agent here"
            aria-haspopup="dialog"
            onClick={(e) => actions.onAccounts(id, e.currentTarget)}
          >
            <Ic name="play" size={13} />
            <span className="wb-pane-account-name">Run agent</span>
            <Ic name="chevron-down" size={12} />
          </button>
        ) : null}
        <span className="wb-pane-tools">
          {/* Terminal ⇄ Chat (spec 71) leads the pane tools, set off from
              them by a rule (owner, 2026-11-23: it floated mid-header). */}
          {support !== "none" ? (
            <>
              <button
                type="button"
                className={"wb-view-btn" + (view === "chat" ? " is-chat" : "")}
                disabled={support === "no"}
                aria-label={support === "no" ? "Chat is not available for " + (session?.agent || "this agent") + " yet" : view === "chat" ? "Show the terminal" : "Show as chat"}
                data-tip={support === "no" ? "Chat is not available for " + (session?.agent || "this agent") + " yet" : view === "chat" ? "Show the terminal ⇧⌘J" : "Show as chat ⇧⌘J"}
                onMouseDown={(e) => e.stopPropagation()}
                onClick={() => setPaneView(id, view === "chat" ? "terminal" : "chat")}
              >
                <Ic name={view === "chat" ? "square-terminal" : "message-square"} size={14} />
              </button>
              <i className="wb-pane-tools-sep" aria-hidden="true" />
            </>
          ) : null}
          {cycle ? (
            /* Focus mode: no split (the new pane would be hidden at once);
               unexpand shows every pane again, the panel stays. */
            <button type="button" className="wbg-focus-exit" aria-label="Show all panes" data-tip="Show all panes ⇧⌘↩" onClick={cycle.exit}>
              <Ic name="minimize-2" size={14} />
            </button>
          ) : (
            <>
              <button type="button" aria-label="Split right" data-tip="Split right ⌘D" onClick={() => actions.onSplit(id, "row")}>
                <Ic name="columns-2" size={14} />
              </button>
              <button type="button" aria-label="Split down" data-tip="Split down ⇧⌘D" onClick={() => actions.onSplit(id, "col")}>
                <Ic name="rows-2" size={14} />
              </button>
              <button
                type="button"
                className={zoomed ? "wbg-focus-exit" : undefined}
                aria-label={zoomed ? "Unzoom" : "Zoom"}
                data-tip={zoomed ? "Unzoom ⇧⌘↩" : "Zoom ⇧⌘↩"}
                onClick={() => actions.onZoom(id)}
              >
                <Ic name={zoomed ? "minimize-2" : "maximize-2"} size={14} />
              </button>
            </>
          )}
          <button type="button" aria-label="Close" data-tip="Close ⌘W" onClick={() => actions.onClose(id)}>
            <Ic name="x" size={14} />
          </button>
        </span>
      </div>
      <TaskStrip dir={dir} onFocus={() => actions.onFocus(id)} />
      <div className={"wb-pane-body" + chatBodyClass(chat)}>
        {session && view === "chat" ? (
          <div className={chatHostClass(chat)} inert={chat.waiting} onMouseDown={() => actions.onFocus(id)}>
          {/* Keyed by session: PaneView is reused when the tab or space
              changes, and the chat's own state (pending sends, draft,
              attachments) must not follow it to another pane. */}
          <ChatPane
            key={wbKey(id, device)}
            sessionId={id}
            session={session}
            active={view === "chat"}
            readOnly={access.mode !== "control"}
            compact={phone}
            starting={chat.starting}
            focused={focused && !chat.waiting}
            onReady={chat.onReady}
            onOpenTerminal={() => setPaneView(id, "terminal")}
            onOpenFile={(link, fallback) => actions.onOpenFile(id, link, fallback)}
          />
          </div>
        ) : null}
        {session ? (
          <div className="wb-term-host" style={{ width: "100%", height: "100%" }}>
          <TermPane
            key={wbKey(id, device) + ":" + session.pid + ":" + access.mode}
            sessionId={id}
            device={device}
            mode={access.mode}
            pid={session.pid}
            onControlLost={access.onControlLost}
            focused={focused}
            fontSize={fontSize}
            onFocus={() => actions.onFocus(id)}
            onOpenFile={actions.onOpenFile}
            sendRef={keys.sendRef}
            transformRef={keys.transformRef}
            keyboardRef={keys.keyboardRef}
            sessionSize={{ cols: session.cols, rows: session.rows }}
          />
          </div>
        ) : (
          <p className="wb-pane-missing">This terminal is gone.</p>
        )}
      </div>
      {keyBar ? <PaneKeyBar keys={keys} /> : null}
      {status === "exited" ? (
        <div className="wb-exited">
          <StatusDot status="exited" />
          <span>Process exited {session?.exit_code ?? 0}</span>
          <span className="wb-spacer" />
          <button type="button" className="wb-dark-btn" onClick={() => actions.onRestart(id)}>
            Restart
          </button>
          <button type="button" className="wb-dark-btn" onClick={() => actions.onClose(id)}>
            Close
          </button>
        </div>
      ) : null}
    </div>
  );
}

function PaneKeyBar({ keys }: { keys: ReturnType<typeof useTermKeys> }) {
  const viewport = useVisualViewport();
  return (
    <TermKeyBar
      className="is-pane"
      ctrl={keys.ctrl}
      onKey={keys.key}
      keyboard={Boolean(viewport?.keyboard)}
      onToggleKeyboard={() =>
        viewport?.keyboard ? keys.keyboardRef.current?.blur() : keys.keyboardRef.current?.focus()
      }
    />
  );
}

function PaneTree({
  node,
  tab,
  sessions,
  actions,
  closing,
  entering,
  fontSize,
  path = [],
  grow,
}: {
  node: PaneNode;
  tab: WbTab;
  sessions: Sessions;
  actions: PaneActions;
  closing: ReadonlySet<string>;
  entering: ReadonlySet<string>;
  fontSize?: number;
  path?: number[];
  grow?: number;
}) {
  if (node.type === "pane") {
    return (
      <PaneView
        id={node.session}
        session={sessions[node.session]}
        focused={tab.focus === node.session}
        zoomed={tab.zoom === node.session}
        closing={closing.has(node.session)}
        entering={entering.has(node.session)}
        actions={actions}
        fontSize={fontSize}
        grow={grow}
        movable={!tab.zoom && tab.root.type === "split"}
      />
    );
  }
  return <SplitView node={node} tab={tab} sessions={sessions} actions={actions} closing={closing} entering={entering} fontSize={fontSize} path={path} grow={grow} />;
}

/* A split with draggable borders between its children. While dragging, the
   new shares stay local and terminals hold their size (holdLayout); the
   layout is saved once, on release. Double-click a border for equal shares. */
const SPLIT_MIN_PX = 160;

function SplitView({
  node,
  tab,
  sessions,
  actions,
  closing,
  entering,
  fontSize,
  path,
  grow,
}: {
  node: Extract<PaneNode, { type: "split" }>;
  tab: WbTab;
  sessions: Sessions;
  actions: PaneActions;
  closing: ReadonlySet<string>;
  entering: ReadonlySet<string>;
  fontSize?: number;
  path: number[];
  grow?: number;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [live, setLive] = useState<number[] | null>(null);
  const stored = splitSizes(node);
  const sizes = live && live.length === stored.length ? live : stored;
  const row = node.dir === "row";

  const startDrag = (i: number, event: ReactPointerEvent<HTMLDivElement>) => {
    const el = ref.current;
    if (!el) return;
    event.preventDefault();
    const handles = Array.from(el.children).filter((c) => c.classList.contains("wb-split-handle"));
    const handleSpace = handles.reduce((n, h) => n + (row ? (h as HTMLElement).offsetWidth : (h as HTMLElement).offsetHeight), 0);
    const total = Math.max(1, (row ? el.clientWidth : el.clientHeight) - handleSpace);
    const start = row ? event.clientX : event.clientY;
    const base = sizes;
    const min = SPLIT_MIN_PX / total;
    let latest = base;
    const move = (e: PointerEvent) => {
      latest = resizePair(base, i, ((row ? e.clientX : e.clientY) - start) / total, min);
      holdLayout(300);
      setLive(latest);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      document.body.classList.remove("wb-resizing", "wb-resizing-row", "wb-resizing-col");
      actions.onResize(path, latest);
      setLive(null);
    };
    document.body.classList.add("wb-resizing", row ? "wb-resizing-row" : "wb-resizing-col");
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  const parts: ReactNode[] = [];
  node.children.forEach((child, i) => {
    if (i > 0) {
      parts.push(
        <div
          key={"h" + i}
          className="wb-split-handle"
          role="separator"
          aria-orientation={row ? "vertical" : "horizontal"}
          aria-label="Resize panes"
          title="Drag to resize · double-click to reset"
          onPointerDown={(e) => startDrag(i - 1, e)}
          onDoubleClick={() => {
            holdLayout(300);
            actions.onResize(path, undefined);
          }}
        />
      );
    }
    parts.push(
      <PaneTree
        key={child.type === "pane" ? child.session : "s" + i}
        node={child}
        tab={tab}
        sessions={sessions}
        actions={actions}
        closing={closing}
        entering={entering}
        fontSize={fontSize}
        path={[...path, i]}
        grow={sizes[i]}
      />
    );
  });
  return (
    <div ref={ref} className={"wb-split wb-split-" + node.dir} style={grow !== undefined ? { flexGrow: grow } : undefined}>
      {parts}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Phone                                                               */
/* ------------------------------------------------------------------ */

interface PhoneProps {
  onMenu: (target: MenuTarget) => void;
  onCloseTab: (spaceId: string, tabId: string) => void;
  /* The Accounts popup (spec 77: the Router's accounts). */
  onAccounts?: () => void;
  layout: WbLayout;
  sessions: Sessions;
  panel: ReactNode;
  view: "home" | "space";
  setView: (v: "home" | "space") => void;
  onNewTerminal: () => void;
  onSelectTab: (spaceId: string, tabId: string) => void;
  onFocus: (spaceId: string, tabId: string, id: string) => void;
  onRestart: (id: string) => void;
  onClose: (id: string) => void;
  /* Spec 61 REQ-WP-010: a file path was tapped in a terminal. */
  onOpenFile: (id: string, link: string, fallback?: string) => void;
  /* Workbench UX r2: the bottom tab bar. gitTab is the git sheet's tab while
     the sheet is open (null when closed); onGitTab opens the sheet on a tab
     (or closes it when that tab is already shown); onTerminals closes it. */
  gitTab: GitTab | null;
  onGitTab: (tab: GitTab) => void;
  onTerminals: () => void;
  changeCount: number;
  /* When the shown pane started working, for its state pill. */
  workingSince: (id: string) => number | undefined;
}

const PHONE_FONT_KEY = "lana.workbench.phoneFont";
const PHONE_FONT_MIN = 7;
const PHONE_FONT_MAX = 14;
const PHONE_FONT = 9;

function readPhoneFont(): number {
  try {
    const n = Number(window.localStorage.getItem(PHONE_FONT_KEY));
    return n >= PHONE_FONT_MIN && n <= PHONE_FONT_MAX ? n : PHONE_FONT;
  } catch {
    return PHONE_FONT;
  }
}

/* The phone text size is shared by the terminal and the space menu, where
   A−/A+ live since spec 66 (REQ-WG-090, D3). */
const phoneFontListeners = new Set<() => void>();

function subscribePhoneFont(fn: () => void): () => void {
  phoneFontListeners.add(fn);
  return () => phoneFontListeners.delete(fn);
}

function changePhoneFont(delta: number): void {
  const next = Math.min(PHONE_FONT_MAX, Math.max(PHONE_FONT_MIN, readPhoneFont() + delta));
  try {
    window.localStorage.setItem(PHONE_FONT_KEY, String(next));
  } catch {
    /* Storage is optional. */
  }
  for (const fn of phoneFontListeners) fn();
}

function usePhoneFont(): number {
  return useSyncExternalStore(subscribePhoneFont, readPhoneFont, () => PHONE_FONT);
}

/* REQ-WG-090: the view switch, New terminal, Accounts, Usage and the Text size
   stepper, at the top of the phone's space menu. Files and Changes live in
   the bottom tab bar since Workbench UX r2. */
function PhoneMenuExtra({
  onDone,
  paneId,
  session,
  onNewTerminal,
  onAccounts,
  onUsage,
  onTasks,
  tasksNeedYou,
}: {
  onDone: () => void;
  paneId?: string;
  session?: WorkbenchSession;
  onNewTerminal: () => void;
  onAccounts?: () => void;
  /* The usage sheet (owner, 2026-12-15). */
  onUsage?: () => void;
  /* The tasks sheet of this space (spec 99). */
  onTasks?: () => void;
  tasksNeedYou?: number;
}) {
  const size = usePhoneFont();
  const view = usePaneView(paneId || "", true);
  const starting = useStartingAgent(session, wbKey(paneId || "", useWbDevice()));
  const support = chatSupport(session?.agent || starting?.agent);
  const item = (icon: string, label: ReactNode, run: () => void, right?: ReactNode) => (
    <button
      type="button"
      role="menuitem"
      className="mi"
      onClick={() => {
        onDone();
        run();
      }}
    >
      <Ic name={icon} size={15} />
      <span className="trunc">{label}</span>
      {right ? <span className="r">{right}</span> : null}
    </button>
  );
  return (
    <>
      {paneId && support === "yes"
        ? item(view === "chat" ? "square-terminal" : "message-square", view === "chat" ? "Show the terminal" : "Show as chat", () => setPaneView(paneId, view === "chat" ? "terminal" : "chat"))
        : null}
      {item("plus", "New terminal", onNewTerminal)}
      {onAccounts ? item("users", "Accounts", onAccounts) : null}
      {onTasks ? item("waypoints", "Tasks", onTasks, tasksNeedYou ? <span className="wbg-badge tk-badge-needs">{tasksNeedYou}</span> : undefined) : null}
      {onUsage ? item("gauge", "Usage", onUsage) : null}
      <div className="msep" role="separator" />
      <div className="wbg-font-row">
        <span>Text size</span>
        <span className="wb-font" role="group" aria-label="Text size">
          <button type="button" aria-label="Smaller text" onClick={() => changePhoneFont(-1)} disabled={size <= PHONE_FONT_MIN}>
            A<sup>−</sup>
          </button>
          <b>{size}</b>
          <button type="button" aria-label="Larger text" onClick={() => changePhoneFont(1)} disabled={size >= PHONE_FONT_MAX}>
            A<sup>+</sup>
          </button>
        </span>
      </div>
      <div className="msep" role="separator" />
    </>
  );
}

/* The visual viewport (the part above the on-screen keyboard). `keyboard` is
   true when it is clearly shorter than the layout viewport. */
function useVisualViewport(): { top: number; height: number; keyboard: boolean } | null {
  const read = () => {
    const vv = typeof window !== "undefined" ? window.visualViewport : null;
    if (!vv) return null;
    return { top: vv.offsetTop, height: vv.height, keyboard: window.innerHeight - vv.height > 120 };
  };
  const [state, setState] = useState(read);
  useEffect(() => {
    const vv = window.visualViewport;
    if (!vv) return;
    const update = () => setState(read());
    vv.addEventListener("resize", update);
    vv.addEventListener("scroll", update);
    return () => {
      vv.removeEventListener("resize", update);
      vv.removeEventListener("scroll", update);
    };
  }, []);
  return state;
}

/* Workbench UX r2: the phone's bottom tab bar. Terminals is the Workbench
   itself (the home list or a pane); the other three open the git sheet on
   that tab. */
type PhoneBarTab = "terminals" | GitTab;

const PHONE_BAR: { id: PhoneBarTab; icon: string; label: string }[] = [
  { id: "terminals", icon: "square-terminal", label: "Terminals" },
  { id: "changes", icon: "git-compare", label: "Changes" },
  { id: "files", icon: "files", label: "Files" },
  { id: "worktrees", icon: "folder-git-2", label: "Worktrees" },
];

function PhoneTabBar({ active, changeCount, onSelect }: { active: PhoneBarTab; changeCount: number; onSelect: (tab: PhoneBarTab) => void }) {
  return (
    <nav className={"wb-tabbar" + (active !== "terminals" ? " is-sheet" : "")} aria-label="Workbench sections">
      {PHONE_BAR.map((it) => {
        const on = it.id === active;
        const badge = it.id === "changes" && changeCount > 0 ? (changeCount > 99 ? "99+" : String(changeCount)) : "";
        return (
          <button
            key={it.id}
            type="button"
            className={"wb-tabbar-btn" + (on ? " is-on" : "")}
            aria-current={on ? "page" : undefined}
            aria-label={badge ? it.label + ", " + badge + " changed" : it.label}
            onClick={() => onSelect(it.id)}
          >
            <span className="wb-tabbar-ic">
              <Ic name={it.icon} size={20} />
              {badge ? <span className="wb-tabbar-badge">{badge}</span> : null}
            </span>
            <span className="wb-tabbar-label">{it.label}</span>
          </button>
        );
      })}
    </nav>
  );
}

/* Workbench UX r2: a blocked claude or agy pane's question, docked above the
   key bar, every option a full-width button. A multi-select dialog or one
   with question tabs is answered in the terminal (or the chat). */
function PhoneAnswerCard({ id, session, onOpenChat }: { id: string; session: WorkbenchSession; onOpenChat?: () => void }) {
  const access = usePaneAccess();
  const device = useWbDevice();
  const readOnly = access.mode !== "control";
  const dialog = useLiveDialog(session);
  const [sending, setSending] = useState(false);
  if (!dialog) return null;
  const question = cleanDialogText(dialog.title || dialog.lines.find((l) => l.trim()) || "") || "Waiting for you";
  const simple = !dialog.multi && !dialog.tabs?.length && dialog.options.length > 0;
  const pick = (index: number) => {
    if (readOnly || sending) return;
    setSending(true);
    const req = session.agent === "codex" ? chatOption(id, index, device) : chatKeys(id, pickKeys(dialog, index), device);
    req
      .catch(() => {
        /* The card stays; the terminal shows what happened. */
      })
      .finally(() => setSending(false));
  };
  return (
    <section className="wb-answer" role="group" aria-label={"Answer: " + question}>
      <div className="wb-answer-head">
        <Ic name="shield-check" size={16} className="wb-answer-ic" />
        <p className="wb-answer-q" title={question}>
          {question}
        </p>
      </div>
      {simple ? (
        <>
          <div className="wb-answer-opts">
            {dialog.options.map((o, i) =>
              FREE_TEXT_OPTION.test(o.label.trim()) ? null : (
              <button
                key={o.key + ":" + i}
                type="button"
                className={"wb-answer-opt" + (i === 0 ? " is-primary" : "")}
                disabled={readOnly || sending}
                onClick={() => pick(i)}
              >
                <span className="wb-answer-n" aria-hidden="true">
                  {i + 1}
                </span>
                <span className="wb-answer-label">{o.label}</span>
              </button>
            ))}
          </div>
          {readOnly ? <p className="wb-answer-hint">Take over to answer</p> : null}
        </>
      ) : (
        <div className="wb-answer-alt">
          <span>Answer in the terminal</span>
          {onOpenChat ? (
            <button type="button" className="btn btn-ghost btn-sm" onClick={onOpenChat}>
              Open chat
            </button>
          ) : null}
        </div>
      )}
    </section>
  );
}

function PhoneWorkbench(props: PhoneProps) {
  const access = usePaneAccess();
  const git = useWbGit();
  const { layout, sessions, view } = props;
  const space = pickSpace(layout);
  const tab = pickTab(space);
  const [sheet, setSheet] = useState(false);
  const { attach: tabSheetAttach, full: tabSheetFull, gripProps: tabSheetGrip } = useSheetDrag(() => setSheet(false));
  const keys = useTermKeys();
  const fontSize = usePhoneFont();
  const viewport = useVisualViewport();
  const claimRef = useRef<(() => void) | null>(null);
  const [owner, setOwner] = useState(true);
  /* Spec 71 D2: a Claude pane opens in Chat on a phone. */
  const phoneIds = tab ? tabSessions(tab) : [];
  const phoneCurrent = tab && tab.focus && phoneIds.includes(tab.focus) ? tab.focus : phoneIds[0];
  const device = useWbDevice();
  const phoneChat = usePaneChat(phoneCurrent || "", phoneCurrent ? sessions[phoneCurrent] : undefined, true);
  const phoneView = phoneChat.view;

  /* Workbench UX r2: the bottom tab bar, hidden while the on-screen
     keyboard is up (the key bar rides on the keyboard then). */
  const barTab: PhoneBarTab = props.gitTab ?? "terminals";
  const selectBar = (t: PhoneBarTab) => {
    if (t !== "terminals") props.onGitTab(t);
    else if (props.gitTab) props.onTerminals();
    /* Terminals again on a pane goes back to the list, like a phone tab bar. */
    else if (view === "space") props.setView("home");
  };
  const bar = viewport?.keyboard ? null : <PhoneTabBar active={barTab} changeCount={props.changeCount} onSelect={selectBar} />;

  if (view === "home" || !space) {
    return (
      <>
        <main id="main" className={"wb-page wb-phone" + (bar ? " has-tabbar" : "")}>
          <header className="wb-phone-head">
            <button type="button" className="wb-back" aria-label="Open navigation" onClick={openNav}>
              <Ic name="menu" size={20} />
            </button>
            <h1>Workbench</h1>
            <button type="button" className="wb-icon-btn wb-icon-btn-lg" aria-label="New terminal" aria-haspopup="dialog" onClick={props.onNewTerminal}>
              <Ic name="plus" size={18} />
            </button>
          </header>
          <div className="wb-phone-panel">{props.panel}</div>
        </main>
        {bar}
      </>
    );
  }

  const ids = tab ? tabSessions(tab) : [];
  const current = tab && tab.focus && ids.includes(tab.focus) ? tab.focus : ids[0];
  const index = Math.max(0, ids.indexOf(current || ""));
  const session = current ? sessions[current] : undefined;
  const status = statusOf(session);
  const counts = space.tabs.reduce(
    (acc, t) => {
      const s = tabStatus(t, sessions);
      if (s === "working") acc.working++;
      if (s === "blocked") acc.blocked++;
      return acc;
    },
    { working: 0, blocked: 0 }
  );
  const summary =
    space.tabs.length + (space.tabs.length === 1 ? " tab" : " tabs") +
    (counts.working ? " · " + counts.working + " working" : "") +
    (counts.blocked ? " · " + counts.blocked + " need you" : "");
  const go = (delta: number) => {
    if (!tab || ids.length < 2) return;
    const next = ids[(index + delta + ids.length) % ids.length];
    if (next) props.onFocus(space.id, tab.id, next);
  };

  /* The space view pins itself to the visual viewport, so the key bar rides
     on top of the phone keyboard instead of hiding behind it. */
  const pinned = viewport
    ? { position: "fixed" as const, top: viewport.top, left: 0, right: 0, height: viewport.height, zIndex: 40 }
    : undefined;

  /* Workbench UX r2: the header names the shown pane like a desktop tab (an
     agent's task title, else "claude · usage-proxy"), with its branch and one
     state pill. */
  const info = current ? git?.gitOf(current) : undefined;
  const title = tab ? tabLabel(tab, sessions) : spaceLabel(space, sessions);
  const answerable = !!session && !!current && status === "blocked" && phoneView !== "chat";

  return (
    <>
    <main id="main" className={"wb-page wb-phone wb-phone-space" + (bar ? " has-tabbar" : "")} style={pinned}>
      <header className="wb-phone-top">
        <button type="button" className="wb-back" aria-label="Back" onClick={() => props.setView("home")}>
          <Ic name="chevron-left" size={22} />
        </button>
        <SpaceTile space={space} label={spaceLabel(space, sessions)} size={26} />
        <div className="wb-phone-title" title={spaceLabel(space, sessions) + " · " + summary}>
          <b>{title}</b>
          <span className="wb-phone-sub">
            {info ? (
              <span className="wb-phone-branch" title={info.branch + " · " + info.worktree}>
                <Ic name="git-branch" size={11} />
                <span className="wb-phone-sub-text">{info.short}</span>
              </span>
            ) : (
              <span className="wb-phone-sub-text">{spaceLabel(space, sessions)}</span>
            )}
            {session && current ? (
              <span className={"wb-pane-state wb-phone-state wb-pane-state-" + status}>
                <StatusDot status={status} />
                {paneStateText(status, session, props.workingSince(current))}
              </span>
            ) : null}
          </span>
        </div>
        {/* Owner, 2026-11-23: a clean title. "+" opens the New terminal
            launcher; the menu holds the view, new tab, accounts and the
            space (Files and Changes are in the tab bar). */}
        <button type="button" className="wb-icon-btn wb-icon-btn-lg" aria-label="New terminal" aria-haspopup="dialog" onClick={props.onNewTerminal}>
          <Ic name="plus" size={18} />
        </button>
        <button
          type="button"
          className="wb-icon-btn wb-icon-btn-lg"
          aria-label="Space actions"
          onClick={(e) => props.onMenu({ kind: "space", spaceId: space.id, anchor: e.currentTarget })}
        >
          <Ic name="ellipsis" size={18} />
        </button>
      </header>
      <div className="wb-strip">
        <div className="wb-strip-scroll">
          {space.tabs.map((t) => {
            const s = tabStatus(t, sessions);
            return (
              <button
                key={t.id}
                type="button"
                className={"wb-chip" + (t.id === tab?.id ? " is-on" : "")}
                onClick={() => props.onSelectTab(space.id, t.id)}
                onContextMenu={(e) => {
                  e.preventDefault();
                  props.onMenu({ kind: "tab", spaceId: space.id, tabId: t.id, anchor: e.currentTarget });
                }}
                {...longPress((el) => props.onMenu({ kind: "tab", spaceId: space.id, tabId: t.id, anchor: el }))}
              >
                <TabTiles ids={tabSessions(t)} focus={t.focus} sessions={sessions} />
                <span className="wb-tab-label">{tabLabel(t, sessions)}</span>
                {s === "working" || s === "blocked" || s === "done" ? <StatusDot status={s} /> : null}
              </button>
            );
          })}
        </div>
        <button type="button" className="wb-strip-count" aria-label="All tabs" onClick={() => setSheet(true)}>
          <span>{space.tabs.length}</span>
        </button>
      </div>
      {tab && current ? (
        <>
          {ids.length > 1 ? (
          <div className="wb-switcher">
            <button type="button" aria-label="Previous pane" onClick={() => go(-1)} disabled={ids.length < 2}>
              <Ic name="chevron-left" size={16} />
            </button>
            <ProgramTile session={session} size="pane" />
            <b>{programName(session)}</b>
            <LanaChip session={session} compact />
            <span className="wb-spacer" />
            {ids.length > 1 ? (
              <span className="wb-dots">
                {ids.map((id) => (
                  <i key={id} className={id === current ? "is-on" : ""} />
                ))}
              </span>
            ) : null}
            <span className="wb-switch-count">
              {index + 1}/{ids.length}
            </span>
            <button type="button" aria-label="Next pane" onClick={() => go(1)} disabled={ids.length < 2}>
              <Ic name="chevron-right" size={16} />
            </button>
          </div>
          ) : null}
          {!owner ? (
            <button type="button" className="wb-size-bar" onClick={() => claimRef.current?.()}>
              <Ic name="smartphone" size={14} />
              <span>Size follows another screen</span>
              <b>Fit to this screen</b>
            </button>
          ) : null}
          <TaskStrip dir={sessionDirOf(session)} />
          <div className={"wb-phone-term" + chatBodyClass(phoneChat)}>
            {session && current && phoneView === "chat" ? (
              <div className={chatHostClass(phoneChat)} inert={phoneChat.waiting}>
                <ChatPane
                  key={wbKey(current, device)}
                  sessionId={current}
                  session={session}
                  active
                  readOnly={access.mode !== "control"}
                  compact
                  starting={phoneChat.starting}
                  onReady={phoneChat.onReady}
                  onOpenTerminal={() => setPaneView(current, "terminal")}
                  onOpenFile={(link, fallback) => props.onOpenFile(current, link, fallback)}
                />
              </div>
            ) : null}
            <div className="wb-term-host" style={{ width: "100%", height: "100%" }}>
            <TermPane
              key={wbKey(current, device) + ":" + (session?.pid ?? 0) + ":" + access.mode}
              sessionId={current}
              device={device}
              mode={access.mode}
              pid={session?.pid ?? 0}
              onControlLost={access.onControlLost}
              fontSize={fontSize}
              sendRef={keys.sendRef}
              transformRef={keys.transformRef}
              sessionSize={session ? { cols: session.cols, rows: session.rows } : undefined}
              claimRef={claimRef}
              keyboardRef={keys.keyboardRef}
              onOwnerChange={setOwner}
              onOpenFile={props.onOpenFile}
            />
            </div>
          </div>
          {answerable && session && current ? (
            <PhoneAnswerCard
              key={current}
              id={current}
              session={session}
              onOpenChat={chatSupport(session.agent) === "yes" ? () => setPaneView(current, "chat") : undefined}
            />
          ) : null}
          {phoneView === "chat" && status !== "exited" ? null : status === "exited" ? (
            <div className="wb-phone-bar">
              <div>
                <b>Process exited {session?.exit_code ?? 0}</b>
              </div>
              <button type="button" className="btn btn-ghost btn-sm" onClick={() => props.onClose(current)}>
                Close
              </button>
              <button type="button" className="btn btn-primary btn-sm" onClick={() => props.onRestart(current)}>
                Restart
              </button>
            </div>
          ) : (
            <TermKeyBar
              ctrl={keys.ctrl}
              onKey={keys.key}
              keyboard={Boolean(viewport?.keyboard)}
              onToggleKeyboard={() =>
                viewport?.keyboard ? keys.keyboardRef.current?.blur() : keys.keyboardRef.current?.focus()
              }
            />
          )}
        </>
      ) : (
        <div className="wb-empty">
          <p>No terminals in {spaceLabel(space, sessions)} yet.</p>
          <button type="button" className="btn btn-primary" onClick={props.onNewTerminal}>
            New terminal
          </button>
        </div>
      )}
      {sheet ? (
        <div className="wb-sheet-back" onClick={() => setSheet(false)}>
          <div
            ref={tabSheetAttach}
            className={"wb-sheet" + (tabSheetFull ? " is-full" : "")}
            role="dialog"
            aria-label="All tabs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="wb-sheet-grip sheet-grip" {...tabSheetGrip} />
            <div className="wb-sheet-head">
              <div>
                <b>{spaceLabel(space, sessions)}</b>
                <span>
                  {space.tabs.length} {space.tabs.length === 1 ? "tab" : "tabs"} · sorted by status
                </span>
              </div>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => {
                  setSheet(false);
                  props.onNewTerminal();
                }}
              >
                <Ic name="plus" size={14} /> New terminal
              </button>
            </div>
            <div className="wb-sheet-grid">
              {[...space.tabs]
                .sort((a, b) => STATUS_ORDER.indexOf(tabStatus(a, sessions)) - STATUS_ORDER.indexOf(tabStatus(b, sessions)))
                .map((t) => {
                  const s = tabStatus(t, sessions);
                  const n = tabSessions(t).length;
                  const focusId = t.focus || tabSessions(t)[0];
                  const focus = focusId ? sessions[focusId] : undefined;
                  return (
                    <div key={t.id} className="wb-card-wrap">
                    <button
                      type="button"
                      className={"wb-card" + (t.id === tab?.id ? " is-on" : "")}
                      onClick={() => {
                        props.onSelectTab(space.id, t.id);
                        setSheet(false);
                      }}
                      {...longPress((el) => props.onMenu({ kind: "tab", spaceId: space.id, tabId: t.id, anchor: el }))}
                    >
                      <span className="wb-card-preview">
                        <ProgramTile session={focus} size="pane" />
                        <span>{focus?.program || "shell"}</span>
                      </span>
                      <span className="wb-card-foot">
                        <span>
                          <b>{tabLabel(t, sessions)}</b>
                          <span className={"wb-card-sub wb-card-sub-" + s}>
                            {s === "blocked" ? "needs you" : STATUS_LABEL[s].toLowerCase()} · {n} {n === 1 ? "pane" : "panes"}
                          </span>
                        </span>
                        <StatusDot status={s} />
                      </span>
                    </button>
                    <button
                      type="button"
                      className="wb-card-x"
                      aria-label={"Close tab " + tabLabel(t, sessions)}
                      onClick={() => props.onCloseTab(space.id, t.id)}
                    >
                      <Ic name="x" size={14} />
                    </button>
                    </div>
                  );
                })}
            </div>
          </div>
        </div>
      ) : null}
    </main>
    {bar}
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Page                                                                */
/* ------------------------------------------------------------------ */

const PANEL_KEY = "lana.workbench.panel";
const PANEL_WIDTH_KEY = "lana.workbench.panelWidth";
const PANEL_WIDTH = 288;
const PANEL_MIN = 200;
const PANEL_MAX = 520;

function readPanelWidth(): number {
  try {
    const n = Number(window.localStorage.getItem(PANEL_WIDTH_KEY));
    return n >= PANEL_MIN && n <= PANEL_MAX ? n : PANEL_WIDTH;
  } catch {
    return PANEL_WIDTH;
  }
}

/* A daemon message as a sentence: "no such file: …" -> "No such file: …". */
function capitalize(text: string): string {
  return text ? text.charAt(0).toUpperCase() + text.slice(1) : text;
}

function savePanelWidth(width: number): void {
  try {
    window.localStorage.setItem(PANEL_WIDTH_KEY, String(Math.round(width)));
  } catch {
    /* Storage is optional. */
  }
}

function readPanelOpen(): boolean {
  try {
    return window.localStorage.getItem(PANEL_KEY) !== "closed";
  } catch {
    return true;
  }
}

/* herdr's "done" set, kept per browser so a reload keeps the blue dots. */
const DONE_KEY = "lana.workbench.done";

function readDone(): Set<string> {
  try {
    const raw = JSON.parse(window.localStorage.getItem(DONE_KEY) || "[]");
    return new Set(Array.isArray(raw) ? raw.filter((x): x is string => typeof x === "string") : []);
  } catch {
    return new Set();
  }
}

function saveDone(ids: Set<string>): void {
  try {
    window.localStorage.setItem(DONE_KEY, JSON.stringify([...ids]));
  } catch {
    /* Storage is optional. */
  }
}

function dropDone(ids: Set<string>, id: string): Set<string> {
  if (!ids.has(id)) return ids;
  const next = new Set(ids);
  next.delete(id);
  return next;
}

function readWindowActive(): boolean {
  return typeof document !== "undefined" && document.visibilityState === "visible" && document.hasFocus();
}

/* The owner is looking at a session: it is the focused pane of the shown tab
   and the window is in front. */
function inView(layout: WbLayout, id: string): boolean {
  const t = pickTab(pickSpace(layout));
  return !!t && t.focus === id && readWindowActive();
}

/* Desktop terminal text size (⌘+ ⌘− ⌘0). */
const DESK_FONT_KEY = "lana.workbench.fontSize";
const DESK_FONT = 13;
const DESK_FONT_MIN = 9;
const DESK_FONT_MAX = 24;

function readDeskFont(): number {
  try {
    const n = Number(window.localStorage.getItem(DESK_FONT_KEY));
    return n >= DESK_FONT_MIN && n <= DESK_FONT_MAX ? n : DESK_FONT;
  } catch {
    return DESK_FONT;
  }
}

function saveDeskFont(n: number): void {
  try {
    window.localStorage.setItem(DESK_FONT_KEY, String(n));
  } catch {
    /* Storage is optional. */
  }
}

const NO_SESSIONS: Sessions = {};

/* A laptop's sessions with their done marks (kept by wbKey). */
function withDone(list: Sessions, done: ReadonlySet<string>, device?: string): Sessions {
  if (done.size === 0) return list;
  const next: Sessions = { ...list };
  for (const s of Object.values(list)) if (done.has(wbKey(s.id, device))) next[s.id] = { ...s, done: true };
  return next;
}

function useDoneMarks(list: Sessions, done: ReadonlySet<string>, device?: string): Sessions {
  const starting = useStartingVersion();
  return useMemo(() => {
    const out = withDone(list, done, device);
    let next = out;
    for (const s of Object.values(out)) {
      const shown = withStarting(s, wbKey(s.id, device));
      if (shown === s) continue;
      if (next === out) next = { ...out };
      next[s.id] = shown;
    }
    return next;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- starting is the version of the store withStarting reads.
  }, [list, done, device, starting]);
}

/* The folders of the open terminals in every space (spec 91 REQ-WNS-004). */
function openFolders(layout: WbLayout, sessions: Sessions): LauncherFolder[] {
  const out: LauncherFolder[] = [];
  const seen = new Set<string>();
  for (const sp of layout.spaces) {
    for (const id of sp.tabs.flatMap(tabSessions)) {
      const dir = sessionDirOf(sessions[id]);
      if (!dir || seen.has(dir)) continue;
      seen.add(dir);
      const shown = dir.replace(/^\/(Users|home)\/[^/]+/, "~");
      const where = folderName(dir) === "~" ? "Home folder" : shown;
      out.push({ path: dir, label: folderName(dir) || dir, detail: where + " · space " + spaceLabel(sp, sessions), color: sp.color });
    }
  }
  return out;
}

/* The pane boxes on screen, for ⌥⌘ arrows. */
function paneRects(): { id: string; left: number; top: number; right: number; bottom: number }[] {
  return Array.from(document.querySelectorAll<HTMLElement>(".wb-workspace .wb-pane[data-session]")).map((el) => {
    const r = el.getBoundingClientRect();
    return { id: el.dataset.session || "", left: r.left, top: r.top, right: r.right, bottom: r.bottom };
  });
}

/* Workbench UX r2: unplaced sessions are adopted into the active space once
   they stayed unplaced this long (see the rule in WorkbenchPage); the toast
   that says so stays this long. Undone ids are kept for this browser
   session. */
const ADOPT_SETTLE_MS = 2500;
const ADOPT_TOAST_MS = 10000;
const UNDONE_KEY = "lana.workbench.adoptUndone";

function readUndone(): Set<string> {
  try {
    const raw = JSON.parse(window.sessionStorage.getItem(UNDONE_KEY) || "[]");
    return new Set(Array.isArray(raw) ? raw.filter((x): x is string => typeof x === "string") : []);
  } catch {
    return new Set();
  }
}

function saveUndone(ids: string[]): void {
  try {
    const all = readUndone();
    for (const id of ids) all.add(id);
    window.sessionStorage.setItem(UNDONE_KEY, JSON.stringify([...all]));
  } catch {
    /* Storage is optional. */
  }
}

/* Workbench UX r2: the Router's Claude Code, Antigravity and Codex accounts,
   for the pane header's account chip and the launcher's account launches.
   Read once a claude, agy or codex pane is on screen, again when a pane runs
   under a folder no account matches, and on demand (`reload`). A failed read
   leaves that provider empty: the chip then says "Account". */
interface RouterAccounts {
  claude: ClaudeAccount[];
  agy: AntigravityAccount[];
  agyBinary: string;
  codex: CodexAccount[];
}

async function readRouterAccounts(device?: string): Promise<RouterAccounts> {
  const [claude, agy, codex] = await Promise.all([
    getClaudeAgent(device).catch(() => null),
    getAntigravity(device).catch(() => null),
    getCodex(device).catch(() => null),
  ]);
  return {
    claude: claude?.accounts ?? [],
    agy: agy?.accounts ?? [],
    agyBinary: agy?.binary ?? "",
    codex: codex?.accounts ?? [],
  };
}

/* The accounts of the laptop on screen. */
function useRouterAccounts(enabled: boolean, wantKey: string, device: string | undefined): RouterAccounts | null {
  const [read, setRead] = useState<{ device?: string; accounts: RouterAccounts } | null>(null);
  const asked = useRef<string | null>(null);
  useEffect(() => {
    const key = wbKey(wantKey, device);
    if (!enabled || asked.current === key) return;
    asked.current = key;
    void readRouterAccounts(device).then((accounts) => {
      if (asked.current === key) setRead({ device, accounts });
    });
  }, [enabled, wantKey, device]);
  return read && read.device === device ? read.accounts : null;
}

/* Finds a launcher account by its Router name, else its label or shown name. */
function findAccount<T extends { name: string; label?: string; display_name?: string }>(list: T[], key: string): T | undefined {
  return list.find((a) => a.name === key) ?? list.find((a) => a.label === key || a.display_name === key);
}

/* The agent whose account a pane runs on: the conversation's agent, else the
   detected one, else the one resumed into it; undefined for other programs. */
function accountAgent(s: WorkbenchSession | undefined): "claude" | "agy" | "codex" | undefined {
  const agent = s?.conversation_agent || s?.agent || s?.resumed_agent;
  return agent === "claude" || agent === "agy" || agent === "codex" ? agent : undefined;
}

/* The folder a pane's account is known by: only when the core reports a
   switchable conversation (spec 82/83) is agent_config_dir trusted ("" is
   the built-in account). */
function paneAccountDir(s: WorkbenchSession | undefined): string | undefined {
  return s?.account_switch === "ready" ? s.agent_config_dir || "" : undefined;
}

function paneAccount(
  s: WorkbenchSession | undefined,
  accounts: RouterAccounts | null,
  emailText: (text: string) => string = (t) => t
): PaneAccount | null {
  const agent = accountAgent(s);
  if (!agent) return null;
  const dir = paneAccountDir(s);
  const fallback: PaneAccount = { name: "Account", tip: "Accounts · switch this pane or open another account" };
  if (dir === undefined) return fallback;
  const list: { builtin: boolean; name: string; display_name: string; dir: string }[] =
    agent === "agy"
      ? (accounts?.agy ?? []).map((a) => ({ builtin: a.builtin, name: a.name, display_name: a.display_name, dir: a.home }))
      : agent === "codex"
        ? (accounts?.codex ?? []).map((a) => ({ builtin: a.builtin, name: a.name, display_name: a.label || a.email || a.name, dir: a.home || "" }))
        : (accounts?.claude ?? []).map((a) => ({ builtin: a.builtin, name: a.name, display_name: a.display_name, dir: a.config_dir }));
  const found = dir === "" ? list.find((a) => a.builtin) : list.find((a) => a.dir === dir);
  const where = dir ? "\n" + dir.replace(/^\/Users\/[^/]+/, "~") : "";
  if (found) {
    const name = emailText(found.display_name || found.name);
    return { name, tip: "Runs on " + name + where + "\nSwitch here or open another account" };
  }
  /* Accounts not read yet, or a folder no account owns: a named account's
     folder is named after it (…/claude-3), the built-in one has none. */
  if (dir === "") return { name: "Built-in", tip: "Runs on the built-in account\nSwitch here or open another account" };
  return { name: emailText(folderName(dir)), tip: "Runs under " + dir.replace(/^\/Users\/[^/]+/, "~") + "\nSwitch here or open another account" };
}

/* Spec 95: the linked laptop on screen. Its last known name stays for when it
   goes offline. */
interface WbTarget {
  id: string;
  name: string;
}

export function WorkbenchPage({ dir }: { dir?: string } = {}) {
  const [target, setTarget] = useState<WbTarget | null>(null);
  return (
    <WbDeviceContext.Provider value={target?.id}>
      <WorkbenchView dir={dir} target={target} setTarget={setTarget} />
    </WbDeviceContext.Provider>
  );
}

function WorkbenchView({ dir, target, setTarget }: { dir?: string; target: WbTarget | null; setTarget: (t: WbTarget | null) => void }) {
  const emailText = useEmailText();
  const device = useWbDevice();
  const [hub] = useState(() => new WorkbenchHub());
  const snap = useSyncExternalStore(hub.subscribe, hub.snapshot, hub.snapshot);
  const allOnline = useOnlineDevices();
  const onlineWbDevices = useMemo(() => allOnline.filter((d) => hasDeviceFeature(d, "workbench")), [allOnline]);
  const onlineKey = onlineWbDevices.map((d) => d.id).join(",");
  useEffect(() => hub.sync(onlineKey ? onlineKey.split(",") : []), [hub, onlineKey]);
  useEffect(() => {
    hub.local.start();
    return () => {
      hub.local.stop();
      hub.sync([]);
    };
  }, [hub]);
  const onlineTarget = device ? onlineWbDevices.find((d) => d.id === device) : undefined;
  /* Offline: the page stays on that laptop and does nothing at all; it never
     falls back to this one (REQ-MDV-033). */
  const offline = Boolean(device) && !onlineTarget;
  const deviceName = onlineTarget?.name || target?.name || "";
  /* Everything below reads and changes this one store. */
  const store = hub.store(device);
  const { layout, sessions: liveSessions, loaded, error } = storeState(snap, device);
  const show = (id: string | undefined) => {
    if (id === device) return;
    const dev = id ? onlineWbDevices.find((d) => d.id === id) : undefined;
    setTarget(id ? { id, name: dev?.name || "Laptop" } : null);
  };
  const requestedDir = deepLinkDir(dir);
  const phone = useSyncExternalStore(subscribePhone, readPhone, () => false);
  /* Spec 57 (REQ-RA-085): a remote browser attaches in view mode until it
     unlocks control. */
  const remoteControl = useRemoteControl();
  const refreshControl = remoteControl.refresh;
  const paneAccess = useMemo<PaneAccess>(
    () => ({
      mode: remoteControl.canControl ? "control" : "view",
      onControlLost: refreshControl,
    }),
    [remoteControl.canControl, refreshControl]
  );
  const [panelOpen, setPanelOpen] = useState(readPanelOpen);
  const [panelWidth, setPanelWidth] = useState(readPanelWidth);
  const startResize = (event: ReactPointerEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = panelWidth;
    let latest = startWidth;
    const move = (e: PointerEvent) => {
      latest = Math.min(PANEL_MAX, Math.max(PANEL_MIN, startWidth + e.clientX - startX));
      setPanelWidth(latest);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      document.body.classList.remove("wb-resizing");
      savePanelWidth(latest);
    };
    document.body.classList.add("wb-resizing");
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };
  /* The panel slides: opening mounts it and grows it from zero; closing
     shrinks it to zero and unmounts it when the slide ends. */
  const [panelMotion, setPanelMotion] = useState<"in" | "out" | null>(null);
  const panelTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(panelTimer.current), []);
  /* Spec 66 (owner, 2026-11-21): the git panel hides the Spaces sidebar while
     it is open and brings it back after; a hand toggle in between wins. */
  const sidebarAuto = useRef(false);
  const togglePanel = (opts?: unknown) => {
    const auto = !!opts && typeof opts === "object" && (opts as { auto?: boolean }).auto === true;
    const instant = !!opts && typeof opts === "object" && (opts as { instant?: boolean }).instant === true;
    const next = !panelOpen || panelMotion === "out";
    if (!auto) sidebarAuto.current = false;
    try {
      /* An automatic hide is not the owner's choice: keep the stored one. */
      if (!auto) window.localStorage.setItem(PANEL_KEY, next ? "open" : "closed");
    } catch {
      /* Storage is optional. */
    }
    clearTimeout(panelTimer.current);
    if (reducedMotion() || instant) {
      setPanelMotion(null);
      setPanelOpen(next);
      return;
    }
    holdLayout();
    setPanelOpen(true);
    setPanelMotion(next ? "in" : "out");
    panelTimer.current = setTimeout(() => {
      setPanelMotion(null);
      if (!next) setPanelOpen(false);
    }, LAYOUT_MOTION_MS);
  };
  /* herdr's "done": agents that finished while their pane was not in view.
     Kept per browser; cleared when the pane is focused in a focused window. */
  const [doneIds, setDoneIds] = useState<Set<string>>(readDone);
  useEffect(() => saveDone(doneIds), [doneIds]);
  const sessions = useDoneMarks(liveSessions, doneIds, device);
  /* This laptop's own, for the panel and the launcher while a linked one is
     on screen. */
  const localLayout = snap.local.layout;
  const localSessions = useDoneMarks(snap.local.sessions, doneIds);
  const remoteWbDevices = useMemo<RemoteWorkbenchDevice[]>(
    () =>
      onlineWbDevices.map((dev) => {
        const state = storeState(snap, dev.id);
        return { deviceId: dev.id, deviceName: dev.name, layout: state.layout, sessions: withDone(state.sessions, doneIds, dev.id) };
      }),
    [onlineWbDevices, snap, doneIds]
  );
  useTaskFolders(
    [{ device: undefined, layout: localLayout, sessions: localSessions }, ...remoteWbDevices.map((d) => ({ ...d, device: d.deviceId }))].flatMap((on) =>
      [...on.layout.spaces.map((sp) => sp.dir || ""), ...Object.values(on.sessions).map(sessionDirOf)].map((path) => ({ path, device: on.device }))
    )
  );
  const [windowActive, setWindowActive] = useState(readWindowActive);
  useEffect(() => {
    const sync = () => setWindowActive(readWindowActive());
    window.addEventListener("focus", sync);
    window.addEventListener("blur", sync);
    document.addEventListener("visibilitychange", sync);
    return () => {
      window.removeEventListener("focus", sync);
      window.removeEventListener("blur", sync);
      document.removeEventListener("visibilitychange", sync);
    };
  }, []);
  const [deskFont, setDeskFont] = useState(readDeskFont);
  const chimedAt = useRef<Record<string, number>>({});
  const [soundOn, setSoundOn] = useState(soundEnabled);
  useEffect(() => {
    /* Browsers allow audio only after a gesture: unlock on the first one. */
    const unlock = () => unlockAudio();
    window.addEventListener("pointerdown", unlock);
    window.addEventListener("keydown", unlock);
    return () => {
      window.removeEventListener("pointerdown", unlock);
      window.removeEventListener("keydown", unlock);
    };
  }, []);
  const setError = (message: string, on: WorkbenchStore = store) => on.setError(message);
  /* A preview that could not open (spec 61 REQ-WP-011): a notice with a close
     button, not the load error's Retry; it also goes away on its own. */
  const [previewNotice, setPreviewNotice] = useState("");
  useEffect(() => {
    if (!previewNotice) return;
    const timer = window.setTimeout(() => setPreviewNotice(""), 6000);
    return () => window.clearTimeout(timer);
  }, [previewNotice]);
  /* Spec 61 REQ-WP-012: one previewed file at a time; a new activation
     replaces it. The panel itself, not the shared layout document. */
  /* Spec 66 REQ-WG-063: a resolved ⌘+click goes to the git panel's Files tab
     (set once the git hook below exists). */
  const showPreviewRef = useRef<(sessionId: string, data: WorkbenchPreview) => void>(() => {});
  const [phoneView, setPhoneView] = useState<"home" | "space">("home");
  const [closing, setClosing] = useState<ReadonlySet<string>>(() => new Set<string>());
  const [entering, setEntering] = useState<ReadonlySet<string>>(() => new Set<string>());
  useEffect(() => {
    store.setClosing(closing);
  }, [store, closing]);
  const fadeTimers = useRef<Set<ReturnType<typeof setTimeout>>>(new Set());
  useEffect(
    () => () => {
      for (const timer of fadeTimers.current) clearTimeout(timer);
    },
    []
  );
  const markEntering = useCallback((id: string) => {
    setEntering((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));
    const timer = setTimeout(() => {
      fadeTimers.current.delete(timer);
      setEntering((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }, ENTER_FADE_MS);
    fadeTimers.current.add(timer);
  }, []);

  const update = (fn: (l: WbLayout) => WbLayout) => store.update(fn);

  /* Spec 61 REQ-WP-011: ask the daemon to read a path a terminal pointed at.
     The space's folder rides along as the relative-path fallback. A 404/403
     shows a short notice and opens nothing. */
  const deviceRef = useRef(device);
  useEffect(() => {
    deviceRef.current = device;
  }, [device]);
  const openPreview = (sessionId: string, link: string, fallback?: string) => {
    const where = locate(store.state.layout, sessionId);
    const dir = where ? spaceCwd(where.space, store.state.sessions) || where.space.dir : "";
    /* A path joined from wrapped lines falls back to the piece that was
       clicked; when both are missing, the notice names the joined path. */
    previewWorkbenchFile(sessionId, link, dir, device)
      .catch((err) => {
        if (!fallback || !(err instanceof ApiError) || err.status !== 404) throw err;
        return previewWorkbenchFile(sessionId, fallback, dir, device).catch(() => {
          throw err;
        });
      })
      .then((data) => {
        if (deviceRef.current !== device) return;
        /* A folder outside any git repo opens as a plain tree in Files. */
        setPreviewNotice("");
        showPreviewRef.current(sessionId, data);
      })
      .catch((err) => {
        if (err instanceof ApiError && err.status === 404) {
          /* The daemon's message names the path it tried. */
          setPreviewNotice(err.message ? capitalize(err.message) : "No such file.");
        } else if (err instanceof ApiError && err.status === 403) {
          setPreviewNotice("That file is not allowed.");
        } else {
          setPreviewNotice(errorMessage(err));
        }
      });
  };

  /* A session that changed on any laptop: its done mark, and the chime (this
     laptop's, and the one on screen). */
  const onSession: SessionChange = (before, after, id, from) => {
    const key = wbKey(id, from.device);
    if (!after) {
      setDoneIds((prev) => dropDone(prev, key));
      return;
    }
    const finished = agentFinished(before, after);
    if (after.state === "working" || after.state === "exited" || after.needs_you || after.resume_pending) {
      setDoneIds((prev) => dropDone(prev, key));
    } else if (finished && !(from.device === deviceRef.current && inView(from.state.layout, id))) {
      setDoneIds((prev) => (prev.has(key) ? prev : new Set(prev).add(key)));
    }
    if (!before || !after.agent || (from.device && from.device !== deviceRef.current)) return;
    const now = Date.now();
    const kind = !before.needs_you && after.needs_you ? "needs" : finished ? "done" : null;
    if (kind && now - (chimedAt.current[key] || 0) > 10000) {
      chimedAt.current[key] = now;
      chime(kind);
    }
  };
  useEffect(() => {
    hub.listen(onSession);
  });

  const space = pickSpace(layout);
  const tab = pickTab(space);
  const viewFocus = tab?.focus;
  /* The pane a phone shows: the tab's focus, else its first pane. */
  const phoneTabIds = tab ? tabSessions(tab) : [];
  const phonePane = tab?.focus && phoneTabIds.includes(tab.focus) ? tab.focus : phoneTabIds[0];
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- dropDone returns the same set when nothing changes.
    if (windowActive && viewFocus) setDoneIds((prev) => dropDone(prev, wbKey(viewFocus, device)));
  }, [windowActive, viewFocus, device]);

  const create = async (dir: string, command?: string[], title?: string, on: WorkbenchStore = store) => {
    const s = await createWorkbenchSession({ dir: dir || undefined, command, title }, on.device);
    if (command?.[0]) markAgentStarting(wbKey(s.id, on.device), command[0]);
    on.putSession(s);
    return s;
  };

  const createAccount = async (
    dir: string,
    line: string,
    title?: string,
    claudeAccount?: string,
    agyAccount?: string,
    on: WorkbenchStore = store
  ) => {
    const s = await createAccountSession(dir, line, title, claudeAccount, agyAccount, on.device);
    /* A titled one is an account's sign-in: it belongs in the terminal. */
    if (!title) markAgentStarting(wbKey(s.id, on.device), claudeAccount ? "claude" : agyAccount ? "agy" : "codex");
    on.putSession(s);
    return s;
  };

  /* A session this page just started goes into the active space: beside the
     focused pane when `split` is set (as the pane split actions do), else in
     a new tab. REQ-WP-021: it takes the focus and the keyboard at once;
     REQ-WP-023: it fades in. */
  const placeNew = (spaceId: string, sessionId: string, split?: "row" | "col", title?: string, on: WorkbenchStore = store) => {
    markEntering(sessionId);
    on.update((l) => {
      const sp = l.spaces.find((x) => x.id === spaceId);
      const t = pickTab(sp);
      const ids = t ? tabSessions(t) : [];
      const focus = t?.focus && ids.includes(t.focus) ? t.focus : ids[0];
      if (split && t && focus) return splitPane(l, spaceId, t.id, focus, sessionId, split);
      return addTab(l, spaceId, sessionId, title);
    });
    setPhoneView("space");
  };

  /* A new tab opens in the folder of the space's active terminal, or in the
     repo's main checkout when that terminal is in a worktree (owner,
     2026-12-23). A task's own folder stays: its work is only there. An empty
     space opens in its own folder. The launcher passes its own folder and,
     for a split, the direction. */
  const newDirOf = (on: WorkbenchStore): string => {
    const sp = pickSpace(on.state.layout);
    if (!sp) return "";
    const cwd = spaceCwd(sp, on.state.sessions) || sp.dir;
    return taskWorktree(cwd) || parentDir(cwd, on.device);
  };
  const newTerminal = async (opts?: { dir?: string; split?: "row" | "col" }, on: WorkbenchStore = store) => {
    const sp = pickSpace(on.state.layout);
    if (!sp || !on.writable) return;
    try {
      const s = await create(opts?.dir ?? newDirOf(on), undefined, undefined, on);
      placeNew(sp.id, s.id, opts?.split, undefined, on);
    } catch (err) {
      setError(errorMessage(err), on);
    }
  };

  /* Workbench UX r2: "+" and ⌘T open the New terminal launcher; spec 91:
     New space opens it in New space mode. */
  const [launcherOpen, setLauncherOpen] = useState(false);
  const [launcherMode, setLauncherMode] = useState<LauncherMode>("terminal");
  const [launcherDevice, setLauncherDevice] = useState<string | undefined>(undefined);
  const [launcherFixed, setLauncherFixed] = useState(false);
  const openTerminalLauncher = (on: WorkbenchStore = store, fixed = false) => {
    setLauncherFixed(fixed);
    setLauncherMode("terminal");
    setLauncherDevice(on.device);
    setLauncherOpen(true);
  };

  /* Spec 91 REQ-WNS-001: "+ New space", ⇧⌘T and the phone's New space open
     the launcher in New space mode (the folder and what to start). */
  const newSpace = (on: WorkbenchStore = store) => {
    setLauncherMode("space");
    setLauncherDevice(on.device);
    setLauncherOpen(true);
  };

  /* Spec 66: Files, Changes and Worktrees. A session started from the panel
     opens as a new tab of the active space (model A). */
  const gitOpenTab = (dir: string, program: "claude" | "shell") => {
    const sp = pickSpace(store.state.layout);
    if (!sp) return;
    create(dir, program === "claude" ? ["claude"] : undefined, program === "claude" ? "Claude Code" : undefined)
      .then((s) => {
        markEntering(s.id);
        update((l) => addTab(l, sp.id, s.id));
        setPhoneView("space");
      })
      .catch((err) => setError(errorMessage(err)));
  };
  /* Spec 99: the Tasks panel sits in the same place, so one gives way. */
  const closeTasksRef = useRef<() => void>(() => {});
  const onGitOpenChange = (open: boolean, instant?: boolean) => {
    if (open) closeTasksRef.current();
    if (phone) return;
    const sidebarShown = panelOpen && panelMotion !== "out";
    if (open && sidebarShown) {
      togglePanel({ auto: true, instant });
      sidebarAuto.current = true;
    } else if (!open && sidebarAuto.current) {
      sidebarAuto.current = false;
      if (!sidebarShown) togglePanel({ auto: true, instant });
    }
  };
  const git = useWorkbenchGit({ layout, sessions: offline ? NO_SESSIONS : sessions, space: offline ? undefined : space, tab: offline ? undefined : tab, phone, openTab: gitOpenTab, onOpenChange: onGitOpenChange });
  /* Focus mode's single pane, for the keyboard shortcuts (split, zoom, focus). */
  const focusOnlyRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    const ids = tab ? paneSessions(tab.root) : [];
    const zoomedNow = !!tab?.zoom && ids.includes(tab.zoom);
    focusOnlyRef.current =
      !phone && !zoomedNow && git.open && git.focusMode && ids.length > 1 ? (tab?.focus && ids.includes(tab.focus) ? tab.focus : ids[0]) : undefined;
  });
  /* A page loaded with the git panel open hides the sidebar the same way. */
  const gitMountSynced = useRef(false);
  useEffect(() => {
    if (gitMountSynced.current || phone || !loaded) return;
    gitMountSynced.current = true;
    if (git.open && panelOpen) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- one-time sync of the sidebar with a panel restored open
      togglePanel({ auto: true });
      sidebarAuto.current = true;
    }
  });
  useEffect(() => {
    showPreviewRef.current = git.showPreview;
  });
  /* REQ-WG-073: the tab under the pointer, after a short delay. */
  const [tabHover, setTabHover] = useState<{ id: string; rect: DOMRect } | null>(null);
  const hoverTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(hoverTimer.current), []);
  /* Workbench UX r2: "+" and ⌘T open the New terminal launcher (it holds
     what the old "⌄" menu had); ⇧-click on "+" still opens a shell at once. */
  const [accountsAnchor, setAccountsAnchor] = useState<HTMLElement | null>(null);
  /* The pane header's account chip (claude, agy and codex panes). */
  const accountWant = useMemo(() => {
    const dirs = new Set<string>();
    let any = false;
    for (const s of Object.values(sessions)) {
      if (!accountAgent(s)) continue;
      any = true;
      const dir = paneAccountDir(s);
      if (dir !== undefined) dirs.add(dir);
    }
    return any ? [...dirs].sort().join("\n") : null;
  }, [sessions]);
  const routerAccounts = useRouterAccounts(accountWant !== null && !offline, accountWant ?? "", device);
  const spaceRef = useRef<HTMLSpanElement | null>(null);
  const [spaceMenu, setSpaceMenu] = useState(false);

  /* A close from a panel row can be another laptop's: it names its store. */
  const closePane = (id: string, on: WorkbenchStore) => {
    if (!on.writable) return;
    /* Spec 61 REQ-WP-022: move the focus off the closing pane at once, so it
       goes to the pane the user used before it (not the tab's first pane),
       before the fade. REQ-WP-023: the card fades out, then the kill goes. */
    if (locate(on.state.layout, id)?.tab.focus === id) on.update((l) => on.leaveFocus(l, id));
    setClosing((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));
    const timer = setTimeout(() => {
      fadeTimers.current.delete(timer);
      setClosing((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
      on.forget(id);
      /* A session that already went away has nothing to kill. */
      const live = Boolean(on.state.sessions[id]);
      on.update((l) => removeSession(l, id));
      if (live) killWorkbenchSession(id, on.device).catch(() => {});
    }, CLOSE_FADE_MS);
    fadeTimers.current.add(timer);
  };

  const actions: PaneActions = {
    onFocus: (id) => {
      const sp = pickSpace(store.state.layout);
      const t = pickTab(sp);
      if (sp && t && t.focus !== id) update((l) => focusPane(l, sp.id, t.id, id));
    },
    onSplit: async (id, dir) => {
      const sp = pickSpace(store.state.layout);
      const t = pickTab(sp);
      if (!sp || !t || !store.writable) return;
      try {
        const s = await create(sessions[id]?.cwd || sp.dir);
        /* REQ-WP-021: the new pane takes the focus and the keyboard at once
           (splitPane makes it the tab's focus); REQ-WP-023: it fades in. */
        markEntering(s.id);
        update((l) => splitPane(l, sp.id, t.id, id, s.id, dir));
      } catch (err) {
        setError(errorMessage(err));
      }
    },
    onZoom: (id) => {
      const sp = pickSpace(store.state.layout);
      const t = pickTab(sp);
      if (sp && t) withViewTransition(() => flushSync(() => update((l) => toggleZoom(l, sp.id, t.id, id))));
    },
    onClose: (id) => closePane(id, store),
    onRestart: (id) => {
      restartWorkbenchSession(id, device)
        .then((s) => store.putSession(s))
        .catch((err) => setError(errorMessage(err)));
    },
    onOpenFile: openPreview,
    onResize: (path, sizes) => {
      const sp = pickSpace(store.state.layout);
      const t = pickTab(sp);
      if (sp && t) update((l) => setSplitSizes(l, sp.id, t.id, path, sizes));
    },
    onMove: (source, target, side) => {
      const sp = pickSpace(store.state.layout);
      const t = pickTab(sp);
      if (sp && t) withViewTransition(() => flushSync(() => update((l) => movePane(l, sp.id, t.id, source, target, side))));
    },
    accountOf: (s) => paneAccount(s, routerAccounts, emailText),
    onAccounts: (id, anchor) => {
      /* The header's mousedown already focused the pane, so Switch here acts
         on it; a second click closes the popup. */
      actions.onFocus(id);
      setAccountsAnchor((prev) => (prev === anchor ? null : anchor));
    },
    workingSince: (id) => store.workingSince.get(id),
  };

  /* Spec 77: the Accounts popup reads the Router's Claude Code and
     Antigravity accounts; it needs no tool, so it is always on. */
  const [accountsSheet, setAccountsSheet] = useState(false);
  const { attach: accountsAttach, full: accountsFull, gripProps: accountsGrip } = useSheetDrag(() => setAccountsSheet(false));
  /* Spec 82: Switch here acts on the focused pane of the shown tab. */
  const accountsTab = pickTab(pickSpace(layout));
  const accountsFocusId = accountsTab?.focus || (accountsTab ? tabSessions(accountsTab)[0] : undefined);
  /* Spec 84 REQ-WBR-004, REQ-WBR-006: the outdated-core notice, the restart
     dialog it and the Accounts popup open, and a reload of the panes after
     any restart (the restored panes have new pids, so they attach again). */
  const coreRestart = useWorkbenchRestart(() => void hub.local.load());
  const accountActions: AccountActions = {
    focused: accountsFocusId ? sessions[accountsFocusId] ?? null : null,
    coreOutdated: !device && coreRestart.outdated,
    restartWorkbench: device ? undefined : coreRestart.open,
    /* The pane is the owner's shell with the account's line typed in, so
       exiting the agent returns to the prompt (spec 77 revision 7). */
    newTab: (line, title, claudeAccount, agyAccount) => {
      const sp = pickSpace(store.state.layout);
      if (!sp) return;
      createAccount(newDirOf(store), line, title, claudeAccount, agyAccount)
        .then((s) => {
          markEntering(s.id);
          update((l) => addTab(l, sp.id, s.id, title));
          setPhoneView("space");
        })
        .catch((err) => setError(errorMessage(err)));
    },
  };
  /* The phone's usage sheet (the desktop has a popover in the tab bar). */
  const [usageSheet, setUsageSheet] = useState(false);
  const { attach: usageAttach, full: usageFull, gripProps: usageGrip } = useSheetDrag(() => setUsageSheet(false));
  const accountsOverlay = (
    <>
      {usageSheet ? (
        <div className="wb-sheet-back" onClick={() => setUsageSheet(false)}>
          <div
            ref={usageAttach}
            className={"wb-sheet" + (usageFull ? " is-full" : "")}
            role="dialog"
            aria-label="Usage"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="wb-sheet-grip sheet-grip" {...usageGrip} />
            <WorkbenchUsagePanel />
          </div>
        </div>
      ) : null}
      {accountsAnchor ? (
        <AccountsPopover anchor={accountsAnchor} actions={accountActions} onClose={() => setAccountsAnchor(null)} />
      ) : null}
      {accountsSheet ? (
        <div className="wb-sheet-back" onClick={() => setAccountsSheet(false)}>
          <div
            ref={accountsAttach}
            className={"wb-sheet" + (accountsFull ? " is-full" : "")}
            role="dialog"
            aria-label="Accounts"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="wb-sheet-grip sheet-grip" {...accountsGrip} />
            <AccountsPanel actions={accountActions} onClose={() => setAccountsSheet(false)} />
          </div>
        </div>
      ) : null}
    </>
  );

  const openSession = (id: string, on: WorkbenchStore = store) => {
    show(on.device);
    const where = locate(on.state.layout, id);
    if (where) {
      on.update((l) => focusPane(selectTab(selectSpace(l, where.space.id), where.space.id, where.tab.id), where.space.id, where.tab.id, id));
    } else {
      const sp = pickSpace(on.state.layout);
      if (sp) on.update((l) => addTab(l, sp.id, id));
    }
    setPhoneView("space");
  };

  /* Spec 99: the managed tasks of this space, keyed by the space itself. */
  const taskPane = phonePane ? sessions[phonePane] : undefined;
  const tasks = useWorkbenchTasks({
    spaceId: offline || !loaded ? undefined : space?.id,
    device,
    deviceName,
    phone,
    focused: taskPane ? { id: taskPane.id, title: sessionTitle(taskPane), agent: Boolean(shownAgent(taskPane)) } : null,
    dir: sessionDirOf(taskPane) || space?.dir || "",
    hasSession: (id) => Boolean(sessions[id]),
    hasAgent: (id) => Boolean(sessions[id]?.agent),
    openSession: (id) => openSession(id),
    onOpenChange: (open) => {
      if (open && git.open) git.close();
    },
  });
  const tasksShown = tasks.open && !git.open;
  const closeTasks = tasks.close;
  useEffect(() => {
    closeTasksRef.current = closeTasks;
  }, [closeTasks]);

  /* Rename and close (spaces and tabs). */
  const [menu, setMenu] = useState<MenuTarget | null>(null);
  const openSpace = (id: string, on: WorkbenchStore) => {
    show(on.device);
    on.update((l) => selectSpace(l, id));
    setPhoneView("space");
  };
  const [manageSpaces, setManageSpaces] = useState(false);
  /* Spec 100: the space whose icon is being picked. */
  const [iconFor, setIconFor] = useState<{ spaceId: string; device?: string } | null>(null);
  const [dialog, setDialog] = useState<DialogState>(null);
  const findSpace = (id: string, on: WorkbenchStore) => on.state.layout.spaces.find((s) => s.id === id);
  const openRenameSpace = (spaceId: string, on: WorkbenchStore = store) => {
    const sp = findSpace(spaceId, on);
    if (sp) setDialog({ kind: "rename-space", spaceId, value: sp.auto === false ? sp.name : "", device: on.device });
  };
  const openRenameTab = (spaceId: string, tabId: string, on: WorkbenchStore = store) => {
    const t = findSpace(spaceId, on)?.tabs.find((x) => x.id === tabId);
    if (t) setDialog({ kind: "rename-tab", spaceId, tabId, value: t.title || "", device: on.device });
  };
  const killAll = (ids: string[], on: WorkbenchStore) => {
    for (const id of ids) {
      on.forget(id);
      killWorkbenchSession(id, on.device).catch(() => {});
    }
  };
  const closeTabNow = (spaceId: string, tabId: string, on: WorkbenchStore = store) => {
    const t = findSpace(spaceId, on)?.tabs.find((x) => x.id === tabId);
    if (!t || !on.writable) return;
    on.update((l) => closeTab(l, spaceId, tabId));
    on.forgetTab(tabId);
    killAll(tabSessions(t), on);
  };
  const closeSpaceNow = (spaceId: string, on: WorkbenchStore = store) => {
    const sp = findSpace(spaceId, on);
    if (!sp || !on.writable) return;
    on.update((l) => {
      const next = removeSpace(l, spaceId);
      return next.spaces.length ? next : addSpace(next, "~", "");
    });
    for (const t of sp.tabs) on.forgetTab(t.id);
    killAll(spaceSessions(sp), on);
  };
  const askCloseSpace = (spaceId: string, on: WorkbenchStore = store) => {
    const sp = findSpace(spaceId, on);
    if (!sp) return;
    const n = spaceSessions(sp).length;
    if (n === 0) closeSpaceNow(spaceId, on);
    else setDialog({ kind: "close-space", spaceId, label: spaceLabel(sp, on.state.sessions), terminals: n, device: on.device });
  };
  /* "~/…/workbench-r2/web/ui": home as ~, long paths keep their last parts. */
  const shortPath = (path: string): string => {
    const home = path.replace(/^\/(Users|home)\/[^/]+/, "~");
    const parts = home.split("/");
    return home.length > 34 && parts.length > 3 ? parts[0] + "/…/" + parts.slice(-2).join("/") : home;
  };
  /* Workbench UX r2: the desktop space menu says which space it is and
     offers Open, New terminal here and its colour before Rename / Close. */
  const spaceMenuParts = (spaceId: string, on: WorkbenchStore) => {
    const sp = findSpace(spaceId, on);
    if (!sp) return {};
    const label = spaceLabel(sp, on.state.sessions);
    const cwd = spaceCwd(sp, on.state.sessions);
    const n = spaceSessions(sp).length;
    const active = on === store && pickSpace(on.state.layout)?.id === sp.id;
    const open = () => {
      show(on.device);
      on.update((l) => selectSpace(l, sp.id));
    };
    return {
      header: (
        <div className="wb-menu-head">
          <SpaceTile space={sp} label={label} size={26} />
          <span className="wb-menu-head-text">
            <b>{label}</b>
            <span title={cwd || undefined}>{cwd ? shortPath(cwd) : n ? "" : "No terminals yet"}</span>
          </span>
        </div>
      ),
      items: (
        <>
          <MenuSeparator />
          {active ? null : (
            <MenuItem
              icon="arrow-right"
              onClick={() => {
                setMenu(null);
                open();
              }}
            >
              Open space
            </MenuItem>
          )}
          <MenuItem
            icon="square-terminal"
            kbd={active ? "⌘T" : undefined}
            onClick={() => {
              setMenu(null);
              if (!active) open();
              openTerminalLauncher(on);
            }}
          >
            New terminal here
          </MenuItem>
          {/* The sidebar shows this laptop's spaces (spec 100). */}
          {on === hub.local ? (
            <MenuItem
              icon={sp.pinned ? "pin-off" : "pin"}
              onClick={() => {
                setMenu(null);
                on.update((l) => setSpacePinned(l, sp.id, !sp.pinned));
              }}
            >
              {sp.pinned ? "Unpin from sidebar" : "Pin to sidebar"}
            </MenuItem>
          ) : null}
          <MenuItem
            icon="image"
            onClick={() => {
              setMenu(null);
              setIconFor({ spaceId: sp.id, device: on.device });
            }}
          >
            Change icon…
          </MenuItem>
          <div className="wb-menu-colors" role="group" aria-label="Space colour">
            {SPACE_COLORS.map((c) => (
              <button
                key={c}
                type="button"
                className={"wb-menu-swatch" + (c.toLowerCase() === sp.color.toLowerCase() ? " is-on" : "")}
                style={{ background: c }}
                aria-label={"Colour " + c}
                aria-pressed={c.toLowerCase() === sp.color.toLowerCase()}
                onClick={() => on.update((l) => setSpaceColor(l, sp.id, c))}
              />
            ))}
          </div>
          <MenuSeparator />
        </>
      ),
      closeLabel: n ? "Close space · " + n + (n === 1 ? " terminal" : " terminals") : "Close space",
    };
  };
  const menuStore = hub.store(menu?.device);
  const dialogStore = hub.store(dialog?.device);
  const iconStore = hub.store(iconFor?.device);
  const iconSpace = iconFor ? findSpace(iconFor.spaceId, iconStore) : undefined;
  const overlays = (
    <>
      {manageSpaces ? (
        <ManageSpacesDialog
          groups={[
            { name: "This laptop", layout: localLayout, sessions: localSessions },
            ...remoteWbDevices.map((d) => ({ device: d.deviceId, name: d.deviceName, layout: d.layout, sessions: d.sessions })),
          ]}
          currentDevice={device}
          onClose={() => setManageSpaces(false)}
          onOpen={(id, dev) => openSpace(id, hub.store(dev))}
          onRename={(id, name, dev) => hub.store(dev).update((l) => renameSpace(l, id, name))}
          onColor={(id, color, dev) => hub.store(dev).update((l) => setSpaceColor(l, id, color))}
          onIcon={(id, icon, dev) => hub.store(dev).update((l) => setSpaceIcon(l, id, icon))}
          onPin={(id, pinned) => hub.local.update((l) => setSpacePinned(l, id, pinned))}
          onCloseSpaces={(ids, dev) => ids.forEach((id) => closeSpaceNow(id, hub.store(dev)))}
        />
      ) : null}
      {iconSpace ? (
        <Modal title={"Icon of " + spaceLabel(iconSpace, iconStore.state.sessions)} size="sm" onClose={() => setIconFor(null)}>
          <IconPicker
            value={iconSpace.icon || ""}
            device={iconFor?.device}
            clearLabel="Use the letter"
            onPick={(icon) => {
              iconStore.update((l) => setSpaceIcon(l, iconSpace.id, icon));
              setIconFor(null);
            }}
          />
        </Modal>
      ) : null}
      {menu ? (
        <ActionMenu
          target={menu}
          onClose={() => setMenu(null)}
          onRename={() => (menu.kind === "space" ? openRenameSpace(menu.spaceId, menuStore) : openRenameTab(menu.spaceId, menu.tabId, menuStore))}
          onCloseTarget={() => (menu.kind === "space" ? askCloseSpace(menu.spaceId, menuStore) : closeTabNow(menu.spaceId, menu.tabId, menuStore))}
          {...(!phone && menu.kind === "space" ? spaceMenuParts(menu.spaceId, menuStore) : {})}
          extra={
            phone && menu.kind === "space" ? (
              <PhoneMenuExtra
                onDone={() => setMenu(null)}
                paneId={phonePane}
                session={phonePane ? sessions[phonePane] : undefined}
                onNewTerminal={() => openTerminalLauncher(menuStore)}
                onAccounts={() => setAccountsSheet(true)}
                onUsage={() => setUsageSheet(true)}
                onTasks={tasks.toggle}
                tasksNeedYou={tasks.needsYou}
              />
            ) : undefined
          }
        />
      ) : null}
      {dialog?.kind === "rename-space" ? (
        <RenameDialog
          title="Rename space"
          initial={dialog.value}
          placeholder={(() => {
            const sp = findSpace(dialog.spaceId, dialogStore);
            return sp ? folderName(spaceCwd(sp, dialogStore.state.sessions)) : "";
          })()}
          hint="Leave it empty to name the space after its folder again."
          onCancel={() => setDialog(null)}
          onSave={(value) => {
            dialogStore.update((l) => renameSpace(l, dialog.spaceId, value));
            setDialog(null);
          }}
        />
      ) : null}
      {dialog?.kind === "rename-tab" ? (
        <RenameDialog
          title="Rename tab"
          initial={dialog.value}
          placeholder="e.g. dev server"
          hint="Leave it empty to show the program's name again."
          onCancel={() => setDialog(null)}
          onSave={(value) => {
            dialogStore.update((l) => renameTab(l, dialog.spaceId, dialog.tabId, value));
            setDialog(null);
          }}
        />
      ) : null}
      {dialog?.kind === "close-space" ? (
        <CloseSpaceDialog
          label={dialog.label}
          terminals={dialog.terminals}
          onCancel={() => setDialog(null)}
          onConfirm={() => {
            closeSpaceNow(dialog.spaceId, dialogStore);
            setDialog(null);
          }}
        />
      ) : null}
    </>
  );

  /* GoRex-style shortcuts (workbenchShortcut). */
  const runShortcut = (sc: WbShortcut) => {
    /* An offline laptop's keys do nothing, here or there; the launcher still
       opens, to wait for it or to pick another one. */
    if (offline && sc.kind !== "new-tab" && sc.kind !== "new-space" && sc.kind !== "font") return;
    const sp = pickSpace(store.state.layout);
    const t = pickTab(sp);
    const ids = t ? tabSessions(t) : [];
    const focus = t?.focus && ids.includes(t.focus) ? t.focus : ids[0];
    switch (sc.kind) {
      case "new-tab":
        /* Workbench UX r2: ⌘T opens the New terminal launcher. */
        openTerminalLauncher();
        break;
      case "new-space":
        void newSpace();
        break;
      case "split":
        /* In focus mode a split would hide at once: show every pane first. */
        if (focusOnlyRef.current) git.setFocusMode(false);
        if (focus) void actions.onSplit(focus, sc.dir);
        else void newTerminal();
        break;
      case "close-pane":
        if (focus) actions.onClose(focus);
        break;
      case "close-tab":
        if (sp && t) closeTabNow(sp.id, t.id);
        break;
      case "zoom":
        /* In focus mode ⇧⌘↩ is the unexpand: every pane shows again. */
        if (focusOnlyRef.current) git.setFocusMode(false);
        else if (focus) actions.onZoom(focus);
        break;
      case "focus": {
        /* In focus mode only one pane is on screen: step through the tab. */
        const only = focusOnlyRef.current;
        if (only && t) {
          const ids = paneSessions(t.root);
          const d = sc.dir === "left" || sc.dir === "up" ? -1 : 1;
          const n = ids.length;
          const next = ids[(ids.indexOf(only) + d + n) % n];
          if (next) withViewTransition(() => flushSync(() => actions.onFocus(next)));
          break;
        }
        const next = focus ? paneInDirection(paneRects(), focus, sc.dir) : null;
        if (next) actions.onFocus(next);
        break;
      }
      case "tab": {
        const i = sp ? tabAtShortcut(sp.tabs.length, sc.index) : -1;
        const target = sp && i >= 0 ? sp.tabs[i] : undefined;
        if (sp && target) update((l) => selectTab(l, sp.id, target.id));
        break;
      }
      case "tab-step": {
        if (!sp || !t || sp.tabs.length < 2) break;
        const i = sp.tabs.findIndex((x) => x.id === t.id);
        const target = sp.tabs[(i + sc.step + sp.tabs.length) % sp.tabs.length];
        if (target) update((l) => selectTab(l, sp.id, target.id));
        break;
      }
      case "rename-tab":
        if (sp && t) openRenameTab(sp.id, t.id);
        break;
      case "chat-view":
        /* Spec 71 REQ-WC-050: ⇧⌘J switches a Claude pane between views. */
        if (focus) {
          const s = store.state.sessions[focus];
          const agent = s?.agent || startingAgent(s, wbKey(focus, device))?.agent;
          if (chatSupport(agent) === "yes") togglePaneView(focus, readPhone());
        }
        break;
      case "clear":
        if (focus) window.dispatchEvent(new CustomEvent("lana:wb-clear", { detail: focus }));
        break;
      case "font":
        setDeskFont((n) => {
          const next = sc.step === 0 ? DESK_FONT : Math.min(DESK_FONT_MAX, Math.max(DESK_FONT_MIN, n + sc.step));
          saveDeskFont(next);
          return next;
        });
        break;
    }
  };
  const shortcutRef = useRef(runShortcut);
  const modalRef = useRef(false);
  useEffect(() => {
    shortcutRef.current = runShortcut;
    modalRef.current = menu !== null || dialog !== null || accountsAnchor !== null || accountsSheet || usageSheet || launcherOpen;
  });
  useEffect(() => {
    if (phone) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || modalRef.current) return;
      const target = e.target instanceof HTMLElement ? e.target : null;
      if (
        target &&
        !target.classList.contains("xterm-helper-textarea") &&
        target.closest("input, textarea, select, [contenteditable='true'], [role='dialog']")
      ) {
        return;
      }
      const sc = workbenchShortcut(e);
      if (!sc) return;
      /* Before xterm.js and before the app menu (⌘W would close the window). */
      e.preventDefault();
      e.stopPropagation();
      if (e.repeat && sc.kind !== "focus" && sc.kind !== "tab-step" && sc.kind !== "font") return;
      shortcutRef.current(sc);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [phone]);

  /* Workbench UX r2: shell, claude or agy from the launcher, in its folder,
     as a new tab or a split of the focused pane. An account launch types the
     account's line into a shell, like the Accounts popup's New tab. */
  /* Starts what the launcher chose, in its folder, on its account. An
     account launch types the account's line into a shell, like the Accounts
     popup's New tab. */
  const startProgram = async (req: LaunchRequest, on: WorkbenchStore): Promise<WorkbenchSession> => {
    if (req.program === "shell") return create(req.dir, undefined, undefined, on);
    let line = "";
    let claudeAccount: string | undefined;
    let agyAccount: string | undefined;
    if (req.account) {
      const acc = (on === store ? routerAccounts : null) ?? (await readRouterAccounts(on.device));
      if (req.program === "claude") {
        const a = findAccount(acc.claude, req.account);
        if (a) {
          line = accountLine(a);
          claudeAccount = a.name;
        }
      } else if (req.program === "agy") {
        const a = findAccount(acc.agy, req.account);
        line = a ? agyLine(a, acc.agyBinary) : "";
        if (line && a) agyAccount = a.name;
      } else {
        const a = findAccount(acc.codex, req.account);
        line = a ? codexLine(a) : "";
      }
    }
    const programTitle = req.program === "claude" ? "Claude Code" : req.program === "agy" ? "Antigravity" : "Codex";
    return line ? createAccount(req.dir, line, undefined, claudeAccount, agyAccount, on) : create(req.dir, [req.program], programTitle, on);
  };

  /* Spec 91 REQ-WNS-003: a new space named after its folder, the chosen
     program as its first tab and, with shellBeside, a shell split right of
     it (the agent keeps the focus). */
  const launchSpace = async (req: LaunchRequest, on: WorkbenchStore) => {
    const s = await startProgram(req, on);
    markEntering(s.id);
    let spaceId = "";
    on.update((l) => {
      const next = addSpace(l, folderName(req.dir) || "~", req.dir);
      spaceId = next.activeSpace || "";
      return addTab(next, spaceId, s.id);
    });
    setPhoneView("space");
    if (!req.shellBeside) return;
    const sh = await create(req.dir, undefined, undefined, on);
    markEntering(sh.id);
    on.update((l) => {
      const sp = l.spaces.find((x) => x.id === spaceId);
      const t = sp?.tabs.find((x) => tabSessions(x).includes(s.id));
      if (!sp || !t) return addTab(l, spaceId, sh.id);
      return focusPane(splitPane(l, sp.id, t.id, s.id, sh.id, "row"), sp.id, t.id, s.id);
    });
  };

  /* Workbench UX r2: shell, claude, agy or codex from the launcher, in its
     folder, as a new tab or a split of the focused pane; spec 91: or as a
     new space. Either way the folder becomes a recent one (REQ-WNS-020).
     It runs on the laptop the launcher names, or not at all. */
  const launch = (req: LaunchRequest) => {
    setLauncherOpen(false);
    const on = hub.store(req.device);
    if (!on.writable) {
      setError((onlineWbDevices.find((d) => d.id === req.device)?.name || deviceName || "That laptop") + " is offline. Nothing was started.");
      return;
    }
    show(on.device);
    const fail = (err: unknown) => setError(errorMessage(err), on);
    addRecentFolder(req.dir || "~", on.device).catch(() => {});
    const sp = pickSpace(on.state.layout);
    if (launcherMode === "space" || (on.device && !sp)) {
      launchSpace(req, on).catch(fail);
      return;
    }
    if (!sp) return;
    startProgram(req, on)
      .then((s) => placeNew(sp.id, s.id, req.split, undefined, on))
      .catch(fail);
  };

  /* REQ-PJ-037: #/workbench?dir=<abs> opens the space whose folder it is, or
     makes an empty one, then drops the query from the hash. A space without
     terminals asks which agent to start (owner, 2026-12-26). Runs once per folder after the layout loads. */
  const deepLinkDone = useRef<string | null>(null);
  useEffect(() => {
    if (!snap.local.loaded || !requestedDir || deepLinkDone.current === requestedDir) return;
    deepLinkDone.current = requestedDir;
    const clean = requestedDir.replace(/\/+$/, "") || "/";
    const clearQuery = () => {
      if ((window.location.hash || "").indexOf("?") < 0) return;
      window.history.replaceState(null, "", window.location.pathname + window.location.search + "#/workbench");
    };
    const match = hub.local.state.layout.spaces.find((sp) => {
      const spDir = (sp.dir || "").replace(/\/+$/, "");
      if (spDir && (spDir || "/") === clean) return true;
      return sp.tabs.some((t) =>
        tabSessions(t).some((id) => {
          const s = hub.local.state.sessions[id];
          const d = (s?.work_dir || s?.cwd || s?.dir || "").replace(/\/+$/, "");
          return Boolean(d) && (d || "/") === clean;
        })
      );
    });
    if (match) {
      setTarget(null);
      hub.local.update((l) => selectSpace(l, match.id));
      // eslint-disable-next-line react-hooks/set-state-in-effect -- once per deep link: shows the space it names
      setPhoneView("space");
      if (!match.tabs.length) openTerminalLauncher(hub.local, true);
      clearQuery();
      return;
    }
    setTarget(null);
    hub.local.update((l) => addSpace(l, folderName(requestedDir) || "~", requestedDir));
    setPhoneView("space");
    openTerminalLauncher(hub.local, true);
    clearQuery();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once per deep-link folder after the layout loads.
  }, [snap.local.loaded, requestedDir]);

  /* Spec 100: #/workbench?space=<id> opens one space, from the sidebar pins. */
  const requestedSpace = deepLinkQuery("space");
  useEffect(() => {
    if (!snap.local.loaded || !requestedSpace) return;
    window.history.replaceState(null, "", window.location.pathname + window.location.search + "#/workbench");
    if (!hub.local.state.layout.spaces.some((sp) => sp.id === requestedSpace)) return;
    setTarget(null);
    hub.local.update((l) => selectSpace(l, requestedSpace));
    // eslint-disable-next-line react-hooks/set-state-in-effect -- once per link: shows the space it names
    setPhoneView("space");
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once per link after the layout loads.
  }, [snap.local.loaded, requestedSpace]);

  /* Spec 101: #/workbench?session=<id> opens a coding agent's Workbench
     session, from Open in Workbench in the chat panel. */
  const requestedSession = deepLinkQuery("session");
  useEffect(() => {
    if (!snap.local.loaded || !requestedSession) return;
    window.history.replaceState(null, "", window.location.pathname + window.location.search + "#/workbench");
    if (!hub.local.state.sessions[requestedSession]) return;
    setTarget(null);
    // eslint-disable-next-line react-hooks/set-state-in-effect -- once per link: opens the session it names
    openSession(requestedSession, hub.local);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per link: opens the session it names.
  }, [snap.local.loaded, requestedSession]);

  /* Sessions in no space. Workbench UX r2 replaces the "N unplaced terminals
     · open here" link with adopting them.

     The rule (no session the owner closed on purpose may come back):
     - Closing a pane or a tab kills its session and drops it from the
       layout; it stays in the session list until the core reports it gone.
       Every session this page has ever seen in the layout (any client's) is
       remembered in the store's `everPlaced` and never adopted, so a closed one is never
       resurrected, even while its kill is in flight or failed.
     - A candidate is a live (not exited) session that this page never saw
       placed and the owner did not Undo (UNDONE_KEY, this browser session):
       one started from the CLI or by Lana, before or after the page loaded.
     - It must stay unplaced for ADOPT_SETTLE_MS first: another client's new
       terminal is in no space until that client saves its layout (debounced)
       and the layout event arrives.
     - Only a visible desktop page adopts, and only into the active space,
       without switching away from the tab in view. Each id is checked
       against the latest layout before its tab is added (addTab itself
       would add a second tab for a placed id). The layout is one document
       saved whole, so two visible clients adopting at once end with the
       last save's tabs, never a duplicate. */
  const unplacedSince = useRef<Map<string, number>>(new Map());
  const adoptTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (adoptTimer.current) clearTimeout(adoptTimer.current);
    },
    []
  );
  const [adoptToast, setAdoptToast] = useState<{ ids: string[]; label: string } | null>(null);
  useEffect(() => {
    if (!adoptToast) return;
    const timer = window.setTimeout(() => setAdoptToast(null), ADOPT_TOAST_MS);
    return () => window.clearTimeout(timer);
  }, [adoptToast]);
  const adoptCandidates = (): string[] => {
    const undone = readUndone();
    const placed = new Set(hub.local.state.layout.spaces.flatMap((sp) => sp.tabs.flatMap(tabSessions)));
    return Object.values(hub.local.state.sessions)
      .filter((s) => s.state !== "exited" && !placed.has(s.id) && !hub.local.everPlaced.has(s.id) && !undone.has(s.id))
      .map((s) => s.id);
  };
  const adoptRef = useRef<() => void>(() => {});
  useEffect(() => {
    adoptRef.current = () => {
      adoptTimer.current = null;
      const now = Date.now();
      const ready: string[] = [];
      let wait = Infinity;
      for (const id of adoptCandidates()) {
        const since = unplacedSince.current.get(id) ?? now;
        if (now - since >= ADOPT_SETTLE_MS) ready.push(id);
        else wait = Math.min(wait, since + ADOPT_SETTLE_MS - now);
      }
      const sp = pickSpace(hub.local.state.layout);
      if (ready.length && sp && !phone && !deviceRef.current && document.visibilityState !== "hidden") {
        const added: string[] = [];
        hub.local.update((l) => {
          const keep = l.spaces.find((x) => x.id === sp.id)?.activeTab;
          let next = l;
          for (const id of ready) {
            if (locate(next, id)) continue;
            next = addTab(next, sp.id, id);
            added.push(id);
          }
          return keep ? selectTab(next, sp.id, keep) : next;
        });
        if (added.length) setAdoptToast({ ids: added, label: spaceLabel(sp, hub.local.state.sessions) });
      }
      if (wait !== Infinity) adoptTimer.current = setTimeout(() => adoptRef.current(), wait);
    };
  });
  useEffect(() => {
    if (!snap.local.loaded || phone) return;
    const now = Date.now();
    const ids = adoptCandidates();
    for (const id of [...unplacedSince.current.keys()]) if (!ids.includes(id)) unplacedSince.current.delete(id);
    for (const id of ids) if (!unplacedSince.current.has(id)) unplacedSince.current.set(id, now);
    if (!ids.length || adoptTimer.current) return;
    const due = Math.min(...ids.map((id) => (unplacedSince.current.get(id) ?? now) + ADOPT_SETTLE_MS));
    adoptTimer.current = setTimeout(() => adoptRef.current(), Math.max(0, due - now));
    /* adoptCandidates reads the refs these follow; windowActive re-checks
       once a hidden page is shown again. */
    // eslint-disable-next-line react-hooks/exhaustive-deps -- adoptCandidates only reads the store
  }, [phone, snap.local, windowActive]);
  const undoAdopt = () => {
    const toast = adoptToast;
    if (!toast) return;
    setAdoptToast(null);
    saveUndone(toast.ids);
    hub.local.update((l) => toast.ids.reduce((acc, id) => removeSession(acc, id), l));
  };

  /* Needs you, in every space: the amber chip beside the space chip. Placed
     sessions in layout order first, then unplaced ones. */
  const placedIds = new Set(layout.spaces.flatMap((s) => s.tabs.flatMap(tabSessions)));
  const blockedIds = [
    ...layout.spaces.flatMap((sp) => sp.tabs.flatMap(tabSessions)).filter((id) => statusOf(sessions[id]) === "blocked"),
    ...Object.values(sessions)
      .filter((s) => !placedIds.has(s.id) && statusOf(s) === "blocked")
      .map((s) => s.id),
  ];

  const attached = tab ? tabSessions(tab).reduce((n, id) => Math.max(n, sessions[id]?.attached || 0), 0) : 0;

  const panel = (
    <WorkbenchPanel
      layout={localLayout}
      sessions={localSessions}
      focusSession={pickTab(pickSpace(localLayout))?.focus}
      attached={attached}
      remoteDevices={remoteWbDevices}
      activeRemote={device && !offline ? { deviceId: device, spaceId: space?.id, sessionId: tab?.focus } : null}
      offlineRemote={offline ? { deviceName, space, sessions } : null}
      onSelectSpace={(id) => openSpace(id, hub.local)}
      onSelectRemoteSpace={(devId, id) => openSpace(id, hub.store(devId))}
      onOpenRemoteSession={(devId, id) => openSession(id, hub.store(devId))}
      onCloseRemoteSession={(devId, id) => closePane(id, hub.store(devId))}
      onNewRemoteTerminal={(devId) => openTerminalLauncher(hub.store(devId))}
      onNewSpace={(devId) => newSpace(hub.store(devId))}
      onMenu={setMenu}
      onManageSpaces={() => setManageSpaces(true)}
      onRenameSpace={(id, devId) => openRenameSpace(id, hub.store(devId))}
      soundOn={soundOn}
      onToggleSound={() => {
        const next = !soundOn;
        setSoundOn(next);
        setSoundEnabled(next);
        unlockAudio();
        if (next) setTimeout(() => chime("done"), 30);
      }}
      onOpenSession={(id) => openSession(id, hub.local)}
      onCloseSession={(id) => closePane(id, hub.local)}
      {...(phone
        ? {}
        : {
            onCollapse: togglePanel,
            width: panelWidth,
            motion: panelMotion,
            onResizeStart: startResize,
            onResizeReset: () => {
              setPanelWidth(PANEL_WIDTH);
              savePanelWidth(PANEL_WIDTH);
            },
          })}
    />
  );

  /* The launcher's folders: the new tab folder first, then the space's
     worktrees. */
  const launcherDir = newDirOf(store);
  const launcherFolders: LauncherFolder[] = (() => {
    const trees: LauncherFolder[] = git.inSpace.map((w) => ({
      path: w.info.worktree,
      label: folderName(w.info.worktree) || w.info.branch,
      detail: w.info.branch,
      color: w.info.color,
    }));
    if (!launcherDir) return trees;
    const home = trees.find((f) => f.path === launcherDir);
    if (home) return [home, ...trees.filter((f) => f !== home)];
    const owner = trees.find((f) => isUnder(launcherDir, f.path));
    return [{ path: launcherDir, label: folderName(launcherDir), detail: owner?.detail, color: owner?.color }, ...trees];
  })();

  /* Spec 91 REQ-WNS-004: the folders of the open terminals in every space,
     for New space mode. */
  const spaceFolders = openFolders(layout, sessions);

  const banner = error ? (
    <div className="wb-error" role="alert">
      {error}
      <button type="button" className="btn btn-ghost btn-sm" onClick={() => void store.load()}>
        Retry
      </button>
    </div>
  ) : previewNotice ? (
    <div className="wb-error" role="alert">
      {previewNotice}
      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setPreviewNotice("")}>
        Close
      </button>
    </div>
  ) : null;

  /* Workbench UX r2: one New terminal launcher for the desktop and the phone
     (a bottom sheet there, without split launches). */
  const launcher = (
    <NewTerminalLauncher
      open={launcherOpen}
      onClose={() => setLauncherOpen(false)}
      defaultDir={launcherDir}
      folders={launcherFolders}
      sessions={localSessions}
      layout={localLayout}
      foldersDevice={device}
      phone={phone}
      mode={launcherMode}
      fixedFolder={launcherFixed || taskWorktree(launcherDir) !== ""}
      spaceFolders={spaceFolders}
      defaultDevice={launcherDevice}
      defaultDeviceName={deviceName}
      remoteDevices={remoteWbDevices}
      onLaunch={launch}
      onJump={(id) => {
        setLauncherOpen(false);
        openSession(id, hub.local);
      }}
      onJumpRemote={(devId, sid) => {
        setLauncherOpen(false);
        openSession(sid, hub.store(devId));
      }}
      onNewWorktree={() => {
        setLauncherOpen(false);
        git.openNewWorktree();
      }}
      onAllWorktrees={() => {
        setLauncherOpen(false);
        git.openWorktrees();
      }}
    />
  );

  const offlinePane = offline ? (
    <div className="mdv-offline-state" style={{ flex: 1 }}>
      <strong>{deviceName} went offline</strong>
      <span>The terminals keep running there. They show again when the laptop is back online.</span>
      <button type="button" className="btn" onClick={() => show(undefined)}>
        Go to this laptop
      </button>
    </div>
  ) : null;

  if (phone) {
    return (
      <PaneAccessContext.Provider value={paneAccess}>
      <WbGitContext.Provider value={git.context}>
      <WbTasksContext.Provider value={tasks.context}>
        {banner}
        {coreRestart.notice}
        {device ? null : <AgentHookNotice />}
        {overlays}
        {accountsOverlay}
        {coreRestart.dialog}
        {launcher}
        {offlinePane ?? (
        <PhoneWorkbench
          layout={layout}
          sessions={sessions}
          panel={panel}
          view={phoneView}
          setView={setPhoneView}
          onNewTerminal={() => openTerminalLauncher()}
          onMenu={(t) => setMenu({ ...t, device })}
          onCloseTab={closeTabNow}
          onAccounts={() => setAccountsSheet(true)}
          onSelectTab={(sid, tid) => update((l) => selectTab(l, sid, tid))}
          onFocus={(sid, tid, id) => update((l) => focusPane(l, sid, tid, id))}
          onRestart={actions.onRestart}
          onClose={actions.onClose}
          onOpenFile={openPreview}
          gitTab={git.open ? git.tab : null}
          onGitTab={(t) => git.toggle(t)}
          onTerminals={git.close}
          changeCount={git.changeCount}
          workingSince={actions.workingSince}
        />
        )}
        <RemoteControlBar control={remoteControl} />
        {git.panel}
        {tasksShown ? tasks.panel : null}
        {tasks.dialog}
      </WbTasksContext.Provider>
      </WbGitContext.Provider>
      </PaneAccessContext.Provider>
    );
  }

  const zoomed = tab?.zoom && tab && paneSessions(tab.root).includes(tab.zoom) ? tab.zoom : undefined;
  /* Spec 66 (owner, 2026-11-21): with the git panel open, focus mode shows
     only the focused pane next to it. A local view: the shared layout and
     other clients are untouched. */
  const tabPanes = tab ? paneSessions(tab.root) : [];
  const focusOnly = !zoomed && git.open && git.focusMode && tabPanes.length > 1 ? (tab?.focus && tabPanes.includes(tab.focus) ? tab.focus : tabPanes[0]) : undefined;
  const shownAlone = zoomed ?? focusOnly;

  return (
    <PaneAccessContext.Provider value={paneAccess}>
    <WbGitContext.Provider value={git.context}>
    <WbTasksContext.Provider value={tasks.context}>
    <main
      id="main"
      className={"wb-page" + (git.open || tasksShown ? " wbg-open" : "") + (git.maximized || (tasksShown && tasks.maximized) ? " wbg-maxed" : "")}
    >
      {overlays}
      {accountsOverlay}
      {coreRestart.dialog}
      {launcher}
      {panelOpen ? panel : null}
      <section className="wb-main">
        {banner}
        {coreRestart.notice}
        {device ? null : <AgentHookNotice />}
        <div className="wb-tabs" role="tablist">
          {!panelOpen ? (
            <button
              type="button"
              className="wb-tab-new wb-panel-toggle"
              aria-label="Show spaces and agents"
              data-tip="Show panel"
              onClick={togglePanel}
            >
              <Ic name="panel-left" size={16} />
            </button>
          ) : null}
          {/* With the panel hidden, the space name picks the space
              (owner, 2026-11-23). */}
          {!panelOpen && space ? (
            <span className="wb-tabs-space-wrap" ref={spaceRef}>
              <button
                type="button"
                className={"wb-tabs-space" + (spaceMenu ? " is-open" : "")}
                aria-haspopup="menu"
                aria-expanded={spaceMenu}
                title={spaceCwd(space, sessions) || undefined}
                onClick={() => setSpaceMenu((m) => !m)}
              >
                <SpaceTile space={space} label={spaceLabel(space, sessions)} size={18} />
                <span className="wb-tabs-space-name">{spaceLabel(space, sessions)}</span>
                {device ? <LaptopChip name={deviceName} /> : null}
                <Ic name="chevron-down" size={13} className="wb-tabs-space-chev" />
              </button>
            </span>
          ) : null}
          {!panelOpen && blockedIds.length ? (
            <button
              type="button"
              className="wb-needs-chip"
              title={blockedIds.map((id) => programName(sessions[id]) + " · " + sessionTitle(sessions[id])).join("\n")}
              onClick={() => {
                const first = blockedIds[0];
                if (first) openSession(first);
              }}
            >
              <span className="wb-needs-dot" aria-hidden="true" />
              {blockedIds.length} needs you
            </button>
          ) : null}
          {spaceMenu && !panelOpen ? (
            <Menu anchorRef={spaceRef} open onClose={() => setSpaceMenu(false)} className="wb-space-menu" width={260}>
              {localLayout.spaces.map((sp) => {
                const label = spaceLabel(sp, localSessions);
                const n = sp.tabs.length;
                const on = !device && sp.id === space?.id;
                return (
                  <MenuItem
                    key={sp.id}
                    className="wb-space-mi"
                    aria-current={on ? "true" : undefined}
                    right={
                      <span className="wb-space-mi-r">
                        <span className="wb-space-mi-n">{n + (n === 1 ? " tab" : " tabs")}</span>
                        <span className="wb-space-mi-ck">{on ? <Ic name="check" size={14} /> : null}</span>
                      </span>
                    }
                    title={spaceCwd(sp, localSessions) || undefined}
                    onClick={() => {
                      setSpaceMenu(false);
                      openSpace(sp.id, hub.local);
                    }}
                  >
                    <SpaceTile space={sp} label={label} size={16} />
                    {label}
                  </MenuItem>
                );
              })}
              {remoteWbDevices.map((dev) => (
                <div key={dev.deviceId}>
                  <MenuSeparator />
                  <div className="wbp-menu-label wbp-remote-menu-head">
                    <Ic name="laptop" size={12} />
                    <span className="wbp-trunc">{dev.deviceName}</span>
                  </div>
                  {dev.layout.spaces.map((sp) => {
                    const label = spaceLabel(sp, dev.sessions);
                    const n = sp.tabs.length;
                    const on = device === dev.deviceId && sp.id === space?.id;
                    return (
                      <MenuItem
                        key={`${dev.deviceId}:${sp.id}`}
                        className="wb-space-mi"
                        aria-current={on ? "true" : undefined}
                        right={
                          <span className="wb-space-mi-r">
                            <span className="wb-space-mi-n">{n + (n === 1 ? " tab" : " tabs")}</span>
                            <span className="wb-space-mi-ck">{on ? <Ic name="check" size={14} /> : null}</span>
                          </span>
                        }
                        title={spaceCwd(sp, dev.sessions) || undefined}
                        onClick={() => {
                          setSpaceMenu(false);
                          openSpace(sp.id, hub.store(dev.deviceId));
                        }}
                      >
                        <SpaceTile space={sp} label={label} size={16} />
                        {label}
                      </MenuItem>
                    );
                  })}
                </div>
              ))}
              <MenuSeparator />
              <MenuItem
                icon="plus"
                onClick={() => {
                  setSpaceMenu(false);
                  newSpace();
                }}
              >
                New space
              </MenuItem>
            </Menu>
          ) : null}
          {offline ? null : space?.tabs.map((t) => {
            const s = tabStatus(t, sessions);
            return (
              <div
                key={t.id}
                className={"wb-tab" + (t.id === tab?.id ? " is-on" : "")}
                role="tab"
                aria-selected={t.id === tab?.id}
                onMouseEnter={(e) => {
                  const rect = e.currentTarget.getBoundingClientRect();
                  clearTimeout(hoverTimer.current);
                  hoverTimer.current = setTimeout(() => setTabHover({ id: t.id, rect }), 350);
                }}
                onMouseLeave={() => {
                  clearTimeout(hoverTimer.current);
                  setTabHover(null);
                }}
                onContextMenu={(e) => {
                  e.preventDefault();
                  if (space) setMenu({ kind: "tab", spaceId: space.id, tabId: t.id, anchor: e.currentTarget, device });
                }}
              >
                <button
                  type="button"
                  className="wb-tab-btn"
                  onClick={() => space && update((l) => selectTab(l, space.id, t.id))}
                  onDoubleClick={() => space && openRenameTab(space.id, t.id)}
                  title={tabTip(t, sessions)}
                >
                  <TabTiles ids={tabSessions(t)} focus={t.focus} sessions={sessions} />
                  <span className="wb-tab-label">{tabLabel(t, sessions)}</span>
                  {s === "working" || s === "blocked" || s === "done" ? <StatusDot status={s} /> : null}
                </button>
                <button
                  type="button"
                  className="wb-tab-x"
                  aria-label="Close tab"
                  onClick={() => space && closeTabNow(space.id, t.id)}
                >
                  <Ic name="x" size={12} />
                </button>
              </div>
            );
          })}
          {/* Workbench UX r2: "+" opens the New terminal launcher; ⇧-click
              still opens a shell at once. */}
          <button
            type="button"
            className="wb-tab-new"
            aria-label="New terminal"
            data-tip="New terminal ⌘T · ⇧-click for a shell"
            aria-haspopup="dialog"
            onClick={(e) => (e.shiftKey ? void newTerminal() : openTerminalLauncher())}
          >
            <Ic name="plus" size={15} />
          </button>
          {tabHover ? <TabWorktreeCard tabId={tabHover.id} rect={tabHover.rect} tab={space?.tabs.find((x) => x.id === tabHover.id)} sessions={sessions} /> : null}
          <span className="wb-spacer" />
          {/* The Changes button hides while the panel is open; the panel has
              its own close (owner, 2026-11-22). */}
          {git.open ? null : (
            <>
              <span className="wbg-toggle-sep" />
              {git.toggleButton}
            </>
          )}
          {tasks.toggleButton}
          <WorkbenchUsageButton />
        </div>
        <div className="wb-workspace">
          {offlinePane ? (
            offlinePane
          ) : !loaded ? (
            <p className="wb-empty-note">Opening Workbench…</p>
          ) : tab ? (
            shownAlone ? (
              <PaneView
                id={shownAlone}
                session={sessions[shownAlone]}
                focused
                zoomed={shownAlone === zoomed}
                closing={closing.has(shownAlone)}
                entering={entering.has(shownAlone)}
                actions={actions}
                fontSize={deskFont}
                cycle={
                  focusOnly
                    ? {
                        index: tabPanes.indexOf(focusOnly),
                        total: tabPanes.length,
                        go: (d: number) => {
                          const n = tabPanes.length;
                          const next = tabPanes[(tabPanes.indexOf(focusOnly) + d + n) % n];
                          if (next) withViewTransition(() => flushSync(() => actions.onFocus(next)));
                        },
                        exit: () => git.setFocusMode(false),
                      }
                    : undefined
                }
              />
            ) : (
              <PaneTree
                node={tab.root}
                tab={tab}
                sessions={sessions}
                actions={actions}
                closing={closing}
                entering={entering}
                fontSize={deskFont}
              />
            )
          ) : (
            <div className="wb-empty">
              <Ic name="terminal" size={28} />
              <p>{space ? "No terminals in " + spaceLabel(space, sessions) + " yet." : "No space yet."}</p>
              <button type="button" className="btn btn-primary" onClick={() => openTerminalLauncher()}>
                New terminal
              </button>
            </div>
          )}
          {adoptToast ? (
            <div className="wb-adopt-toast" role="status">
              <Ic name="terminal" size={15} />
              <span>
                {adoptToast.ids.length === 1
                  ? "1 terminal from the CLI was added to " + adoptToast.label
                  : adoptToast.ids.length + " terminals from the CLI were added to " + adoptToast.label}
              </span>
              <button type="button" className="wb-adopt-undo" onClick={undoAdopt}>
                Undo
              </button>
              <button type="button" className="wb-adopt-x" aria-label="Dismiss" onClick={() => setAdoptToast(null)}>
                <Ic name="x" size={13} />
              </button>
            </div>
          ) : null}
        </div>
        <RemoteControlBar control={remoteControl} />
      </section>
      {git.panel}
      {tasksShown ? tasks.panel : null}
      {tasks.dialog}
    </main>
    </WbTasksContext.Provider>
    </WbGitContext.Provider>
    </PaneAccessContext.Provider>
  );
}
