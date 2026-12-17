import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as chat from "../api/workbench-chat";
import type { WbLayout, WbSpace } from "./workbench-model";
import {
  ActivityClock,
  FREE_TEXT_OPTION,
  WorkbenchPanel,
  readPanelGrouping,
  readPanelScope,
  savePanelGrouping,
  savePanelScope,
  useLiveDialog,
  type WorkbenchPanelProps,
} from "./workbench-panel";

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
const rowIn = (el: HTMLElement, id: string) => el.querySelector<HTMLElement>(`[data-session="${id}"]`);

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  vi.mocked(chat.getChat).mockReset().mockRejectedValue(new Error("offline"));
  vi.mocked(chat.chatKeys).mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("ActivityClock", () => {
  const at = (iso: string) => Date.parse(iso);
  const s = (last: string) => session({ id: "c1", last_output: last });
  it("moves a session only when it starts working or waiting", () => {
    const clock = new ActivityClock();
    expect(clock.time(s("2026-12-10T11:00:00Z"), "idle")).toBe(at("2026-12-10T11:00:00Z"));
    /* A prompt redraw or a click's redraw while idle does not count. */
    expect(clock.time(s("2026-12-10T11:05:00Z"), "idle")).toBe(at("2026-12-10T11:00:00Z"));
    /* Starting to work does. */
    expect(clock.time(s("2026-12-10T11:06:00Z"), "working")).toBe(at("2026-12-10T11:06:00Z"));
    /* Output while it keeps working does not move it again. */
    expect(clock.time(s("2026-12-10T11:07:00Z"), "working")).toBe(at("2026-12-10T11:06:00Z"));
    expect(clock.time(s("2026-12-10T11:08:00Z"), "idle")).toBe(at("2026-12-10T11:06:00Z"));
    /* Waiting for an answer counts as a start too. */
    expect(clock.time(s("2026-12-10T11:09:00Z"), "blocked")).toBe(at("2026-12-10T11:09:00Z"));
  });
});

