import { errorMessage } from "../api/client";
import { emitGitRootEvent } from "../api/workbench-git";
import {
  getWorkbenchLayout,
  listWorkbenchSessions,
  putWorkbenchLayout,
  subscribeWorkbench,
  type WorkbenchSession,
} from "../api/workbench";
import {
  SPACE_COLORS,
  addSpace,
  emptyLayout,
  focusAfterClose,
  focusPane,
  folderName,
  forgetFocus,
  locate,
  mergeRemote,
  noteFocus,
  parseLayout,
  removeSession,
  tabSessions,
  type WbLayout,
  type WbTab,
} from "./workbench-model";
import { prune as pruneTermCache } from "./workbench-term-cache";

/* Spec 95 REQ-MDV-030..033: one Workbench store per laptop. This laptop's and
   every linked one's hold the same state and take the same actions, so the
   page never has to know which one it shows: an action goes to the store it
   was made on, also when the owner has since switched to another laptop. */

export type Sessions = Record<string, WorkbenchSession>;

export interface StoreState {
  layout: WbLayout;
  sessions: Sessions;
  /* The first load ended (with or without an answer). */
  loaded: boolean;
  error: string;
}

const EMPTY_STATE: StoreState = { layout: emptyLayout(), sessions: {}, loaded: false, error: "" };
const SAVE_DELAY_MS = 250;
const RELOAD_MS = 4000;
/* How long a new terminal of a linked laptop may wait for its place: whoever
   started it puts it in the layout a moment after the session appears. */
const PLACE_MS = 1500;

export type SessionChange = (before: WorkbenchSession | undefined, after: WorkbenchSession | undefined, id: string, store: WorkbenchStore) => void;

function placedIn(layout: WbLayout): Set<string> {
  return new Set(layout.spaces.flatMap((s) => s.tabs.flatMap(tabSessions)));
}

/* A linked laptop's terminals that are in no space (started from its CLI, say)
   show in a space of their folder; nobody may be there to adopt them. They
   are written to its layout only with the owner's next change there. */
export function withUnplaced(doc: WbLayout, sessions: Sessions, hidden: ReadonlySet<string>): WbLayout {
  const placed = placedIn(doc);
  const loose = Object.values(sessions).filter((s) => s.state !== "exited" && !placed.has(s.id) && !hidden.has(s.id));
  if (!loose.length) return doc;
  const spaces = [...doc.spaces];
  for (const s of loose) {
    const dir = s.work_dir || s.cwd || s.dir || "";
    const tab: WbTab = { id: "rt_" + s.id, root: { type: "pane", session: s.id }, focus: s.id };
    const at = spaces.findIndex((sp) => sp.id === "rs_" + dir || (sp.dir || "") === dir);
    const own = spaces[at];
    if (own) spaces[at] = { ...own, tabs: [...own.tabs, tab], activeTab: own.activeTab ?? tab.id };
    else {
      spaces.push({
        id: "rs_" + dir,
        name: folderName(dir) || "~",
        auto: true,
        dir,
        color: SPACE_COLORS[spaces.length % SPACE_COLORS.length] ?? "#5B7BE0",
        tabs: [tab],
        activeTab: tab.id,
      });
    }
  }
  const activeSpace = spaces.some((sp) => sp.id === doc.activeSpace) ? doc.activeSpace : spaces[0]?.id;
  return { ...doc, spaces, activeSpace };
}

/* A terminal that got a place of its own goes out of the tab withUnplaced had
   given it, and out of the space made for that tab. */
export function dropDoubles(layout: WbLayout): WbLayout {
  const count = new Map<string, number>();
  for (const sp of layout.spaces) for (const id of sp.tabs.flatMap(tabSessions)) count.set(id, (count.get(id) ?? 0) + 1);
  const isDouble = (t: WbTab) => t.id.startsWith("rt_") && tabSessions(t).length === 1 && (count.get(t.id.slice(3)) ?? 0) > 1;
  if (!layout.spaces.some((sp) => sp.tabs.some(isDouble))) return layout;
  const spaces = layout.spaces
    .map((sp) => {
      const tabs = sp.tabs.filter((t) => !isDouble(t));
      if (tabs.length === sp.tabs.length) return sp;
      return { ...sp, tabs, activeTab: tabs.some((t) => t.id === sp.activeTab) ? sp.activeTab : tabs[0]?.id };
    })
    .filter((sp) => sp.tabs.length || !sp.id.startsWith("rs_"));
  return { ...layout, spaces, activeSpace: spaces.some((sp) => sp.id === layout.activeSpace) ? layout.activeSpace : spaces[0]?.id };
}

