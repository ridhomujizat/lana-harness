import { useSyncExternalStore } from "react";
import { request } from "./client";
import {
  isSharedEventBusEnabled,
  resetEventBus,
  subscribeEventTopic,
} from "./event-bus";

export type DeviceConnection = "lan" | "tailscale";

export interface DeviceCounts {
  agents: number;
  spaces: number;
}

export interface Device {
  id: string;
  name: string;
  host: string;
  lan_addr?: string;
  cert_sha256?: string;
  linked_at: string;
  connected?: boolean;
  status: "online" | "offline";
  last_seen?: string;
  latency_ms?: number;
  version?: string;
  protocol?: number;
  features?: string[];
  missing?: string[];
  counts?: DeviceCounts;
  connection: DeviceConnection;
  unlinked_remotely?: boolean;
}

export interface LANPairingState {
  active: boolean;
  expires_at?: string;
  lan_addrs?: string[];
  lan_port?: number;
  cert_sha256?: string;
}

export interface DevicesState {
  self: {
    id: string;
    name: string;
    host: string;
    version: string;
    lan_addrs?: string[];
    lan_port?: number;
    cert_sha256?: string;
  };
  settings: {
    use_linked: boolean;
    allow_inbound: boolean;
  };
  tailscale: {
    running: boolean;
    login: string;
    serving: boolean;
  };
  lan_pairing?: LANPairingState;
  peers: Device[];
}

export interface PairRequest {
  id: string;
  from_name: string;
  from_host: string;
  from_login: string;
  from_lan?: boolean;
  from_cert_sha256?: string;
  target_cert_sha256?: string;
  code: string;
  expires_at: string;
}

export interface StartLinkResponse {
  request_id: string;
  peer_name: string;
  expires_at: string;
  connection: DeviceConnection;
  address: string;
  cert_sha256?: string;
}

export interface DeviceStatusEvent {
  id: string;
  name?: string;
  host?: string;
  lan_addr?: string;
  connected?: boolean;
  status: "online" | "offline";
  last_seen?: string;
  version?: string;
  features?: string[];
  missing?: string[];
  counts?: DeviceCounts;
  connection?: DeviceConnection;
  unlinked_remotely?: boolean;
}

export interface DevicesStreamHandlers {
  onOpen?: () => void;
  onStatus?: (ev: DeviceStatusEvent) => void;
  onPairing?: (req: PairRequest) => void;
  onPairingClosed?: (ev: { id: string; reason: string }) => void;
  onLinked?: (peer: Device) => void;
  onUnlinked?: (id: string) => void;
  onLANPairing?: (state: LANPairingState) => void;
  onError?: () => void;
}

export function formatFingerprint(hex?: string): string {
  if (!hex) return "";
  const clean = hex.replace(/[^a-fA-F0-9]/g, "").toUpperCase();
  if (!clean) return "";
  return clean.match(/.{1,4}/g)?.join(" ") ?? clean;
}

export function formatLastSeen(iso?: string): string {
  if (!iso) return "";
  const ms = Date.now() - new Date(iso).getTime();
  if (!Number.isFinite(ms) || ms < 0) return "";
  const min = Math.floor(ms / 60000);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  const hrs = Math.floor(min / 60);
  if (hrs < 24) return `${hrs} h ago`;
  return new Date(iso).toLocaleDateString();
}

export function getDevices(): Promise<DevicesState> {
  return request<DevicesState>("GET", "/v1/devices");
}

export function updateSelfDeviceName(
  name: string
): Promise<DevicesState["self"]> {
  return request<DevicesState["self"]>("PUT", "/v1/devices/self", { name });
}

export function putDeviceSettings(
  s: Partial<DevicesState["settings"]>
): Promise<DevicesState["settings"]> {
  return request<DevicesState["settings"]>("PUT", "/v1/devices/settings", s);
}

export function setLANPairing(enabled: boolean): Promise<LANPairingState> {
  return request<LANPairingState>("POST", "/v1/devices/lan-pairing", {
    enabled,
  });
}

export function startLink(input: {
  connection: DeviceConnection;
  address: string;
}): Promise<StartLinkResponse> {
  return request<StartLinkResponse>("POST", "/v1/devices/link", input);
}

