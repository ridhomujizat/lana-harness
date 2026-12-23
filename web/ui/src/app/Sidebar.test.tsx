import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { RoomRow } from "../api/rooms";

const roomsState = vi.hoisted(() => ({ rows: [] as RoomRow[] }));

vi.mock("../views/presence", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../views/presence")>();
  return {
    ...actual,
    useRooms: () => ({
      rows: roomsState.rows,
      byName: {},
      connected: true,
      loading: false,
    }),
  };
});

vi.mock("../api/knowledge", () => ({
  getKnowledge: vi.fn(() => Promise.resolve({ review_pending: 3 })),
  REVIEW_CHANGED_EVENT: "lana:review-changed",
}));

vi.mock("../api/workflows", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/workflows")>();
  return {
    ...actual,
    listWorkflows: vi.fn(),
    openWorkflowStream: vi.fn(() => ({ close: () => {} })),
  };
});

vi.mock("../api/usage", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/usage")>();
  return { ...actual, getUsage: vi.fn() };
});

vi.mock("../views/workbench-attention", () => ({
  useWorkbenchAttention: () => 0,
}));

import { getUsage } from "../api/usage";
import { listWorkflows } from "../api/workflows";
import type { Attention, Run, WorkflowList, WorkflowSummary } from "../api/workflows";
import { HomePage } from "../views/home";
import {
  ALL_TOOLS_KEY,
  ROUTER_TREE_KEY,
  Sidebar,
  autoRail,
  effectiveCollapsed,
} from "./Sidebar";
import type { Route } from "./router";

/* Theme UX step 4: the compact sidebar keeps the everyday pages (Home,
   Chats, Projects, Workflows, Workbench, Calendar) at the top and puts the
   technical tools in the expandable All tools group above Settings. History
   keeps the sessions list. */

function renderSidebar(
  collapsed = false,
  overrides: { onToggle?: () => void; onLogout?: () => void } = {}
) {
  render(
    <Sidebar
      route={{ view: "chats", section: "chats", params: {}, path: "#/chats" }}
      collapsed={collapsed}
      onToggle={overrides.onToggle || (() => {})}
      onLogout={overrides.onLogout || (() => {})}
      daemon={{ state: "running", title: "Daemon running", meta: "127.0.0.1" }}
    />
  );
}

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "",
    color: "success",
    members: [],
    lead: "",
    presence: {
      state: "online",
      label: "Active 2 min ago",
      since: 0,
      session_id: "s_1",
    },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 0,
    ...overrides,
  };
}

function workflow(overrides: Partial<WorkflowSummary> = {}): WorkflowSummary {
  return {
    id: "pr-review-gate",
    name: "PR review gate",
    description: "",
    guardian: "researcher",
    status: "active",
    version: 1,
    node_count: 2,
    triggers: [],
    runs_7d: 1,
    success_7d: null,
    running: false,
    waiting: true,
    last_run: null,
    bots: ["researcher"],
    updated_at: 1,
    ...overrides,
  };
}

function run(overrides: Partial<Run> = {}): Run {
  return {
    id: "r1",
    workflow_id: "pr-review-gate",
    number: 1,
    version: 1,
    trigger: "",
    input: null,
    status: "waiting",
    waiting_reason: "",
    wake_at: 0,
    error: "",
    tokens: 0,
    nodes_done: 0,
    nodes_total: 0,
    summary: "",
    started_at: 0,
    ended_at: 0,
    ...overrides,
  };
}

function attention(overrides: Partial<Attention> = {}): Attention {
  return {
    id: "ap1",
    workflow_id: "pr-review-gate",
    run_id: "r1",
    run_number: 1,
    node_id: "",
    node_name: "",
    item_index: -1,
    kind: "approval",
    action: "",
    reason: "",
    persistent: false,
    confidence: 0,
    tokens: 0,
    status: "pending",
    choice: "",
    created_at: 1,
    expires_at: 0,
    resolved_at: 0,
    workflow_name: "PR review gate",
    ...overrides,
  };
}

