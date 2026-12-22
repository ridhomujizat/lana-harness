import type { ChatItem, ChatMeta } from "../api/workbench-chat";

/* The last conversation each pane's chat showed, in memory only. A pane that
   comes back on screen paints it in its first frame, and the stream's snapshot
   then replaces it. The screen state (spinner, dialogs) is never kept: an old
   permission card must not come back. */

export interface ChatConn {
  available: boolean;
  reason: string;
  agent: string;
  conversation: string;
  started: string;
  truncated: boolean;
}

export interface CachedChat {
  items: ChatItem[];
  meta: ChatMeta | null;
  state: ChatConn;
}

const MAX = 12;
const cache = new Map<string, CachedChat>();

export function readChatCache(key: string): CachedChat | undefined {
  return cache.get(key);
}

export function writeChatCache(key: string, chat: CachedChat): void {
  cache.delete(key);
  cache.set(key, chat);
  if (cache.size > MAX) cache.delete(cache.keys().next().value!);
}

export function dropChatCache(key: string): void {
  cache.delete(key);
}
