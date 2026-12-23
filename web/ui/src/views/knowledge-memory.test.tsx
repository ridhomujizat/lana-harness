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
