import {
  createContext,
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { MouseEvent as ReactMouseEvent, ReactNode, RefObject } from "react";
import { createPortal } from "react-dom";
import { getKnowledgePageDetail } from "../api/knowledge";
import type { KnowledgePageDetail } from "../api/knowledge";
import { Ic } from "../ui/icons";
import { Button, EmptyState, ErrorState, IconButton, Skeleton } from "../ui/gr8r";
import { placeTooltip } from "../ui/gr8r/tooltip-layer";
import { useSheetDrag } from "../ui/sheet-drag";
import { useAgentLabel } from "./agent-label";
import { fullDate, parseHref, pathTitle, typeLabel } from "./knowledge-model";
import type { Library, OutlineItem } from "./knowledge-model";
import { firstParagraph, isSourcePath, scopeLabel } from "./knowledge-shared";
import type { ScopeColors } from "./knowledge-shared";

/* Spec 96: what every view of the Knowledge reader shares: the bar above the
   text, the details panel (a sheet on a phone), the outline, the link preview
   and the states. */

export interface KnowledgeShell {
  phone: boolean;
  library: Library & { refresh: () => void };
  colors: ScopeColors;
  defaultAgent: string;
  /* The details panel on a wide window. */
  side: boolean;
  /* The open sheet on a phone: the id of a details section. */
  sheet: string;
  setSheet: (id: string) => void;
  nav: { canBack: boolean; canForward: boolean; back: () => void; forward: () => void };
  search: (query?: string) => void;
  closeTab: () => void;
  addSource: () => void;
}

export const ShellContext = createContext<KnowledgeShell | null>(null);

export function useShell(): KnowledgeShell {
  const shell = useContext(ShellContext);
  if (!shell) throw new Error("The Knowledge shell is missing.");
  return shell;
}

/* ------------------------------------------------------------------ */
/* What stays as it was while the owner reads another note            */
/* ------------------------------------------------------------------ */

const positions = new Map<string, number>();
const memories = new Map<string, unknown>();

/* For tests: a page load starts with nothing remembered. */
export function forgetKnowledgeSession(): void {
  positions.clear();
  memories.clear();
}

/* Shows another note in place of this history entry. */
let replacing = false;
export function replaceRoute(href: string): void {
  replacing = true;
  window.location.replace(href);
}

/* Back and Forward within the notes. Each history entry carries its number, so
   the browser's own buttons and these agree; an entry without one is new. */
export function useNoteHistory(href: string): KnowledgeShell["nav"] {
  const [at, setAt] = useState({ now: 0, last: 0 });
  const now = useRef(-1);
  useEffect(() => {
    const state = window.history.state as { note?: number } | null;
    const known = typeof state?.note === "number";
    const replaced = replacing;
    replacing = false;
    const next = known ? Number(state?.note) : Math.max(0, replaced ? now.current : now.current + 1);
    if (!known) window.history.replaceState({ ...state, note: next }, "");
    now.current = next;
    setAt((current) => ({ now: next, last: known || replaced ? Math.max(current.last, next) : next }));
  }, [href]);
  return {
    canBack: at.now > 0,
    canForward: at.now < at.last,
    back: () => window.history.back(),
    forward: () => window.history.forward(),
  };
}

/* The scroll position of key comes back once its content is ready. */
export function useScrollMemory(key: string, ready: boolean) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (ready && ref.current) ref.current.scrollTop = positions.get(key) ?? 0;
  }, [key, ready]);
  const onScroll = useCallback(() => {
    if (ready && ref.current) positions.set(key, ref.current.scrollTop);
  }, [key, ready]);
  return { ref, onScroll };
}

export function useSessionState<T>(key: string, initial: T): [T, (value: T) => void] {
  const [value, setValue] = useState<T>(() => (memories.has(key) ? (memories.get(key) as T) : initial));
  const set = useCallback((next: T) => {
    memories.set(key, next);
    setValue(next);
  }, [key]);
  return [value, set];
}

/* ------------------------------------------------------------------ */
/* Bars                                                               */
/* ------------------------------------------------------------------ */

export interface Crumb {
  label: string;
  href?: string;
}

