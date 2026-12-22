import { describe, expect, it, vi, beforeEach } from "vitest";
import {
  __setDevicesForTest,
  devicePath,
  subscribeDeviceOffline,
} from "./devices";
import { fixtureOfflinePeer, fixtureOnlinePeer } from "../preview/devices-fixtures";

describe("devices API", () => {
  beforeEach(() => {
    __setDevicesForTest([]);
  });

  it("devicePath routes local vs remote through the proxy", () => {
    expect(devicePath(undefined, "/v1/rooms")).toBe("/v1/rooms");
    expect(devicePath(undefined, "rooms")).toBe("/v1/rooms");
    expect(devicePath("d_91be04aa", "/v1/rooms")).toBe(
      "/v1/devices/d_91be04aa/api/rooms"
    );
    expect(devicePath("d_91be04aa", "workbench/sessions")).toBe(
      "/v1/devices/d_91be04aa/api/workbench/sessions"
    );
  });

  it("startDevicesStore re-syncs peers after SSE reconnect and fires offline toast", async () => {
    const { startDevicesStore } = await import("./devices");
    let handlers: import("./devices").DevicesStreamHandlers = {};
    const origES = globalThis.EventSource;
    class FakeES {
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      listeners = new Map<string, (e: MessageEvent) => void>();
      constructor() {
        setTimeout(() => {
          handlers = {
            onOpen: () => this.onopen?.(),
            onError: () => this.onerror?.(),
          };
        }, 0);
      }
      addEventListener(type: string, fn: (e: MessageEvent) => void) {
        this.listeners.set(type, fn);
      }
      close() {}
    }
    globalThis.EventSource = FakeES as unknown as typeof EventSource;
    const fetchSpy = vi.spyOn(globalThis, "fetch")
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
    const unsub = subscribeDeviceOffline(onOffline);
    const stop = startDevicesStore();
    await new Promise((r) => setTimeout(r, 20));
    handlers.onError?.();
    handlers.onOpen?.();
    await new Promise((r) => setTimeout(r, 20));
    stop();
    unsub();
    fetchSpy.mockRestore();
    globalThis.EventSource = origES;

    expect(onOffline).toHaveBeenCalledTimes(1);
    expect(onOffline).toHaveBeenCalledWith(expect.objectContaining({ id: fixtureOfflinePeer.id, status: "offline" }));
  });

  it("fans out stream events to subscribers and isolates throwing handlers", async () => {
    const {
      getOnlineDevicesSnapshot,
      resetDevicesStore,
      startDevicesStore,
      subscribeDeviceEvents,
    } = await import("./devices");
    const origES = globalThis.EventSource;

    class FakeES {
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      listeners = new Map<string, Set<(e: MessageEvent) => void>>();
      constructor(public url: string) {}
      addEventListener(type: string, fn: (e: MessageEvent) => void) {
        let set = this.listeners.get(type);
        if (!set) {
          set = new Set();
          this.listeners.set(type, set);
        }
        set.add(fn);
      }
      close() {}
      emit(type: string, data: unknown) {
        const event = { data: JSON.stringify(data) } as MessageEvent;
        for (const fn of this.listeners.get(type) ?? []) fn(event);
      }
    }
    const instances: FakeES[] = [];
    class TrackingES extends FakeES {
      constructor(url: string) {
        super(url);
        instances.push(this);
      }
    }
    globalThis.EventSource = TrackingES as unknown as typeof EventSource;
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ peers: [fixtureOnlinePeer] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      })
    );

    const seen: string[] = [];
    subscribeDeviceEvents({
      onStatus: () => {
        throw new Error("subscriber failure");
      },
    });
    const unsub = subscribeDeviceEvents({
      onStatus: (ev) => seen.push(`status:${ev.status}`),
      onPairing: (req) => seen.push(`pairing:${req.id}`),
      onPairingClosed: (ev) => seen.push(`closed:${ev.id}`),
    });

    const stop = startDevicesStore();
    await new Promise((r) => setTimeout(r, 20));
    const stream = instances[0]!;
    expect(stream.url).toBe("/v1/devices/stream");

    stream.emit("device/status", { id: fixtureOnlinePeer.id, status: "offline" });
    stream.emit("device/pairing", { request: { id: "pr_9" } });
    stream.emit("device/pairing_closed", { id: "pr_9", reason: "declined" });

    expect(seen).toEqual(["status:offline", "pairing:pr_9", "closed:pr_9"]);
    expect(getOnlineDevicesSnapshot()).toHaveLength(0);

    // Reset closes the stream but keeps subscribers for a later re-login.
    resetDevicesStore();
    const stopAgain = startDevicesStore();
    await new Promise((r) => setTimeout(r, 20));
    instances[instances.length - 1]!.emit("device/status", {
      id: fixtureOnlinePeer.id,
      status: "offline",
    });
    expect(seen).toContain("status:offline");

    stopAgain();
    stop();
    unsub();
    fetchSpy.mockRestore();
    globalThis.EventSource = origES;
  });

  it("clears stale online devices on logout/reset and when re-login fetch fails", async () => {
    const { getOnlineDevicesSnapshot, resetDevicesStore, startDevicesStore } = await import("./devices");
    const origES = globalThis.EventSource;
    class FakeES {
      addEventListener() {}
      close() {}
    }
    globalThis.EventSource = FakeES as unknown as typeof EventSource;

    __setDevicesForTest([fixtureOnlinePeer]);
    expect(getOnlineDevicesSnapshot()).toHaveLength(1);

    resetDevicesStore();
    expect(getOnlineDevicesSnapshot()).toHaveLength(0);

    // Re-seed stale state and simulate initial fetch failure after re-login.
    __setDevicesForTest([fixtureOnlinePeer]);
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockRejectedValueOnce(new Error("network down"));
    const stop = startDevicesStore();
    await new Promise((r) => setTimeout(r, 20));
    stop();
    fetchSpy.mockRestore();
    globalThis.EventSource = origES;

    expect(getOnlineDevicesSnapshot()).toHaveLength(0);
  });
});
