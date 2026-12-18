import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";
import * as workbenchApi from "../api/workbench";
import type { AgentHookState } from "../api/workbench";
import { SettingsWorkbenchPage } from "./settings-workbench";

/* Spec 89 REQ-WLR-020: Settings > Workbench holds the restore mode, the core
   row with Restart Workbench (spec 84), and the agent hooks (spec 69 / 77).
   Mocking the api module keeps the tests off the network. */

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return {
    ...actual,
    getAgentHook: vi.fn(),
    setAgentHook: vi.fn(),
    getWorkbenchCore: vi.fn(),
    restartWorkbenchCore: vi.fn(),
    getWorkbenchRestore: vi.fn(),
    setWorkbenchRestore: vi.fn(),
    getWorkbenchDropsRetention: vi.fn(),
    setWorkbenchDropsRetention: vi.fn(),
    getNewSpaceSettings: vi.fn(),
    setNewSpaceSettings: vi.fn(),
    getRecentFolders: vi.fn(),
    clearRecentFolders: vi.fn(),
  };
});

const claudeDir = { dir: "/Users/me/.claude", account: "claude-code", kind: "claude" as const, installed: true };
const agyDir = { dir: "/Users/me/.gemini/config", account: "antigravity", kind: "antigravity" as const, installed: true };

function hookState(over: Partial<AgentHookState>): AgentHookState {
  return { enabled: true, state: "on", needs_install: false, folders: [claudeDir, agyDir], ...over };
}

function renderPage() {
  return render(<SettingsWorkbenchPage />);
}

function restoreSection(): HTMLElement {
  return screen.getByRole("heading", { name: "Restore" }).closest("section") as HTMLElement;
}

function hooksSection(): HTMLElement {
  return screen.getByRole("heading", { name: "Agent hooks" }).closest("section") as HTMLElement;
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(workbenchApi.getAgentHook).mockResolvedValue(hookState({}));
  vi.mocked(workbenchApi.getWorkbenchRestore).mockResolvedValue({ agents: "open" });
  vi.mocked(workbenchApi.getWorkbenchDropsRetention).mockResolvedValue({ keep_days: 30 });
  vi.mocked(workbenchApi.getNewSpaceSettings).mockResolvedValue({ ...workbenchApi.NEW_SPACE_DEFAULTS });
  vi.mocked(workbenchApi.getRecentFolders).mockResolvedValue({
    folders: [
      { path: "/Users/me/a", display: "~/a", used_at: "2026-12-15T00:00:00Z", git: false },
      { path: "/Users/me/b", display: "~/b", used_at: "2026-12-14T00:00:00Z", git: false },
    ],
  });
  vi.mocked(workbenchApi.getWorkbenchCore).mockResolvedValue({
    running: true,
    version: "0.6.0-beta.13",
    commit: "aaa1111",
    daemon_version: "0.6.0-beta.14",
    daemon_commit: "bbb2222",
    outdated: true,
    sessions: 2,
  });
});

/* Spec 89 REQ-WLR-001, REQ-WLR-022: the restore mode, saved on change, with a
   note that it applies at the next Workbench start. */
describe("settings workbench restore", () => {
  it("shows the saved mode and saves a new one", async () => {
    vi.mocked(workbenchApi.setWorkbenchRestore).mockResolvedValue({ agents: "startup" });
    renderPage();
    const open = await screen.findByRole("tab", { name: "When opened" });
    expect(open.getAttribute("aria-selected")).toBe("true");
    expect(restoreSection().textContent).toContain("Applies the next time the Workbench starts");
    fireEvent.click(screen.getByRole("tab", { name: "At startup" }));
    expect(workbenchApi.setWorkbenchRestore).toHaveBeenCalledWith("startup");
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "At startup" }).getAttribute("aria-selected")).toBe("true"),
    );
  });

  it("goes back to the old mode when the save fails", async () => {
    vi.mocked(workbenchApi.setWorkbenchRestore).mockRejectedValue(new ApiError(500, "internal_error", "save failed"));
    renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: "Never" }));
    expect(await screen.findByText("save failed")).toBeTruthy();
    expect(screen.getByRole("tab", { name: "When opened" }).getAttribute("aria-selected")).toBe("true");
  });

  it("keeps Restart Workbench in the Restore section", async () => {
    renderPage();
    expect(await within(restoreSection()).findByRole("button", { name: "Restart Workbench" })).toBeTruthy();
  });
});

/* Spec 84 REQ-WBR-005: the Workbench section has the core row with Restart
   Workbench, which asks first. */
