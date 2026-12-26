import { Fragment, memo, useEffect, useMemo, useRef, useState } from "react";

import { errorMessage } from "../api/client";
import { getGitDiff, getGitStatus, type GitDiff, type GitFileChange, type GitScope, type GitStatus } from "../api/workbench-git";
import { Ic } from "../ui/icons";
import { FileIcon } from "../ui/file-icon";
import { readPref, savePref } from "./workbench-git-hooks";
import { baseName, dirName, highlightLine, splitRows, unifiedRows, type DiffRow, type SplitRow, type Token } from "./workbench-git-model";
import { useVirtualRows } from "./workbench-virtual";
import { useWbDevice } from "./workbench-device";

/* Fixed row heights the virtualiser relies on (see workbench-git.css). */
export const LINE_H = 19;
/* Geist Mono at 12 px. */
export const CHAR_W = 7.25;
const HUNK_H = 24;
const HUNK_GAP = 6;

/* Spec 66 REQ-WG-066..068: the Changes tab and the diff viewer. */

const STATUS_CLASS: Record<string, string> = { M: "m", A: "a", U: "a", D: "d", R: "r", C: "d" };

export function StatusLetter({ status }: { status?: string }) {
  if (!status) return null;
  return <span className={"wbg-st wbg-st-" + (STATUS_CLASS[status] || "m")}>{status}</span>;
}

export function Counts({ add, del }: { add: number; del: number }) {
  return (
    <span className="wbg-counts">
      {add ? <span className="wbg-add">+{add}</span> : null}
      {del ? <span className="wbg-del">−{del}</span> : null}
    </span>
  );
}

export const Code = memo(function Code({ text, language, inBlock }: { text: string; language: string; inBlock?: boolean }) {
  const tokens: Token[] = useMemo(() => highlightLine(text, language, inBlock), [text, language, inBlock]);
  return (
    <>
      {tokens.map((t, i) => (t.kind === "plain" ? <Fragment key={i}>{t.text}</Fragment> : <span key={i} className={"wbg-tk-" + t.kind}>{t.text}</span>))}
    </>
  );
});

function languageOf(path: string): string {
  const ext = path.slice(path.lastIndexOf(".") + 1).toLowerCase();
  if (ext === "go") return "go";
  if (ext === "py") return "python";
  if (ext === "sh" || ext === "zsh" || ext === "bash") return "shell";
  if (ext === "yml" || ext === "yaml") return "yaml";
  if (ext === "toml") return "toml";
  return "typescript";
}

type DiffMode = "unified" | "split";
const MODE_KEY = "lana.workbench.diffMode";

