import { useCallback, useEffect, useMemo, useState } from "react";
import { request } from "../api/client";
import { hasDeviceFeature, useOnlineDevices } from "../api/devices";
import { getKnowledgeGraph, getKnowledgePages } from "../api/knowledge";
import { resourceFailure } from "../api/knowledge-resource";
import { EMPTY_LIBRARY } from "./knowledge-model";
import type { Library, MemoryNote, MemoryProject, SourceItem } from "./knowledge-model";

/* Spec 96: everything the file tree lists. Each part loads on its own, so one
   that fails never hides the others, and a refresh keeps the last data. */

const PENDING_MS = 5000;
const FOCUS_MS = 15000;
const LAPTOP_PAGES = 500;
const base = "/v1/knowledge/";

export function useKnowledgeLibrary(version: number): Library & { refresh: () => void } {
  const [library, setLibrary] = useState<Library>(EMPTY_LIBRARY);
  const [again, setAgain] = useState(0);
  const refresh = useCallback(() => setAgain((n) => n + 1), []);
  const devices = useOnlineDevices().filter((device) => hasDeviceFeature(device, "knowledge"));
  const laptops = devices.map((device) => device.id).join(",");

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer = 0;
    const put = (change: (current: Library) => Partial<Library>) => {
      if (!signal.aborted) setLibrary((current) => ({ ...current, ...change(current) }));
    };
    const get = <T,>(path: string) => request<T>("GET", base + path, undefined, { signal });

    const loadGraph = () => {
      getKnowledgeGraph("all", true, false)
        .then((data) => put(() => ({ graph: { data } })))
        .catch((e) => put((now) => ({ graph: { data: now.graph.data, ...resourceFailure(e) } })));
    };
    loadGraph();

    let queued = 0;
    const loadSources = () => {
      get<SourceItem[]>("sources")
        .then((data) => {
          const list = Array.isArray(data) ? data : [];
          put(() => ({ sources: { data: list } }));
          /* A queued source turns into pages within a minute or so. */
          const waiting = list.filter((item) => item.status === "pending").length;
          if (signal.aborted) return;
          if (waiting < queued) loadGraph();
          queued = waiting;
          if (waiting) timer = window.setTimeout(loadSources, PENDING_MS);
        })
        .catch((e) => put((now) => ({ sources: { data: now.sources.data, ...resourceFailure(e) } })));
    };
    loadSources();

    get<MemoryProject[]>("memory/projects")
      .then((data) => {
        const list = Array.isArray(data) ? data : [];
        put((now) => ({
          projects: { data: list },
          notes: Object.fromEntries(list.map(({ id }) => [id, now.notes[id] || {}])),
        }));
        for (const { id } of list) {
          get<MemoryNote[]>("memory/notes?" + new URLSearchParams({ project: id }))
            .then((notes) => put((now) => ({
              notes: { ...now.notes, [id]: { data: Array.isArray(notes) ? notes : [] } },
            })))
            .catch((e) => put((now) => ({
              notes: { ...now.notes, [id]: { data: now.notes[id]?.data, ...resourceFailure(e) } },
            })));
        }
      })
      .catch((e) => put((now) => ({ projects: { data: now.projects.data, ...resourceFailure(e) } })));

    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [version, again]);

  /* Pages of linked laptops, only while they are online. */
  const [remote, setRemote] = useState<Library["laptops"]>([]);
  useEffect(() => {
    let alive = true;
    Promise.all(
      laptops.split(",").filter(Boolean).map((id) =>
        getKnowledgePages("all", "", LAPTOP_PAGES, id)
          .then((list) => ({ id, name: "", pages: Array.isArray(list.pages) ? list.pages : [] }))
          .catch(() => ({ id, name: "", pages: [] }))
      )
    ).then((list) => {
      if (alive) setRemote(list);
    });
    return () => {
      alive = false;
    };
  }, [laptops, version, again]);

  /* Agents write while Lana is in the background: look again on return. */
  useEffect(() => {
    let last = Date.now();
    const onFocus = () => {
      if (Date.now() - last < FOCUS_MS) return;
      last = Date.now();
      refresh();
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [refresh]);

  const names = devices.map((device) => device.id + "\n" + device.name).join("\t");
  return useMemo(() => {
    const online = new Map(names.split("\t").map((item) => item.split("\n") as [string, string]));
    return {
      ...library,
      laptops: remote.flatMap((item) => {
        const name = online.get(item.id);
        return name ? [{ ...item, name }] : [];
      }),
      refresh,
    };
  }, [library, remote, names, refresh]);
}
