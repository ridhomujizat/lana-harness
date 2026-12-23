import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, request } from "../api/client";
import { noteHref, projectHref } from "./knowledge-shared";
import { forgetKnowledgeSession } from "./knowledge-shell";
import { answer, daemonAnswers, RoutedKnowledge, testStatus } from "./knowledge-testing";
import type { Answers } from "./knowledge-testing";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

let answers: Answers;
const FOLDER = projectHref("demo");

beforeEach(() => {
  window.localStorage.clear();
  window.history.replaceState(null, "", FOLDER);
  forgetKnowledgeSession();
  answers = daemonAnswers();
  vi.mocked(request).mockReset().mockImplementation(((method: string, path: string) => answer(answers, method, path)) as typeof request);
});

const shown = async () =>
  within(await screen.findByRole("list", { name: "Project notes" })).getAllByRole("link").map((row) => row.querySelector("strong")?.textContent);

describe("a shared project (REQ-KRD-040)", () => {
  it("counts the filters within the search and the writer", async () => {
    render(<RoutedKnowledge />);
    expect(await shown()).toEqual(["Starting a branch", "Proxy tests"]);
    expect(screen.getByRole("button", { name: "Active 2" })).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Search notes"), { target: { value: "branch" } });
    expect(await screen.findByText(/2 of 3 notes match “branch”/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Active 1" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Expired 1" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Clear search" }));
    expect(await shown()).toEqual(["Starting a branch", "Proxy tests"]);
  });

  it("keeps the search when a note is read and left again", async () => {
    render(<RoutedKnowledge />);
    await shown();
    fireEvent.change(screen.getByLabelText("Search notes"), { target: { value: "branch" } });
    await screen.findByText(/2 of 3 notes match/);
    act(() => { window.location.hash = noteHref("demo", "starting-a-branch"); });
    await screen.findByRole("article");
    act(() => { window.location.hash = FOLDER; });
    expect(await screen.findByText(/2 of 3 notes match/)).toBeTruthy();
    expect((screen.getByLabelText("Search notes") as HTMLInputElement).value).toBe("branch");
  });

  it("points to matches that another filter hides", async () => {
    render(<RoutedKnowledge />);
    await shown();
    fireEvent.change(screen.getByLabelText("Search notes"), { target: { value: "demo" } });
    expect(await screen.findByText("1 expired note matches.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show expired" }));
    expect(await shown()).toEqual(["Old demo"]);
  });

  it("reports a failure instead of an empty project", async () => {
    answers["GET /v1/knowledge/memory/notes"] = new ApiError(500, "internal", "locked");
    render(<RoutedKnowledge />);
    expect(await screen.findByText("Could not read shared memory")).toBeTruthy();
    expect(screen.queryByText(/No active notes/)).toBeNull();
    answers = daemonAnswers();
    fireEvent.click(within(screen.getByText("Could not read shared memory").closest(".kn-state") as HTMLElement).getByRole("button", { name: "Try again" }));
    expect(await shown()).toHaveLength(2);
  });

  it("shows how to share the first project", async () => {
    answers["GET /v1/knowledge/memory/projects"] = [];
    window.history.replaceState(null, "", "#/knowledge?tab=memory");
    render(<RoutedKnowledge />);
    expect(await screen.findByText("No shared projects on this device")).toBeTruthy();
    expect(screen.getByText(/lana memory init/)).toBeTruthy();
  });
});

describe("a shared note (REQ-KRD-041)", () => {
  it("says who saved it, what agents get, and shares only the reviewed version", async () => {
    window.history.replaceState(null, "", noteHref("demo", "starting-a-branch"));
    render(<RoutedKnowledge />);
    const note = await screen.findByRole("article", { name: "Starting a branch" });
    expect(within(note).getByText("from client setup, not verified")).toBeTruthy();
    expect(screen.getByText(/Example only/)).toBeTruthy();
    expect(screen.getByText("- starting-a-branch.md — Branch policy")).toBeTruthy();
    expect(screen.getByText("Codex, Claude Code")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Review and add to wiki" }));
    expect(screen.getByText(/Other agents can find/)).toBeTruthy();
    expect(vi.mocked(request).mock.calls.some(([method]) => method === "POST")).toBe(false);
    fireEvent.click(screen.getByText("Save and compile"));
    const source = await screen.findByText("Read source");
    expect(source.getAttribute("href")).toBe("#/knowledge?tab=sources&source=sources%2FBranch+%231.md");
    expect(request).toHaveBeenCalledWith("POST", "/v1/knowledge/memory/publish", {
      project: "demo", id: "starting-a-branch", revision: "rev-starting-a-branch",
    });
  });

  it("keeps an expired note readable but does not share it", async () => {
    window.history.replaceState(null, "", noteHref("demo", "old-demo"));
    render(<RoutedKnowledge />);
    await screen.findByRole("article", { name: "Old demo" });
    expect(screen.getByText(/They can still open it by its ID/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Review and add to wiki" })).toBeNull();
  });

  it("says when the note was archived", async () => {
    window.history.replaceState(null, "", noteHref("demo", "nope"));
    render(<RoutedKnowledge />);
    expect(await screen.findByText("This note is no longer available")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to demo" }).getAttribute("href")).toBe(FOLDER);
  });

  it("stays readable while the wiki is off", async () => {
    answers["GET /v1/knowledge"] = { ...testStatus, available: false, agent: "" };
    render(<RoutedKnowledge />);
    expect(await shown()).toHaveLength(2);
    act(() => { window.location.hash = "#/knowledge?tab=graph"; });
    expect(await screen.findByText("Knowledge is off")).toBeTruthy();
    await waitFor(() => expect(screen.getByRole("link", { name: "Proxy tests" })).toBeTruthy());
  });
});

describe("a note that two laptops changed (REQ-MSY-013, REQ-MSY-023)", () => {
  const version = (revision: string, device_name: string, body: string, more = {}) => ({
    revision, device_name, body, description: "Branch policy", time: "2026-12-23T10:02:00Z", deleted: false, current: false, ...more,
  });
  const mac = version("aaa", "MacBook Pro", "Same line\nUse worktrees", { current: true });
  const nixos = version("bbb", "NixOS laptop", "Same line\nUse branches");
  const posts = () => vi.mocked(request).mock.calls.filter(([method]) => method === "POST");
  const noteCalls = () => vi.mocked(request).mock.calls.filter(([, path]) => path.startsWith("/v1/knowledge/memory/note?")).length;
  const conflict = (...versions: unknown[]) => { answers["GET /v1/memory/sync/conflict"] = { versions }; };
  const from = async (laptop: string) => within(await screen.findByRole("region", { name: "Version from " + laptop }));

  beforeEach(() => {
    window.history.replaceState(null, "", noteHref("demo", "starting-a-branch"));
  });

  it("shows both versions and keeps the chosen one", async () => {
    conflict(mac, nixos);
    answers["POST /v1/memory/sync/resolve"] = () => {
      conflict();
      return {};
    };
    render(<RoutedKnowledge />);
    expect(await screen.findByText("MacBook Pro and NixOS laptop changed this note")).toBeTruthy();
    expect(screen.getByText(".conflicts")).toBeTruthy();
    expect((await from("MacBook Pro")).getByText("Shown below")).toBeTruthy();
    const other = await from("NixOS laptop");
    expect(other.getByText(/23 Dec 2026/)).toBeTruthy();
    expect(other.getByText("Use branches").tagName).toBe("MARK");
    expect(other.getByText("Same line").tagName).not.toBe("MARK");
    const before = noteCalls();
    fireEvent.click(other.getByRole("button", { name: "Keep this version" }));
    expect(await screen.findByText("Kept the version from NixOS laptop.")).toBeTruthy();
    expect(posts()).toEqual([["POST", "/v1/memory/sync/resolve", {
      project: "demo", id: "starting-a-branch", keep: "bbb", seen: ["aaa", "bbb"],
    }]]);
    expect(noteCalls()).toBe(before + 1);
    expect(screen.queryByRole("region", { name: "Conflict" })).toBeNull();
  });

  it("keeps a deletion and leaves the note", async () => {
    conflict(mac, version("deleted", "NixOS laptop", "", { deleted: true, description: "" }));
    answers["POST /v1/memory/sync/resolve"] = {};
    render(<RoutedKnowledge />);
    const gone = await from("NixOS laptop");
    expect(gone.getByText("Deleted on NixOS laptop")).toBeTruthy();
    fireEvent.click(gone.getByRole("button", { name: "Keep this version" }));
    expect(await shown()).toHaveLength(2);
    expect(posts()[0]?.[2]).toEqual({
      project: "demo", id: "starting-a-branch", keep: "deleted", seen: ["aaa", "deleted"],
    });
  });

  it("reads the versions again when they changed meanwhile", async () => {
    conflict(mac, nixos);
    answers["POST /v1/memory/sync/resolve"] = () => {
      conflict(mac, version("ccc", "NixOS laptop", "Third text"));
      return new ApiError(409, "conflict", "the note changed");
    };
    render(<RoutedKnowledge />);
    fireEvent.click((await from("NixOS laptop")).getByRole("button", { name: "Keep this version" }));
    expect(await screen.findByText(/The note changed while you were choosing/)).toBeTruthy();
    expect((await from("NixOS laptop")).getByText("Third text")).toBeTruthy();
  });

  it("keeps the choice open when saving fails", async () => {
    conflict(mac, nixos);
    answers["POST /v1/memory/sync/resolve"] = new ApiError(500, "internal", "disk full");
    render(<RoutedKnowledge />);
    fireEvent.click((await from("NixOS laptop")).getByRole("button", { name: "Keep this version" }));
    expect((await screen.findByRole("alert")).textContent).toBe("disk full");
    expect((await from("NixOS laptop")).getByRole<HTMLButtonElement>("button", { name: "Keep this version" }).disabled).toBe(false);
  });

  it("marks the note in the project", async () => {
    window.history.replaceState(null, "", FOLDER);
    answers["GET /v1/memory/sync"] = {
      enabled: true, devices: [], projects: [{ id: "demo", conflicts: [{ id: "proxy-tests", description: "" }] }],
    };
    render(<RoutedKnowledge />);
    const marked = (await screen.findByText("Conflict")).closest("a");
    expect(marked?.getAttribute("href")).toBe(noteHref("demo", "proxy-tests"));
  });

  it.each([
    ["an older daemon", new ApiError(404, "not_found", "no route")],
    ["an answer without versions", {}],
  ])("shows the note as usual with %s", async (_name, value) => {
    answers["GET /v1/memory/sync"] = value;
    answers["GET /v1/memory/sync/conflict"] = value;
    const { unmount } = render(<RoutedKnowledge />);
    expect(await screen.findByRole("article", { name: "Starting a branch" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Conflict" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    unmount();
    window.history.replaceState(null, "", FOLDER);
    render(<RoutedKnowledge />);
    expect(await shown()).toHaveLength(2);
  });
});
