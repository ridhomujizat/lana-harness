import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ApiError } from "../api/client";
import * as workbenchApi from "../api/workbench";
import { SettingsWorkbenchPage } from "./settings-workbench";

/* Spec 89 REQ-WLR-020: Settings > Workbench holds the restore mode, the core
   row with Restart Workbench (spec 84). Mocking the api module keeps the tests off the network. */

vi.mock("../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench")>();
  return {
    ...actual,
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

function renderPage() {
  return render(<SettingsWorkbenchPage />);
}

function restoreSection(): HTMLElement {
  return screen.getByRole("heading", { name: "Restore" }).closest("section") as HTMLElement;
}

beforeEach(() => {
  vi.clearAllMocks();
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
