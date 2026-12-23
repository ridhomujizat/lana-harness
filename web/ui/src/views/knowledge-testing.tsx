import { useMemo, useSyncExternalStore } from "react";
import { parseRoute } from "../app/router";
import { ApiError } from "../api/client";
import type { KnowledgeStatus } from "../api/knowledge";
import { KnowledgePage } from "./knowledge";

/* A fake daemon for the Knowledge tests: it answers request() by path, so the
   page is tested with the calls it really makes. A test replaces single
   answers; an ApiError as the answer is thrown. */

export type Answers = Record<string, unknown>;

export const testStatus: KnowledgeStatus = {
  available: true,
  path: "/home/me/.lana/knowledge",
  exists: true,
  counts: { pages: 3, sources: 2, journal_days: 0 },
  sources_pending: [],
  sources_failed: [],
  inbox_unsupported: [],
  embedding: { provider: "", model: "", chunks: 0, vectors: 0 },
  agent: "lana",
  agent_error: "",
  consolidation: { running: false, last_at: 0, last_error: "", next_at: 0, report: "" },
  log: [],
};

const node = (id: string, type: string, updated: string) => ({
  id, type, updated, title: (id.split("/").at(-1) || "").replace(/\.md$/, ""), scope: "shared", kind: "page", degree: 1,
});

const pageAnswer = (title: string, markdown: string) => ({
  path: "wiki/" + title + ".md", title, scope: "shared", type: "topic", updated: "2026-12-20", markdown,
  sources: [], links_out: [], links_in: [],
});

const memoryNote = (id: string, source: string, description: string, active = true) => ({
  id, source, description, active, updated: "2026-12-03", revision: "rev-" + id,
  body: "## Steps\n\nFull **" + id + "** details", preview: "- " + id + ".md — " + description,
});

export const memoryNotes = [
  memoryNote("starting-a-branch", "codex", "Branch policy"),
  memoryNote("proxy-tests", "claude", "Measure the proxy"),
  memoryNote("old-demo", "codex", "Branch of the demo", false),
];

export function daemonAnswers(): Answers {
  return {
    "GET /v1/knowledge": testStatus,
    "GET /v1/knowledge/graph": {
      nodes: [
        node("wiki/Build.md", "topic", "2026-12-20"),
        node("wiki/Release.md", "topic", "2026-12-22"),
        node("wiki/Lana.md", "project", "2026-12-21"),
      ],
      hubs: [], edges: [], counts: { pages: 3, links: 2, broken: 0 }, truncated: false,
    },
    "GET /v1/knowledge/sources": [
      { path: "sources/Branch notes.md", status: "done", updated: 1700000000000 },
      { path: "sources/Scan.pdf", status: "failed", updated: 1700000000000 },
    ],
    "GET /v1/knowledge/source": {
      path: "sources/Branch notes.md", status: "done", updated: 1700000000000,
      text: "A **decision**", pages: [{ title: "Build", path: "wiki/Build.md" }],
    },
    "GET /v1/knowledge/rules": { text: "Cite sources.", revision: "v1" },
    "GET /v1/knowledge/pages": { pages: [], total: 0 },
    "GET /v1/knowledge/page": (url: URL) => {
      const path = url.searchParams.get("path");
      if (path === "wiki/Build.md") {
        return {
          ...pageAnswer("Build", "## First\n\nRead [[Release]] and [[Nowhere]].\n\n## Second\n\nDone."),
          sources: ["sources/Branch notes"],
          links_out: [{ path: "wiki/Release.md", title: "Release", scope: "shared" }],
          links_in: [{ path: "wiki/Lana.md", title: "Lana", scope: "shared", context: "See [[Build]] first" }],
        };
      }
      if (path === "wiki/Release.md") return pageAnswer("Release", "How a release is made.");
      return new ApiError(404, "not_found", "no such page");
    },
    "GET /v1/knowledge/search": { hits: [
      { path: "wiki/Lana.md", title: "Lana", kind: "page", type: "project", scope: "shared", heading: "Tests", snippet: "Lana # Tests a **warm** connection", updated: "2026-12-21" },
    ] },
    "GET /v1/knowledge/memory/projects": [{ id: "demo", readers: ["codex", "claude"], writers: ["codex"] }],
    "GET /v1/knowledge/memory/notes": (url: URL) => {
      const query = (url.searchParams.get("q") || "").toLowerCase();
      return memoryNotes.filter((note) => note.description.toLowerCase().includes(query));
    },
    "GET /v1/knowledge/memory/note": (url: URL) =>
      memoryNotes.find((note) => note.id === url.searchParams.get("id")) || new ApiError(404, "not_found", "gone"),
    "GET /v1/memory/sync": { enabled: true, self: { id: "d_1", name: "MacBook Pro" }, devices: [], projects: [] },
    "GET /v1/memory/sync/conflict": { versions: [] },
    "POST /v1/knowledge/memory/publish": { queued: true, duplicate: false, path: "sources/Branch #1.md" },
    "POST /v1/knowledge/clip": { title: "Public article", text: "Clip preview" },
    "POST /v1/knowledge/sources": { path: "sources/Branch notes.md", queued: true },
    "PUT /v1/knowledge/rules": { text: "", revision: "v2" },
  };
}

export async function answer(answers: Answers, method: string, path: string): Promise<unknown> {
  const url = new URL(path, "http://localhost");
  const entry = answers[method + " " + url.pathname];
  const value: unknown = typeof entry === "function" ? (entry as (url: URL) => unknown)(url) : entry;
  if (value instanceof Error) throw value;
  if (value === undefined) throw new Error("Unexpected request " + method + " " + path);
  return structuredClone(value);
}

/* The page as the app mounts it: the address names the shown note. */
function subscribe(onChange: () => void): () => void {
  window.addEventListener("hashchange", onChange);
  return () => window.removeEventListener("hashchange", onChange);
}

export function RoutedKnowledge() {
  const hash = useSyncExternalStore(subscribe, () => window.location.hash);
  const route = useMemo(() => parseRoute(hash), [hash]);
  return <KnowledgePage params={route.params} />;
}
