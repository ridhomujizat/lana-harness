import type { KnowledgeGraph, KnowledgePageInfo } from "../api/knowledge";
import {
  isSourcePath,
  journalTitle,
  knowledgeHref,
  noteHref,
  openHref,
  pageHref,
  projectHref,
  scopeLabel,
} from "./knowledge-shared";

/* Spec 96: the pure parts of the Knowledge reader. A route names one note or
   view (KnowledgeRef), open tabs are a list of route hrefs, and the file tree
   is built from what the API returned. */

export type KnowledgeRef =
  | { kind: "files" }
  | { kind: "new" }
  | { kind: "graph"; scope?: string; page?: string }
  | { kind: "review" }
  | { kind: "activity" }
  | { kind: "page"; path: string; device?: string }
  | { kind: "open"; target: string }
  | { kind: "sources" }
  | { kind: "source"; path: string }
  | { kind: "memory" }
  | { kind: "project"; project: string }
  | { kind: "note"; project: string; id: string };

export function parseRef(params: Record<string, string | undefined>): KnowledgeRef {
  const { tab } = params;
  if (tab === "graph") {
    return { kind: "graph", scope: params.scope || undefined, page: params.page || undefined };
  }
  if (tab === "review" || tab === "activity" || tab === "new") return { kind: tab };
  if (tab === "sources") {
    return params.source ? { kind: "source", path: params.source } : { kind: "sources" };
  }
  if (tab === "memory") {
    if (!params.project) return { kind: "memory" };
    return params.note
      ? { kind: "note", project: params.project, id: params.note }
      : { kind: "project", project: params.project };
  }
  if (params.page) return { kind: "page", path: params.page, device: params.device || undefined };
  const target = (params.open || params.q || "").trim();
  if (target) {
    /* A [[target]] with a slash is a vault path and needs no lookup. */
    if (!target.includes("/")) return { kind: "open", target };
    if (target.startsWith("sources/")) return parseHref(openHref(target));
    return { kind: "page", path: /\.md$/i.test(target) ? target : target + ".md" };
  }
  /* The agent page links to its map with only ?scope=. */
  if (!tab && params.scope) return { kind: "graph", scope: params.scope };
  return { kind: "files" };
}

export function parseHref(href: string): KnowledgeRef {
  const at = href.indexOf("?");
  return parseRef(at < 0 ? {} : Object.fromEntries(new URLSearchParams(href.slice(at + 1))));
}

export function refHref(ref: KnowledgeRef): string {
  switch (ref.kind) {
    case "files":
      return knowledgeHref({});
    case "graph":
      return knowledgeHref({ tab: "graph", scope: ref.scope, page: ref.page });
    case "page":
      return pageHref(ref.path, ref.device);
    case "open":
      return openHref(ref.target);
    case "source":
      return openHref(ref.path);
    case "project":
      return projectHref(ref.project);
    case "note":
      return noteHref(ref.project, ref.id);
    default:
      return knowledgeHref({ tab: ref.kind });
  }
}

function capitalize(text: string): string {
  return text.replace(/^./, (c) => c.toUpperCase());
}

/* Shared memory notes have an id such as "aturan-branch-baru", not a title. */
export function noteTitle(id: string): string {
  return capitalize(id.replace(/[-_]+/g, " "));
}

export function sourceName(path: string): string {
  return path.replace(/^sources\/(?:\d{4}-\d{2}-\d{2} )?/, "").replace(/\.(md|txt|pdf)$/i, "");
}

export function sourceKind(path: string): string {
  const ext = path.split(".").at(-1)?.toLowerCase();
  return ext === "pdf" ? "PDF" : ext === "txt" ? "Text file" : "Note";
}

type Label = (name: string) => string;

export function pathTitle(path: string, label: Label): string {
  if (path.startsWith("sources/")) return sourceName(path);
  return journalTitle(path, label) || (path.split("/").at(-1) || path).replace(/\.md$/i, "");
}

