import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, request } from "../api/client";
import { __setDevicesForTest } from "../api/devices";
import { fixtureOnlinePeer } from "../preview/devices-fixtures";
import { forgetKnowledgeSession } from "./knowledge-shell";
import { answer, daemonAnswers, RoutedKnowledge } from "./knowledge-testing";
import type { Answers } from "./knowledge-testing";
import { pageHref } from "./knowledge-shared";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

let answers: Answers;
const BUILD = pageHref("wiki/Build.md");
const RELEASE = pageHref("wiki/Release.md");
const setPhone = (phone: boolean) => {
  window.matchMedia = ((query: string) => ({
    matches: query.includes("max-width: 900px") ? phone : !phone,
    media: query, addEventListener: () => {}, removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia;
};

beforeEach(() => {
  setPhone(false);
  __setDevicesForTest([]);
  window.localStorage.clear();
  window.history.replaceState(null, "", "#/knowledge");
  forgetKnowledgeSession();
  answers = daemonAnswers();
  vi.mocked(request).mockReset().mockImplementation(((method: string, path: string) => answer(answers, method, path)) as typeof request);
});

const tabs = () => within(screen.getByRole("navigation", { name: "Open notes" })).getAllByRole("link").map((link) => link.textContent);

describe("reading a note (REQ-KRD-020)", () => {
  it("shows the text with its outline, links and sources", async () => {
    window.location.hash = BUILD;
    render(<RoutedKnowledge />);
    const note = await screen.findByRole("article", { name: "Build" });
    expect(within(note).getByRole("link", { name: "Release" }).getAttribute("href")).toBe(RELEASE);
    expect(within(note).getByText("Nowhere").getAttribute("data-tip")).toBe("No note with this title yet");
    const side = screen.getByRole("complementary", { name: "Note details" });
    expect(within(side).getByRole("button", { name: "Second" })).toBeTruthy();
    expect(within(side).getByText("Linked from · 1")).toBeTruthy();
    expect(within(side).getByText("See Build first")).toBeTruthy();
    expect(within(side).getByText("Original sources · 1")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Note details" }));
    expect(screen.queryByRole("complementary", { name: "Note details" })).toBeNull();
  });

  it("tells a missing note from a failed request", async () => {
    window.location.hash = pageHref("wiki/Gone.md");
    render(<RoutedKnowledge />);
    expect(await screen.findByText("This note is no longer available")).toBeTruthy();
    answers["GET /v1/knowledge/page"] = new ApiError(500, "internal", "disk is busy");
    act(() => { window.location.hash = BUILD; });
    expect(await screen.findByText("Could not open this note")).toBeTruthy();
    expect(screen.getByText("disk is busy")).toBeTruthy();
    answers = daemonAnswers();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("article", { name: "Build" })).toBeTruthy();
  });

  it("clears the page of a laptop that goes offline", async () => {
    vi.mocked(request).mockImplementation(((method: string, path: string) =>
      answer(answers, method, path.replace(/^\/v1\/devices\/[^/]+\/api/, "/v1"))) as typeof request);
    __setDevicesForTest([fixtureOnlinePeer]);
    window.location.hash = pageHref("wiki/Release.md", fixtureOnlinePeer.id);
    render(<RoutedKnowledge />);
    expect(await screen.findByText("How a release is made.")).toBeTruthy();
    act(() => __setDevicesForTest([]));
    expect(await screen.findByText("This laptop is offline")).toBeTruthy();
    expect(screen.queryByText("How a release is made.")).toBeNull();
  });
});

describe("tabs (REQ-KRD-011)", () => {
  it("opens a ⌘-clicked link in a new tab and closes back to the first", async () => {
    window.location.hash = BUILD;
    render(<RoutedKnowledge />);
    const note = await screen.findByRole("article", { name: "Build" });
    fireEvent.click(within(note).getByRole("link", { name: "Release" }), { metaKey: true });
    expect(await screen.findByRole("article", { name: "Release" })).toBeTruthy();
    expect(tabs()).toEqual(["Build", "Release"]);
    fireEvent.click(screen.getByRole("button", { name: "Close Release" }));
    expect(await screen.findByRole("article", { name: "Build" })).toBeTruthy();
    expect(tabs()).toEqual(["Build"]);
  });

  it("continues with the last note when Knowledge is opened again", async () => {
    window.location.hash = BUILD;
    const first = render(<RoutedKnowledge />);
    await screen.findByRole("article", { name: "Build" });
    first.unmount();
    window.location.hash = "#/knowledge";
    render(<RoutedKnowledge />);
    expect(await screen.findByRole("article", { name: "Build" })).toBeTruthy();
    expect(tabs()).toEqual(["Build"]);
  });
});

describe("finding a note (REQ-KRD-030)", () => {
  it("matches titles at once and then the text inside notes", async () => {
    window.location.hash = BUILD;
    render(<RoutedKnowledge />);
    await screen.findByRole("article", { name: "Build" });
    fireEvent.keyDown(window, { key: "k", metaKey: true });
    const dialog = screen.getByRole("dialog", { name: "Find a note" });
    const input = within(dialog).getByRole("combobox");
    fireEvent.change(input, { target: { value: "rel" } });
    expect(within(dialog).getByRole("option", { selected: true }).textContent).toContain("Release");
    const inside = await within(dialog).findByRole("group", { name: "Inside notes" });
    expect(within(inside).getByText("a warm connection")).toBeTruthy();
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(within(dialog).getByRole("option", { selected: true }).textContent).toContain("Lana");
    fireEvent.keyDown(input, { key: "ArrowUp" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(await screen.findByRole("article", { name: "Release" })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps the title matches when the text search fails", async () => {
    answers["GET /v1/knowledge/search"] = new ApiError(503, "unavailable", "off");
    answers["GET /v1/knowledge/memory/notes"] = new ApiError(500, "internal", "off");
    window.location.hash = "#/knowledge?tab=new";
    render(<RoutedKnowledge />);
    await screen.findByRole("heading", { name: "Open a note" });
    fireEvent.click(screen.getByRole("button", { name: /Find a note/ }));
    const input = screen.getByRole("combobox");
    fireEvent.change(input, { target: { value: "rel" } });
    expect(screen.getByRole("option").textContent).toContain("Release");
    fireEvent.change(input, { target: { value: "zzz" } });
    expect(await screen.findByText("No notes match “zzz”.")).toBeTruthy();
  });
});

describe("on a phone (REQ-KRD-050)", () => {
  it("shows the files, then one note with a way back", async () => {
    setPhone(true);
    render(<RoutedKnowledge />);
    const tree = await screen.findByRole("navigation", { name: "Notes" });
    expect(screen.queryByRole("navigation", { name: "Open notes" })).toBeNull();
    act(() => { window.location.hash = within(tree).getByRole("link", { name: "Build" }).getAttribute("href") || ""; });
    await screen.findByRole("article", { name: "Build" });
    expect(screen.queryByRole("navigation", { name: "Notes" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Links · 1" }));
    expect(within(screen.getByRole("dialog")).getByText("See Build first")).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("link", { name: "Back to Topics" }).getAttribute("href")).toBe("#/knowledge");
  });
});
