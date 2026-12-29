import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { getUsage, normalizeUsage } from "../api/usage";
import type { Usage } from "../api/usage";
import { listWorkflows } from "../api/workflows";
import type { Attention, WorkflowList, WorkflowSummary } from "../api/workflows";
import type { RoomRow } from "../api/rooms";

/* Home is the decision feed (plan step 4). The rooms store, the workflows
   list and the month's usage estimate are mocked so the waiting items, the
   working list, the empty state and the usage line can be observed. */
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

let roomsState: {
  rows: RoomRow[];
  byName: Record<string, RoomRow>;
  connected: boolean;
  loading: boolean;
} = { rows: [], byName: {}, connected: true, loading: false };

vi.mock("./presence", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./presence")>();
  return { ...actual, useRooms: () => roomsState };
});

import { HomePage } from "./home";

function room(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Finance",
    color: "success",
    members: [],
    lead: "",
    presence: { state: "online", label: "Active 2 min ago", since: 0, session_id: "s1" },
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

function attention(overrides: Partial<Attention> = {}): Attention {
  return {
    id: "ap1",
    workflow_id: "pr-review-gate",
    run_id: "r1",
    run_number: 1,
    node_id: "",
    node_name: "",
    item_index: -1,
    kind: "tool_approval",
    action: "ask",
    reason: "researcher wants bash: ls",
    persistent: false,
    confidence: 0,
    tokens: 0,
    status: "pending",
    choice: "",
    created_at: Date.now() - 2 * 60000,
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

function setRooms(rows: RoomRow[]): void {
  const byName: Record<string, RoomRow> = {};
  for (const row of rows) {
    byName[row.name] = row;
  }
  roomsState = { rows, byName, connected: true, loading: false };
}

function makeUsage(cost: number): Usage {
  return normalizeUsage({ totals: { cost_usd: cost } as Usage["totals"] });
}

beforeEach(() => {
  roomsState = { rows: [], byName: {}, connected: true, loading: false };
  vi.mocked(listWorkflows).mockResolvedValue(workflowList());
  vi.mocked(getUsage).mockResolvedValue(makeUsage(12.34));
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("Home feed (plan step 4)", () => {
  it("lists waiting chats and a waiting workflow as decision items with Review links", async () => {
    const since = new Date(2026, 11, 21, 9, 5).getTime();
    setRooms([
      room({
        name: "researcher",
        display_name: "Research Assistant",
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since,
          session_id: "s_r",
        },
      }),
      room({
        name: "dana",
        presence: {
          state: "waiting",
          label: "Waiting for your approval: bash",
          since,
          session_id: "s_d",
        },
      }),
    ]);
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({
        workflows: [workflow()],
        attention: [
          attention({
            kind: "tool_approval",
            tool: "bash",
            argument: "./scripts/deploy.sh staging",
            expires_at: Date.now() + 2 * 3600000,
          }),
        ],
      })
    );

    render(<HomePage />);

    await waitFor(() =>
      expect(screen.getAllByRole("link", { name: "Review →" })).toHaveLength(3)
    );
    const links = screen.getAllByRole("link", { name: "Review →" });
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      "#/chats/researcher",
      "#/chats/dana",
      "#/workflows/pr-review-gate",
    ]);
    expect(screen.getAllByText("Research Assistant")).not.toHaveLength(0);
    expect(screen.getAllByText("· Chats")).toHaveLength(2);
    expect(screen.getByText("· Workflows")).toBeTruthy();
    expect(screen.getByText("Has a question for you")).toBeTruthy();
    expect(screen.getAllByText("Needs permission to run a command")).toHaveLength(2);
    expect(screen.queryByText(/scripts\/deploy\.sh/)).toBeNull();
    expect(screen.getByText("closes in 2 h")).toBeTruthy();
    expect(screen.getAllByText("Waiting since 09:05")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: /Deny|Allow/i })).toBeNull();
    expect(screen.getByText("3 things need your decision.")).toBeTruthy();
  });

  it("links a waiting agent in a project to its project session", async () => {
    setRooms([
      room({
        name: "dana",
        presence: {
          state: "waiting",
          label: "Waiting for your answer",
          since: Date.now(),
          session_id: "s_proj",
          project: "postmen",
        },
      }),
    ]);

    render(<HomePage />);

    const link = await screen.findByRole("link", { name: "Review →" });
    expect(link.getAttribute("href")).toBe(
      "#/projects/postmen/chats/dana?session=s_proj"
    );
  });

  it("renders the working list, recent results and the month's usage estimate", async () => {
    const now = Date.now();
    setRooms([
      room({
        name: "cody",
        display_name: "Cody",
        presence: {
          state: "working",
          label: "Running bash",
          since: now - 45 * 60000,
          session_id: "s_c",
        },
        last_message: {
          role: "assistant",
          agent: "cody",
          preview: "All tests green.",
          at: now - 5 * 60000,
          session_id: "s_c",
          channel: "web",
        },
      }),
    ]);

    render(<HomePage />);

    expect(await screen.findByText("Running bash")).toBeTruthy();
    expect(screen.getAllByText("Cody").length).toBeGreaterThan(0);
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByText("45 min")).toBeTruthy();
    expect(screen.getByText("All tests green.")).toBeTruthy();
    expect(screen.getByText("Recent results")).toBeTruthy();
    expect(screen.getByRole("link", { name: "All results" }).getAttribute("href")).toBe(
      "#/chats"
    );
    expect(
      await screen.findByText("This month: about $12.34 in API use (estimate).")
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Usage & cost" }).getAttribute("href")
    ).toBe("#/usage");
    expect(screen.getByText("1 is running.")).toBeTruthy();
  });

  it("shows only the greeting and caught-up line when nothing needs the owner", async () => {
    const { container } = render(<HomePage />);

    expect(await screen.findByText("You're all caught up.")).toBeTruthy();
    expect(screen.getByRole("heading", { level: 1 }).textContent).toMatch(
      /^Good (morning|afternoon|evening)$/
    );
    expect(screen.queryByRole("link", { name: "Review →" })).toBeNull();
    expect(screen.queryByText("Needs your decision")).toBeNull();
    expect(screen.queryByText("Working now")).toBeNull();
    expect(screen.queryByText("Recent results")).toBeNull();
    expect(screen.queryByText(/This month:/)).toBeNull();
    expect(container.querySelectorAll(".hm-decision, .hm-working, .hm-result")).toHaveLength(0);
  });

  it("shows plain words for a write_file approval instead of the raw label", async () => {
    setRooms([
      room({
        name: "dana",
        presence: {
          state: "waiting",
          label: "Waiting for your approval: write_file",
          since: Date.now(),
          session_id: "s_d",
        },
      }),
    ]);

    render(<HomePage />);

    expect(await screen.findByText("Needs permission to change a file")).toBeTruthy();
    expect(screen.queryByText(/write_file/)).toBeNull();
  });

  it("labels a waiting workflow run as a plain decision", async () => {
    vi.mocked(listWorkflows).mockResolvedValue(
      workflowList({
        workflows: [workflow({ id: "nightly", name: "Nightly report" })],
      })
    );

    render(<HomePage />);

    expect(await screen.findByText("Needs your OK to continue")).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Review →" }).getAttribute("href")
    ).toBe("#/workflows/nightly");
  });

  it("hides the usage line when the usage API fails", async () => {
    vi.mocked(getUsage).mockRejectedValue(new Error("boom"));
    setRooms([
      room({
        name: "cody",
        presence: {
          state: "working",
          label: "Running bash",
          since: Date.now() - 5 * 60000,
          session_id: "s_c",
        },
      }),
    ]);

    render(<HomePage />);

    expect(await screen.findByText("Running bash")).toBeTruthy();
    await waitFor(() => expect(getUsage).toHaveBeenCalled());
    expect(screen.queryByText(/This month:/)).toBeNull();
    expect(screen.queryByRole("link", { name: "Usage & cost" })).toBeNull();
  });
});
