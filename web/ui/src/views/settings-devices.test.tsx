import { act, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi, beforeEach } from "vitest";
import { SettingsDevicesPage } from "./settings-devices";
import { PairingDialog } from "../app/pairing-dialog";
import {
  fixtureDevicesState,
  fixtureOlderPeer,
} from "../preview/devices-fixtures";

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    getDevices: vi.fn(),
    getPairing: vi.fn().mockResolvedValue({ requests: [] }),
  };
});

import {
  getDevices,
  getPairing,
  resetDevicesStore,
  startDevicesStore,
} from "../api/devices";

const originalEventSource = globalThis.EventSource;

type FakeListener = (event: MessageEvent) => void;

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, Set<FakeListener>>();

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: FakeListener): void {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  close(): void {}

  emit(type: string, data: unknown): void {
    const event = { data: JSON.stringify(data) } as MessageEvent;
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event);
    }
  }
}

describe("SettingsDevicesPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  afterEach(() => {
    resetDevicesStore();
    globalThis.EventSource = originalEventSource;
  });

  it("renders this laptop and an online linked laptop with Connection select", async () => {
    vi.mocked(getDevices).mockResolvedValue(fixtureDevicesState);
    render(<SettingsDevicesPage />);

    await waitFor(() => {
      expect(screen.getByText("NixOS laptop")).toBeTruthy();
    });
    expect(screen.getByText("This laptop")).toBeTruthy();
    expect(screen.getByText("Online")).toBeTruthy();
    expect(screen.getByText(/4 agents · 2 spaces/)).toBeTruthy();
    // REQ-MDV-096: never show latency or transport path.
    expect(screen.queryByText(/ms\b/)).toBeNull();
    expect(screen.getByLabelText("Connection for NixOS laptop")).toBeTruthy();
  });

  it("shows Older Lana update banner with NixOS command when missing features", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [fixtureOlderPeer],
    });
    render(<SettingsDevicesPage />);

    await waitFor(() => {
      expect(screen.getByText(/Update Lana on NixOS laptop/)).toBeTruthy();
    });
    expect(
      screen.getByText(/nix flake update lana && sudo nixos-rebuild switch/)
    ).toBeTruthy();
  });

  it("shares a single /v1/devices/stream across store, pairing dialog and settings", async () => {
    FakeEventSource.instances = [];
    globalThis.EventSource = FakeEventSource as unknown as typeof EventSource;
    vi.mocked(getDevices).mockResolvedValue(fixtureDevicesState);
    vi.mocked(getPairing).mockResolvedValue({ requests: [] });

    const stop = startDevicesStore();
    try {
      render(
        <>
          <PairingDialog />
          <SettingsDevicesPage />
        </>
      );

      await waitFor(() => {
        expect(screen.getByText("NixOS laptop")).toBeTruthy();
      });

      const streams = FakeEventSource.instances.filter(
        (es) => es.url === "/v1/devices/stream"
      );
      expect(streams).toHaveLength(1);
      const stream = streams[0]!;

      act(() => {
        stream.emit("device/pairing", {
          request: {
            id: "pr_9",
            from_name: "MacBook Pro",
            from_host: "ridhos-macbook-pro.tail3f2a1.ts.net",
            from_login: "nadia@github",
            code: "482913",
            expires_at: new Date(Date.now() + 240_000).toISOString(),
          },
        });
      });
      await waitFor(() => {
        expect(screen.getByText("MacBook Pro wants to link")).toBeTruthy();
      });

      expect(screen.getByText("Online")).toBeTruthy();
      act(() => {
        stream.emit("device/status", {
          id: fixtureDevicesState.peers[0]!.id,
          status: "offline",
        });
      });
      await waitFor(() => {
        expect(screen.queryByText("Online")).toBeNull();
        expect(screen.getByText(/Offline/)).toBeTruthy();
      });
    } finally {
      stop();
    }
  });
});
