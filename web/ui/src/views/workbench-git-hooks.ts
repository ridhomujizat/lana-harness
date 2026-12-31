import { useCallback, useEffect, useRef, useState } from "react";

import { useVisibleActivity } from "../lib/use-visible-activity";
import { errorMessage } from "../api/client";
import { getGitStatus, isGitInfo, resolveGitDirs, type GitResolved, type GitScope, type GitStatus } from "../api/workbench-git";
import { useWbDevice, wbKey } from "./workbench-device";

/* Spec 66 REQ-WG-070: the git worktree of each session directory, resolved in
   batches. A module cache keeps answers across remounts; directories are
   asked again after 30 s so a branch switch shows up. */

const RESOLVE_TTL_MS = 30_000;
const resolved = new Map<string, { at: number; value: GitResolved }>();

/* The folder a new tab opens in for a pane in `dir`: the repo's main checkout
   when `dir` is in a linked worktree, else `dir` itself (owner, 2026-12-23).
   Answers from the cache; a folder not resolved yet stays as it is. */
export function parentDir(dir: string, device?: string): string {
  const info = resolved.get(wbKey(dir, device))?.value;
  if (!isGitInfo(info) || info.main || !info.repo.endsWith("/.git")) return dir;
  return info.repo.slice(0, -"/.git".length) || dir;
}

/* `on` asks another laptop than the one on screen. */
export function useGitResolve(dirs: string[], on?: { device?: string }): { map: Record<string, GitResolved>; refresh: () => void; failed: boolean } {
  const shown = useWbDevice();
  const device = on ? on.device : shown;
  const [, setTick] = useState(0);
  const key = Array.from(new Set(dirs.filter(Boolean))).sort().join("\n");
  const [nonce, setNonce] = useState(0);
  const [failed, setFailed] = useState(false);
  const visible = useVisibleActivity(!!key);
  useEffect(() => {
    if (!visible) return;
    const list = key ? key.split("\n") : [];
    const now = Date.now();
    const stale = list.filter((d) => {
      const hit = resolved.get(wbKey(d, device));
      return !hit || now - hit.at > RESOLVE_TTL_MS || nonce > 0;
    });
    if (!stale.length) return;
    let cancelled = false;
    /* REQ-WG-070: debounced 300 ms; the contract allows 64 dirs per call. */
    const timer = window.setTimeout(() => {
      const batches: string[][] = [];
      for (let i = 0; i < stale.length; i += 64) batches.push(stale.slice(i, i + 64));
      Promise.all(batches.map((b) => resolveGitDirs(b, device)))
        .then((answers) => {
          if (cancelled) return;
          const at = Date.now();
          for (const a of answers) for (const [d, v] of Object.entries(a.dirs || {})) resolved.set(wbKey(d, device), { at, value: v });
          setFailed(false);
          setTick((t) => t + 1);
        })
        .catch(() => {
          if (cancelled) return;
          /* Nothing cached: the panel shows the reason and the next tick retries. */
          setFailed(true);
        });
    }, 300);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [device, key, nonce, visible]);
  /* Re-resolve on a timer so branch switches inside a session show up. */
  useEffect(() => {
    if (!visible) return;
    const timer = window.setInterval(() => setNonce((n) => n + 1), RESOLVE_TTL_MS);
    return () => window.clearInterval(timer);
  }, [visible]);
  const map: Record<string, GitResolved> = {};
  const list = key ? key.split("\n") : [];
  for (const d of list) {
    const hit = resolved.get(wbKey(d, device));
    if (hit) map[d] = hit.value;
  }
  const refresh = useCallback(() => setNonce((n) => n + 1), []);
  return { map, refresh, failed: failed && list.some((d) => !resolved.has(wbKey(d, device))) };
}

function pageVisible(): boolean {
  return typeof document === "undefined" || document.visibilityState !== "hidden";
}

/* REQ-WG-021: status polling with the ETag. intervalMs 0 fetches once. */
export function useGitStatus(
  worktree: string | null,
  scope: GitScope,
  intervalMs: number
): { data: GitStatus | null; error: string; loading: boolean; refresh: () => void } {
  const device = useWbDevice();
  const [data, setData] = useState<GitStatus | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [nonce, setNonce] = useState(0);
  const keyRef = useRef("");
  useEffect(() => {
    const key = (device ?? "") + "\n" + (worktree || "") + "\n" + scope;
    if (keyRef.current !== key) {
      keyRef.current = key;
      setData(null);
      setError("");
    }
    if (!worktree) return;
    let cancelled = false;
    let timer: number | undefined;
    const tick = (first: boolean) => {
      if (!first && !pageVisible()) {
        timer = window.setTimeout(() => tick(false), intervalMs);
        return;
      }
      if (first) setLoading(true);
      getGitStatus(worktree, scope, device)
        .then((s) => {
          if (cancelled) return;
          setData(s);
          setError("");
        })
        .catch((err) => {
          if (!cancelled) setError(errorMessage(err));
        })
        .finally(() => {
          if (cancelled) return;
          setLoading(false);
          if (intervalMs > 0) timer = window.setTimeout(() => tick(false), intervalMs);
        });
    };
    tick(true);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [worktree, scope, intervalMs, nonce, device]);
  const refresh = useCallback(() => setNonce((n) => n + 1), []);
  return { data, error, loading, refresh };
}

/* Per-browser preferences of the panel (REQ-WG-062), never the shared
   layout document. */
export function readPref<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  try {
    const v = window.localStorage.getItem(key);
    return v && (allowed as readonly string[]).includes(v) ? (v as T) : fallback;
  } catch {
    return fallback;
  }
}

export function savePref(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    /* Storage is optional. */
  }
}