function workflowList(overrides: Partial<WorkflowList> = {}): WorkflowList {
  return {
    workflows: [],
    stats: {
      total: 0,
      active: 0,
      paused: 0,
      error: 0,
      waiting_on_you: 0,
      approvals: 0,
      decisions: 0,
      success_7d: null,
      success_prev_7d: null,
      runs_today: 0,
      runs_today_ok: 0,
      runs_today_failed: 0,
      runs_today_running: 0,
    },
    attention: [],
    ...overrides,
  };
}

beforeEach(() => {
  /* Most tests are about navigation; the badge tests resolve their own list. */
  vi.mocked(listWorkflows).mockReturnValue(new Promise<WorkflowList>(() => {}));
  vi.mocked(getUsage).mockResolvedValue({ totals: { cost_usd: 0 } } as never);
});

afterEach(() => {
  roomsState.rows = [];
  vi.clearAllMocks();
});

function mainLabels(): string[] {
  return Array.from(
    document.querySelectorAll("#sidebar-nav .side-scroll > a.sitem")
  ).map((node) => node.getAttribute("aria-label") || "");
}

function toolLabels(): string[] {
  return Array.from(
    document.querySelectorAll(
      "#sidebar-all-tools > a.sitem, #sidebar-all-tools > .stree > .stree-row > a.sitem"
    )
  ).map((node) => node.getAttribute("aria-label") || "");
}

describe("compact sidebar", () => {
  it("lists Home, Chats, Projects, Workflows, Workbench and Calendar in the main group", () => {
    renderSidebar();
    expect(mainLabels()).toEqual([
      "Home",
      "Chats",
      "Projects",
      "Workflows",
      "Workbench",
      "Calendar",
    ]);
    expect(
      screen.getByRole("link", { name: "Home" }).getAttribute("href")
    ).toBe("#/home");
    expect(
      screen.getByRole("link", { name: "Chats" }).getAttribute("href")
    ).toBe("#/chats");
    expect(
      screen.getByRole("link", { name: "Projects" }).getAttribute("href")
    ).toBe("#/projects");
    expect(
      screen.getByRole("link", { name: "Workflows" }).getAttribute("href")
    ).toBe("#/workflows");
    expect(
      screen.getByRole("link", { name: "Workbench" }).getAttribute("href")
    ).toBe("#/workbench");
    expect(
      screen.getByRole("link", { name: "Calendar" }).getAttribute("href")
    ).toBe("#/calendar");
  });

  it("keeps Workbench as a top-level item with its own highlight", () => {
    render(
      sidebarAt({
        view: "workbench",
        section: "workbench",
        params: {},
        path: "#/workbench",
      })
    );
    expect(mainLabels()).toContain("Workbench");
    expect(
      screen.getByRole("link", { name: "Workbench" }).getAttribute("aria-current")
    ).toBe("page");
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    expect(toolLabels()).not.toContain("Workbench");
  });

  it("keeps the old Workspace, Observe and Configure headings out", () => {
    renderSidebar();
    expect(screen.queryByText("Workspace")).toBeNull();
    expect(screen.queryByText("Observe")).toBeNull();
    expect(screen.queryByText("Configure")).toBeNull();
  });

  it("marks the current section with aria-current", () => {
    renderSidebar();
    expect(
      screen.getByRole("link", { name: "Chats" }).getAttribute("aria-current")
    ).toBe("page");
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    expect(
      screen.getByRole("link", { name: "History" }).getAttribute("aria-current")
    ).toBeNull();
  });

  it("keeps Settings in the footer and the daemon details in the header", () => {
    renderSidebar();
    expect(
      screen.getByRole("link", { name: "Settings" }).getAttribute("href")
    ).toBe("#/settings/general");
    expect(screen.getByText("127.0.0.1")).toBeTruthy();
  });

  it("puts Projects right after Chats in the main group", () => {
    renderSidebar();
    const labels = mainLabels();
    expect(labels.indexOf("Projects")).toBe(labels.indexOf("Chats") + 1);
  });

  it("marks Projects active on the list and on a project page", () => {
    const view = render(
      sidebarAt({
        view: "projects",
        section: "projects",
        params: {},
        path: "#/projects",
      })
    );
    expect(
      screen.getByRole("link", { name: "Projects" }).getAttribute("aria-current")
    ).toBe("page");
    view.rerender(
      sidebarAt({
        view: "project",
        section: "projects",
        params: { id: "postmen", tab: "chats" },
        path: "#/projects/postmen",
      })
    );
    expect(
      screen.getByRole("link", { name: "Projects" }).getAttribute("aria-current")
    ).toBe("page");
  });
});