/* back is where the arrow goes on a phone; there it is always in view. */
export function NoteBar({
  crumbs,
  back,
  actions,
  phoneActions,
}: {
  crumbs: Crumb[];
  back: Crumb;
  actions?: ReactNode;
  phoneActions?: ReactNode;
}) {
  const { phone, nav } = useShell();
  if (phone) {
    return (
      <div className="kn-bar">
        <a className="kn-back" href={back.href} aria-label={"Back to " + back.label}>
          <Ic name="arrow-left" size={18} />
          <span className="trunc">{back.label}</span>
        </a>
        <span className="kn-bar-acts">{phoneActions}</span>
      </div>
    );
  }
  return (
    <div className="kn-bar">
      <IconButton icon="arrow-left" size="sm" tip="Back" disabled={!nav.canBack} onClick={nav.back} />
      <IconButton icon="arrow-right" size="sm" tip="Forward" disabled={!nav.canForward} onClick={nav.forward} />
      <nav className="kn-crumbs" aria-label="Location">
        {crumbs.map((crumb, index) => (
          <Fragment key={index}>
            {index > 0 ? <Ic name="chevron-right" size={13} /> : null}
            {crumb.href ? (
              <a href={crumb.href} className="trunc">{crumb.label}</a>
            ) : (
              <span className={"trunc" + (index === crumbs.length - 1 ? " cur" : "")}>{crumb.label}</span>
            )}
          </Fragment>
        ))}
      </nav>
      <span className="kn-bar-acts">{actions}</span>
    </div>
  );
}

export interface PhoneAction {
  icon: string;
  label: string;
  href?: string;
  onClick?: () => void;
}

export function PhoneBar({ actions }: { actions: PhoneAction[] }) {
  if (!useShell().phone) return null;
  return (
    <nav className="kn-phonebar" aria-label="Note actions">
      {actions.map((action) => {
        const inner = (
          <>
            <Ic name={action.icon} size={19} />
            <span className="trunc">{action.label}</span>
          </>
        );
        return action.href ? (
          <a key={action.label} href={action.href}>{inner}</a>
        ) : (
          <button key={action.label} type="button" onClick={action.onClick}>{inner}</button>
        );
      })}
    </nav>
  );
}

/* ------------------------------------------------------------------ */
/* Details panel                                                      */
/* ------------------------------------------------------------------ */

export interface SideSection {
  id: string;
  title: string;
  action?: ReactNode;
  body: ReactNode;
  /* The phone sheet that shows this section; default its own id. */
  sheet?: string;
}

function Sheet({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const { attach, full, gripProps } = useSheetDrag(onClose);
  const ref = useRef<HTMLDivElement | null>(null);
  /* Stable, so a new render does not drop the sheet back to its height. */
  const place = useCallback((node: HTMLDivElement | null) => {
    ref.current = node;
    attach(node);
  }, [attach]);
  useEffect(() => {
    const previous = document.activeElement;
    ref.current?.focus({ preventScroll: true });
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      if (previous instanceof HTMLElement) previous.focus({ preventScroll: true });
    };
  }, [onClose]);
  return createPortal(
    <>
      <div className="kn-scrim" onClick={onClose} />
      <div
        ref={place}
        className={"kn-sheet" + (full ? " is-full" : "")}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        tabIndex={-1}
      >
        <div className="kn-sheet-grip sheet-grip" {...gripProps} />
        <div className="kn-sheet-body">{children}</div>
      </div>
    </>,
    document.body
  );
}

export function NoteSide({ sections }: { sections: SideSection[] }) {
  const { phone, side, sheet, setSheet } = useShell();
  const close = useCallback(() => setSheet(""), [setSheet]);
  const shown = phone ? sections.filter((item) => (item.sheet || item.id) === sheet) : sections;
  if (shown.length === 0 || (!phone && !side)) return null;
  const body = shown.map((item) => (
    <section key={item.id} className="kn-sec" aria-label={item.title}>
      <div className="kn-sec-h">
        <h2>{item.title}</h2>
        {item.action}
      </div>
      {item.body}
    </section>
  ));
  if (phone) return <Sheet title={shown[0]?.title || "Details"} onClose={close}>{body}</Sheet>;
  return <aside className="kn-side" aria-label="Note details">{body}</aside>;
}

