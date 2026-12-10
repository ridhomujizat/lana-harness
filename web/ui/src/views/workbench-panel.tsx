import { useEffect, useMemo, useRef, useState, type CSSProperties, type JSX, type PointerEvent as ReactPointerEvent, type ReactNode, type RefObject } from "react";

import type { WorkbenchSession } from "../api/workbench";
import { chatKeys, getChat, subscribeChat, type ChatDialog } from "../api/workbench-chat";
import { Ic } from "../ui/icons";
import { Menu, MenuItem, MenuSeparator } from "../ui/gr8r";
import {
  STATUS_LABEL,
  activeSpace as pickSpace,
  age,
  folderName,
  isAgent,
  programName,
  sessionTitle,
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
import { useWbGit } from "./workbench-git-state";
import { usePaneAccess } from "./workbench-remote";
import { pickKeys } from "./workbench-chat-cards";
import { isMacPlatform } from "./workbench-links";

/* Workbench UX r2: the panel on the left of the Workbench page. One space
   switcher (a space, or every space), a find field, and the terminals
   grouped by what they need: Needs you (cards that answer the agent), Running,
   Done · idle. Other spaces and the core's state sit below. */

export interface WorkbenchPanelProps {
  layout: WbLayout;
  sessions: Record<string, WorkbenchSession>;
  focusSession?: string;
  attached: number;
  onSelectSpace: (id: string) => void;
  onNewSpace: () => void;
  onMenu: (target: MenuTarget) => void;
  onRenameSpace: (spaceId: string) => void;
  onOpenSession: (id: string) => void;
  soundOn: boolean;
  onToggleSound: () => void;
  /* Opens the Manage spaces dialog (rename, colour, close several). */
  onManageSpaces?: () => void;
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
/* Small pieces                                                        */
/* ------------------------------------------------------------------ */

function hashColor(text: string): string {
  const colors = ["#B21FB8", "#3B6FD8", "#7652C2", "#2F9E5B", "#D9824B", "#3E9C8F"];
  let h = 0;
  for (let i = 0; i < text.length; i++) h = (h * 31 + text.charCodeAt(i)) >>> 0;
  return colors[h % colors.length] ?? "#7652C2";
}

function sessionTime(s: WorkbenchSession): number {
  const t = Date.parse(s.last_output || s.created || "");
  return Number.isNaN(t) ? 0 : t;
}

function folderOf(s: WorkbenchSession): string {
  return folderName(s.work_dir || s.cwd || s.dir || "");
}

function rowTitle(s: WorkbenchSession): string {
  return programName(s) + " · " + folderOf(s);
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

function TagChip({ tag }: { tag: SpaceTag }) {
  return (
    <span className="wbp-tag">
      <i style={{ background: tag.color }} />
      {tag.label}
      {" · "}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* Needs you card                                                      */
/* ------------------------------------------------------------------ */

/* Agents whose screen dialogs the daemon mirrors as a chat. */
function hasChatDialog(s: WorkbenchSession): boolean {
  return s.agent === "claude" || s.agent === "agy";
}

/* Options that ask for typed text, which a card button cannot give. */
export const FREE_TEXT_OPTION = /^(type something|other\b|chat about this|tell (claude|antigravity|it) what)/i;
const MAX_CARD_OPTIONS = 4;

/* Dialog text read from the screen can keep the box's left border ("│ ")
   or a quote bar; the card shows the words only. */
export function cleanDialogText(text: string): string {
  return text.replace(/^[\s│┃|▌▎>]+/, "").trim();
}

function primaryLabel(dialog: ChatDialog, label: string): string {
  if (dialog.kind === "permission" && /^yes\b/i.test(label)) return "Allow";
  return label;
}

function secondaryLabel(dialog: ChatDialog, label: string): string {
  if (dialog.kind === "permission" && /^no\b/i.test(label)) return "Deny";
  return label;
}

/* The dialog a blocked claude or agy session shows on its screen, as the
   daemon parsed it; fetched again each time the screen changes. Null while
   the session is not blocked, for other programs, or when nothing parsed. */
export function useLiveDialog(session: WorkbenchSession | undefined): ChatDialog | null {
  const [dialog, setDialog] = useState<ChatDialog | null>(null);
  const id = session?.id ?? "";
  const blocked = statusOf(session) === "blocked";
  const canChat = !!session && hasChatDialog(session);
  useEffect(() => {
    if (!id || !blocked || !canChat) return undefined;
    let live = true;
    getChat(id)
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
    });
    return () => {
      live = false;
      stop();
    };
  }, [id, session?.last_output, blocked, canChat]);
  return blocked && canChat ? dialog : null;
}

export function NeedsYouCard(props: {
  session: WorkbenchSession;
  spaceTag?: { label: string; color: string };
  onOpen: () => void;
  size?: "sm" | "lg";
}): JSX.Element {
  const { session, spaceTag, onOpen, size = "sm" } = props;
  const access = usePaneAccess();
  const readOnly = access.mode !== "control";
  const [sending, setSending] = useState(false);
  const shown = useLiveDialog(session);
  const options = shown?.options ?? [];
  const rawBody = shown ? shown.title || shown.lines.find((l) => l.trim()) || "" : "";
  const body = cleanDialogText(rawBody) || "Waiting for you";
  /* Allow / Deny fit two buttons; anything else (a question, a longer list)
     shows as a short list of its own options. Free-text rows ("Type
     something else") need the terminal, so they are left to Open. */
  const twoButtons = !!shown && shown.kind === "permission" && options.length >= 1;
  const listed = options.map((o, i) => ({ o, i })).filter(({ o }) => !FREE_TEXT_OPTION.test(o.label.trim()));
  const shownList = listed.slice(0, MAX_CARD_OPTIONS);
  const hidden = options.length - shownList.length;

  const pick = (index: number) => {
    if (!shown || readOnly || sending) return;
    setSending(true);
    chatKeys(session.id, pickKeys(shown, index))
      .catch(() => {
        /* The card stays; the terminal shows what happened. */
      })
      .finally(() => setSending(false));
  };

  return (
    <div className={"wbp-card wbp-card-" + size} role="group" aria-label={"Needs you: " + rowTitle(session)}>
      <button type="button" className="wbp-card-head" onClick={onOpen} aria-label={"Open " + rowTitle(session)}>
        <ProgramTile session={session} size="tab" className="wbp-ptile" />
        <span className="wbp-card-title">{rowTitle(session)}</span>
        <LanaAvatar session={session} />
        <span className="wbp-age">{age(session.last_output || session.created)}</span>
      </button>
      {spaceTag ? (
        <div className="wbp-card-space">
          <i style={{ background: spaceTag.color }} />
          {spaceTag.label}
        </div>
      ) : null}
      <p className="wbp-card-body">{body}</p>
      <div className="wbp-card-actions">
        {twoButtons && shown ? (
          <>
            <button
              type="button"
              className="wbp-btn wbp-btn-primary"
              disabled={readOnly || sending}
              title={options[0]!.label}
              onClick={() => pick(0)}
            >
              <span className="wbp-btn-text">{primaryLabel(shown, options[0]!.label)}</span>
            </button>
            {options.length > 1 ? (
              <button
                type="button"
                className="wbp-btn"
                disabled={readOnly || sending}
                title={options[options.length - 1]!.label}
                onClick={() => pick(options.length - 1)}
              >
                <span className="wbp-btn-text">{secondaryLabel(shown, options[options.length - 1]!.label)}</span>
              </button>
            ) : null}
            <button type="button" className="wbp-btn wbp-btn-link" onClick={onOpen}>
              Open →
            </button>
          </>
        ) : shownList.length && shown ? (
          <div className="wbp-card-opts">
            {shownList.map(({ o, i }) => (
              <button
                key={o.key + ":" + i}
                type="button"
                className={"wbp-opt" + (o.selected ? " is-selected" : "")}
                disabled={readOnly || sending}
                title={o.label}
                onClick={() => pick(i)}
              >
                <kbd>{o.key || i + 1}</kbd>
                <span>{o.label}</span>
              </button>
            ))}
            <div className="wbp-card-foot">
              {hidden > 0 ? <span>{hidden === 1 ? "1 more option" : hidden + " more options"} in the terminal</span> : null}
              <button type="button" className="wbp-btn wbp-btn-link" onClick={onOpen}>
                Open →
              </button>
            </div>
          </div>
        ) : (
          <button type="button" className="wbp-btn wbp-btn-primary" onClick={onOpen}>
            Open
          </button>
        )}
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* The panel                                                           */
/* ------------------------------------------------------------------ */

function SessionRow({
  session,
  active,
  tag,
  onOpen,
}: {
  session: WorkbenchSession;
  active: boolean;
  tag?: SpaceTag;
  onOpen: () => void;
}) {
  const status = statusOf(session);
  const title = sessionTitle(session);
  const program = programName(session);
  const sub = title !== program ? title : status === "blocked" ? "Needs you" : STATUS_LABEL[status];
  return (
    <button
      type="button"
      className={"wbp-row" + (active ? " is-active" : "")}
      aria-current={active ? "true" : undefined}
      onClick={onOpen}
      title={session.work_dir || session.cwd || session.dir || undefined}
    >
      <StateGlyph status={status} />
      <span className="wbp-row-text">
        <span className="wbp-row-title">
          <ProgramTile session={session} size="tab" className="wbp-ptile" />
          <span className="wbp-trunc">{rowTitle(session)}</span>
        </span>
        <span className="wbp-row-sub">
          {tag ? <TagChip tag={tag} /> : null}
          <span className="wbp-trunc">{sub}</span>
        </span>
      </span>
      <LanaAvatar session={session} />
      <span className="wbp-age">{age(session.last_output || session.created)}</span>
    </button>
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

function useFindShortcut(input: RefObject<HTMLInputElement | null>) {
  useEffect(() => {
    const mac = isMacPlatform();
    const onKey = (e: KeyboardEvent) => {
      if (e.altKey || e.shiftKey || (e.key || "").toLowerCase() !== "p") return;
      /* ⌘P on a Mac (Ctrl+P stays the shell's history key there); Ctrl+P
         elsewhere. Read before xterm.js and the browser's print dialog. */
      const mod = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
      if (!mod) return;
      const el = input.current;
      if (!el) return;
      e.preventDefault();
      e.stopPropagation();
      el.focus();
      el.select();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [input]);
}

export function WorkbenchPanel(props: WorkbenchPanelProps): JSX.Element {
  const { layout, sessions, focusSession, attached } = props;
  const git = useWbGit();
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
  /* Which groups show their folded shells ("rest" in the space scope, a
     space id or "_unplaced" in All spaces). */
  const [shellsOpen, setShellsOpen] = useState<Set<string>>(() => new Set());
  const toggleShells = (key: string) =>
    setShellsOpen((cur) => {
      const next = new Set(cur);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  const switcherRef = useRef<HTMLButtonElement>(null);
  const findRef = useRef<HTMLInputElement>(null);
  useFindShortcut(findRef);

  const setScope = (s: PanelScope) => {
    setScopeState(s);
    savePanelScope(s);
  };

  const space = pickSpace(layout);
  const label = (sp: WbSpace) => spaceLabel(sp, sessions);

  /* Where each session sits: its space, for tags and the find field. */
  const spaceOf = useMemo(() => {
    const map = new Map<string, WbSpace>();
    for (const sp of layout.spaces) for (const id of spaceSessions(sp)) if (!map.has(id)) map.set(id, sp);
    return map;
  }, [layout]);

  const terminalsIn = (sp: WbSpace) => spaceSessions(sp).filter((id) => sessions[id]);
  const blockedIn = (sp: WbSpace) => terminalsIn(sp).some((id) => statusOf(sessions[id]) === "blocked");
  const tagOf = (s: WorkbenchSession): SpaceTag => {
    const sp = spaceOf.get(s.id);
    return sp ? { label: label(sp), color: sp.color } : { label: "unplaced", color: "var(--text-4)" };
  };

  const all = Object.values(sessions);
  const inScope = scope === "all" ? all : space ? terminalsIn(space).map((id) => sessions[id]!) : [];
  const needle = query.trim().toLowerCase();
  const matches = (s: WorkbenchSession) => {
    if (!needle) return true;
    const sp = spaceOf.get(s.id);
    const hay = [sessionTitle(s), programName(s), s.program, folderOf(s), sp ? label(sp) : "unplaced"];
    return hay.some((h) => (h || "").toLowerCase().includes(needle));
  };
  const listed = inScope.filter(matches).sort((a, b) => sessionTime(b) - sessionTime(a));
  const blocked = listed.filter((s) => statusOf(s) === "blocked");
  const running = listed.filter((s) => statusOf(s) === "working");
  const rest = listed.filter((s) => {
    const st = statusOf(s);
    return st === "done" || st === "idle" || st === "exited";
  });
  /* Every space: plain shells fold into one row unless the find field is in
     use. */
  const fold = scope === "all" && !needle;
  const shells = fold ? rest.filter((s) => !isAgent(s)) : [];
  const restRows = fold ? rest.filter((s) => isAgent(s)) : rest;
  /* All spaces by space: rows sit under their space's heading, so they need
     no tag; by status every row carries one. The needs-you cards on top keep
     theirs either way. */
  const bySpace = scope === "all" && grouping === "space";
  const withTag = scope === "all" && !bySpace;
  const cardTag = scope === "all";

  const row = (s: WorkbenchSession) => (
    <SessionRow
      key={s.id}
      session={s}
      active={s.id === focusSession}
      tag={withTag ? tagOf(s) : undefined}
      onOpen={() => props.onOpenSession(s.id)}
    />
  );

  /* Switcher text. */
  const worktrees = new Set<string>();
  if (space && git) {
    for (const id of spaceSessions(space)) {
      const info = git.gitOf(id);
      if (info) worktrees.add(info.worktree);
    }
  }
  const spaceCount = space ? terminalsIn(space).length : 0;
  const switcherName = scope === "all" ? "All spaces" : space ? label(space) : "No space";
  const switcherSub =
    scope === "all"
      ? plural(all.filter(isAgent).length, "agent") + " · " + plural(layout.spaces.length, "space")
      : (worktrees.size > 1 ? worktrees.size + " worktrees · " : "") + plural(spaceCount, "terminal");

  const spaceMenu = (el: HTMLElement) => {
    if (space) props.onMenu({ kind: "space", spaceId: space.id, anchor: el });
  };

  /* Other spaces: the ones that need you first, then the most recently
     active. The list scrolls inside a short box, so many spaces do not push
     the footer down (owner, 2026-12-10: no "N more" toggle). */
  const lastActive = (sp: WbSpace) => terminalsIn(sp).reduce((t, id) => Math.max(t, sessionTime(sessions[id]!)), 0);
  const others =
    scope === "space" && layout.spaces.length > 1
      ? layout.spaces
          .filter((sp) => sp.id !== space?.id)
          .map((sp) => ({ sp, blocked: blockedIn(sp), at: lastActive(sp) }))
          .sort((a, b) => Number(b.blocked) - Number(a.blocked) || b.at - a.at)
          .map((x) => x.sp)
      : [];
  const size: "sm" | "lg" = props.onCollapse ? "sm" : "lg";

  const footerText =
    attached > 1 ? "Core running · " + attached + " clients" : attached === 1 ? "Core running · this browser attached" : "Core running";
  const footerTip = attached > 1 ? "This browser and " + plural(attached - 1, "other client") + " attached" : undefined;

  const shellFold = (key: string, items: WorkbenchSession[]) =>
    items.length ? (
      <>
        <button type="button" className="wbp-row wbp-shells" aria-expanded={shellsOpen.has(key)} onClick={() => toggleShells(key)}>
          <span className="wbp-glyph">
            <Ic name={shellsOpen.has(key) ? "chevron-down" : "chevron-right"} size={14} />
          </span>
          <span className="wbp-row-text">
            <span className="wbp-row-title">{plural(items.length, "shell")}</span>
          </span>
        </button>
        {shellsOpen.has(key) ? <div className="wbp-shell-list">{items.map(row)}</div> : null}
      </>
    ) : null;

  /* All spaces: one group per space (the active one first, then layout
     order), like the old Agents list grouped by space (owner, 2026-12-10).
     Inside a group: working, then done, idle, exited; newest first. Blocked
     sessions are the cards above. */
  const RANK: Record<string, number> = { working: 0, done: 1, idle: 2, exited: 3 };
  const byStatus = (a: WorkbenchSession, b: WorkbenchSession) =>
    (RANK[statusOf(a)] ?? 9) - (RANK[statusOf(b)] ?? 9) || sessionTime(b) - sessionTime(a);
  const spaceGroups: { key: string; label: string; space?: WbSpace; count: number; agents: WorkbenchSession[]; shells: WorkbenchSession[] }[] = [];
  if (bySpace) {
    const ordered = space ? [space, ...layout.spaces.filter((sp) => sp.id !== space.id)] : layout.spaces;
    const groupOf = (items: WorkbenchSession[], key: string, name: string, sp?: WbSpace) => {
      const mine = items.filter((s) => statusOf(s) !== "blocked").sort(byStatus);
      if (!mine.length) return;
      const agents = fold ? mine.filter(isAgent) : mine;
      const shellsHere = fold ? mine.filter((s) => !isAgent(s)) : [];
      spaceGroups.push({ key, label: name, space: sp, count: mine.length, agents, shells: shellsHere });
    };
    for (const sp of ordered) groupOf(listed.filter((s) => spaceOf.get(s.id)?.id === sp.id), sp.id, label(sp), sp);
    groupOf(listed.filter((s) => !spaceOf.has(s.id)), "_unplaced", "unplaced");
  }

  let list: ReactNode;
  if (all.length === 0) {
    list = <p className="wbp-empty">No terminals yet. Press ⌘T to start one.</p>;
  } else if (!listed.length) {
    list = (
      <p className="wbp-empty">
        {needle ? "No terminal matches “" + query.trim() + "”." : "No terminals in this space. Press ⌘T to start one."}
      </p>
    );
  } else {
    list = (
      <>
        {blocked.length ? (
          <Section label="Needs you" count={blocked.length}>
            <div className="wbp-cards">
              {blocked.map((s) => (
                <NeedsYouCard
                  key={s.id}
                  session={s}
                  spaceTag={cardTag ? tagOf(s) : undefined}
                  onOpen={() => props.onOpenSession(s.id)}
                  size={size}
                />
              ))}
            </div>
          </Section>
        ) : null}
        {bySpace ? (
          spaceGroups.map((g) => (
            <section key={g.key} className="wbp-sec wbp-group" aria-label={g.label}>
              <div className="wbp-group-head">
                {g.space ? <SpaceTile space={g.space} label={g.label} size={16} /> : <span className="wbp-tile wbp-tile-empty" />}
                <span className="wbp-trunc">{g.label}</span>
                {g.shells.length ? (
                  <button
                    type="button"
                    className="wbp-group-shells"
                    aria-expanded={shellsOpen.has(g.key)}
                    onClick={() => toggleShells(g.key)}
                  >
                    {plural(g.shells.length, "shell")}
                    <Ic name={shellsOpen.has(g.key) ? "chevron-down" : "chevron-right"} size={12} />
                  </button>
                ) : (
                  <span className="wbp-sec-n">{g.count}</span>
                )}
              </div>
              {g.agents.map(row)}
              {g.shells.length && shellsOpen.has(g.key) ? <div className="wbp-shell-list">{g.shells.map(row)}</div> : null}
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
                {restRows.map(row)}
                {shellFold("rest", shells)}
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
        <button
          ref={switcherRef}
          type="button"
          className="wbp-switcher"
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          aria-label={"Switch space: " + switcherName}
          title={scope === "space" && space ? spaceCwd(space, sessions) || undefined : undefined}
          onClick={() => setMenuOpen((o) => !o)}
          onDoubleClick={() => {
            if (scope === "space" && space) props.onRenameSpace(space.id);
          }}
          onContextMenu={(e) => {
            e.preventDefault();
            spaceMenu(e.currentTarget);
          }}
          {...longPress(spaceMenu)}
        >
          {scope === "all" ? (
            <Mosaic spaces={layout.spaces} />
          ) : space ? (
            <SpaceTile space={space} label={label(space)} />
          ) : (
            <span className="wbp-tile wbp-tile-empty" />
          )}
          <span className="wbp-switcher-text">
            <span className="wbp-switcher-name">{switcherName}</span>
            <span className="wbp-switcher-sub">{switcherSub}</span>
          </span>
          <Ic name="chevrons-up-down" size={15} className="wbp-switcher-chev" />
        </button>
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
                  <span className="wbp-mi-n">{all.length}</span>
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
              const on = scope === "space" && sp.id === space?.id;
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
            <MenuSeparator />
            <MenuItem
              icon="plus"
              onClick={() => {
                setMenuOpen(false);
                props.onNewSpace();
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
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                setQuery("");
                e.currentTarget.blur();
              } else if (e.key === "Enter") {
                /* The first row as shown: Needs you, then Running, then the rest. */
                const first = blocked[0] ?? running[0] ?? restRows[0] ?? shells[0];
                if (first) props.onOpenSession(first.id);
              }
            }}
          />
          <kbd className="wbp-kbd">⌘P</kbd>
        </label>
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
          <section className="wbp-sec wbp-others" aria-label="Other spaces">
            <div className="wbp-sec-head">
              <span>Other spaces</span>
              <button type="button" className="wbp-sec-add" aria-label="New space" data-tip="New space" onClick={props.onNewSpace}>
                <Ic name="plus" size={14} />
              </button>
            </div>
            <div className="wbp-others-list">
            {others.map((sp) => {
              const n = terminalsIn(sp).length;
              return (
                <div key={sp.id} className="wbp-space-item">
                  <button
                    type="button"
                    className="wbp-space-row"
                    title={spaceCwd(sp, sessions) || undefined}
                    onClick={() => props.onSelectSpace(sp.id)}
                    onDoubleClick={() => props.onRenameSpace(sp.id)}
                    onContextMenu={(e) => {
                      e.preventDefault();
                      props.onMenu({ kind: "space", spaceId: sp.id, anchor: e.currentTarget });
                    }}
                    {...longPress((el) => props.onMenu({ kind: "space", spaceId: sp.id, anchor: el }))}
                  >
                    <SpaceTile space={sp} label={label(sp)} size={20} />
                    <span className="wbp-trunc">{label(sp)}</span>
                    {blockedIn(sp) ? <i className="wbp-dot" aria-label="Needs you" /> : null}
                    <span className={"wbp-space-n" + (n ? "" : " is-empty")}>{n || "empty"}</span>
                  </button>
                  <button
                    type="button"
                    className="wbp-space-more"
                    aria-label={"Space actions: " + label(sp)}
                    data-tip="Space actions"
                    onClick={(e) => props.onMenu({ kind: "space", spaceId: sp.id, anchor: e.currentTarget })}
                  >
                    <Ic name="ellipsis" size={15} />
                  </button>
                </div>
              );
            })}
            </div>
          </section>
        ) : null}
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
