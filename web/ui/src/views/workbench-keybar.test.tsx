import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, renderHook, within } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as api from "../api/workbench";
import * as chatApi from "../api/workbench-chat";
import * as router from "../api/router";

/* The key bar under a desktop pane on touch devices: visibility, sending
   through the terminal, sticky ctrl and its reset when the bar goes away. */

type TermMockProps = {
  sessionId: string;
  sendRef?: { current: ((data: string) => void) | null };
  transformRef?: { current: ((data: string) => string) | null };
  keyboardRef?: { current: { focus: () => void; blur: () => void } | null };
};

const term = vi.hoisted(() => ({ props: {} as Record<string, TermMockProps> }));

const state = vi.hoisted(() => ({
  mode: "control" as "control" | "view",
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
  TermPane: (props: TermMockProps) => {
    term.props[props.sessionId] = props;
    return <div data-testid={"term-" + props.sessionId} />;
  },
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
      open: false,
      tab: "changes",
      maximized: false,
      focusMode: false,
      setFocusMode: () => {},
      toggle: () => {},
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
  AccountsPopover: () => null,
  AgentHookNotice: () => null,
}));
vi.mock("./workbench-panel", async (orig) => ({
  ...(await orig<typeof import("./workbench-panel")>()),
  WorkbenchPanel: () => <aside data-testid="panel" />,
}));
vi.mock("./workbench-launcher", () => ({
  NewTerminalLauncher: (props: { open: boolean }) =>
    props.open ? <div role="dialog" aria-label="New terminal launcher" /> : null,
}));

import { WorkbenchPage } from "./workbench";
import { setPaneView } from "./workbench-chat-view";
import { TermKeyBar, paneKeyBarVisible, useCoarsePointer, useTermKeys } from "./workbench-keybar";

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

function setupLayout(sessions: WorkbenchSession[], root: unknown, focus?: string) {
  vi.mocked(api.listWorkbenchSessions).mockResolvedValue({ sessions });
  vi.mocked(api.getWorkbenchLayout).mockResolvedValue({
    version: 1,
    activeSpace: "sp1",
    spaces: [
      {
        id: "sp1",
        name: "~",
        color: "#3E9C8F",
        dir: "",
        tabs: [{ id: "t1", root, focus: focus ?? sessions[0]!.id }],
        activeTab: "t1",
      },
    ],
  } as never);
}

function setup(sessions: WorkbenchSession[]) {
  setupLayout(sessions, { type: "pane", session: sessions[0]!.id }, sessions[0]!.id);
}