export function LinkRows({
  items,
  empty,
}: {
  items: { key: string; href?: string; title: string; note?: string; preview?: boolean }[];
  empty: string;
}) {
  if (items.length === 0) return <p className="kn-quiet">{empty}</p>;
  return (
    <ul className="kn-linkrows">
      {items.map((item) => (
        <li key={item.key}>
          {item.href ? (
            <a className="kn-link" href={item.href} data-preview={item.preview ? "" : undefined}>{item.title}</a>
          ) : (
            <span>{item.title}</span>
          )}
          {item.note ? <span className="kn-quiet">{item.note}</span> : null}
        </li>
      ))}
    </ul>
  );
}

/* ------------------------------------------------------------------ */
/* Note body                                                          */
/* ------------------------------------------------------------------ */

export function Properties({ rows }: { rows: { icon: string; label: string; value: ReactNode }[] }) {
  return (
    <dl className="kn-props">
      {rows.map((row) => (
        <div key={row.label}>
          <dt>
            <Ic name={row.icon} size={14} />
            {row.label}
          </dt>
          <dd>{row.value}</dd>
        </div>
      ))}
    </dl>
  );
}

/* The outline follows the scroll box: the heading being read is marked and a
   click scrolls to one. Only top-level headings count, as in outlineOf. */
export function useOutline(ref: RefObject<HTMLDivElement | null>, items: OutlineItem[]) {
  const [active, setActive] = useState(0);
  const headings = useCallback(
    () => Array.from(ref.current?.querySelectorAll<HTMLElement>(".kn-prose > .md > :is(h1, h2, h3, h4)") || []),
    [ref]
  );
  const track = useCallback(() => {
    const box = ref.current;
    if (!box) return;
    const top = box.getBoundingClientRect().top + 80;
    const list = headings();
    let index = 0;
    list.forEach((heading, n) => {
      if (heading.getBoundingClientRect().top <= top) index = n;
    });
    /* The last heading may be too low to ever reach the top. */
    if (box.scrollTop > 0 && box.scrollTop + box.clientHeight >= box.scrollHeight - 2) index = list.length - 1;
    setActive(index);
  }, [ref, headings]);
  const go = (index: number) => {
    headings()[index]?.scrollIntoView({ block: "start" });
    setActive(index);
  };
  const base = Math.min(...items.map((item) => item.level));
  const section = (onPick?: () => void): SideSection => ({
    id: "outline",
    title: "On this page",
    body: items.length === 0 ? <p className="kn-quiet">This note has no headings.</p> : (
      <ul className="kn-outline">
        {items.map((item, index) => (
          <li key={index}>
            <button
              type="button"
              className={index === active ? "on" : ""}
              aria-current={index === active ? "location" : undefined}
              style={{ paddingLeft: 8 + (item.level - base) * 12 }}
              onClick={() => {
                onPick?.();
                go(index);
              }}
            >
              {item.text}
            </button>
          </li>
        ))}
      </ul>
    ),
  });
  return { track, section };
}

/* ------------------------------------------------------------------ */
/* States                                                             */
/* ------------------------------------------------------------------ */

export function NoteLoading({ label = "Loading note…" }: { label?: string }) {
  return (
    <div className="kn-column kn-loading" aria-busy="true">
      <span className="sr" role="status">{label}</span>
      <Skeleton width="48%" height={30} radius={8} />
      <Skeleton width="34%" height={13} />
      <Skeleton width="28%" height={13} />
      <Skeleton width="100%" height={13} />
      <Skeleton width="94%" height={13} />
      <Skeleton width="62%" height={13} />
    </div>
  );
}

export function NoteFailed({ title, text, onRetry }: { title: string; text?: string; onRetry: () => void }) {
  return (
    <div role="alert" className="kn-state">
      <ErrorState
        title={title}
        text={text}
        action={<Button variant="secondary" icon="refresh-cw" onClick={onRetry}>Try again</Button>}
      />
    </div>
  );
}