describe("All tools group", () => {
  it("starts closed and lists every tool in order when opened", () => {
    renderSidebar();
    const toggle = screen.getByRole("button", { name: "All tools" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(toggle.getAttribute("aria-controls")).toBe("sidebar-all-tools");
    expect(
      (document.getElementById("sidebar-all-tools") as HTMLElement).hidden
    ).toBe(true);

    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(
      (document.getElementById("sidebar-all-tools") as HTMLElement).hidden
    ).toBe(false);
    expect(toolLabels()).toEqual([
      "Router",
      "Agents",
      "Knowledge",
      "Skills",
      "Tools & plugins",
      "MCP",
      "Channels",
      "Logs",
      "Schedules",
      "History",
      "Usage & cost",
    ]);
    expect(
      screen.getByRole("link", { name: "Schedules" }).getAttribute("href")
    ).toBe("#/schedules");
    expect(
      screen.getByRole("link", { name: "History" }).getAttribute("href")
    ).toBe("#/sessions");
    expect(
      screen.getByRole("link", { name: "Usage & cost" }).getAttribute("href")
    ).toBe("#/usage");
    expect(
      screen.getByRole("link", { name: "Router" }).getAttribute("href")
    ).toBe("#/router/providers");
  });

  it("remembers the open state in localStorage", () => {
    const view = render(sidebarAt(CHATS));
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    expect(window.localStorage.getItem(ALL_TOOLS_KEY)).toBe("open");
    view.unmount();

    render(sidebarAt(CHATS));
    const toggle = screen.getByRole("button", { name: "All tools" });
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(window.localStorage.getItem(ALL_TOOLS_KEY)).toBe("closed");
  });

  it("opens automatically on a router page", () => {
    render(sidebarAt(PROVIDER_PAGE));
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("true");
    expect(
      screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")
    ).toBe("true");
    expect(
      screen.getByRole("link", { name: "Providers" }).getAttribute("aria-current")
    ).toBe("page");
  });

  it("opens automatically on Usage & cost and marks it current", () => {
    render(sidebarAt(USAGE_ROUTE));
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("true");
    expect(
      screen.getByRole("link", { name: "Usage & cost" }).getAttribute("aria-current")
    ).toBe("page");
  });

  it("highlights Workflows on the workflows routes and Schedules inside All tools", () => {
    const view = render(
      sidebarAt({
        view: "workflows",
        section: "workflows",
        params: {},
        path: "#/workflows",
      })
    );
    expect(
      screen.getByRole("link", { name: "Workflows" }).getAttribute("aria-current")
    ).toBe("page");
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("false");
    view.rerender(
      sidebarAt({
        view: "schedules",
        section: "schedules",
        params: {},
        path: "#/schedules",
      })
    );
    expect(
      screen.getByRole("link", { name: "Workflows" }).getAttribute("aria-current")
    ).toBeNull();
    expect(
      screen.getByRole("link", { name: "Schedules" }).getAttribute("aria-current")
    ).toBe("page");
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("true");
  });

  it("shows the waiting chats badge from the room presence", () => {
    roomsState.rows = [
      room({ name: "a", presence: { state: "waiting", label: "Waiting", since: 0, session_id: "" } }),
      room({ name: "b", presence: { state: "problem", label: "Failure", since: 0, session_id: "" } }),
      room({ name: "c", presence: { state: "waiting", label: "Waiting", since: 0, session_id: "" }, archived_at: 1 }),
      room({ name: "d", presence: { state: "working", label: "Running bash", since: 0, session_id: "" } }),
    ];
    renderSidebar();
    const chats = screen.getByRole("link", { name: "Chats" });
    const badge = chats.querySelector(".ct") as HTMLElement;
    expect(badge.textContent).toBe("2");
    expect(badge.getAttribute("aria-label")).toBe("2 chats need you");
    expect(
      screen.getByRole("link", { name: "Workflows" }).querySelector(".ct")
    ).toBeNull();
  });

  it("shows the Workflows badge for the shared decisions", async () => {
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({
        workflows: [
          workflow({ id: "a" }),
          workflow({ id: "b" }),
          workflow({ id: "c", last_run: run({ waiting_reason: "wait" }) }),
          workflow({ id: "d", waiting: false }),
        ],
        attention: [
          attention({ id: "d1", workflow_id: "a" }),
          attention({ id: "d2", workflow_id: "d", kind: "guardian" }),
          attention({ id: "d3", workflow_id: "a", status: "applied" }),
        ],
      })
    );
    renderSidebar();
    const workflows = screen.getByRole("link", { name: "Workflows" });
    await waitFor(() =>
      expect(workflows.querySelector(".ct")?.textContent).toBe("3")
    );
    expect(workflows.querySelector(".ct")?.getAttribute("aria-label")).toBe(
      "3 workflows need you"
    );
  });

  it("shows the Workflows badge in the collapsed rail", async () => {
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({ workflows: [workflow({ id: "a" })] })
    );
    render(sidebarAt(CHATS, true));
    const workflows = screen.getByRole("link", { name: "Workflows" });
    await waitFor(() =>
      expect(workflows.querySelector(".ct")?.textContent).toBe("1")
    );
  });

  it("keeps Home's decision count equal to the Chats and Workflows badges", async () => {
    roomsState.rows = [
      room({
        name: "a",
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since: 0,
          session_id: "",
        },
      }),
      room({
        name: "b",
        presence: {
          state: "problem",
          label: "Provider failed",
          since: 0,
          session_id: "",
        },
      }),
    ];
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({
        workflows: [workflow({ id: "b" })],
        attention: [attention({ id: "d1", workflow_id: "a" })],
      })
    );

    render(
      <>
        {sidebarAt(CHATS)}
        <HomePage />
      </>
    );

    const homeCount = () =>
      document
        .querySelector("#hm-decisions-title")
        ?.closest(".hm-section-head")
        ?.querySelector(".hm-count")?.textContent;
    const chats = screen.getByRole("link", { name: "Chats" });
    const workflows = screen.getByRole("link", { name: "Workflows" });

    await waitFor(() => expect(homeCount()).toBe("4"));
    expect(Number(homeCount())).toBe(
      Number(chats.querySelector(".ct")?.textContent) +
        Number(workflows.querySelector(".ct")?.textContent)
    );
  });

  it("keeps the knowledge review badge", async () => {
    renderSidebar();
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    const knowledge = screen.getByRole("link", { name: "Knowledge" });
    await waitFor(() => expect(knowledge.querySelector(".ct")?.textContent).toBe("3"));
  });
});

