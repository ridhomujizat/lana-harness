import { createContext, createElement, useContext, useSyncExternalStore } from "react";
import type { ReactNode } from "react";
import { scopeKey } from "../api/orchestration";
import type { OrchestrationProfile, TaskScope } from "../api/orchestration";

/* Saved profiles are named per scope. Task views read their labels and logos
   from here, so a raw profile ID never has to be parsed as an agent ID. */

export interface TaskProfile {
  name: string;
  executor: string;
  agent_name: string;
}

const scopes = new Map<string, Map<string, TaskProfile>>();
const listeners = new Set<() => void>();
let version = 0;

function keyOf(scope: TaskScope | string): string {
  return typeof scope === "string" ? scope : scopeKey(scope);
}

function changed(): void {
  version += 1;
  for (const listener of [...listeners]) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function snapshot(): number {
  return version;
}

export function setScopeProfiles(scope: TaskScope | string, list: readonly OrchestrationProfile[]): void {
  const map = new Map<string, TaskProfile>();
  for (const profile of list) {
    if (!profile.id) continue;
    const executor = (profile.executor || "").trim();
    const agentName = (profile.agent_name || "").trim();
    map.set(profile.id, {
      name: profile.name || profile.id,
      executor,
      agent_name: agentName,
    });
  }
  /* A native Lana agent can be named in a task by its agent name instead of
     its profile ID; point both names at the same saved profile. */
  for (const profile of list) {
    const info = profile.id ? map.get(profile.id) : undefined;
    if (!info || !info.agent_name || info.executor.toLowerCase() !== "lana" || map.has(info.agent_name)) continue;
    map.set(info.agent_name, info);
  }
  scopes.set(keyOf(scope), map);
  changed();
}

export function clearScopeProfiles(scope: TaskScope | string): void {
  if (scopes.delete(keyOf(scope))) changed();
}

export function scopeProfile(scope: TaskScope | string, id: string): TaskProfile | undefined {
  const key = keyOf(scope);
  if (!key || !id) return undefined;
  return scopes.get(key)?.get(id);
}

const ScopeContext = createContext("");

export function TaskScopeProvider({
  scope,
  children,
}: {
  scope: TaskScope | null | undefined;
  children: ReactNode;
}) {
  return createElement(ScopeContext.Provider, { value: scope ? scopeKey(scope) : "" }, children);
}

export function useTaskScopeKey(): string {
  return useContext(ScopeContext);
}

export function useProfilesVersion(): number {
  return useSyncExternalStore(subscribe, snapshot, snapshot);
}

export function useTaskProfile(id: string): TaskProfile | undefined {
  const key = useTaskScopeKey();
  useProfilesVersion();
  return scopeProfile(key, id);
}
