import { useSyncExternalStore } from "react";
import type { CSSProperties } from "react";
import { getOnlineDevicesSnapshot, hasDeviceFeature, subscribeOnlineDevices } from "../api/devices";
import { listRooms, openRoomsStream, pinRoom } from "../api/rooms";
import { agentCssColor, isAvatarDoc, isHexColor, isWorkingMood } from "../lib/pixel-avatar";
import type { AvatarMood } from "../lib/pixel-avatar";
import { useAgentAvatar } from "../lib/avatar-store";
import { Ic } from "../ui/icons";
import { AvatarArt, AvatarImage, useAvatarImage } from "./agent-avatar";
import { PixelBubble } from "./pixel-sprite";
import { useSessionDevice } from "./session-device";
import type { Presence, RoomRow } from "../api/rooms";

/* The presence kit of REQ-ROOM-006 and REQ-ROOM-013: the agent face, the
   presence label, skeletons, the typing dots, the unread badge, and the shared
   useRooms() store. Colors come from the design (rooms-1..4). */

export type FaceSize = 18 | 24 | 32 | 44 | 52 | 96;

/* The tinted background and strong foreground of an agent color come from the
   theme-aware custom properties of rooms.css, so the faces are dark-tinted with
   readable letters in dark mode and unchanged in light mode (REQ-ROOM-006). */
const FACE_TONES = ["brand", "success", "warning", "error", "blue", "gray"] as const;

type FaceTone = (typeof FACE_TONES)[number];

function faceTone(color?: string): FaceTone {
  return color && (FACE_TONES as readonly string[]).includes(color)
    ? (color as FaceTone)
    : "brand";
}

/* The tinted background and strong foreground of an agent color. The group
   room uses them for the handoff chips and the message names (REQ-ROOM-008).
   A hex color (spec 43) tints the same way through color-mix, so it follows
   the theme like the tokens. */
export function agentFaceColors(color?: string): { bg: string; fg: string } {
  if (isHexColor(color)) {
    const hex = color.trim();
    return {
      bg: "color-mix(in srgb, " + hex + " 16%, var(--surface))",
      fg: "color-mix(in srgb, " + hex + " 72%, var(--text))",
    };
  }
  const tone = faceTone(color);
  return {
    bg: "var(--face-" + tone + "-bg)",
    fg: "var(--face-" + tone + "-fg)",
  };
}

/* The agent color as a Gr8r token, so a Gr8r Avatar keeps the same palette as
   the tinted AgentFace and the roster (REQ-ROOM-006, REQ-ROOM-011). A hex
   color (spec 43) passes through as the CSS color. */
export function gr8rColor(color?: string): string {
  return agentCssColor(color, "var(--violet)");
}

/* The presence dot of the face; the label colors of PresenceLabel are a
   separate, darker set. Both read theme-aware custom properties. */
const DOT_COLORS: Record<string, string> = {
  waiting: "var(--presence-dot-waiting)",
  working: "var(--presence-dot-working)",
  problem: "var(--presence-dot-problem)",
  online: "var(--presence-dot-online)",
  resting: "var(--presence-dot-resting)",
};

const LABEL_COLORS: Record<string, string> = {
  waiting: "var(--presence-label-waiting)",
  working: "var(--presence-label-working)",
  problem: "var(--presence-label-problem)",
};

function initialOf(name: string): string {
  return (Array.from(String(name || "").trim())[0] || "?").toUpperCase();
}

export interface AgentFaceProps {
  name: string;
  color?: string;
  presence?: Presence | null;
  size?: FaceSize;
  className?: string;
  style?: CSSProperties;
  /* The motion mood (lib/avatar-motion). */
  mood?: AvatarMood;
  /* The linked laptop id; omitted reads the session device, "" is local. */
  device?: string;
}

