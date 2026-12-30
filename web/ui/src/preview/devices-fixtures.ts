import type { Device, DevicesState } from "../api/devices";

export const fixtureOnlinePeer: Device = {
  id: "d_91be04aa",
  name: "NixOS laptop",
  host: "nixos-laptop.tail3f2a1.ts.net",
  linked_at: "2026-12-21T18:00:00Z",
  connected: true,
  status: "online",
  last_seen: "2026-12-21T18:20:03Z",
  version: "0.6.0-beta.39",
  protocol: 1,
  features: ["workbench", "chats", "tools", "knowledge", "router_copy"],
  missing: [],
  counts: { agents: 4, spaces: 2 },
  connection: "tailscale",
};

export const fixtureOfflinePeer: Device = {
  ...fixtureOnlinePeer,
  connected: false,
  status: "offline",
  counts: undefined,
  last_seen: "2026-12-21T18:08:00Z",
};

export const fixtureLANPeer: Device = {
  id: "d_22cc88ee",
  name: "Home PC",
  host: "",
  lan_addr: "192.168.1.20:18301",
  cert_sha256:
    "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90",
  linked_at: "2026-12-21T19:00:00Z",
  connected: false,
  status: "offline",
  missing: [],
  connection: "lan",
};

export const fixtureOlderPeer: Device = {
  ...fixtureOnlinePeer,
  version: "0.6.0-beta.36",
  features: ["workbench", "chats"],
  missing: ["tools", "knowledge", "router_copy"],
};

export const fixtureDevicesState: DevicesState = {
  self: {
    id: "d_7f3a9c2e",
    name: "MacBook Pro",
    host: "ridhos-macbook-pro.tail3f2a1.ts.net",
    version: "0.6.0-beta.39",
    lan_addrs: ["192.168.1.10"],
    lan_port: 18301,
    cert_sha256:
      "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
  },
  settings: {
    use_linked: true,
    allow_inbound: true,
  },
  tailscale: {
    running: true,
    login: "nadia@github",
    serving: true,
  },
  lan_pairing: {
    active: false,
  },
  peers: [fixtureOnlinePeer],
};

/* The devices of the preview app: one laptop over Tailscale, one on the local
   network. */
export function previewDevices(online: boolean): DevicesState {
  const minutesAgo = (count: number) => new Date(Date.now() - count * 60_000).toISOString();
  return {
    ...fixtureDevicesState,
    self: {
      ...fixtureDevicesState.self,
      name: "Studio laptop",
      host: "studio-laptop.example.ts.net",
      version: "0.9.4",
    },
    tailscale: { running: true, login: "owner@example.com", serving: true },
    peers: [
      {
        ...(online ? fixtureOnlinePeer : fixtureOfflinePeer),
        id: "d_example_linux",
        name: "Linux laptop",
        host: "linux-laptop.example.ts.net",
        version: "0.9.4",
        latency_ms: online ? 18 : undefined,
        last_seen: minutesAgo(online ? 0 : 42),
      },
      { ...fixtureLANPeer, id: "d_example_home", last_seen: minutesAgo(60 * 26) },
    ],
  };
}
