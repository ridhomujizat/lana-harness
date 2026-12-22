import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";

import type { WorkbenchPreview } from "../api/workbench";
import { getGitSettings, getGitStatus, listGitWorktrees, putGitSettings, type GitInfo, type GitStatus, type GitWorktree } from "../api/workbench-git";
import { errorMessage } from "../api/client";
import { Ic } from "../ui/icons";
import { useSheetDrag } from "../ui/sheet-drag";
import { ChangesTab, readScopeKind, type ScopeKind } from "./workbench-changes";
import { ExternalView, FilesTab } from "./workbench-files";
import { useGitStatus } from "./workbench-git-hooks";
import { baseName, shortBranch } from "./workbench-git-model";
import { RootChangesTab, RootFilesTab, RootPicker, RootRepoChooser } from "./workbench-root";
import type { GitRootInfo, GitRootSummary } from "../api/workbench-git";
import { useWbDevice } from "./workbench-device";

/* Spec 66 REQ-WG-062: the panel at the right of the panes, in the spec 61
   preview slot: Files, Changes and Worktrees for one worktree. */

export type GitTab = "files" | "changes" | "worktrees";
export const GIT_TABS = ["files", "changes", "worktrees"] as const;

const WIDTH_KEY = "lana.workbench.previewWidth";
const MIN_WIDTH = 360;
/* Workbench UX r2: the panel opens 520 px wide unless the owner dragged it. */
const DEFAULT_WIDTH = 520;
const MAX_FRACTION = 0.9;

export function readWidth(): number {
  /* 520 px, never more than 45% of a small window. */
  const fallback = Math.max(MIN_WIDTH, Math.min(DEFAULT_WIDTH, Math.round((typeof window !== "undefined" ? window.innerWidth : 1280) * 0.45)));
  try {
    const v = Number(window.localStorage.getItem(WIDTH_KEY));
    return Number.isFinite(v) && v >= MIN_WIDTH ? v : fallback;
  } catch {
    return fallback;
  }
}

/* One worktree used in this space, for the picker (REQ-WG-072). */
export interface SpaceWorktree {
  info: GitInfo;
  uses: string;
}

/* Why the panel is empty for the focused pane's folder. */
export type GitEmptyKind = "not-repo" | "missing" | "forbidden" | "error" | "loading";

export interface GitEmptyState {
  kind: GitEmptyKind;
  dir: string;
  onRetry?: () => void;
}

export interface GitPanelProps {
  phone?: boolean;
  motion?: "in" | "out" | null;
  tab: GitTab;
  onTab: (tab: GitTab) => void;
  /* The worktree shown, null when the focused pane is not in a repo. */
  worktree: GitInfo | null;
  /* What the panel says when there is no worktree. */
  emptyState?: GitEmptyState;
  inSpace: SpaceWorktree[];
  pinned: boolean;
  onPin: (pinned: boolean) => void;
  onPick: (worktree: string) => void;
  maximized: boolean;
  onMaximize: () => void;
  onClose: () => void;
  /* The uncommitted status, polled by the page for the badge too. */
  status: GitStatus | null;
  onRefresh: () => void;
  file: { path: string | null; line?: number };
  onFile: (path: string | null, line?: number) => void;
  external: WorkbenchPreview | null;
  /* A ⌘+clicked folder outside any git repo, shown as a plain tree in Files
     over whatever the panel follows, until closed. */
  outside?: { dir: string; file: string | null; onFile: (path: string | null) => void; onClose: () => void } | null;
  /* A folder to open the Files tree down to (a ⌘+click on a folder path). */
  reveal?: { dir: string; nonce: number } | null;
  worktreesTab: ReactNode;
  focusMode?: boolean;
  onFocusMode?: (on: boolean) => void;
  /* Spec 70: the focused pane is in a folder of several repos and no repo
     is chosen: the panel shows the whole root. */
  rootView?: {
    root: GitRootInfo;
    summary: GitRootSummary | null;
    repoTags: Record<string, string>;
    reported?: string;
    file: string | null;
    onFile: (path: string | null) => void;
  } | null;
  /* Spec 70 REQ-WM-020: narrowed to one repo of a root, with a way back. */
  root?: { info: GitRootInfo; summary: GitRootSummary | null; narrowed: string | null; onPick: (worktree: string | null, tab?: GitTab) => void } | null;
  /* Spec 69 REQ-WA-042, 043. */
  onClearReport?: () => void;
  notice?: string;
  /* REQ-WG-072: the panel follows the focused pane, or a worktree picked by
     hand holds it until the focus moves (pinned comes from pinned). */
  follow?: "follows" | "picked";
  /* Back to following the focused pane (unpins, drops a hand pick). */
  onFollow?: () => void;
}

