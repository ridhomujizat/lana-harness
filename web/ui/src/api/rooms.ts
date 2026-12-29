import { queryString, request } from "./client";
import { devicePath } from "./devices";
import { isSharedEventBusEnabled, subscribeEventTopic } from "./event-bus";
import { rememberAvatar, rememberAvatars } from "../lib/avatar-store";
import type { AvatarDoc } from "../lib/pixel-avatar";
import type { UploadedAttachment } from "./attachments";
import type { WorkflowCommandReply } from "./turns";
import { watchVisibility } from "./visibility";

/* Room calls of API-ROOM-001 to API-ROOM-005 and API-ROOM-008. Types are
   written by hand from the Go JSON structs. */

/* The shared presence object of API-ROOM-001 and API-ROOM-008. */
export interface Presence {
  state: string;
  label: string;
  since: number;
  session_id: string;
  /* Spec 94: the project of the session in session_id ("" = not in a project). */
  project?: string;
  /* Spec 94: the agent of the root session of the project chat (set with project). */
  project_agent?: string;
  /* Spec 94: the id of the root session of the project chat (set with project). */
  project_session_id?: string;
}

/* One API-ROOM-001 row: an agent or a team with its live state. */
export interface RoomRow {
  name: string;
  kind: string;
  title: string;
  /* Spec 47 team work: what an agent can do ("web", "files"…). */
  can?: string[];
  /* A team's conversation mode: "group" (everyone talks) or "lead". */
  mode?: string;
  /* display_name is the human name, "" when unset (falls back to name). */
  display_name?: string;
  color: string;
  /* Spec 62: the saved or default pixel avatar of the agent or team. */
  avatar?: AvatarDoc;
  avatar_source?: "saved" | "default";
  members: string[];
  lead: string;
  presence: Presence;
  last_message: RoomLastMessage | null;
  unread: number;
  turns_7d: number;
  last_active_at: number;
  /* Spec 85 REQ-ARC-004: the archive/clear state of the room, 0 when unset. */
  archived_at?: number;
  cleared_at?: number;
  /* Spec 100: when it was pinned to the sidebar, 0 or absent when it is not. */
  pinned_at?: number;
  /* Spec 95: set only on rooms loaded from a linked online laptop. */
  device?: string;
  deviceName?: string;
}

export interface RoomLastMessage {
  role: string;
  agent: string;
  preview: string;
  at: number;
  session_id: string;
  channel: string;
}

/* One API-ROOM-002 segment: a top-level session inside a room. */
export interface Segment {
  session_id: string;
  channel: string;
  address: string;
  created_at: number;
  updated_at: number;
  turn_count: number;
  status: string;
  /* Spec 94: the project this topic runs in ("" = the agent's Desk). */
  project?: string;
}

export interface RoomSegmentsParams {
  before?: number;
  limit?: number;
  /* Spec 94: only this project's segments ("none" = no-project segments). */
  project?: string;
}

export interface RoomSegmentsResponse {
  segments: Segment[];
  has_more: boolean;
}

/* The running turn of an agent overview (API-ROOM-008 `now`). */
export interface OverviewStep {
  name: string;
  status: string;
  at: number;
}

export interface OverviewNow {
  session_id: string;
  turn_id: string;
  started_at: number;
  steps: OverviewStep[];
}

export interface OverviewActivity {
  kind: string;
  title: string;
  detail: string;
  at: number;
  session_id: string;
}

export interface OverviewDay {
  day: string;
  turns: number;
}

export interface OverviewWeek {
  days: OverviewDay[];
  turns: number;
  questions: number;
  notes: number;
  tokens: number;
}

export interface OverviewChannel {
  channel: string;
  match: string;
}

export interface OverviewLooksAfter {
  channels: OverviewChannel[];
  teams: string[];
}

