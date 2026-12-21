import { useEffectEvent, useLayoutEffect, useSyncExternalStore } from "react";
import { compactSession, type CompactSessionResponse } from "../api/turns";

type Outcome = { result: CompactSessionResponse } | { error: unknown };

function compactionKey(session: string, device?: string): string {
  return device ? `${device}~${session}` : session;
}

// Navigation can unmount every view of a session while its request is running.
const pending = new Set<string>();
const listeners = new Set<() => void>();
const completions = new Set<(key: string, outcome: Outcome) => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useCompaction(
  session: string,
  onComplete: (outcome: Outcome) => void,
  device?: string
) {
  const complete = useEffectEvent(onComplete);
  const key = session ? compactionKey(session, device) : "";
  useLayoutEffect(() => {
    function receive(id: string, outcome: Outcome) {
      if (id === key) complete(outcome);
    }
    completions.add(receive);
    return () => { completions.delete(receive); };
  }, [key]);

  return useSyncExternalStore(subscribe, () => Boolean(key) && pending.has(key));
}

export async function startCompaction(session: string, device?: string) {
  if (!session) return;
  const key = compactionKey(session, device);
  if (pending.has(key)) return;
  pending.add(key);
  listeners.forEach((listener) => listener());

  let outcome: Outcome;
  try {
    outcome = {
      result: await (device ? compactSession(session, device) : compactSession(session)),
    };
  } catch (error) {
    outcome = { error };
  }
  pending.delete(key);
  listeners.forEach((listener) => listener());
  completions.forEach((receive) => receive(key, outcome));
}
