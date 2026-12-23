import { useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, MouseEvent as ReactMouseEvent } from "react";
import { createPortal } from "react-dom";
import { request } from "../api/client";
import { searchKnowledge } from "../api/knowledge";
import { Ic } from "../ui/icons";
import { useAgentLabel } from "./agent-label";
import {
  libraryEntries,
  matchTitles,
  noteTitle,
  placeOf,
  plainSnippet,
  recentEntries,
} from "./knowledge-model";
import type { MemoryNote, NoteEntry } from "./knowledge-model";
import { noteHref, pageHref } from "./knowledge-shared";
import { useShell } from "./knowledge-shell";

/* Spec 96 REQ-KRD-030: find a note by its title or by the text in it. Titles
   match at once from the file tree; the text search follows a short pause. */

const SEARCH_MS = 180;
const RECENT = 8;

export const IS_MAC = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || "");
export const SWITCH_KEY = IS_MAC ? "⌘K" : "Ctrl K";

type Found = NoteEntry & { snippet?: string };

/* The indexed text starts with the title and the heading, which the row above
   already shows. */
function withoutTitles(snippet: string, titles: string[]): string {
  let text = snippet;
  for (const title of titles) {
    if (title && text.toLowerCase().startsWith(title.toLowerCase())) text = text.slice(title.length).trim();
  }
  return text;
}

export function QuickSwitcher({ initial, onOpen, onClose }: {
  initial: string;
  onOpen: (href: string, newTab: boolean) => void;
  onClose: () => void;
}) {
  const label = useAgentLabel();
  const { library } = useShell();
  const [query, setQuery] = useState(initial);
  const [found, setFound] = useState<{ query: string; items: Found[] }>({ query: "", items: [] });
  const [at, setAt] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const text = query.trim();
  const projects = (library.projects.data || []).map((item) => item.id).join("\n");

  useEffect(() => {
    const previous = document.activeElement;
    inputRef.current?.focus();
    inputRef.current?.select();
    return () => {
      if (previous instanceof HTMLElement) previous.focus({ preventScroll: true });
    };
  }, []);

  useEffect(() => {
    if (!text) return undefined;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(() => {
      /* A search that fails leaves the title matches; nothing to report. */
      const pages = searchKnowledge(text, signal).then(
        (hits) => hits.map((hit): Found => ({
          href: pageHref(hit.path),
          title: hit.title,
          icon: hit.kind === "source" ? "bookmark" : hit.kind === "journal" ? "calendar" : "file-text",
          where: placeOf(hit.path, hit.type, hit.scope, label).join(" / "),
          updated: hit.updated,
          snippet: withoutTitles(plainSnippet(hit.snippet), [hit.title, hit.heading]),
        })),
        () => []
      );
      const notes = projects.split("\n").filter(Boolean).map((project) =>
        request<MemoryNote[]>(
          "GET",
          "/v1/knowledge/memory/notes?" + new URLSearchParams({ project, q: text }),
          undefined,
          { signal }
        ).then(
          (list) => (Array.isArray(list) ? list : []).filter((note) => note.active).slice(0, 5).map((note): Found => ({
            href: noteHref(project, note.id),
            title: noteTitle(note.id),
            icon: "sticky-note",
            where: "Shared memory / " + project,
            updated: note.updated,
            snippet: plainSnippet(note.description),
          })),
          () => []
        )
      );
      void Promise.all([pages, ...notes]).then((lists) => {
        if (!signal.aborted) setFound({ query: text, items: lists.flat() });
      });
    }, SEARCH_MS);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [text, projects, label]);

  const entries = useMemo(() => libraryEntries(library, label), [library, label]);
  const titles = useMemo(() => matchTitles(entries, text), [entries, text]);
  const groups: { name: string; items: Found[] }[] = text
    ? [
        { name: "Titles", items: titles },
        {
          name: "Inside notes",
          items: found.query === text
            ? found.items.filter((item) => !titles.some((entry) => entry.href === item.href))
            : [],
        },
      ]
    : [{ name: "Recently updated", items: recentEntries(entries, RECENT) }];
  const shown = groups.filter((group) => group.items.length > 0);
  const items = shown.flatMap((group) => group.items);
  const current = Math.min(at, Math.max(0, items.length - 1));
  const searching = text !== "" && found.query !== text;

  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView?.({ block: "nearest" });
  }, [current, items.length]);

  function pick(item: Found | undefined, event: ReactMouseEvent | ReactKeyboardEvent) {
    if (item) onOpen(item.href, event.metaKey || event.ctrlKey);
  }

  function onKeyDown(event: ReactKeyboardEvent) {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "Escape") onClose();
    else if (event.key === "ArrowDown") setAt(items.length ? (current + 1) % items.length : 0);
    else if (event.key === "ArrowUp") setAt(items.length ? (current + items.length - 1) % items.length : 0);
    else if (event.key === "Enter") pick(items[current], event);
    else if (event.key !== "Tab") return;
    event.preventDefault();
    event.stopPropagation();
  }

  let index = -1;
  return createPortal(
    <div className="kn-switch-scrim" onMouseDown={(event) => {
      if (event.target === event.currentTarget) onClose();
    }}>
      <div className="kn-switch" role="dialog" aria-modal="true" aria-label="Find a note" onKeyDown={onKeyDown}>
        <div className="kn-switch-in">
          <Ic name="search" size={17} />
          <input
            ref={inputRef}
            type="text"
            role="combobox"
            aria-label="Find or jump to a note"
            aria-expanded="true"
            aria-controls="kn-switch-list"
            aria-activedescendant={items.length ? "kn-switch-" + current : undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder="Find or jump to a note"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setAt(0);
            }}
          />
          <button type="button" className="kn-esc" onClick={onClose}>esc</button>
        </div>
        <div ref={listRef} id="kn-switch-list" className="kn-switch-list" role="listbox" aria-label="Notes">
          {shown.map((group) => (
            <div key={group.name} role="group" aria-label={group.name}>
              <p className="kn-switch-h">{group.name}</p>
              {group.items.map((item) => {
                index += 1;
                const n = index;
                return (
                  <div
                    key={item.href}
                    id={"kn-switch-" + n}
                    role="option"
                    aria-selected={n === current}
                    className="kn-switch-row"
                    onMouseMove={() => setAt(n)}
                    onClick={(event) => pick(item, event)}
                  >
                    <Ic name={item.icon} size={16} />
                    <span className="kn-switch-t">
                      <span className="trunc">{item.title}</span>
                      {item.snippet ? <span className="trunc kn-quiet">{item.snippet}</span> : null}
                    </span>
                    <span className="kn-switch-where trunc">{item.where}</span>
                  </div>
                );
              })}
            </div>
          ))}
          {items.length === 0 ? (
            <p className="kn-switch-none" role="status">
              {searching ? "Searching…" : text ? "No notes match “" + text + "”." : "No notes yet."}
            </p>
          ) : null}
        </div>
        <div className="kn-switch-f" aria-hidden="true">
          <span>↑↓ move</span>
          <span>↵ open</span>
          <span>{IS_MAC ? "⌘↵" : "Ctrl ↵"} open in new tab</span>
        </div>
      </div>
    </div>,
    document.body
  );
}
