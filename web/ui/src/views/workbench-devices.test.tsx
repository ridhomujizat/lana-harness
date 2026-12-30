import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { __setDevicesForTest, resetDevicesStore, type Device } from "../api/devices";
import type { WorkbenchSession } from "../api/workbench";
import * as api from "../api/workbench";

/* Spec 95 REQ-MDV-030..033: the page with a linked laptop on screen. The
   panel, the launcher, the tab strip, the panes and the shortcuts are real;
   every request is checked for the laptop it goes to. */

type Emit = (event: unknown) => void;
const emits = new Map<string, Emit>();

vi.mock("../api/workbench", async (orig) => ({
  ...(await orig<typeof import("../api/workbench")>()),
  listWorkbenchSessions: vi.fn(),
  getWorkbenchLayout: vi.fn(),
  putWorkbenchLayout: vi.fn(() => Promise.resolve()),
  createWorkbenchSession: vi.fn(),
  killWorkbenchSession: vi.fn(() => Promise.resolve()),
  addRecentFolder: vi.fn(() => Promise.resolve({ folders: [] })),
  getRecentFolders: vi.fn(() => Promise.resolve({ folders: [] })),
  getNewSpaceSettings: vi.fn(() => Promise.reject(new Error("none"))),
  setNewSpaceSettings: vi.fn(() => Promise.resolve({})),
  getCodex: vi.fn(() => Promise.resolve({ installed: false, accounts: [] })),
  subscribeWorkbench: vi.fn((onEvent: Emit, _open?: () => void, device?: string) => {
    emits.set(device ?? "", onEvent);
    return () => {};
  }),
}));
vi.mock("../api/router", async (orig) => ({
  ...(await orig<typeof import("../api/router")>()),
  getClaudeAgent: vi.fn(() => Promise.resolve({ accounts: [] })),
  getAntigravity: vi.fn(() => Promise.resolve({ installed: false, accounts: [] })),
}));
vi.mock("./workbench-term", () => ({
  TermPane: (p: { sessionId: string; device?: string }) => <div data-testid="term">{(p.device ?? "here") + "/" + p.sessionId}</div>,
}));
vi.mock("./workbench-term-cache", () => ({ prune: () => {} }));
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
vi.mock("./workbench-git-state", async () => {
  const React = await import("react");
  return {
    WbGitContext: React.createContext(null),
    WbPanelButtonsContext: React.createContext(null),
    PanelButtons: () => null,
    useWbGit: () => null,
    useWorkbenchGit: () => ({
      context: null, toggleButton: null, panel: null, open: false, maximized: false, focusMode: false,
      setFocusMode: () => {}, toggle: () => {}, tab: "changes", close: () => {}, changeCount: 0, inSpace: [],
      focused: undefined, openNewWorktree: () => {}, openWorktrees: () => {}, showPreview: () => {},
    }),
  };
});
vi.mock("./workbench-accounts", async (orig) => ({
  ...(await orig<typeof import("./workbench-accounts")>()),
  AgentHookNotice: () => null,
}));

import { WorkbenchPage } from "./workbench";
import { resetLauncherCache } from "./workbench-launcher";
import type { WbLayout } from "./workbench-model";
import { dropDoubles, withUnplaced } from "./workbench-store";

const NIX = "d_nix";

function session(id: string, dir: string): WorkbenchSession {
  return {
    id, title: "", command: ["zsh"], dir, cwd: dir, pid: 100, created: "2026-12-22T00:00:00Z", cols: 80, rows: 24,
    program: "zsh", state: "idle", exit_code: 0, needs_you: false, last_output: "", attached: 1,
  };
}

function space(id: string, dir: string, ...tabs: WbLayout["spaces"][number]["tabs"]) {
  return { id, name: id, auto: false, dir, color: "#3E9C8F", tabs, activeTab: tabs[0]?.id };
}

function pane(sid: string) {
  return { id: "t_" + sid, root: { type: "pane" as const, session: sid }, focus: sid };
}

const localLayout: WbLayout = { version: 1, activeSpace: "Home", spaces: [space("Home", "/local/home", pane("l1"))] };
const remoteLayout: WbLayout = {
  version: 1,
  activeSpace: "Alpha",
  spaces: [
    space("Alpha", "/remote/alpha", {
      id: "t_split",
      root: { type: "split", dir: "row", children: [{ type: "pane", session: "r1" }, { type: "pane", session: "r2" }] },
      focus: "r1",
    }),
    space("Beta", "/remote/beta", pane("r3")),
    space("Empty", "/remote/empty"),
  ],
};
const remoteSessions = [session("r1", "/remote/alpha"), session("r2", "/remote/alpha"), session("r3", "/remote/beta")];

function peer(over: Partial<Device> = {}): Device {
  return {
    id: NIX, name: "NixOS", host: "nix", linked_at: "", connected: true, status: "online",
    features: ["workbench"], missing: [], connection: "lan", ...over,
  };
}

const terms = () => screen.queryAllByTestId("term").map((e) => e.textContent);
const devicesOf = (fn: unknown, at: number) => vi.mocked(fn as (...a: unknown[]) => unknown).mock.calls.map((c) => c[at]);
const remoteList = () => screen.getByRole("region", { name: "NixOS" });

