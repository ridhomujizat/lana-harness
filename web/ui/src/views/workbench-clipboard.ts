import { copyOnDesktop } from "../api/workbench";

/* Copy and paste of a Workbench terminal. The program may run on a linked
   laptop, so the clipboard is always the one of the laptop with this window. */

/* More than a person copies; a program must not flood the clipboard. */
const MAX_COPY = 1 << 20;

/* The text of an OSC 52 sequence ("c;<base64>"), with which a program such as
   an agent, tmux or vim sets the clipboard. Null for a query (a program never
   gets to read the clipboard), an empty or a broken one. */
export function osc52Text(data: string): string | null {
  const payload = data.slice(data.indexOf(";") + 1);
  if (payload === "" || payload === "?" || payload.length > (MAX_COPY * 4) / 3 + 4) return null;
  try {
    const bytes = Uint8Array.from(atob(payload), (ch) => ch.charCodeAt(0));
    return new TextDecoder().decode(bytes) || null;
  } catch {
    return null;
  }
}

/* Browsers may refuse a copy that does not come from a key or a click, as
   WebKit in the macOS app does; the daemon on this laptop does it then. */
export async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    await copyOnDesktop(text).catch(() => {
      /* Not on this laptop (a phone), or not macOS: nothing else can copy. */
    });
  }
}

/* ⌘C, or Ctrl+Shift+C as in Linux terminals (Ctrl+C interrupts). */
export function isCopyKey(e: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey">): boolean {
  if (e.key.toLowerCase() !== "c" || e.altKey) return false;
  return e.metaKey ? !e.ctrlKey && !e.shiftKey : e.ctrlKey && e.shiftKey;
}

/* The files of a paste: a screenshot, or files copied in Finder, which also
   puts their names there as text. Text with a picture of itself (a
   spreadsheet) stays text. */
export function pastedFiles(dt: DataTransfer | null): File[] {
  const files = Array.from(dt?.files ?? []);
  const lines = (dt?.getData("text/plain") ?? "").split(/[\r\n]+/).filter((line) => line.trim() !== "");
  return lines.every((line) => files.some((file) => file.name === line.trim())) ? files : [];
}