export function refTitle(ref: KnowledgeRef, label: Label): { title: string; icon: string } {
  switch (ref.kind) {
    case "graph":
      return { title: "Graph", icon: "share-2" };
    case "review":
      return { title: "Review", icon: "inbox" };
    case "activity":
      return { title: "Activity", icon: "activity" };
    case "page":
      return {
        title: pathTitle(ref.path, label),
        icon: isSourcePath(ref.path) ? "calendar" : "file-text",
      };
    case "open":
      return { title: ref.target, icon: "file-text" };
    case "sources":
      return { title: "Sources", icon: "bookmark" };
    case "source":
      return { title: sourceName(ref.path), icon: "bookmark" };
    case "memory":
      return { title: "Shared memory", icon: "sticky-note" };
    case "project":
      return { title: ref.project, icon: "folder" };
    case "note":
      return { title: noteTitle(ref.id), icon: "sticky-note" };
    default:
      return { title: "New tab", icon: "file" };
  }
}

/* ------------------------------------------------------------------ */
/* Tabs                                                               */
/* ------------------------------------------------------------------ */

export interface TabState {
  /* The route the tabs were last synced with. */
  route: string;
  tabs: string[];
  active: string;
  /* An href that must open in its own tab when the route reaches it. */
  pending: string;
}

/* The graph keeps one tab whatever its scope or selection is. */
function tabKey(href: string): string {
  return parseHref(href).kind === "graph" ? "graph" : href;
}

function isTransient(href: string): boolean {
  const { kind } = parseHref(href);
  return kind === "new" || kind === "open";
}

/* A route change shows its note in a tab: the tab that already holds it, a new
   one when asked, else the current tab (as in Obsidian). */
export function syncTabs(state: TabState, href: string): TabState {
  if (parseHref(href).kind === "files") return { ...state, route: href, pending: "" };
  const key = tabKey(href);
  const tabs = state.tabs.slice();
  const at = tabs.findIndex((item) => tabKey(item) === key);
  const from = tabs.indexOf(state.active);
  if (at >= 0) {
    tabs[at] = href;
    if (from >= 0 && from !== at && isTransient(state.active)) tabs.splice(from, 1);
  } else if (from < 0) {
    tabs.push(href);
  } else if (state.pending === href) {
    tabs.splice(from + 1, 0, href);
  } else {
    tabs[from] = href;
  }
  return { route: href, tabs, active: href, pending: "" };
}

/* Closing the shown tab moves to the one on its right, else on its left. */
export function closeTab(state: TabState, href: string): TabState {
  const at = state.tabs.indexOf(href);
  if (at < 0) return state;
  const tabs = state.tabs.filter((item) => item !== href);
  const active = state.active === href ? tabs[at] || tabs[at - 1] || "" : state.active;
  return { ...state, tabs, active };
}

const TABS_KEY = "lana.knowledge.tabs";
const MAX_TABS = 20;

export function loadTabs(): TabState {
  const empty = { route: "", tabs: [], active: "", pending: "" };
  try {
    const saved = JSON.parse(window.localStorage.getItem(TABS_KEY) || "null") as Partial<TabState> | null;
    const tabs = (Array.isArray(saved?.tabs) ? saved.tabs : []).filter(
      (item, index, all) =>
        typeof item === "string" && item.startsWith("#/knowledge?") && all.indexOf(item) === index
    );
    if (tabs.length === 0) return empty;
    return { ...empty, tabs, active: tabs.find((item) => item === saved?.active) || tabs[0] || "" };
  } catch {
    return empty;
  }
}

export function saveTabs({ tabs, active }: TabState): void {
  try {
    window.localStorage.setItem(TABS_KEY, JSON.stringify({ tabs: tabs.slice(-MAX_TABS), active }));
  } catch {
    /* Private browsing: the tabs live until the page closes. */
  }
}

/* ------------------------------------------------------------------ */
/* Library and file tree                                              */
/* ------------------------------------------------------------------ */

export interface SourceItem {
  path: string;
  status: string;
  updated: number;
}

export interface MemoryNote {
  id: string;
  source: string;
  updated: string;
  description: string;
  active: boolean;
  expires?: string;
  revision: string;
  body?: string;
  preview?: string;
}