export function AgentFace({
  name,
  color,
  presence,
  size = 32,
  className = "",
  style,
  mood,
  device: deviceProp,
}: AgentFaceProps) {
  const sessionDevice = useSessionDevice();
  const device = deviceProp === undefined ? sessionDevice : deviceProp;
  const face = agentFaceColors(color);
  const stored = useAgentAvatar(name, device);
  const doc = stored && isAvatarDoc(stored.avatar) ? stored.avatar : null;
  /* Spec 62: names the store has not seen use the server-rendered avatar;
     the letter is left for an image that fails (a deleted agent). */
  const image = useAvatarImage(doc ? "" : name, "bust", device);
  const state = presence ? presence.state : "";
  const label = presence ? name + ", " + state : name;
  const pixel = Boolean(doc) || !image.failed;
  const animate = Boolean(doc) && isWorkingMood(mood);
  const look: CSSProperties = pixel
    ? ({ "--pxc": gr8rColor(stored?.color || color) } as CSSProperties)
    : { background: face.bg, color: face.fg };
  return (
    <span
      className={
        "agent-face size-" +
        size +
        (pixel ? " has-pixel" : "") +
        (animate ? " is-working" : "") +
        (className ? " " + className : "")
      }
      role="img"
      aria-label={label}
      style={{ ...look, ...style }}
    >
      {doc ? (
        <>
          <AvatarArt avatar={doc} animate={animate} device={device} />
          {animate && size >= 44 ? <PixelBubble /> : null}
        </>
      ) : !image.failed ? (
        <AvatarImage src={image.src} onError={image.onError} />
      ) : (
        initialOf(name)
      )}
      {state === "working" ? (
        <span className="agent-face-ring" aria-hidden="true" />
      ) : null}
      {presence ? (
        <span
          className={"agent-face-dot" + (state ? " state-" + state : "")}
          aria-hidden="true"
          style={{ background: DOT_COLORS[state] || DOT_COLORS.resting }}
        />
      ) : null}
    </span>
  );
}

export function PresenceLabel({ presence }: { presence?: Presence | null }) {
  if (!presence) {
    return null;
  }
  const color = LABEL_COLORS[presence.state] || "var(--text-3)";
  return (
    <span className={"presence-label state-" + presence.state}>
      {presence.state === "working" ? (
        <span className="presence-label-spin" style={{ color }}>
          <Ic name="loader-circle" size={12} className="spin" />
        </span>
      ) : (
        <span className="presence-label-dot" style={{ background: color }} aria-hidden="true" />
      )}
      <span className="presence-label-text" style={{ color }}>
        {presence.label}
      </span>
    </span>
  );
}

export function TypingDots() {
  return (
    <span className="typing-dots" role="status" aria-label="Typing">
      <span />
      <span />
      <span />
    </span>
  );
}

export interface SkeletonProps {
  width?: number | string;
  height?: number | string;
  radius?: number | string;
  className?: string;
}

export function Skeleton({ width, height, radius, className }: SkeletonProps) {
  return (
    <span
      className={"skeleton" + (className ? " " + className : "")}
      aria-hidden="true"
      style={{ width, height, borderRadius: radius }}
    />
  );
}

export function SkeletonRows({ count = 3 }: { count?: number }) {
  return (
    <div className="skeleton-rows" aria-hidden="true">
      {Array.from({ length: count }).map((_, index) => (
        <Skeleton
          key={index}
          className="skeleton-row"
          height={44}
          radius={10}
        />
      ))}
    </div>
  );
}

export interface FaceRef {
  name: string;
  /* label is the human name to show; name stays the ID for the color and the
     identity checks. It falls back to name when unset. */
  label?: string;
  color?: string;
  presence?: Presence | null;
}

/* REQ-ROOM-001: the team avatar stacks up to two member faces. The faces are
   absolutely positioned inside a box the size of the slot, so the cluster never
   overlaps the text column beside it. */
export function TeamFace({
  faces,
  size = 24,
}: {
  faces: FaceRef[];
  size?: FaceSize;
}) {
  const memberSize = Math.round(size * 0.64);
  return (
    <span
      className="team-face"
      aria-hidden="true"
      style={{ width: size, height: size }}
    >
      {faces.slice(0, 2).map((face) => (
        <AgentFace
          key={face.name}
          name={face.name}
          color={face.color}
          presence={face.presence}
          size={size}
          className="team-face-member"
          style={{
            width: memberSize,
            height: memberSize,
            fontSize: Math.round(memberSize * 0.42),
          }}
        />
      ))}
    </span>
  );
}