/* API-ROOM-008: the alive agent profile payload. */
export interface AgentOverview {
  name: string;
  kind: string;
  title: string;
  color: string;
  /* Spec 62: the saved or default pixel avatar of the agent or team. */
  avatar?: AvatarDoc;
  avatar_source?: "saved" | "default";
  persona_line: string;
  created_at: number;
  presence: Presence;
  now: OverviewNow | null;
  activity: OverviewActivity[];
  week: OverviewWeek;
  memory: { entries: string[]; total: number };
  /* Spec 46 API-DKN-008: the agent's domain knowledge; older daemons leave it
     out. weeks holds 8 weekly counts, oldest first. */
  knowledge?: OverviewKnowledge;
  job: string;
  looks_after: OverviewLooksAfter;
}

export interface OverviewKnowledge {
  available: boolean;
  pages: number;
  changed_7d: number;
  weeks: number[];
  recent: { title: string; path: string; updated: string }[];
}

export interface SendRoomRequest {
  text: string;
  session_id?: string;
  attachments?: string[];
  new_topic?: boolean;
  /* API-ROOM-003: the seq of the automation message this send replies to. */
  reply_to?: number;
  /* API-RDS-013: ask the lead to open a discussion. */
  discuss?: boolean;
  /* Spec 94: the project to run in ("" = the agent's Desk). Omitted keeps the
     old behavior (the newest session, any project). */
  project?: string;
}

export interface SendRoomResponse {
  session_id: string;
  created: boolean;
  turn: string;
  turn_id?: string;
  /* API-WF-021: set when the text was a workflow chat command. */
  command?: WorkflowCommandReply;
}

export interface UploadRoomAttachmentsOptions {
  newTopic?: boolean;
  project?: string | null;
  /* Aborts an in-flight upload when its chip is cancelled. */
  signal?: AbortSignal;
}

export interface UploadRoomAttachmentsResponse {
  session_id: string;
  created: boolean;
  attachments: UploadedAttachment[];
}

/* API-ROOM-009 (contract 1B): upload files into the room's current web
   session, or create one under the room lock. The returned session_id is the
   session the first message send targets. */
export function uploadRoomAttachments(
  name: string,
  files: File[],
  opts?: UploadRoomAttachmentsOptions,
  device?: string
): Promise<UploadRoomAttachmentsResponse> {
  const form = new FormData();
  for (const file of files) {
    form.append("files", file, file.name);
  }
  if (opts && opts.newTopic) {
    form.append("new_topic", "true");
  }
  /* "" is present-but-empty: the room endpoint reads it as no project. */
  if (opts && opts.project !== undefined && opts.project !== null) {
    form.append("project", opts.project);
  }
  return request<UploadRoomAttachmentsResponse>(
    "POST",
    devicePath(device, "/v1/rooms/" + encodeURIComponent(name) + "/attachments"),
    form,
    opts && opts.signal ? { signal: opts.signal } : undefined
  ).then((response) => ({
    session_id: (response && response.session_id) || "",
    created: Boolean(response && response.created),
    attachments: (response && response.attachments) || [],
  }));
}

export interface MarkRoomReadResponse {
  read_at: number;
}

export function listRooms(device?: string): Promise<RoomRow[]> {
  return request<{ rooms: RoomRow[] }>("GET", devicePath(device, "/v1/rooms")).then((response) => {
    const rows = (response && response.rooms) || [];
    rememberAvatars(rows, device);
    return rows;
  });
}

export function roomSegments(
  name: string,
  params?: RoomSegmentsParams,
  device?: string
): Promise<RoomSegmentsResponse> {
  return request<RoomSegmentsResponse>(
    "GET",
    devicePath(device, "/v1/rooms/" + encodeURIComponent(name) + "/segments" + queryString(params))
  );
}

/* API-ROOM-003: send to the room's current web session. The attachments key is
   sent only when there are paths, as in sendMessage. */
