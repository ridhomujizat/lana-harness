import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listTasks: vi.fn(),
  listTaskEvents: vi.fn(),
  getOrchestrationSettings: vi.fn(),
}));

import { ApiError } from "../api/client";
import {
  getOrchestrationSettings,
  listTaskEvents,
  listTasks,
  normalizeSettings,
  normalizeTask,
} from "../api/orchestration";
import type { OrchestrationProfile, Task, TaskScope } from "../api/orchestration";
import { AgentMark } from "./task-parts";
import { InlineTaskCard } from "./task-card";
import { TaskDetail } from "./task-detail";
import { useTaskFeed } from "./task-feed";
import {
  clearScopeProfiles,
  scopeProfile,
  setScopeProfiles,
  TaskScopeProvider,
} from "./task-profiles";

const SCOPE: TaskScope = { kind: "project", id: "postmen" };
const OTHER: TaskScope = { kind: "project", id: "other" };

const LUNA: OrchestrationProfile = {
  id: "luna-high",
  name: "GPT-6 Luna High",
  executor: "codex",
  agent_name: "",
};

function task(id = "t1", title = "Ship", assignee = "luna-high"): Task {
  return normalizeTask({
    id,
    key: "T-1",
    title,
    state: "running",
    revision: 1,
    coordinator: "claude-code",
    plan: {
      nodes: [{ id: "n1", title: "Write code", state: "running", assignee, depends_on: [] }],
      edges: [],
    },
    allowed_actions: [],
    progress: { completed: 0, total: 1 },
  });
}

function Harness({ scope, view }: { scope: TaskScope; view: "card" | "graph" }) {
  const feed = useTaskFeed(scope);
  const shown = feed.tasks[0];
  if (!shown) return null;
  return view === "card" ? (
    <InlineTaskCard feed={feed} task={shown} onViewGraph={() => {}} />
  ) : (
    <TaskDetail feed={feed} task={shown} tab="graph" onTab={() => {}} />
  );
}

beforeEach(() => {
  vi.mocked(listTasks).mockReset();
  vi.mocked(listTaskEvents).mockReset();
  vi.mocked(getOrchestrationSettings).mockReset();
  clearScopeProfiles(SCOPE);
  clearScopeProfiles(OTHER);
  vi.mocked(listTasks).mockResolvedValue({ tasks: [task()], cursor: 1 });
  vi.mocked(listTaskEvents).mockResolvedValue({ events: [], cursor: 1 });
  vi.mocked(getOrchestrationSettings).mockResolvedValue(
    normalizeSettings({ revision: 1, coordinator: "claude-code", profiles: [LUNA] })
  );
});

describe("saved profile lookup", () => {
  it("keeps the same profile ID apart per scope", () => {
    setScopeProfiles(SCOPE, [LUNA]);
    setScopeProfiles(OTHER, [
      { id: "luna-high", name: "Other Luna", executor: "claude-code", agent_name: "" },
    ]);
    expect(scopeProfile(SCOPE, "luna-high")?.name).toBe("GPT-6 Luna High");
    expect(scopeProfile(OTHER, "luna-high")?.name).toBe("Other Luna");
    expect(scopeProfile(SCOPE, "unknown")).toBeUndefined();
  });

  it("shows each scope its own saved profile name", async () => {
    vi.mocked(listTasks).mockImplementation((scope) => {
      const id = scope.kind === "project" ? scope.id : scope.spaceId;
      return Promise.resolve({
        tasks: [task(id, id === "postmen" ? "Alpha task" : "Beta task")],
        cursor: 1,
      });
    });
    vi.mocked(getOrchestrationSettings).mockImplementation((scope) => {
      const id = scope.kind === "project" ? scope.id : scope.spaceId;
      return Promise.resolve(
        normalizeSettings({
          revision: 1,
          profiles: [
            id === "postmen"
              ? LUNA
              : { id: "luna-high", name: "Beta Luna", executor: "claude-code", agent_name: "" },
          ],
        })
      );
    });
    render(
      <>
        <Harness scope={SCOPE} view="card" />
        <Harness scope={OTHER} view="card" />
      </>
    );
    const alpha = await screen.findByRole("region", { name: "Lana task: Alpha task" });
    const beta = await screen.findByRole("region", { name: "Lana task: Beta task" });
    await within(alpha).findByText("GPT-6 Luna High");
    await within(beta).findByText("Beta Luna");
    expect(within(alpha).queryByText("Beta Luna")).toBeNull();
    expect(within(beta).queryByText("GPT-6 Luna High")).toBeNull();
  });
});

describe("saved profile in a task", () => {
  it("shows the profile name and the Codex logo in the graph", async () => {
    render(<Harness scope={SCOPE} view="graph" />);
    const graph = await screen.findByRole("group", { name: "Graph of Ship" });
    await within(graph).findByText("GPT-6 Luna High");
    expect(graph.querySelector('[data-agent="codex"]')).not.toBeNull();
    expect(graph.textContent).not.toContain("luna-high");
  });

  it("shows the profile name and the Codex logo in the card", async () => {
    render(<Harness scope={SCOPE} view="card" />);
    const card = await screen.findByRole("region", { name: "Lana task: Ship" });
    await within(card).findByText("GPT-6 Luna High");
    expect(card.querySelector('[data-agent="codex"]')).not.toBeNull();
    expect(card.textContent).not.toContain("luna-high");
  });

  it("shows the agent avatar for a native Lana profile", () => {
    setScopeProfiles(SCOPE, [
      { id: "luna-lead", name: "Luna Lead", executor: "lana", agent_name: "rina" },
    ]);
    const { container } = render(
      <TaskScopeProvider scope={SCOPE}>
        <AgentMark name="luna-lead" />
      </TaskScopeProvider>
    );
    expect(container.querySelector(".tk-agent.is-avatar")).not.toBeNull();
    expect(container.querySelector("[data-agent]")).toBeNull();
    expect(container.querySelector("img")?.getAttribute("src")).toContain("rina");
  });
});

describe("failed settings request", () => {
  it("leaves the task visible and shows the raw profile ID", async () => {
    vi.mocked(getOrchestrationSettings).mockRejectedValue(
      new ApiError(500, "internal_error", "No settings")
    );
    render(<Harness scope={SCOPE} view="card" />);
    const card = await screen.findByRole("region", { name: "Lana task: Ship" });
    expect(within(card).getByText("Write code")).toBeTruthy();
    expect(within(card).getByText("luna-high")).toBeTruthy();
    expect(card.querySelector('[data-agent="codex"]')).toBeNull();
  });
});
