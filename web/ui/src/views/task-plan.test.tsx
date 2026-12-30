import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  previewTaskAction: vi.fn(),
  listChoices: vi.fn(async () => []),
  getTask: vi.fn(),
}));

import { ApiError } from "../api/client";
import { getTask, listChoices, normalizeTask, previewTaskAction } from "../api/orchestration";
import type { Impact, PlanImpact, ProfileChoice, Task, TaskEvent } from "../api/orchestration";
import { eventView } from "./task-model";
import { NewTaskDialog } from "./task-new";
import { TaskSettings } from "./task-settings";
import { TaskDetail } from "./task-detail";
import { AttemptFacts } from "./task-step-facts";
import type { TaskDetailProps, TaskTab } from "./task-detail";
import type { TaskFeed } from "./task-feed";

const NONE: PlanImpact = { added: [], changed: [], removed: [], dependencies: [], stopped: [], rechecked: [], checks: [], kept: [], needs_owner: [] };

function impact(plan: Partial<PlanImpact> = {}, id = "p1"): Impact {
  return { preview_id: id, summary: "", consequences: [], blockers: [], permissions: [], tasks: [], removed_stages: [], plan: { ...NONE, ...plan } };
}

const step = (id: string, title: string, depends_on: string[] = [], state = "pending", more: object = {}) => ({
  id, title, goal: "Do " + title, state, assignee: "lana-rina", depends_on, ...more,
});

const NODES = [
  step("schema", "Schema", [], "passed"),
  step("api", "API", ["schema"], "running", { activity: "go test ./..." }),
  step("ui", "Screen", ["schema"], "failed"),
  step("docs", "Docs", ["api", "ui"]),
];

function task(over: Record<string, unknown> = {}): Task {
  return normalizeTask({
    id: "t1", key: "PM-1", title: "Export CSV", brief: "Add a CSV export", state: "running", stage_id: "in_progress",
    revision: 4, plan_revision: 3, coordinator: "lana", plan: { revision: 3, nodes: NODES },
    attempts: [
      { id: "at1", node_id: "api", sequence: 1, state: "running", agent: "lana-rina", progress: { done: 3, total: 8, unit: "files" } },
      { id: "at2", node_id: "ui", sequence: 1, state: "failed", agent: "lana-rina", error_code: "output_missing", error: "No screen.tsx in the folder" },
    ],
    allowed_actions: ["edit_plan", "restore_plan", "revise_plan", "retry", "skip", "stop_attempt", "pause", "set_priority", "set_strategy", "cancel"],
    ...over,
  });
}

function large(over: (i: number) => object = () => ({})): object[] {
  return Array.from({ length: 100 }, (_, i) =>
    step("n" + i, "Step " + i, i % 20 ? ["n" + (i - 1)] : [], i < 20 ? "passed" : "pending", { group: "Part " + Math.floor(i / 20), ...over(i) })
  );
}

function feedOf(list: Task[], kind: "project" | "workbench" = "project"): TaskFeed {
  return {
    scope: kind === "project" ? { kind, id: "pm" } : { kind, spaceId: "sp" },
    status: "ready", error: "", stale: false, tasks: list, events: [],
    refresh: vi.fn(), create: vi.fn((input) => Promise.resolve({ ...list[0]!, ...input } as Task)),
    act: vi.fn((t: Task) => Promise.resolve(t)),
    decide: vi.fn((t: Task) => Promise.resolve(t)),
  };
}

function Detail(props: Omit<TaskDetailProps, "tab" | "onTab"> & { start?: TaskTab }) {
  const [tab, setTab] = useState<TaskTab>(props.start ?? "graph");
  return <TaskDetail {...props} tab={tab} onTab={setTab} />;
}

function show(t: Task, start?: TaskTab, more: Partial<TaskDetailProps> = {}) {
  const feed = feedOf([t]);
  const view = render(<Detail feed={feed} task={t} start={start} {...more} />);
  const update = (next: Task) => view.rerender(<Detail feed={{ ...feed, tasks: [next] }} task={next} start={start} {...more} />);
  return { feed, update, ...view };
}

const graph = () => screen.getByRole("group", { name: "Graph of Export CSV" });
const inGraph = (name: RegExp) => within(graph()).getByRole("button", { name });
const openStep = (name: RegExp) => fireEvent.click(inGraph(name));
const pick = (menuitem: string) => {
  fireEvent.click(screen.getByRole("button", { name: "Change step" }));
  fireEvent.click(screen.getByRole("menuitem", { name: menuitem }));
};

const agent = (profile_id: string, name: string, available = true): ProfileChoice => ({
  profile_id, name, kind: "agent", executor: "native", roles: [], models: [], accounts: [], auto_account: false, available, reason: "",
});
const AGENTS = [agent("lana-rina", "Rina"), agent("lana-budi", "Budi"), agent("lana-off", "Off", false)];