export function sendToRoom(
  name: string,
  body: SendRoomRequest,
  device?: string
): Promise<SendRoomResponse> {
  const attachments = body.attachments || [];
  const payload: SendRoomRequest = { text: body.text };
  if (body.session_id) payload.session_id = body.session_id;
  if (body.discuss) payload.discuss = true;
  if (attachments.length > 0) {
    payload.attachments = attachments;
  }
  if (body.new_topic) {
    payload.new_topic = true;
  }
  if (body.reply_to && body.reply_to > 0) {
    payload.reply_to = body.reply_to;
  }
  /* Spec 94: "" is a real target (the Desk), so only undefined is left out. */
  if (body.project !== undefined) {
    payload.project = body.project;
  }
  return request<SendRoomResponse>(
    "POST",
    devicePath(device, "/v1/rooms/" + encodeURIComponent(name) + "/messages"),
    payload
  );
}

export function markRoomRead(name: string, device?: string): Promise<MarkRoomReadResponse> {
  return request<MarkRoomReadResponse>(
    "POST",
    devicePath(device, "/v1/rooms/" + encodeURIComponent(name) + "/read")
  );
}

export interface ArchiveRoomResponse {
  archived_at: number;
}

export interface ClearRoomResponse {
  cleared_at: number;
  previous: number;
}

/* Spec 85 REQ-ARC-002: archive (true) or unarchive (false) a room. The agent
   named "lana" cannot be archived (the server answers 409 room_not_archivable). */
export function archiveRoom(
  name: string,
  archived: boolean
): Promise<ArchiveRoomResponse> {
  return request<ArchiveRoomResponse>(
    "POST",
    "/v1/rooms/" + encodeURIComponent(name) + "/archive",
    { archived }
  );
}

/* Spec 100: pin (true) or unpin (false) a room in the sidebar. */
export function pinRoom(name: string, pinned: boolean): Promise<{ pinned_at: number }> {
  return request<{ pinned_at: number }>("POST", "/v1/rooms/" + encodeURIComponent(name) + "/pin", { pinned });
}

/* Spec 85 REQ-ARC-003: clear the room timeline ({}), or undo a clear with
   {restore: previous}. Clearing deletes nothing. */
export function clearRoom(
  name: string,
  restore?: number
): Promise<ClearRoomResponse> {
  const payload: { restore?: number } = {};
  if (restore !== undefined) {
    payload.restore = restore;
  }
  return request<ClearRoomResponse>(
    "POST",
    "/v1/rooms/" + encodeURIComponent(name) + "/clear",
    payload
  );
}

export function getAgentOverview(name: string, device?: string): Promise<AgentOverview> {
  return request<AgentOverview>(
    "GET",
    devicePath(device, "/v1/agents/" + encodeURIComponent(name) + "/overview")
  ).then((data) => {
    rememberAvatar(data, device);
    return data;
  });
}

export interface RoomsStreamHandlers {
  onRooms: (rows: RoomRow[]) => void;
  onRoom: (row: RoomRow) => void;
  onState?: (connected: boolean) => void;
  /* Spec 95: open the rooms SSE stream on a linked laptop through the proxy. */
  device?: string;
}

export interface RoomsStream {
  close: () => void;
}

/* API-ROOM-005: GET /v1/rooms/stream, modelled on openStream in client.ts. The
   reader reconnects after 1 s, handles `rooms`, `room` and `shutdown`, and
   ignores the `: ping` comments. On connect the server sends one full `rooms`
   event, then a `room` event per changed row. */