export class WorkbenchStore {
  state: StoreState = EMPTY_STATE;
  /* When each session started working, as this page saw it. */
  readonly workingSince = new Map<string, number>();
  /* Every session this page has seen in the layout: a closed one is never
     placed again, even while its kill is in flight. */
  readonly everPlaced = new Set<string>();
  /* New sessions of a linked laptop that may still get their place. */
  private fresh = new Map<string, ReturnType<typeof setTimeout>>();
  /* Panes fading out; the focus never goes back to one of them. */
  private closing: ReadonlySet<string> = new Set();

  private doc: WbLayout = emptyLayout();
  /* True while both the layout and the sessions were read from the laptop.
     Until then nothing is saved: it would overwrite a layout never seen. */
  private ready = false;
  private running = false;
  private saved = "";
  /* Layout changes made here, and how many of them the server has. */
  private edits = 0;
  private savedEdits = 0;
  private saveTimer: ReturnType<typeof setTimeout> | undefined;
  private reloadTimer: ReturnType<typeof setTimeout> | undefined;
  private stopStream: (() => void) | null = null;
  private run = 0;
  /* Spec 61 REQ-WP-022: the panes each tab had in focus, newest last. */
  private focusHistory = new Map<string, string[]>();
  private lastFocus = new Map<string, string>();

  constructor(
    readonly device: string | undefined,
    private readonly notify: () => void,
    private readonly onSession: SessionChange
  ) {}

  private set(patch: Partial<StoreState>): void {
    this.state = { ...this.state, ...patch };
    this.notify();
  }

  private show(doc: WbLayout, sessions: Sessions = this.state.sessions, rest: Partial<StoreState> = {}): void {
    this.doc = doc;
    for (const id of placedIn(doc)) this.everPlaced.add(id);
    const layout = this.device ? withUnplaced(doc, sessions, new Set([...this.everPlaced, ...this.fresh.keys()])) : doc;
    for (const sp of layout.spaces) {
      for (const t of sp.tabs) {
        if (!t.focus || this.lastFocus.get(t.id) === t.focus) continue;
        this.lastFocus.set(t.id, t.focus);
        this.focusHistory.set(t.id, noteFocus(this.focusHistory.get(t.id) ?? [], t.focus));
      }
    }
    /* Spec 55: a terminal stays alive only while its session is in the layout. */
    pruneTermCache(placedIn(layout), this.device);
    this.set({ ...rest, layout, sessions });
  }

  setClosing(ids: ReadonlySet<string>): void {
    this.closing = ids;
  }

  setError(error: string): void {
    this.set({ error });
  }

  /* False while a linked laptop is offline or was not read yet. */
  get writable(): boolean {
    return !this.device || (this.running && this.ready);
  }

  update(fn: (l: WbLayout) => WbLayout): void {
    if (!this.writable) return;
    for (const id of placedIn(this.state.layout)) this.everPlaced.add(id);
    const next = fn(this.state.layout);
    this.show(this.device ? dropDoubles(next) : next);
    this.save();
  }

  private save(): void {
    clearTimeout(this.saveTimer);
    const edits = ++this.edits;
    const done = () => {
      this.savedEdits = edits;
    };
    this.saveTimer = setTimeout(() => {
      const doc = this.doc;
      const json = JSON.stringify(doc);
      if (json === this.saved || !this.writable) return done();
      this.saved = json;
      putWorkbenchLayout(doc, this.device)
        .catch((err) => this.setError(errorMessage(err)))
        .finally(done);
    }, SAVE_DELAY_MS);
  }

  putSession(s: WorkbenchSession): void {
    this.show(this.doc, { ...this.state.sessions, [s.id]: s });
  }

  forget(id: string): void {
    for (const [tabId, ids] of this.focusHistory) {
      const kept = forgetFocus(ids, id);
      if (kept.length) this.focusHistory.set(tabId, kept);
      else this.focusHistory.delete(tabId);
    }
  }

  forgetTab(tabId: string): void {
    this.focusHistory.delete(tabId);
    this.lastFocus.delete(tabId);
  }

  /* Spec 61 REQ-WP-022: moves the focus off a pane that goes away to the pane
     the user used before it. */
  leaveFocus(layout: WbLayout, id: string): WbLayout {
    const where = locate(layout, id);
    if (!where || where.tab.focus !== id) return layout;
    const next = focusAfterClose(this.focusHistory.get(where.tab.id) ?? [], tabSessions(where.tab), id, id, this.closing);
    return next && next !== id ? focusPane(layout, where.space.id, where.tab.id, next) : layout;
  }