describe("settings workbench core", () => {
  it("shows the outdated core and restarts it after the confirm", async () => {
    vi.mocked(workbenchApi.restartWorkbenchCore).mockResolvedValue({
      running: true,
      version: "0.6.0-beta.14",
      commit: "bbb2222",
      daemon_version: "0.6.0-beta.14",
      daemon_commit: "bbb2222",
      outdated: false,
      sessions: 2,
    });
    renderPage();
    await screen.findByRole("heading", { name: "Restore" });
    const section = restoreSection();
    expect(await within(section).findByText("Workbench core")).toBeTruthy();
    expect(within(section).getByText("Outdated")).toBeTruthy();
    expect(within(section).getByText(/Restart to use the new version \(0\.6\.0-beta\.14\)/)).toBeTruthy();

    fireEvent.click(within(section).getByRole("button", { name: "Restart Workbench" }));
    expect(
      screen.getByText("All terminal panes close and reopen. Claude Code, Antigravity and Codex conversations resume; a running turn stops."),
    ).toBeTruthy();
    expect(workbenchApi.restartWorkbenchCore).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Restart" }));
    expect(workbenchApi.restartWorkbenchCore).toHaveBeenCalledTimes(1);
    expect((await screen.findAllByText("Restarted. 2 panes restored.")).length).toBeGreaterThan(0);
    await waitFor(() => expect(within(restoreSection()).queryByText("Outdated")).toBeNull());
  });
});

/* Spec 77 REQ-WRA-009: the Workbench hook switch lives in Settings > General. */
describe("settings workbench hooks", () => {
  it("shows the switch with the folder count and no Install when every folder has the hooks", async () => {
    renderPage();
    const toggle = (await screen.findByRole("checkbox", {
      name: "Connect Claude Code, Antigravity and Codex to the Workbench",
    })) as HTMLInputElement;
    expect(toggle.checked).toBe(true);
    const section = hooksSection();
    expect(section.textContent).toContain("Installed in 2 of 2 folders (Claude 1, Antigravity 1).");
    expect(within(section).queryByRole("button", { name: "Install" })).toBeNull();
  });

  it("turns the hooks off from the switch", async () => {
    vi.mocked(workbenchApi.setAgentHook).mockResolvedValue(hookState({ enabled: false, state: "off" }));
    renderPage();
    const toggle = (await screen.findByRole("checkbox", {
      name: "Connect Claude Code, Antigravity and Codex to the Workbench",
    })) as HTMLInputElement;
    fireEvent.click(toggle);
    expect(workbenchApi.setAgentHook).toHaveBeenCalledWith(false);
    await waitFor(() => expect(toggle.checked).toBe(false));
    expect(hooksSection().textContent).not.toContain("Installed in");
  });

  it("offers Install while a folder lacks the hooks, even after the notice was dismissed", async () => {
    vi.mocked(workbenchApi.getAgentHook).mockResolvedValue(
      hookState({ enabled: false, state: "off", needs_install: true, folders: [{ ...claudeDir, installed: false }] }),
    );
    vi.mocked(workbenchApi.setAgentHook).mockResolvedValue(
      hookState({ needs_install: true, folders: [{ ...claudeDir, installed: false, error: "permission denied" }] }),
    );
    renderPage();
    await screen.findByRole("heading", { name: "Agent hooks" });
    fireEvent.click(await within(hooksSection()).findByRole("button", { name: "Install" }));
    expect(workbenchApi.setAgentHook).toHaveBeenCalledWith(true);
    expect(await screen.findByText("Some agent folders could not be updated")).toBeTruthy();
    expect(screen.getByText("/Users/me/.claude: permission denied")).toBeTruthy();
  });

  it("shows why the hooks could not be read", async () => {
    vi.mocked(workbenchApi.getAgentHook).mockRejectedValue(new ApiError(503, "unavailable", "hooks unavailable"));
    renderPage();
    expect(await screen.findByText("hooks unavailable")).toBeTruthy();
  });
});

/* Spec 90 REQ-WCH-005: with a Codex folder the row says how to trust the hooks. */
describe("settings workbench codex hooks", () => {
  it("counts the Codex folder and says to trust the hooks with /hooks", async () => {
    vi.mocked(workbenchApi.getAgentHook).mockResolvedValue(
      hookState({ folders: [claudeDir, agyDir, { dir: "/Users/me/.codex", account: "codex", kind: "codex", installed: true }] }),
    );
    renderPage();
    await screen.findByRole("checkbox", { name: "Connect Claude Code, Antigravity and Codex to the Workbench" });
    const text = hooksSection().textContent || "";
    expect(text).toContain("Installed in 3 of 3 folders (Claude 1, Antigravity 1, Codex 1).");
    expect(text).toContain("run /hooks in Codex");
  });

  it("says nothing about /hooks without a Codex folder", async () => {
    renderPage();
    await screen.findByRole("checkbox", { name: "Connect Claude Code, Antigravity and Codex to the Workbench" });
    expect(hooksSection().textContent).not.toContain("/hooks");
  });
});