async function openRemote(name: string) {
  const row = await waitFor(() => {
    const found = within(remoteList()).getAllByRole("button").find((b) => b.className === "wbp-space-row" && b.textContent?.includes(name));
    if (!found) throw new Error("no space " + name);
    return found;
  });
  fireEvent.click(row);
}

async function start(name = "Alpha") {
  render(<WorkbenchPage />);
  await waitFor(() => expect(terms()).toEqual(["here/l1"]));
  await openRemote(name);
}

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  window.localStorage.setItem("lana.workbench.view.r1", "terminal");
  resetLauncherCache();
  emits.clear();
  vi.mocked(api.listWorkbenchSessions).mockImplementation((d) =>
    Promise.resolve({ sessions: d ? remoteSessions : [session("l1", "/local/home")] })
  );
  vi.mocked(api.getWorkbenchLayout).mockImplementation((d) => Promise.resolve(structuredClone(d ? remoteLayout : localLayout)));
  vi.mocked(api.createWorkbenchSession).mockImplementation((input) => Promise.resolve(session("new", input.dir || "/")));
  __setDevicesForTest([peer()]);
});

afterEach(() => {
  resetDevicesStore();
  __setDevicesForTest([]);
});

describe("a linked laptop in the Workbench", () => {
  it("shows its split with every pane, like a local tab", async () => {
    await start();
    expect(terms()).toEqual([NIX + "/r1", NIX + "/r2"]);
    expect(screen.getAllByRole("button", { name: "Split right" })).toHaveLength(2);
  });

  it("folds a laptop's spaces to one line and remembers it", async () => {
    const view = render(<WorkbenchPage />);
    const head = () => within(remoteList()).getByRole("button", { name: /^NixOS/ });
    const rows = () => within(remoteList()).queryAllByRole("button").filter((b) => b.className === "wbp-space-row");
    await waitFor(() => expect(rows()).toHaveLength(3));
    fireEvent.click(head());
    expect(rows()).toHaveLength(0);
    expect(within(remoteList()).getByLabelText("3 spaces")).toBeTruthy();
    view.unmount();
    render(<WorkbenchPage />);
    await waitFor(() => expect(head().getAttribute("aria-expanded")).toBe("false"));
  });

  it("starts with several laptops folded", async () => {
    __setDevicesForTest([peer(), peer({ id: "d_air", name: "Air" })]);
    render(<WorkbenchPage />);
    for (const name of ["NixOS", "Air"]) {
      const head = await screen.findByRole("button", { name: new RegExp("^" + name) });
      expect(head.getAttribute("aria-expanded")).toBe("false");
    }
  });

  it("manages the spaces of every laptop from this one", async () => {
    render(<WorkbenchPage />);
    await waitFor(() => expect(within(remoteList()).getAllByRole("button").length).toBeGreaterThan(3));
    fireEvent.click(screen.getByRole("button", { name: "Switch space: Home" }));
    fireEvent.click(await screen.findByText("Manage spaces…"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("2 laptops · 4 spaces · 4 terminals")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Close Beta on NixOS" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Close 1 space" }));
    await waitFor(() => expect(api.killWorkbenchSession).toHaveBeenCalledWith("r3", NIX));
    expect(api.killWorkbenchSession).toHaveBeenCalledTimes(1);
  });

  it("⌘W closes the pane there and leaves this laptop alone", async () => {
    await start();
    fireEvent.keyDown(document.body, { key: "w", code: "KeyW", metaKey: true });
    await waitFor(() => expect(api.killWorkbenchSession).toHaveBeenCalledWith("r1", NIX));
    expect(api.killWorkbenchSession).toHaveBeenCalledTimes(1);
    expect(terms()).toEqual([NIX + "/r2"]);
    await waitFor(() => expect(devicesOf(api.putWorkbenchLayout, 1)).toContain(NIX));
  });

  it("⌘D splits there, in the pane's folder", async () => {
    await start();
    fireEvent.keyDown(document.body, { key: "d", code: "KeyD", metaKey: true });
    await waitFor(() => expect(api.createWorkbenchSession).toHaveBeenCalledTimes(1));
    expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/remote/alpha" }), NIX);
    await waitFor(() => expect(terms()).toEqual([NIX + "/r1", NIX + "/new", NIX + "/r2"]));
  });

  it("gives a new terminal one place, also when its event comes before the answer", async () => {
    await start();
    vi.mocked(api.createWorkbenchSession).mockImplementation(async (input, d) => {
      const made = session("new", input.dir || "/");
      emits.get(d ?? "")?.({ type: "session.created", session: made });
      await new Promise((r) => setTimeout(r, 30));
      return made;
    });
    fireEvent.keyDown(document.body, { key: "d", code: "KeyD", metaKey: true });
    await waitFor(() => expect(terms()).toEqual([NIX + "/r1", NIX + "/new", NIX + "/r2"]));
    expect(screen.getAllByRole("tab")).toHaveLength(1);
    await waitFor(() => {
      const saved = vi.mocked(api.putWorkbenchLayout).mock.calls.filter((c) => c[1] === NIX).at(-1)?.[0] as WbLayout;
      expect(JSON.stringify(saved).split('"session":"new"')).toHaveLength(2);
    });
  });

  it("shows a terminal started there without a place after a moment", async () => {
    await start("Beta");
    act(() => emits.get(NIX)?.({ type: "session.created", session: session("cli", "/remote/beta") }));
    expect(screen.getAllByRole("tab")).toHaveLength(1);
    await waitFor(() => expect(screen.getAllByRole("tab")).toHaveLength(2), { timeout: 3000 });
  });

  it("drops the tab a late terminal was shown in once it gets its place", () => {
    const doc = withUnplaced(remoteLayout, { new: session("new", "/remote/else") }, new Set());
    expect(doc.spaces).toHaveLength(4);
    const beta = doc.spaces[1];
    const placed = { ...doc, spaces: doc.spaces.map((sp) => (sp === beta ? { ...sp, tabs: [...sp.tabs, pane("new")] } : sp)) };
    expect(dropDoubles(placed).spaces.map((sp) => sp.id)).toEqual(["Alpha", "Beta", "Empty"]);
  });

  it("⇧⌘T makes the new space there", async () => {
    await start();
    fireEvent.keyDown(document.body, { key: "t", code: "KeyT", metaKey: true, shiftKey: true });
    expect(await screen.findByRole("button", { name: "Target device: on NixOS" })).toBeTruthy();
  });

  it("starts a terminal in the folder of the space on screen", async () => {
    await start("Beta");
    expect(terms()).toEqual([NIX + "/r3"]);
    fireEvent.keyDown(document.body, { key: "t", code: "KeyT", metaKey: true });
    fireEvent.click(await screen.findByText("Shell in beta"));
    await waitFor(() => expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/remote/beta" }), NIX));
    await waitFor(() => expect(terms()).toEqual([NIX + "/new"]));
  });

  it("opens an empty space empty, and starts terminals in its folder", async () => {
    await start("Empty");
    expect(terms()).toEqual([]);
    expect(screen.getByText("No terminals in Empty yet.")).toBeTruthy();
    fireEvent.keyDown(document.body, { key: "t", code: "KeyT", metaKey: true });
    fireEvent.click(await screen.findByText("Shell in empty"));
    await waitFor(() => expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/remote/empty" }), NIX));
  });

  it("keeps the launcher on the laptop that went offline and starts nothing", async () => {
    await start();
    fireEvent.keyDown(document.body, { key: "t", code: "KeyT", metaKey: true });
    const shell = await screen.findByText("Shell in alpha");
    act(() => __setDevicesForTest([peer({ status: "offline", connected: false })]));
    expect(screen.getByRole("button", { name: "Target device: on NixOS" })).toBeTruthy();
    expect(screen.getByText(/NixOS is offline. Nothing starts/)).toBeTruthy();
    fireEvent.click(shell);
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();
    /* Back online: the same launcher works again, still there. */
    act(() => __setDevicesForTest([peer()]));
    await waitFor(() => expect(screen.queryByText(/NixOS is offline. Nothing starts/)).toBeNull());
    await waitFor(() => expect(api.listWorkbenchSessions).toHaveBeenLastCalledWith(NIX));
    fireEvent.click(await screen.findByText("Shell in alpha"));
    await waitFor(() => expect(api.createWorkbenchSession).toHaveBeenCalledWith(expect.objectContaining({ dir: "/remote/alpha" }), NIX));
  });

  it("does nothing on this laptop while the one on screen is offline", async () => {
    await start();
    act(() => __setDevicesForTest([peer({ status: "offline", connected: false })]));
    expect(screen.getByText("NixOS went offline")).toBeTruthy();
    expect(terms()).toEqual([]);
    expect(screen.getByRole("button", { name: "Switch space: Alpha" }).textContent).toContain("NixOS");
    expect(screen.getByText("NixOS is offline.")).toBeTruthy();
    for (const key of ["w", "d"]) fireEvent.keyDown(document.body, { key, code: "Key" + key.toUpperCase(), metaKey: true });
    await new Promise((r) => setTimeout(r, 400));
    expect(api.killWorkbenchSession).not.toHaveBeenCalled();
    expect(api.createWorkbenchSession).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Go to this laptop" }));
    expect(terms()).toEqual(["here/l1"]);
  });

  it("changes nothing on a linked laptop by loading it, nor when its layout cannot be read", async () => {
    vi.mocked(api.getWorkbenchLayout).mockImplementation((d) => (d ? Promise.reject(new Error("broken")) : Promise.resolve(structuredClone(localLayout))));
    render(<WorkbenchPage />);
    await waitFor(() => expect(terms()).toEqual(["here/l1"]));
    act(() => emits.get(NIX)?.({ type: "session.created", session: session("r9", "/remote/x") }));
    await new Promise((r) => setTimeout(r, 400));
    expect(devicesOf(api.putWorkbenchLayout, 1)).not.toContain(NIX);
  });
});