export interface RoomsState {
  rows: RoomRow[];
  byName: Record<string, RoomRow>;
  connected: boolean;
  loading: boolean;
  /* The last rooms load failed and no rows arrived yet. */
  error: boolean;
}

export function roomKey(row: Pick<RoomRow, "name" | "device">): string {
  return row.device ? `${row.device}~${row.name}` : row.name;
}

function indexRows(rows: RoomRow[]): Record<string, RoomRow> {
  const byName: Record<string, RoomRow> = {};
  for (const row of rows) {
    byName[roomKey(row)] = row;
  }
  return byName;
}

/* One shared stream for the whole app: it opens on the first subscriber and
   closes when none remain. The first subscriber also loads the rows with
   listRooms() at once, in parallel with the stream, so the list never waits on
   the stream. If no `rooms` event arrives within 4 s (a slow server or a
   browser that cannot read the streamed body) it falls back to a 10 s
   listRooms() poll until a `rooms` event arrives; a stream error starts the
   same poll at once (REQ-ROOM-007). */
let roomsState: RoomsState = {
  rows: [],
  byName: {},
  connected: false,
  loading: true,
  error: false,
};

let localRoomRows: RoomRow[] = [];
const remoteRoomRows = new Map<string, RoomRow[]>();
const remoteRoomConnGen = new Map<string, number>();
const remoteRoomVersion = new Map<string, number>();
const remoteRoomStreams = new Map<string, { close: () => void }>();
const remoteRoomPollTimers = new Map<string, ReturnType<typeof setInterval>>();
let devicesUnsub: (() => void) | null = null;
let lastOnlineChatKey = "";

const listeners = new Set<() => void>();
let stream: { close: () => void } | null = null;
let pollTimer: ReturnType<typeof setInterval> | null = null;
let slowTimer: ReturnType<typeof setTimeout> | null = null;
let roomsEventSeen = false;

const POLL_INTERVAL_MS = 10000;
const SLOW_STREAM_MS = 4000;

function mergeRoomRows(): RoomRow[] {
  if (remoteRoomRows.size === 0) {
    return localRoomRows;
  }
  const merged = localRoomRows.slice();
  for (const list of remoteRoomRows.values()) {
    merged.push(...list);
  }
  return sortRooms(merged);
}

function publishRows(extra?: Partial<RoomsState>): void {
  const rows = mergeRoomRows();
  setState({ rows, byName: indexRows(rows), ...extra });
}

function stopRemotePolling(id: string): void {
  const timer = remoteRoomPollTimers.get(id);
  if (timer !== undefined) {
    clearInterval(timer);
    remoteRoomPollTimers.delete(id);
  }
}

function liveDeviceName(dev: { id: string; name: string }): string {
  const found = getOnlineDevicesSnapshot().find((d) => d.id === dev.id);
  return found?.name || dev.name;
}

function tagRemoteRow(row: RoomRow, dev: { id: string; name: string }): RoomRow {
  return { ...row, device: dev.id, deviceName: liveDeviceName(dev) };
}

function bumpRemoteVersion(id: string): number {
  const next = (remoteRoomVersion.get(id) || 0) + 1;
  remoteRoomVersion.set(id, next);
  return next;
}

function fetchRemoteRooms(dev: { id: string; name: string }, connGen?: number): void {
  const expectedConn = connGen !== undefined ? connGen : remoteRoomConnGen.get(dev.id) || 0;
  const reqVer = bumpRemoteVersion(dev.id);
  listRooms(dev.id)
    .then((rows) => {
      if (
        remoteRoomConnGen.get(dev.id) !== expectedConn ||
        remoteRoomVersion.get(dev.id) !== reqVer
      ) {
        return;
      }
      if (!getOnlineDevicesSnapshot().some((d) => d.id === dev.id)) {
        return;
      }
      const safeRows = Array.isArray(rows) ? rows : [];
      remoteRoomRows.set(
        dev.id,
        safeRows.map((r) => tagRemoteRow(r, dev))
      );
      publishRows();
    })
    .catch(() => {
      /* Transient fetch failure keeps the last live rows for an online device;
         offline transitions clear remoteRoomRows in syncRemoteRooms(). */
    });
}

