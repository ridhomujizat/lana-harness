import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as chat from "../api/workbench-chat";
import type { WbLayout, WbSpace } from "./workbench-model";
import {
  NeedsYouCard,
  WorkbenchPanel,
  readPanelGrouping,
  readPanelScope,
  savePanelGrouping,
  savePanelScope,
  type WorkbenchPanelProps,
} from "./workbench-panel";
import { PaneAccessContext } from "./workbench-remote";

vi.mock("../api/workbench-chat", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workbench-chat")>();
  return { ...actual, getChat: vi.fn(), chatKeys: vi.fn() };
});

const NOW = Date.parse("2026-12-10T12:00:00Z");
const minutesAgo = (m: number) => new Date(NOW - m * 60_000).toISOString();

function session(over: Partial<WorkbenchSession> & { id: string }): WorkbenchSession {
  return {
    title: "",
    command: ["zsh"],
    dir: "/Users/me/code/app",
    pid: 1,
    created: minutesAgo(60),
    cols: 80,
    rows: 24,
    program: "zsh",
    state: "running",
    exit_code: 0,
    needs_you: false,
    last_output: minutesAgo(30),
    attached: 0,
    ...over,
  } as WorkbenchSession;
}

function space(id: string, name: string, color: string, ids: string[]): WbSpace {
  return {
    id,
    name,
    color,
    dir: "",
    auto: false,
    activeTab: ids[0] ? "t_" + ids[0] : undefined,
    tabs: ids.map((sid) => ({ id: "t_" + sid, root: { type: "pane", session: sid }, focus: sid })),
  } as WbSpace;
}

const sessions: Record<string, WorkbenchSession> = {
  c1: session({ id: "c1", agent: "claude", program: "claude", title: "✳ Fix login", state: "working", last_output: minutesAgo(1) }),
  c2: session({ id: "c2", agent: "claude", program: "claude", title: "Review PR", needs_you: true, last_output: minutesAgo(2) }),
  x1: session({ id: "x1", agent: "codex", program: "codex", title: "", dir: "/Users/me/code/api", last_output: minutesAgo(5) }),
  s1: session({ id: "s1", program: "zsh", dir: "/Users/me/code/app", last_output: minutesAgo(10) }),
  s2: session({ id: "s2", program: "zsh", dir: "/Users/me/code/api", last_output: minutesAgo(12) }),
  s3: session({ id: "s3", program: "zsh", dir: "/Users/me/notes", last_output: minutesAgo(14) }),
  o1: session({ id: "o1", agent: "codex", program: "codex", dir: "/tmp/scratch", state: "working", last_output: minutesAgo(3) }),
};

const layout: WbLayout = {
  spaces: [space("sp_app", "app", "#3E9C8F", ["c1", "c2", "s1"]), space("sp_api", "api", "#5B7BE0", ["x1", "s2", "s3"])],
  activeSpace: "sp_app",
} as WbLayout;

function props(over: Partial<WorkbenchPanelProps> = {}): WorkbenchPanelProps {
  return {
    layout,
    sessions,
    attached: 1,
    onSelectSpace: vi.fn(),
    onNewSpace: vi.fn(),
    onMenu: vi.fn(),
    onRenameSpace: vi.fn(),
    onOpenSession: vi.fn(),
    soundOn: true,
    onToggleSound: vi.fn(),
    onCollapse: vi.fn(),
    ...over,
  };
}