/* The empty panel says why there is no worktree to show. */
function EmptyReason({ state }: { state: GitEmptyState }) {
  const dir = state.dir.replace(/^\/(?:Users|home)\/[^/]+/, "~");
  if (state.kind === "loading") return <b>Reading git info…</b>;
  if (state.kind === "not-repo")
    return (
      <>
        <b>{dir} is not a git repository</b>
        <span>Files and Changes follow the focused pane. Focus a terminal inside a git repo.</span>
      </>
    );
  if (state.kind === "missing")
    return (
      <>
        <b>{dir} no longer exists</b>
        <span>Close this terminal or start one in an existing folder.</span>
      </>
    );
  if (state.kind === "forbidden")
    return (
      <>
        <b>{dir} is outside the allowed folders</b>
        <span>Focus a terminal inside an allowed folder.</span>
      </>
    );
  return (
    <>
      <b>Couldn't read git info for {dir}</b>
      {state.onRetry ? (
        <button type="button" className="wbg-link" onClick={state.onRetry}>
          Retry
        </button>
      ) : null}
    </>
  );
}

export function GitPanel(props: GitPanelProps) {
  const device = useWbDevice();
  const { phone, tab, onTab, worktree, status } = props;
  const [width, setWidth] = useState(readWidth);
  const asideRef = useRef<HTMLElement | null>(null);
  /* Phone: the sheet's grip drags it to the full height or closes it. */
  const sheetDrag = useSheetDrag(props.onClose);
  const setAside = useCallback(
    (el: HTMLElement | null) => {
      asideRef.current = el;
      sheetDrag.attach(el);
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps -- sheetDrag.attach is stable (useCallback with no deps)
    []
  );

  /* In Lana.app the tab strip is the window's title row: it runs on over the
     panel. The page learns how far through --wbg-panel-space (0 when the
     panel floats over the terminals or is maximized). */
  useEffect(() => {
    const aside = asideRef.current;
    const page = aside?.closest<HTMLElement>(".wb-page");
    if (!aside || !page || phone) return;
    const measure = () => {
      const floating = getComputedStyle(aside).position === "absolute" || props.maximized;
      const space = floating ? 0 : Math.round(page.getBoundingClientRect().right - aside.getBoundingClientRect().left);
      page.style.setProperty("--wbg-panel-space", Math.max(0, space) + "px");
    };
    measure();
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(measure) : null;
    ro?.observe(aside);
    ro?.observe(page);
    return () => {
      ro?.disconnect();
      page.style.removeProperty("--wbg-panel-space");
    };
  }, [phone, props.maximized]);
  const [scopeKind, setScopeKind] = useState<ScopeKind>(readScopeKind);
  const [commit, setCommit] = useState<string | null>(null);
  const [changeSel, setChangeSel] = useState<string | null>(null);
  const [picker, setPicker] = useState(false);
  const root = worktree?.worktree ?? null;
  const repo = worktree?.repo ?? null;

  /* The base the whole branch compares with (the repo's git setting). */
  const [base, setBase] = useState<string | null>(null);
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- another repo starts with no known base
    setBase(null);
    if (!repo) return;
    let cancelled = false;
    getGitSettings(repo, device)
      .then((s) => !cancelled && setBase(s.base))
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [device, repo]);

  /* The Changes tab has its own scope; uncommitted reuses the page's poll. */
  const scoped = useGitStatus(
    tab === "changes" && (scopeKind !== "uncommitted" || commit) ? root : null,
    commit ? `commit:${commit}` : scopeKind,
    3000
  );
  const changesStatus = scopeKind === "uncommitted" && !commit ? status : scoped.data;
  const baseShown = (base ?? changesStatus?.base ?? "").replace(/^origin\//, "");

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- another worktree drops the commit filter and the selection
    setCommit(null);
  }, [root]);

  const startResize = (event: ReactPointerEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = width;
    const max = Math.round(window.innerWidth * MAX_FRACTION);
    let latest = startWidth;
    const move = (e: PointerEvent) => {
      latest = Math.min(max, Math.max(MIN_WIDTH, startWidth + (startX - e.clientX)));
      setWidth(latest);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      document.body.classList.remove("wb-resizing");
      try {
        window.localStorage.setItem(WIDTH_KEY, String(Math.round(latest)));
      } catch {
        /* Storage is optional. */
      }
    };
    document.body.classList.add("wb-resizing");
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  const rv = props.rootView;
  const count = rv ? (rv.summary?.changed_files ?? 0) : (status?.totals.files ?? 0);
  const motion = props.motion === "in" ? " is-entering" : props.motion === "out" ? " is-leaving" : "";
  const style = phone || props.maximized ? undefined : ({ width, flexBasis: width, ["--wbg-w" as string]: width + "px" } as React.CSSProperties);

  let body: ReactNode;
  const out = props.outside;
  if (out && tab === "files")
    body = (
      <RootFilesTab
        key={out.dir}
        root={{ path: out.dir, name: baseName(out.dir), repos: 0 }}
        summary={null}
        selected={out.file}
        onSelect={out.onFile}
        onClose={out.onClose}
        phone={phone}
      />
    );
  else if (rv && props.root) {
    const pick = props.root.onPick;
    if (tab === "worktrees") body = <RootRepoChooser root={rv.root} summary={rv.summary} onPick={(w) => pick(w, "worktrees")} />;
    else if (tab === "files")
      body = <RootFilesTab root={rv.root} summary={rv.summary} selected={rv.file} onSelect={rv.onFile} external={props.external} phone={phone} />;
    else
      body = (
        <RootChangesTab
          root={rv.root}
          summary={rv.summary}
          repoTags={rv.repoTags}
          reported={rv.reported}
          onNarrow={(w, t) => pick(w, t)}
          onOpenFile={(w, p) => {
            rv.onFile(w.replace(/\/+$/, "") + "/" + p);
            onTab("files");
          }}
          phone={phone}
        />
      );
  } else if (tab === "worktrees") body = props.worktreesTab;
  /* A ⌘+clicked file with no repo to show it in still opens on its own. */
  else if (!root && tab === "files" && props.external) body = <ExternalView data={props.external} />;
  else if (!root)
    body = (
      <div className="wbg-empty wbg-empty-full">
        <Ic name="git-branch" size={20} />
        {props.emptyState ? (
          <EmptyReason state={props.emptyState} />
        ) : (
          <>
            <b>No terminal in focus</b>
            <span>Files and Changes follow the focused pane. Focus a terminal inside a git repo.</span>
          </>
        )}
      </div>
    );
  else if (tab === "files")
    body = (
      <FilesTab
        worktree={root}
        changes={status?.files ?? []}
        selected={props.file.path}
        line={props.file.line}
        onSelect={props.onFile}
        external={props.external}
        reveal={props.reveal}
        phone={phone}
      />
    );
  else
    body = (
      <ChangesTab
        worktree={root}
        status={changesStatus}
        scopeKind={scopeKind}
        onScopeKind={setScopeKind}
        commit={commit}
        onCommit={setCommit}
        selected={changeSel}
        onSelect={setChangeSel}
        onOpenFile={(p) => {
          props.onFile(p);
          onTab("files");
        }}
        phone={phone}
      />
    );

  const clearReport = props.onClearReport
    ? () => {
        props.onClearReport?.();
        setPicker(false);
      }
    : undefined;
  /* Workbench UX r2: under the tabs, what the panel shows: the branch (or
     the root), the base the branch compares with, and whether it follows
     the focused pane. */
  let where: ReactNode = null;
  let compares = false;
  if (props.root && (rv || !worktree)) {
    where = (
      <div className="wbg-picker-wrap">
        <button type="button" className={"wbg-picker" + (picker ? " is-open" : "")} onClick={() => setPicker((p) => !p)} title={props.root.info.path}>
          <Ic name="folders" size={14} />
          <span className="wbg-picker-label">All repos · {props.root.info.name}</span>
          <Ic name="chevron-down" size={13} />
        </button>
        {picker ? (
          <RootPicker
            root={props.root.info}
            summary={props.root.summary}
            current={null}
            onPick={(w) => {
              props.root?.onPick(w);
              setPicker(false);
            }}
            onClose={() => setPicker(false)}
            onClearReport={clearReport}
          />
        ) : null}
      </div>
    );
  } else if (worktree && props.root) {
    compares = true;
    where = (
      <div className="wbg-picker-wrap">
        <button type="button" className={"wbg-picker" + (picker ? " is-open" : "")} onClick={() => setPicker((p) => !p)} title={worktree.worktree}>
          <i className="wbg-wt-dot" style={{ background: worktree.color }} />
          <span className="wbg-picker-label">
            <span className="wbg-picker-repo">{baseName(worktree.worktree)} · </span>
            {worktree.branch}
          </span>
          <Ic name="chevron-down" size={13} />
        </button>
        {picker ? (
          <RootPicker
            root={props.root.info}
            summary={props.root.summary}
            current={props.root.narrowed}
            onPick={(w) => {
              props.root?.onPick(w);
              setPicker(false);
            }}
            onClose={() => setPicker(false)}
            onClearReport={clearReport}
          />
        ) : null}
      </div>
    );
  } else if (worktree) {
    compares = true;
    where = (
      <div className="wbg-picker-wrap">
        <button type="button" className={"wbg-picker" + (picker ? " is-open" : "")} onClick={() => setPicker((p) => !p)} title={worktree.worktree}>
          <Ic name="git-branch" size={14} />
          <span className="wbg-picker-label">{worktree.branch}</span>
          <Ic name="chevron-down" size={13} />
        </button>
        {picker ? (
          <WorktreePicker
            current={worktree}
            inSpace={props.inSpace}
            pinned={props.pinned}
            onPin={props.onPin}
            onPick={(w) => {
              props.onPick(w);
              setPicker(false);
            }}
            onManage={() => {
              onTab("worktrees");
              setPicker(false);
            }}
            onClose={() => setPicker(false)}
            onClearReport={clearReport}
          />
        ) : null}
      </div>
    );
  }
  const follow = props.pinned ? "pinned" : (props.follow ?? "follows");
  const branchRow = where ? (
    <div className="wbg-branch-row">
      {where}
      {compares && worktree ? (
        <>
          <span className="wbg-vs">vs</span>
          <BaseChip
            repo={worktree.repo}
            base={baseShown}
            onBase={setBase}
            onChanged={() => {
              props.onRefresh();
              scoped.refresh();
            }}
          />
        </>
      ) : null}
      <span className="wb-spacer" />
      {props.notice ? (
        <span className="wbr-notice">{props.notice}</span>
      ) : follow === "follows" ? (
        <span className="wbg-follow" data-tip="The panel shows the focused pane's repo">
          <Ic name="link" size={12} />
          <span className="wbg-follow-label">Follows focused pane</span>
        </span>
      ) : (
        <button
          type="button"
          className="wbg-follow is-held"
          data-tip={follow === "pinned" ? "Pinned to this worktree · click to follow the focused pane" : "Picked by hand · click to follow the focused pane"}
          onClick={() => (props.onFollow ? props.onFollow() : props.onPin(false))}
        >
          <Ic name={follow === "pinned" ? "pin" : "hand"} size={12} />
          <span className="wbg-follow-label">{follow === "pinned" ? "Pinned" : "Picked"}</span>
        </button>
      )}
    </div>
  ) : null;

  return (
    <>
    {phone ? <div className="wbg-scrim" onClick={props.onClose} aria-hidden="true" /> : null}
    <aside
      ref={setAside}
      className={"wbg-panel" + (phone ? " wbg-sheet" : "") + (phone && sheetDrag.full ? " is-full" : "") + (props.maximized ? " is-max" : "") + motion}
      style={style}
      aria-label="Files and changes"
    >
      {phone ? (
        <span className="wbg-grabber sheet-grip" {...sheetDrag.gripProps} />
      ) : props.maximized ? null : (
        <div className="wb-preview-resizer" role="separator" aria-orientation="vertical" aria-label="Resize panel" onPointerDown={startResize} />
      )}
      <header className="wbg-head">
        <span className="wbg-seg wbg-tabs" role="tablist" aria-label="Panel">
          {(
            [
              ["files", "Files", "files"],
              ["changes", "Changes", "git-compare"],
              ["worktrees", "Worktrees", "folder-git-2"],
            ] as const
          ).map(([k, label, icon]) => (
            <button key={k} type="button" role="tab" aria-selected={tab === k} className={tab === k ? "is-on" : ""} onClick={() => onTab(k)}>
              <Ic name={icon} size={15} />
              <span className="wbg-seg-label">{label}</span>
              {k === "changes" && count ? <span className="wbg-badge">{count}</span> : null}
            </button>
          ))}
        </span>
        <span className="wb-spacer" />
        {!phone && props.onFocusMode ? (
          <button
            type="button"
            className={"wbg-icon-btn" + (props.focusMode ? " is-on" : "")}
            aria-pressed={!!props.focusMode}
            aria-label="Focus mode"
            data-tip={props.focusMode ? "Showing the focused pane only" : "Show only the focused pane"}
            onClick={() => props.onFocusMode?.(!props.focusMode)}
          >
            <Ic name="focus" size={15} />
          </button>
        ) : null}
        <button type="button" className="wbg-icon-btn" aria-label="Refresh" data-tip="Refresh" onClick={props.onRefresh}>
          <Ic name="rotate-cw" size={15} />
        </button>
        {!phone ? (
          <button
            type="button"
            className="wbg-icon-btn"
            aria-label={props.maximized ? "Restore panel" : "Maximize panel"}
            data-tip={props.maximized ? "Restore" : "Maximize"}
            onClick={props.onMaximize}
          >
            <Ic name={props.maximized ? "minimize-2" : "maximize-2"} size={15} />
          </button>
        ) : null}
        <button type="button" className="wbg-icon-btn" aria-label="Close panel" data-tip="Close Esc" onClick={props.onClose}>
          <Ic name="x" size={15} />
        </button>
      </header>
      {branchRow}
      {props.root && !rv && props.root.narrowed ? (
        <button type="button" className="wbr-back" onClick={() => props.root?.onPick(null)}>
          <Ic name="chevron-left" size={14} />
          All repos in {props.root.info.name}
        </button>
      ) : null}
      <div className="wbg-body">{body}</div>
    </aside>
    </>
  );
}