async function flush() {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

let realMatchMedia: typeof window.matchMedia;
let coarse = false;
const coarseListeners = new Set<() => void>();

/* stubs the two queries the Workbench reads: the phone width (never a phone
   here) and the pointer, which the key bar follows. */
function installMatchMedia(pointerCoarse: boolean) {
  coarse = pointerCoarse;
  coarseListeners.clear();
  window.matchMedia = ((query: string) => {
    const isCoarse = query === "(pointer: coarse)";
    return {
      get matches() {
        return isCoarse ? coarse : false;
      },
      media: query,
      onchange: null,
      addEventListener: (type: string, cb: () => void) => {
        if (isCoarse && type === "change") coarseListeners.add(cb);
      },
      removeEventListener: (type: string, cb: () => void) => {
        if (isCoarse && type === "change") coarseListeners.delete(cb);
      },
      addListener: (cb: () => void) => {
        if (isCoarse) coarseListeners.add(cb);
      },
      removeListener: (cb: () => void) => {
        if (isCoarse) coarseListeners.delete(cb);
      },
      dispatchEvent: () => false,
    };
  }) as unknown as typeof window.matchMedia;
}

function setPointer(pointerCoarse: boolean) {
  coarse = pointerCoarse;
  act(() => {
    for (const listener of Array.from(coarseListeners)) listener();
  });
}

beforeEach(() => {
  realMatchMedia = window.matchMedia;
  installMatchMedia(false);
  state.mode = "control";
  term.props = {};
  vi.mocked(router.getClaudeAgent).mockResolvedValue({ accounts: [] } as never);
  vi.mocked(router.getAntigravity).mockResolvedValue({ accounts: [], binary: "" } as never);
  vi.mocked(chatApi.getChat).mockResolvedValue({ live: { dialog: null } } as never);
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  window.matchMedia = realMatchMedia;
  coarseListeners.clear();
  vi.clearAllMocks();
});

describe("paneKeyBarVisible", () => {
  const base = { coarse: true, focused: true, chat: false, hasSession: true, exited: false, mode: "control" as const };

  it("needs a coarse pointer, the focused terminal of a live session we control", () => {
    expect(paneKeyBarVisible(base)).toBe(true);
    expect(paneKeyBarVisible({ ...base, coarse: false })).toBe(false);
    expect(paneKeyBarVisible({ ...base, focused: false })).toBe(false);
    expect(paneKeyBarVisible({ ...base, chat: true })).toBe(false);
    expect(paneKeyBarVisible({ ...base, hasSession: false })).toBe(false);
    expect(paneKeyBarVisible({ ...base, exited: true })).toBe(false);
    expect(paneKeyBarVisible({ ...base, mode: "view" })).toBe(false);
  });
});

describe("TermKeyBar", () => {
  it("renders the keys once, marks ctrl on and toggles the keyboard", () => {
    const onKey = vi.fn();
    const onToggleKeyboard = vi.fn();
    const { container } = render(
      <TermKeyBar ctrl onKey={onKey} keyboard onToggleKeyboard={onToggleKeyboard} className="is-pane" />,
    );
    expect(container.querySelector(".wb-keybar.is-pane")).not.toBeNull();
    const buttons = container.querySelectorAll(".wb-keybar-keys button");
    expect(Array.from(buttons).map((b) => b.textContent)).toEqual(["esc", "tab", "ctrl", "^C", "↑", "↓", "←", "→", "/"]);
    fireEvent.click(buttons[2]!);
    expect(onKey).toHaveBeenCalledWith("ctrl");
    expect(buttons[2]!.className).toContain("is-on");
    fireEvent.click(container.querySelector(".wb-keybar-done")!);
    expect(onToggleKeyboard).toHaveBeenCalledTimes(1);
    expect(container.querySelector(".wb-keybar-done")!.getAttribute("aria-label")).toBe("Hide keyboard");
  });
});

describe("useTermKeys", () => {
  it("keeps ctrl for one transformed keystroke and resets when inactive or unmounted", () => {
    const { result, rerender, unmount } = renderHook(({ active }) => useTermKeys(active), {
      initialProps: { active: true },
    });
    const { transformRef } = result.current;
    expect(transformRef.current).toBeNull();

    act(() => result.current.key("ctrl"));
    expect(result.current.ctrl).toBe(true);
    expect(transformRef.current).toBeTypeOf("function");
    let out = "";
    act(() => {
      out = transformRef.current!("c");
    });
    expect(out).toBe("\x03");
    expect(result.current.ctrl).toBe(false);
    expect(transformRef.current).toBeNull();

    act(() => result.current.key("ctrl"));
    expect(transformRef.current).not.toBeNull();
    rerender({ active: false });
    expect(result.current.ctrl).toBe(false);
    expect(transformRef.current).toBeNull();
    rerender({ active: true });
    expect(result.current.ctrl).toBe(false);
    expect(transformRef.current).toBeNull();

    act(() => result.current.key("ctrl"));
    expect(transformRef.current).not.toBeNull();
    unmount();
    expect(transformRef.current).toBeNull();
  });
});

describe("useCoarsePointer", () => {
  it("follows the pointer media query", () => {
    installMatchMedia(false);
    const { result } = renderHook(() => useCoarsePointer());
    expect(result.current).toBe(false);
    setPointer(true);
    expect(result.current).toBe(true);
    setPointer(false);
    expect(result.current).toBe(false);
  });

  it("falls back to addListener and treats a missing matchMedia as fine", () => {
    let listener: (() => void) | null = null;
    let matches = false;
    window.matchMedia = ((query: string) => ({
      get matches() {
        return query === "(pointer: coarse)" ? matches : false;
      },
      media: query,
      onchange: null,
      addListener: (cb: () => void) => {
        listener = cb;
      },
      removeListener: () => {
        listener = null;
      },
      dispatchEvent: () => false,
    })) as unknown as typeof window.matchMedia;
    const { result, unmount } = renderHook(() => useCoarsePointer());
    expect(result.current).toBe(false);
    matches = true;
    act(() => listener?.());
    expect(result.current).toBe(true);
    unmount();

    (window as { matchMedia?: unknown }).matchMedia = undefined;
    const second = renderHook(() => useCoarsePointer());
    expect(second.result.current).toBe(false);
  });
});

describe("Workbench desktop pane key bar", () => {
  it("shows the bar on a touch device and sends keys through the terminal", async () => {
    installMatchMedia(true);
    setup([session("s1")]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    const bar = container.querySelector(".wb-keybar") as HTMLElement | null;
    expect(bar).not.toBeNull();
    expect(bar!.className).toBe("wb-keybar is-pane");
    expect(bar!.parentElement?.classList.contains("wb-pane")).toBe(true);
    expect(bar!.previousElementSibling?.className).toContain("wb-pane-body");

    const send = vi.fn();
    const props = term.props["s1"]!;
    props.sendRef!.current = send;
    fireEvent.click(within(bar!).getByRole("button", { name: "esc" }));
    expect(send).toHaveBeenCalledWith("\x1b");
    fireEvent.click(within(bar!).getByRole("button", { name: "Arrow up" }));
    expect(send).toHaveBeenCalledWith("\x1b[A");

    const focus = vi.fn();
    const blur = vi.fn();
    props.keyboardRef!.current = { focus, blur };
    fireEvent.click(within(bar!).getByRole("button", { name: "Show keyboard" }));
    expect(focus).toHaveBeenCalledTimes(1);
  });

  it("leaves a mouse desktop pane exactly as before", async () => {
    installMatchMedia(false);
    setup([session("s1")]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    expect(container.querySelector(".wb-keybar")).toBeNull();
    const pane = container.querySelector(".wb-pane") as HTMLElement;
    expect(pane.className).toBe("wb-pane is-focused");
    expect(Array.from(pane.children).map((child) => child.className)).toEqual(["wb-pane-head", "wb-pane-body"]);
  });

  it("reacts when the pointer becomes coarse", async () => {
    installMatchMedia(false);
    setup([session("s1")]);
    const { container } = render(<WorkbenchPage />);
    await flush();
    expect(container.querySelector(".wb-keybar")).toBeNull();

    setPointer(true);
    expect(container.querySelector(".wb-keybar.is-pane")).not.toBeNull();
    setPointer(false);
    expect(container.querySelector(".wb-keybar")).toBeNull();
  });

  it("shows the bar only in the focused pane of a split", async () => {
    installMatchMedia(true);
    setupLayout(
      [session("s1"), session("s2")],
      { type: "split", dir: "row", children: [{ type: "pane", session: "s1" }, { type: "pane", session: "s2" }] },
      "s1",
    );
    const { container } = render(<WorkbenchPage />);
    await flush();

    const panes = container.querySelectorAll<HTMLElement>(".wb-pane");
    expect(panes).toHaveLength(2);
    expect(panes[0]!.querySelector(".wb-keybar.is-pane")).not.toBeNull();
    expect(panes[1]!.querySelector(".wb-keybar.is-pane")).toBeNull();
    expect(container.querySelectorAll(".wb-keybar")).toHaveLength(1);
  });

  it("shows no bar in the chat view", async () => {
    installMatchMedia(true);
    setPaneView("s1", "chat");
    setup([session("s1", { agent: "claude", program: "claude" })]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    expect(container.querySelector(".wb-keybar")).toBeNull();
  });

  it("shows no bar for an exited pane", async () => {
    installMatchMedia(true);
    setup([session("s1", { state: "exited", exit_code: 0 })]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    expect(container.querySelector(".wb-keybar")).toBeNull();
    expect(container.querySelector(".wb-exited")).not.toBeNull();
  });

  it("shows no bar while the pane is read-only", async () => {
    installMatchMedia(true);
    state.mode = "view";
    setup([session("s1")]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    expect(container.querySelector(".wb-keybar")).toBeNull();
  });

  it("keeps ctrl sticky for one keystroke and clears it afterwards", async () => {
    installMatchMedia(true);
    setup([session("s1")]);
    const { container } = render(<WorkbenchPage />);
    await flush();

    const bar = container.querySelector(".wb-keybar") as HTMLElement;
    const send = vi.fn();
    const props = term.props["s1"]!;
    props.sendRef!.current = send;
    expect(props.transformRef!.current).toBeNull();

    fireEvent.click(within(bar).getByRole("button", { name: "ctrl" }));
    expect(within(bar).getByRole("button", { name: "ctrl" }).className).toContain("is-on");
    expect(props.transformRef!.current).toBeTypeOf("function");

    let out = "";
    act(() => {
      out = props.transformRef!.current!("c");
    });
    expect(out).toBe("\x03");
    expect(props.transformRef!.current).toBeNull();
    expect(within(bar).getByRole("button", { name: "ctrl" }).className).not.toContain("is-on");

    const next = props.transformRef!.current ? props.transformRef!.current("c") : "c";
    send(next);
    expect(send).toHaveBeenCalledTimes(1);
    expect(send).toHaveBeenCalledWith("c");
  });

  it("resets sticky ctrl when the pane loses focus and never leaks it afterwards", async () => {
    installMatchMedia(true);
    setupLayout(
      [session("s1"), session("s2")],
      { type: "split", dir: "row", children: [{ type: "pane", session: "s1" }, { type: "pane", session: "s2" }] },
      "s1",
    );
    const { container } = render(<WorkbenchPage />);
    await flush();

    const panes = container.querySelectorAll<HTMLElement>(".wb-pane");
    const firstBar = panes[0]!.querySelector(".wb-keybar") as HTMLElement;
    fireEvent.click(within(firstBar).getByRole("button", { name: "ctrl" }));
    expect(term.props["s1"]!.transformRef!.current).not.toBeNull();

    fireEvent.mouseDown(panes[1]!.querySelector(".wb-pane-head") as HTMLElement);
    await flush();
    expect(panes[0]!.querySelector(".wb-keybar")).toBeNull();
    expect(panes[1]!.querySelector(".wb-keybar")).not.toBeNull();
    expect(term.props["s1"]!.transformRef!.current).toBeNull();

    fireEvent.mouseDown(panes[0]!.querySelector(".wb-pane-head") as HTMLElement);
    await flush();
    const backBar = panes[0]!.querySelector(".wb-keybar") as HTMLElement;
    expect(backBar).not.toBeNull();
    expect(within(backBar).getByRole("button", { name: "ctrl" }).className).not.toContain("is-on");
    expect(term.props["s1"]!.transformRef!.current).toBeNull();
    const next = term.props["s1"]!.transformRef!.current ? term.props["s1"]!.transformRef!.current!("c") : "c";
    expect(next).toBe("c");
  });

  it("clears sticky ctrl when the bar unmounts", async () => {
    installMatchMedia(true);
    setup([session("s1")]);
    const { container, unmount } = render(<WorkbenchPage />);
    await flush();

    const bar = container.querySelector(".wb-keybar") as HTMLElement;
    fireEvent.click(within(bar).getByRole("button", { name: "ctrl" }));
    const transformRef = term.props["s1"]!.transformRef!;
    expect(transformRef.current).not.toBeNull();
    unmount();
    expect(transformRef.current).toBeNull();
  });
});