function startRemotePolling(dev: { id: string; name: string }, connGen: number): void {
  if (remoteRoomPollTimers.has(dev.id)) {
    return;
  }
  const timer = setInterval(() => {
    if (remoteRoomConnGen.get(dev.id) !== connGen) {
      stopRemotePolling(dev.id);
      return;
    }
    fetchRemoteRooms(dev, connGen);
  }, POLL_INTERVAL_MS);
  remoteRoomPollTimers.set(dev.id, timer);
}

function closeRemoteDevice(id: string, bumpGen = true): void {
  stopRemotePolling(id);
  const s = remoteRoomStreams.get(id);
  if (s) {
    remoteRoomStreams.delete(id);
    s.close();
  }
  if (bumpGen) {
    remoteRoomConnGen.set(id, (remoteRoomConnGen.get(id) || 0) + 1);
    bumpRemoteVersion(id);
  }
}

function openRemoteDeviceStream(dev: { id: string; name: string }, connGen: number): void {
  const existing = remoteRoomStreams.get(dev.id);
  if (existing) {
    existing.close();
    remoteRoomStreams.delete(dev.id);
  }
  stopRemotePolling(dev.id);
  const s = openRoomsStream({
    device: dev.id,
    onRooms(rows) {
      if (remoteRoomConnGen.get(dev.id) !== connGen) {
        return;
      }
      if (!getOnlineDevicesSnapshot().some((d) => d.id === dev.id)) {
        return;
      }
      stopRemotePolling(dev.id);
      bumpRemoteVersion(dev.id);
      const safeRows = Array.isArray(rows) ? rows : [];
      remoteRoomRows.set(
        dev.id,
        safeRows.map((r) => tagRemoteRow(r, dev))
      );
      publishRows();
    },
    onRoom(row) {
      if (remoteRoomConnGen.get(dev.id) !== connGen) {
        return;
      }
      if (!getOnlineDevicesSnapshot().some((d) => d.id === dev.id)) {
        return;
      }
      bumpRemoteVersion(dev.id);
      const tagged = tagRemoteRow(row, dev);
      const current = remoteRoomRows.get(dev.id) || [];
      const exists = current.some((item) => item.name === tagged.name);
      const next = exists
        ? current.map((item) => (item.name === tagged.name ? tagged : item))
        : [...current, tagged];
      remoteRoomRows.set(dev.id, sortRooms(next));
      publishRows();
    },
    onState(connected) {
      if (remoteRoomConnGen.get(dev.id) !== connGen) {
        return;
      }
      if (!connected) {
        startRemotePolling(dev, connGen);
      }
    },
  });
  remoteRoomStreams.set(dev.id, s);
}

function syncRemoteRooms(): void {
  const online = getOnlineDevicesSnapshot().filter((d) =>
    hasDeviceFeature(d, "chats")
  );
  const key = online.map((d) => d.id).join(",");
  const onlineIDs = new Set(online.map((d) => d.id));
  let changed = false;
  for (const id of Array.from(remoteRoomRows.keys())) {
    if (!onlineIDs.has(id)) {
      remoteRoomRows.delete(id);
      closeRemoteDevice(id);
      changed = true;
    }
  }
  for (const id of Array.from(remoteRoomStreams.keys())) {
    if (!onlineIDs.has(id)) {
      closeRemoteDevice(id);
    }
  }
  for (const id of Array.from(remoteRoomConnGen.keys())) {
    if (!onlineIDs.has(id)) {
      remoteRoomConnGen.set(id, (remoteRoomConnGen.get(id) || 0) + 1);
      bumpRemoteVersion(id);
    }
  }
  for (const dev of online) {
    const existingRows = remoteRoomRows.get(dev.id);
    if (existingRows && existingRows.some((r) => r.deviceName !== dev.name)) {
      remoteRoomRows.set(
        dev.id,
        existingRows.map((r) => ({ ...r, deviceName: dev.name }))
      );
      changed = true;
    }
  }
  if (changed) {
    publishRows();
  }
  if (key === lastOnlineChatKey) {
    return;
  }
  lastOnlineChatKey = key;
  for (const dev of online) {
    const connGen = (remoteRoomConnGen.get(dev.id) || 0) + 1;
    remoteRoomConnGen.set(dev.id, connGen);
    fetchRemoteRooms(dev, connGen);
    openRemoteDeviceStream(dev, connGen);
  }
}