export interface MemoryProject {
  id: string;
  readers: string[];
  writers: string[];
}

export interface Part<T> {
  data?: T;
  error?: string;
  status?: number;
}

export interface Library {
  graph: Part<KnowledgeGraph>;
  sources: Part<SourceItem[]>;
  projects: Part<MemoryProject[]>;
  notes: Record<string, Part<MemoryNote[]>>;
  laptops: { id: string; name: string; pages: KnowledgePageInfo[] }[];
}

export const EMPTY_LIBRARY: Library = {
  graph: {},
  sources: {},
  projects: {},
  notes: {},
  laptops: [],
};

export interface TreeNode {
  id: string;
  label: string;
  icon?: string;
  href?: string;
  count?: number;
  children?: TreeNode[];
  /* A plain line instead of a row: why the folder has no notes to show. */
  message?: string;
  retry?: boolean;
  mark?: "pending" | "failed";
}

/* The folders of a wiki page by its type; any other type is "Other notes". */
const TYPE_FOLDERS: [string, string][] = [
  ["topic", "Topics"],
  ["project", "Projects"],
  ["person", "People"],
  ["organization", "Organizations"],
  ["source", "Source summaries"],
];
const OTHER_FOLDER = "Other notes";

export function typeFolder(type: string | undefined): string {
  return TYPE_FOLDERS.find(([key]) => key === type)?.[1] || OTHER_FOLDER;
}

export function typeLabel(type: string | undefined): string {
  return type === "source" ? "Source summary" : type ? capitalize(type) : "Note";
}

/* Where a vault file lives in the tree, outermost folder first. */
export function placeOf(path: string, type: string | undefined, scope: string, label: Label): string[] {
  if (path.startsWith("sources/")) return ["Sources"];
  if (isSourcePath(path)) return ["Journal", scopeLabel(scope, label)];
  if (scope && scope !== "shared") return ["Agent notes", label(scope) || scope];
  return ["Wiki", typeFolder(type)];
}

function failure(id: string, part: Part<unknown>): TreeNode[] {
  if (!part.error) return [];
  /* A phone may read the wiki but not the files of this computer. */
  const local = part.status === 403;
  return [{
    id: id + "!",
    label: "",
    message: local ? "Open Lana on this computer to read these." : part.error,
    retry: !local,
  }];
}

const byLabel = (a: TreeNode, b: TreeNode) => a.label.localeCompare(b.label);

/* available is false while the knowledge service is off: only shared memory
   can be read then. */
