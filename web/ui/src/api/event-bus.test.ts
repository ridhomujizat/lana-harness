import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  __setSharedEventBusForTest,
  resetEventBus,
} from "./event-bus";
import {
  getOnlineDevicesSnapshot,
  resetDevicesStore,
  startDevicesStore,
  subscribeDeviceEvents,
  subscribeDeviceOffline,
} from "./devices";
import { fixtureOfflinePeer, fixtureOnlinePeer } from "../preview/devices-fixtures";
import { openRoomsStream } from "./rooms";
import { HIDDEN_RELEASE_MS } from "./visibility";
import { subscribeWorkbench } from "./workbench";
import { subscribeChat } from "./workbench-chat";
import { openWorkflowStream } from "./workflows";

class FakeWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  readonly url: string;
  readyState = FakeWebSocket.CONNECTING;
  sent: Array<{ op: string; id: string; topic?: string }> = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  open(): void {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
  }

  send(raw: string): void {
    this.sent.push(JSON.parse(raw) as { op: string; id: string; topic?: string });
  }

  receive(frame: Record<string, unknown>): void {
    this.onmessage?.({ data: JSON.stringify(frame) } as MessageEvent);
  }

  close(): void {
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.();
  }
}

function setVisibility(state: "visible" | "hidden"): void {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => state,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}