/* Spec 71 REQ-WC-057a: Settings > Workbench > Dropped files. */
describe("settings workbench dropped files", () => {
  async function droppedSection(): Promise<HTMLElement> {
    const heading = await screen.findByRole("heading", { name: "Dropped files" });
    return heading.closest("section") as HTMLElement;
  }

  it("loads the saved value and shows the description", async () => {
    renderPage();
    const section = await droppedSection();
    const thirty = await within(section).findByRole("tab", { name: "30 days" });
    expect(thirty.getAttribute("aria-selected")).toBe("true");
    expect(section.textContent).toContain(
      "Files uploaded from a browser, a phone, a pasted image or a screenshot thumbnail are kept in the Lana home folder. Older ones are deleted once a day.",
    );
    expect(within(section).getByRole("tab", { name: "7 days" })).toBeTruthy();
    expect(within(section).getByRole("tab", { name: "90 days" })).toBeTruthy();
    expect(within(section).getByRole("tab", { name: "Forever" })).toBeTruthy();
  });

  it("saves a new value", async () => {
    vi.mocked(workbenchApi.setWorkbenchDropsRetention).mockResolvedValue({ keep_days: 7 });
    renderPage();
    const section = await droppedSection();
    await within(section).findByRole("tab", { name: "30 days" });
    fireEvent.click(within(section).getByRole("tab", { name: "7 days" }));
    expect(workbenchApi.setWorkbenchDropsRetention).toHaveBeenCalledWith(7);
    await waitFor(() =>
      expect(within(section).getByRole("tab", { name: "7 days" }).getAttribute("aria-selected")).toBe("true"),
    );
  });

  it("goes back to the old value and shows the error when the save fails", async () => {
    vi.mocked(workbenchApi.setWorkbenchDropsRetention).mockRejectedValue(new ApiError(500, "internal_error", "save failed"));
    renderPage();
    const section = await droppedSection();
    const thirty = await within(section).findByRole("tab", { name: "30 days" });
    expect(thirty.getAttribute("aria-selected")).toBe("true");
    fireEvent.click(within(section).getByRole("tab", { name: "90 days" }));
    expect(workbenchApi.setWorkbenchDropsRetention).toHaveBeenCalledWith(90);
    expect(await within(section).findByText("save failed")).toBeTruthy();
    expect(within(section).getByRole("tab", { name: "30 days" }).getAttribute("aria-selected")).toBe("true");
    expect(within(section).getByRole("tab", { name: "90 days" }).getAttribute("aria-selected")).toBe("false");
  });
});

/* Spec 91 REQ-WNS-033: Settings > Workbench > New spaces. */
describe("settings workbench new spaces", () => {
  function section(): HTMLElement {
    return screen.getByRole("heading", { name: "New spaces" }).closest("section") as HTMLElement;
  }

  it("comes first and shows the saved choices", async () => {
    renderPage();
    const agent = await screen.findByRole("tab", { name: "Agent" });
    expect(agent.getAttribute("aria-selected")).toBe("true");
    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(headings.slice(0, 2)).toEqual(["New spaces", "Restore"]);
    expect(within(section()).getByText("Last used")).toBeTruthy();
    expect(within(section()).getByText("Most room")).toBeTruthy();
    expect(await within(section()).findByText(/2 folders remembered/)).toBeTruthy();
  });

  it("saves Start a new space with, and goes back when the save fails", async () => {
    vi.mocked(workbenchApi.setNewSpaceSettings).mockResolvedValueOnce({ ...workbenchApi.NEW_SPACE_DEFAULTS, start: "agent_shell" });
    renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: "Agent + shell" }));
    expect(workbenchApi.setNewSpaceSettings).toHaveBeenCalledWith({ start: "agent_shell" });
    await waitFor(() => expect(screen.getByRole("tab", { name: "Agent + shell" }).getAttribute("aria-selected")).toBe("true"));

    vi.mocked(workbenchApi.setNewSpaceSettings).mockRejectedValueOnce(new ApiError(500, "internal_error", "newspace failed"));
    fireEvent.click(screen.getByRole("tab", { name: "Shell" }));
    expect(await screen.findByText("newspace failed")).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Agent + shell" }).getAttribute("aria-selected")).toBe("true");
  });

  it("clears the recent folders", async () => {
    vi.mocked(workbenchApi.clearRecentFolders).mockResolvedValue({ folders: [] });
    renderPage();
    await within(section()).findByText(/2 folders remembered/);
    fireEvent.click(within(section()).getByRole("button", { name: "Clear list" }));
    expect(workbenchApi.clearRecentFolders).toHaveBeenCalled();
    expect(await within(section()).findByText(/0 folders remembered/)).toBeTruthy();
  });
});