/* REQ-WG-072: switch the panel to another worktree, or pin it. */
function WorktreePicker({
  current,
  inSpace,
  pinned,
  onPin,
  onPick,
  onManage,
  onClose,
  onClearReport,
}: {
  current: GitInfo;
  inSpace: SpaceWorktree[];
  pinned: boolean;
  onPin: (p: boolean) => void;
  onPick: (worktree: string) => void;
  onManage: () => void;
  onClose: () => void;
  onClearReport?: () => void;
}) {
  const device = useWbDevice();
  const ref = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState("");
  const [others, setOthers] = useState<GitWorktree[] | null>(null);
  const [counts, setCounts] = useState<Record<string, number>>({});

  useEffect(() => {
    let cancelled = false;
    listGitWorktrees(current.repo, device)
      .then((l) => !cancelled && setOthers(l.worktrees))
      .catch(() => !cancelled && setOthers([]));
    for (const w of inSpace) {
      getGitStatus(w.info.worktree, "uncommitted", device)
        .then((s) => !cancelled && setCounts((c) => ({ ...c, [w.info.worktree]: s.totals.files })))
        .catch(() => {});
    }
    const away = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node) && !(e.target as Element).closest?.(".wbg-picker")) onClose();
    };
    window.addEventListener("mousedown", away);
    return () => {
      cancelled = true;
      window.removeEventListener("mousedown", away);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current.repo]);

  const q = query.trim().toLowerCase();
  const inSpacePaths = new Set(inSpace.map((w) => w.info.worktree));
  const rest = (others ?? []).filter((w) => !inSpacePaths.has(w.path) && !w.prunable && (!q || (w.branch + " " + w.name).toLowerCase().includes(q)));

  return (
    <div className="wbg-menu wbg-picker-menu" ref={ref} role="menu">
      <label className="wbg-filter">
        <Ic name="search" size={14} />
        <input autoFocus value={query} placeholder="Find worktree or branch" onChange={(e) => setQuery(e.target.value)} />
      </label>
      {inSpace.length ? <div className="wbg-section">In this space</div> : null}
      {inSpace
        .filter((w) => !q || w.info.branch.toLowerCase().includes(q))
        .map((w) => (
          <button
            key={w.info.worktree}
            type="button"
            role="menuitem"
            className={"wbg-menu-item" + (w.info.worktree === current.worktree ? " is-on" : "")}
            onClick={() => onPick(w.info.worktree)}
          >
            <i className="wbg-wt-dot" style={{ background: w.info.color }} />
            <span className="wbg-menu-text">
              <b className="mono">{w.info.branch}</b>
              <small>{w.uses}</small>
            </span>
            <span className="wbg-menu-count wbg-amber">{counts[w.info.worktree] || ""}</span>
            {w.info.worktree === current.worktree ? <Ic name="check" size={13} /> : null}
          </button>
        ))}
      <div className="wbg-section">Other worktrees{others ? " · " + rest.length : ""}</div>
      <div className="wbg-menu-scroll">
        {others === null ? <div className="wbg-tree-note">Loading…</div> : null}
        {rest.slice(0, 40).map((w) => (
          <button key={w.path} type="button" role="menuitem" className="wbg-menu-item" onClick={() => onPick(w.path)} title={w.path}>
            <Ic name="folder-git-2" size={14} />
            <span className="wbg-menu-text">
              <b className="mono">{w.branch || shortBranch(w.head)}</b>
            </span>
            <span className="wbg-menu-count wbg-amber">{w.dirty || ""}</span>
          </button>
        ))}
      </div>
      <div className="wbg-menu-sep" />
      <button type="button" role="menuitemcheckbox" aria-checked={pinned} className="wbg-menu-item" onClick={() => onPin(!pinned)}>
        <Ic name="pin" size={14} />
        <span className="wbg-menu-text">
          <b>Pin panel to this worktree</b>
        </span>
        <span className={"wbg-switch" + (pinned ? " is-on" : "")} />
      </button>
      <button type="button" role="menuitem" className="wbg-menu-item" onClick={onManage}>
        <Ic name="folder-git-2" size={14} />
        <span className="wbg-menu-text">
          <b>Manage worktrees…</b>
        </span>
      </button>
      {onClearReport ? (
        <button type="button" role="menuitem" className="wbg-menu-item" onClick={onClearReport}>
          <Ic name="undo-2" size={14} />
          <span className="wbg-menu-text">
            <b>Clear report</b>
            <small>Reported by the agent; follow the pane's own folder again</small>
          </span>
        </button>
      ) : null}
    </div>
  );
}