describe("shared multiplexed /v1/events/ws bus", () => {
  const origWS = globalThis.WebSocket;
  const origES = globalThis.EventSource;
  let fetchSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    vi.useFakeTimers();
    FakeWebSocket.instances = [];
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
    globalThis.EventSource = vi.fn(() => {
      throw new Error("EventSource must not be opened when shared WS bus is active");
    }) as unknown as typeof EventSource;
    fetchSpy = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ peers: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      })
    );
    setVisibility("visible");
    __setSharedEventBusForTest(true);
  });

  afterEach(() => {
    resetDevicesStore();
    resetEventBus();
    __setSharedEventBusForTest(null);
    globalThis.WebSocket = origWS;
    globalThis.EventSource = origES;
    fetchSpy.mockRestore();
    vi.useRealTimers();
    setVisibility("visible");
  });

  it("multiplexes rooms, workflows, devices, workbench, 2 split chat panes, and remote streams over ONE WebSocket", () => {
    const onRooms = vi.fn();
    const onRemoteRooms = vi.fn();
    const onWorkflow = vi.fn();
    const onWorkbench = vi.fn();
    const onRemoteWorkbench = vi.fn();
    const onChat1 = vi.fn();
    const onChat2 = vi.fn();
    const onDeviceStatus = vi.fn();

    const stopDevices = startDevicesStore();
    const unsubDevEv = subscribeDeviceEvents({ onStatus: onDeviceStatus });
    const rooms = openRoomsStream({ onRooms, onRoom: vi.fn() });
    const remoteRooms = openRoomsStream({
      device: "d_nix001",
      onRooms: onRemoteRooms,
      onRoom: vi.fn(),
    });
    const workflows = openWorkflowStream(onWorkflow);
    const stopWb = subscribeWorkbench(onWorkbench);
    const stopRemoteWb = subscribeWorkbench(onRemoteWorkbench, undefined, "d_nix001");
    const stopChat1 = subscribeChat("s_pane_1", onChat1);
    const stopChat2 = subscribeChat("s_pane_2", onChat2);

    // Only ONE WebSocket connection is opened for all 8 subscriptions, and ZERO SSE EventSources.
    expect(FakeWebSocket.instances).toHaveLength(1);
    const sock = FakeWebSocket.instances[0]!;
    expect(sock.url).toMatch(/\/v1\/events\/ws$/);

    sock.open();
    const subTopics = sock.sent
      .filter((m) => m.op === "sub")
      .map((m) => m.topic);
    expect(subTopics).toEqual([
      "devices",
      "rooms",
      "remote_rooms:d_nix001",
      "workflows",
      "workbench",
      "remote_workbench:d_nix001",
      "workbench_chat:s_pane_1",
      "workbench_chat:s_pane_2",
    ]);

    const idFor = (topic: string) =>
      sock.sent.find((m) => m.op === "sub" && m.topic === topic)!.id;

    // Fan-out each topic cleanly without cross-talk.
    sock.receive({ id: idFor("rooms"), topic: "rooms", event: "rooms", data: { rooms: [{ name: "lana" }] } });
    sock.receive({ id: idFor("remote_rooms:d_nix001"), topic: "remote_rooms:d_nix001", event: "rooms", data: { rooms: [{ name: "dana" }] } });
    sock.receive({ id: idFor("workflows"), topic: "workflows", event: "changed", data: { workflow_id: "wf_1" } });
    sock.receive({ id: idFor("workbench"), topic: "workbench", event: "session.updated", data: { id: "s_pane_1" } });
    sock.receive({ id: idFor("remote_workbench:d_nix001"), topic: "remote_workbench:d_nix001", event: "session.created", data: { id: "s_rem_1" } });
    sock.receive({ id: idFor("workbench_chat:s_pane_1"), topic: "workbench_chat:s_pane_1", event: "chat", data: { available: true, agent: "claude", reset: true, items: [] } });
    sock.receive({ id: idFor("workbench_chat:s_pane_2"), topic: "workbench_chat:s_pane_2", event: "chat", data: { available: true, agent: "claude", reset: true, items: [] } });
    sock.receive({ id: idFor("devices"), topic: "devices", event: "device/status", data: { id: "d_nix001", status: "online" } });

    expect(onRooms).toHaveBeenCalledTimes(1);
    expect(onRemoteRooms).toHaveBeenCalledTimes(1);
    expect(onWorkflow).toHaveBeenCalledWith({ workflow_id: "wf_1" });
    expect(onWorkbench).toHaveBeenCalledWith(expect.objectContaining({ type: "session.updated" }));
    expect(onRemoteWorkbench).toHaveBeenCalledWith(expect.objectContaining({ type: "session.created" }));
    expect(onChat1).toHaveBeenCalledTimes(1);
    expect(onChat2).toHaveBeenCalledTimes(1);
    expect(onDeviceStatus).toHaveBeenCalledWith(expect.objectContaining({ id: "d_nix001", status: "online" }));

    // Unsubscribing closes the socket only once the last subscriber leaves.
    stopChat1();
    stopChat2();
    stopRemoteWb();
    stopWb();
    workflows.close();
    remoteRooms.close();
    rooms.close();
    unsubDevEv();
    expect(sock.readyState).toBe(FakeWebSocket.OPEN);

    stopDevices();
    expect(sock.readyState).toBe(FakeWebSocket.CLOSED);
  });

  it("releases the shared WebSocket after 15s hidden and resubscribes on visible", async () => {
    const onWorkflow = vi.fn();
    const workflows = openWorkflowStream(onWorkflow);
    const stopChat = subscribeChat("s_1", vi.fn());

    expect(FakeWebSocket.instances).toHaveLength(1);
    const first = FakeWebSocket.instances[0]!;
    first.open();

    setVisibility("hidden");
    await vi.advanceTimersByTimeAsync(HIDDEN_RELEASE_MS);
    expect(first.readyState).toBe(FakeWebSocket.CLOSED);
    expect(FakeWebSocket.instances).toHaveLength(1);

    setVisibility("visible");
    await vi.advanceTimersByTimeAsync(0);
    expect(onWorkflow).toHaveBeenCalledWith({ workflow_id: "", refresh: true });
    expect(FakeWebSocket.instances).toHaveLength(2);
    const second = FakeWebSocket.instances[1]!;
    second.open();
    expect(second.sent.map((m) => m.topic)).toEqual(["workflows", "workbench_chat:s_1"]);

    stopChat();
    workflows.close();
  });

  it("re-syncs devices after tab hidden release so missed offline status is never stale", async () => {
    fetchSpy
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ peers: [fixtureOnlinePeer] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ peers: [fixtureOfflinePeer] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      );

    const onOffline = vi.fn();
    const unsubOffline = subscribeDeviceOffline(onOffline);
    const stop = startDevicesStore();
    await vi.advanceTimersByTimeAsync(0);
    expect(getOnlineDevicesSnapshot()).toHaveLength(1);

    const first = FakeWebSocket.instances[0]!;
    first.open();
    const firstId = first.sent.find((m) => m.op === "sub" && m.topic === "devices")!.id;
    first.receive({ id: firstId, topic: "devices", event: "ready", data: {} });

    // Hide tab for 15s: shared WS releases and notifies devices store.
    setVisibility("hidden");
    await vi.advanceTimersByTimeAsync(HIDDEN_RELEASE_MS);
    expect(first.readyState).toBe(FakeWebSocket.CLOSED);

    // Return to tab: WS reconnects, sends ready, and devices store re-syncs from /v1/devices.
    setVisibility("visible");
    await vi.advanceTimersByTimeAsync(0);
    const second = FakeWebSocket.instances[1]!;
    second.open();
    const secondId = second.sent.find((m) => m.op === "sub" && m.topic === "devices")!.id;
    second.receive({ id: secondId, topic: "devices", event: "ready", data: {} });
    await vi.advanceTimersByTimeAsync(0);

    expect(getOnlineDevicesSnapshot()).toHaveLength(0);
    expect(onOffline).toHaveBeenCalledTimes(1);
    expect(onOffline).toHaveBeenCalledWith(
      expect.objectContaining({ id: fixtureOfflinePeer.id, status: "offline" })
    );

    stop();
    unsubOffline();
  });
});