  load = async (): Promise<void> => {
    const run = this.run;
    const { edits, savedEdits } = this;
    clearTimeout(this.reloadTimer);
    try {
      const [list, raw] = await Promise.all([listWorkbenchSessions(this.device), getWorkbenchLayout(this.device)]);
      if (run !== this.run) return;
      if (!this.device && this.state.loaded && (this.edits !== edits || savedEdits !== edits)) {
        /* This answer may be older than a change made here: read again once
           that change is saved, or it would be lost. */
        this.reloadTimer = setTimeout(() => void this.load(), RELOAD_MS);
        return;
      }
      const map: Sessions = {};
      for (const s of list.sessions || []) map[s.id] = s;
      let next = parseLayout(raw);
      this.saved = JSON.stringify(next);
      /* Drop panes whose session no longer exists in the core. */
      for (const id of placedIn(next)) if (!map[id]) next = removeSession(next, id);
      this.ready = true;
      if (this.device) {
        /* Opening a linked laptop changes nothing there; what this page had
           selected stays selected after a reconnect. */
        this.show(this.state.loaded ? mergeRemote(this.state.layout, next) : next, map, { loaded: true, error: "" });
        return;
      }
      if (!next.spaces.length) next = addSpace(next, "~", "");
      this.show(next, map, { loaded: true, error: "" });
      this.save();
    } catch (err) {
      if (run !== this.run) return;
      this.set({ loaded: true, error: errorMessage(err) });
      if (this.device) this.reloadTimer = setTimeout(() => void this.load(), RELOAD_MS);
    }
  };

  start(): void {
    if (this.running) return;
    this.running = true;
    void this.load();
    this.stopStream = subscribeWorkbench(
      (event) => {
        if (event.type === "git.root") {
          /* Spec 70 REQ-WM-083: the panel's root view listens on this hub. */
          emitGitRootEvent({ root: event.root, etag: event.etag, repos: event.repos, device: this.device });
          return;
        }
        if (event.type === "layout.changed") {
          const json = JSON.stringify(event.layout);
          if (json === this.saved) return;
          this.saved = json;
          this.show(mergeRemote(this.state.layout, parseLayout(event.layout)));
          return;
        }
        const id = event.session.id;
        const before = this.state.sessions[id];
        if (event.type === "session.removed") {
          const sessions = { ...this.state.sessions };
          delete sessions[id];
          const where = locate(this.doc, id);
          this.show(where ? removeSession(this.leaveFocus(this.doc, id), id) : this.doc, sessions);
          if (where && !this.device) this.save();
          this.forget(id);
          this.workingSince.delete(id);
          this.onSession(before, undefined, id, this);
          return;
        }
        const after = event.session;
        if (this.device && !before && !this.fresh.has(id)) {
          this.fresh.set(
            id,
            setTimeout(() => {
              this.fresh.delete(id);
              if (this.running) this.show(this.doc);
            }, PLACE_MS)
          );
        }
        if (after.state !== "working") this.workingSince.delete(id);
        else if (before && before.state !== "working") this.workingSince.set(id, Date.now());
        this.onSession(before, after, id, this);
        this.putSession(after);
      },
      () => void this.load(),
      this.device
    );
  }

  stop(): void {
    this.run += 1;
    this.running = false;
    this.ready = false;
    clearTimeout(this.saveTimer);
    clearTimeout(this.reloadTimer);
    for (const timer of this.fresh.values()) clearTimeout(timer);
    this.fresh.clear();
    this.stopStream?.();
    this.stopStream = null;
    /* The panes attach again when the laptop is back. */
    if (this.device) pruneTermCache(new Set(), this.device);
  }
}

export interface HubSnapshot {
  local: StoreState;
  remotes: Record<string, StoreState>;
}

/* The stores of the page: this laptop's, and one per linked laptop. */
export class WorkbenchHub {
  readonly local: WorkbenchStore;
  private onSession: SessionChange = () => {};
  private remotes = new Map<string, WorkbenchStore>();
  private listeners = new Set<() => void>();
  private snap: HubSnapshot;

  constructor() {
    this.local = this.make(undefined);
    this.snap = { local: this.local.state, remotes: {} };
  }

  private make(device: string | undefined): WorkbenchStore {
    return new WorkbenchStore(device, this.changed, (...args) => this.onSession(...args));
  }

  private changed = (): void => {
    const remotes: Record<string, StoreState> = {};
    for (const [id, store] of this.remotes) remotes[id] = store.state;
    this.snap = { local: this.local.state, remotes };
    for (const fn of this.listeners) fn();
  };

  /* Who hears about session changes, on every laptop. */
  listen(fn: SessionChange): void {
    this.onSession = fn;
  }

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };

  snapshot = (): HubSnapshot => this.snap;

  store(device: string | undefined): WorkbenchStore {
    if (!device) return this.local;
    let store = this.remotes.get(device);
    if (!store) {
      store = this.make(device);
      this.remotes.set(device, store);
    }
    return store;
  }

  /* Runs the stores of the linked laptops that are online, stops the others. */
  sync(online: string[]): void {
    for (const [id, store] of this.remotes) if (!online.includes(id)) store.stop();
    for (const id of online) this.store(id).start();
  }
}

export function storeState(snap: HubSnapshot, device: string | undefined): StoreState {
  return device ? (snap.remotes[device] ?? EMPTY_STATE) : snap.local;
}