export function sendLinkCode(
  requestId: string,
  code: string
): Promise<{ peer: Device }> {
  return request<{ peer: Device }>(
    "POST",
    `/v1/devices/link/${encodeURIComponent(requestId)}/code`,
    { code }
  );
}

export function cancelLink(requestId: string): Promise<void> {
  return request<void>("DELETE", `/v1/devices/link/${encodeURIComponent(requestId)}`);
}

export function getPairing(): Promise<{ requests: PairRequest[] }> {
  return request<{ requests: PairRequest[] }>("GET", "/v1/devices/pairing");
}

export function declinePairing(id: string): Promise<void> {
  return request<void>("POST", `/v1/devices/pairing/${encodeURIComponent(id)}/decline`);
}

export function connectDevice(id: string): Promise<Device> {
  return request<Device>("POST", `/v1/devices/${encodeURIComponent(id)}/connect`);
}

export function disconnectDevice(id: string): Promise<Device> {
  return request<Device>("POST", `/v1/devices/${encodeURIComponent(id)}/disconnect`);
}

export function updateDeviceAddress(
  deviceId: string,
  input: { connection?: DeviceConnection; address: string }
): Promise<Device> {
  return request<Device>(
    "PUT",
    `/v1/devices/${encodeURIComponent(deviceId)}`,
    input
  );
}

export function unlinkDevice(id: string): Promise<void> {
  return request<void>("DELETE", `/v1/devices/${encodeURIComponent(id)}`);
}

export function copyProvider(
  deviceId: string,
  provider: string
): Promise<{ name: string }> {
  return request<{ name: string }>(
    "POST",
    `/v1/devices/${encodeURIComponent(deviceId)}/copy-provider`,
    { provider }
  );
}

/** "/v1/x" for this laptop, "/v1/devices/{id}/api/x" for a linked one. */
export function devicePath(device: string | undefined, path: string): string {
  const clean = path.startsWith("/") ? path.slice(1) : path;
  const rel = clean.startsWith("v1/") ? clean.slice(3) : clean;
  if (!device) {
    return "/v1/" + rel;
  }
  return `/v1/devices/${encodeURIComponent(device)}/api/${rel}`;
}

function openDevicesStream(h: DevicesStreamHandlers): { close(): void } {
  if (isSharedEventBusEnabled()) {
    const unsub = subscribeEventTopic("devices", {
      onReady() {
        h.onOpen?.();
      },
      onError() {
        h.onError?.();
      },
      onDisconnect() {
        h.onError?.();
      },
      onResume() {
        h.onError?.();
      },
      onEvent(eventName, data) {
        if (eventName === "device/status" && data && typeof data === "object") {
          h.onStatus?.(data as DeviceStatusEvent);
        } else if (
          eventName === "device/pairing" &&
          data &&
          typeof data === "object" &&
          (data as { request?: PairRequest }).request
        ) {
          h.onPairing?.((data as { request: PairRequest }).request);
        } else if (
          eventName === "device/pairing_closed" &&
          data &&
          typeof data === "object"
        ) {
          h.onPairingClosed?.(data as { id: string; reason: string });
        } else if (
          eventName === "device/linked" &&
          data &&
          typeof data === "object" &&
          (data as { peer?: Device }).peer
        ) {
          h.onLinked?.((data as { peer: Device }).peer);
        } else if (
          eventName === "device/unlinked" &&
          data &&
          typeof data === "object" &&
          (data as { id?: string }).id
        ) {
          h.onUnlinked?.((data as { id: string }).id);
        } else if (
          eventName === "device/lan_pairing" &&
          data &&
          typeof data === "object"
        ) {
          h.onLANPairing?.(data as LANPairingState);
        }
      },
    });
    return { close: unsub };
  }

  const es = new EventSource("/v1/devices/stream", { withCredentials: true });
  const parse = <T,>(raw: string): T | null => {
    try {
      return JSON.parse(raw) as T;
    } catch {
      return null;
    }
  };
  es.onopen = () => {
    h.onOpen?.();
  };
  es.addEventListener("device/status", (e) => {
    const data = parse<DeviceStatusEvent>((e as MessageEvent).data);
    if (data && h.onStatus) h.onStatus(data);
  });
  es.addEventListener("device/pairing", (e) => {
    const data = parse<{ request: PairRequest }>((e as MessageEvent).data);
    if (data?.request && h.onPairing) h.onPairing(data.request);
  });
  es.addEventListener("device/pairing_closed", (e) => {
    const data = parse<{ id: string; reason: string }>((e as MessageEvent).data);
    if (data && h.onPairingClosed) h.onPairingClosed(data);
  });
  es.addEventListener("device/linked", (e) => {
    const data = parse<{ peer: Device }>((e as MessageEvent).data);
    if (data?.peer && h.onLinked) h.onLinked(data.peer);
  });
  es.addEventListener("device/unlinked", (e) => {
    const data = parse<{ id: string }>((e as MessageEvent).data);
    if (data?.id && h.onUnlinked) h.onUnlinked(data.id);
  });
  es.addEventListener("device/lan_pairing", (e) => {
    const data = parse<LANPairingState>((e as MessageEvent).data);
    if (data && h.onLANPairing) h.onLANPairing(data);
  });
  es.onerror = () => {
    h.onError?.();
  };
  return {
    close() {
      es.close();
    },
  };
}

