import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";

import type { WorkbenchSession } from "../api/workbench";
import { dropChatCache } from "./workbench-chat-cache";
import { chatSupport, usePaneView, type PaneView } from "./workbench-chat-view";
import { useWbDevice, wbKey } from "./workbench-device";

/* An agent pane is a login shell first: the agent's line is typed into it and
   the core sees the agent one to three seconds later. The chat view must not
   wait for that, or the pane shows a terminal and then jumps to the chat. This
   store knows which agent a pane is about to run, so the chat opens at once. */

export interface Starting {
  agent: string;
  /* The agent continues a conversation (restore, account switch). */
  resume: boolean;
}

/* How long a pane is given to start its agent; after that it falls back to the
   terminal, which shows what went wrong. */
export const BOOT_MS = 20_000;

interface Mark extends Starting {
  until: number;
  /* The pane was seen without an agent since the mark: an account switch is
     marked while the old agent still runs, and only the next one ends it. */
  bare: boolean;
}

const marks = new Map<string, Mark>();
/* Panes that ran an agent on this page: a shell there now means it was quit. */
const ran = new Set<string>();
/* The name of the conversation a pane resumes. The core stops reporting it when
   the resume is typed, and the agent writes its own title seconds later. */
const titles = new Map<string, { agent: string; title: string; until: number }>();
const listeners = new Set<() => void>();
let version = 0;

function emit(): void {
  version++;
  for (const l of listeners) l();
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/* The UI just asked for an agent in this pane. */
export function markAgentStarting(key: string, agent: string, resume = false): void {
  if (chatSupport(agent) !== "yes") return;
  marks.set(key, { agent, resume, until: Date.now() + BOOT_MS, bare: false });
  emit();
}

export function clearAgentStarting(key: string): void {
  if (marks.delete(key)) emit();
}

function restoredUntil(session: WorkbenchSession, key: string): number {
  if (!session.resumed_agent || !session.restored || ran.has(key)) return 0;
  const at = Date.parse(session.restored);
  return Number.isNaN(at) ? 0 : at + BOOT_MS;
}

/* The agent a pane is about to run, or null: its lazy resume is pending or was
   just typed, or the UI started it. */
export function startingAgent(session: WorkbenchSession | undefined, key: string, now = Date.now()): Starting | null {
  if (!session || session.agent || session.state === "exited") return null;
  let found: Starting | null = null;
  const mark = marks.get(key);
  if (session.resume_pending && session.resumed_agent) found = { agent: session.resumed_agent, resume: true };
  else if (mark && now < mark.until) found = { agent: mark.agent, resume: mark.resume };
  else if (now < restoredUntil(session, key)) found = { agent: session.resumed_agent!, resume: true };
  return found && chatSupport(found.agent) === "yes" ? found : null;
}

/* Follows a pane on screen, so a mark ends when its agent has started. */
export function noteSession(session: WorkbenchSession | undefined, key: string): void {
  if (!session) return;
  const mark = marks.get(key);
  if (session.state === "exited") {
    marks.delete(key);
    return;
  }
  if (session.agent) {
    ran.add(key);
    if (mark?.bare) marks.delete(key);
    return;
  }
  if (session.resume_pending && session.resumed_agent) {
    /* The time counts from the moment the pane stops waiting. */
    marks.set(key, { agent: session.resumed_agent, resume: true, until: Date.now() + BOOT_MS, bare: true });
    if (session.agent_title) titles.set(key, { agent: session.resumed_agent, title: session.agent_title, until: Date.now() + 2 * BOOT_MS });
    return;
  }
  if (mark) mark.bare = true;
  /* The agent was quit: the next one here is another conversation. */
  if (!startingAgent(session, key)) dropChatCache(key);
}

export function resetStarting(): void {
  marks.clear();
  titles.clear();
  ran.clear();
}

/* A pane shown as the agent it is about to run, under the name of the
   conversation it resumes. */
export function withStarting(session: WorkbenchSession, key: string): WorkbenchSession {
  if (session.resume_pending) return session;
  const agent = session.agent || startingAgent(session, key)?.agent;
  if (!agent) return session;
  const held = titles.get(key);
  const title = session.agent_title || (held && held.agent === agent && Date.now() < held.until ? held.title : "");
  if (session.agent && title === (session.agent_title || "")) return session;
  return { ...session, agent_title: title || undefined, starting_agent: session.agent ? undefined : agent };
}

/* Changes when a pane starts to wait for its agent, or stops. */
export function useStartingVersion(): number {
  return useSyncExternalStore(
    subscribe,
    () => version,
    () => 0,
  );
}

export function useStartingAgent(session: WorkbenchSession | undefined, key: string): Starting | null {
  const id = useSyncExternalStore(
    subscribe,
    () => {
      const s = startingAgent(session, key);
      return s ? (s.resume ? "resume:" : "new:") + s.agent : "";
    },
    () => "",
  );
  useEffect(() => noteSession(session, key), [session, key, id]);
  const pending = Boolean(session?.resume_pending);
  /* Nothing else re-renders the pane when the time is up. */
  useEffect(() => {
    if (!id || pending) return;
    const t = window.setInterval(emit, 1000);
    return () => window.clearInterval(t);
  }, [id, pending]);
  return useMemo(() => {
    if (!id) return null;
    const at = id.indexOf(":");
    return { agent: id.slice(at + 1), resume: id.startsWith("resume:") };
  }, [id]);
}

/* The longest a terminal stays in front of a chat that is still loading. */
export const REVEAL_MS = 800;

export interface PaneChat {
  view: PaneView;
  support: "yes" | "no" | "none";
  starting: Starting | null;
  /* The chat loads behind the terminal the owner is looking at. */
  waiting: boolean;
  /* It just took the terminal's place, and fades in. */
  revealed: boolean;
  onReady: () => void;
}

/* What a pane shows. A chat that takes the place of a terminal on screen (the
   owner typed `claude`, or pressed the view button) loads behind it and fades
   in once it has content; in every other case it is there from the first
   frame. */
export function usePaneChat(id: string, session: WorkbenchSession | undefined, phone: boolean): PaneChat {
  const key = wbKey(id, useWbDevice());
  const starting = useStartingAgent(session, key);
  const stored = usePaneView(id, phone);
  const support = chatSupport(session?.agent || starting?.agent);
  const view: PaneView = support === "yes" ? stored : "terminal";
  const pane = session ? key : "";
  const [shown, setShown] = useState<{ pane: string; view: PaneView; step: "" | "waiting" | "revealed" }>({ pane, view, step: "" });
  if (shown.pane !== pane || shown.view !== view) {
    const swap = shown.pane === pane && view === "chat" && !starting;
    setShown({ pane, view, step: swap ? "waiting" : "" });
  }
  const waiting = shown.step === "waiting";
  const onReady = useCallback(() => setShown((s) => (s.step === "waiting" ? { ...s, step: "revealed" } : s)), []);
  useEffect(() => {
    if (!waiting) return;
    const t = window.setTimeout(onReady, REVEAL_MS);
    return () => window.clearTimeout(t);
  }, [waiting, onReady]);
  return { view, support, starting, waiting, revealed: shown.step === "revealed", onReady };
}