afterEach(() => vi.unstubAllGlobals());

beforeEach(() => {
  window.localStorage.clear();
  vi.mocked(previewTaskAction).mockReset().mockResolvedValue(impact({ changed: [{ id: "api", title: "API", note: "" }] }));
  vi.mocked(getTask).mockReset().mockImplementation(async () => task());
  vi.mocked(listChoices).mockReset().mockResolvedValue(AGENTS);
});

describe("Project task graph", () => {
  it("shows measured progress, live activity and why a step failed", () => {
    show(task());
    expect(inGraph(/API/).textContent).toContain("3 of 8 files · go test ./...");
    expect(inGraph(/Screen/).textContent).toContain("A result it named was not there");
    expect(graph().textContent).not.toMatch(/\d+ ?%.*files/);
    const finished = inGraph(/Schema/);
    expect(within(finished).getByText("Done").classList.contains("tk-badge")).toBe(true);
    expect(finished.querySelector(".tk-node-line")?.textContent).toBe("Finished");
    expect(finished.querySelector(".tk-node-who")?.textContent).toBeTruthy();
  });

  it("marks what the open step needs and what waits for it", () => {
    show(task());
    act(() => inGraph(/API/).focus());
    expect(inGraph(/Schema/).className).toContain("is-before");
    expect(inGraph(/Docs.*Waits for the selected step/).className).toContain("is-after");
    expect(inGraph(/Screen/).className).not.toMatch(/is-(before|after)/);
    openStep(/Docs/);
    expect(screen.getByRole("heading", { name: "Docs" })).toBeTruthy();
    const before = screen.getByRole("region", { name: "Starts after" });
    fireEvent.click(within(before).getByRole("button", { name: /^Starts after/ }));
    expect(before.textContent).toContain("Screen");
  });

  it("goes to the running step, and asks which one when several run", () => {
    const { update } = show(task());
    fireEvent.click(screen.getByRole("button", { name: "Focus active step" }));
    expect((document.activeElement as HTMLElement).dataset.node).toBe("api");
    update(task({ plan: { revision: 3, nodes: NODES.map((n) => (n.id === "ui" ? { ...n, state: "running" } : n)) } }));
    fireEvent.click(screen.getByRole("button", { name: "Focus active step" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Screen/ }));
    expect((document.activeElement as HTMLElement).dataset.node).toBe("ui");
  });

  it("starts a large plan with closed groups and opens one on demand", () => {
    show(task({ plan: { revision: 1, nodes: large((i) => (i === 45 ? { state: "failed" } : {})) }, attempts: [] }));
    expect(graph().querySelectorAll("[data-node]")).toHaveLength(6);
    expect(inGraph(/Part 2/).textContent).toContain("Failed: Step 45");
    expect(inGraph(/Part 0/).textContent).toContain("20 steps");
    expect(within(inGraph(/Part 0/)).getByText("Done")).toBeTruthy();
    expect(screen.getByText("20 of 100 steps")).toBeTruthy();
    openStep(/Part 2/);
    expect(graph().querySelectorAll("[data-node]")).toHaveLength(25);
    expect((document.activeElement as HTMLElement).dataset.node).toBe("n45");
    fireEvent.click(screen.getByRole("button", { name: "Groups" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Expand all groups" }));
    expect(graph().querySelectorAll("[data-node]")).toHaveLength(101);
  });

  it("has the same groups in the step list", () => {
    show(task({ plan: { revision: 1, nodes: large() }, attempts: [] }));
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    const list = () => within(screen.getByRole("list", { name: "Steps of Export CSV" }));
    expect(list().getAllByRole("button")).toHaveLength(6);
    fireEvent.click(list().getByRole("button", { name: /Part 1/ }));
    expect(list().getAllByRole("button")).toHaveLength(26);
  });

  it("keeps the zoom and the focused step on a live update", () => {
    const { update } = show(task());
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    const zoom = () => graph().querySelector<HTMLElement>(".tk-graph-canvas")!.style.transform;
    const before = zoom();
    act(() => inGraph(/API/).focus());
    update(task({ revision: 5, plan: { revision: 3, nodes: NODES.map((n) => (n.id === "api" ? { ...n, state: "passed" } : n)) } }));
    expect(zoom()).toBe(before);
    expect((document.activeElement as HTMLElement).dataset.node).toBe("api");
  });

  it("goes to the step before an open one that left the plan, and says why", () => {
    const { update } = show(task());
    openStep(/Docs/);
    update(task({ revision: 5, plan: { revision: 4, nodes: NODES.filter((n) => n.id !== "docs") } }));
    expect(screen.getByText("“Docs” is no longer in the plan. This is “API”, the step before it.")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "API" })).toBeTruthy();
  });

  it("leaves a Workbench task as it was", () => {
    const t = task();
    render(<Detail feed={feedOf([t], "workbench")} task={t} />);
    expect(screen.queryByRole("button", { name: "Focus active step" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Normal priority" })).toBeNull();
    openStep(/API/);
    expect(screen.queryByRole("button", { name: "Change step" })).toBeNull();
  });
});

describe("Plan changes", () => {
  it("previews, shows the impact and applies with the preview", async () => {
    vi.mocked(previewTaskAction).mockResolvedValue(
      impact({ added: [{ id: "n", title: "Tests", note: "" }], kept: [{ id: "schema", title: "Schema", note: "" }, { id: "api", title: "API", note: "" }] })
    );
    const { feed } = show(task());
    openStep(/API/);
    pick("Add a parallel step");
    fireEvent.change(screen.getByRole("textbox", { name: "Name of the step" }), { target: { value: "Tests" } });
    fireEvent.change(screen.getByRole("textbox", { name: "What should it do?" }), { target: { value: "Write tests" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview change" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("New steps");
    expect(within(dialog).getByRole("button", { name: "2 steps stay as they are" })).toBeTruthy();
    expect(feed.act).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Apply change" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledTimes(1));
    expect(vi.mocked(feed.act).mock.calls[0]![1]).toMatchObject({
      action: "edit_plan", preview_id: "p1",
      edits: [{ op: "add_parallel", node_id: "api", step: { title: "Tests", goal: "Write tests" } }],
    });
  });

  it("changes nothing on Cancel", async () => {
    const { feed } = show(task());
    openStep(/API/);
    pick("Remove step");
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Steps that change");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(feed.act).not.toHaveBeenCalled();
  });

  it("previews again when the plan changed in the meantime", async () => {
    const { feed, update } = show(task());
    vi.mocked(feed.act).mockRejectedValueOnce(new ApiError(409, "preview_mismatch", "The preview is old"));
    openStep(/API/);
    pick("Remove step");
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Steps that change");
    vi.mocked(previewTaskAction).mockResolvedValue(impact({ removed: [{ id: "api", title: "API", note: "" }] }, "p2"));
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove step" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledTimes(1));
    update(task({ revision: 5 }));
    await within(screen.getByRole("dialog")).findByText("Steps that go away");
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove step" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledTimes(2));
    expect(vi.mocked(feed.act).mock.calls[1]![1]).toMatchObject({ preview_id: "p2" });
  });

  it("asks back on an unclear request, changes nothing and keeps the text", async () => {
    vi.mocked(previewTaskAction).mockRejectedValue(
      new ApiError(422, "edit_unclear", "unclear", [{ question: "Which step should go: API or Screen?" }])
    );
    const { feed } = show(task());
    openStep(/API/);
    const box = screen.getByRole("textbox", { name: "Change to the plan" });
    fireEvent.change(box, { target: { value: "Remove it" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview the change" }));
    expect(await screen.findByText("Which step should go: API or Screen?")).toBeTruthy();
    expect(vi.mocked(previewTaskAction).mock.calls[0]![2]).toMatchObject({ action: "revise_plan", message: "Remove it", node_id: "api" });
    fireEvent.click(within(screen.getByRole("dialog")).getAllByRole("button", { name: "Close" }).at(-1)!);
    expect(feed.act).not.toHaveBeenCalled();
    expect((box as HTMLTextAreaElement).value).toBe("Remove it");
  });

  it("sends only the changed dependencies, without steps that would make a circle", async () => {
    show(task());
    openStep(/Screen/);
    pick("Change what it waits for");
    const group = within(screen.getByRole("group", { name: "Steps it waits for" }));
    expect(group.getAllByRole("checkbox")).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Preview change" })).toHaveProperty("disabled", true);
    fireEvent.click(group.getByRole("checkbox", { name: "API" }));
    fireEvent.click(screen.getByRole("button", { name: "Preview change" }));
    await waitFor(() => expect(previewTaskAction).toHaveBeenCalled());
    expect(vi.mocked(previewTaskAction).mock.calls[0]![2]).toMatchObject({ edits: [{ op: "set_dependencies", node_id: "ui", depends_on: ["schema", "api"] }] });
  });

  it("retries with guidance", async () => {
    const { feed } = show(task());
    openStep(/Screen/);
    fireEvent.click(screen.getByRole("button", { name: "Retry step" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Guidance for the next try of Screen" }), { target: { value: "Use the table" } });
    fireEvent.click(screen.getByRole("button", { name: "Retry with guidance" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalled());
    expect(vi.mocked(feed.act).mock.calls[0]![1]).toMatchObject({ action: "retry", node_id: "ui", message: "Use the table" });
  });

  it("loads the history that the task list leaves out, and restores an earlier plan through the same preview", async () => {
    vi.mocked(getTask).mockResolvedValue(
      task({ plan_history: [
        { revision: 2, actor: "owner", summary: "Added Docs", at: "2026-12-01T00:00:00Z" },
        { revision: 3, actor: "lead", summary: "Moved API", reason: "The schema was late", at: "2026-12-02T00:00:00Z" },
      ] })
    );
    show(task(), "overview");
    const history = within(await screen.findByRole("region", { name: "Plan history" }));
    fireEvent.click(history.getByRole("button", { name: /^Plan history/ }));
    expect(history.getByText("The schema was late")).toBeTruthy();
    expect(history.queryByRole("button", { name: "Restore version 3" })).toBeNull();
    fireEvent.click(history.getByRole("button", { name: "Restore version 2" }));
    await waitFor(() => expect(previewTaskAction).toHaveBeenCalled());
    expect(vi.mocked(previewTaskAction).mock.calls[0]![2]).toMatchObject({ action: "restore_plan", plan_revision: 2 });
  });
});

describe("Task controls", () => {
  it("pauses, says what it waits for, and resumes", async () => {
    const { feed, update } = show(task());
    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(expect.anything(), { action: "pause" }));
    update(task({ pause: { state: "pausing" }, allowed_actions: ["resume"] }));
    expect(screen.getByText("Pausing. Waiting for 1 step to confirm.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Pause" })).toBeNull();
    expect(screen.getByRole("button", { name: "Resume" })).toBeTruthy();
  });

  it("changes the priority", async () => {
    const { feed } = show(task());
    fireEvent.click(screen.getByRole("button", { name: "Normal priority" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /High/ }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(expect.anything(), { action: "set_priority", priority: "high" }));
  });

  it("opens the new task of a follow-up", async () => {
    const onOpenTask = vi.fn();
    const done = task({ state: "done", allowed_actions: ["follow_up", "reopen", "keep_workspace"], outcome: "The export works." });
    const { feed } = show(done, "overview", { onOpenTask });
    vi.mocked(feed.act).mockResolvedValue({ ...done, id: "t2" });
    const report = within(screen.getByRole("region", { name: "Final report" }));
    expect(report.getByText("The export works.")).toBeTruthy();
    expect(report.queryByRole("button", { name: "View proof" })).toBeNull();
    fireEvent.click(report.getByRole("button", { name: "Follow up" }));
    fireEvent.change(screen.getByRole("textbox", { name: "What should happen next?" }), { target: { value: "Add XLSX" } });
    fireEvent.click(screen.getByRole("button", { name: "Start follow-up" }));
    await waitFor(() => expect(onOpenTask).toHaveBeenCalledWith("t2"));
    expect(feed.act).toHaveBeenCalledWith(expect.anything(), { action: "follow_up", message: "Add XLSX" });
  });

  it("creates a task with the chosen strategy, and sends no default", async () => {
    const feed = feedOf([task()]);
    render(<NewTaskDialog feed={feed} onClose={() => {}} onCreated={() => {}} />);
    fireEvent.change(screen.getByRole("textbox", { name: "What do you want done?" }), { target: { value: "Export" } });
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() => expect(feed.create).toHaveBeenCalled());
    const sent = vi.mocked(feed.create).mock.calls[0]![0];
    expect(sent).not.toHaveProperty("strategy");
    expect(sent).not.toHaveProperty("priority");
  });
});

describe("Token limit", () => {
  const settings = (max_tokens: number | null, kind: "project" | "workbench") => {
    const sent: Record<string, unknown>[] = [];
    vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PATCH") sent.push(JSON.parse(String(init.body)) as Record<string, unknown>);
      const limits = { max_tokens, max_scope_concurrent: 1, max_device_concurrent: 1, cpu_high_watermark: 0.8, cpu_low_watermark: 0.6, min_avail_ram_mb: 1, resume_avail_ram_mb: 1, default_retry_limit: 1, max_handoffs: 1 };
      return new Response(JSON.stringify({ revision: 2, autonomy: "auto", limits, git: {}, profiles: [], triggers: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
    }));
    render(<TaskSettings scope={kind === "project" ? { kind, id: "p" } : { kind, spaceId: "sp" }} onBack={() => {}} />);
    return sent;
  };

  it("is gone from a Project, except to clear an old one", async () => {
    const sent = settings(200000, "project");
    expect(await screen.findByText("Token limit for one task: 200,000")).toBeTruthy();
    expect(screen.queryByRole("spinbutton", { name: /Token limit/ })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Clear limit" }));
    fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((sent[0]!.limits as Record<string, unknown>).max_tokens).toBeNull();
  });

  it("does not show for a Project without one, and stays in the Workbench", async () => {
    settings(null, "project");
    await screen.findByRole("heading", { name: "Limits" });
    expect(screen.queryByText(/Token limit/)).toBeNull();
    settings(null, "workbench");
    expect(await screen.findByRole("spinbutton", { name: /Token limit/ })).toBeTruthy();
  });
});

describe("Links between tasks", () => {
  it("leads from a follow-up to its task and back", () => {
    const first = task({ state: "done" });
    const next = normalizeTask({ id: "t2", key: "PM-2", title: "Add XLSX", state: "running", follow_up_of: "t1" });
    const onOpenTask = vi.fn();
    const feed = feedOf([first, next]);
    const view = render(<Detail feed={feed} task={next} start="overview" onOpenTask={onOpenTask} />);
    expect(screen.getByText(/Follow-up of/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    expect(onOpenTask).toHaveBeenCalledWith("t1");
    view.unmount();
    render(<Detail feed={feed} task={first} start="overview" onOpenTask={onOpenTask} />);
    fireEvent.click(within(screen.getByRole("region", { name: "Follow-ups" })).getByRole("button", { name: /Add XLSX/ }));
    expect(onOpenTask).toHaveBeenLastCalledWith("t2");
  });
});

describe("Activity", () => {
  it("has words for the new events", () => {
    const said = (type: string) => eventView({ type, message: "", detail: "", node_id: "" } as TaskEvent, task()).title;
    for (const type of [
      "node.reused", "input.rejected", "input.replaced", "plan.revised", "artifact.restored", "attempt.fallback", "task.paused", "task.pausing",
      "task.resumed", "task.priority_changed", "task.strategy_changed", "task.keep_workspace", "task.cleanup_partial", "task.cleaned", "attempt.recovered", "step.strategy_changed",
      "stage.assigned", "knowledge.saved", "knowledge.not_saved",
    ]) {
      expect(said(type), type).toBeTruthy();
      /* An unknown event only shows its type with spaces. */
      expect(said(type).toLowerCase(), type).not.toBe(type.replace(/[._]/g, " "));
    }
  });
});

describe("Decisions", () => {
  const MISSING = [
    { stage_id: "dev", stage_name: "Development", role: "worker", node_ids: ["api", "ui"] },
    { stage_id: "qa", stage_name: "Review", role: "reviewer", node_ids: ["docs"] },
  ];

  it("asks for every stage in one card and sends one answer", async () => {
    const t = task({ state: "needs_input", decisions: [{ id: "d1", status: "pending", kind: "stage_assignment", action: "assign_stages", missing: MISSING, choices: ["assign", "cancel"] }] });
    const { feed } = show(t, "overview");
    const card = within(screen.getByRole("region", { name: "Decision: Who does this work?" }));
    const assign = card.getByRole("button", { name: "Assign" });
    expect(assign).toHaveProperty("disabled", true);
    for (const name of ["Agent for Development, Work", "Agent for Review, Review"]) {
      await waitFor(() => expect(card.getByRole("combobox", { name })).toHaveProperty("disabled", false));
      fireEvent.click(card.getByRole("combobox", { name }));
      expect(screen.queryByRole("option", { name: "Off" })).toBeNull();
      fireEvent.click(screen.getByRole("option", { name: name.startsWith("Agent for D") ? "Rina" : "Budi" }));
    }
    fireEvent.click(card.getByRole("checkbox", { name: /Use for later tasks too/ }));
    fireEvent.click(assign);
    await waitFor(() => expect(feed.decide).toHaveBeenCalledTimes(1));
    expect(vi.mocked(feed.decide).mock.calls[0]!.slice(2)).toEqual([
      "assign", undefined, undefined,
      [
        { stage_id: "dev", role: "worker", choice_id: "lana-rina", persist: true },
        { stage_id: "qa", role: "reviewer", choice_id: "lana-budi", persist: true },
      ],
    ]);
  });

  it("says that a chosen agent costs money, and sends that the owner saw it", async () => {
    const key = { device_id: "here", ref: "k", label: "API key", available: true, reason: "", in_pool: true, paid: true };
    const agents = await listChoices({ kind: "project", id: "pm" }, "worker");
    vi.mocked(listChoices).mockResolvedValue([{ ...agents[0]!, profile_id: "codex", name: "Codex", kind: "tool", accounts: [key] }]);
    const t = task({ state: "needs_input", decisions: [{ id: "d1", status: "pending", kind: "stage_assignment", action: "assign_stages", missing: [MISSING[0]], choices: ["assign", "cancel"] }] });
    const { feed } = show(t, "overview");
    const card = within(screen.getByRole("region", { name: "Decision: Who does this work?" }));
    const pick = card.getByRole("combobox", { name: "Agent for Development, Work" });
    await waitFor(() => expect(pick).toHaveProperty("disabled", false));
    expect(card.queryByText(/costs money/)).toBeNull();
    fireEvent.click(pick);
    fireEvent.click(screen.getByRole("option", { name: "Codex" }));
    expect(card.getByText("Uses the paid account API key. Each call costs money.")).toBeTruthy();
    fireEvent.click(card.getByRole("button", { name: "Assign" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledTimes(1));
    expect(vi.mocked(feed.decide).mock.calls[0]![5]).toEqual([{ stage_id: "dev", role: "worker", choice_id: "codex", persist: false, paid: true }]);
  });

  it("shows what a proposed plan changes, to approve or reject", async () => {
    const t = task({ decisions: [{ id: "d1", status: "pending", kind: "plan_change", reason: "The API needs a mock", choices: ["approve", "reject"], plan: { nodes: [...NODES, step("mock", "Mock server")] } }] });
    const { feed } = show(t, "overview");
    const card = within(screen.getByRole("region", { name: "Decision: Change the plan?" }));
    expect(card.getByText("Mock server")).toBeTruthy();
    fireEvent.click(card.getByRole("button", { name: "Keep the plan" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalled());
    expect(vi.mocked(feed.decide).mock.calls[0]![2]).toBe("reject");
  });
});

describe("Step facts", () => {
  it("tells what a run worked from, what it made and what is only its own claim", () => {
    const t = task({
      plan: { revision: 3, nodes: NODES.map((n) => (n.id === "api" ? { ...n, recovery: "Continued after a restart. 2 files were kept.", contracts: ["Export API"] } : n)) },
      attempts: [{
        id: "at1", node_id: "api", sequence: 1, state: "running", agent: "lana-rina",
        inputs: [{ name: "schema", producer_node: "schema", version: 2, digest: "sha256:abcdef0123" }],
        result: { outcome: "completed", summary: "The API answers.", checks: [{ name: "go test", status: "passed" }] },
      }],
      artifacts: [
        { id: "a1", node_id: "api", kind: "document", name: "notes", title: "Notes", path: "notes.md", version: 1, valid: false, digest: "sha256:1111111" },
        { id: "a2", node_id: "api", kind: "document", name: "notes", title: "Notes", path: "notes.md", version: 2, validation: "reported", digest: "sha256:2222222" },
      ],
    });
    show({ ...t, allowed_actions: ["restore_artifact"] });
    openStep(/API/);
    expect(screen.getByText("Continued after a restart. 2 files were kept.")).toBeTruthy();
    const agreements = screen.getByRole("region", { name: "Works from these agreements" });
    fireEvent.click(within(agreements).getByRole("button", { name: /^Works from these agreements/ }));
    expect(within(agreements).getByRole("list").textContent).toContain("Export API");
    const results = within(screen.getByRole("region", { name: "Results" }));
    expect(results.getByText(/v2 · Reported by the agent, not checked/)).toBeTruthy();
    expect(results.getByRole("link", { name: "Preview notes" }).getAttribute("href")).toMatch(/\/projects\/pm\/tasks\/t1\/artifacts\/a2$/);
    expect(results.queryByRole("button", { name: /^Restore/ })).toBeNull();
    fireEvent.click(results.getByRole("button", { name: "Show 1 earlier version" }));
    expect(results.getAllByRole("link", { name: "Download notes" })).toHaveLength(2);
    expect(screen.getByText("Checks the agent says it ran")).toBeTruthy();
    expect(screen.getByText("Says it passed")).toBeTruthy();
    expect(screen.getByText(/Version 2 · from Schema/)).toBeTruthy();
  });

  it("tells what Lana chose, what costs money and when the quota is back", () => {
    const back = new Date(Date.now() + 3600_000).toISOString();
    const run = { node_id: "api", state: "failed", agent: "codex", account_label: "Work" };
    const { unmount } = render(<AttemptFacts task={task()} attempt={task({ attempts: [{ ...run, id: "at1", auto: ["model", "account", "device"], quota_back: back }] }).attempts[0]!} />);
    expect(screen.getByText("Lana chose the model, the account and the laptop.")).toBeTruthy();
    expect(screen.getByText(/^The quota of Work ran out\. It is back .+\.$/)).toBeTruthy();
    expect(screen.queryByText(/costs money/)).toBeNull();
    unmount();
    render(<AttemptFacts task={task()} attempt={task({ attempts: [{ ...run, id: "at2", paid: true }] }).attempts[0]!} />);
    expect(screen.getByText("Paid by use: each call costs money.")).toBeTruthy();
    expect(screen.queryByText(/Lana chose|quota/)).toBeNull();
  });

  it("restores an earlier version after a yes, and only when the server allows it", async () => {
    const t = task({
      allowed_actions: ["restore_artifact"],
      artifacts: [
        { id: "a0", kind: "original", name: "notes.md", path: "notes.md", valid: false, digest: "sha256:0000000" },
        { id: "a1", node_id: "api", kind: "file", name: "notes", path: "notes.md", version: 1, valid: true, digest: "sha256:1111111" },
      ],
    });
    const { feed, update } = show(t);
    openStep(/API/);
    const results = within(screen.getByRole("region", { name: "Results" }));
    fireEvent.click(results.getByRole("button", { name: "Show 1 earlier version" }));
    expect(results.getByText(/Your file from before/)).toBeTruthy();
    fireEvent.click(results.getByRole("button", { name: "Restore your own notes.md" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Restore your own notes.md?" }));
    expect(feed.act).not.toHaveBeenCalled();
    expect(await dialog.findByText(/Lana checks the steps that use it again/)).toBeTruthy();
    const yes = dialog.getByRole("button", { name: "Restore this version" });
    await waitFor(() => expect(yes).toHaveProperty("disabled", false));
    fireEvent.click(yes);
    await waitFor(() => expect(vi.mocked(feed.act).mock.calls[0]?.[1]).toMatchObject({ action: "restore_artifact", artifact: { id: "a0" }, preview_id: "p1" }));
    update({ ...t, allowed_actions: [] });
    expect(results.queryByRole("button", { name: /^Restore/ })).toBeNull();
  });

  it("closes a long goal with its first line, and keeps a short one open", () => {
    const longGoal = "Ship a careful export\n" + "More detail about the plan. ".repeat(20);
    const nodes = [
      step("api", "API", [], "running", { goal: longGoal }),
      step("ui", "Screen", [], "pending", { goal: "Build the screen" }),
    ];
    const view = show(task({ plan: { revision: 3, nodes }, attempts: [] }));
    openStep(/API/);
    const goal = () => within(screen.getByRole("region", { name: "Goal" }));
    expect(goal().getByRole("button", { name: /^Goal/ }).getAttribute("aria-expanded")).toBe("false");
    expect(goal().getByText("Ship a careful export")).toBeTruthy();
    fireEvent.click(goal().getByRole("button", { name: /^Goal/ }));
    expect(goal().getByText(/More detail about the plan/)).toBeTruthy();
    view.unmount();
    show(task({ plan: { revision: 3, nodes: [step("ui", "Screen", [], "pending", { goal: "Build the screen" })] }, attempts: [] }));
    fireEvent.click(screen.getByRole("group", { name: /Graph of/ }).querySelector<HTMLElement>('[data-node="ui"]')!);
    const short = within(screen.getByRole("region", { name: "Goal" }));
    expect(short.getByRole("button", { name: /^Goal/ }).getAttribute("aria-expanded")).toBe("true");
    expect(short.getByText("Build the screen")).toBeTruthy();
  });

  it("folds step lists with count summaries and opens the attempts on the newest run", () => {
    const nodes = [
      step("schema", "Schema", [], "passed"),
      step("api", "API", ["schema"], "running", {
        inputs: ["The schema", "The fixtures"],
        expected_outputs: ["The handler", "The tests"],
        acceptance_criteria: Array.from({ length: 9 }, (_, i) => "Check " + i),
        contracts: ["Export API"],
      }),
      step("docs", "Docs", ["api"]),
    ];
    const attempts = [1, 2, 3, 4, 5].map((sequence) => ({
      id: "at" + sequence,
      node_id: "api",
      sequence,
      state: sequence === 5 ? "running" : "failed",
      agent: "lana-rina",
      error_code: sequence === 5 ? "" : "worker_failed",
      error: sequence === 5 ? "" : "Run " + sequence + " failed",
    }));
    show(task({ plan: { revision: 3, nodes }, attempts }));
    fireEvent.click(graph().querySelector<HTMLElement>('[data-node="api"]')!);
    const section = (name: string) => within(screen.getByRole("region", { name }));
    const expanded = (name: string, pattern: RegExp) =>
      section(name).getByRole("button", { name: pattern }).getAttribute("aria-expanded");
    expect(expanded("Starts after", /^Starts after/)).toBe("false");
    expect(section("Starts after").getByText("Schema")).toBeTruthy();
    expect(expanded("Used by", /^Used by/)).toBe("false");
    expect(section("Used by").getByText("Docs")).toBeTruthy();
    expect(expanded("Inputs", /^Inputs/)).toBe("false");
    expect(section("Inputs").getByText("2 items")).toBeTruthy();
    expect(expanded("Expected results", /^Expected results/)).toBe("false");
    expect(section("Expected results").getByText("2 items")).toBeTruthy();
    expect(expanded("Works from these agreements", /^Works from these agreements/)).toBe("false");
    expect(section("Works from these agreements").getByText("Export API")).toBeTruthy();
    expect(expanded("Done when", /^Done when/)).toBe("false");
    expect(section("Done when").getByText("9 items")).toBeTruthy();
    expect(expanded("Attempts", /^Attempts/)).toBe("true");
    expect(section("Attempts").getByText("5 runs")).toBeTruthy();
    const runs = section("Attempts").getAllByRole("button", { name: /^Attempt \d/ });
    expect(runs.map((run) => run.getAttribute("aria-expanded"))).toEqual(["true", "false", "false", "false", "false"]);
  });

  it("prints the newest error once when the reason already says it, and keeps old runs quiet", () => {
    const t = task({
      state: "failed",
      allowed_actions: [],
      plan: {
        revision: 3,
        nodes: [step("api", "API", [], "failed", { reason: "A result it named was not there. No screen.tsx in the folder" })],
      },
      attempts: [
        { id: "at1", node_id: "api", sequence: 1, state: "failed", agent: "lana-rina", error_code: "timeout", error: "It stopped after 10 minutes" },
        { id: "at2", node_id: "api", sequence: 2, state: "failed", agent: "lana-rina", error_code: "output_missing", error: "No screen.tsx in the folder" },
      ],
    });
    show(t);
    openStep(/API/);
    const view = within(screen.getByRole("region", { name: "Step: API" }));
    expect(view.getAllByText(/No screen\.tsx in the folder/)).toHaveLength(1);
    expect(view.queryByRole("alert")).toBeNull();
    const runs = view.getAllByRole("button", { name: /^Attempt \d/ });
    fireEvent.click(runs[1]!);
    const old = runs[1]!.closest("li") as HTMLElement;
    expect(within(old).getByText(/It took too long/)).toBeTruthy();
    expect(within(old).queryByRole("alert")).toBeNull();
    expect(old.querySelector(".tk-error")?.getAttribute("role")).toBeNull();
  });

  it("skips a heading line in a long goal summary", () => {
    const longGoal = "GOAL\nBuild the login page\n" + "More detail about the plan. ".repeat(20);
    const t = task({
      plan: { revision: 3, nodes: [step("api", "API", [], "running", { goal: longGoal })] },
      attempts: [],
    });
    show(t);
    openStep(/API/);
    const goal = within(screen.getByRole("region", { name: "Goal" }));
    expect(goal.getByRole("button", { name: /^Goal/ }).getAttribute("aria-expanded")).toBe("false");
    expect(goal.getByText("Build the login page")).toBeTruthy();
    expect(goal.queryByText("GOAL")).toBeNull();
  });

  it("shows only the short sentence on the newest attempt when the decision says the same error", () => {
    const decision = 'Step "API" failed after 4 tries: out-of-scope edits detected: src/secret.ts';
    const t = task({
      state: "needs_input",
      plan: { revision: 3, nodes: [step("api", "API", [], "failed")] },
      decisions: [
        {
          id: "d1",
          kind: "escalation",
          action: "resolve_failure",
          node_id: "api",
          title: "A step failed again",
          reason: decision,
          choices: ["retry", "cancel"],
          status: "pending",
        },
      ],
      attempts: [
        {
          id: "at4",
          node_id: "api",
          sequence: 4,
          state: "failed",
          agent: "lana-rina",
          error_code: "out_of_scope",
          error: "Out-of-scope edits detected: src/secret.ts",
        },
      ],
    });
    show(t);
    openStep(/API/);
    const view = within(screen.getByRole("region", { name: "Step: API" }));
    expect(view.getAllByText(/out-of-scope edits detected: src\/secret\.ts/)).toHaveLength(1);
    const attempt = view.getByRole("button", { name: /^Attempt 4/ }).closest("li") as HTMLElement;
    expect(within(attempt).getByText("It changed files outside this step")).toBeTruthy();
    expect(within(attempt).queryByText(/out-of-scope edits detected/)).toBeNull();
    expect(attempt.textContent).not.toContain("src/secret.ts");
  });

  it("handles a 95,000-character repeated error quickly and shows only the short sentence", () => {
    const huge = "x".repeat(95_000);
    const decision = 'Step "API" failed after 4 tries: out-of-scope edits detected: ' + huge;
    const t = task({
      state: "needs_input",
      plan: { revision: 3, nodes: [step("api", "API", [], "failed")] },
      decisions: [
        {
          id: "d1",
          kind: "escalation",
          node_id: "api",
          title: "A step failed again",
          reason: decision,
          choices: ["retry", "cancel"],
          status: "pending",
        },
      ],
      attempts: [
        {
          id: "at5",
          node_id: "api",
          sequence: 5,
          state: "failed",
          agent: "lana-rina",
          error_code: "out_of_scope",
          error: "Out-of-scope edits detected: " + huge,
        },
      ],
    });
    const started = performance.now();
    show(t);
    openStep(/API/);
    expect(performance.now() - started).toBeLessThan(3000);
    const view = within(screen.getByRole("region", { name: "Step: API" }));
    const attempt = view.getByRole("button", { name: /^Attempt 5/ }).closest("li") as HTMLElement;
    expect(within(attempt).getByText("It changed files outside this step")).toBeTruthy();
    expect(attempt.textContent).not.toContain("x".repeat(200));
  });
});
