import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as api from "../api/workbench";
import * as router from "../api/router";

/* Workbench UX r2: the page wiring around the new panel and launcher. The
   terminals, the git panel, the panel and the launcher are stubbed; the page's
   own tab strip, pane header, shortcuts and CLI adoption are real. */

let emit: (event: unknown) => void = () => {};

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
  subscribeWorkbench: vi.fn((onEvent: (event: unknown) => void) => {
    emit = onEvent;
    return () => {};
  }),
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
  const React = await import("react");
  return {
    PaneAccessContext: React.createContext({ mode: "control" }),
    usePaneAccess: () => ({ mode: "control" }),
    useRemoteControl: () => ({ canControl: true, refresh: () => {} }),
    RemoteControlBar: () => null,
  };
});
vi.mock("./workbench-git-hooks", async (orig) => ({
  ...(await orig<typeof import("./workbench-git-hooks")>()),
  parentDir: (dir: string) => (dir.startsWith("/Users/me/code/lana-worktree/") ? "/Users/me/code/lana" : dir),
}));
vi.mock("./workbench-git-state", async () => {
  const React = await import("react");
  const { WbTasksTabContext } = await import("./workbench-tasks");
  /* The side panel on its Tasks tab, without git. */
  function Tasks({ onOpen, onClose }: { onOpen?: () => void; onClose?: () => void }) {
    const tasks = React.useContext(WbTasksTabContext);
    if (onOpen) return <button type="button" aria-label={"Tasks, " + tasks?.running + " working"} onClick={onOpen} />;
    return (
      <aside aria-label="Session panel">
        {tasks?.content}
        <button type="button" onClick={onClose}>
          Close panel
        </button>
      </aside>
    );
  }
  const WbPanelButtonsContext = React.createContext<import("react").ReactNode>(null);
  return {
    WbGitContext: React.createContext(null),
    WbPanelButtonsContext,
    PanelButtons: () => React.useContext(WbPanelButtonsContext),
    useWbGit: () => null,
    useWorkbenchGit: () => {
      const [open, setOpen] = React.useState(false);
      return {
        context: null,
        toggleButton: <Tasks onOpen={() => setOpen(true)} />,
        panel: open ? <Tasks onClose={() => setOpen(false)} /> : null,
        open,
        maximized: false,
        focusMode: false,
        setFocusMode: () => {},
        toggle: () => {},
        show: () => setOpen(true),
        tab: "tasks",
        close: () => setOpen(false),
        changeCount: 0,
        inSpace: [],
        focused: undefined,
        openNewWorktree: () => {},
        openWorktrees: () => {},
        showPreview: () => {},
      };
    },
  };
});
vi.mock("./workbench-accounts", async (orig) => ({
  ...(await orig<typeof import("./workbench-accounts")>()),
  AccountsPopover: () => <div data-testid="accounts-popover" />,
  AgentHookNotice: () => null,
}));
vi.mock("./workbench-panel", () => ({ WorkbenchPanel: () => <aside data-testid="panel" />, useLiveDialog: () => null }));
vi.mock("./workbench-launcher", () => ({
  NewTerminalLauncher: (props: {
    open: boolean;
    mode?: string;
    defaultDir: string;
    onLaunch: (req: { program: "shell" | "claude"; dir: string; shellBeside?: boolean }) => void;
  }) =>
    props.open ? (
      <div role="dialog" aria-label="New terminal launcher" data-mode={props.mode} data-dir={props.defaultDir}>
        <button type="button" onClick={() => props.onLaunch({ program: "shell", dir: "/tmp/launched" })}>
          launch shell
        </button>
        <button type="button" onClick={() => props.onLaunch({ program: "claude", dir: "/Users/me/code/lana", shellBeside: true })}>
          launch claude space
        </button>
      </div>
    ) : null,
}));

vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTasks: vi.fn(),
  listTaskEvents: vi.fn(),
}));
vi.mock("./agent-label", async (orig) => ({
  ...(await orig<typeof import("./agent-label")>()),
  useAgentLabel: () => (name: string) => name,
}));

import { listTaskEvents, listTasks, normalizeTask } from "../api/orchestration";
import { WorkbenchPage } from "./workbench";
import { sessionTitle } from "./workbench-model";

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

