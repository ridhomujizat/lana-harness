import { useSyncExternalStore } from "react";

function subscribe(notify: () => void) {
  document.addEventListener("visibilitychange", notify);
  return () => document.removeEventListener("visibilitychange", notify);
}

const inactive = () => () => {};
const visible = () => !document.hidden;
const off = () => false;

/** Suspend UI timers and optional polling without subscribing every historical row. */
export function useVisibleActivity(enabled: boolean): boolean {
  return useSyncExternalStore(enabled ? subscribe : inactive, enabled ? visible : off, off);
}
