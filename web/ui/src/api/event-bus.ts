import { watchVisibility } from "./visibility";
import type { StreamVisibility } from "./visibility";

/* Single multiplexed WebSocket event bus per browser tab (GET /v1/events/ws).
   Replaces multiple concurrent HTTP/1.1 SSE streams (rooms, workflows, devices,
   workbench, split workbench chat panes, and remote laptop streams) with ONE
   WebSocket so the browser's 6-connection HTTP/1.1 pool is never exhausted. */

export interface TopicSubscriptionHandlers {
  onReady?: () => void;
  onEvent: (event: string, data: unknown) => void;
  onError?: (message?: string) => void;
  onDisconnect?: () => void;
  onResume?: () => void;
}

interface ActiveSub {
  id: string;
  topic: string;
  handlers: TopicSubscriptionHandlers;
  retryTimer: ReturnType<typeof setTimeout> | null;
}

interface IncomingFrame {
  id?: string;
  topic?: string;
  event?: string;
  data?: unknown;
}

const RECONNECT_MS = 1000;
const TOPIC_RETRY_MS = 1500;

let testModeOverride: boolean | null = null;
let nextSubId = 1;
const subs = new Map<string, ActiveSub>();
let ws: WebSocket | null = null;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let visibility: StreamVisibility | null = null;

export function __setSharedEventBusForTest(enabled: boolean | null): void {
  testModeOverride = enabled;
  if (!enabled) {
    resetEventBus();
  }
}

export function isSharedEventBusEnabled(): boolean {
  if (testModeOverride !== null) {
    return testModeOverride;
  }
  if (typeof WebSocket !== "function" || typeof window === "undefined") {
    return false;
  }
  if (import.meta.env?.MODE === "test") {
    return false;
  }
  return true;
}

