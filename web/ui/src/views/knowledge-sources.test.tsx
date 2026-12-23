import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { request } from "../api/client";
import { openHref, pageHref } from "./knowledge-shared";
import { forgetKnowledgeSession } from "./knowledge-shell";
import { answer, daemonAnswers, RoutedKnowledge } from "./knowledge-testing";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

const PATH = "sources/Branch notes.md";
const base = "/v1/knowledge/";

beforeEach(() => {
  window.localStorage.clear();
  window.history.replaceState(null, "", "#/knowledge?tab=sources");
  forgetKnowledgeSession();
  const answers = daemonAnswers();
  vi.mocked(request).mockReset().mockImplementation(((method: string, path: string) => answer(answers, method, path)) as typeof request);
});

describe("Lana source library", () => {
  it("lists the sources with their state", async () => {
    render(<RoutedKnowledge />);
    const list = await screen.findByRole("list", { name: "Sources" });
    expect(within(list).getAllByRole("link").map((row) => row.getAttribute("href"))).toEqual([
      openHref(PATH), openHref("sources/Scan.pdf"),
    ]);
    expect(within(list).getByText("Failed")).toBeTruthy();
  });

  it("navigates between evidence and compiled pages", async () => {
    window.location.hash = openHref(PATH);
    render(<RoutedKnowledge />);
    await screen.findByText("decision");
    const side = screen.getByRole("complementary", { name: "Note details" });
    expect(within(side).getByRole("link", { name: "Build" }).getAttribute("href")).toBe(pageHref("wiki/Build.md"));
    expect(openHref("sources/Branch notes")).toBe("#/knowledge?tab=sources&source=sources%2FBranch+notes.md");
    fireEvent.click(screen.getByText("Raw Markdown"));
    expect(screen.getByText("A **decision**")).toBeTruthy();
  });

  it("previews a URL and saves only the reviewed content", async () => {
    render(<RoutedKnowledge />);
    await screen.findByRole("list", { name: "Sources" });
    fireEvent.click(screen.getAllByRole("button", { name: "Add source" })[0] as HTMLElement);
    fireEvent.change(screen.getByLabelText("Public article URL"), { target: { value: "https://example.org/" } });
    fireEvent.click(screen.getByText("Preview article"));
    const body = await screen.findByDisplayValue("Clip preview");
    expect(vi.mocked(request).mock.calls.filter(([method]) => method === "POST")).toHaveLength(1);
    fireEvent.change(body, { target: { value: "Reviewed" } });
    fireEvent.click(screen.getByText("Save and compile"));
    await screen.findByText(/Lana will compile/);
    expect(request).toHaveBeenCalledWith("POST", base + "sources", { title: "Public article", text: "Reviewed" });
    expect(window.location.hash).toBe(openHref(PATH));
  });

  it("uses the rules revision when submitting edits", async () => {
    render(<RoutedKnowledge />);
    fireEvent.click(await screen.findByRole("button", { name: "Wiki rules" }));
    const textarea = await screen.findByDisplayValue("Cite sources.");
    fireEvent.change(textarea, { target: { value: "Keep references." } });
    fireEvent.click(screen.getByText("Save rules"));
    await waitFor(() => expect(request).toHaveBeenCalledWith("PUT", base + "rules", { text: "Keep references.", revision: "v1" }));
    await screen.findByText("Wiki rules saved.");
  });
});
