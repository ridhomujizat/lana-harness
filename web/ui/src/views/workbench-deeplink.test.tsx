import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as api from "../api/workbench";
import * as router from "../api/router";

/* REQ-PJ-037: #/workbench?dir=<abs> reuses a space for that folder or creates
   one (shell tab) and leaves the query out of the hash. The page internals
   are stubbed as in workbench-page.test.tsx. */

vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  listWorkbenchSessions: vi.fn(),
  getWorkbenchLayout: vi.fn(),
  putWorkbenchLayout: vi.fn(() => Promise.resolve()),
  createWorkbenchSession: vi.fn(),
  killWorkbenchSession: vi.fn(() => Promise.resolve()),
  restartWorkbenchSession: vi.fn(),
  previewWorkbenchFile: vi.fn(),
  addRecentFolder: vi.fn(() => Promise.resolve({ folders: [] })),
  subscribeWorkbench: vi.fn(() => () => {}),
}));

vi.mock("../api/router", async (orig) => ({
  ...(await orig<typeof import("../api/router")>()),
  getClaudeAgent: vi.fn(),
  getAntigravity: vi.fn(),
}));

vi.mock("./workbench-term", () => ({ TermPane: () => <div data-testid="term" /> }));
vi.mock("./workbench-chat", () => ({ ChatPane: () => null }));
vi.mock("./workbench-term-cache", () => ({ prune: () => {} }));
vi.mock("./workbench-sound", () => ({
  chime: () => {},
  setSoundEnabled: () => {},
  soundEnabled: () => false,
  unlockAudio: () => {},
}));
vi.mock("./workbench-core", () => ({
  useWorkbenchRestart: () => ({ outdated: false, open: () => {}, notice: null, dialog: null }),
}));
vi.mock("./workbench-remote", async () => {
  return {
    PaneAccessContext: (await import("react")).createContext({ mode: "control" }),
    usePaneAccess: () => ({ mode: "control" }),
    useRemoteControl: () => ({ canControl: true, refresh: () => {} }),
    RemoteControlBar: () => null,
  };
});
vi.mock("./workbench-git-state", async () => {
  return {
    WbGitContext: (await import("react")).createContext(null),
    useWbGit: () => null,
    useWorkbenchGit: () => ({
      context: null,
      toggleButton: null,
      panel: null,
      open: false,
      maximized: false,
      focusMode: false,
      setFocusMode: () => {},
      toggle: () => {},
      tab: "changes",
      close: () => {},
      changeCount: 0,
      inSpace: [],
      focused: undefined,
      openNewWorktree: () => {},
      openWorktrees: () => {},
      showPreview: () => {},
    }),
  };
});
vi.mock("./workbench-accounts", async (orig) => ({
  ...(await orig<typeof import("./workbench-accounts")>()),
  AccountsPopover: () => <div data-testid="accounts-popover" />,
  AgentHookNotice: () => null,
}));
vi.mock("./workbench-panel", () => ({
  WorkbenchPanel: () => <aside data-testid="panel" />,
  useLiveDialog: () => null,
}));
vi.mock("./workbench-launcher", () => ({
  NewTerminalLauncher: () => null,
}));

import { WorkbenchPage } from "./workbench";

function session(id: string, over: Partial<WorkbenchSession> = {}): WorkbenchSession {
  return {
    id,
    title: "",
    command: ["zsh"],
    dir: "/Users/me",
    pid: 100,
    created: "2026-12-10T00:00:00Z",
    cols: 80,
    rows: 24,
    program: "zsh",
    state: "idle",
    exit_code: 0,
    needs_you: false,
    last_output: "",
    attached: 1,
    ...over,
  };
}

function tabOf(id: string, sessionId: string) {
  return { id, root: { type: "pane", session: sessionId }, focus: sessionId };
}

function space(id: string, dir: string, tabs: unknown[], activeTab?: string) {
  return { id, name: dir.split("/").pop() || "~", color: "#3E9C8F", dir, tabs, activeTab };
}

function setup(sessions: WorkbenchSession[], spaces: unknown[], activeSpace?: string) {
  vi.mocked(api.listWorkbenchSessions).mockResolvedValue({ sessions });
  vi.mocked(api.getWorkbenchLayout).mockResolvedValue({ version: 1, spaces, activeSpace } as never);
}

async function flush() {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

beforeEach(() => {
  window.history.replaceState(null, "", "/");
  vi.mocked(router.getClaudeAgent).mockResolvedValue({ accounts: [] } as never);
  vi.mocked(router.getAntigravity).mockResolvedValue({ accounts: [], binary: "" } as never);
  window.sessionStorage.clear();
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
  vi.clearAllMocks();
});

describe("Workbench deep link", () => {
  it("selects the existing space for the folder and clears the query", async () => {
    const other = session("s1", { cwd: "/Users/me/other", dir: "/Users/me/other" });
    const wanted = session("s2", { cwd: "/Users/me/proj", dir: "/Users/me/proj" });
    setup(
      [other, wanted],
      [
        space("sp1", "/Users/me/other", [tabOf("t1", "s1")], "t1"),
        space("sp2", "/Users/me/proj", [tabOf("t2", "s2")], "t2"),
      ],
      "sp1"
    );
    window.location.hash = "#/workbench?dir=" + encodeURIComponent("/Users/me/proj");

    render(<WorkbenchPage dir="/Users/me/proj" />);
    await flush();

    expect(await screen.findByText("zsh · proj")).toBeTruthy();
    expect(screen.queryByText("zsh · other")).toBeNull();
    await waitFor(() => expect(window.location.hash).toBe("#/workbench"));
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();

    await waitFor(() => expect(api.putWorkbenchLayout).toHaveBeenCalled(), { timeout: 2000 });
    const saved = vi.mocked(api.putWorkbenchLayout).mock.calls.at(-1)?.[0] as {
      activeSpace?: string;
    };
    expect(saved?.activeSpace).toBe("sp2");
  });

  it("creates a space with a shell tab when no space has the folder", async () => {
    setup([], [space("sp1", "", [], undefined)], "sp1");
    vi.mocked(api.createWorkbenchSession).mockResolvedValue(
      session("s9", {
        dir: "/Users/me/proj",
        cwd: "/Users/me/proj",
        program: "zsh",
        command: ["zsh"],
        pid: 222,
      })
    );
    window.location.hash = "#/workbench?dir=" + encodeURIComponent("/Users/me/proj");

    render(<WorkbenchPage />);
    await flush();

    await waitFor(() =>
      expect(api.createWorkbenchSession).toHaveBeenCalledWith(
        expect.objectContaining({ dir: "/Users/me/proj" }), undefined
      )
    );
    expect(await screen.findByText("zsh · proj")).toBeTruthy();
    await waitFor(() => expect(window.location.hash).toBe("#/workbench"));

    await waitFor(() => expect(api.putWorkbenchLayout).toHaveBeenCalled(), { timeout: 2000 });
    const saved = vi.mocked(api.putWorkbenchLayout).mock.calls.at(-1)?.[0] as {
      activeSpace?: string;
      spaces?: { id: string; dir: string }[];
    };
    expect(saved?.spaces?.some((sp) => sp.dir === "/Users/me/proj")).toBe(true);
    const created = saved?.spaces?.find((sp) => sp.dir === "/Users/me/proj");
    expect(saved?.activeSpace).toBe(created?.id);
  });
});