describe("sidebar collapse and logout", () => {
  it("collapses from the header control", () => {
    const onToggle = vi.fn();
    renderSidebar(false, { onToggle });
    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    expect(onToggle).toHaveBeenCalledTimes(1);
  });

  it("expands from the rail and tips the labels when collapsed", () => {
    const onToggle = vi.fn();
    renderSidebar(true, { onToggle });
    const expand = screen.getByRole("button", { name: "Expand sidebar" });
    fireEvent.click(expand);
    expect(onToggle).toHaveBeenCalledTimes(1);
    expect(
      screen.getByRole("link", { name: "Home" }).getAttribute("data-tip")
    ).toBe("Home");
  });

  it("logs out from the owner row", () => {
    const onLogout = vi.fn();
    renderSidebar(false, { onLogout });
    fireEvent.click(screen.getByRole("button", { name: "Log out" }));
    expect(onLogout).toHaveBeenCalledTimes(1);
  });
});

const CHATS: Route = { view: "chats", section: "chats", params: {}, path: "#/chats" };
const USAGE_ROUTE: Route = {
  view: "usage",
  section: "usage",
  params: {},
  path: "#/usage",
};
const PROVIDER_PAGE: Route = {
  view: "router",
  section: "router",
  params: { tab: "providers", provider: "gemini" },
  path: "#/router/providers/gemini",
};
const ROUTER_PAGES = ["Providers", "Combos", "Usage", "Quota", "Router logs", "Endpoint"];

