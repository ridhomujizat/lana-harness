import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { getAgentFile, saveAgentFile } from "../../api/agents";
import { ApiError } from "../../api/client";
import { PersonaTab } from "./persona";

vi.mock("../../api/agents", () => ({ getAgentFile: vi.fn(), saveAgentFile: vi.fn() }));

const contents: Record<string, string> = {
  memory: "Start with risks.\n§\nList owners.\nOne per line.\n",
  user: "Call me May.",
  job: "",
  agent: "You are an assistant.",
};

beforeEach(() => {
  vi.mocked(getAgentFile).mockImplementation(async (_, id) => {
    const content = contents[id] ?? "";
    return { content, version: id + "-v1", characters: content.length, limit: id === "agent" ? null : 4000 };
  });
  vi.mocked(saveAgentFile).mockImplementation(async (_, id, content) => ({
    version: id + "-v2", characters: content.length,
  }));
});

afterEach(() => vi.clearAllMocks());

describe("Instructions and memory", () => {
  it("shows notes without file syntax and edits just this agent’s memory", async () => {
    render(<PersonaTab name="editor" />);
    await screen.findByText("Start with risks.");
    expect(screen.getByText("Call me May.")).toBeTruthy();
    expect(screen.queryByText(/\.md|§/i)).toBeNull();
    expect(screen.getByRole("form", { name: "Working style" }).textContent).toContain("You are an assistant.");
    const notes = within(screen.getByRole("form", { name: "This agent’s memory" }));
    fireEvent.click(notes.getByText("Edit"));
    fireEvent.click(notes.getByRole("button", { name: "Remove note 1" }));
    expect((notes.getByRole("textbox") as HTMLTextAreaElement).value).toBe("List owners.\nOne per line.");
    fireEvent.click(notes.getByText("Add note"));
    fireEvent.change(notes.getAllByRole("textbox")[1]!, { target: { value: "Keep it brief." } });
    fireEvent.click(notes.getByText("Save"));
    await notes.findByText("Saved for the next message.");
    expect(saveAgentFile).toHaveBeenCalledWith("editor", "memory", "List owners.\nOne per line.\n§\nKeep it brief.", "memory-v1");
    expect(saveAgentFile).toHaveBeenCalledTimes(1);
  });

  it("edits the working style without changing the job or shared preferences", async () => {
    render(<PersonaTab name="editor" />);
    const section = within(screen.getByRole("form", { name: "Working style" }));
    fireEvent.click(await section.findByText("Edit"));
    fireEvent.change(section.getByRole("textbox"), { target: { value: "Work in small steps." } });
    fireEvent.click(section.getByText("Save"));
    await section.findByText("Saved for the next message.");
    expect(saveAgentFile).toHaveBeenCalledWith("editor", "agent", "Work in small steps.", "agent-v1");
    expect(saveAgentFile).toHaveBeenCalledTimes(1);
  });

  it("handles a concurrent memory update without discarding edits to the job", async () => {
    vi.mocked(saveAgentFile).mockRejectedValueOnce(new ApiError(409, "stale_version", "changed"));
    render(<PersonaTab name="editor" />);
    const job = within(screen.getByRole("form", { name: "What should this agent do?" }));
    fireEvent.click(await job.findByText("Add"));
    fireEvent.change(job.getByRole("textbox"), { target: { value: "Write reports." } });
    const shared = within(screen.getByRole("form", { name: "Shared across all agents" }));
    fireEvent.click(shared.getByText("Edit"));
    fireEvent.change(shared.getByRole("textbox"), { target: { value: "Call me Mae." } });
    fireEvent.click(shared.getByText("Save"));
    fireEvent.click(await shared.findByText("Reload section"));
    await shared.findByText("Call me May.");
    expect(saveAgentFile).toHaveBeenCalledWith("editor", "user", "Call me Mae.", "user-v1");
    fireEvent.click(job.getByText("Save"));
    await waitFor(() => expect(saveAgentFile).toHaveBeenLastCalledWith("editor", "job", "Write reports.", "job-v1"));
  });
});