function emit(): void {
  for (const listener of listeners) {
    listener();
  }
}

/* API-ROOM-001 order, as the server's sortRoomRows: last_active_at descending,
   ties by name; rooms with no session last, by name. A live `room` event
   updates one row, so the list is re-sorted here or a new or newly active
   room would keep its old place. */
export function sortRooms(rows: RoomRow[]): RoomRow[] {
  return rows.slice().sort((a, b) => {
    const at = Number(a.last_active_at) || 0;
    const bt = Number(b.last_active_at) || 0;
    if (at > 0 && bt > 0 && at !== bt) {
      return bt - at;
    }
    if (at > 0 !== bt > 0) {
      return at > 0 ? -1 : 1;
    }
    return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
  });
}

function setState(patch: Partial<RoomsState>): void {
  roomsState = { ...roomsState, ...patch };
  emit();
}

async function poll(includeRemote = true): Promise<void> {
  if (includeRemote) {
    const online = getOnlineDevicesSnapshot().filter((d) =>
      hasDeviceFeature(d, "chats")
    );
    for (const dev of online) {
      fetchRemoteRooms(dev);
    }
  }
  try {
    const rows = await listRooms();
    if (!Array.isArray(rows)) {
      setState({ loading: false });
      return;
    }
    localRoomRows = rows;
    publishRows({ loading: false, error: false });
  } catch {
    /* Keep the last rows; the next tick or Try again retries. */
    setState({ loading: false, error: true });
  }
}

function startPolling(): void {
  if (pollTimer !== null) {
    return;
  }
  void poll();
  pollTimer = setInterval(() => {
    void poll();
  }, POLL_INTERVAL_MS);
}