const section = (name: string) => screen.getByRole("region", { name });

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  vi.mocked(chat.getChat).mockReset().mockRejectedValue(new Error("offline"));
  vi.mocked(chat.chatKeys).mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("WorkbenchPanel", () => {
  it("groups the active space's terminals by status", () => {
    render(<WorkbenchPanel {...props()} />);
    const needs = section("Needs you");
    expect(within(needs).getByText("Claude Code · app")).toBeTruthy();
    const running = section("Running");
    expect(within(running).getByText("Fix login")).toBeTruthy();
    const rest = section("Done · idle");
    expect(within(rest).getByText("zsh · app")).toBeTruthy();
    /* Other spaces' terminals are not listed in the space scope. */
    expect(screen.queryByText("Codex · api")).toBeNull();
    /* The switcher shows the space; other spaces sit below. */
    const switcher = screen.getByRole("button", { name: /Switch space: app/ });
    expect(switcher.textContent).toContain("3 terminals");
    expect(within(section("Other spaces")).getByText("api")).toBeTruthy();
  });

  it("lists every other space, blocked first, with + for a new space", () => {
    const many: WbLayout = {
      spaces: [
        space("sp_app", "app", "#3E9C8F", ["c1"]),
        ...Array.from({ length: 6 }, (_, i) => space("sp_" + i, "space" + i, "#5B7BE0", [])),
        space("sp_api", "api", "#D9824B", ["c2"]),
      ],
      activeSpace: "sp_app",
    } as WbLayout;
    const onNewSpace = vi.fn();
    render(<WorkbenchPanel {...props({ layout: many, onNewSpace })} />);
    const others = section("Other spaces");
    const rows = within(others).getAllByRole("button", { name: /^Space actions: / });
    expect(rows).toHaveLength(7);
    /* The space with a blocked terminal comes first. */
    expect(rows[0]!.getAttribute("aria-label")).toBe("Space actions: api");
    expect(within(others).queryByText(/more spaces/)).toBeNull();
    fireEvent.click(within(others).getByRole("button", { name: "New space" }));
    expect(onNewSpace).toHaveBeenCalledTimes(1);
  });

  it("marks the focused pane's row", () => {
    render(<WorkbenchPanel {...props({ focusSession: "s1" })} />);
    const row = within(section("Done · idle")).getByText("zsh · app").closest("button")!;
    expect(row.className).toContain("is-active");
    fireEvent.click(row);
  });

  it("switches to every space from the switcher menu and remembers it", () => {
    const p = props();
    render(<WorkbenchPanel {...p} />);
    const switcher = screen.getByRole("button", { name: /Switch space/ });
    expect(switcher.getAttribute("aria-haspopup")).toBe("menu");
    fireEvent.click(switcher);
    expect(switcher.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(screen.getByRole("menuitem", { name: /All spaces/ }));
    expect(readPanelScope()).toBe("all");
    expect(window.localStorage.getItem("lana.workbench.panelScope")).toBe("all");
    expect(screen.getByRole("button", { name: /Switch space: All spaces/ }).textContent).toContain("4 agents · 2 spaces");
    /* Every space's terminals, the unplaced one included. */
    expect(within(section("Running")).getByText("Codex · scratch")).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Other spaces" })).toBeNull();

    /* Picking a space goes back to the space scope. */
    fireEvent.click(screen.getByRole("button", { name: /Switch space/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /api/ }));
    expect(p.onSelectSpace).toHaveBeenCalledWith("sp_api");
    expect(readPanelScope()).toBe("space");
  });

  it("groups All spaces by status with space tags by default", () => {
    savePanelScope("all");
    window.localStorage.removeItem("lana.workbench.panelGrouping");
    render(<WorkbenchPanel {...props()} />);
    const running = section("Running");
    expect(within(running).getByText("Fix login").closest(".wbp-row-sub")!.textContent).toContain("app · ");
    expect(within(running).getByText("Codex · scratch").closest("button")!.textContent).toContain("unplaced · ");
    expect(within(section("Done · idle")).getByText("Codex · api").closest("button")!.textContent).toContain("api · ");
    /* Shells of every space fold into one row. */
    const fold = within(section("Done · idle")).getByRole("button", { name: "3 shells" });
    fireEvent.click(fold);
    expect(within(section("Done · idle")).getByText("zsh · notes")).toBeTruthy();
  });

  it("switches All spaces to group by space from the Group menu", () => {
    savePanelScope("all");
    savePanelGrouping("status");
    render(<WorkbenchPanel {...props()} />);
    fireEvent.click(screen.getByRole("button", { name: "Group by status" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Space/ }));
    expect(readPanelGrouping()).toBe("space");
    /* The active space first, then layout order, then the unplaced ones. */
    const groups = screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
    expect(groups).toEqual(["Needs you", "app", "api", "unplaced"]);
    expect(within(section("app")).getByText("Fix login")).toBeTruthy();
    expect(within(section("unplaced")).getByText("Codex · scratch")).toBeTruthy();
    expect(section("Needs you").textContent).toContain("app");
    /* Shells fold per space, behind "N shells" in the heading. */
    const api = section("api");
    const fold = within(api).getByRole("button", { name: /2 shells/ });
    fireEvent.click(fold);
    expect(within(api).getByText("zsh · notes")).toBeTruthy();
    expect(within(section("app")).getByRole("button", { name: /1 shell/ }).getAttribute("aria-expanded")).toBe("false");
    savePanelGrouping("status");
  });

  it("has no Group button in the space scope", () => {
    savePanelScope("space");
    render(<WorkbenchPanel {...props()} />);
    expect(screen.queryByRole("button", { name: /Group by/ })).toBeNull();
  });

  it("filters the list by title, program, folder or space", () => {
    savePanelScope("all");
    const p = props();
    render(<WorkbenchPanel {...p} />);
    const find = screen.getByRole("searchbox", { name: "Find a terminal" });
    fireEvent.change(find, { target: { value: "LOGIN" } });
    expect(screen.getByText("Fix login")).toBeTruthy();
    expect(screen.queryByText("Codex · api")).toBeNull();
    expect(screen.queryByRole("region", { name: "Needs you" })).toBeNull();

    fireEvent.change(find, { target: { value: "notes" } });
    expect(screen.getByText("zsh · notes")).toBeTruthy();
    expect(screen.queryByText("zsh · app")).toBeNull();
    fireEvent.keyDown(find, { key: "Enter" });
    expect(p.onOpenSession).toHaveBeenCalledWith("s3");

    fireEvent.change(find, { target: { value: "api" } });
    expect(screen.getByText("Codex · api")).toBeTruthy();
    expect(screen.getByText("zsh · api")).toBeTruthy();

    fireEvent.change(find, { target: { value: "nothing here" } });
    expect(screen.getByText(/No terminal matches/)).toBeTruthy();
  });

  it("focuses the find field on ⌘P", () => {
    const nav = vi.spyOn(window.navigator, "platform", "get").mockReturnValue("MacIntel");
    render(<WorkbenchPanel {...props()} />);
    const event = new KeyboardEvent("keydown", { key: "p", metaKey: true, bubbles: true, cancelable: true });
    act(() => {
      window.dispatchEvent(event);
    });
    expect(event.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find a terminal" }));
    nav.mockRestore();
  });

  it("opens the space menu on right-click and renames on double-click", () => {
    const p = props();
    render(<WorkbenchPanel {...p} />);
    const switcher = screen.getByRole("button", { name: /Switch space/ });
    fireEvent.contextMenu(switcher);
    expect(p.onMenu).toHaveBeenCalledWith(expect.objectContaining({ kind: "space", spaceId: "sp_app" }));
    fireEvent.doubleClick(switcher);
    expect(p.onRenameSpace).toHaveBeenCalledWith("sp_app");
  });

  it("shows the core and attach state in the footer", () => {
    const { rerender } = render(<WorkbenchPanel {...props({ attached: 1 })} />);
    expect(screen.getByText("Core running · this browser attached")).toBeTruthy();
    rerender(<WorkbenchPanel {...props({ attached: 3 })} />);
    expect(screen.getByText("Core running · 3 clients")).toBeTruthy();
    rerender(<WorkbenchPanel {...props({ attached: 0 })} />);
    expect(screen.getByText("Core running")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Sound on when an agent finishes" }).getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByRole("button", { name: "Hide panel" })).toBeTruthy();
  });

  it("shows an empty note with no terminals", () => {
    render(<WorkbenchPanel {...props({ sessions: {}, layout: { spaces: [], activeSpace: undefined } as unknown as WbLayout })} />);
    expect(screen.getByText("No terminals yet. Press ⌘T to start one.")).toBeTruthy();
  });
});

describe("NeedsYouCard", () => {
  const blocked = sessions.c2!;
  const dialog: chat.ChatDialog = {
    kind: "permission",
    title: "Do you want to run npm test?",
    lines: [],
    options: [
      { key: "1", label: "Yes", selected: true },
      { key: "2", label: "Yes, and don't ask again", selected: false },
      { key: "3", label: "No, and tell Claude what to do differently", selected: false },
    ],
  };

  it("lists a question's options and leaves typed answers to the terminal", async () => {
    const question: chat.ChatDialog = {
      kind: "question",
      title: "│ Kuis singkat: HTTP status code mana yang paling tepat?",
      lines: [],
      options: [
        { key: "1", label: "400 Bad Request", selected: true },
        { key: "2", label: "422 Unprocessable Entity", selected: false },
        { key: "3", label: "Type something else", selected: false },
      ],
    };
    vi.mocked(chat.getChat).mockResolvedValue({ available: true, live: { state: "blocked", status: "", mode: "", input_empty: true, dialog: question } });
    render(<NeedsYouCard session={blocked} onOpen={vi.fn()} />);
    const second = await screen.findByRole("button", { name: /422 Unprocessable Entity/ });
    expect(screen.getByText("Kuis singkat: HTTP status code mana yang paling tepat?")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Type something else/ })).toBeNull();
    expect(screen.getByText("1 more option in the terminal")).toBeTruthy();
    fireEvent.click(second);
    expect(chat.chatKeys).toHaveBeenCalledWith("c2", ["down", "enter"]);
  });

  it("answers the live dialog with the right keys", async () => {
    vi.mocked(chat.getChat).mockResolvedValue({ available: true, live: { state: "blocked", status: "", mode: "", input_empty: true, dialog } });
    const onOpen = vi.fn();
    render(<NeedsYouCard session={blocked} onOpen={onOpen} />);
    const allow = await screen.findByRole("button", { name: "Allow" });
    expect(screen.getByText("Do you want to run npm test?")).toBeTruthy();
    expect(chat.getChat).toHaveBeenCalledWith("c2");
    fireEvent.click(allow);
    expect(chat.chatKeys).toHaveBeenCalledWith("c2", ["enter"]);
    await waitFor(() => expect(screen.getByRole("button", { name: "Deny" }).hasAttribute("disabled")).toBe(false));
    fireEvent.click(screen.getByRole("button", { name: "Deny" }));
    expect(chat.chatKeys).toHaveBeenLastCalledWith("c2", ["down", "down", "enter"]);
    fireEvent.click(screen.getByRole("button", { name: "Open →" }));
    expect(onOpen).toHaveBeenCalled();
  });

  it("falls back to Open when there is no dialog", async () => {
    render(<NeedsYouCard session={blocked} onOpen={vi.fn()} spaceTag={{ label: "app", color: "#3E9C8F" }} />);
    await waitFor(() => expect(chat.getChat).toHaveBeenCalled());
    expect(screen.getByText("Waiting for you")).toBeTruthy();
    expect(screen.getByText("app")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Allow" })).toBeNull();
  });

  it("does not fetch a dialog for agents without a chat", () => {
    const codex = session({ id: "k1", agent: "codex", program: "codex", needs_you: true });
    render(<NeedsYouCard session={codex} onOpen={vi.fn()} />);
    expect(chat.getChat).not.toHaveBeenCalled();
    expect(screen.getByText("Waiting for you")).toBeTruthy();
  });

  it("disables the options in a read-only remote browser", async () => {
    vi.mocked(chat.getChat).mockResolvedValue({ available: true, live: { state: "blocked", status: "", mode: "", input_empty: true, dialog } });
    render(
      <PaneAccessContext.Provider value={{ mode: "view" }}>
        <NeedsYouCard session={blocked} onOpen={vi.fn()} />
      </PaneAccessContext.Provider>
    );
    const allow = await screen.findByRole("button", { name: "Allow" });
    expect(allow.hasAttribute("disabled")).toBe(true);
    expect(screen.getByRole("button", { name: "Open →" }).hasAttribute("disabled")).toBe(false);
  });
});
