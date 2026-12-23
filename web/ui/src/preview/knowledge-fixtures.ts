import type {
  KnowledgeGraph,
  KnowledgePageDetail,
  KnowledgeSearchHit,
} from "../api/knowledge";

/* A small knowledge folder for the preview: linked wiki pages, one agent
   domain, journals and sources, so the reader shows real relations. */

interface Page {
  path: string;
  title: string;
  type: string;
  scope: string;
  updated: string;
  sources: string[];
  markdown: string;
}

const page = (
  path: string,
  type: string,
  updated: string,
  markdown: string,
  sources: string[] = [],
  scope = "shared"
): Page => ({
  path,
  title: (path.split("/").at(-1) || "").replace(/\.md$/, ""),
  type,
  scope,
  updated,
  sources,
  markdown,
});

export const knowledgePages: Page[] = [
  page("wiki/Development flow.md", "topic", "2026-12-22",
    "Several agents work on the same repository at the same time. Every feature starts from the newest `origin/development` and lives in its own [[Worktree]], so one agent never overwrites the files of another.\n\n" +
    "## Starting a feature\n\n1. Update the remote refs with `git fetch origin`.\n2. Check which worktrees already exist before adding one.\n3. Create the branch from `origin/development` by name, never from the current checkout.\n\n" +
    "~~Copy the repository folder for each agent.~~ Replaced on 2026-12-18 by worktrees, see [[Worktree]].\n\n" +
    "## Before merging\n\nRun the tests that belong to the change, then follow the [[Release guide]]. A branch that is behind development is updated first; the conflicts of a stale branch are the most expensive ones. The [[Merge queue]] is not set up yet.\n\n" +
    "## Reviewing\n\nThe reviewer reads the diff and the notes in the [[Agent rooms]] of the feature. Findings go back to the author, who fixes them in the same worktree.\n\n" +
    "## Cleaning up\n\nRemove the worktree after the merge. Keep the branch until the next release is out.",
    ["sources/Workflow decision.md", "sources/Team meeting notes.txt"]),
  page("wiki/Worktree.md", "topic", "2026-12-20",
    "A worktree is a second working folder of the same repository, with its own branch. It shares the history, so creating one is quick.\n\n## Where they live\n\nEvery worktree of this project goes in one folder next to the repository. See [[Development flow]] for when to make one.",
    ["sources/Workflow decision.md"]),
  page("wiki/Release guide.md", "topic", "2026-12-19",
    "The owner names the version. A release is made from `main` after [[Development flow]] is done.\n\n## Steps\n\n1. Build the web files and commit them.\n2. Merge development into main.\n3. Wait for the release job, then install the build.",
    ["sources/Release guide for Lana.md"]),
  page("wiki/Agent rooms.md", "topic", "2026-12-16",
    "A room is one timeline for a piece of work. People and agents write in it, and it keeps the decisions made during [[Development flow]]."),
  page("wiki/Prompt caching.md", "topic", "2026-12-12",
    "A cached prompt is cheaper and faster. Keep the start of the prompt stable: rules first, then the notes, then the question.\n\n## What breaks the cache\n\nA time stamp, a changed tool list or a reordered note. [[Lana]] keeps those at the end."),
  page("wiki/Tailscale access.md", "topic", "2026-12-08", "The phone reaches [[Lana]] through Tailscale only. Nothing is opened to the internet."),
  page("wiki/Lana.md", "project", "2026-12-21",
    "Lana runs agents on the owner's own computer. The work is planned in [[Agent rooms]] and shipped with the [[Release guide]].\n\n## Parts\n\n- The daemon keeps the sessions.\n- The web app shows them.\n- [[Prompt caching]] keeps them affordable."),
  page("wiki/Workbench.md", "project", "2026-12-14", "Terminals and chats of coding agents in one window, part of [[Lana]]. Each space follows a [[Worktree]]."),
  page("wiki/Rina.md", "person", "2026-12-10", "Reviews releases and writes the [[Release guide]]."),
  page("wiki/Anthropic.md", "organization", "2026-11-28", "Makes the models used by [[Lana]]. See [[Prompt caching]]."),
  page("agents/research/wiki/Reading list.md", "topic", "2026-12-18", "Articles the research agent still wants to read, most about [[Prompt caching]].", [], "research"),
  page("agents/research/wiki/Model comparison.md", "topic", "2026-12-11", "Short notes on model speed and price, collected for [[Reading list]].", [], "research"),
];