/* ---- Live online devices store (REQ-MDV-001, REQ-MDV-022, REQ-MDV-097) ---- */

type Listener = () => void;
type OfflineListener = (device: Device) => void;

const EMPTY_DEVICES: Device[] = [];

let allPeers: Device[] = [];
let onlinePeers: Device[] = EMPTY_DEVICES;
let streamHandle: { close(): void } | null = null;
const listeners = new Set<Listener>();
const offlineListeners = new Set<OfflineListener>();
const streamSubscribers = new Set<DevicesStreamHandlers>();

function fanOutStreamEvent(
  notify: (handlers: DevicesStreamHandlers) => void
): void {
  for (const handlers of Array.from(streamSubscribers)) {
    try {
      notify(handlers);
    } catch {
      // One throwing subscriber must not break the store or other subscribers.
    }
  }
}

function emit(): void {
  const nextOnline = allPeers.filter((p) => p.status === "online");
  onlinePeers = nextOnline.length === 0 ? EMPTY_DEVICES : nextOnline;
  for (const fn of listeners) fn();
}

function subscribe(listener: Listener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getOnlineSnapshot(): Device[] {
  return onlinePeers;
}

/** Subscribe to online device list changes outside React. */
export function subscribeOnlineDevices(listener: Listener): () => void {
  return subscribe(listener);
}

/** Read current online peers snapshot outside React. */
export function getOnlineDevicesSnapshot(): Device[] {
  return getOnlineSnapshot();
}

/** Online peers, kept live from the stream; [] when none (REQ-MDV-001). */
export function useOnlineDevices(): Device[] {
  return useSyncExternalStore(subscribe, getOnlineSnapshot, () => EMPTY_DEVICES);
}

/** Resolve a remote device's live display name by device ID. */
export function useLiveDeviceName(
  deviceId: string | undefined,
  fallback?: string
): string | undefined {
  const online = useOnlineDevices();
  if (!deviceId) return undefined;
  const found = online.find((d) => d.id === deviceId);
  return found?.name || fallback;
}

/**
 * Subscribe to events from the single app-wide devices stream.
 * This only registers the handlers and never opens a stream. The stream is
 * opened only by startDevicesStore, so subscribers that mount before the store
 * starts simply receive nothing until it starts, and no second stream is ever
 * opened.
 */
export function subscribeDeviceEvents(
  handlers: DevicesStreamHandlers
): () => void {
  streamSubscribers.add(handlers);
  return () => {
    streamSubscribers.delete(handlers);
  };
}

/** Subscribe to Online -> Offline transitions for the toast (REQ-MDV-097). */
export function subscribeDeviceOffline(fn: OfflineListener): () => void {
  offlineListeners.add(fn);
  return () => {
    offlineListeners.delete(fn);
  };
}

/** Reset or seed the in-memory store (tests & fixtures). */
export function __setDevicesForTest(peers: Device[]): void {
  allPeers = peers.slice();
  emit();
}

/** Clear all cached peer state and close the live stream (logout / auth loss). */
export function resetDevicesStore(): void {
  streamHandle?.close();
  streamHandle = null;
  resetEventBus();
  // The subscriber set is intentionally kept: mounted components unsubscribe
  // on their own unmount, and must keep receiving events after a re-login
  // starts the stream again.
  if (allPeers.length > 0 || onlinePeers.length > 0) {
    allPeers = [];
    emit();
  }
}

/** Start the single app-wide devices stream. Safe to call repeatedly. */
export function startDevicesStore(): () => void {
  if (streamHandle) {
    return () => {};
  }
  let cancelled = false;
  let hadError = false;

  const syncFromServer = (clearOnFail: boolean) => {
    getDevices()
      .then((state) => {
        if (cancelled) return;
        const prevById = new Map(allPeers.map((p) => [p.id, p]));
        const nextPeers = Array.isArray(state?.peers) ? state.peers : [];
        allPeers = nextPeers;
        emit();
        for (const next of nextPeers) {
          const prev = prevById.get(next.id);
          if (prev && prev.status === "online" && next.status === "offline") {
            for (const fn of offlineListeners) fn(next);
          }
        }
      })
      .catch(() => {
        // Missing /v1/devices or failed initial load clears stale peers so a
        // previous login session never leaks online devices (REQ-MDV-001).
        if (!cancelled && clearOnFail && allPeers.length > 0) {
          allPeers = [];
          emit();
        }
      });
  };

  syncFromServer(true);

  streamHandle = openDevicesStream({
    onOpen() {
      // Re-sync after SSE reconnect so missed status changes are never stale.
      if (hadError) {
        hadError = false;
        syncFromServer(false);
      }
      fanOutStreamEvent((h) => h.onOpen?.());
    },
    onError() {
      hadError = true;
      fanOutStreamEvent((h) => h.onError?.());
    },
    onStatus(ev) {
      const idx = allPeers.findIndex((p) => p.id === ev.id);
      if (idx >= 0) {
        const prev = allPeers[idx]!;
        const next: Device = {
          ...prev,
          name: ev.name !== undefined && ev.name !== "" ? ev.name : prev.name,
          host: ev.host !== undefined ? ev.host : prev.host,
          lan_addr: ev.lan_addr !== undefined ? ev.lan_addr : prev.lan_addr,
          connected: ev.connected ?? (ev.status === "online"),
          status: ev.status,
          last_seen: ev.last_seen ?? prev.last_seen,
          version: ev.version ?? prev.version,
          features: ev.features ?? prev.features,
          missing: ev.missing ?? prev.missing,
          counts: ev.status === "online" ? ev.counts ?? prev.counts : undefined,
          connection: ev.connection ?? prev.connection,
          unlinked_remotely: ev.unlinked_remotely,
        };
        allPeers = allPeers.slice();
        allPeers[idx] = next;
        emit();
        if (prev.status === "online" && next.status === "offline") {
          for (const fn of offlineListeners) fn(next);
        }
      }
      fanOutStreamEvent((h) => h.onStatus?.(ev));
    },
    onPairing(req) {
      fanOutStreamEvent((h) => h.onPairing?.(req));
    },
    onPairingClosed(ev) {
      fanOutStreamEvent((h) => h.onPairingClosed?.(ev));
    },
    onLinked(peer) {
      const exists = allPeers.some((p) => p.id === peer.id);
      allPeers = exists
        ? allPeers.map((p) => (p.id === peer.id ? peer : p))
        : [...allPeers, peer];
      emit();
      fanOutStreamEvent((h) => h.onLinked?.(peer));
    },
    onUnlinked(id) {
      allPeers = allPeers.filter((p) => p.id !== id);
      emit();
      fanOutStreamEvent((h) => h.onUnlinked?.(id));
    },
    onLANPairing(state) {
      fanOutStreamEvent((h) => h.onLANPairing?.(state));
    },
  });

  return () => {
    cancelled = true;
    resetDevicesStore();
  };
}

/** Format a compact laptop chip helper. */
export function hasDeviceFeature(device: Device, feature: string): boolean {
  if (!device.features) return true;
  return device.features.includes(feature);
}