export function NoteGone({ text, back }: { text: string; back: Crumb }) {
  const { closeTab, phone } = useShell();
  return (
    <div className="kn-state" role="status">
      <EmptyState
        icon="file-x"
        title="This note is no longer available"
        text={text}
        action={
          <span className="kn-acts">
            <Button variant="secondary" as="a" href={back.href}>Back to {back.label}</Button>
            {phone ? null : <Button variant="secondary" onClick={closeTab}>Close tab</Button>}
          </span>
        }
      />
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Link preview                                                       */
/* ------------------------------------------------------------------ */

const PREVIEW_MS = 350;
const LEAVE_MS = 180;
const PREVIEW_CACHE = 50;
const previews = new Map<string, Promise<KnowledgePageDetail>>();

function loadPreview(path: string, device?: string): Promise<KnowledgePageDetail> {
  const key = (device || "") + ":" + path;
  const known = previews.get(key);
  if (known) return known;
  const loading = device ? getKnowledgePageDetail(path, device) : getKnowledgePageDetail(path);
  previews.set(key, loading);
  loading.catch(() => previews.delete(key));
  if (previews.size > PREVIEW_CACHE) previews.delete(previews.keys().next().value || "");
  return loading;
}

function PreviewCard({ doc, anchor, onEnter, onLeave }: {
  doc: KnowledgePageDetail;
  anchor: DOMRect;
  onEnter: () => void;
  onLeave: () => void;
}) {
  const label = useAgentLabel();
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const card = ref.current;
    if (!card) return;
    const { left, top } = placeTooltip(anchor, card.getBoundingClientRect(), null, {
      width: window.innerWidth,
      height: window.innerHeight,
    });
    card.style.left = left + "px";
    card.style.top = top + "px";
  }, [anchor, doc]);
  const links = (doc.links_in || []).length + (doc.links_out || []).filter((link) => !isSourcePath(link.path)).length;
  const summary = doc.description || firstParagraph(doc.markdown);
  return createPortal(
    <div ref={ref} className="kn-preview" role="note" aria-label={"Preview of " + doc.title} onMouseEnter={onEnter} onMouseLeave={onLeave}>
      <strong>{doc.title || pathTitle(doc.path, label)}</strong>
      {summary ? <p>{summary}</p> : null}
      <span className="kn-preview-meta">
        <span className="kn-tag">
          {doc.scope && doc.scope !== "shared" ? scopeLabel(doc.scope, label) : typeLabel(doc.type)}
        </span>
        {[doc.updated ? "Updated " + fullDate(doc.updated) : "", links + (links === 1 ? " link" : " links")]
          .filter(Boolean)
          .join(" · ")}
      </span>
    </div>,
    document.body
  );
}

/* Hovering a link with data-preview shows a card of the linked page. Touch has
   no hover, so a phone just follows the link. */
export function useLinkPreview() {
  const [shown, setShown] = useState<{ doc: KnowledgePageDetail; anchor: DOMRect } | null>(null);
  const timer = useRef(0);
  const target = useRef<Element | null>(null);
  const hide = useCallback(() => {
    window.clearTimeout(timer.current);
    target.current = null;
    setShown(null);
  }, []);
  const leave = useCallback(() => {
    window.clearTimeout(timer.current);
    target.current = null;
    timer.current = window.setTimeout(() => setShown(null), LEAVE_MS);
  }, []);
  const stay = useCallback(() => window.clearTimeout(timer.current), []);
  useEffect(() => {
    window.addEventListener("hashchange", hide);
    document.addEventListener("scroll", hide, true);
    return () => {
      window.clearTimeout(timer.current);
      window.removeEventListener("hashchange", hide);
      document.removeEventListener("scroll", hide, true);
    };
  }, [hide]);
  const onMouseOver = useCallback((event: ReactMouseEvent) => {
    const link = (event.target as Element).closest?.("a[data-preview]");
    if (!link || link === target.current) return;
    if (window.matchMedia?.("(hover: none)").matches) return;
    const ref = parseHref(link.getAttribute("href") || "");
    if (ref.kind !== "page") return;
    window.clearTimeout(timer.current);
    target.current = link;
    timer.current = window.setTimeout(() => {
      loadPreview(ref.path, ref.device)
        .then((doc) => {
          if (target.current === link && link.isConnected) {
            setShown({ doc, anchor: link.getBoundingClientRect() });
          }
        })
        .catch(() => {});
    }, PREVIEW_MS);
  }, []);
  const onMouseOut = useCallback((event: ReactMouseEvent) => {
    const link = (event.target as Element).closest?.("a[data-preview]");
    if (link && !link.contains(event.relatedTarget as Node | null)) leave();
  }, [leave]);
  return {
    handlers: { onMouseOver, onMouseOut },
    card: shown ? <PreviewCard doc={shown.doc} anchor={shown.anchor} onEnter={stay} onLeave={leave} /> : null,
  };
}