const journals = ["2026-12-22", "2026-12-21", "2026-12-20", "2026-12-18"].map((day) => ({
  id: "journal/" + day + ".md", title: day, scope: "shared", updated: day,
}));

function linksOf(item: Page): string[] {
  return Array.from(item.markdown.matchAll(/\[\[([^\]]+)\]\]/g), (match) => match[1] || "");
}

const byTitle = new Map(knowledgePages.map((item) => [item.title, item]));
const edges = knowledgePages.flatMap((item) =>
  Array.from(new Set(linksOf(item)))
    .map((title) => byTitle.get(title))
    .filter((target): target is Page => Boolean(target))
    .map((target) => ({ source: item.path, target: target.path }))
);

export function knowledgeGraph(url: URL): KnowledgeGraph {
  const scope = url.searchParams.get("scope") || "all";
  const shown = knowledgePages.filter((item) => scope === "all" || item.scope === scope);
  const degree = (id: string) => edges.filter((edge) => edge.source === id || edge.target === id).length;
  const nodes: KnowledgeGraph["nodes"] = shown.map((item) => ({
    id: item.path, title: item.title, scope: item.scope, kind: "page", type: item.type,
    updated: item.updated, degree: degree(item.path),
  }));
  const links = edges.filter((edge) => shown.some((item) => item.path === edge.source) && shown.some((item) => item.path === edge.target));
  const extra: KnowledgeGraph["edges"] = [];
  if (url.searchParams.get("journals") === "1" && scope !== "research") {
    journals.forEach((item, index) => {
      nodes.push({ ...item, kind: "journal", type: "", degree: 1 });
      const target = knowledgePages[index];
      if (target) extra.push({ source: item.id, target: target.path });
    });
  }
  if (url.searchParams.get("sources") === "1") {
    for (const path of new Set(shown.flatMap((item) => item.sources))) {
      nodes.push({ id: path, title: (path.split("/").at(-1) || "").replace(/\.\w+$/, ""), scope: "shared", kind: "source", type: "", updated: "2026-12-18", degree: 1 });
      for (const item of shown) {
        if (item.sources.includes(path)) extra.push({ source: item.path, target: path });
      }
    }
  }
  return {
    nodes,
    hubs: ["shared", "research"].filter((name) => scope === "all" || name === scope)
      .map((name) => ({ scope: name, pages: shown.filter((item) => item.scope === name).length })),
    edges: [...links, ...extra],
    counts: { pages: shown.length, links: links.length, broken: 1 },
    truncated: false,
  };
}

export function knowledgePage(path: string): KnowledgePageDetail | undefined {
  const journal = journals.find((item) => item.id === path);
  if (journal) {
    return {
      path, title: journal.title, scope: "shared", type: "", updated: journal.updated, sources: [], links_out: [], links_in: [],
      markdown: "## Decisions\n\n- Every feature gets its own worktree.\n- The release waits for the review.\n\n## Open\n\n- Set up a merge queue.",
    };
  }
  const item = knowledgePages.find((entry) => entry.path === path);
  if (!item) return undefined;
  const ref = (target: Page) => ({ path: target.path, title: target.title, scope: target.scope });
  const out = Array.from(new Set(linksOf(item)));
  return {
    ...item,
    description: item.markdown.split("\n")[0]?.replace(/\[\[|\]\]|`/g, "") || "",
    links_out: out.map((title) => byTitle.get(title)).filter((target): target is Page => Boolean(target)).map(ref),
    unresolved: out.filter((title) => !byTitle.has(title)),
    links_in: knowledgePages.filter((entry) => linksOf(entry).includes(item.title)).map((entry) => ({
      ...ref(entry),
      context: entry.markdown.split(/(?<=\.)\s+/).find((line) => line.includes("[[" + item.title + "]]")) || "",
    })),
  };
}

export function knowledgeSearch(query: string): { hits: KnowledgeSearchHit[] } {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return {
    hits: knowledgePages
      .filter((item) => words.every((word) => (item.title + " " + item.markdown).toLowerCase().includes(word)))
      .map((item) => {
        const text = item.markdown.replace(/\[\[|\]\]|[#`]/g, "").replace(/\s+/g, " ");
        const at = Math.max(0, text.toLowerCase().indexOf(words[0] || "") - 30);
        return {
          path: item.path, title: item.title, kind: "page", type: item.type, scope: item.scope, heading: "",
          snippet: (at ? "…" : "") + text.slice(at, at + 140) + "…", updated: item.updated,
        };
      }),
  };
}
