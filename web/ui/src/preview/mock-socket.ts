import { roomsFixture } from "./fixtures";
import { chatSnapshot, terminalReplay } from "./workbench-fixtures";

/* Preview WebSockets. The app opens two: the shared event bus
   (/v1/events/ws) and one per terminal pane (/v1/workbench/…/attach). Both
   answer from fixtures here, so a preview page never reaches a running
   daemon. Every other socket, such as Vite's hot reload, stays real. */

interface Frame {
  id: string;
  event: string;
  data?: unknown;
}

/* What a topic sends right after the page subscribes to it. */
export function topicFrames(id: string, topic: string): Frame[] {
  const ready: Frame = { id, event: "ready" };
  if (topic === "rooms") {
    return [ready, { id, event: "rooms", data: { rooms: roomsFixture } }];
  }
  const chat = /^workbench_chat:(.+)$/.exec(topic);
  if (chat) {
    return [ready, { id, event: "chat", data: chatSnapshot(chat[1]!) }];
  }
  return [ready];
}

class PreviewSocket extends EventTarget {
  readyState: number = WebSocket.CONNECTING;
  binaryType: BinaryType = "blob";
  onopen: ((event: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: ((event: Event) => void) | null = null;
  onclose: ((event: CloseEvent) => void) | null = null;

  constructor(private readonly path: string) {
    super();
    window.setTimeout(() => {
      if (this.readyState !== WebSocket.CONNECTING) return;
      this.readyState = WebSocket.OPEN;
      this.onopen?.(new Event("open"));
      const attach = /^\/v1\/workbench\/sessions\/([^/]+)\/attach$/.exec(this.path);
      if (attach) {
        this.deliver(new TextEncoder().encode(terminalReplay(decodeURIComponent(attach[1]!))).buffer);
      }
    }, 0);
  }

  private deliver(data: unknown): void {
    window.setTimeout(() => {
      if (this.readyState === WebSocket.OPEN) this.onmessage?.(new MessageEvent("message", { data }));
    }, 0);
  }

  send(raw: unknown): void {
    /* A terminal takes keys and sizes; nothing runs behind it. */
    if (this.path !== "/v1/events/ws" || typeof raw !== "string") return;
    const frame = JSON.parse(raw) as { op?: string; id?: string; topic?: string };
    if (frame.op !== "sub" || !frame.id || !frame.topic) return;
    for (const reply of topicFrames(frame.id, frame.topic)) this.deliver(JSON.stringify(reply));
  }

  close(): void {
    this.readyState = WebSocket.CLOSED;
  }
}

export function installMockSockets(): void {
  window.WebSocket = new Proxy(window.WebSocket, {
    construct(target, args: ConstructorParameters<typeof WebSocket>) {
      const url = new URL(String(args[0]), window.location.href);
      return url.pathname.startsWith("/v1/")
        ? new PreviewSocket(url.pathname)
        : Reflect.construct(target, args);
    },
  });
}
