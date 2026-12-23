import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { ChangeEvent, MouseEvent as ReactMouseEvent, ReactNode } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  consolidateKnowledge,
  getKnowledge,
  isKnowledgeBusy,
  isKnowledgeUnavailable,
  uploadKnowledge,
} from "../api/knowledge";
import type { KnowledgeStatus } from "../api/knowledge";
import { useNarrow } from "../app/Sidebar";
import { dragRegion, isMacAppShell } from "../app/shell";
import { Ic } from "../ui/icons";
import { Button, EmptyState, ErrorState, IconButton } from "../ui/gr8r";
import { useAgentLabel } from "./agent-label";
import { ActivityTab } from "./knowledge-activity";
import { DetailsList, KnowledgeDetails } from "./knowledge-details";
import { GraphTab } from "./knowledge-graph";
import { useKnowledgeLibrary } from "./knowledge-library";
import { MemoryNoteView, MemoryProjectView, MemoryView } from "./knowledge-memory";
import {
  closeTab,
  libraryEntries,
  loadTabs,
  parseHref,
  parseRef,
  refHref,
  refTitle,
  saveTabs,
  syncTabs,
} from "./knowledge-model";
import type { KnowledgeRef } from "./knowledge-model";
import { EmptyTab, OpenView, PageView } from "./knowledge-pages";
import { ReviewTab } from "./knowledge-review";
import { makeScopeColors, openHref } from "./knowledge-shared";
import {
  NoteBar,
  NoteLoading,
  replaceRoute,
  ShellContext,
  useLinkPreview,
  useNoteHistory,
  useScrollMemory,
} from "./knowledge-shell";
import type { KnowledgeShell } from "./knowledge-shell";
import { RulesEditor, SourceEditor, SourcesView, SourceView } from "./knowledge-sources";
import { QuickSwitcher, SWITCH_KEY } from "./knowledge-switcher";
import { FileTree } from "./knowledge-tree";

/* Spec 96: Knowledge is a place to read. The notes of this device are a file
   tree on the left, the open ones are tabs in the middle, and what surrounds a
   note (outline, links, sources) is on the right. Graph, Review and Activity
   are views in the same frame. A phone shows the files or one note. The route
   names the shown note, so links from chats and the log keep working. */

const POLL_MS = 10000;
const WIDE_QUERY = "(min-width: 1181px)";
const SIDE_KEY = "lana.knowledge.details";

interface Feedback {
  tone: "ok" | "warn";
  message: string;
}

function lastRunLine(data: KnowledgeStatus): string {
  const consolidation = data.consolidation;
  if (consolidation.running) {
    return "Consolidation running…";
  }
  const last = Number(consolidation.last_at) || 0;
  if (!last) {
    return "No nightly run yet";
  }
  const date = new Date(last);
  const today = new Date();
  const sameDay = date.toDateString() === today.toDateString();
  const time = date.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  return (
    "Last consolidation " +
    (sameDay ? "today " + time : date.toLocaleDateString(undefined, { day: "numeric", month: "short" }) + " " + time)
  );
}

function clock(ms: number): string {
  const date = new Date(ms);
  const time = date.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  return date.toDateString() === new Date().toDateString()
    ? time
    : date.toLocaleDateString("en-GB", { day: "numeric", month: "short" }) + " " + time;
}

/* One line for the foot of the files panel. */
function statusLine(data: KnowledgeStatus, queued: number): { tone: string; text: string } {
  const { running, last_at, last_error } = data.consolidation;
  if (running) return { tone: "amber", text: "Compiling…" };
  if (queued) return { tone: "amber", text: queued + (queued === 1 ? " source queued" : " sources queued") };
  if (last_error) return { tone: "red", text: "Last run failed" };
  return Number(last_at) > 0
    ? { tone: "green", text: "Up to date · " + clock(last_at) }
    : { tone: "gray", text: "No nightly run yet" };
}

function subscribeWide(onChange: () => void): () => void {
  const query = window.matchMedia?.(WIDE_QUERY);
  query?.addEventListener?.("change", onChange);
  return () => query?.removeEventListener?.("change", onChange);
}

function readWide(): boolean {
  return window.matchMedia?.(WIDE_QUERY).matches ?? true;
}