export function buildTree(library: Library, label: Label, available: boolean): TreeNode[] {
  const roots: TreeNode[] = [];
  const { graph, sources, projects, notes, laptops } = library;
  if (available) {
    const nodes = graph.data?.nodes || [];
    const page = (node: { id: string; title: string }): TreeNode => ({
      id: node.id,
      label: node.title,
      icon: "file-text",
      href: pageHref(node.id),
    });
    const wiki = nodes.filter((node) => node.kind === "page" && node.scope === "shared");
    roots.push({
      id: "wiki",
      label: "Wiki",
      icon: "book-open",
      count: wiki.length,
      children: [
        ...failure("wiki", graph),
        ...[...TYPE_FOLDERS.map(([, name]) => name), OTHER_FOLDER].flatMap((name) => {
          const items = wiki.filter((node) => typeFolder(node.type) === name).map(page).sort(byLabel);
          return items.length ? [{ id: "wiki/" + name, label: name, count: items.length, children: items }] : [];
        }),
      ],
    });
    const byScope = (kind: string) => {
      const groups = new Map<string, typeof nodes>();
      for (const node of nodes) {
        if (node.kind !== kind || (kind === "page" && node.scope === "shared")) continue;
        groups.set(node.scope, [...(groups.get(node.scope) || []), node]);
      }
      return Array.from(groups);
    };
    const agents = byScope("page").map(([scope, items]): TreeNode => ({
      id: "agents/" + scope,
      label: label(scope) || scope,
      count: items.length,
      children: items.map(page).sort(byLabel),
    }));
    if (agents.length) {
      roots.push({
        id: "agents",
        label: "Agent notes",
        icon: "users",
        count: agents.reduce((sum, item) => sum + (item.count || 0), 0),
        children: agents.sort(byLabel),
      });
    }
  }

  const folders = (projects.data || []).map((project): TreeNode => {
    const part = notes[project.id] || {};
    const active = (part.data || []).filter((note) => note.active);
    return {
      id: "memory/" + project.id,
      label: project.id,
      href: projectHref(project.id),
      count: part.data ? active.length : undefined,
      children: [
        ...failure("memory/" + project.id, part),
        ...active.map((note) => ({
          id: "memory/" + project.id + "/" + note.id,
          label: noteTitle(note.id),
          icon: "sticky-note",
          href: noteHref(project.id, note.id),
        })),
      ],
    };
  });
  roots.push({
    id: "memory",
    label: "Shared memory",
    icon: "sticky-note",
    href: refHref({ kind: "memory" }),
    count: folders.reduce((sum, item) => sum + (item.count || 0), 0),
    children: [...failure("memory", projects), ...folders],
  });

  if (available) {
    roots.push({
      id: "sources",
      label: "Sources",
      icon: "bookmark",
      href: refHref({ kind: "sources" }),
      count: sources.data?.length || 0,
      children: [
        ...failure("sources", sources),
        ...(sources.data || []).map((item): TreeNode => ({
          id: item.path,
          label: sourceName(item.path),
          icon: "file-text",
          href: openHref(item.path),
          mark: item.status === "pending" ? "pending" : item.status === "done" ? undefined : "failed",
        })),
      ],
    });
    const days = new Map<string, TreeNode[]>();
    const journals = (graph.data?.nodes || []).filter((node) => node.kind === "journal");
    for (const node of journals.sort((a, b) => b.id.localeCompare(a.id))) {
      const date = /(\d{4}-\d{2}-\d{2})/.exec(node.id)?.[1];
      days.set(node.scope, [
        ...(days.get(node.scope) || []),
        {
          id: node.id,
          label: date ? fullDate(date) : node.title,
          icon: "calendar",
          href: pageHref(node.id),
        },
      ]);
    }
    if (journals.length) {
      roots.push({
        id: "journal",
        label: "Journal",
        icon: "calendar",
        count: journals.length,
        children: Array.from(days, ([scope, items]) => ({
          id: "journal/" + scope,
          label: scopeLabel(scope, label),
          count: items.length,
          children: items,
        })).sort(byLabel),
      });
    }
    for (const laptop of laptops) {
      if (laptop.pages.length === 0) continue;
      roots.push({
        id: "laptop/" + laptop.id,
        label: laptop.name,
        icon: "laptop",
        count: laptop.pages.length,
        children: laptop.pages.map((item) => ({
          id: laptop.id + ":" + item.path,
          label: item.title,
          icon: "file-text",
          href: pageHref(item.path, laptop.id),
        })).sort(byLabel),
      });
    }
  }
  return roots;
}

/* The folders to open so the row of href is visible. */
export function ancestorsOf(tree: TreeNode[], href: string): string[] {
  for (const node of tree) {
    if (node.href === href) return [];
    if (node.children?.length) {
      const inner = ancestorsOf(node.children, href);
      if (inner.length || node.children.some((child) => child.href === href)) return [node.id, ...inner];
    }
  }
  return [];
}

export interface NoteEntry {
  href: string;
  title: string;
  icon: string;
  where: string;
  updated: string;
}

