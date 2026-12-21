import type { Device, DevicesState, DiscoveredDevice } from "../api/devices";

export const fixtureOnlinePeer: Device = {
  id: "d_91be04aa",
  name: "NixOS laptop",
  host: "nixos-laptop.tail3f2a1.ts.net",
  linked_at: "2026-12-21T18:00:00Z",
  status: "online",
  last_seen: "2026-12-21T18:20:03Z",
  version: "0.6.0-beta.39",
  protocol: 1,
  features: ["workbench", "chats", "tools", "knowledge", "router_copy"],
  missing: [],
  counts: { agents: 4, spaces: 2 },
  connection: "auto",
};

export const fixtureOfflinePeer: Device = {
  ...fixtureOnlinePeer,
  status: "offline",
  counts: undefined,
  last_seen: "2026-12-21T18:08:00Z",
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
  peers: [fixtureOnlinePeer],
};

export const fixtureDiscoveredDevices: DiscoveredDevice[] = [
  {
    id: "d_91be04aa",
    name: "NixOS laptop",
    host: "nixos-laptop.tail3f2a1.ts.net",
    lan_addr: "192.168.1.12:18301",
    via: ["lan", "tailscale"],
    os: "linux",
    kind: "lana",
    version: "0.6.0-beta.39",
    linked: false,
  },
  {
    name: "home-server",
    host: "home-server.tail3f2a1.ts.net",
    via: ["tailscale"],
    os: "linux",
    kind: "no_lana",
  },
  {
    name: "Pixel 9",
    host: "pixel-9.tail3f2a1.ts.net",
    via: ["tailscale"],
    os: "android",
    kind: "phone",
  },
];
