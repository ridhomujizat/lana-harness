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
