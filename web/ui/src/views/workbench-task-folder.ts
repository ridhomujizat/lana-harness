import { useEffect, useSyncExternalStore } from "react";
import { request } from "../api/client";
import { devicePath } from "../api/devices";

/* A step of a Lana task works in a folder like
   <parent>/.lana-worktrees/<repo>/task_06hb…-design-1798…: its name says
   nothing to the owner. The server knows the project and the task behind it. */
export interface TaskFolder {
  dir: string;
  project_id?: string;
  project?: string;
  task_id: string;
  key: string;
  title: string;
  taken_over: boolean;
}

const WORKTREE = /^.*\/\.lana-worktrees\/[^/]+\/task_[^/]+/;
const REFRESH_MS = 10_000;

let known: Record<string, TaskFolder> = {};
const listeners = new Set<() => void>();
const subscribe = (fn: () => void) => {
  listeners.add(fn);
  return () => void listeners.delete(fn);
};
const read = () => known;

/* The task worktree that holds a path, "" outside one. */
export function taskWorktree(path: string): string {
  return WORKTREE.exec(path)?.[0] ?? "";
}

/* "Rutin · RUT-2" for a task worktree and every folder in it. */
export function taskFolderLabel(path: string): string {
  const folder = known[taskWorktree(path)];
  return folder ? [folder.project, folder.key].filter(Boolean).join(" · ") : "";
}

/* The task on its project's page. */
export function taskLink(folder: TaskFolder): string {
  return "#/projects/" + encodeURIComponent(folder.project_id ?? "") + "/tasks?task=" + encodeURIComponent(folder.task_id);
}

export function setTaskFolders(folders: TaskFolder[]) {
  const next = { ...known, ...Object.fromEntries(folders.map((f) => [f.dir, f])) };
  if (JSON.stringify(next) === JSON.stringify(known)) return;
  known = next;
  listeners.forEach((fn) => fn());
}

export function useTaskFolder(path: string): TaskFolder | undefined {
  return useSyncExternalStore(subscribe, read, read)[taskWorktree(path)];
}

/* Names the task worktrees among the paths of each laptop, and keeps them
   fresh: giving the work back happens on another page or laptop. */
export function useTaskFolders(paths: { path: string; device?: string }[]) {
  useSyncExternalStore(subscribe, read, read);
  const wanted = paths.map(({ path, device }) => (taskWorktree(path) ? (device ?? "") + "\n" + taskWorktree(path) : "")).filter(Boolean);
  const key = [...new Set(wanted)].sort().join("\0");
  useEffect(() => {
    if (!key) return undefined;
    const byDevice = new Map<string, string[]>();
    for (const entry of key.split("\0")) {
      const [device = "", dir = ""] = entry.split("\n");
      byDevice.set(device, [...(byDevice.get(device) ?? []), dir]);
    }
    const load = () => {
      if (document.hidden) return;
      for (const [device, dirs] of byDevice) {
        const query = dirs.map((dir) => "dir=" + encodeURIComponent(dir)).join("&");
        request<{ folders: TaskFolder[] }>("GET", devicePath(device || undefined, "/v1/workbench/task-folders?" + query))
          .then((r) => setTaskFolders(r.folders ?? []))
          .catch(() => {}); // An older Lana keeps the plain folder names.
      }
    };
    load();
    const timer = window.setInterval(load, REFRESH_MS);
    document.addEventListener("visibilitychange", load);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", load);
    };
  }, [key]);
}