function sidebarAt(route: Route, collapsed = false, onNavigate?: () => void) {
  return (
    <Sidebar
      route={route}
      collapsed={collapsed}
      onToggle={() => {}}
      onLogout={() => {}}
      onNavigate={onNavigate}
      daemon={{ state: "running", title: "Daemon running", meta: "127.0.0.1" }}
    />
  );
}

function treeLabels(): string[] {
  const list = document.getElementById("sidebar-router-tree") as HTMLElement;
  return Array.from(list.querySelectorAll("a")).map(
    (node) => node.getAttribute("aria-label") || ""
  );
}

describe("sidebar router tree", () => {
  it("keeps the Router tree inside All tools", () => {
    renderSidebar();
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    const router = screen.getByRole("link", { name: "Router" });
    expect(router.getAttribute("href")).toBe("#/router/providers");
    expect(treeLabels()).toEqual(ROUTER_PAGES);
  });

  it("is closed by default off the router pages", () => {
    renderSidebar();
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    const chevron = screen.getByRole("button", { name: "Router pages" });
    expect(chevron.getAttribute("aria-expanded")).toBe("false");
    expect(chevron.getAttribute("aria-controls")).toBe("sidebar-router-tree");
    expect((document.getElementById("sidebar-router-tree") as HTMLElement).hidden).toBe(true);
    expect(screen.queryByRole("link", { name: "Providers" })).toBeNull();
  });

  it("opens itself on a router page and marks the current page", () => {
    render(sidebarAt(PROVIDER_PAGE));
    expect(screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")).toBe("true");
    const tree = screen.getByRole("list", { name: "Router pages" });
    expect(within(tree).getAllByRole("link").map((node) => node.getAttribute("aria-label"))).toEqual(ROUTER_PAGES);
    expect(screen.getByRole("link", { name: "Providers" }).getAttribute("aria-current")).toBe("page");
    expect(screen.getByRole("link", { name: "Combos" }).getAttribute("aria-current")).toBeNull();
    expect(screen.getByRole("link", { name: "Router logs" }).getAttribute("href")).toBe("#/router/logs");
    /* The app's own Logs page keeps its item and name. */
    expect(screen.getByRole("link", { name: "Logs" }).getAttribute("href")).toBe("#/logs");
    expect(screen.getByRole("link", { name: "Logs" }).getAttribute("aria-current")).toBeNull();
    /* The parent is an ancestor, not the current page. */
    const parent = screen.getByRole("link", { name: "Router" });
    expect(parent.getAttribute("aria-current")).toBeNull();
    expect(parent.className).toContain("anc");
  });

  it("opens again when the route enters the router", () => {
    const view = render(sidebarAt(CHATS));
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("false");
    view.rerender(sidebarAt({ view: "router", section: "router", params: { tab: "quota" }, path: "#/router/quota" }));
    expect(
      screen.getByRole("button", { name: "All tools" }).getAttribute("aria-expanded")
    ).toBe("true");
    expect(
      screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")
    ).toBe("true");
    expect(screen.getByRole("link", { name: "Quota" }).getAttribute("aria-current")).toBe("page");
  });

  it("toggles from the chevron and remembers the choice", () => {
    const view = render(sidebarAt(CHATS));
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    fireEvent.click(screen.getByRole("button", { name: "Router pages" }));
    expect(screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")).toBe("true");
    expect(window.localStorage.getItem(ROUTER_TREE_KEY)).toBe("open");
    view.unmount();

    render(sidebarAt(CHATS));
    const chevron = screen.getByRole("button", { name: "Router pages" });
    expect(chevron.getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(chevron);
    expect(chevron.getAttribute("aria-expanded")).toBe("false");
    expect(window.localStorage.getItem(ROUTER_TREE_KEY)).toBe("closed");
  });

  it("navigates from the Router label and opens the tree", () => {
    const onNavigate = vi.fn();
    render(sidebarAt(CHATS, false, onNavigate));
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    fireEvent.click(screen.getByRole("link", { name: "Router" }));
    expect(onNavigate).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")).toBe("true");
    /* Only the chevron stores a choice. */
    expect(window.localStorage.getItem(ROUTER_TREE_KEY)).toBeNull();
  });

  it("survives blocked storage", () => {
    const getItem = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    try {
      render(sidebarAt(CHATS));
      fireEvent.click(screen.getByRole("button", { name: "All tools" }));
      const chevron = screen.getByRole("button", { name: "Router pages" });
      fireEvent.click(chevron);
      expect(chevron.getAttribute("aria-expanded")).toBe("true");
    } finally {
      getItem.mockRestore();
      setItem.mockRestore();
    }
  });
});

describe("sidebar All tools flyout (collapsed rail)", () => {
  it("opens a flyout with the tools and router pages", () => {
    render(sidebarAt(CHATS, true));
    expect(screen.queryByRole("link", { name: "Router" })).toBeNull();
    const trigger = screen.getByRole("button", { name: "All tools" });
    expect(trigger.getAttribute("aria-haspopup")).toBe("menu");
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(trigger);
    const menu = screen.getByRole("menu", { name: "All tools" });
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    expect(trigger.getAttribute("aria-controls")).toBe(menu.id);
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map((node) => node.getAttribute("aria-label"))
    ).toEqual([
      "Router",
      ...ROUTER_PAGES,
      "Agents",
      "Knowledge",
      "Skills",
      "Tools & plugins",
      "MCP",
      "Channels",
      "Logs",
      "Schedules",
      "History",
      "Usage & cost",
    ]);
    expect(
      within(menu).getByRole("menuitem", { name: "Schedules" }).getAttribute("href")
    ).toBe("#/schedules");
    expect(
      within(menu).getByRole("menuitem", { name: "Usage & cost" }).getAttribute("href")
    ).toBe("#/usage");
  });

  it("renders an icon before each label, including the router children", () => {
    render(sidebarAt(CHATS, true));
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    const menu = screen.getByRole("menu", { name: "All tools" });
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map((node) => node.getAttribute("aria-label"))).toEqual([
      "Router",
      ...ROUTER_PAGES,
      "Agents",
      "Knowledge",
      "Skills",
      "Tools & plugins",
      "MCP",
      "Channels",
      "Logs",
      "Schedules",
      "History",
      "Usage & cost",
    ]);
    for (const item of items) {
      const icon = item.children[0];
      expect(icon?.tagName.toLowerCase()).toBe("svg");
      expect(icon?.getAttribute("aria-hidden")).toBe("true");
      expect(icon?.getAttribute("width")).toBe("15");
      const label = item.children[1];
      expect(label?.classList.contains("trunc")).toBe(true);
      expect((label?.textContent || "").length).toBeGreaterThan(0);
    }
  });

  it("marks the active router page and closes on Escape", () => {
    render(sidebarAt(PROVIDER_PAGE, true));
    const trigger = screen.getByRole("button", { name: "All tools" });
    fireEvent.click(trigger);
    const menu = screen.getByRole("menu", { name: "All tools" });
    expect(
      within(menu).getByRole("menuitem", { name: "Providers" }).getAttribute("aria-current")
    ).toBe("page");
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("navigates from a tool and closes the flyout", () => {
    const onNavigate = vi.fn();
    render(sidebarAt(CHATS, true, onNavigate));
    fireEvent.click(screen.getByRole("button", { name: "All tools" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Usage & cost" }));
    expect(onNavigate).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

describe("sidebar All tools group in the mobile drawer", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function stubNarrow() {
    vi.stubGlobal(
      "matchMedia",
      (query: string) =>
        ({
          matches: query === "(max-width: 900px)",
          media: query,
          addEventListener: () => {},
          removeEventListener: () => {},
        }) as unknown as MediaQueryList
    );
  }

  it("keeps the inline group and router tree when the desktop rail is collapsed", () => {
    stubNarrow();
    render(sidebarAt(PROVIDER_PAGE, true));
    expect(screen.getByRole("button", { name: "All tools" }).getAttribute("aria-haspopup")).toBeNull();
    expect(screen.getByRole("link", { name: "Router" }).getAttribute("aria-haspopup")).toBeNull();
    expect(screen.getByRole("button", { name: "Router pages" }).getAttribute("aria-expanded")).toBe("true");
    expect(treeLabels()).toEqual(ROUTER_PAGES);
  });

  it("expands All tools from the drawer", () => {
    stubNarrow();
    render(sidebarAt(CHATS, true));
    const toggle = screen.getByRole("button", { name: "All tools" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("link", { name: "Schedules" }).getAttribute("href")).toBe("#/schedules");
    expect(screen.getByRole("link", { name: "History" }).getAttribute("href")).toBe("#/sessions");
  });

  it("keeps the Workflows badge in the phone drawer", async () => {
    stubNarrow();
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({ workflows: [workflow({ id: "a" })] })
    );
    render(sidebarAt(CHATS, true));
    const workflows = screen.getByRole("link", { name: "Workflows" });
    await waitFor(() =>
      expect(workflows.querySelector(".ct")?.textContent).toBe("1")
    );
  });
});

describe("Workbench folds the sidebar to the rail (Workbench UX r2)", () => {
  it("shows the rail on the Workbench at desktop widths without the saved preference", () => {
    expect(autoRail("workbench", false)).toBe(true);
    /* Spec 96: Knowledge has its own files panel and folds it as well. */
    expect(autoRail("knowledge", false)).toBe(true);
    expect(autoRail("knowledge", true)).toBe(false);
    expect(effectiveCollapsed(false, "workbench", false, null)).toBe(true);
    expect(effectiveCollapsed(true, "workbench", false, null)).toBe(true);
  });

  it("lets the Workbench toggle expand it for the visit", () => {
    expect(effectiveCollapsed(false, "workbench", false, false)).toBe(false);
    expect(effectiveCollapsed(true, "workbench", false, false)).toBe(false);
  });

  it("follows the saved preference elsewhere and on phone widths", () => {
    expect(autoRail("chats", false)).toBe(false);
    expect(autoRail("workbench", true)).toBe(false);
    expect(effectiveCollapsed(false, "chats", false, true)).toBe(false);
    expect(effectiveCollapsed(true, "chats", false, false)).toBe(true);
    expect(effectiveCollapsed(false, "workbench", true, null)).toBe(false);
  });
});
