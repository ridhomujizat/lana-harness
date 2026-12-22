import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type JSX, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";

import type { WorkbenchSession } from "../api/workbench";
import { getChat, subscribeChat, type ChatDialog } from "../api/workbench-chat";
import { Ic } from "../ui/icons";
import { Menu, MenuItem, MenuSeparator } from "../ui/gr8r";
import { LaptopChip } from "../components/laptop-chip";
import {
  STATUS_LABEL,
  activeSpace as pickSpace,
  folderName,
  isAgent,
  programName,
  sessionTitle,
  shownAgent,
  taskTitle,
  spaceCwd,
  spaceLabel,
  spaceSessions,
  statusOf,
  type Status,
  type WbLayout,
  type WbSpace,
} from "./workbench-model";
import { longPress, type MenuTarget } from "./workbench-actions";
import { ProgramTile } from "./workbench-tile";
import { isMacPlatform } from "./workbench-links";
import { useWbDevice } from "./workbench-device";

/* Workbench UX r2: the panel on the left of the Workbench page. One space
   switcher (a space, or every space), a find field, and the terminals
   grouped by what they need: Needs you (cards that answer the agent), Running,
   Done · idle. Other spaces and the core's state sit below. */

export interface RemoteWorkbenchDevice {
  deviceId: string;
  deviceName: string;
  layout: WbLayout;
  sessions: Record<string, WorkbenchSession>;
}

export interface ActiveRemoteTarget {
  deviceId: string;
  spaceId?: string;
  sessionId?: string;
}

export interface WorkbenchPanelProps {
  layout: WbLayout;
  sessions: Record<string, WorkbenchSession>;
  focusSession?: string;
  attached: number;
  onSelectSpace: (id: string) => void;
  /* deviceId: the linked laptop to make it on; undefined for this one. */
  onNewSpace: (deviceId?: string) => void;
  onMenu: (target: MenuTarget) => void;
  onRenameSpace: (spaceId: string, deviceId?: string) => void;
  onOpenSession: (id: string) => void;
  /* Closes a session from its row: a close button shows on hover (owner,
     2026-12-15). */
  onCloseSession?: (id: string) => void;
  soundOn: boolean;
  onToggleSound: () => void;
  /* Opens the Manage spaces dialog (rename, colour, close several). */
  onManageSpaces?: () => void;
  /* Multi-device: online remote devices' spaces and sessions. Omitted or empty
     renders the exact single-device Workbench panel. */
  remoteDevices?: RemoteWorkbenchDevice[];
  activeRemote?: ActiveRemoteTarget | null;
  /* The laptop on screen went offline: the panel names it and its space, and
     lists none of its agents. */
  offlineRemote?: { deviceName: string; space?: WbSpace; sessions: Record<string, WorkbenchSession> } | null;
  onSelectRemoteSpace?: (deviceId: string, spaceId: string) => void;
  onOpenRemoteSession?: (deviceId: string, sessionId: string) => void;
  onCloseRemoteSession?: (deviceId: string, sessionId: string) => void;
  onNewRemoteTerminal?: (deviceId: string) => void;
  /* Desktop only (the phone renders the panel as a page and omits these): */
  onCollapse?: () => void;
  width?: number;
  motion?: "in" | "out" | null;
  onResizeStart?: (event: ReactPointerEvent<HTMLDivElement>) => void;
  onResizeReset?: () => void;
}

/* All spaces can group by status (default) or by space (owner,
   2026-12-10). The space scope always groups by status. */
export type PanelGrouping = "status" | "space";
const GROUPING_KEY = "lana.workbench.panelGrouping";

export function readPanelGrouping(): PanelGrouping {
  try {
    return window.localStorage.getItem(GROUPING_KEY) === "space" ? "space" : "status";
  } catch {
    return "status";
  }
}

export function savePanelGrouping(g: PanelGrouping): void {
  try {
    window.localStorage.setItem(GROUPING_KEY, g);
  } catch {
    /* Private mode: the choice lasts for this page only. */
  }
}

/* ------------------------------------------------------------------ */
/* Scope: this space, or every space                                   */
/* ------------------------------------------------------------------ */

export type PanelScope = "space" | "all";

const SCOPE_KEY = "lana.workbench.panelScope";

export function readPanelScope(): PanelScope {
  try {
    return window.localStorage.getItem(SCOPE_KEY) === "all" ? "all" : "space";
  } catch {
    return "space";
  }
}

export function savePanelScope(s: PanelScope): void {
  try {
    window.localStorage.setItem(SCOPE_KEY, s);
  } catch {
    /* Private mode: the scope lasts for this page only. */
  }
}

/* ------------------------------------------------------------------ */
/* Spaces per laptop                                                   */
/* ------------------------------------------------------------------ */

/* Which laptops' space lists the owner opened or folded, by device id ("" is
   this laptop). */
const FOLD_KEY = "lana.workbench.panelFolds";

function readFolds(): Record<string, boolean> {
  try {
    const v: unknown = JSON.parse(window.localStorage.getItem(FOLD_KEY) || "{}");
    return v && typeof v === "object" ? (v as Record<string, boolean>) : {};
  } catch {
    return {};
  }
}

function saveFold(id: string, open: boolean): void {
  try {
    window.localStorage.setItem(FOLD_KEY, JSON.stringify({ ...readFolds(), [id]: open }));
  } catch {
    /* Private mode: the choice lasts for this page only. */
  }
}

/* What tells two spaces of the same name apart: the newest terminal's name. */
function spaceHint(sp: WbSpace, sessions: Record<string, WorkbenchSession>): string {
  const newest = spaceSessions(sp)
    .flatMap((id) => sessions[id] ?? [])
    .sort((a, b) => (a.created < b.created ? 1 : -1))[0];
  return newest ? sessionTitle(newest) : "";
}