function wsURL(): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${window.location.host}/v1/events/ws`;
}

function sendJSON(payload: Record<string, unknown>): void {
  if (ws && ws.readyState === WebSocket.OPEN) {
    try {
      ws.send(JSON.stringify(payload));
    } catch {
      /* Socket closed mid-send; reconnect loop handles resubscribe. */
    }
  }
}

function clearReconnectTimer(): void {
  if (reconnectTimer !== null) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
}

function clearSubRetry(sub: ActiveSub): void {
  if (sub.retryTimer !== null) {
    clearTimeout(sub.retryTimer);
    sub.retryTimer = null;
  }
}

function closeSocketOnly(): void {
  clearReconnectTimer();
  const cur = ws;
  ws = null;
  if (cur) {
    cur.onopen = null;
    cur.onmessage = null;
    cur.onerror = null;
    cur.onclose = null;
    try {
      cur.close();
    } catch {
      /* Ignore already closed socket. */
    }
  }
}

function scheduleReconnect(): void {
  if (subs.size === 0 || visibility?.blocked() || reconnectTimer !== null) {
    return;
  }
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    ensureSocket();
  }, RECONNECT_MS);
}

function scheduleTopicRetry(sub: ActiveSub): void {
  if (!subs.has(sub.id) || sub.retryTimer !== null || visibility?.blocked()) {
    return;
  }
  sub.retryTimer = setTimeout(() => {
    sub.retryTimer = null;
    if (!subs.has(sub.id) || visibility?.blocked()) {
      return;
    }
    if (ws && ws.readyState === WebSocket.OPEN) {
      sendJSON({ op: "sub", id: sub.id, topic: sub.topic });
    }
  }, TOPIC_RETRY_MS);
}

function ensureVisibility(): void {
  if (visibility) {
    return;
  }
  visibility = watchVisibility({
    onRelease: () => {
      for (const sub of subs.values()) {
        clearSubRetry(sub);
      }
      closeSocketOnly();
      for (const sub of Array.from(subs.values())) {
        try {
          sub.handlers.onDisconnect?.();
        } catch {
          /* Isolate throwing subscriber. */
        }
      }
    },
    onResume: () => {
      for (const sub of Array.from(subs.values())) {
        try {
          sub.handlers.onResume?.();
        } catch {
          /* Isolate throwing subscriber. */
        }
      }
      if (subs.size > 0) {
        ensureSocket();
      }
    },
  });
}

function teardownIfIdle(): void {
  if (subs.size > 0) {
    return;
  }
  closeSocketOnly();
  if (visibility) {
    visibility.close();
    visibility = null;
  }
}

function ensureSocket(): void {
  if (subs.size === 0 || visibility?.blocked()) {
    return;
  }
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
    return;
  }
  clearReconnectTimer();
  let socket: WebSocket;
  try {
    socket = new WebSocket(wsURL());
  } catch {
    scheduleReconnect();
    return;
  }
  ws = socket;

  socket.onopen = () => {
    if (ws !== socket) return;
    for (const sub of Array.from(subs.values())) {
      clearSubRetry(sub);
      sendJSON({ op: "sub", id: sub.id, topic: sub.topic });
    }
  };

  socket.onmessage = (ev: MessageEvent) => {
    if (ws !== socket) return;
    let frame: IncomingFrame;
    try {
      frame = JSON.parse(String(ev.data)) as IncomingFrame;
    } catch {
      return;
    }
    if (!frame || typeof frame.event !== "string") {
      return;
    }
    if (frame.event === "shutdown" && !frame.id) {
      for (const sub of Array.from(subs.values())) {
        try {
          sub.handlers.onEvent("shutdown", frame.data);
        } catch {
          /* Isolate subscriber error. */
        }
      }
      return;
    }
    const sub = frame.id ? subs.get(frame.id) : undefined;
    if (!sub) {
      return;
    }
    try {
      if (frame.event === "ready") {
        clearSubRetry(sub);
        sub.handlers.onReady?.();
      } else if (frame.event === "error") {
        const msg =
          frame.data && typeof frame.data === "object"
            ? String((frame.data as { message?: string }).message ?? "")
            : "";
        sub.handlers.onError?.(msg);
        scheduleTopicRetry(sub);
      } else {
        sub.handlers.onEvent(frame.event, frame.data);
      }
    } catch {
      /* Isolate subscriber error so other multiplexed topics continue unaffected. */
    }
  };

  socket.onerror = () => {
    /* onclose always follows and triggers reconnect + onDisconnect. */
  };

  socket.onclose = () => {
    if (ws !== socket) return;
    ws = null;
    for (const sub of Array.from(subs.values())) {
      clearSubRetry(sub);
      try {
        sub.handlers.onDisconnect?.();
      } catch {
        /* Isolate subscriber error. */
      }
    }
    scheduleReconnect();
  };
}

/** Subscribe to a server topic over the tab's shared /v1/events/ws socket. */
export function subscribeEventTopic(
  topic: string,
  handlers: TopicSubscriptionHandlers
): () => void {
  const id = String(nextSubId++);
  const sub: ActiveSub = {
    id,
    topic,
    handlers,
    retryTimer: null,
  };
  subs.set(id, sub);
  ensureVisibility();
  if (!visibility?.blocked()) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      sendJSON({ op: "sub", id, topic });
    } else {
      ensureSocket();
    }
  }

  return () => {
    if (!subs.has(id)) {
      return;
    }
    clearSubRetry(sub);
    subs.delete(id);
    if (ws && ws.readyState === WebSocket.OPEN) {
      sendJSON({ op: "unsub", id, topic });
    }
    teardownIfIdle();
  };
}

/** Immediately close the shared WebSocket and clear all pending timers (logout/tests). */
export function resetEventBus(): void {
  for (const sub of subs.values()) {
    clearSubRetry(sub);
  }
  subs.clear();
  closeSocketOnly();
  if (visibility) {
    visibility.close();
    visibility = null;
  }
}