/* Every note by title, for the quick switcher and the empty tab. */
export function libraryEntries(library: Library, label: Label): NoteEntry[] {
  const entries: NoteEntry[] = [];
  for (const node of library.graph.data?.nodes || []) {
    if (node.kind === "source") continue;
    entries.push({
      href: pageHref(node.id),
      title: journalTitle(node.id, label) || node.title,
      icon: node.kind === "journal" ? "calendar" : "file-text",
      where: placeOf(node.id, node.type, node.scope, label).join(" / "),
      updated: node.kind === "journal" ? "" : node.updated,
    });
  }
  for (const [project, part] of Object.entries(library.notes)) {
    for (const note of part.data || []) {
      if (!note.active) continue;
      entries.push({
        href: noteHref(project, note.id),
        title: noteTitle(note.id),
        icon: "sticky-note",
        where: "Shared memory / " + project,
        updated: note.updated,
      });
    }
  }
  for (const item of library.sources.data || []) {
    entries.push({
      href: openHref(item.path),
      title: sourceName(item.path),
      icon: "bookmark",
      where: "Sources",
      updated: "",
    });
  }
  for (const laptop of library.laptops) {
    for (const item of laptop.pages) {
      entries.push({
        href: pageHref(item.path, laptop.id),
        title: item.title,
        icon: "file-text",
        where: laptop.name,
        updated: item.updated,
      });
    }
  }
  return entries;
}

function words(text: string): string[] {
  return text.toLowerCase().split(/\s+/).filter(Boolean);
}

/* Titles that hold every word, those starting with the text first. */
export function matchTitles(entries: NoteEntry[], query: string, limit = 8): NoteEntry[] {
  const parts = words(query);
  const whole = parts.join(" ");
  if (!whole) return [];
  const rank = (title: string) => (title.startsWith(whole) ? 0 : title.includes(" " + whole) ? 1 : 2);
  return entries
    .filter((entry) => parts.every((part) => entry.title.toLowerCase().includes(part)))
    .sort(
      (a, b) =>
        rank(a.title.toLowerCase()) - rank(b.title.toLowerCase()) || a.title.localeCompare(b.title)
    )
    .slice(0, limit);
}

export function recentEntries(entries: NoteEntry[], limit: number): NoteEntry[] {
  return entries
    .filter((entry) => entry.updated)
    .sort((a, b) => b.updated.localeCompare(a.updated))
    .slice(0, limit);
}

/* ------------------------------------------------------------------ */
/* Text                                                               */
/* ------------------------------------------------------------------ */

export interface OutlineItem {
  level: number;
  text: string;
}

/* The headings of a note in the order the Markdown renderer draws them. The
   patterns follow lib/markdown.ts, so item n is the nth heading element. */
export function outlineOf(markdown: string): OutlineItem[] {
  const items: OutlineItem[] = [];
  let fence = 0;
  for (const line of String(markdown || "").replace(/\r\n?/g, "\n").split("\n")) {
    const mark = /^ {0,3}(`{3,})\s*([A-Za-z0-9_+.-]*)\s*$/.exec(line);
    if (mark) {
      const size = (mark[1] || "").length;
      if (!fence) fence = size;
      else if (!mark[2] && size >= fence) fence = 0;
      continue;
    }
    const heading = fence ? null : /^ {0,3}(#{1,4})\s+(.+)$/.exec(line);
    if (!heading) continue;
    items.push({
      level: (heading[1] || "").length,
      text: (heading[2] || "")
        .replace(/\s+#+\s*$/, "")
        .replace(/\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]*))?\]\]/g, (_m, target: string, written?: string) => written || target)
        .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
        .replace(/[*`~]|(?<!\w)_|_(?!\w)/g, "")
        .trim(),
    });
  }
  return items;
}

export function fullDate(value: string | number): string {
  const date = new Date(typeof value === "string" && value.length === 10 ? value + "T00:00:00" : value);
  if (!value || Number.isNaN(date.getTime())) return String(value || "");
  return date.toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
}

/* A search snippet as one plain line. */
export function plainSnippet(text: string): string {
  return text
    .replace(/\[\[([^\]|#]+)(?:#[^\]|]*)?(?:\|([^\]]*))?\]\]/g, (_m, target: string, written?: string) => written || target)
    .replace(/[*`~]+|\[\[|\]\]|(^|\s)#+(?=\s)|(^|\s)[-*](?=\s)/g, " ")
    .replace(/\s+/g, " ")
    .trim();
}
