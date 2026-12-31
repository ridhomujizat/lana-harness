import { useCallback, useEffect, useSyncExternalStore } from "react";
import { errorMessage, isErrorCode } from "../api/client";
import {
  listCodingAgents,
  subscribeCodingAgents,
  type CodingAgentItem,
  type CodingAgentsList,
} from "../api/workbench-agents";

/* Spec 101 API-WBA-004/008: one live list per chat, shared by the tray above
   the message box, the panel, the header button and the ask cards. The server
   pushes the full list on coding_agents:<chat id>; actions refresh it. */

export interface CodingAgentsSnapshot {
  list: CodingAgentsList | null;
  loading: boolean;
  loaded: boolean;
  error: string;
  openId: string | null;
  /* null follows the default: open on desktop, folded on a phone with more
     than three at work. */
  trayOpen: boolean | null;
}

const EMPTY_SNAPSHOT: CodingAgentsSnapshot = {
  list: null,
  loading: false,
  loaded: false,
  error: "",
  openId: null,
  trayOpen: null,
};

interface Entry {
  chatId: string;
  snap: CodingAgentsSnapshot;
  listeners: Set<() => void>;
  refs: number;
  stopEvents: (() => void) | null;
  seq: number;
}

const entries = new Map<string, Entry>();

function emit(entry: Entry): void {
  for (const listener of Array.from(entry.listeners)) {
    listener();
  }
}

function setSnap(entry: Entry, patch: Partial<CodingAgentsSnapshot>): void {
  entry.snap = { ...entry.snap, ...patch };
  emit(entry);
}

function entryOf(chatId: string): Entry {
  let entry = entries.get(chatId);
  if (!entry) {
    entry = {
      chatId,
      snap: EMPTY_SNAPSHOT,
      listeners: new Set(),
      refs: 0,
      stopEvents: null,
      seq: 0,
    };
    entries.set(chatId, entry);
  }
  return entry;
}

async function loadEntry(entry: Entry): Promise<void> {
  const seq = ++entry.seq;
  setSnap(entry, { loading: entry.snap.list === null && !entry.snap.loaded });
  try {
    const list = await listCodingAgents(entry.chatId);
    if (seq !== entry.seq) {
      return;
    }
    setSnap(entry, { list, loading: false, loaded: true, error: "" });
  } catch (failure: unknown) {
    if (seq !== entry.seq) {
      return;
    }
    /* An unknown chat has no coding agents; the list stays hidden. */
    if (isErrorCode(failure, "not_found")) {
      setSnap(entry, { list: null, loading: false, loaded: true, error: "" });
      return;
    }
    setSnap(entry, {
      loading: false,
      loaded: true,
      error: entry.snap.list ? errorMessage(failure) : "",
    });
  }
}

function startEntry(entry: Entry): void {
  setSnap(entry, { loading: entry.snap.list === null && !entry.snap.loaded });
  void loadEntry(entry);
  if (!entry.stopEvents) {
    entry.stopEvents = subscribeCodingAgents(
      entry.chatId,
      (list) => {
        entry.seq += 1;
        setSnap(entry, { list, loading: false, loaded: true, error: "" });
      },
      () => {
        /* The next reconnect sends the current list; nothing to show. */
      }
    );
  }
}

function stopEntry(entry: Entry): void {
  entry.stopEvents?.();
  entry.stopEvents = null;
}

function retainChat(chatId: string): void {
  if (!chatId) {
    return;
  }
  const entry = entryOf(chatId);
  entry.refs += 1;
  if (entry.refs === 1) {
    startEntry(entry);
  }
}

function releaseChat(chatId: string): void {
  if (!chatId) {
    return;
  }
  const entry = entries.get(chatId);
  if (!entry) {
    return;
  }
  entry.refs -= 1;
  if (entry.refs <= 0) {
    entry.refs = 0;
    stopEntry(entry);
    /* Leaving the chat closes its panel; coming back starts from the list. */
    entry.snap = { ...entry.snap, openId: null };
  }
}

function subscribeChat(chatId: string, listener: () => void): () => void {
  if (!chatId) {
    return () => {};
  }
  const entry = entryOf(chatId);
  entry.listeners.add(listener);
  return () => {
    entry.listeners.delete(listener);
  };
}

function snapshotOf(chatId: string): CodingAgentsSnapshot {
  if (!chatId) {
    return EMPTY_SNAPSHOT;
  }
  return entryOf(chatId).snap;
}

export function refreshCodingAgents(chatId: string): void {
  if (!chatId) {
    return;
  }
  void loadEntry(entryOf(chatId));
}

/* A stop, resume or answer answers with the new item; the live list follows. */
export function replaceCodingAgent(chatId: string, item: CodingAgentItem): void {
  if (!chatId) {
    return;
  }
  const entry = entryOf(chatId);
  const list = entry.snap.list;
  if (!list) {
    return;
  }
  entry.seq += 1;
  const items = list.items.some((existing) => existing.id === item.id)
    ? list.items.map((existing) => (existing.id === item.id ? item : existing))
    : [...list.items, item];
  setSnap(entry, { list: { ...list, items } });
}

export function openCodingAgent(chatId: string, agentId: string): void {
  if (!chatId || !agentId) {
    return;
  }
  setSnap(entryOf(chatId), { openId: agentId });
}

export function closeCodingAgent(chatId: string): void {
  if (!chatId) {
    return;
  }
  setSnap(entryOf(chatId), { openId: null });
}

export function setCodingAgentTrayOpen(chatId: string, open: boolean | null): void {
  if (!chatId) {
    return;
  }
  setSnap(entryOf(chatId), { trayOpen: open });
}

export function useCodingAgents(chatId: string): CodingAgentsSnapshot {
  const snapshot = useSyncExternalStore(
    useCallback((listener: () => void) => subscribeChat(chatId, listener), [chatId]),
    useCallback(() => snapshotOf(chatId), [chatId]),
    () => EMPTY_SNAPSHOT
  );
  useEffect(() => {
    if (!chatId) {
      return undefined;
    }
    retainChat(chatId);
    return () => releaseChat(chatId);
  }, [chatId]);
  return snapshot;
}

/* Tests only: drop every cached list and subscription. */
export function resetCodingAgentsStore(): void {
  for (const entry of entries.values()) {
    stopEntry(entry);
    entry.listeners.clear();
  }
  entries.clear();
}