/* REQ-WG-068: one file's diff for a scope. */
export function DiffView({
  worktree,
  path,
  scope,
  change,
  footer,
  fileNav,
  onOpenFile,
  data,
}: {
  /* A diff that is already here, such as the recorded one of a task. Without
     it the diff of path is loaded from worktree. */
  data?: GitDiff;
  worktree?: string;
  path: string;
  scope?: GitScope;
  change?: GitFileChange;
  footer?: string;
  /* The Changes tab steps through its files: [ and ] then move a file, and
     { and } a hunk (Workbench UX r2). */
  fileNav?: { index: number; total: number };
  onOpenFile?: (path: string) => void;
}) {
  const device = useWbDevice();
  const [loaded, setDiff] = useState<GitDiff | null>(null);
  const diff = data ?? loaded;
  const [error, setError] = useState("");
  const [mode, setMode] = useState<DiffMode>(() => readPref(MODE_KEY, ["unified", "split"] as const, "unified"));
  const bodyRef = useRef<HTMLDivElement>(null);
  const [hunk, setHunk] = useState(0);

  useEffect(() => {
    if (data || !worktree || !scope) return;
    let cancelled = false;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new file or scope starts from an empty viewer
    setDiff(null);
    setError("");
    setHunk(0);
    getGitDiff(worktree, path, scope, device)
      .then((d) => !cancelled && setDiff(d))
      .catch((err) => !cancelled && setError(errorMessage(err)));
    return () => {
      cancelled = true;
    };
  }, [data, worktree, path, scope, change?.add, change?.del, device]);

  const language = languageOf(path);
  const hunks = useMemo(() => diff?.hunks ?? [], [diff]);
  /* REQ-WG-091: a phone shows the unified diff only. */
  const narrow = typeof window.matchMedia === "function" && window.matchMedia("(max-width: 640px)").matches;
  const layout: DiffMode = narrow ? "unified" : mode;

  /* Only the rows on screen are rendered, so a long diff stays light. */
  const rows = useMemo<(DiffRow | SplitRow)[]>(() => (layout === "unified" ? unifiedRows(hunks) : splitRows(hunks)), [hunks, layout]);
  const heights = useMemo(() => rows.map((r, i) => (r.type === "hunk" ? (i === 0 ? HUNK_H : HUNK_H + HUNK_GAP) : LINE_H)), [rows]);
  const hunkRows = useMemo(() => rows.flatMap((r, i) => (r.type === "hunk" ? [i] : [])), [rows]);
  const win = useVirtualRows(bodyRef, heights);
  /* The widest line sets the table width once, so it does not jump while
     scrolling and the row colours reach the end of every line. */
  const longest = useMemo(() => hunks.reduce((m, h) => h.lines.reduce((n, l) => Math.max(n, l.text.length), m), 0), [hunks]);
  const tableWidth = layout === "unified" ? 46 * 2 + 16 + Math.ceil(longest * CHAR_W) + 24 : undefined;

  const goHunk = (next: number) => {
    if (!hunks.length) return;
    const i = Math.max(0, Math.min(hunks.length - 1, next));
    setHunk(i);
    bodyRef.current?.scrollTo({ top: win.offsetOf(hunkRows[i] ?? 0), behavior: "smooth" });
  };

  /* ] and [ step through the hunks while the viewer has focus; with a file
     list around it they step the files and } and { the hunks. */
  const nextKey = fileNav ? "}" : "]";
  const prevKey = fileNav ? "{" : "[";
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === nextKey) goHunk(hunk + 1);
    else if (e.key === prevKey) goHunk(hunk - 1);
  };

  const setModeSaved = (m: DiffMode) => {
    setMode(m);
    savePref(MODE_KEY, m);
  };

  return (
    <div className="wbg-viewer" tabIndex={-1} onKeyDown={onKey}>
      <header className="wbg-viewer-head">
        <FileIcon name={path} size={15} />
        <b className="wbg-viewer-name" title={path}>
          {baseName(path)}
        </b>
        <span className="wbg-viewer-dir">{dirName(path)}</span>
        <StatusLetter status={change?.status ?? diff?.status} />
        {change ? <Counts add={change.add} del={change.del} /> : null}
        <span className="wb-spacer" />
        <span className="wbg-seg wbg-seg-sm wbg-layout-seg" role="group" aria-label="Diff layout">
          <button type="button" className={mode === "unified" ? "is-on" : ""} onClick={() => setModeSaved("unified")}>
            Unified
          </button>
          <button type="button" className={mode === "split" ? "is-on" : ""} onClick={() => setModeSaved("split")}>
            Split
          </button>
        </span>
        {onOpenFile && change?.status !== "D" ? (
          <button type="button" className="wbg-icon-btn" aria-label="Open file" data-tip="Open file" onClick={() => onOpenFile(path)}>
            <Ic name="file-text" size={15} />
          </button>
        ) : null}
      </header>
      <div className="wbg-viewer-body wbg-diff" ref={bodyRef}>
        {error ? (
          <p className="wbg-note">{error}</p>
        ) : !diff ? (
          <p className="wbg-note">Loading diff…</p>
        ) : diff.binary ? (
          <p className="wbg-note">Binary file. No text diff.</p>
        ) : !hunks.length ? (
          <p className="wbg-note">{change?.status === "U" || change?.status === "A" ? "Empty file." : "No changes in this file for this scope."}</p>
        ) : (
          <table className={"wbg-diff-table" + (layout === "split" ? " wbg-diff-split" : "")} style={tableWidth ? { minWidth: tableWidth } : undefined}>
            {layout === "unified" ? (
              <colgroup>
                <col className="wbg-col-ln" />
                <col className="wbg-col-ln" />
                <col className="wbg-col-sign" />
                <col />
              </colgroup>
            ) : (
              <colgroup>
                <col className="wbg-col-ln" />
                <col />
                <col className="wbg-col-ln" />
                <col />
              </colgroup>
            )}
            <tbody>
              {win.top ? <tr className="wbg-spacer" style={{ height: win.top }} /> : null}
              {rows.slice(win.start, win.end).map((row, k) => {
                const i = win.start + k;
                if (row.type === "hunk")
                  return (
                    <tr key={i} className={"wbg-hunk" + (i > 0 ? " wbg-hunk-gap" : "")}>
                      <td colSpan={4}>
                        <span className="wbg-hunk-text">{row.header}</span>
                      </td>
                    </tr>
                  );
                if (row.type === "line")
                  return (
                    <tr key={i} className={"wbg-dl wbg-dl-" + row.line.kind}>
                      <td className="wbg-ln">{row.line.old ?? ""}</td>
                      <td className="wbg-ln">{row.line.new ?? ""}</td>
                      <td className="wbg-sign">{row.line.kind === "add" ? "+" : row.line.kind === "del" ? "−" : ""}</td>
                      <td className="wbg-code">
                        <Code text={row.line.text} language={language} />
                      </td>
                    </tr>
                  );
                return (
                  <tr key={i} className="wbg-dl">
                    <td className="wbg-ln">{row.left?.old ?? ""}</td>
                    <td className={"wbg-code wbg-half" + (row.left && row.left.kind === "del" ? " wbg-dl-del" : "") + (!row.left ? " wbg-blank" : "")}>
                      {row.left ? <Code text={row.left.text} language={language} /> : null}
                    </td>
                    <td className="wbg-ln">{row.right?.new ?? ""}</td>
                    <td className={"wbg-code wbg-half" + (row.right && row.right.kind === "add" ? " wbg-dl-add" : "") + (!row.right ? " wbg-blank" : "")}>
                      {row.right ? <Code text={row.right.text} language={language} /> : null}
                    </td>
                  </tr>
                );
              })}
              {win.bottom ? <tr className="wbg-spacer" style={{ height: win.bottom }} /> : null}
            </tbody>
          </table>
        )}
        {diff?.truncated ? <p className="wbg-note">{data ? "The recorded diff is cut here." : "The diff is cut at 5,000 lines."}</p> : null}
      </div>
      <footer className="wbg-viewer-foot">
        {fileNav ? (
          <>
            <span className="wbg-foot-pos">
              {fileNav.index + 1} of {fileNav.total} {fileNav.total === 1 ? "file" : "files"}
            </span>
            {footer ? <span className="wbg-foot-dim wbg-foot-note">{footer}</span> : null}
          </>
        ) : (
          <span>{footer || (hunks.length ? hunks.length + (hunks.length === 1 ? " hunk" : " hunks") : "")}</span>
        )}
        <span className="wb-spacer" />
        {fileNav && fileNav.total > 1 ? (
          <span className="wbg-kbd-hint">
            <kbd>[</kbd>
            <kbd>]</kbd> prev / next file
          </span>
        ) : null}
        <button
          type="button"
          className="wbg-icon-btn"
          aria-label="Previous hunk"
          data-tip={"Previous hunk " + prevKey}
          disabled={hunk <= 0}
          onClick={() => goHunk(hunk - 1)}
        >
          <Ic name="chevron-up" size={14} />
        </button>
        <button
          type="button"
          className="wbg-icon-btn"
          aria-label="Next hunk"
          data-tip={"Next hunk " + nextKey}
          disabled={hunk >= hunks.length - 1}
          onClick={() => goHunk(hunk + 1)}
        >
          <Ic name="chevron-down" size={14} />
        </button>
      </footer>
    </div>
  );
}