/* A laptop's spaces under a heading. With several laptops each one folds to a
   single line, so the panel stays short; a folded laptop still shows how many
   spaces it has and that one needs the owner (owner, 2026-12-22). */
function SpaceSection(props: {
  id: string;
  name: string;
  laptop?: boolean;
  foldable: boolean;
  openByDefault: boolean;
  count: number;
  blocked: boolean;
  addLabel: string;
  onAdd?: () => void;
  children: ReactNode;
}) {
  const { id, name, foldable } = props;
  const [chosen, setChosen] = useState<boolean | undefined>(() => readFolds()[id]);
  const open = !foldable || (chosen ?? props.openByDefault);
  const heading = (
    <>
      {props.laptop ? <Ic name="laptop" size={13} className="wbp-remote-ic" /> : null}
      <span className="wbp-trunc">{name}</span>
    </>
  );
  return (
    <section className={"wbp-sec wbp-others" + (foldable ? " is-foldable" : "")} aria-label={name}>
      <div className="wbp-sec-head">
        {foldable ? (
          <button
            type="button"
            className="wbp-fold"
            aria-expanded={open}
            onClick={() => {
              setChosen(!open);
              saveFold(id, !open);
            }}
          >
            {heading}
            <Ic name="chevron-down" size={13} className="wbp-fold-chev" />
            {open ? null : (
              <>
                {props.blocked ? <i className="wbp-dot" aria-label="Needs you" /> : null}
                <span className="wbp-sec-n" aria-label={props.count + (props.count === 1 ? " space" : " spaces")}>
                  {props.count}
                </span>
              </>
            )}
          </button>
        ) : (
          heading
        )}
        {props.onAdd ? (
          <button type="button" className="wbp-sec-add" aria-label={props.addLabel} data-tip={props.addLabel} onClick={props.onAdd}>
            <Ic name="plus" size={14} />
          </button>
        ) : null}
      </div>
      {open ? <div className="wbp-others-list">{props.children}</div> : null}
    </section>
  );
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

function outputTime(s: WorkbenchSession): number {
  const t = Date.parse(s.last_output || s.created || "");
  return Number.isNaN(t) ? 0 : t;
}

/* Rows sort by the latest activity, newest first (owner, 2026-12-10). The
   activity is when a session last STARTED working or started waiting for an
   answer, not its last output: a shell's prompt redraws, an agent streams
   while it works, and a pane redraws when it is clicked, so raw output made
   rows jump around. A session seen for the first time starts at its last
   output, so the first order matches the old Agents list. */
export class ActivityClock {
  private seen = new Map<string, { t: number; active: boolean }>();

  time(s: WorkbenchSession, status: Status): number {
    const active = status === "working" || status === "blocked";
    const prev = this.seen.get(s.id);
    if (!prev) {
      const first = { t: outputTime(s), active };
      this.seen.set(s.id, first);
      return first.t;
    }
    if (active && !prev.active) prev.t = Math.max(prev.t, outputTime(s));
    prev.active = active;
    return prev.t;
  }
}

function folderOf(s: WorkbenchSession): string {
  return folderName(s.work_dir || s.cwd || s.dir || "");
}

function plural(n: number, one: string, many = one + "s"): string {
  return n + " " + (n === 1 ? one : many);
}

function SpaceTile({ space, label, size = 22 }: { space: WbSpace; label: string; size?: number }) {
  const letter = label === "~" ? "~" : label.replace(/^[^\p{L}\p{N}]+/u, "")[0]?.toUpperCase() || "?";
  return (
    <span className="wb-tile wbp-tile" style={{ background: space.color, width: size, height: size, fontSize: Math.round(size * 0.5) }}>
      {letter}
    </span>
  );
}

function Mosaic({ spaces, size = 22 }: { spaces: WbSpace[]; size?: number }) {
  const colors = spaces.slice(0, 4).map((s) => s.color);
  return (
    <span className="wbp-mosaic" style={{ width: size, height: size }} aria-hidden="true">
      {[0, 1, 2, 3].map((i) => (
        <i key={i} style={colors[i] ? { background: colors[i] } : undefined} />
      ))}
    </span>
  );
}

function StateGlyph({ status }: { status: Status }) {
  const label = status === "blocked" ? "Needs you" : STATUS_LABEL[status];
  let glyph: ReactNode;
  if (status === "working") glyph = <Ic name="loader-circle" size={15} className="wbp-spin" />;
  else if (status === "done") glyph = <Ic name="circle-check" size={15} />;
  else if (status === "exited") glyph = <Ic name="circle-x" size={15} />;
  else if (status === "blocked") glyph = <i className="wbp-dot" />;
  else glyph = <i className="wbp-ring" />;
  return (
    <span className={"wbp-glyph wbp-glyph-" + status} role="img" aria-label={label} title={label}>
      {glyph}
    </span>
  );
}

function LanaAvatar({ session }: { session: WorkbenchSession }) {
  const owner = session.labels?.["lana.agent"];
  if (!owner) return null;
  return (
    <span className="wb-lana-av wbp-lana-av" style={{ background: hashColor(owner) }} title={"Lana agent " + owner}>
      {owner[0]?.toUpperCase()}
    </span>
  );
}

interface SpaceTag {
  label: string;
  color: string;
}

/* ------------------------------------------------------------------ */
/* Needs you card                                                      */
/* ------------------------------------------------------------------ */

/* Agents whose screen dialogs the daemon mirrors as a chat. */
function hasChatDialog(s: WorkbenchSession): boolean {
  return s.agent === "claude" || s.agent === "agy" || s.agent === "codex";
}

/* Options that ask for typed text, which a card button cannot give. */
export const FREE_TEXT_OPTION = /^(type something|write-in|other\b|chat about this|tell (claude|antigravity|codex|it) what)/i;

/* Dialog text read from the screen can keep the box's left border ("│ ")
   or a quote bar; the card shows the words only. */
export function cleanDialogText(text: string): string {
  return text.replace(/^[\s│┃|▌▎>]+/, "").trim();
}

/* The dialog a blocked claude or agy session shows on its screen, as the
   daemon parsed it; fetched again each time the screen changes. Null while
   the session is not blocked, for other programs, or when nothing parsed. */
export function useLiveDialog(session: WorkbenchSession | undefined): ChatDialog | null {
  const device = useWbDevice();
  const [dialog, setDialog] = useState<ChatDialog | null>(null);
  const id = session?.id ?? "";
  const blocked = statusOf(session) === "blocked";
  const canChat = !!session && hasChatDialog(session);
  useEffect(() => {
    if (!id || !blocked || !canChat) return undefined;
    let live = true;
    getChat(id, undefined, device)
      .then((update) => {
        if (live && update?.live) setDialog(update.live.dialog ?? null);
      })
      .catch(() => {
        if (live) setDialog(null);
      });
    /* The daemon reads the pane's screen only while a chat stream is open,
       so the card keeps one open while the session waits for an answer. */
    const stop = subscribeChat(id, (update) => {
      if (live && update.live) setDialog(update.live.dialog ?? null);
    }, undefined, device);
    return () => {
      live = false;
      stop();
    };
  }, [id, session?.last_output, blocked, canChat, device]);
  return blocked && canChat ? dialog : null;
}

/* ------------------------------------------------------------------ */
/* The panel                                                           */
/* ------------------------------------------------------------------ */

function SessionRow({
  session,
  active,
  tag,
  remoteDeviceName,
  showStatus,
  onOpen,
  onClose,
}: {
  session: WorkbenchSession;
  active: boolean;
  tag?: SpaceTag;
  /* Shown only when mixed with local rows (e.g. All spaces grouped by status).
     Never shown for local rows or inside a remote group heading. */
  remoteDeviceName?: string;
  /* Only rows grouped by space say their status; under a status heading it
     would repeat the heading (owner, 2026-12-10). */
  showStatus?: boolean;
  onOpen: () => void;
  onClose?: () => void;
}) {
  const status = statusOf(session);
  /* Owner, 2026-12-10: one line, the logo and a name, like a plain list.
     The name is the task the agent set as its title; without one, the
     program ("Claude Code", "Antigravity", "zsh ~"). */
  const task = taskTitle(session);
  const folder = folderOf(session);
  const name = task || (shownAgent(session) ? programName(session) : programName(session) + " " + folder);
  const state = status === "blocked" ? "Needs you" : STATUS_LABEL[status];
  /* A working or waiting agent closes on a second click, so a stray click
     on the hover button never kills a running turn. */
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!armed) return;
    const timer = setTimeout(() => setArmed(false), 3000);
    return () => clearTimeout(timer);
  }, [armed]);
  const busy = status === "working" || status === "blocked";
  const close = () => {
    if (!onClose) return;
    if (busy && !armed) {
      setArmed(true);
      return;
    }
    setArmed(false);
    onClose();
  };
  const button = (
    <button
      type="button"
      className={"wbp-row" + (active ? " is-active" : "")}
      data-session={session.id}
      aria-current={active ? "true" : undefined}
      onClick={onOpen}
      title={[name, state, session.work_dir || session.cwd || session.dir || ""].filter(Boolean).join(" · ")}
    >
      <span className="wbp-ptile-wrap">
        <ProgramTile session={session} size="tab" className="wbp-ptile" />
        {/* Finished while nobody looked: a blue dot until its pane is opened.
            Waiting for an answer: an orange dot at the logo's corner. */}
        {status === "done" ? <i className="wbp-done-dot" aria-label="Done, not opened yet" /> : null}
        {status === "blocked" ? <i className="wbp-done-dot wbp-needs-dot" aria-label="Needs you" /> : null}
      </span>
      <span className="wbp-trunc wbp-row-name">{name}</span>
      {remoteDeviceName ? <LaptopChip name={remoteDeviceName} /> : null}
      {tag ? (
        <span className="wbp-tag is-end">
          <i style={{ background: tag.color }} />
          {tag.label}
        </span>
      ) : null}
      <LanaAvatar session={session} />
      {/* Idle says nothing, as in one space's list (owner, 2026-12-16). */}
      {(showStatus && status !== "idle") || status === "working" ? <StateGlyph status={status} /> : null}
    </button>
  );
  if (!onClose) return button;
  return (
    <div className={"wbp-row-wrap" + (armed ? " is-armed" : "")}>
      {button}
      <button
        type="button"
        className="wbp-row-x"
        aria-label={armed ? "Click again to close " + name : "Close " + name}
        data-tip={armed ? "Click again to close" : busy ? "Close (agent is " + state.toLowerCase() + ")" : "Close"}
        onClick={(e) => {
          e.stopPropagation();
          close();
        }}
      >
        <Ic name="x" size={14} />
      </button>
    </div>
  );
}

