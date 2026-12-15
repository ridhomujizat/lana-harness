import { useCallback, useSyncExternalStore } from "react";

/* Email masking (owner, 2026-12-15): the usage, quota, and limit views show
   account emails; with masking on, each email reads "ri•••@g•••.com" so a
   screen share or a screenshot does not show it, and hovering it shows the
   email. Masking is on by default. One setting for the whole UI, kept in
   localStorage ("0" when turned off) and shared by every view that is open. */

const KEY = "lana.maskEmails";
const EVENT = "lana:mask-emails";

const EMAIL = /([A-Za-z0-9._%+-]+)@([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*)\.([A-Za-z]{2,})/g;

/* The first two characters of the local part, the first character of the
   domain, and the top-level domain; a fixed run of dots hides the length. */
function maskOne(local: string, domain: string, tld: string): string {
  return local.slice(0, Math.min(2, local.length)) + "•••@" + domain.slice(0, 1) + "•••." + tld;
}

/* Every email in a text, masked; the rest of the text is unchanged. */
export function maskEmails(text: string): string {
  if (!text || !text.includes("@")) return text;
  return text.replace(EMAIL, (_, local: string, domain: string, tld: string) => maskOne(local, domain, tld));
}

/* The value in memory, for when localStorage is not available. */
let fallback = true;

function read(): boolean {
  try {
    return localStorage.getItem(KEY) !== "0";
  } catch {
    return fallback;
  }
}

function subscribe(onChange: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (event.key === KEY) onChange();
  };
  window.addEventListener(EVENT, onChange);
  window.addEventListener("storage", onStorage);
  return () => {
    window.removeEventListener(EVENT, onChange);
    window.removeEventListener("storage", onStorage);
  };
}

export function setMaskEmails(on: boolean): void {
  fallback = on;
  try {
    if (on) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, "0");
  } catch {
    /* private mode: the setting lasts until the page reloads */
  }
  window.dispatchEvent(new Event(EVENT));
}

/* Whether masking is on, re-rendering when any view turns it on or off. */
export function useMaskEmails(): boolean {
  return useSyncExternalStore(subscribe, read, () => true);
}

/* A function that masks the emails in a text while masking is on. */
export function useEmailText(): (text: string) => string {
  const on = useMaskEmails();
  return useCallback((text: string) => (on ? maskEmails(text) : text), [on]);
}