function stopPolling(): void {
  if (pollTimer !== null) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

function clearSlowTimer(): void {
  if (slowTimer !== null) {
    clearTimeout(slowTimer);
    slowTimer = null;
  }
}

function ensureStream(): void {
  if (stream !== null) {
    return;
  }
  roomsEventSeen = false;
  stream = openRoomsStream({
    onRooms(rows) {
      /* The stream delivered. Stop the slow-stream fallback and update. */
      roomsEventSeen = true;
      clearSlowTimer();
      stopPolling();
      localRoomRows = Array.isArray(rows) ? rows : [];
      publishRows({ loading: false, error: false });
    },
    onRoom(row) {
      const exists = localRoomRows.some((item) => item.name === row.name);
      const rows = exists
        ? localRoomRows.map((item) => (item.name === row.name ? row : item))
        : [...localRoomRows, row];
      localRoomRows = sortRooms(rows);
      publishRows({ loading: false, error: false });
    },
    onState(connected) {
      setState({ connected });
      /* A stream error starts the fallback poll; only a `rooms` event stops it. */
      if (!connected) {
        startPolling();
      }
    },
  });
  /* The stream is open but may never deliver a `rooms` event. Fall back to the
     10 s poll when nothing arrived within 4 s. */
  slowTimer = setTimeout(() => {
    slowTimer = null;
    if (!roomsEventSeen) {
      startPolling();
    }
  }, SLOW_STREAM_MS);
}

function releaseStream(): void {
  clearSlowTimer();
  roomsEventSeen = false;
  if (stream) {
    stream.close();
    stream = null;
  }
  stopPolling();
  if (roomsState.connected) {
    setState({ connected: false });
  }
}

function releaseAllRemoteStreams(): void {
  for (const id of Array.from(remoteRoomStreams.keys())) {
    closeRemoteDevice(id);
  }
  for (const id of Array.from(remoteRoomPollTimers.keys())) {
    stopRemotePolling(id);
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  if (listeners.size === 1) {
    /* Load the first rows at once, in parallel with the stream. */
    lastOnlineChatKey = "";
    syncRemoteRooms();
    devicesUnsub = subscribeOnlineDevices(syncRemoteRooms);
    void poll(false);
    ensureStream();
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      releaseStream();
      releaseAllRemoteStreams();
      if (devicesUnsub) {
        devicesUnsub();
        devicesUnsub = null;
      }
      lastOnlineChatKey = "";
    }
  };
}

function getSnapshot(): RoomsState {
  return roomsState;
}

export function useRooms(): RoomsState {
  return useSyncExternalStore(subscribe, getSnapshot);
}

/* Reloads the room rows now, for example after a team was created or saved
   (spec 47 New group room, Room settings). */
export function refreshRooms(): Promise<void> {
  return poll();
}

/* The Chats list's in-page Try again: show the loading state while the retry
   runs, then the rows or the error card again. */
export function retryRooms(): Promise<void> {
  setState({ loading: true, error: false });
  return poll();
}

/* The one rule for "Needs you": a room is waiting on the owner when its
   presence is waiting or reports a problem. The Chats filter and count and
   the sidebar badge read this. */
export function roomNeedsYou(row: RoomRow): boolean {
  const state = row.presence ? row.presence.state : "";
  return state === "waiting" || state === "problem";
}

/* Spec 100: pins an agent or a group in the sidebar; the row changes at once
   and goes back when the server refuses. */
export async function setRoomPinned(name: string, pinned: boolean): Promise<void> {
  const before = roomsState.byName[name]?.pinned_at || 0;
  patchRoom(name, { pinned_at: pinned ? Date.now() : 0 });
  try {
    const result = await pinRoom(name, pinned);
    patchRoom(name, { pinned_at: result.pinned_at });
  } catch {
    patchRoom(name, { pinned_at: before });
  }
}

/* Tests reset the shared store between cases. */
export function resetRoomsStore(): void {
  clearSlowTimer();
  stopPolling();
  if (stream) {
    stream.close();
    stream = null;
  }
  roomsEventSeen = false;
  releaseAllRemoteStreams();
  localRoomRows = [];
  remoteRoomRows.clear();
  remoteRoomConnGen.clear();
  remoteRoomVersion.clear();
  lastOnlineChatKey = "";
  roomsState = { rows: [], byName: {}, connected: false, loading: true, error: false };
}

/* The shared room list can still predate the new agent when the route
   changes. Refresh it immediately instead of waiting for a stream event. */
export function openCreatedAgentRoom(name: string, restartRequired = false): void {
  void refreshRooms();
  window.location.hash = "#/chats/" + encodeURIComponent(name) + (restartRequired ? "?restart=1" : "");
}

/* Spec 85 REQ-ARC-007/008/011: patch one row in place after an archive or a
   clear, so the list reflects the change at once (an optimistic update). The
   live stream sends the authoritative `room` event shortly after. */
export function patchRoom(
  name: string,
  patch: Partial<RoomRow>,
  device?: string
): void {
  const targetKey = device ? `${device}~${name}` : name;
  let matched = false;
  if (device) {
    const list = remoteRoomRows.get(device);
    if (list && list.some((row) => row.name === name)) {
      remoteRoomRows.set(
        device,
        list.map((row) => (row.name === name ? { ...row, ...patch } : row))
      );
      matched = true;
    }
  } else if (localRoomRows.some((row) => row.name === name)) {
    localRoomRows = localRoomRows.map((row) =>
      row.name === name ? { ...row, ...patch } : row
    );
    matched = true;
  }
  if (matched) {
    publishRows();
    return;
  }
  if (!roomsState.rows.some((row) => roomKey(row) === targetKey)) {
    return;
  }
  const rows = roomsState.rows.map((row) =>
    roomKey(row) === targetKey ? { ...row, ...patch } : row
  );
  setState({ rows, byName: indexRows(rows) });
}