export function openRoomsStream(handlers: RoomsStreamHandlers): RoomsStream {
  if (isSharedEventBusEnabled()) {
    const topic = handlers.device ? `remote_rooms:${handlers.device}` : "rooms";
    const unsub = subscribeEventTopic(topic, {
      onReady() {
        handlers.onState?.(true);
      },
      onEvent(eventName, payload) {
        if (eventName === "rooms") {
          const rows =
            payload && typeof payload === "object"
              ? (payload as { rooms?: RoomRow[] }).rooms
              : undefined;
          if (Array.isArray(rows)) {
            rememberAvatars(rows, handlers.device);
            handlers.onRooms(rows);
          }
          return;
        }
        if (eventName === "room") {
          if (payload && typeof payload === "object") {
            rememberAvatar(payload as RoomRow, handlers.device);
            handlers.onRoom(payload as RoomRow);
          }
          return;
        }
        if (eventName === "shutdown") {
          handlers.onState?.(false);
        }
      },
      onError() {
        handlers.onState?.(false);
      },
      onDisconnect() {
        handlers.onState?.(false);
      },
    });
    return { close: unsub };
  }

  let closed = false;
  let controller: AbortController | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;

  /* A hidden tab releases its connection; the server sends a fresh `rooms`
     snapshot on the next connect, so the list is complete when it returns. */
  const visibility = watchVisibility({
    onRelease: () => {
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
        retryTimer = null;
      }
      controller?.abort();
    },
    onResume: () => {
      void connect();
    },
  });

  function scheduleReconnect(): void {
    if (closed || visibility.blocked()) {
      return;
    }
    if (handlers.onState) {
      handlers.onState(false);
    }
    retryTimer = setTimeout(connect, 1000);
  }

  function dispatchBlock(block: string): void {
    const lines = block.split("\n");
    let eventName = "message";
    const dataLines: string[] = [];
    for (const rawLine of lines) {
      const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
      if (!line || line.startsWith(":")) {
        continue;
      }
      const colon = line.indexOf(":");
      const field = colon >= 0 ? line.slice(0, colon) : line;
      let value = colon >= 0 ? line.slice(colon + 1) : "";
      if (value.startsWith(" ")) {
        value = value.slice(1);
      }
      if (field === "event") {
        eventName = value;
      } else if (field === "data") {
        dataLines.push(value);
      }
    }
    if (dataLines.length === 0) {
      return;
    }
    let payload: unknown;
    try {
      payload = JSON.parse(dataLines.join("\n"));
    } catch {
      return;
    }
    if (eventName === "rooms") {
      const rows =
        payload && typeof payload === "object"
          ? (payload as { rooms?: RoomRow[] }).rooms
          : undefined;
      if (Array.isArray(rows)) {
        rememberAvatars(rows, handlers.device);
        handlers.onRooms(rows);
      }
      return;
    }
    if (eventName === "room") {
      if (payload && typeof payload === "object") {
        rememberAvatar(payload as RoomRow, handlers.device);
        handlers.onRoom(payload as RoomRow);
      }
      return;
    }
    if (eventName === "shutdown" && handlers.onState) {
      handlers.onState(false);
    }
  }

  async function consume(response: Response): Promise<void> {
    if (!response.body) {
      scheduleReconnect();
      return;
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      while (!closed) {
        const result = await reader.read();
        if (result.done) {
          break;
        }
        buffer += decoder.decode(result.value, { stream: true });
        let index = buffer.indexOf("\n\n");
        while (index >= 0) {
          const block = buffer.slice(0, index);
          buffer = buffer.slice(index + 2);
          dispatchBlock(block);
          index = buffer.indexOf("\n\n");
        }
      }
    } catch {
      if (!closed && !visibility.blocked() && handlers.onState) {
        handlers.onState(false);
      }
    } finally {
      try {
        reader.releaseLock();
      } catch {
        /* The stream is already closed. */
      }
    }
    if (!closed) {
      scheduleReconnect();
    }
  }

  async function connect(): Promise<void> {
    if (closed || visibility.blocked()) {
      return;
    }
    controller = new AbortController();
    let response: Response;
    try {
      response = await fetch(devicePath(handlers.device, "/v1/rooms/stream"), {
        method: "GET",
        headers: { Accept: "text/event-stream" },
        credentials: "same-origin",
        signal: controller.signal,
      });
    } catch {
      if (!closed) {
        scheduleReconnect();
      }
      return;
    }
    if (!response.ok) {
      scheduleReconnect();
      return;
    }
    if (handlers.onState) {
      handlers.onState(true);
    }
    await consume(response);
  }

  void connect();

  return {
    close() {
      closed = true;
      visibility.close();
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
        retryTimer = null;
      }
      if (controller) {
        controller.abort();
      }
    },
  };
}
