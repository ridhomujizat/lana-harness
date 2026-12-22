import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { request } from "../api/client";
import { SourcesTab } from "./knowledge-sources";
import { openHref, pageHref } from "./knowledge-shared";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

const item = { path: "sources/Branch notes.md", status: "done", updated: 1700000000000 };
const base = "/v1/knowledge/";
beforeEach(() => {
  vi.mocked(request).mockReset().mockImplementation(async (method, path) => {
    const resource = path.split("?")[0];
    if (resource === base + "sources" && method === "GET") return [item];
    if (resource === base + "sources") return { path: item.path, queued: true };
    if (resource === base + "rules") return { text: "Cite sources.", revision: "v1" };
    if (resource === base + "clip") return { title: "Public article", text: "Clip preview" };
    if (resource === base + "source") return { ...item, text: "A **decision**", pages: [{ title: "Build", path: "wiki/Build.md" }] };
    throw new Error(path);
  });
});

describe("Lana source library", () => {
  it("navigates between evidence and compiled pages", async () => {
    render(<SourcesTab agent="lana" reload={0} />);
    await screen.findByText("decision");
    expect(screen.getByRole("link", { name: "Build" }).getAttribute("href")).toBe(pageHref("wiki/Build.md"));
    expect(openHref("sources/Branch notes")).toBe("#/knowledge?tab=sources&source=sources%2FBranch+notes.md");
    fireEvent.click(screen.getByText("Raw Markdown"));
    expect(screen.getByText("A **decision**")).toBeTruthy();
  });

  it("previews a URL and saves only the reviewed content", async () => {
    render(<SourcesTab agent="lana" reload={0} />);
    fireEvent.click(screen.getByText("Add source"));
    fireEvent.change(screen.getByLabelText("Public article URL"), { target: { value: "https://example.org/" } });
    fireEvent.click(screen.getByText("Preview article"));
    const body = await screen.findByDisplayValue("Clip preview");
    expect(vi.mocked(request).mock.calls.filter(([method]) => method === "POST")).toHaveLength(1);
    fireEvent.change(body, { target: { value: "Reviewed" } });
    fireEvent.click(screen.getByText("Save and compile"));
    await screen.findByText(/Lana will compile/);
    expect(request).toHaveBeenCalledWith("POST", base + "sources", { title: "Public article", text: "Reviewed" });
    expect(window.location.hash).toBe(openHref(item.path));
  });

  it("uses the rules revision when submitting edits", async () => {
    render(<SourcesTab agent="lana" reload={0} />);
    fireEvent.click(screen.getByText("Wiki rules"));
    const textarea = await screen.findByDisplayValue("Cite sources.");
    fireEvent.change(textarea, { target: { value: "Keep references." } });
    fireEvent.click(screen.getByText("Save rules"));
    await waitFor(() => expect(request).toHaveBeenCalledWith("PUT", base + "rules", { text: "Keep references.", revision: "v1" }));
    await screen.findByText("Wiki rules saved.");
  });
});
