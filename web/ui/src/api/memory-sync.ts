import { queryString, request } from "./client";

/* Spec 97: shared memory sync between linked laptops (API-MSY-010 to 014). */

export type MemorySyncState = "synced" | "pending" | "offline" | "conflict";

export interface MemorySyncDevice {
  id: string;
  name: string;
  state: MemorySyncState;
  pending: number;
  last_sync?: string;
  /* Ready to show; empty when synced. */
  message: string;
}

export interface MemorySyncHeld {
  id: string;
  reason: "credential" | "invalid";
}

export interface MemorySyncConflict {
  id: string;
  description: string;
}

export interface MemorySyncProject {
  id: string;
  /* The switch of the project. It has no effect while sync is off for all. */
  sync: boolean;
  held: MemorySyncHeld[];
  conflicts: MemorySyncConflict[];
  devices: MemorySyncDevice[];
}

export interface MemorySyncStatus {
  enabled: boolean;
  self: { id: string; name: string };
  devices: { id: string; name: string; online: boolean }[];
  projects: MemorySyncProject[];
}

export type MemorySyncChange =
  | { enabled: boolean }
  | { project: string; sync: boolean };

export interface MemoryVersion {
  /* "deleted" for a deleted version. */
  revision: string;
  device_name: string;
  time: string;
  deleted: boolean;
  /* The version in the note file. */
  current: boolean;
  description: string;
  body: string;
}

export function getMemorySync(signal?: AbortSignal): Promise<MemorySyncStatus> {
  return request<MemorySyncStatus>("GET", "/v1/memory/sync", undefined, { signal });
}

export function putMemorySync(change: MemorySyncChange): Promise<MemorySyncStatus> {
  return request<MemorySyncStatus>("PUT", "/v1/memory/sync", change);
}

export function syncMemoryNow(): Promise<unknown> {
  return request<unknown>("POST", "/v1/memory/sync/now");
}

export function getMemoryConflict(
  project: string,
  id: string,
  signal?: AbortSignal
): Promise<{ versions: MemoryVersion[] }> {
  return request<{ versions: MemoryVersion[] }>(
    "GET",
    "/v1/memory/sync/conflict" + queryString({ project, id }),
    undefined,
    { signal }
  );
}

/* A 409 means that the versions are no longer the ones in seen. */
export function resolveMemoryConflict(choice: {
  project: string;
  id: string;
  keep: string;
  seen: string[];
}): Promise<unknown> {
  return request<unknown>("POST", "/v1/memory/sync/resolve", choice);
}