/* The details panel has its own column on a wide window, where the choice is
   remembered. On a narrower one it lies over the note and starts closed. */
function useSide(): [boolean, () => void] {
  const wide = useSyncExternalStore(subscribeWide, readWide, () => true);
  const [saved, setSaved] = useState(() => {
    try {
      return window.localStorage.getItem(SIDE_KEY) !== "off";
    } catch {
      return true;
    }
  });
  const [over, setOver] = useState(false);
  const toggle = () => {
    if (!wide) {
      setOver(!over);
      return;
    }
    setSaved(!saved);
    try {
      window.localStorage.setItem(SIDE_KEY, saved ? "off" : "on");
    } catch {
      /* Private browsing: the choice lasts until the page closes. */
    }
  };
  return [wide ? saved : over, toggle];
}

const HAS_SIDE = new Set<KnowledgeRef["kind"]>(["page", "source", "note"]);
const FILES_HREF = refHref({ kind: "files" });
const NEW_HREF = refHref({ kind: "new" });

export function KnowledgePage({ params = {} }: { params?: Record<string, string> } = {}) {
  const [status, setStatus] = useState<"loading" | "ready" | "error">("loading");
  const [data, setData] = useState<KnowledgeStatus | null>(null);
  const [error, setError] = useState("");
  const [details, setDetails] = useState<unknown[]>([]);
  const [uploading, setUploading] = useState(false);
  const [starting, setStarting] = useState(false);
  const [feedback, setFeedback] = useState<Feedback | null>(null);
  const [reloadToken, setReloadToken] = useState(0);
  const [editor, setEditor] = useState<"source" | "rules" | "">("");
  const [switcher, setSwitcher] = useState<string | null>(null);
  const [side, toggleSide] = useSide();
  const inputRef = useRef<HTMLInputElement>(null);
  const label = useAgentLabel();
  const phone = useNarrow();
  const library = useKnowledgeLibrary(reloadToken);

  const ref = parseRef(params);
  const href = refHref(ref);
  const nav = useNoteHistory(href);
  const [sheetAt, setSheetAt] = useState({ href: "", id: "" });

  const [tabs, setTabs] = useState(() => syncTabs(loadTabs(), href));
  if (tabs.route !== href) setTabs(syncTabs(tabs, href));
  useEffect(() => saveTabs(tabs), [tabs]);

  /* Knowledge without a note continues with the tab that was open last. */
  const resume = ref.kind === "files" && !phone ? tabs.active : "";
  useEffect(() => {
    if (resume) replaceRoute(resume);
  }, [resume]);

  /* A failed refresh keeps the last data and shows the notice; only the first
     load leaves the loading state. */
  const fetchStatus = useCallback(async (markLoading: boolean) => {
    if (markLoading) {
      setStatus("loading");
    }
    try {
      const result = await getKnowledge();
      setData(result);
      setError("");
      setDetails([]);
      setStatus("ready");
    } catch (failure) {
      setError(errorMessage(failure));
      setDetails(failure instanceof ApiError ? failure.details : []);
      setStatus((current) => (current === "ready" ? "ready" : "error"));
    }
  }, []);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- the fetch is async; state lands after the await.
    void fetchStatus(true);
  }, [fetchStatus, reloadToken]);

  /* REQ-KNU-040: poll every 10 s while a consolidation run is in progress and
     stop as soon as it finishes. */
  const running = Boolean(data?.consolidation?.running);
  useEffect(() => {
    if (!running) {
      return undefined;
    }
    const timer = setInterval(() => {
      void fetchStatus(false);
    }, POLL_MS);
    return () => clearInterval(timer);
  }, [running, fetchStatus]);
  /* A finished run wrote new pages: load the tree and the open note again. */
  const [wasRunning, setWasRunning] = useState(false);
  if (wasRunning !== running) {
    setWasRunning(running);
    if (!running) setReloadToken(reloadToken + 1);
  }

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.shiftKey || event.altKey || event.key.toLowerCase() !== "k") return;
      if (document.querySelector('[aria-modal="true"]')) return;
      event.preventDefault();
      setSwitcher("");
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  function reload() {
    setReloadToken((value) => value + 1);
  }

  const openTab = useCallback((next: string) => {
    setTabs((current) => ({ ...current, pending: next }));
    window.location.hash = next;
  }, []);

  function close(target: string) {
    const next = closeTab(tabs, target);
    setTabs(next);
    if (target === tabs.active) window.location.hash = next.active || FILES_HREF;
  }

  /* ⌘-click opens a note in its own tab, wherever the link is. */
  function onClickCapture(event: ReactMouseEvent) {
    if (!(event.metaKey || event.ctrlKey) || event.button !== 0) return;
    const link = (event.target as Element).closest?.('a[href^="#/knowledge"]');
    if (!link) return;
    event.preventDefault();
    const next = refHref(parseHref(link.getAttribute("href") || ""));
    if (next !== href && next !== FILES_HREF) openTab(next);
  }

  /* Upload starts as soon as files are picked (API-KNU-005). */
  async function onPick(event: ChangeEvent<HTMLInputElement>) {
    const files = event.target.files ? Array.from(event.target.files) : [];
    if (files.length === 0 || uploading) {
      return;
    }
    setUploading(true);
    setFeedback(null);
    try {
      const result = await uploadKnowledge(files);
      const saved = result && Array.isArray(result.saved) ? result.saved : [];
      setFeedback({
        tone: "ok",
        message:
          "Saved " +
          saved.length +
          (saved.length === 1 ? " file" : " files") +
          (saved.length ? ": " + saved.join(", ") : "."),
      });
      reload();
    } catch (failure) {
      setFeedback({ tone: "warn", message: errorMessage(failure) });
    } finally {
      setUploading(false);
      if (inputRef.current) {
        inputRef.current.value = "";
      }
    }
  }

  async function runNow() {
    if (starting || running) {
      return;
    }
    setStarting(true);
    setFeedback(null);
    try {
      const result = await consolidateKnowledge();
      setFeedback({
        tone: "ok",
        message:
          result && result.started
            ? "Consolidation started. The status refreshes on its own."
            : "Consolidation is already scheduled.",
      });
      reload();
    } catch (failure) {
      if (isKnowledgeBusy(failure)) {
        setFeedback({ tone: "warn", message: "A consolidation is already running" });
        reload();
      } else if (isKnowledgeUnavailable(failure)) {
        setFeedback({
          tone: "warn",
          message:
            "The knowledge service is not running. Consolidation runs only in the daemon.",
        });
      } else {
        setFeedback({ tone: "warn", message: errorMessage(failure) });
      }
    } finally {
      setStarting(false);
    }
  }

  const scopes = useMemo(
    () =>
      data?.scopes && data.scopes.length > 0
        ? data.scopes
        : [{
            scope: "shared",
            pages: data?.counts.pages || 0,
            journal_days: data?.counts.journal_days || 0,
            updated_at: 0,
          }],
    [data]
  );
  const colors = useMemo(() => makeScopeColors(scopes.map((item) => item.scope)), [scopes]);
  const titles = useMemo(
    () => new Map(libraryEntries(library, label).map((entry) => [entry.href, entry.title])),
    [library, label]
  );
  const preview = useLinkPreview();

  if (!data && status === "error") {
    return (
      <main id="main" className="kn-page is-failed">
        <div className="kn-state" role="alert">
          <ErrorState
            title="Could not load knowledge"
            text={error}
            action={<Button variant="secondary" icon="refresh-cw" onClick={reload}>Try again</Button>}
          >
            <DetailsList details={details} />
          </ErrorState>
        </div>
      </main>
    );
  }

  const available = data?.available !== false;
  const defaultAgent = data?.agent || "";
  const pending = Number(data?.review_pending) || 0;
  const queued = (library.sources.data || []).filter((item) => item.status === "pending").length;
  const line = data && available ? statusLine(data, queued) : null;
  const shell: KnowledgeShell = {
    phone,
    library,
    colors,
    defaultAgent,
    side,
    sheet: sheetAt.href === href ? sheetAt.id : "",
    setSheet: (id) => setSheetAt({ href, id }),
    nav,
    search: (query = "") => setSwitcher(query),
    closeTab: () => close(tabs.active),
    addSource: () => setEditor("source"),
  };

  function view() {
    if (resume || !data) {
      return <section className="kn-view"><div className="kn-scroll"><NoteLoading /></div></section>;
    }
    switch (ref.kind) {
      case "memory":
        return <MemoryView />;
      case "project":
        return <MemoryProjectView key={href} project={ref.project} />;
      case "note":
        return <MemoryNoteView key={href} project={ref.project} id={ref.id} version={reloadToken} />;
    }
    if (!available) {
      return (
        <section className="kn-view">
          <NoteBar crumbs={[{ label: "Knowledge" }]} back={{ label: "Notes", href: FILES_HREF }} />
          <div className="kn-state">
            <EmptyState
              icon="database"
              title="Knowledge is off"
              text="The wiki is not running. Start the daemon (lana daemon) to read and compile it. Shared memory still opens from the list."
            />
          </div>
        </section>
      );
    }
    switch (ref.kind) {
      case "graph":
        return <GraphTab key={href} scopes={scopes} initialScope={ref.scope} initialPage={ref.page} defaultAgent={defaultAgent} />;
      case "review":
        return <PanelView key={href} title="Review"><ReviewTab onChanged={() => void fetchStatus(false)} /></PanelView>;
      case "activity":
        return (
          <PanelView key={href} title="Activity">
            <ActivityTab status={data} details={<KnowledgeDetails data={data} label={label} />} />
          </PanelView>
        );
      case "page":
        return <PageView key={href} path={ref.path} device={ref.device} version={reloadToken} />;
      case "open":
        return <OpenView key={href} target={ref.target} />;
      case "sources":
        return <SourcesView />;
      case "source":
        return <SourceView key={href} path={ref.path} />;
      default:
        return <EmptyTab />;
    }
  }

  const places = [
    { kind: "graph" as const, icon: "share-2", label: "Graph" },
    { kind: "review" as const, icon: "inbox", label: "Review", count: pending },
    { kind: "activity" as const, icon: "activity", label: "Activity" },
  ];
  const files = (
    <section className="kn-files" aria-label="Files">
      <header className="kn-files-h">
        {phone ? (
          <button
            type="button"
            className="ibtn kn-menu"
            aria-label="Open navigation"
            onClick={() => window.dispatchEvent(new Event("lana:open-nav"))}
          >
            <Ic name="menu" size={18} />
          </button>
        ) : null}
        <h1>Knowledge</h1>
        {available ? (
          <span className="kn-files-acts">
            <IconButton icon="sliders-horizontal" size={phone ? "md" : "sm"} tip="Wiki rules" onClick={() => setEditor("rules")} />
            <IconButton
              icon={uploading ? "hourglass" : "upload"}
              size={phone ? "md" : "sm"}
              tip={uploading ? "Uploading…" : "Upload files"}
              disabled={uploading}
              onClick={() => inputRef.current?.click()}
            />
            <IconButton
              icon="plus"
              size={phone ? "md" : "sm"}
              label="Add source"
              tip={defaultAgent ? "Add source" : "Configure a knowledge agent to add sources"}
              aria-disabled={!defaultAgent}
              onClick={() => {
                if (defaultAgent) setEditor("source");
              }}
            />
          </span>
        ) : null}
        <input
          ref={inputRef}
          hidden
          type="file"
          multiple
          accept=".md,.txt,.pdf,.html"
          aria-label="Files to upload"
          onChange={onPick}
        />
      </header>
      <button type="button" className="kn-find" onClick={() => setSwitcher("")}>
        <Ic name="search" size={14} />
        <span className="trunc">Find or jump to a note</span>
        {phone ? null : <kbd>{SWITCH_KEY}</kbd>}
      </button>
      {available ? (
        <nav className="kn-places" aria-label="Knowledge views">
          {places.map((item) => (
            <a
              key={item.kind}
              href={refHref({ kind: item.kind })}
              className={"kn-row is-place" + (ref.kind === item.kind ? " on" : "")}
              aria-current={ref.kind === item.kind ? "page" : undefined}
            >
              <Ic name={item.icon} size={15} />
              <span className="kn-row-t">{item.label}</span>
              {item.count ? <span className="kn-count is-amber" aria-label={item.count + " waiting"}>{item.count}</span> : null}
            </a>
          ))}
        </nav>
      ) : null}
      {feedback ? (
        <div className={"alert kn-feedback " + feedback.tone} role="status" aria-live="polite">
          <Ic name={feedback.tone === "warn" ? "triangle-alert" : "circle-check"} size={15} />
          <span className="grow">{feedback.message}</span>
          <IconButton icon="x" size="xs" label="Dismiss" onClick={() => setFeedback(null)} />
        </div>
      ) : null}
      <FileTree active={ref.kind === "files" ? tabs.active : href} available={available} />
      {data && available && line ? (
        <footer className="kn-status">
          {error ? (
            <>
              <span className="kn-dot is-red" aria-hidden="true" />
              <span className="trunc" data-tip={error} data-tip-pos="top">Could not refresh</span>
              <button type="button" className="kn-link" onClick={reload}>Retry</button>
            </>
          ) : (
            <>
              <span className={"kn-dot is-" + line.tone} aria-hidden="true" />
              <span className="trunc" data-tip={data.consolidation.last_error || lastRunLine(data)} data-tip-pos="top">{line.text}</span>
              <button type="button" className="kn-link" disabled={starting || running} onClick={() => void runNow()}>
                {starting || running ? "Running…" : "Run now"}
              </button>
            </>
          )}
        </footer>
      ) : null}
    </section>
  );

  return (
    <ShellContext.Provider value={shell}>
      <main
        id="main"
        className={"kn-page" + (phone ? " is-phone" : "") + (side && HAS_SIDE.has(ref.kind) ? " has-side" : "")}
        onClickCapture={onClickCapture}
        {...preview.handlers}
      >
        {!phone || ref.kind === "files" ? files : null}
        {phone && ref.kind === "files" ? null : (
          <div className="kn-main">
            {phone ? null : (
              <div className="kn-tabs" {...dragRegion(isMacAppShell())}>
                <nav className="kn-tabs-list" aria-label="Open notes">
                  {tabs.tabs.map((item) => {
                    const shown = refTitle(parseHref(item), label);
                    const title = titles.get(item) || shown.title;
                    const on = item === tabs.active;
                    return (
                      <span key={item} className={"kn-tab" + (on ? " on" : "")}>
                        <a href={item} aria-current={on ? "page" : undefined}>
                          <Ic name={shown.icon} size={14} />
                          <span className="trunc" data-tip-compact={title}>{title}</span>
                        </a>
                        <button type="button" aria-label={"Close " + title} onClick={() => close(item)}>
                          <Ic name="x" size={13} />
                        </button>
                      </span>
                    );
                  })}
                  <IconButton icon="plus" size="sm" tip="New tab" onClick={() => openTab(NEW_HREF)} />
                </nav>
                {HAS_SIDE.has(ref.kind) ? (
                  <IconButton
                    icon="panel-right"
                    size="sm"
                    on={side}
                    label="Note details"
                    tip={side ? "Hide details" : "Show details"}
                    onClick={toggleSide}
                  />
                ) : null}
              </div>
            )}
            {view()}
          </div>
        )}
        {preview.card}
        {editor === "source" ? (
          <SourceEditor
            agent={defaultAgent}
            close={() => setEditor("")}
            saved={(path, note) => {
              setEditor("");
              setFeedback({ tone: "ok", message: note });
              reload();
              window.location.hash = openHref(path);
            }}
          />
        ) : null}
        {editor === "rules" ? (
          <RulesEditor
            close={() => setEditor("")}
            saved={() => {
              setEditor("");
              setFeedback({ tone: "ok", message: "Wiki rules saved." });
            }}
          />
        ) : null}
        {switcher !== null ? (
          <QuickSwitcher
            initial={switcher}
            onClose={() => setSwitcher(null)}
            onOpen={(target, newTab) => {
              setSwitcher(null);
              if (target === href) return;
              if (newTab) openTab(target);
              else window.location.hash = target;
            }}
          />
        ) : null}
      </main>
    </ShellContext.Provider>
  );
}

function PanelView({ title, children }: { title: string; children: ReactNode }) {
  const { ref, onScroll } = useScrollMemory(title, true);
  return (
    <section className="kn-view">
      <NoteBar crumbs={[{ label: title }]} back={{ label: "Notes", href: FILES_HREF }} />
      <div ref={ref} onScroll={onScroll} className="kn-scroll" tabIndex={-1}>
        <div className="kn-wide">
          <h1 className="kn-title">{title}</h1>
          {children}
        </div>
      </div>
    </section>
  );
}
