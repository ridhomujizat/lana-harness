import { useEffectEvent, useLayoutEffect, useSyncExternalStore } from "react";
import { compactSession, type CompactSessionResponse } from "../api/turns";

type Outcome = { result: CompactSessionResponse } | { error: unknown };

// Navigation can unmount every view of a session while its request is running.
const pending = new Set<string>();
const listeners = new Set<() => void>();
const completions = new Set<(session: string, outcome: Outcome) => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useCompaction(session: string, onComplete: (outcome: Outcome) => void) {
  const complete = useEffectEvent(onComplete);
  useLayoutEffect(() => {
    function receive(id: string, outcome: Outcome) {
      if (id === session) complete(outcome);
    }
    completions.add(receive);
    return () => { completions.delete(receive); };
  }, [session]);

  return useSyncExternalStore(subscribe, () => pending.has(session));
}

export async function startCompaction(session: string) {
  if (!session || pending.has(session)) return;
  pending.add(session);
  listeners.forEach((listener) => listener());

  let outcome: Outcome;
  try {
    outcome = { result: await compactSession(session) };
  } catch (error) {
    outcome = { error };
  }
  pending.delete(session);
  listeners.forEach((listener) => listener());
  completions.forEach((receive) => receive(session, outcome));
}
