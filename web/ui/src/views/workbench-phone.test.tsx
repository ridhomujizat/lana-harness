import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { __setDevicesForTest, resetDevicesStore, type Device } from "../api/devices";
import type { WorkbenchSession } from "../api/workbench";
import * as api from "../api/workbench";
import * as chatApi from "../api/workbench-chat";
import * as router from "../api/router";

/* Workbench UX r2 on a phone: the bottom tab bar, "+" opening the launcher,
   the pane header and the answer card of a blocked agent. The terminals, the
   git panel, the panel and the launcher are stubbed; the phone page is real. */

const state = vi.hoisted(() => ({
  mode: "control" as "control" | "view",
  gitOpen: false,
  gitTab: "changes" as "files" | "changes" | "worktrees",
  toggle: vi.fn(),
  close: vi.fn(),
}));

vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  listWorkbenchSessions: vi.fn(),
  getWorkbenchLayout: vi.fn(),
  putWorkbenchLayout: vi.fn(() => Promise.resolve()),
  createWorkbenchSession: vi.fn(),
  killWorkbenchSession: vi.fn(() => Promise.resolve()),
  restartWorkbenchSession: vi.fn(),
  previewWorkbenchFile: vi.fn(),
  subscribeWorkbench: vi.fn(() => () => {}),
}));

vi.mock("../api/workbench-chat", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-chat")>()),
  getChat: vi.fn(),
  chatKeys: vi.fn(() => Promise.resolve()),
  chatOption: vi.fn(() => Promise.resolve()),
}));

vi.mock("../api/router", async (orig) => ({
  ...(await orig<typeof import("../api/router")>()),
  getClaudeAgent: vi.fn(),
  getAntigravity: vi.fn(),
}));

