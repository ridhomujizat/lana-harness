import { beforeEach, describe, expect, it } from "vitest";
import {
  ancestorsOf,
  buildTree,
  closeTab,
  EMPTY_LIBRARY,
  libraryEntries,
  loadTabs,
  matchTitles,
  noteTitle,
  outlineOf,
  parseHref,
  parseRef,
  refHref,
  saveTabs,
  syncTabs,
} from "./knowledge-model";
import type { Library, TreeNode } from "./knowledge-model";

const same = (name: string) => name;

describe("knowledge links (REQ-KRD-001)", () => {
  it("keeps every address that other pages already use", () => {
    expect(parseRef({})).toEqual({ kind: "files" });
    expect(parseRef({ tab: "pages", page: "wiki/A.md" })).toEqual({ kind: "page", path: "wiki/A.md" });
    expect(parseRef({ tab: "pages", page: "wiki/A.md", device: "d1" })).toEqual({ kind: "page", path: "wiki/A.md", device: "d1" });
    expect(parseRef({ tab: "pages", open: "Salary" })).toEqual({ kind: "open", target: "Salary" });
    expect(parseRef({ q: "Salary" })).toEqual({ kind: "open", target: "Salary" });
    expect(parseRef({ scope: "dana" })).toMatchObject({ kind: "graph", scope: "dana" });
    expect(parseRef({ tab: "sources", source: "sources/A.md" })).toEqual({ kind: "source", path: "sources/A.md" });
    expect(parseRef({ tab: "memory", project: "demo", note: "x" })).toEqual({ kind: "note", project: "demo", id: "x" });
  });

  it("writes an address it can read again", () => {
    for (const href of [
      "#/knowledge",
      "#/knowledge?tab=new",
      "#/knowledge?tab=review",
      "#/knowledge?tab=pages&page=wiki%2FA+%26+B.md",
      "#/knowledge?tab=memory&project=demo&note=x",
    ]) expect(refHref(parseHref(href))).toBe(href);
  });
});

describe("tabs (REQ-KRD-011)", () => {
  const [a, b, c] = ["A", "B", "C"].map((name) => refHref({ kind: "page", path: "wiki/" + name + ".md" })) as [string, string, string];
  const start = { route: "", tabs: [a, b], active: a, pending: "" };
  beforeEach(() => window.localStorage.clear());

  it("shows a note in the active tab, or in a new one when asked", () => {
    expect(syncTabs(start, c)).toMatchObject({ tabs: [c, b], active: c });
    expect(syncTabs({ ...start, pending: c }, c)).toMatchObject({ tabs: [a, c, b], active: c, pending: "" });
  });

  it("goes to the tab that already shows the note", () => {
    expect(syncTabs(start, b)).toMatchObject({ tabs: [a, b], active: b });
  });

  it("closes to a neighbour and keeps the open tabs for the next visit", () => {
    expect(closeTab(start, a)).toMatchObject({ tabs: [b], active: b });
    expect(closeTab(start, b)).toMatchObject({ tabs: [a], active: a });
    const href = refHref({ kind: "page", path: "wiki/A.md" });
    saveTabs({ route: href, tabs: [href], active: href, pending: "" });
    expect(loadTabs()).toMatchObject({ tabs: [href], active: href });
    window.localStorage.setItem("lana.knowledge.tabs", "{broken");
    expect(loadTabs().tabs).toEqual([]);
  });
});

describe("file tree (REQ-KRD-010)", () => {
  const node = (id: string, title: string, type: string, scope = "shared", kind: "page" | "journal" = "page") => ({
    id, title, type, scope, kind, updated: "2026-12-01", degree: 1,
  });
  const library: Library = {
    ...EMPTY_LIBRARY,
    graph: { data: {
      nodes: [
        node("wiki/B.md", "B", "topic"),
        node("wiki/A.md", "A", "topic"),
        node("wiki/Rina.md", "Rina", "person"),
        node("wiki/Odd.md", "Odd", "recipe"),
        node("agents/dana/wiki/Salary.md", "Salary", "topic", "dana"),
      ],
      hubs: [], edges: [], counts: { pages: 5, links: 0, broken: 0 }, truncated: false,
    } },
    sources: { data: [{ path: "sources/One.md", status: "pending", updated: 1 }] },
    projects: { error: "refused", status: 500 },
  };
  const tree = buildTree(library, same, true);
  const find = (label: string, nodes: TreeNode[] = tree): TreeNode | undefined => {
    for (const item of nodes) {
      const hit = item.label === label ? item : find(label, item.children || []);
      if (hit) return hit;
    }
    return undefined;
  };

  it("groups pages by type and agent, sorted by title", () => {
    expect(find("Topics")?.children?.map((item) => item.label)).toEqual(["A", "B"]);
    expect(find("People")?.children?.map((item) => item.label)).toEqual(["Rina"]);
    expect(find("Other notes")?.children?.map((item) => item.label)).toEqual(["Odd"]);
    expect(find("Salary")).toBeTruthy();
    expect(find("One")?.mark).toBe("pending");
  });

  it("says why a folder could not be read", () => {
    const memory = find("Shared memory");
    expect(memory?.children?.some((item) => item.message && item.retry)).toBe(true);
  });

  it("finds the folders around a note", () => {
    const href = refHref({ kind: "page", path: "wiki/Rina.md" });
    expect(ancestorsOf(tree, href)).toEqual(["wiki", "wiki/People"]);
    expect(ancestorsOf(tree, "#/knowledge?tab=pages&page=none")).toEqual([]);
  });

  it("ranks titles that start with the words first", () => {
    const titles = matchTitles(libraryEntries(library, same), "a").map((entry) => entry.title);
    expect(titles[0]).toBe("A");
    expect(titles).toContain("Salary");
  });
});

describe("note text", () => {
  it("makes a title from a note ID", () => {
    expect(noteTitle("starting-a-branch")).toBe("Starting a branch");
  });

  it("lists headings but not the comments in code", () => {
    expect(outlineOf("## One\n\n```sh\n# not a heading\n```\n\n### Two `x`").map((item) => item.text)).toEqual(["One", "Two x"]);
  });
});
