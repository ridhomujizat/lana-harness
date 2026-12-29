import { useEffect, useMemo, useState } from "react";
import type { RoomRow } from "../api/rooms";
import { listProjects } from "../api/projects";

/* Spec 94 REQ-PJ-036: project id -> name per device, shared by the chat lists
   and the floating agent. A row shows only the resolved name, never the id. */

let namesByDevice = new Map<string, Record<string, string>>();
const inflight = new Map<string, Promise<void>>();
const refetched = new Set<string>();
let generation = 0;

function requestNames(deviceKey: string, fresh: boolean): Promise<void> {
  const pending = inflight.get(deviceKey);
  if (pending) {
    return pending;
  }
  const gen = generation;
  const request = deviceKey ? listProjects(undefined, deviceKey) : listProjects();
  const task = request
    .then((projects) => {
      if (gen !== generation) {
        return;
      }
      const names: Record<string, string> = fresh ? { ...(namesByDevice.get(deviceKey) || {}) } : {};
      for (const entry of projects || []) {
        names[entry.id] = entry.name;
      }
      namesByDevice.set(deviceKey, names);
    })
    .catch(() => undefined)
    .finally(() => {
      if (gen === generation) {
        inflight.delete(deviceKey);
      }
    });
  inflight.set(deviceKey, task);
  return task;
}

/* Tests reset the module cache between cases. */
export function resetProjectNamesCache(): void {
  generation += 1;
  namesByDevice = new Map();
  inflight.clear();
  refetched.clear();
}

export function useProjectNames(rows: RoomRow[]): (row: RoomRow) => string {
  const [, setVersion] = useState(0);
  const needKey = useMemo(() => {
    const pairs = new Set<string>();
    for (const row of rows) {
      const project = row.presence ? row.presence.project || "" : "";
      if (project) {
        pairs.add((row.device || "") + "\0" + project);
      }
    }
    return Array.from(pairs).sort().join("\n");
  }, [rows]);

  useEffect(() => {
    if (!needKey) {
      return undefined;
    }
    /* One request per device: the first load when the device has no cache
       yet, or a single refresh when a cached device lacks a newer project. */
    const devices = new Map<string, boolean>();
    for (const pair of needKey.split("\n")) {
      const sep = pair.indexOf("\0");
      const deviceKey = pair.slice(0, sep);
      const id = pair.slice(sep + 1);
      const names = namesByDevice.get(deviceKey);
      if (!names) {
        if (!devices.has(deviceKey)) {
          devices.set(deviceKey, false);
        }
        continue;
      }
      if (names[id] === undefined && !refetched.has(pair)) {
        refetched.add(pair);
        if (!devices.has(deviceKey)) {
          devices.set(deviceKey, true);
        }
      }
    }
    if (devices.size === 0) {
      return undefined;
    }
    const requests: Promise<void>[] = [];
    for (const [deviceKey, fresh] of devices) {
      requests.push(requestNames(deviceKey, fresh));
    }
    let alive = true;
    void Promise.all(requests).then(() => {
      if (alive) {
        setVersion((value) => value + 1);
      }
    });
    return () => {
      alive = false;
    };
  }, [needKey]);

  return (row: RoomRow) => {
    const project = row.presence ? row.presence.project || "" : "";
    if (!project) {
      return "";
    }
    const names = namesByDevice.get(row.device || "");
    return names ? names[project] || "" : "";
  };
}