function setup(sessions: WorkbenchSession[], spaces: unknown[], activeSpace?: string) {
  vi.mocked(api.listWorkbenchSessions).mockResolvedValue({ sessions });
  vi.mocked(api.getWorkbenchLayout).mockResolvedValue({ version: 1, spaces, activeSpace } as never);
}

async function flush() {
  for (let i = 0; i < 5; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

function tabs(): HTMLElement[] {
  return screen.queryAllByRole("tab");
}

function tabLabelOf(el: HTMLElement): string {
  return el.querySelector(".wb-tab-label")?.textContent || "";
}

beforeEach(() => {
  vi.mocked(router.getClaudeAgent).mockResolvedValue({ accounts: [] } as never);
  vi.mocked(router.getAntigravity).mockResolvedValue({ accounts: [], binary: "" } as never);
  vi.mocked(listTasks).mockResolvedValue({ tasks: [], cursor: 0 });
  vi.mocked(listTaskEvents).mockResolvedValue({ events: [], cursor: 0 });
  window.sessionStorage.clear();
});

afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});

describe("Workbench tab strip", () => {
  it("labels an agent tab with its task title, the program · folder and path in the tooltip", async () => {
    setup(
      [session("s1", { agent: "claude", program: "claude", cwd: "/Users/me/code/usage-proxy", title: "✳ Fix the proxy" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabLabelOf(tabs()[0]!)).toBe("Fix the proxy");
    const btn = within(tabs()[0]!).getAllByRole("button")[0]!;
    expect((btn.getAttribute("title") || "").split("\n")).toEqual(["claude · usage-proxy", "~/code/usage-proxy"]);
  });

  it("names two Claude tabs by their task titles, matching the list rows", async () => {
    const first = session("s1", { agent: "claude", program: "claude", cwd: "/Users/me/code/sxored-smbc", title: "Redis package signing key rotation" });
    const second = session("s2", { agent: "claude", program: "claude", cwd: "/Users/me/code/sxored-smbc", title: "Data counterparty MCP sxored-hub" });
    setup(
      [first, second],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1"), tabOf("t2", "s2")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    const [t1, t2] = tabs();
    expect(tabLabelOf(t1!)).toBe("Redis package signing key rotation");
    expect(tabLabelOf(t2!)).toBe("Data counterparty MCP sxored-hub");
    expect(tabLabelOf(t1!)).toBe(sessionTitle(first));
    expect(tabLabelOf(t2!)).toBe(sessionTitle(second));
    const btn = within(t1!).getAllByRole("button")[0]!;
    expect((btn.getAttribute("title") || "").split("\n")[0]).toBe("claude · sxored-smbc");
  });

  it("keeps program · folder for a shell tab", async () => {
    setup(
      [session("s1", { program: "zsh", cwd: "/Users/me/code/api" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabLabelOf(tabs()[0]!)).toBe("zsh · api");
  });

  it("keeps program · folder for an agent whose title is only its program", async () => {
    setup(
      [session("s1", { agent: "claude", program: "claude", cwd: "/Users/me/code/usage-proxy", title: "Claude Code" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabLabelOf(tabs()[0]!)).toBe("claude · usage-proxy");
  });

  it("keeps a tab's custom title", async () => {
    setup(
      [session("s1", { agent: "claude", program: "claude", cwd: "/Users/me/code/usage-proxy", title: "✳ Fix the proxy" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [{ ...tabOf("t1", "s1"), title: "Scratch" }], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabLabelOf(tabs()[0]!)).toBe("Scratch");
    const btn = within(tabs()[0]!).getAllByRole("button")[0]!;
    expect((btn.getAttribute("title") || "").split("\n")[0]).toBe("Scratch · Fix the proxy");
  });

  it("labels a Codex tab with its conversation title when the terminal has none", async () => {
    setup(
      [session("s1", { agent: "codex", program: "codex", cwd: "/Users/me/code/sxored-hub", title: "", agent_title: "Data counterparty MCP sxored-hub" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabLabelOf(tabs()[0]!)).toBe("Data counterparty MCP sxored-hub");
    const btn = within(tabs()[0]!).getAllByRole("button")[0]!;
    expect((btn.getAttribute("title") || "").split("\n")[0]).toBe("codex · sxored-hub");
  });

  it("drops the Accounts button and the Attached pill", async () => {
    setup([session("s1")], [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }], "sp1");
    const { container } = render(<WorkbenchPage />);
    await flush();
    expect(container.querySelector(".wb-acc-btn")).toBeNull();
    expect(screen.queryByText(/Attached here/)).toBeNull();
  });

  it("shows N needs you across spaces and opens the first one", async () => {
    window.localStorage.setItem("lana.workbench.panel", "closed");
    setup(
      [session("s1"), session("s2", { needs_you: true, cwd: "/Users/me/api" }), session("s3", { needs_you: true })],
      [
        { id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" },
        { id: "sp2", name: "api", color: "#5B7BE0", dir: "", tabs: [tabOf("t2", "s2"), tabOf("t3", "s3")], activeTab: "t3" },
      ],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    const chip = screen.getByRole("button", { name: /2 needs you/ });
    fireEvent.click(chip);
    await flush();
    const on = tabs().find((t) => t.getAttribute("aria-selected") === "true");
    expect(on?.textContent).toContain("zsh · api");
  });

  it("hides the needs-you chip when nothing is blocked", async () => {
    window.localStorage.setItem("lana.workbench.panel", "closed");
    setup([session("s1")], [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }], "sp1");
    render(<WorkbenchPage />);
    await flush();
    expect(screen.queryByRole("button", { name: /needs you/ })).toBeNull();
  });
});

describe("Workbench tasks (spec 99)", () => {
  it("opens the tasks of the space beside the terminal and adds no session tab", async () => {
    vi.mocked(listTasks).mockResolvedValue({
      tasks: [
        normalizeTask({
          id: "t1",
          title: "Export CSV",
          state: "running",
          revision: 1,
          source_session_id: "s1",
          coordinator: "claude-code",
          plan: { nodes: [{ id: "q", title: "Filtered query", state: "running", assignee: "claude-code", depends_on: [] }], edges: [] },
        }),
      ],
      cursor: 0,
    });
    setup(
      [session("s1", { agent: "claude", program: "claude", title: "Add an export" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(vi.mocked(listTasks).mock.calls[0]?.[0]).toMatchObject({ kind: "workbench", spaceId: "sp1" });
    expect(tabs()).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Tasks, 1 working" }));
    const panel = screen.getByRole("complementary", { name: "Session panel" });
    fireEvent.click(within(panel).getByRole("button", { name: /Export CSV/ }));
    expect(within(panel).getByRole("group", { name: "Graph of Export CSV" })).toBeTruthy();
    expect(tabs().filter((t) => !panel.contains(t))).toHaveLength(1);
    expect(screen.getByTestId("term")).toBeTruthy();

    fireEvent.click(within(panel).getByRole("button", { name: "Close panel" }));
    expect(screen.queryByRole("complementary", { name: "Session panel" })).toBeNull();
  });
});

describe("Workbench pane header", () => {
  it("shows the folder, the panel buttons and the account chip that opens Accounts", async () => {
    const dir = "/Users/me/.lana/claude/claude-3";
    vi.mocked(router.getClaudeAgent).mockResolvedValue({
      accounts: [
        { name: "claude-code", builtin: true, config_dir: "", display_name: "me@home.dev", label: "" },
        { name: "claude-3", builtin: false, config_dir: dir, display_name: "work", label: "work" },
      ],
    } as never);
    setup(
      [
        session("s1", {
          agent: "claude",
          program: "claude",
          state: "working",
          restored: "2026-12-30T08:00:00Z",
          cwd: "/Users/me/code/usage-proxy",
          account_switch: "ready",
          conversation_agent: "claude",
          agent_config_dir: dir,
        }),
      ],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    const { container } = render(<WorkbenchPage />);
    await flush();
    const head = container.querySelector(".wb-pane-head") as HTMLElement;
    expect(within(head).getByText("usage-proxy").getAttribute("title")).toContain("/Users/me/code/usage-proxy");
    /* Working and Restored are not said here (owner, 2026-12-30); the
       buttons of the session panel are. */
    expect(container.querySelector(".wb-pane-state")).toBeNull();
    expect(within(head).queryByText("Restored")).toBeNull();
    expect(within(head).getByRole("button", { name: /^Tasks/ })).toBeTruthy();
    const chip = within(head).getByRole("button", { name: "Account: work" });
    expect(screen.queryByTestId("accounts-popover")).toBeNull();
    fireEvent.click(chip);
    expect(screen.getByTestId("accounts-popover")).toBeTruthy();
  });

  it("says Account when the pane's account is unknown, and offers Run agent for a shell", async () => {
    setup(
      [session("s1", { agent: "claude", program: "claude" }), session("s2")],
      [
        {
          id: "sp1",
          name: "~",
          color: "#3E9C8F",
          dir: "",
          tabs: [{ id: "t1", root: { type: "split", dir: "row", children: [{ type: "pane", session: "s1" }, { type: "pane", session: "s2" }] }, focus: "s1" }],
          activeTab: "t1",
        },
      ],
      "sp1"
    );
    const { container } = render(<WorkbenchPage />);
    await flush();
    expect(screen.getByRole("button", { name: "Account: Account" })).toBeTruthy();
    /* Only the focused pane has the buttons: the panel follows it. */
    expect(screen.getAllByRole("button", { name: /^Tasks/ })).toHaveLength(1);
    /* The shell at its prompt gets Run agent instead of an account chip. */
    expect(screen.getByRole("button", { name: "Run an agent here" })).toBeTruthy();
    expect(container.querySelectorAll(".wb-pane-account")).toHaveLength(2);
  });
});

describe("Workbench new terminal", () => {
  it("⌘T and + open the launcher; ⇧-click on + opens a shell at once", async () => {
    setup([session("s1")], [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }], "sp1");
    vi.mocked(api.createWorkbenchSession).mockResolvedValue(session("s9", { cwd: "/tmp/launched" }));
    render(<WorkbenchPage />);
    await flush();
    expect(screen.queryByRole("dialog", { name: "New terminal launcher" })).toBeNull();
    fireEvent.keyDown(window, { key: "t", code: "KeyT", metaKey: true });
    expect(screen.getByRole("dialog", { name: "New terminal launcher" })).toBeTruthy();
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "launch shell" }));
    await flush();
    expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/tmp/launched" }), undefined);
    expect(screen.queryByRole("dialog", { name: "New terminal launcher" })).toBeNull();
    expect(tabs()).toHaveLength(2);

    fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
    expect(screen.getByRole("dialog", { name: "New terminal launcher" })).toBeTruthy();
  });

  it("⇧⌘T opens the launcher in New space mode; a launch makes a space named after the folder, the agent beside a shell", async () => {
    setup([session("s1")], [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }], "sp1");
    vi.mocked(api.createWorkbenchSession)
      .mockResolvedValueOnce(session("s8", { program: "claude", agent: "claude", dir: "/Users/me/code/lana" }))
      .mockResolvedValueOnce(session("s9", { dir: "/Users/me/code/lana" }));
    render(<WorkbenchPage />);
    await flush();
    fireEvent.keyDown(window, { key: "T", code: "KeyT", metaKey: true, shiftKey: true });
    expect(screen.getByRole("dialog", { name: "New terminal launcher" }).getAttribute("data-mode")).toBe("space");
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "launch claude space" }));
    await flush();
    expect(api.createWorkbenchSession).toHaveBeenNthCalledWith(1, expect.objectContaining({ dir: "/Users/me/code/lana", command: ["claude"] }), undefined);
    expect(api.createWorkbenchSession).toHaveBeenNthCalledWith(2, expect.objectContaining({ dir: "/Users/me/code/lana" }), undefined);
    expect(api.addRecentFolder).toHaveBeenCalledWith("/Users/me/code/lana", undefined);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 700));
    });
    const saved = vi.mocked(api.putWorkbenchLayout).mock.calls.at(-1)?.[0] as {
      activeSpace: string;
      spaces: { id: string; name: string; dir: string; tabs: { root: { type: string; children?: { session: string }[] }; focus: string }[] }[];
    };
    const made = saved.spaces.find((x) => x.id === saved.activeSpace);
    expect(made?.name).toBe("lana");
    expect(made?.dir).toBe("/Users/me/code/lana");
    expect(made?.tabs).toHaveLength(1);
    expect(made?.tabs[0]?.root.type).toBe("split");
    expect(made?.tabs[0]?.root.children?.map((c) => c.session)).toEqual(["s8", "s9"]);
    expect(made?.tabs[0]?.focus).toBe("s8");
  });

  it("a new tab starts in the main checkout, not in the worktree of the active terminal or the one its agent reported", async () => {
    const wt = "/Users/me/code/lana-worktree/";
    setup(
      [session("s1", { program: "claude", agent: "claude", cwd: wt + "login", work_dir: wt + "other" })],
      [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }],
      "sp1"
    );
    vi.mocked(api.createWorkbenchSession).mockResolvedValue(session("s9"));
    render(<WorkbenchPage />);
    await flush();
    fireEvent.keyDown(window, { key: "t", code: "KeyT", metaKey: true });
    expect(screen.getByRole("dialog", { name: "New terminal launcher" }).getAttribute("data-dir")).toBe("/Users/me/code/lana");
    fireEvent.click(screen.getByRole("button", { name: "New terminal" }), { shiftKey: true });
    await flush();
    expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/Users/me/code/lana" }), undefined);
  });

  it("⇧-click on + skips the launcher", async () => {
    setup([session("s1")], [{ id: "sp1", name: "~", color: "#3E9C8F", dir: "", tabs: [tabOf("t1", "s1")], activeTab: "t1" }], "sp1");
    vi.mocked(api.createWorkbenchSession).mockResolvedValue(session("s9"));
    render(<WorkbenchPage />);
    await flush();
    fireEvent.click(screen.getByRole("button", { name: "New terminal" }), { shiftKey: true });
    await flush();
    expect(screen.queryByRole("dialog", { name: "New terminal launcher" })).toBeNull();
    expect(api.createWorkbenchSession).toHaveBeenCalledTimes(1);
    expect(tabs()).toHaveLength(2);
  });
});

describe("Workbench CLI terminals", () => {
  const spaces = [{ id: "sp1", name: "work", color: "#3E9C8F", dir: "", auto: false, tabs: [tabOf("t1", "s1")], activeTab: "t1" }];

  it("adopts an unplaced terminal into the active space, keeps the tab in view, and Undo removes it", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    setup([session("s1"), session("cli", { cwd: "/tmp/cli" })], spaces, "sp1");
    render(<WorkbenchPage />);
    await flush();
    expect(tabs()).toHaveLength(1);
    await act(async () => {
      vi.advanceTimersByTime(3000);
    });
    expect(screen.getByRole("status").textContent).toContain("1 terminal from the CLI was added to work");
    expect(tabs()).toHaveLength(2);
    expect(tabs()[0]!.getAttribute("aria-selected")).toBe("true");
    expect(tabs()[1]!.textContent).toContain("zsh · cli");

    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(tabs()).toHaveLength(1);
    expect(screen.queryByRole("status")).toBeNull();
    expect(JSON.parse(window.sessionStorage.getItem("lana.workbench.adoptUndone") || "[]")).toEqual(["cli"]);
    await act(async () => {
      vi.advanceTimersByTime(5000);
    });
    expect(tabs()).toHaveLength(1);
  });

  it("does not adopt a terminal undone earlier in this browser session", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    window.sessionStorage.setItem("lana.workbench.adoptUndone", JSON.stringify(["cli"]));
    setup([session("s1"), session("cli")], spaces, "sp1");
    render(<WorkbenchPage />);
    await flush();
    await act(async () => {
      vi.advanceTimersByTime(5000);
    });
    expect(tabs()).toHaveLength(1);
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("never brings back a terminal that left the layout (closed on another client)", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    setup(
      [session("s1"), session("s2")],
      [{ id: "sp1", name: "work", color: "#3E9C8F", dir: "", auto: false, tabs: [tabOf("t1", "s1"), tabOf("t2", "s2")], activeTab: "t1" }],
      "sp1"
    );
    render(<WorkbenchPage />);
    await flush();
    expect(tabs()).toHaveLength(2);
    /* Another client closed s2's tab; its kill has not landed yet. */
    await act(async () => {
      emit({ type: "layout.changed", layout: { version: 1, activeSpace: "sp1", spaces: [{ ...spaces[0], tabs: [tabOf("t1", "s1")] }] } });
    });
    expect(tabs()).toHaveLength(1);
    await act(async () => {
      vi.advanceTimersByTime(5000);
    });
    expect(tabs()).toHaveLength(1);
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("leaves exited terminals alone", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    setup([session("s1"), session("old", { state: "exited" })], spaces, "sp1");
    render(<WorkbenchPage />);
    await flush();
    await act(async () => {
      vi.advanceTimersByTime(5000);
    });
    expect(tabs()).toHaveLength(1);
  });
});
