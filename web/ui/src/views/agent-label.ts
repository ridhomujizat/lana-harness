import { useCallback } from "react";
import type { RoomRow } from "../api/rooms";
import { useRooms } from "./presence";

/* An agent has an ID name (config key, URL, home folder, @mention) and an
   optional display name such as "Research Assistant". The UI shows the display name
   and falls back to the ID name. */

/* MAX_DISPLAY_NAME mirrors the config rule of agents.<name>.display_name. */
export const MAX_DISPLAY_NAME = 40;

/* AGENT_ID_RULE mirrors agenthome.ValidName. */
export const AGENT_ID_RULE = /^[a-z][a-z0-9_-]{0,31}$/;

export const AGENT_ID_HINT =
  "Start with a letter. Use lowercase letters, digits, dashes, or underscores, at most 32 characters.";

/* displayLabel picks the display name of one record, else its ID name. */
export function displayLabel(
  record: { name?: string; display_name?: string } | null | undefined
): string {
  if (!record) {
    return "";
  }
  const display = (record.display_name || "").trim();
  return display || record.name || "";
}

/* agentLabel resolves an ID name (or composite "<device>~<name>" lookup key)
   through the room rows. Composite device prefixes are stripped on fallback so
   internal device IDs never appear as agent names. */
export function agentLabel(
  name: string | null | undefined,
  byName: Record<string, RoomRow>
): string {
  if (!name) {
    return "";
  }
  const row = byName[name];
  const display = row && row.display_name ? row.display_name.trim() : "";
  if (display) {
    return display;
  }
  if (row && row.name) {
    return row.name;
  }
  const sep = name.indexOf("~");
  return sep >= 0 ? name.slice(sep + 1) : name;
}

/* useAgentLabel returns a resolver that maps an ID name to its display name.
   It reads the shared rooms store, so it costs no extra request. */
export function useAgentLabel(): (name: string | null | undefined) => string {
  const { byName } = useRooms();
  return useCallback(
    (name: string | null | undefined) => agentLabel(name, byName),
    [byName]
  );
}

/* slugifyAgentName turns "Research Assistant" into "research-assistant". The result matches
   AGENT_ID_RULE, or is "" when the input has no usable characters. */
export function slugifyAgentName(value: string): string {
  let slug = value
    .normalize("NFKD")
    .replace(/[̀-ͯ]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  slug = slug.replace(/^[^a-z]+/, "");
  slug = slug.slice(0, 32).replace(/-+$/, "");
  return slug;
}

/* A display name need not contain Latin letters or map to a unique slug. */
export function availableAgentId(value: string, agents: readonly { name: string }[]): string {
  if (!value.trim()) return "";
  const base = slugifyAgentName(value) || "agent";
  const used = new Set(agents.map((agent) => agent.name));
  // The chats router uses this exact path for the archive list.
  used.add("archived");
  let id = base;
  for (let n = 2; used.has(id); n++) {
    const suffix = "-" + n;
    id = base.slice(0, 32 - suffix.length).replace(/-+$/, "") + suffix;
  }
  return id;
}