/* Workbench UX r2: the base the whole branch compares with, as a chip that
   picks another (the repo's git setting, REQ-WG-050). */
function BaseChip({ repo, base, onBase, onChanged }: { repo: string; base: string; onBase: (base: string) => void; onChanged: () => void }) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  return (
    <div className="wbg-base-wrap" ref={ref}>
      <button
        type="button"
        className={"wbg-base" + (open ? " is-open" : "")}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={"Base branch " + (base || "not set")}
        data-tip="Base for Whole branch"
        onClick={() => setOpen((o) => !o)}
      >
        <span className="wbg-base-label">{base || "base"}</span>
        <Ic name="chevron-down" size={12} />
      </button>
      {open ? (
        <BaseMenu
          repo={repo}
          base={base}
          anchor={ref}
          onPick={(b) => {
            onBase(b);
            onChanged();
            setOpen(false);
          }}
          onClose={() => setOpen(false)}
        />
      ) : null}
    </div>
  );
}

function BaseMenu({
  repo,
  base,
  anchor,
  onPick,
  onClose,
}: {
  repo: string;
  base: string;
  anchor: React.RefObject<HTMLDivElement | null>;
  onPick: (base: string) => void;
  onClose: () => void;
}) {
  const device = useWbDevice();
  const [query, setQuery] = useState("");
  const [branches, setBranches] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    listGitWorktrees(repo, device)
      .then((l) => !cancelled && setBranches(l.worktrees.map((w) => w.branch).filter(Boolean)))
      .catch(() => {});
    const away = (e: MouseEvent) => {
      if (anchor.current && !anchor.current.contains(e.target as Node)) onClose();
    };
    window.addEventListener("mousedown", away);
    return () => {
      cancelled = true;
      window.removeEventListener("mousedown", away);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repo]);

  const q = query.trim();
  const seen = new Set<string>();
  const options = [base, "development", "main", "master", ...branches].filter((b) => {
    if (!b || seen.has(b)) return false;
    seen.add(b);
    return !q || b.toLowerCase().includes(q.toLowerCase());
  });

  const save = (b: string) => {
    if (!b || saving) return;
    if (b === base) {
      onClose();
      return;
    }
    setSaving(true);
    setError("");
    putGitSettings(repo, { base: b }, device)
      .then((s) => onPick(s.base.replace(/^origin\//, "")))
      .catch((err) => {
        setSaving(false);
        setError(errorMessage(err));
      });
  };

  return (
    <div className="wbg-menu wbg-base-menu" role="menu">
      <label className="wbg-filter">
        <Ic name="search" size={14} />
        <input
          autoFocus
          value={query}
          placeholder="Base branch"
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.stopPropagation();
              onClose();
            }
            if (e.key === "Enter") save(q || options[0] || "");
          }}
        />
      </label>
      <div className="wbg-section">Compare the whole branch with</div>
      <div className="wbg-menu-scroll">
        {options.slice(0, 40).map((b) => (
          <button key={b} type="button" role="menuitem" className={"wbg-menu-item" + (b === base ? " is-on" : "")} disabled={saving} onClick={() => save(b)}>
            <Ic name="git-branch" size={14} />
            <span className="wbg-menu-text">
              <b className="mono">{b}</b>
            </span>
            {b === base ? <Ic name="check" size={13} /> : null}
          </button>
        ))}
        {q && !options.includes(q) ? (
          <button type="button" role="menuitem" className="wbg-menu-item" disabled={saving} onClick={() => save(q)}>
            <Ic name="corner-down-left" size={14} />
            <span className="wbg-menu-text">
              <b>
                Use <span className="mono">{q}</span>
              </b>
            </span>
          </button>
        ) : null}
      </div>
      {error ? <p className="wbg-error">{error}</p> : null}
    </div>
  );
}
