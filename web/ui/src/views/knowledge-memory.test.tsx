import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { request } from "../api/client";
import { MemoryTab } from "./knowledge-memory";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

const wiki = { agent: "assistant", path: "/vault/project notes" };
const base = "/v1/knowledge/memory/";
const note = {
  id: "branch", description: "Branch policy", source: "codex", updated: "2026-12-03",
  active: true, revision: "abc", body: "Full **details**", preview: "- branch.md — Branch policy",
};
const expired = { ...note, id: "old", active: false, description: "Old policy" };

beforeEach(() => {
  vi.mocked(request).mockReset().mockImplementation(async (method, path) => {
    const url = new URL(path, "http://localhost");
    if (url.pathname === base + "projects") return [{ id: "demo", readers: ["codex"], writers: [] }];
    if (url.pathname === base + "notes") return [note, expired];
    if (url.pathname === base + "note") return url.searchParams.get("id") === "old" ? expired : note;
    if (method === "POST" && path === base + "publish") return { queued: true, path: "sources/Branch #1.md" };
    throw new Error("Unexpected request " + path);
  });
});

describe("Shared memory", () => {
  it("shows the actual preview and publishes only the reviewed version after confirmation", async () => {
    render(<MemoryTab wiki={wiki} />);
    expect(await screen.findByText("details")).toBeTruthy();
    fireEvent.click(screen.getByText("Agent view"));
    expect(screen.getByText(note.preview)).toBeTruthy();
    expect(screen.queryByText("details")).toBeNull();
    fireEvent.click(screen.getByText("Add to wiki"));
    expect(screen.getByText(/Other agents can find/)).toBeTruthy();
    expect(vi.mocked(request).mock.calls.some(([method]) => method === "POST")).toBe(false);
    fireEvent.click(screen.getByText("Save and compile"));
    const source = await screen.findByText("Open source in Obsidian");
    expect(source.getAttribute("href")).toBe("obsidian://open?path=%2Fvault%2Fproject%20notes%2Fsources%2FBranch%20%231.md");
    expect(request).toHaveBeenCalledWith("POST", base + "publish", { project: "demo", id: "branch", revision: "abc" });
  });

  it("keeps expired notes readable and out of automatic recall and publication", async () => {
    render(<MemoryTab wiki={wiki} />);
    await screen.findByText("details");
    fireEvent.click(screen.getByText("Expired"));
    await screen.findByRole("heading", { name: "Old" });
    expect(screen.queryByText("Add to wiki")).toBeNull();
    fireEvent.click(screen.getByText("Agent view"));
    expect(screen.getByText("Excluded from automatic recall.")).toBeTruthy();
  });

  it("allows searching while compilation is unavailable", async () => {
    render(<MemoryTab wiki={{ agent: "", path: "" }} />);
    await screen.findByText("details");
    expect(screen.queryByText("Add to wiki")).toBeNull();
    fireEvent.change(screen.getByLabelText("Search notes"), { target: { value: "a & b" } });
    await waitFor(() => expect(request).toHaveBeenCalledWith(
      "GET", base + "notes?project=demo&q=a+%26+b", undefined, expect.anything()
    ));
  });
});
