import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { getCodingAgents, putCodingAgent } from "../api/coding-agents";
import type { CodingAgent, CodingAgents } from "../api/coding-agents";
import { CodingAgentsSection } from "./coding-agents";

vi.mock("../api/coding-agents", () => ({ getCodingAgents: vi.fn(), putCodingAgent: vi.fn() }));

const none: CodingAgent = { id: "claude", state: "none", missing: ["workbench", "memory"] };
const installed: CodingAgent = { id: "claude", state: "installed", missing: [] };

function answer(agents: CodingAgent[], extra: Partial<CodingAgents> = {}): CodingAgents {
  return { allowed: true, projects: 2, agents, ...extra };
}

const row = async (name: string) => within(await screen.findByRole("listitem", { name }));

describe("CodingAgentsSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("offers the action that fits each state and names the missing part", async () => {
    vi.mocked(getCodingAgents).mockResolvedValue(
      answer([
        installed,
        { id: "codex", state: "outdated", missing: ["memory"] },
        { id: "agy", state: "none", missing: ["workbench", "memory"] },
      ])
    );
    render(<CodingAgentsSection />);
    const claude = await row("Claude Code");
    expect(claude.getByRole("button", { name: "Reinstall in Claude Code" })).toBeTruthy();
    expect(claude.getByRole("button", { name: "Remove from Claude Code" })).toBeTruthy();
    const codex = await row("Codex");
    expect(codex.getByText("Update needed")).toBeTruthy();
    expect(codex.getByText(/older Lana: shared memory\./)).toBeTruthy();
    expect(codex.getByText(/run \/hooks in Codex/)).toBeTruthy();
    expect(codex.getByRole("button", { name: "Update in Codex" })).toBeTruthy();
    const agy = await row("Antigravity");
    expect(agy.getByRole("button", { name: "Install in Antigravity" })).toBeTruthy();
    expect(agy.queryByRole("button", { name: /Remove/ })).toBeNull();
  });

  it("installs, then shows the new state and what to do next", async () => {
    vi.mocked(getCodingAgents).mockResolvedValue(answer([none]));
    vi.mocked(putCodingAgent).mockResolvedValue(answer([installed]));
    render(<CodingAgentsSection />);
    fireEvent.click(await screen.findByRole("button", { name: "Install in Claude Code" }));
    expect(await screen.findByText(/Claude Code is set up. Restart its open sessions/)).toBeTruthy();
    expect(putCodingAgent).toHaveBeenCalledWith("claude", true);
    expect(screen.getByText("Installed")).toBeTruthy();
  });

  it("shows why an install failed and claims no success", async () => {
    vi.mocked(getCodingAgents).mockResolvedValue(answer([none]));
    vi.mocked(putCodingAgent).mockResolvedValue(answer([{ ...none, error: "settings.json is not valid JSON" }]));
    render(<CodingAgentsSection />);
    fireEvent.click(await screen.findByRole("button", { name: "Install in Claude Code" }));
    expect((await screen.findByRole("alert")).textContent).toBe("settings.json is not valid JSON");
    expect(screen.queryByText(/is set up/)).toBeNull();
  });

  it("has no buttons for a missing agent or a test daemon", async () => {
    vi.mocked(getCodingAgents).mockResolvedValue(answer([{ id: "agy", state: "absent", missing: [] }]));
    const first = render(<CodingAgentsSection />);
    expect(await screen.findByText("Not found")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    first.unmount();
    vi.mocked(getCodingAgents).mockResolvedValue(answer([none], { allowed: false }));
    render(<CodingAgentsSection />);
    expect(await screen.findByText(/Only the main Lana/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("says so when no project shares memory yet", async () => {
    vi.mocked(getCodingAgents).mockResolvedValue(answer([none], { projects: 0 }));
    render(<CodingAgentsSection />);
    expect(await screen.findByText("lana memory init")).toBeTruthy();
  });
});
