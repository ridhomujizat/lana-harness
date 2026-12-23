import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SettingsDevicesPage } from "./settings-devices";
import { PairingDialog } from "../app/pairing-dialog";
import {
  fixtureDevicesState,
  fixtureLANPeer,
  fixtureOfflinePeer,
  fixtureOlderPeer,
  fixtureOnlinePeer,
} from "../preview/devices-fixtures";

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    getDevices: vi.fn(),
    getPairing: vi.fn().mockResolvedValue({ requests: [] }),
    connectDevice: vi.fn(),
    disconnectDevice: vi.fn(),
    setLANPairing: vi.fn(),
    startLink: vi.fn(),
    sendLinkCode: vi.fn(),
    updateDeviceAddress: vi.fn(),
    unlinkDevice: vi.fn(),
  };
});

/* Its own test covers the sync panel; here only whether the page shows it. */
vi.mock("../api/memory-sync", async (orig) => ({
  ...await orig<typeof import("../api/memory-sync")>(),
  getMemorySync: vi.fn().mockResolvedValue({
    enabled: true, self: { id: "d_7f3a9c2e", name: "MacBook Pro" }, devices: [], projects: [],
  }),
}));

import { getMemorySync } from "../api/memory-sync";
import {
  connectDevice,
  disconnectDevice,
  getDevices,
  getPairing,
  resetDevicesStore,
  setLANPairing,
  startDevicesStore,
  startLink,
  updateDeviceAddress,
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

  it("renders This laptop, Linked laptops with Connect/Disconnect, and + Add laptop", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [fixtureOnlinePeer, fixtureLANPeer],
    });
    render(<SettingsDevicesPage />);

    await waitFor(() => {
      expect(screen.getByText("NixOS laptop")).toBeTruthy();
    });
    expect(screen.getByText("MacBook Pro")).toBeTruthy();
    expect(screen.getByText("Home PC")).toBeTruthy();
    expect(screen.getByText("Tailscale")).toBeTruthy();
    expect(screen.getByText("LAN")).toBeTruthy();
    expect(screen.getByText("Connected")).toBeTruthy();
    expect(screen.getByText("Disconnected")).toBeTruthy();
    expect(screen.getByText(/4 agents · 2 spaces/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Disconnect" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Connect" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "+ Add laptop" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Allow LAN pairing" })).toBeTruthy();
    // Never show latency in ms.
    expect(screen.queryByText(/ms\b/)).toBeNull();
  });

  it("shows shared memory sync only while a laptop is linked (REQ-MSY-023)", async () => {
    vi.mocked(getDevices).mockResolvedValue({ ...fixtureDevicesState, peers: [] });
    const { unmount } = render(<SettingsDevicesPage />);
    expect(await screen.findByText(/No laptops paired yet/)).toBeTruthy();
    expect(screen.queryByText("Sync shared memory")).toBeNull();
    expect(getMemorySync).not.toHaveBeenCalled();
    unmount();

    /* A linked laptop syncs without Connect. */
    vi.mocked(getDevices).mockResolvedValue({ ...fixtureDevicesState, peers: [fixtureOfflinePeer] });
    render(<SettingsDevicesPage />);
    expect(await screen.findByText("Sync shared memory")).toBeTruthy();
  });

  it("connects and disconnects paired laptops explicitly", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [fixtureOfflinePeer],
    });
    vi.mocked(connectDevice).mockResolvedValue(fixtureOnlinePeer);
    vi.mocked(disconnectDevice).mockResolvedValue(fixtureOfflinePeer);

    render(<SettingsDevicesPage />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Connect" })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await waitFor(() => {
      expect(connectDevice).toHaveBeenCalledWith(fixtureOfflinePeer.id);
      expect(screen.getByRole("button", { name: "Disconnect" })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    await waitFor(() => {
      expect(disconnectDevice).toHaveBeenCalledWith(fixtureOfflinePeer.id);
      expect(screen.getByRole("button", { name: "Connect" })).toBeTruthy();
    });
  });

  it("opens manual Add laptop form and shows LAN certificate fingerprint on code step", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [],
    });
    vi.mocked(startLink).mockResolvedValue({
      request_id: "pr_lan1",
      peer_name: "Home PC",
      expires_at: new Date(Date.now() + 300_000).toISOString(),
      connection: "lan",
      address: "192.168.1.20:18301",
      cert_sha256: "a1b2c3d4e5f60718293a4b5c6d7e8f90",
    });

    render(<SettingsDevicesPage />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "+ Add laptop" })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "+ Add laptop" }));
    expect(screen.getByText("Tailscale (Recommended)")).toBeTruthy();
    expect(screen.getByText("Local network (LAN)")).toBeTruthy();

    fireEvent.click(screen.getByLabelText("Local network (LAN)"));
    const input = screen.getByLabelText("Address");
    expect(input.getAttribute("placeholder")).toBe("192.168.1.20:18301");
    fireEvent.change(input, { target: { value: "192.168.1.20:18301" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => {
      expect(startLink).toHaveBeenCalledWith({
        connection: "lan",
        address: "192.168.1.20:18301",
      });
      expect(screen.getByText("Enter the code from Home PC")).toBeTruthy();
    });
    expect(screen.getByTestId("pair-peer-fingerprint").textContent).toContain(
      "A1B2 C3D4"
    );
  });

  it("toggles Allow LAN pairing 5-minute window and displays LAN address & fingerprint", async () => {
    vi.mocked(getDevices).mockResolvedValue(fixtureDevicesState);
    vi.mocked(setLANPairing).mockResolvedValue({
      active: true,
      expires_at: new Date(Date.now() + 300_000).toISOString(),
      lan_addrs: ["192.168.1.10"],
      lan_port: 18301,
      cert_sha256: "11223344556677889900aabbccddeeff",
    });

    render(<SettingsDevicesPage />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Allow LAN pairing" })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "Allow LAN pairing" }));
    await waitFor(() => {
      expect(setLANPairing).toHaveBeenCalledWith(true);
      expect(screen.getByText(/LAN pairing open/)).toBeTruthy();
      expect(screen.getByText("192.168.1.10:18301")).toBeTruthy();
      expect(screen.getByText(/1122 3344/)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Stop LAN pairing" })).toBeTruthy();
    });
  });

  it("edits a paired laptop address via overflow menu", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [fixtureLANPeer],
    });
    vi.mocked(updateDeviceAddress).mockResolvedValue({
      ...fixtureLANPeer,
      lan_addr: "192.168.1.45:18301",
    });

    render(<SettingsDevicesPage />);
    await waitFor(() => {
      expect(screen.getByLabelText("More actions for Home PC")).toBeTruthy();
    });

    fireEvent.click(screen.getByLabelText("More actions for Home PC"));
    fireEvent.click(screen.getByRole("menuitem", { name: "Edit address" }));
    const editInput = screen.getByLabelText("Updated address");
    fireEvent.change(editInput, { target: { value: "192.168.1.45:18301" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(updateDeviceAddress).toHaveBeenCalledWith(fixtureLANPeer.id, {
        connection: "lan",
        address: "192.168.1.45:18301",
      });
      expect(screen.getByText("192.168.1.45:18301")).toBeTruthy();
    });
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

      expect(screen.getByText("Connected")).toBeTruthy();
      act(() => {
        stream.emit("device/status", {
          id: fixtureDevicesState.peers[0]!.id,
          connected: false,
          status: "offline",
        });
      });
      await waitFor(() => {
        expect(screen.queryByText("Connected")).toBeNull();
        expect(screen.getByText("Disconnected")).toBeTruthy();
      });
    } finally {
      stop();
    }
  });

  it("re-syncs SettingsDevicesPage badge after stream disconnect and reconnect", async () => {
    FakeEventSource.instances = [];
    globalThis.EventSource = FakeEventSource as unknown as typeof EventSource;
    vi.mocked(getDevices)
      .mockResolvedValueOnce(fixtureDevicesState) // SettingsDevicesPage initial load
      .mockResolvedValueOnce({
        ...fixtureDevicesState,
        peers: [fixtureOfflinePeer],
      }); // SettingsDevicesPage resync on reconnect

    const stop = startDevicesStore();
    try {
      render(<SettingsDevicesPage />);
      await waitFor(() => {
        expect(screen.getByText("Connected")).toBeTruthy();
      });

      const stream = FakeEventSource.instances.find(
        (es) => es.url === "/v1/devices/stream"
      )!;
      act(() => {
        stream.onerror?.();
        stream.onopen?.();
      });

      await waitFor(() => {
        expect(screen.queryByText("Connected")).toBeNull();
        expect(screen.getByText("Disconnected")).toBeTruthy();
      });
    } finally {
      stop();
    }
  });
});