describe("WorkbenchPanel", () => {
  it("closes a working row from its hover button on the second click", () => {
    const onCloseSession = vi.fn();
    render(<WorkbenchPanel {...props({ onCloseSession })} />);
    const closeOf = (id: string) => rowIn(document.body, id)!.parentElement!.querySelector<HTMLButtonElement>(".wbp-row-x")!;
    const working = closeOf("c1");
    expect(working.getAttribute("aria-label")).toBe("Close Fix login");
    fireEvent.click(working);
    expect(onCloseSession).not.toHaveBeenCalled();
    expect(working.getAttribute("aria-label")).toBe("Click again to close Fix login");
    fireEvent.click(working);
    expect(onCloseSession).toHaveBeenCalledWith("c1");
    /* The close button never opens the session. */
    expect(props().onOpenSession).not.toHaveBeenCalled();
  });

  it("has no close button without onCloseSession", () => {
    render(<WorkbenchPanel {...props()} />);
    expect(document.querySelector(".wbp-row-x")).toBeNull();
  });

  it("groups the active space's terminals by status", () => {
    render(<WorkbenchPanel {...props()} />);
    const needs = section("Needs you");
    expect(within(needs).getByText("Review PR")).toBeTruthy();
    const running = section("Running");
    expect(within(running).getByText("Fix login")).toBeTruthy();
    /* Plain shells are tabs already: the panel lists agents only. */
    expect(rowIn(document.body, "s1")).toBeNull();
    expect(screen.queryByRole("region", { name: "Done · idle" })).toBeNull();
    /* Other spaces' terminals are not listed in the space scope. */
    expect(rowIn(document.body, "x1")).toBeNull();
    /* The switcher shows the space; other spaces sit below. */
    const switcher = screen.getByRole("button", { name: /Switch space: app/ });
    expect(switcher.textContent).toBe("Aapp");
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

  it("names a row by its task, else by its program, on one line", () => {
    const titled = {
      ...sessions,
      c3: session({ id: "c3", agent: "claude", program: "claude", title: "✳ Claude Code", last_output: minutesAgo(4) }),
    };
    const lay = { ...layout, spaces: [space("sp_app", "app", "#3E9C8F", ["c1", "c3", "s1"])] } as WbLayout;
    render(<WorkbenchPanel {...props({ layout: lay, sessions: titled })} />);
    const name = (id: string) => rowIn(document.body, id)!.querySelector(".wbp-row-name")!.textContent;
    expect(name("c1")).toBe("Fix login");
    /* A title that only names the program: the program is the name. */
    expect(name("c3")).toBe("Claude Code");
    expect(document.body.textContent).not.toContain("Claude Code · app");
  });

  it("orders rows by latest activity, newest first", () => {
    const timed = {
      ...sessions,
      c1: session({ id: "c1", agent: "claude", program: "claude", title: "Fix login", created: minutesAgo(50), last_output: minutesAgo(1) }),
      c3: session({ id: "c3", agent: "claude", program: "claude", title: "Newer task", created: minutesAgo(5), last_output: minutesAgo(40) }),
    };
    const lay = { ...layout, spaces: [space("sp_app", "app", "#3E9C8F", ["c1", "c3"])] } as WbLayout;
    render(<WorkbenchPanel {...props({ layout: lay, sessions: timed })} />);
    const ids = [...document.querySelectorAll("[data-session]")].map((e) => e.getAttribute("data-session"));
    expect(ids.indexOf("c1")).toBeLessThan(ids.indexOf("c3"));
  });

  it("puts a blue dot on a finished session's logo until it is opened", () => {
    const withDone = { ...sessions, x1: { ...sessions.x1!, done: true } };
    const lay = { ...layout, activeSpace: "sp_api" } as WbLayout;
    render(<WorkbenchPanel {...props({ layout: lay, sessions: withDone })} />);
    expect(rowIn(document.body, "x1")!.querySelector(".wbp-done-dot")).toBeTruthy();
    expect(rowIn(document.body, "c1")).toBeNull();
  });

  it("puts an orange dot on a blocked session's logo, not on a done one", () => {
    const withDone = { ...sessions, x1: { ...sessions.x1!, done: true } };
    const lay = {
      spaces: [space("sp_app", "app", "#3E9C8F", ["c2", "x1"])],
      activeSpace: "sp_app",
    } as WbLayout;
    render(<WorkbenchPanel {...props({ layout: lay, sessions: withDone })} />);
    expect(rowIn(document.body, "c2")!.querySelector(".wbp-needs-dot")).toBeTruthy();
    expect(rowIn(document.body, "x1")!.querySelector(".wbp-done-dot")).toBeTruthy();
    expect(rowIn(document.body, "x1")!.querySelector(".wbp-needs-dot")).toBeNull();
  });

  it("marks the focused pane's row", () => {
    render(<WorkbenchPanel {...props({ focusSession: "c1" })} />);
    const row = rowIn(section("Running"), "c1")!;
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
    /* Every space's terminals, the unplaced one included. */
    expect(rowIn(section("Running"), "o1")).toBeTruthy();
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
    expect(rowIn(running, "c1")!.querySelector(".wbp-tag")!.textContent).toBe("app");
    expect(rowIn(running, "o1")!.querySelector(".wbp-tag")!.textContent).toBe("unplaced");
    expect(rowIn(section("Done · idle"), "x1")!.querySelector(".wbp-tag")!.textContent).toBe("api");
    /* Shells are not listed in any space. */
    expect(rowIn(document.body, "s3")).toBeNull();
  });

  it("switches All spaces to group by space from the Group menu", () => {
    savePanelScope("all");
    savePanelGrouping("status");
    render(<WorkbenchPanel {...props()} />);
    fireEvent.click(screen.getByRole("button", { name: "Group by status" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Space/ }));
    expect(readPanelGrouping()).toBe("space");
    /* Spaces newest first (the layout is in creation order), then the
       unplaced ones. */
    const groups = screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
    expect(groups).toEqual(["api", "app", "unplaced"]);
    expect(within(section("app")).getByText("Fix login")).toBeTruthy();
    expect(rowIn(section("unplaced"), "o1")).toBeTruthy();
    /* A session waiting for an answer stays in its space. */
    expect(rowIn(section("app"), "c2")).toBeTruthy();
    /* Only agents: api lists its codex, not its two shells. */
    expect(section("api").querySelectorAll("[data-session]")).toHaveLength(1);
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
    const nav = vi.spyOn(window.navigator, "platform", "get").mockReturnValue("MacIntel");
    render(<WorkbenchPanel {...p} />);
    /* The field is hidden until ⌘P. */
    expect(screen.queryByRole("searchbox", { name: "Find a terminal" })).toBeNull();
    act(() => {
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "p", metaKey: true, bubbles: true, cancelable: true }));
    });
    nav.mockRestore();
    const find = screen.getByRole("searchbox", { name: "Find a terminal" });
    fireEvent.change(find, { target: { value: "LOGIN" } });
    expect(screen.getByText("Fix login")).toBeTruthy();
    expect(rowIn(document.body, "x1")).toBeNull();
    expect(screen.queryByRole("region", { name: "Needs you" })).toBeNull();

    fireEvent.change(find, { target: { value: "notes" } });
    expect(rowIn(document.body, "s3")).toBeTruthy();
    expect(rowIn(document.body, "s1")).toBeNull();
    fireEvent.keyDown(find, { key: "Enter" });
    expect(p.onOpenSession).toHaveBeenCalledWith("s3");

    fireEvent.change(find, { target: { value: "api" } });
    expect(rowIn(document.body, "x1")).toBeTruthy();
    expect(rowIn(document.body, "s2")).toBeTruthy();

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
    expect(screen.getByText("No agents running. Press ⌘T to start one.")).toBeTruthy();
  });
});

describe("useLiveDialog", () => {
  function Probe({ s }: { s: WorkbenchSession }) {
    const d = useLiveDialog(s);
    return <div>{d ? d.title : "none"}</div>;
  }

  it("fetches live dialogs for blocked Codex sessions and filters free-text options", async () => {
    vi.mocked(chat.getChat).mockResolvedValue({
      available: true,
      live: {
        state: "blocked",
        status: "",
        mode: "",
        input_empty: true,
        dialog: {
          kind: "permission",
          title: "Would you like to run the following command?",
          lines: ["$ echo hi"],
          options: [
            { key: "1", label: "Yes, proceed (y)", selected: true },
            { key: "3", label: "No, and tell Codex what to do differently (esc)", selected: false },
          ],
        },
      },
    });
    const blockedCodex = session({ id: "cx1", agent: "codex", program: "codex", needs_you: true });
    render(<Probe s={blockedCodex} />);
    expect(await screen.findByText("Would you like to run the following command?")).toBeTruthy();
    expect(FREE_TEXT_OPTION.test("Tell Codex what to do")).toBe(true);
    expect(FREE_TEXT_OPTION.test("No, and tell Codex what to do differently (esc)")).toBe(false);
  });
});