function Section({ label, count, children }: { label: string; count: number; children: ReactNode }) {
  return (
    <section className="wbp-sec" aria-label={label}>
      <div className="wbp-sec-head">
        <span>{label}</span>
        <span className="wbp-sec-n">{count}</span>
      </div>
      {children}
    </section>
  );
}

function useFindShortcut(open: () => void) {
  useEffect(() => {
    const mac = isMacPlatform();
    const onKey = (e: KeyboardEvent) => {
      if (e.altKey || e.shiftKey || (e.key || "").toLowerCase() !== "p") return;
      /* ⌘P on a Mac (Ctrl+P stays the shell's history key there); Ctrl+P
         elsewhere. Read before xterm.js and the browser's print dialog. */
      const mod = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
      if (!mod) return;
      e.preventDefault();
      e.stopPropagation();
      /* The field is hidden until ⌘P shows it; the panel focuses it once
         it is drawn. */
      open();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [open]);
}

export function WorkbenchPanel(props: WorkbenchPanelProps): JSX.Element {
  const { layout, sessions, focusSession, attached } = props;
  const [scope, setScopeState] = useState<PanelScope>(readPanelScope);
  const [menuOpen, setMenuOpen] = useState(false);
  const [grouping, setGroupingState] = useState<PanelGrouping>(readPanelGrouping);
  const [groupMenu, setGroupMenu] = useState(false);
  const groupRef = useRef<HTMLButtonElement>(null);
  const setGrouping = (g: PanelGrouping) => {
    setGroupingState(g);
    savePanelGrouping(g);
  };
  const [query, setQuery] = useState("");
  const switcherRef = useRef<HTMLButtonElement>(null);
  const findRef = useRef<HTMLInputElement>(null);
  const [findOpen, setFindOpen] = useState(false);
  /* Bumped by each ⌘P, so a second press focuses the open field again. */
  const [findTick, setFindTick] = useState(0);
  const openFind = useCallback(() => {
    setFindOpen(true);
    setFindTick((n) => n + 1);
  }, []);
  useFindShortcut(openFind);
  useEffect(() => {
    if (!findTick) return;
    findRef.current?.focus();
    findRef.current?.select();
  }, [findTick]);

  const setScope = (s: PanelScope) => {
    setScopeState(s);
    savePanelScope(s);
  };

  const remoteDevices = props.remoteDevices ?? [];
  const activeRemote = props.activeRemote ?? null;
  const activeRemoteDevice = activeRemote
    ? remoteDevices.find((d) => d.deviceId === activeRemote.deviceId)
    : undefined;
  const activeRemoteSpace = activeRemoteDevice
    ? activeRemoteDevice.layout.spaces.find((sp) => sp.id === activeRemote?.spaceId) ??
      activeRemoteDevice.layout.spaces[0]
    : undefined;
  const viewingRemote = scope === "space" && Boolean(activeRemoteDevice && activeRemoteSpace);

  const offlineRemote = scope === "space" ? props.offlineRemote : null;

  const space = offlineRemote ? undefined : pickSpace(layout);
  const label = (sp: WbSpace) => spaceLabel(sp, sessions);
  const remoteLabel = (dev: RemoteWorkbenchDevice, sp: WbSpace) => spaceLabel(sp, dev.sessions);

  /* Where each session sits: its space, for tags and the find field. */
  const spaceOf = useMemo(() => {
    const map = new Map<string, WbSpace>();
    for (const sp of layout.spaces) for (const id of spaceSessions(sp)) if (!map.has(id)) map.set(id, sp);
    return map;
  }, [layout]);

  const terminalsIn = (sp: WbSpace) => spaceSessions(sp).filter((id) => sessions[id]);
  const blockedIn = (sp: WbSpace) => terminalsIn(sp).some((id) => statusOf(sessions[id]) === "blocked");
  const remoteTerminalsIn = (dev: RemoteWorkbenchDevice, sp: WbSpace) =>
    spaceSessions(sp).filter((id) => dev.sessions[id]);
  const remoteBlockedIn = (dev: RemoteWorkbenchDevice, sp: WbSpace) =>
    remoteTerminalsIn(dev, sp).some((id) => statusOf(dev.sessions[id]) === "blocked");

  type ListedEntry = {
    key: string;
    session: WorkbenchSession;
    deviceId?: string;
    deviceName?: string;
    spaceId: string;
    spaceLabel: string;
    spaceColor: string;
  };

  const localEntries = (list: WorkbenchSession[]): ListedEntry[] =>
    list.map((s) => {
      const sp = spaceOf.get(s.id);
      return {
        key: s.id,
        session: s,
        spaceId: sp?.id ?? "_unplaced",
        spaceLabel: sp ? label(sp) : "unplaced",
        spaceColor: sp?.color ?? "var(--text-4)",
      };
    });

  const remoteEntriesOf = (dev: RemoteWorkbenchDevice, onlySpace?: WbSpace): ListedEntry[] => {
    const spBySid = new Map<string, WbSpace>();
    for (const sp of dev.layout.spaces) {
      for (const id of spaceSessions(sp)) {
        if (!spBySid.has(id)) spBySid.set(id, sp);
      }
    }
    const list = onlySpace
      ? remoteTerminalsIn(dev, onlySpace).map((id) => dev.sessions[id]!)
      : Object.values(dev.sessions);
    return list.map((s) => {
      const sp = onlySpace ?? spBySid.get(s.id);
      return {
        key: `${dev.deviceId}:${s.id}`,
        session: s,
        deviceId: dev.deviceId,
        deviceName: dev.deviceName,
        spaceId: sp ? `${dev.deviceId}:${sp.id}` : `${dev.deviceId}:_unplaced`,
        spaceLabel: sp ? remoteLabel(dev, sp) : "unplaced",
        spaceColor: sp?.color ?? "var(--text-4)",
      };
    });
  };

  const allLocal = Object.values(sessions);
  const allTotalCount =
    allLocal.length +
    remoteDevices.reduce((sum, dev) => sum + Object.keys(dev.sessions).length, 0);

  const inScopeEntries: ListedEntry[] =
    scope === "all"
      ? [
          ...localEntries(allLocal),
          ...remoteDevices.flatMap((dev) => remoteEntriesOf(dev)),
        ]
      : viewingRemote && activeRemoteDevice && activeRemoteSpace
        ? remoteEntriesOf(activeRemoteDevice, activeRemoteSpace)
        : space
          ? localEntries(terminalsIn(space).map((id) => sessions[id]!))
          : [];

  const needle = query.trim().toLowerCase();
  const matches = (entry: ListedEntry) => {
    if (!needle) return true;
    const s = entry.session;
    const hay = [
      sessionTitle(s),
      programName(s),
      s.program,
      folderOf(s),
      entry.spaceLabel,
      entry.deviceName || "",
    ];
    return hay.some((h) => (h || "").toLowerCase().includes(needle));
  };
  const [clock] = useState(() => new ActivityClock());
  const sessionTime = (s: WorkbenchSession) => clock.time(s, statusOf(s));
  /* The panel lists agents only: a plain shell is already a tab in the tab
     strip (owner, 2026-12-10). ⌘P still finds shells. */
  const listed = inScopeEntries
    .filter((entry) => (needle ? true : isAgent(entry.session)))
    .filter(matches)
    .sort((a, b) => sessionTime(b.session) - sessionTime(a.session));
  const blocked = listed.filter((e) => statusOf(e.session) === "blocked");
  const running = listed.filter((e) => statusOf(e.session) === "working");
  const rest = listed.filter((e) => {
    const st = statusOf(e.session);
    return st === "done" || st === "idle" || st === "exited";
  });
  /* All spaces by space: rows sit under their space's heading, so they need
     no tag; by status every row carries one. The needs-you cards on top keep
     theirs either way. */
  const bySpace = scope === "all" && grouping === "space";
  const withTag = scope === "all" && !bySpace;
  const cardTag = scope === "all";
  /* Remote rows show LaptopChip ONLY when mixed with local rows (All spaces by status).
     When viewing a single remote space or inside a remote group heading, omit it to avoid repetition. */
  const showRowDeviceChip = scope === "all" && !bySpace;

  const isRowActive = (entry: ListedEntry) =>
    entry.deviceId
      ? Boolean(
          activeRemote &&
            activeRemote.deviceId === entry.deviceId &&
            activeRemote.sessionId === entry.session.id
        )
      : !activeRemote && entry.session.id === focusSession;

  const openEntry = (entry: ListedEntry) => {
    if (entry.deviceId) {
      props.onOpenRemoteSession?.(entry.deviceId, entry.session.id);
    } else {
      props.onOpenSession(entry.session.id);
    }
  };

  const closeOf = (entry: ListedEntry): (() => void) | undefined => {
    const { deviceId, session } = entry;
    if (!deviceId) return props.onCloseSession ? () => props.onCloseSession?.(session.id) : undefined;
    return props.onCloseRemoteSession ? () => props.onCloseRemoteSession?.(deviceId, session.id) : undefined;
  };

  const row = (entry: ListedEntry) => (
    <SessionRow
      key={entry.key}
      session={entry.session}
      active={isRowActive(entry)}
      tag={withTag ? { label: entry.spaceLabel, color: entry.spaceColor } : undefined}
      remoteDeviceName={showRowDeviceChip ? entry.deviceName : undefined}
      showStatus={bySpace}
      onOpen={() => openEntry(entry)}
      onClose={
        closeOf(entry)
      }
    />
  );

  /* Switcher text. */
  const switcherName =
    scope === "all"
      ? "All spaces"
      : viewingRemote && activeRemoteDevice && activeRemoteSpace
        ? remoteLabel(activeRemoteDevice, activeRemoteSpace)
        : offlineRemote
          ? offlineRemote.space
            ? spaceLabel(offlineRemote.space, offlineRemote.sessions)
            : offlineRemote.deviceName
          : space
            ? label(space)
            : "No space";

  const spaceMenu = (el: HTMLElement) => {
    if (viewingRemote && activeRemoteDevice && activeRemoteSpace) {
      props.onMenu({ kind: "space", spaceId: activeRemoteSpace.id, anchor: el, device: activeRemoteDevice.deviceId });
    } else if (space) props.onMenu({ kind: "space", spaceId: space.id, anchor: el });
  };

  /* Spaces in the order they were made, newest first: the layout keeps
     them in creation order (a new space is appended). The other-spaces list
     scrolls inside a short box (owner, 2026-12-10: no "N more" toggle).
     When viewing a remote space, Other spaces shows all local spaces so the
     owner can switch right back to local with one click (still with no local
     device label). */
  const newestSpaces = [...layout.spaces].reverse();
  const others =
    scope === "space"
      ? viewingRemote || offlineRemote
        ? newestSpaces
        : layout.spaces.length > 1
          ? newestSpaces.filter((sp) => sp.id !== space?.id)
          : []
      : [];

  const footerText =
    attached > 1 ? "Core running · " + attached + " clients" : attached === 1 ? "Core running · this browser attached" : "Core running";
  const footerTip = attached > 1 ? "This browser and " + plural(attached - 1, "other client") + " attached" : undefined;

  /* All spaces: one group per space (local spaces first, then remote spaces).
     Inside a group: newest first. Remote space groups show LaptopChip on the
     heading only, never repeated on each row. */
  const spaceGroups: {
    key: string;
    label: string;
    deviceName?: string;
    agents: ListedEntry[];
  }[] = [];
  if (bySpace) {
    const groupOf = (items: ListedEntry[], key: string, name: string, deviceName?: string) => {
      const mine = [...items].sort((a, b) => sessionTime(b.session) - sessionTime(a.session));
      if (!mine.length) return;
      spaceGroups.push({ key, label: name, deviceName, agents: mine });
    };
    for (const sp of newestSpaces) {
      groupOf(
        listed.filter((e) => !e.deviceId && e.spaceId === sp.id),
        sp.id,
        label(sp)
      );
    }
    groupOf(
      listed.filter((e) => !e.deviceId && e.spaceId === "_unplaced"),
      "_unplaced",
      "unplaced"
    );
    for (const dev of remoteDevices) {
      for (const sp of [...dev.layout.spaces].reverse()) {
        const key = `${dev.deviceId}:${sp.id}`;
        groupOf(
          listed.filter((e) => e.deviceId === dev.deviceId && e.spaceId === key),
          key,
          remoteLabel(dev, sp),
          dev.deviceName
        );
      }
      const unplacedKey = `${dev.deviceId}:_unplaced`;
      groupOf(
        listed.filter((e) => e.deviceId === dev.deviceId && e.spaceId === unplacedKey),
        unplacedKey,
        "unplaced",
        dev.deviceName
      );
    }
  }

  /* One space of the lists at the bottom, on this laptop or on dev. */
  const spaceItem = (
    sp: WbSpace,
    siblings: WbSpace[],
    on: Record<string, WorkbenchSession>,
    open: () => void,
    dev?: RemoteWorkbenchDevice
  ) => {
    const name = spaceLabel(sp, on);
    const n = spaceSessions(sp).filter((id) => on[id]).length;
    const hint = siblings.some((o) => o.id !== sp.id && spaceLabel(o, on) === name) ? spaceHint(sp, on) : "";
    const menuOf = (el: HTMLElement) =>
      props.onMenu({ kind: "space", spaceId: sp.id, anchor: el, ...(dev ? { device: dev.deviceId } : {}) });
    return (
      <div key={sp.id} className="wbp-space-item">
        <button
          type="button"
          className="wbp-space-row"
          title={spaceCwd(sp, on) || undefined}
          onClick={open}
          onDoubleClick={() => (dev ? props.onRenameSpace(sp.id, dev.deviceId) : props.onRenameSpace(sp.id))}
          onContextMenu={(e) => {
            e.preventDefault();
            menuOf(e.currentTarget);
          }}
          {...longPress(menuOf)}
        >
          <SpaceTile space={sp} label={name} size={20} />
          <span className="wbp-space-name">{name}</span>
          {hint ? <span className="wbp-space-hint">{hint}</span> : null}
          {spaceSessions(sp).some((id) => on[id] && statusOf(on[id]) === "blocked") ? <i className="wbp-dot" aria-label="Needs you" /> : null}
          <span className={"wbp-space-n" + (n ? "" : " is-empty")}>{n || "empty"}</span>
        </button>
        <button
          type="button"
          className="wbp-space-more"
          aria-label={"Space actions: " + name + (dev ? " on " + dev.deviceName : "")}
          data-tip="Space actions"
          onClick={(e) => menuOf(e.currentTarget)}
        >
          <Ic name="ellipsis" size={15} />
        </button>
      </div>
    );
  };

  let list: ReactNode;
  if (!listed.length) {
    list = (
      <p className="wbp-empty">
        {needle
          ? "No terminal matches “" + query.trim() + "”."
          : offlineRemote
            ? offlineRemote.deviceName + " is offline."
            : scope === "all" || allTotalCount === 0
            ? "No agents running. Press ⌘T to start one."
            : "No agents in this space. Press ⌘T to start one."}
      </p>
    );
  } else {
    list = (
      <>
        {blocked.length && !bySpace ? (
          <Section label="Needs you" count={blocked.length}>
            {blocked.map((entry) => (
              <SessionRow
                key={entry.key}
                session={entry.session}
                active={isRowActive(entry)}
                tag={cardTag ? { label: entry.spaceLabel, color: entry.spaceColor } : undefined}
                remoteDeviceName={showRowDeviceChip ? entry.deviceName : undefined}
                onOpen={() => openEntry(entry)}
                onClose={
                  closeOf(entry)
                }
              />
            ))}
          </Section>
        ) : null}
        {bySpace ? (
          spaceGroups.map((g) => (
            <section key={g.key} className="wbp-sec wbp-group" aria-label={g.deviceName ? `${g.label} (${g.deviceName})` : g.label}>
              <div className="wbp-group-head">
                <span className="wbp-trunc">{g.label}</span>
                {g.deviceName ? <LaptopChip name={g.deviceName} /> : null}
                <span className="wbp-sec-n">{g.agents.length}</span>
              </div>
              {g.agents.map(row)}
            </section>
          ))
        ) : (
          <>
            {running.length ? (
              <Section label="Running" count={running.length}>
                {running.map(row)}
              </Section>
            ) : null}
            {rest.length ? (
              <Section label="Done · idle" count={rest.length}>
                {rest.map(row)}
              </Section>
            ) : null}
          </>
        )}
      </>
    );
  }

  return (
    <aside
      className={"wb-panel wbp" + (props.motion === "in" ? " is-entering" : props.motion === "out" ? " is-leaving" : "")}
      aria-label="Workbench"
      style={
        props.width
          ? ({ width: props.width, flexBasis: props.width, "--wb-panel-w": props.width + "px" } as CSSProperties)
          : undefined
      }
    >
      <div className="wbp-top">
        <div className="wbp-switch-row">
        <button
          ref={switcherRef}
          type="button"
          className="wbp-switcher"
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          aria-label={"Switch space: " + switcherName}
          title={
            scope !== "space"
              ? undefined
              : viewingRemote && activeRemoteDevice && activeRemoteSpace
                ? spaceCwd(activeRemoteSpace, activeRemoteDevice.sessions) || undefined
                : space
                  ? spaceCwd(space, sessions) || undefined
                  : undefined
          }
          onClick={() => setMenuOpen((o) => !o)}
          onDoubleClick={() => {
            if (scope !== "space") return;
            if (viewingRemote && activeRemoteDevice && activeRemoteSpace) props.onRenameSpace(activeRemoteSpace.id, activeRemoteDevice.deviceId);
            else if (space) props.onRenameSpace(space.id);
          }}
          onContextMenu={(e) => {
            e.preventDefault();
            spaceMenu(e.currentTarget);
          }}
          {...longPress(spaceMenu)}
        >
          {scope === "all" ? (
            <Mosaic spaces={layout.spaces} size={18} />
          ) : viewingRemote && activeRemoteDevice && activeRemoteSpace ? (
            <SpaceTile space={activeRemoteSpace} label={remoteLabel(activeRemoteDevice, activeRemoteSpace)} size={18} />
          ) : offlineRemote?.space ? (
            <SpaceTile space={offlineRemote.space} label={switcherName} size={18} />
          ) : space ? (
            <SpaceTile space={space} label={label(space)} size={18} />
          ) : (
            <span className="wbp-tile wbp-tile-empty" />
          )}
          <span className="wbp-switcher-text">
            <span className="wbp-switcher-name">{switcherName}</span>
          </span>
          {viewingRemote && activeRemoteDevice ? (
            <LaptopChip name={activeRemoteDevice.deviceName} />
          ) : offlineRemote ? (
            <LaptopChip name={offlineRemote.deviceName} />
          ) : null}
          <Ic name="chevrons-up-down" size={15} className="wbp-switcher-chev" />
        </button>
        {scope === "all" ? (
          <button
            ref={groupRef}
            type="button"
            className={"wbp-group-btn" + (groupMenu ? " is-open" : "")}
            aria-label={"Group by " + grouping}
            aria-haspopup="menu"
            aria-expanded={groupMenu}
            data-tip="Group"
            onClick={() => setGroupMenu((o) => !o)}
          >
            <Ic name="list-filter" size={15} />
          </button>
        ) : null}
        </div>
        {menuOpen ? (
          <Menu anchorRef={switcherRef} open onClose={() => setMenuOpen(false)} className="wbp-menu" width={256}>
            <MenuItem
              className="wbp-mi"
              aria-current={scope === "all" ? "true" : undefined}
              onClick={() => {
                setMenuOpen(false);
                setScope("all");
              }}
              right={
                <span className="wbp-mi-r">
                  <span className="wbp-mi-n">{allTotalCount}</span>
                  <span className="wbp-mi-ck">{scope === "all" ? <Ic name="check" size={14} /> : null}</span>
                </span>
              }
            >
              <Mosaic spaces={layout.spaces} size={18} />
              <span className="wbp-mi-text">
                <span>All spaces</span>
                <span className="wbp-mi-sub">Every agent and terminal</span>
              </span>
            </MenuItem>
            <MenuSeparator />
            {layout.spaces.map((sp) => {
              const on = scope === "space" && !viewingRemote && sp.id === space?.id;
              return (
                <MenuItem
                  key={sp.id}
                  className="wbp-mi"
                  aria-current={on ? "true" : undefined}
                  title={spaceCwd(sp, sessions) || undefined}
                  onClick={() => {
                    setMenuOpen(false);
                    setScope("space");
                    props.onSelectSpace(sp.id);
                  }}
                  onContextMenu={(e) => {
                    /* The space's own menu (rename, colour, close), anchored
                       to the switcher once this list closes. */
                    e.preventDefault();
                    setMenuOpen(false);
                    const anchor = switcherRef.current;
                    if (anchor) props.onMenu({ kind: "space", spaceId: sp.id, anchor });
                  }}
                  right={
                    <span className="wbp-mi-r">
                      {blockedIn(sp) ? <i className="wbp-dot" aria-label="Needs you" /> : null}
                      <span className="wbp-mi-n">{terminalsIn(sp).length}</span>
                      <span className="wbp-mi-ck">{on ? <Ic name="check" size={14} /> : null}</span>
                    </span>
                  }
                >
                  <SpaceTile space={sp} label={label(sp)} size={18} />
                  <span className="wbp-mi-text">
                    <span>{label(sp)}</span>
                  </span>
                </MenuItem>
              );
            })}
            {remoteDevices.map((dev) => (
              <div key={dev.deviceId}>
                <MenuSeparator />
                <div className="wbp-menu-label wbp-remote-menu-head">
                  <Ic name="laptop" size={12} />
                  <span className="wbp-trunc">{dev.deviceName}</span>
                </div>
                {dev.layout.spaces.map((sp) => {
                  const on =
                    viewingRemote &&
                    activeRemoteDevice?.deviceId === dev.deviceId &&
                    activeRemoteSpace?.id === sp.id;
                  const spName = remoteLabel(dev, sp);
                  return (
                    <MenuItem
                      key={`${dev.deviceId}:${sp.id}`}
                      className="wbp-mi"
                      aria-current={on ? "true" : undefined}
                      title={spaceCwd(sp, dev.sessions) || undefined}
                      onClick={() => {
                        setMenuOpen(false);
                        setScope("space");
                        props.onSelectRemoteSpace?.(dev.deviceId, sp.id);
                      }}
                      right={
                        <span className="wbp-mi-r">
                          {remoteBlockedIn(dev, sp) ? <i className="wbp-dot" aria-label="Needs you" /> : null}
                          <span className="wbp-mi-n">{remoteTerminalsIn(dev, sp).length}</span>
                          <span className="wbp-mi-ck">{on ? <Ic name="check" size={14} /> : null}</span>
                        </span>
                      }
                    >
                      <SpaceTile space={sp} label={spName} size={18} />
                      <span className="wbp-mi-text">
                        <span>{spName}</span>
                      </span>
                    </MenuItem>
                  );
                })}
              </div>
            ))}
            <MenuSeparator />
            <MenuItem
              icon="plus"
              onClick={() => {
                setMenuOpen(false);
                props.onNewSpace(activeRemote?.deviceId);
              }}
            >
              New space
            </MenuItem>
            {props.onManageSpaces ? (
              <MenuItem
                icon="settings-2"
                onClick={() => {
                  setMenuOpen(false);
                  props.onManageSpaces?.();
                }}
              >
                Manage spaces…
              </MenuItem>
            ) : null}
          </Menu>
        ) : null}
        {findOpen || query ? (
        <div className="wbp-find-row">
        <label className="wbp-find">
          <Ic name="search" size={14} />
          <input
            ref={findRef}
            type="search"
            placeholder="Find a terminal"
            aria-label="Find a terminal"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onBlur={() => {
              if (!query) setFindOpen(false);
            }}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                setQuery("");
                setFindOpen(false);
                e.currentTarget.blur();
              } else if (e.key === "Enter") {
                /* The first row as shown: Needs you, then Running, then the rest. */
                const first = blocked[0] ?? running[0] ?? rest[0];
                if (first) openEntry(first);
              }
            }}
          />
          <kbd className="wbp-kbd">⌘P</kbd>
        </label>
        </div>
        ) : null}
        {groupMenu ? (
          <Menu anchorRef={groupRef} open onClose={() => setGroupMenu(false)} className="wbp-menu" width={190}>
            <div className="wbp-menu-label">Group by</div>
            <MenuItem
              icon="activity"
              checked={grouping === "status"}
              onClick={() => {
                setGroupMenu(false);
                setGrouping("status");
              }}
            >
              Status
            </MenuItem>
            <MenuItem
              icon="layers"
              checked={grouping === "space"}
              onClick={() => {
                setGroupMenu(false);
                setGrouping("space");
              }}
            >
              Space
            </MenuItem>
          </Menu>
        ) : null}
      </div>

      <div className="wbp-list">
        {list}
        <div className="wbp-spacer" />
        {others.length ? (
          <SpaceSection
            id=""
            name="Other spaces"
            foldable={remoteDevices.length > 0}
            openByDefault
            count={others.length}
            blocked={others.some(blockedIn)}
            addLabel="New space"
            onAdd={() => props.onNewSpace()}
          >
            {others.map((sp) =>
              spaceItem(sp, others, sessions, () => props.onSelectSpace(sp.id))
            )}
          </SpaceSection>
        ) : null}
        {scope === "space"
          ? remoteDevices.map((dev) => {
              const onScreen = viewingRemote && activeRemoteDevice?.deviceId === dev.deviceId;
              const spaces = [...dev.layout.spaces].reverse().filter((sp) => !(onScreen && activeRemoteSpace?.id === sp.id));
              return (
                <SpaceSection
                  key={dev.deviceId}
                  id={dev.deviceId}
                  name={dev.deviceName}
                  laptop
                  foldable
                  openByDefault={onScreen || remoteDevices.length === 1}
                  count={spaces.length}
                  blocked={spaces.some((sp) => remoteBlockedIn(dev, sp))}
                  addLabel={"New terminal on " + dev.deviceName}
                  onAdd={props.onNewRemoteTerminal ? () => props.onNewRemoteTerminal?.(dev.deviceId) : undefined}
                >
                  {spaces.length ? (
                    spaces.map((sp) =>
                      spaceItem(sp, spaces, dev.sessions, () => props.onSelectRemoteSpace?.(dev.deviceId, sp.id), dev)
                    )
                  ) : (
                    <div className="wbp-remote-empty">No open spaces</div>
                  )}
                </SpaceSection>
              );
            })
          : null}
      </div>

      <footer className="wbp-foot">
        <i className="wbp-core-dot" aria-hidden="true" />
        <span className="wbp-foot-text" title={footerTip}>
          {footerText}
        </span>
        <span className="wbp-foot-tools">
          <button
            type="button"
            className={"wb-icon-btn wbp-sound" + (props.soundOn ? " is-on" : "")}
            aria-pressed={props.soundOn}
            aria-label={props.soundOn ? "Sound on when an agent finishes" : "Sound off"}
            data-tip={props.soundOn ? "Sound on" : "Sound off"}
            onClick={props.onToggleSound}
          >
            <Ic name={props.soundOn ? "bell-ring" : "bell-off"} size={15} />
          </button>
          {props.onCollapse ? (
            <button type="button" className="wb-icon-btn" aria-label="Hide panel" data-tip="Hide panel" onClick={props.onCollapse}>
              <Ic name="panel-left" size={16} />
            </button>
          ) : null}
        </span>
      </footer>

      {props.onResizeStart ? (
        <div
          className="wb-resizer"
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize panel"
          title="Drag to resize · double-click to reset"
          onPointerDown={props.onResizeStart}
          onDoubleClick={props.onResizeReset}
        />
      ) : null}
    </aside>
  );
}