vi.mock("./workbench-usage", () => ({
  WorkbenchUsageButton: () => null,
  WorkbenchUsagePanel: () => <div data-testid="usage-panel" />,
}));
vi.mock("./workbench-term", () => ({
  TermPane: (p: { device?: string }) => <div data-testid="term" data-device={p.device ?? ""} />,
}));
vi.mock("./workbench-chat", () => ({ ChatPane: () => <div data-testid="chat" /> }));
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
  const React = await import("react");
  return {
    PaneAccessContext: React.createContext({ mode: "control" }),
    usePaneAccess: () => ({ mode: state.mode }),
    useRemoteControl: () => ({ canControl: true, refresh: () => {} }),
    RemoteControlBar: () => null,
  };
});
vi.mock("./workbench-git-state", async () => {
  const React = await import("react");
  return {
    WbGitContext: React.createContext(null),
    WbPanelButtonsContext: React.createContext(null),
    PanelButtons: () => null,
    useWbGit: () => null,
    useWorkbenchGit: () => ({
      context: null,
      toggleButton: null,
      panel: null,
      open: state.gitOpen,
      tab: state.gitTab,
      maximized: false,
      focusMode: false,
      setFocusMode: () => {},
      toggle: state.toggle,
      close: state.close,
      changeCount: 3,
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
  AccountsPopover: () => null,
  AgentHookNotice: () => null,
}));
vi.mock("./workbench-panel", async (orig) => ({
  ...(await orig<typeof import("./workbench-panel")>()),
  WorkbenchPanel: (props: {
    layout: { spaces: { id: string }[] };
    onSelectSpace: (id: string) => void;
    remoteDevices?: { deviceId: string; layout: { spaces: { id: string }[] } }[];
    onSelectRemoteSpace?: (deviceId: string, id: string) => void;
  }) => (
    <aside data-testid="panel">
      <button type="button" onClick={() => props.onSelectSpace(props.layout.spaces[0]!.id)}>
        open space
      </button>
      {(props.remoteDevices ?? []).map((dev) => (
        <button
          key={dev.deviceId}
          type="button"
          onClick={() => props.onSelectRemoteSpace?.(dev.deviceId, dev.layout.spaces[0]!.id)}
        >
          open remote space {dev.deviceId}
        </button>
      ))}
    </aside>
  ),
}));
vi.mock("./workbench-launcher", () => ({
  NewTerminalLauncher: (props: { open: boolean; phone?: boolean }) =>
    props.open ? <div role="dialog" aria-label="New terminal launcher" data-phone={String(props.phone)} /> : null,
}));

import { WorkbenchPage } from "./workbench";
import { setPaneView } from "./workbench-chat-view";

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

function setup(sessions: WorkbenchSession[]) {
  vi.mocked(api.listWorkbenchSessions).mockResolvedValue({ sessions });
  vi.mocked(api.getWorkbenchLayout).mockResolvedValue({
    version: 1,
    activeSpace: "sp1",
    spaces: [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [{ id: "t1", root: { type: "pane", session: sessions[0]!.id }, focus: sessions[0]!.id }], activeTab: "t1" }],
  } as never);
}

async function flush() {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

/* Opens the space view from the home list. */
async function openSpace() {
  fireEvent.click(screen.getByRole("button", { name: "open space" }));
  await flush();
}

const blockedClaude = () =>
  session("s1", { agent: "claude", program: "claude", needs_you: true, cwd: "/Users/me/code/usage-proxy", last_output: "2026-12-10T00:01:00Z" });

const permission = {
  kind: "permission" as const,
  title: "Allow Bash: rm -rf build?",
  lines: [],
  options: [
    { key: "1", label: "Yes", selected: true },
    { key: "2", label: "Yes, and don't ask again", selected: false },
    { key: "3", label: "No", selected: false },
  ],
};

let realMatchMedia: typeof window.matchMedia;

beforeEach(() => {
  realMatchMedia = window.matchMedia;
  window.matchMedia = ((query: string) => ({
    matches: query === "(max-width: 640px)",
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia;
  state.mode = "control";
  state.gitOpen = false;
  state.gitTab = "changes";
  vi.mocked(router.getClaudeAgent).mockResolvedValue({ accounts: [] } as never);
  vi.mocked(router.getAntigravity).mockResolvedValue({ accounts: [], binary: "" } as never);
  vi.mocked(chatApi.getChat).mockResolvedValue({ live: { dialog: permission } } as never);
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  window.matchMedia = realMatchMedia;
  vi.clearAllMocks();
});

describe("Workbench phone tab bar", () => {
  it("opens the git sheet on the tapped tab, with the Changes count", async () => {
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    const bar = screen.getByRole("navigation", { name: "Workbench sections" });
    expect(within(bar).getByRole("button", { name: "Terminals" }).getAttribute("aria-current")).toBe("page");
    expect(within(bar).getByText("3")).toBeTruthy();

    fireEvent.click(within(bar).getByRole("button", { name: "Changes, 3 changed" }));
    expect(state.toggle).toHaveBeenLastCalledWith("changes");
    fireEvent.click(within(bar).getByRole("button", { name: "Files" }));
    expect(state.toggle).toHaveBeenLastCalledWith("files");
    fireEvent.click(within(bar).getByRole("button", { name: "Worktrees" }));
    expect(state.toggle).toHaveBeenLastCalledWith("worktrees");
  });

  it("shows the open sheet's tab as selected, and Terminals closes the sheet", async () => {
    state.gitOpen = true;
    state.gitTab = "worktrees";
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const bar = screen.getByRole("navigation", { name: "Workbench sections" });
    expect(within(bar).getByRole("button", { name: "Worktrees" }).getAttribute("aria-current")).toBe("page");
    expect(within(bar).getByRole("button", { name: "Terminals" }).getAttribute("aria-current")).toBeNull();
    fireEvent.click(within(bar).getByRole("button", { name: "Terminals" }));
    expect(state.close).toHaveBeenCalledTimes(1);
  });

  it("Usage in the space menu opens the usage sheet", async () => {
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const bar = screen.getByRole("navigation", { name: "Workbench sections" });
    expect(within(bar).queryByRole("button", { name: "Usage" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Space actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Usage" }));
    expect(screen.getByRole("dialog", { name: "Usage" })).toBeTruthy();
    expect(screen.getByTestId("usage-panel")).toBeTruthy();
  });

  it("drops Files and Changes from the space menu", async () => {
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    fireEvent.click(screen.getByRole("button", { name: "Space actions" }));
    expect(screen.getByRole("menuitem", { name: "New terminal" })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Files" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: /^Changes/ })).toBeNull();
  });
});

describe("Workbench phone new terminal", () => {
  it("+ opens the launcher as a phone sheet, from the home list and from a pane", async () => {
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    expect(screen.queryByRole("dialog", { name: "New terminal launcher" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
    const dialog = screen.getByRole("dialog", { name: "New terminal launcher" });
    expect(dialog.getAttribute("data-phone")).toBe("true");
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();
  });

  it("+ in the space view opens the launcher too", async () => {
    setup([session("s1")]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
    expect(screen.getByRole("dialog", { name: "New terminal launcher" })).toBeTruthy();
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();
  });
});

describe("Workbench phone pane", () => {
  it("names the pane program · folder with a Needs you pill", async () => {
    setPaneView("s1", "terminal");
    setup([blockedClaude()]);
    const { container } = render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const head = container.querySelector(".wb-phone-top") as HTMLElement;
    expect(head.querySelector("b")?.textContent).toBe("claude · usage-proxy");
    expect(head.querySelector(".wb-phone-state")?.textContent).toContain("Needs you");
  });

  it("names the pane header and tab chip with an agent tab's task title", async () => {
    setPaneView("s1", "terminal");
    setup([
      session("s1", {
        agent: "claude",
        program: "claude",
        cwd: "/Users/me/code/usage-proxy",
        title: "✳ Redis package signing key rotation",
        needs_you: true,
      }),
    ]);
    const { container } = render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const head = container.querySelector(".wb-phone-top") as HTMLElement;
    expect(head.querySelector("b")?.textContent).toBe("Redis package signing key rotation");
    expect(container.querySelector(".wb-chip .wb-tab-label")?.textContent).toBe("Redis package signing key rotation");
  });

  it("answers a blocked claude pane from the card: every option, numbered", async () => {
    setPaneView("s1", "terminal");
    setup([blockedClaude()]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const card = screen.getByRole("group", { name: "Answer: Allow Bash: rm -rf build?" });
    const buttons = within(card).getAllByRole("button");
    expect(buttons.map((b) => b.textContent)).toEqual(["1Yes", "2Yes, and don't ask again", "3No"]);
    expect(buttons[0]!.className).toContain("is-primary");
    fireEvent.click(within(card).getByRole("button", { name: "No" }));
    expect(chatApi.chatKeys).toHaveBeenCalledWith("s1", ["down", "down", "enter"], undefined);
    expect(within(card).queryByText("Take over to answer")).toBeNull();
  });

  it("answers a blocked codex pane via chatOption so the daemon sends its shortcut key", async () => {
    setPaneView("s1", "terminal");
    vi.mocked(chatApi.getChat).mockResolvedValue({
      live: {
        dialog: {
          kind: "permission",
          title: "Would you like to run the following command?",
          lines: ["$ npm install -g command-code@latest"],
          options: [
            { key: "1", label: "Yes, proceed (y)", selected: true },
            { key: "2", label: "Yes, and don't ask again (p)", selected: false },
            { key: "3", label: "No, and tell Codex what to do differently (esc)", selected: false },
          ],
        },
      },
    } as never);
    setup([session("s1", { agent: "codex", program: "codex", agent_state: "blocked", needs_you: true })]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const card = screen.getByRole("group", { name: "Answer: Would you like to run the following command?" });
    fireEvent.click(within(card).getByRole("button", { name: /Yes, and don't ask again/ }));
    expect(chatApi.chatOption).toHaveBeenCalledWith("s1", 1, undefined);
    expect(chatApi.chatKeys).not.toHaveBeenCalled();
  });

  it("disables the answers while the phone is read-only", async () => {
    state.mode = "view";
    setPaneView("s1", "terminal");
    setup([blockedClaude()]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const card = screen.getByRole("group", { name: /^Answer:/ });
    for (const b of within(card).getAllByRole("button")) expect((b as HTMLButtonElement).disabled).toBe(true);
    expect(within(card).getByText("Take over to answer")).toBeTruthy();
    fireEvent.click(within(card).getByRole("button", { name: "Yes" }));
    expect(chatApi.chatKeys).not.toHaveBeenCalled();
  });

  it("shows no card in the chat view", async () => {
    setPaneView("s1", "chat");
    setup([blockedClaude()]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    expect(screen.getByTestId("chat")).toBeTruthy();
    expect(screen.queryByRole("group", { name: /^Answer:/ })).toBeNull();
  });

  it("sends a multi-select dialog to the terminal or the chat", async () => {
    setPaneView("s1", "terminal");
    vi.mocked(chatApi.getChat).mockResolvedValue({ live: { dialog: { ...permission, kind: "question", multi: true } } } as never);
    setup([blockedClaude()]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    const card = screen.getByRole("group", { name: /^Answer:/ });
    expect(within(card).getByText("Answer in the terminal")).toBeTruthy();
    expect(within(card).queryByRole("button", { name: "Yes" })).toBeNull();
    fireEvent.click(within(card).getByRole("button", { name: "Open chat" }));
    expect(screen.getByTestId("chat")).toBeTruthy();
    expect(screen.queryByRole("group", { name: /^Answer:/ })).toBeNull();
  });

  it("shows no card for a pane that is not blocked", async () => {
    setPaneView("s1", "terminal");
    setup([session("s1", { agent: "claude", program: "claude" })]);
    render(<WorkbenchPage />);
    await flush();
    await openSpace();
    expect(chatApi.getChat).not.toHaveBeenCalled();
    expect(screen.queryByRole("group", { name: /^Answer:/ })).toBeNull();
  });
});

describe("Workbench phone linked laptop", () => {
  const NIX = "d_nix";
  const peer = (): Device => ({
    id: NIX, name: "NixOS", host: "nix", linked_at: "", connected: true, status: "online",
    features: ["workbench"], missing: [], connection: "lan",
  });

  afterEach(() => {
    resetDevicesStore();
    __setDevicesForTest([]);
  });

  it("hands the selected laptop's device id to the terminal, and none for this laptop", async () => {
    setPaneView("s1", "terminal");
    setup([session("s1")]);
    __setDevicesForTest([peer()]);
    render(<WorkbenchPage />);
    await flush();

    fireEvent.click(screen.getByRole("button", { name: "open space" }));
    await flush();
    expect(screen.getByTestId("term").getAttribute("data-device")).toBe("");

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    await flush();
    await waitFor(() => expect(screen.getByRole("button", { name: "open remote space " + NIX })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "open remote space " + NIX }));
    await flush();
    expect(screen.getByTestId("term").getAttribute("data-device")).toBe(NIX);
  });
});