type ScopeKind = "uncommitted" | "branch" | "last_commit";
const SCOPE_KEY = "lana.workbench.changesScope";
const SCOPES = ["uncommitted", "branch", "last_commit"] as const;

function baseLabel(base?: string): string {
  return base ? base.replace(/^origin\//, "") : "base";
}

/* The scope segments: label and the tooltip that says what each compares. */
function scopeInfo(kind: ScopeKind, base?: string): { label: string; tip: string } {
  if (kind === "branch") return { label: "Whole branch", tip: "Everything this branch adds vs " + baseLabel(base) };
  if (kind === "last_commit") return { label: "Last commit", tip: "HEAD~1..HEAD" };
  return { label: "Uncommitted", tip: "Working tree + staged vs HEAD" };
}

/* REQ-WG-066, 067: the Changes tab. Workbench UX r2: a scope segmented
   control, the changed files above, the diff at full width below. */
export function ChangesTab({
  worktree,
  status,
  scopeKind,
  onScopeKind,
  commit,
  onCommit,
  selected,
  onSelect,
  onOpenFile,
  phone,
}: {
  worktree: string;
  status: GitStatus | null;
  scopeKind: ScopeKind;
  onScopeKind: (k: ScopeKind) => void;
  commit: string | null;
  onCommit: (sha: string | null) => void;
  selected: string | null;
  onSelect: (path: string | null) => void;
  onOpenFile: (path: string) => void;
  phone?: boolean;
}) {
  const device = useWbDevice();
  const [counts, setCounts] = useState<Partial<Record<ScopeKind, number>>>({});
  const rootRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);

  /* Each segment shows its scope's file count. The shown scope's count comes
     from the status; the others are asked again when that status changes. */
  const shownFiles = status && !commit ? status.totals.files : undefined;
  const statusKey = status ? status.totals.files + ":" + status.totals.add + ":" + status.totals.del : "";
  useEffect(() => {
    let cancelled = false;
    SCOPES.forEach((k) => {
      if (k === scopeKind && !commit) return;
      getGitStatus(worktree, k, device)
        .then((s) => !cancelled && setCounts((c) => (c[k] === s.totals.files ? c : { ...c, [k]: s.totals.files })))
        .catch(() => {});
    });
    return () => {
      cancelled = true;
    };
  }, [worktree, scopeKind, commit, statusKey, device]);
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- another worktree drops the old counts
    setCounts({});
  }, [worktree]);

  const files = useMemo(() => status?.files ?? [], [status]);
  const scope: GitScope = commit ? `commit:${commit}` : scopeKind;
  const current = files.find((f) => f.path === selected) ?? null;
  const index = current ? files.indexOf(current) : -1;

  /* Keep a selection: the first file when none, or when the old one left. */
  useEffect(() => {
    if (phone) return;
    if (!files.length) {
      if (selected) onSelect(null);
      return;
    }
    if (!selected || !files.some((f) => f.path === selected)) onSelect(files[0]?.path ?? null);
  }, [files, selected, onSelect, phone]);

  /* The picked row stays in sight when [ and ] move it. */
  useEffect(() => {
    const row = listRef.current?.querySelector<HTMLElement>(".wbg-change.is-on");
    row?.scrollIntoView?.({ block: "nearest" });
  }, [selected]);

  const pick = (path: string) => {
    onSelect(path);
    /* WebKit does not focus a clicked button: hold the focus in the tab so
       [ and ] work right after a click. */
    const el = rootRef.current;
    if (el && !phone && !el.contains(document.activeElement)) el.focus({ preventScroll: true });
  };

  const step = (d: -1 | 1) => {
    if (!files.length) return;
    const next = files[Math.max(0, Math.min(files.length - 1, (index < 0 ? 0 : index) + d))];
    if (next) onSelect(next.path);
  };

  /* [ and ] step through the files while the tab has focus. */
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key !== "[" && e.key !== "]") return;
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    const t = e.target instanceof HTMLElement ? e.target : null;
    if (t?.closest("input, textarea, select, [contenteditable='true']")) return;
    e.preventDefault();
    step(e.key === "]" ? 1 : -1);
  };

  const bar = (
    <div className="wbg-changes-bar">
      <span className="wbg-seg wbg-scope-seg" role="group" aria-label="Scope">
        {SCOPES.map((k) => {
          const { label, tip } = scopeInfo(k, status?.base);
          const n = k === scopeKind && !commit ? shownFiles : counts[k];
          return (
            <button
              key={k}
              type="button"
              className={k === scopeKind ? "is-on" : ""}
              aria-pressed={k === scopeKind}
              data-tip={tip}
              onClick={() => {
                onScopeKind(k);
                savePref(SCOPE_KEY, k);
                onCommit(null);
              }}
            >
              <span className="wbg-scope-label">{label}</span>
              {n !== undefined ? <small>{n}</small> : null}
            </button>
          );
        })}
      </span>
      <span className="wb-spacer" />
      {status ? (
        files.length ? (
          <Counts add={status.totals.add} del={status.totals.del} />
        ) : (
          <span className="wbg-changes-none">No changes</span>
        )
      ) : (
        <span className="wbg-changes-none">Loading…</span>
      )}
    </div>
  );

  const commits = scopeKind === "branch" && status?.commits?.length ? status.commits : null;
  const rows = (
    <div className="wbg-changes-list" ref={listRef}>
      {commits ? (
        <>
          <div className="wbg-section">Commits · {commits.length}</div>
          {commits.map((c) => (
            <button
              key={c.sha}
              type="button"
              className={"wbg-commit" + (commit === c.sha ? " is-on" : "")}
              onClick={() => onCommit(commit === c.sha ? null : c.sha)}
            >
              <Ic name="git-commit-horizontal" size={14} />
              <code>{c.sha}</code>
              <span className="wbg-commit-msg">{c.subject}</span>
            </button>
          ))}
          <div className="wbg-section">Files · {files.length}</div>
        </>
      ) : null}
      {files.map((f) => {
        const dir = dirName(f.path);
        return (
          <button
            key={f.path}
            type="button"
            className={"wbg-change" + (f.path === selected ? " is-on" : "")}
            aria-current={f.path === selected ? "true" : undefined}
            onClick={() => pick(f.path)}
            title={f.old_path ? f.old_path + " → " + f.path : f.path}
          >
            <StatusLetter status={f.status} />
            <FileIcon name={f.path} size={14} />
            <span className="wbg-change-text">
              {dir ? <small className="wbg-change-dir">{dir.replace(/\/?$/, "/")}</small> : null}
              <span className={"wbg-change-name" + (f.status === "D" ? " is-deleted" : "")}>{baseName(f.path)}</span>
            </span>
            {f.binary ? <span className="wbg-bin">bin</span> : <Counts add={f.add} del={f.del} />}
            {phone ? <Ic name="chevron-right" size={14} className="wbg-row-chev" /> : null}
          </button>
        );
      })}
    </div>
  );

  if (phone) {
    return current ? (
      <div className="wbg-phone-diff">
        <div className="wbg-phone-diff-head">
          <button type="button" className="wbg-back" onClick={() => onSelect(null)}>
            <Ic name="chevron-left" size={20} /> Changes
          </button>
          <span className="wb-spacer" />
          <span className="wbg-pos">
            {index + 1}/{files.length}
          </span>
          <button type="button" className="wbg-icon-btn" aria-label="Previous file" disabled={index <= 0} onClick={() => step(-1)}>
            <Ic name="chevron-up" size={18} />
          </button>
          <button type="button" className="wbg-icon-btn" aria-label="Next file" disabled={index >= files.length - 1} onClick={() => step(1)}>
            <Ic name="chevron-down" size={18} />
          </button>
        </div>
        <DiffView worktree={worktree} path={current.path} scope={scope} change={current} onOpenFile={onOpenFile} />
      </div>
    ) : (
      <div className="wbg-changes is-phone">
        {bar}
        {rows}
      </div>
    );
  }

  return (
    <div className="wbg-changes" ref={rootRef} tabIndex={-1} onKeyDown={onKey}>
      {bar}
      {files.length || commits ? rows : null}
      {current ? (
        <DiffView
          worktree={worktree}
          path={current.path}
          scope={scope}
          change={current}
          onOpenFile={onOpenFile}
          fileNav={{ index, total: files.length }}
          footer={status?.merge_base && scopeKind === "branch" ? "vs merge-base " + status.merge_base : undefined}
        />
      ) : status && !files.length ? (
        <div className="wbg-viewer wbg-viewer-empty">
          <div className="wbg-empty wbg-empty-full">
            <Ic name="circle-check" size={20} />
            <b>Nothing to review</b>
            <span>
              {scopeKind === "uncommitted"
                ? "The working tree matches HEAD. Switch the scope to compare the whole branch with its base or the last commit."
                : "No changes in this scope."}
            </span>
          </div>
        </div>
      ) : (
        <div className="wbg-viewer wbg-viewer-empty" />
      )}
    </div>
  );
}

export function readScopeKind(): ScopeKind {
  return readPref(SCOPE_KEY, SCOPES, "uncommitted");
}

export type { ScopeKind };
