import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  previewTaskAction: vi.fn(),
  listChoices: vi.fn(async () => []),
}));

import { ApiError } from "../api/client";
import { __setDevicesForTest } from "../api/devices";
import type { Device } from "../api/devices";
import { listChoices, normalizeTask, previewTaskAction } from "../api/orchestration";
import { dateTimeOf } from "./task-model";
import type { Impact, ProfileChoice, Task } from "../api/orchestration";
import { InlineTaskCard } from "./task-card";
import { TaskDetail } from "./task-detail";
import type { TaskDetailProps, TaskTab } from "./task-detail";
import type { TaskFeed } from "./task-feed";
import { SECTION_STORE_KEY } from "./task-section";

function task(over: Record<string, unknown> = {}): Task {
  return normalizeTask({
    id: "task_csv",
    title: "Export CSV",
    brief: "Add a CSV export",
    state: "running",
    stage_id: "in_progress",
    revision: 4,
    coordinator: "claude-code",
    source_session_id: "s1",
    plan: {
      nodes: [
        { id: "design", title: "Design", state: "skipped", assignee: "", reason: "No visual change", depends_on: [] },
        { id: "query", title: "Filtered query", state: "running", assignee: "claude-code", depends_on: ["design"], activity: "go test ./..." },
        { id: "format", title: "CSV format", state: "queued", assignee: "lana-rina", depends_on: ["design"] },
        { id: "review", title: "Review", state: "pending", assignee: "claude-code", depends_on: ["query", "format"] },
      ],
      edges: [],
    },
    attempts: [{ id: "at1", node_id: "query", sequence: 1, state: "running", agent: "claude-code", model: "claude-opus-5-6", session_id: "s1" }],
    allowed_actions: ["steer", "revise_plan", "cancel", "stop_attempt", "take_over", "skip"],
    progress: { completed: 0, total: 3 },
    ...over,
  });
}

function impact(over: Partial<Impact> = {}): Impact {
  return { preview_id: "p1", summary: "", consequences: [], blockers: [], permissions: [], tasks: [], removed_stages: [], ...over };
}

function feedOf(list: Task[]): TaskFeed {
  return {
    scope: { kind: "workbench", spaceId: "sp" },
    status: "ready",
    error: "",
    stale: false,
    tasks: list,
    events: [],
    refresh: vi.fn(),
    create: vi.fn(),
    act: vi.fn((t: Task) => Promise.resolve(t)),
    decide: vi.fn((t: Task) => Promise.resolve(t)),
  };
}

function Detail(props: Omit<TaskDetailProps, "tab" | "onTab"> & { start?: TaskTab }) {
  const [tab, setTab] = useState<TaskTab>(props.start ?? "graph");
  return <TaskDetail {...props} tab={tab} onTab={setTab} />;
}

beforeEach(() => {
  window.localStorage.clear();
  vi.mocked(previewTaskAction).mockReset();
  vi.mocked(previewTaskAction).mockResolvedValue(impact());
});

describe("TaskGraph in the detail", () => {
  it("shows the coordinator display name, the skipped pill, and a line only on live work", () => {
    const t = task();
    render(<Detail feed={feedOf([t])} task={t} />);
    const graph = screen.getByRole("group", { name: "Graph of Export CSV" });
    expect(within(graph).getByRole("button", { name: /Coordinator.*Claude Code/ })).toBeTruthy();
    expect(within(graph).getByRole("button", { name: /Design.*Skipped.*No visual change/ })).toBeTruthy();
    expect(graph.querySelectorAll(".tk-run")).toHaveLength(1);
    expect(within(graph).getByRole("button", { name: /Filtered query/ }).querySelector(".tk-run")).toBeTruthy();
    /* Do not repeat the step list below the graph; show Graph | Steps switch and progress in head. */
    expect(screen.queryByRole("list", { name: "Steps of Export CSV" })).toBeNull();
    expect(screen.getByText("0 of 3 steps")).toBeTruthy();
  });

  it("stops the line when the work stops", () => {
    const t = task();
    const { container, rerender } = render(<Detail feed={feedOf([t])} task={t} />);
    const nodes = t.plan.nodes.map((n) => (n.id === "query" ? { ...n, state: "needs_input" as const } : n));
    const waiting = { ...t, state: "needs_input" as const, plan: { ...t.plan, nodes } };
    rerender(<Detail feed={feedOf([waiting])} task={waiting} />);
    expect(container.querySelector(".tk-run")).toBeNull();
  });

  it("switches to the step list with the coordinator first", () => {
    const t = task();
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    const list = screen.getByRole("list", { name: "Steps of Export CSV" });
    const names = within(list).getAllByRole("button").map((b) => b.querySelector("b")?.textContent);
    expect(names).toEqual(["Coordinator", "Design", "Filtered query", "CSV format", "Review"]);
  });

  it("names a step by its title and state, and the steps before it only in the description", () => {
    const t = task();
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    const list = within(screen.getByRole("list", { name: "Steps of Export CSV" }));
    const review = list.getByRole("button", { name: "Review Waiting" });
    expect(document.getElementById(review.getAttribute("aria-describedby")!)?.textContent).toContain(
      "After Filtered query, CSV format"
    );
  });

  it("is one Tab stop that the arrow keys move", () => {
    const t = task();
    const { rerender } = render(<Detail feed={feedOf([t])} task={t} />);
    const graph = screen.getByRole("group", { name: "Graph of Export CSV" });
    const stops = () => Array.from(graph.querySelectorAll<HTMLElement>('[data-node][tabindex="0"]')).map((b) => b.dataset.node);
    const node = (id: string) => graph.querySelector<HTMLElement>(`[data-node="${id}"]`)!;
    expect(stops()).toHaveLength(1);
    act(() => graph.querySelector<HTMLElement>('[data-node][tabindex="0"]')!.focus());
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(node("design"));
    expect(stops()).toEqual(["design"]);
    fireEvent.keyDown(document.activeElement!, { key: "End" });
    expect(document.activeElement).toBe(node("review"));
    fireEvent.keyDown(document.activeElement!, { key: "Home" });
    expect(document.activeElement?.textContent).toContain("Coordinator");

    /* The step with the stop leaves the plan: the graph stays reachable. */
    act(() => node("review").focus());
    const shorter = { ...t, revision: 5, plan: { ...t.plan, nodes: t.plan.nodes.filter((n) => n.id !== "review") } };
    rerender(<Detail feed={feedOf([shorter])} task={shorter} />);
    expect(stops()).toHaveLength(1);
  });

  it("keeps the graph line on one clamped line", () => {
    const t = task();
    render(<Detail feed={feedOf([t])} task={t} />);
    const graph = screen.getByRole("group", { name: /Graph of/ });
    const lines = Array.from(graph.querySelectorAll(".tk-node-line"));
    expect(lines.length).toBeGreaterThan(0);
    lines.forEach((line) => expect(line.className).not.toContain("tk-clamp-2"));
  });

  it("moves the focus into an opened step and back to it", () => {
    const t = task();
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    const step = () =>
      within(screen.getByRole("list", { name: /Steps of/ })).getByRole("button", { name: /CSV format/ });
    act(() => step().focus());
    fireEvent.click(step());
    const back = screen.getByRole("button", { name: "All steps" });
    expect(document.activeElement).toBe(back);
    fireEvent.click(back);
    expect(document.activeElement).toBe(step());
  });

  it("keeps the opened step through a live update", () => {
    const t = task();
    const { rerender } = render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(within(screen.getByRole("group", { name: /Graph of/ })).getByRole("button", { name: /Filtered query/ }));
    expect(screen.getByText("go test ./...")).toBeTruthy();
    const next = { ...t, revision: 5 };
    rerender(<Detail feed={feedOf([next])} task={next} />);
    expect(screen.getByRole("region", { name: "Step: Filtered query" })).toBeTruthy();
  });

  it("answers the question of a step on the step itself", () => {
    const t = task({
      state: "needs_input",
      decisions: [{ id: "d1", node_id: "review", kind: "review_unclear", action: "review_unclear", reason: "Lana could not read its result.", choices: ["retry", "accept", "cancel"] }],
    });
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} />);
    const graph = screen.getByRole("group", { name: /Graph of/ });
    fireEvent.click(graph.querySelector<HTMLElement>('[data-node="review"]')!);
    const step = within(screen.getByRole("region", { name: /^Step:/ }));
    expect(step.getByText("The review gave no result")).toBeTruthy();
    expect(step.getByRole("button", { name: "Accept as it is" })).toBeTruthy();
    fireEvent.click(step.getByRole("button", { name: "Try again" }));
    expect(feed.decide).toHaveBeenCalledWith(t, expect.objectContaining({ id: "d1" }), "retry", "");
    fireEvent.click(screen.getByRole("button", { name: "All steps" }));
    fireEvent.click(screen.getByRole("group", { name: /Graph of/ }).querySelector<HTMLElement>('[data-node="design"]')!);
    expect(screen.queryByRole("button", { name: "Accept as it is" })).toBeNull();
  });

  it("gives a step without quota to another agent", async () => {
    const agent = (profile_id: string, name: string, over = {}) =>
      ({ profile_id, name, kind: "tool", executor: profile_id, roles: ["worker"], models: [], accounts: [], auto_account: true, available: true, reason: "", ...over }) as ProfileChoice;
    vi.mocked(listChoices).mockResolvedValue([
      agent("antigravity", "Antigravity"), agent("dsh", "DeepSeek Harness"), agent("claude-code", "Claude Code"), agent("codex", "Codex", { available: false }),
    ]);
    const base = task();
    const t = task({
      state: "needs_input",
      plan: { ...base.plan, nodes: base.plan.nodes.map((n) => (n.id === "format" ? { ...n, assignee: "antigravity" } : n)) },
      decisions: [{ id: "d1", node_id: "format", kind: "quota", action: "quota_reached", reason: "Antigravity has no quota left, so step \"CSV format\" stopped.", resume_at: new Date(new Date().setHours(13, 16, 0, 0)).toISOString(), choices: ["retry", "reassign", "cancel"] }],
    });
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} />);
    const card = screen.getByRole("region", { name: "Decision: Antigravity has no quota left" });
    expect(card.textContent).toMatch(/Stopped at the step CSV format.*Continues by itself at 0?1:16|Stopped at the step CSV format.*Continues by itself at 13:16/);
    /* The agent that already works on the task comes first. */
    fireEvent.click(await screen.findByRole("button", { name: "Use Claude Code" }));
    await waitFor(() => expect(feed.decide).toHaveBeenCalledWith(t, expect.objectContaining({ id: "d1" }), "reassign", "", "claude-code"));
    expect(screen.getByRole("button", { name: "Try now" })).toBeTruthy();
  });

  it("shows steps with status chips in Overview and a plain plan approval sentence, without a note that no agent reads", () => {
    const t = task({
      state: "needs_input",
      decisions: [
        {
          id: "d1",
          action: "approve_plan",
          reason: "Ask first policy requires plan approval before dispatching workers",
          choices: ["approve", "cancel"],
        },
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    expect(screen.getByText("Claude Code and Rina will do the work, then Claude Code checks it.")).toBeTruthy();
    expect(screen.queryByText(/Ask first policy requires/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Add a note" })).toBeNull();
    expect(screen.getByRole("button", { name: /Filtered query.*Claude Code.*Working/ })).toBeTruthy();
  });

  it("shows same-agent review copy and uncommitted_files note on plan approval", () => {
    const plan = {
      nodes: [
        { id: "work", title: "In Progress", state: "pending", assignee: "claude-code", depends_on: [] },
        { id: "review", title: "Review", state: "pending", assignee: "claude-code", role: "reviewer", depends_on: ["work"] },
      ],
      edges: [],
    };
    const three = task({
      key: "NL-7",
      state: "needs_input",
      plan,
      decisions: [{ id: "d1", action: "approve_plan", uncommitted_files: 3, choices: ["approve", "cancel"] }],
    });
    const { rerender } = render(<Detail feed={feedOf([three])} task={three} start="overview" />);
    expect(screen.getByText("NL-7")).toBeTruthy();
    expect(screen.getByText("Claude Code will do the work, then check it in a separate session.")).toBeTruthy();
    expect(screen.getByText("3 files with uncommitted changes are not included.")).toBeTruthy();

    const one = task({
      key: "NL-7",
      state: "needs_input",
      plan,
      decisions: [{ id: "d2", action: "approve_plan", uncommitted_files: 1, choices: ["approve", "cancel"] }],
    });
    rerender(<Detail feed={feedOf([one])} task={one} start="overview" />);
    expect(screen.getByText("1 file with uncommitted changes is not included.")).toBeTruthy();
  });

  it("shows the start of a long request, and all of it on demand", () => {
    const t = task({ brief: "line\n".repeat(20) });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const request = screen.getByRole("region", { name: "Request" });
    fireEvent.click(within(request).getByRole("button", { name: /^Request/ }));
    const toggle = screen.getByRole("button", { name: "Show full request" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: "Hide full request" }).getAttribute("aria-expanded")).toBe("true");
  });

  it("keeps the output of a check closed until asked for, and opens it when the check failed", () => {
    const t = task({
      checks: [
        { id: "c1", title: "node --test", state: "passed", detail: "\u2714 first\n\u2714 second" },
        { id: "c2", title: "npm run build", state: "failed", detail: "compiling\nerror: boom" },
        { id: "c3", title: "Review", state: "passed", detail: "File checked." },
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    expect(screen.queryByText(/first/)).toBeNull();
    expect(screen.getByText(/error: boom/)).toBeTruthy();
    expect(screen.getByText("File checked.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show output" }));
    expect(screen.getByText(/first/)).toBeTruthy();
    fireEvent.click(screen.getAllByRole("button", { name: "Hide output" })[0]!);
    expect(screen.queryByText(/first/)).toBeNull();
  });

  it("shows one verified Changes row, clean review text, and branch/worktree under Advanced with data-tip-compact", () => {
    const onOpenSession = vi.fn();
    const longBranch = "lana/task_06hb19bms699h4jn313-in_progress-1798259963162127000";
    const longPath = "/private/tmp/claude-501/s/556980177476/scratchpad/e2e/.lana-worktrees/sample/task_06hb19bms699h4jn313";
    const t = task({
      key: "NL-1",
      state: "done",
      candidate_worktree: longPath,
      candidate_branch: longBranch,
      candidate_ref: "9f2c1e",
      changed_files: ["a.ts", "b.ts", "c.ts", "d.ts", "e.ts"],
      checks: [{ id: "c1", title: "Review", state: "passed", detail: "VERDICT: ACCEPTED. File checked." }],
      attempts: [
        { id: "at1", node_id: "query", sequence: 1, state: "passed", executor: "lana", agent: "lana-default", session_id: "chat-1", worktree: "/tmp/old-1", branch: "old-1" },
        { id: "at2", node_id: "review", sequence: 1, state: "passed", executor: "lana", agent: "lana-default", session_id: "chat-2", worktree: "/tmp/old-2", branch: "old-2" },
      ],
      progress: { completed: 3, total: 3 },
      evidence: [
        { id: "old", kind: "text", title: "Candidate diff", node_id: "query", origin: "runtime", status: "outdated" },
        { id: "new", kind: "text", title: "Candidate diff", node_id: "query", origin: "runtime", status: "valid" },
      ],
    });
    vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(new Response("diff --git a/a.ts b/a.ts\n--- a/a.ts\n+++ b/a.ts\n@@ -1 +1 @@\n-old\n+new"))));
    render(
      <Detail
        feed={feedOf([t])}
        task={t}
        start="overview"
        onOpenSession={onOpenSession}
      />
    );
    expect(screen.getByText("NL-1")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open chat" })).toBeTruthy();
    const checks = screen.getByRole("region", { name: "Checks" });
    fireEvent.click(within(checks).getByRole("button", { name: /^Checks/ }));
    expect(screen.getByText("File checked.")).toBeTruthy();
    expect(screen.queryByText(/VERDICT:/)).toBeNull();

    const changes = screen.getByRole("region", { name: "Changes" });
    expect(within(changes).getByText("5 files changed")).toBeTruthy();
    expect(within(changes).getByText("a.ts, b.ts, c.ts, +2 more")).toBeTruthy();
    /* The changes open here, not on another page. */
    fireEvent.click(within(changes).getByRole("button", { name: "View changes" }));
    expect(document.querySelector(".proof-gallery")).not.toBeNull();

    /* Branch and worktree live under Advanced with data-tip-compact. */
    expect(within(changes).queryByText(longBranch)).toBeNull();
    const advanced = screen.getByRole("region", { name: "Advanced" });
    fireEvent.click(within(advanced).getByRole("button", { name: "Advanced" }));
    expect(advanced.querySelector(`[data-tip-compact="${longBranch}"]`)).not.toBeNull();
    expect(advanced.querySelector(`[data-tip-compact="${longPath}"]`)).not.toBeNull();
  });
});

describe("Overview results", () => {
  const verified = { id: "verified_changes", kind: "verified_changes", title: "Verified changes", detail: "/tmp/wt/task_csv" };
  const report = { id: "notes", kind: "report", title: "Test report", detail: "61 passed" };

  it("groups files by producing step in plan order, closed until opened", () => {
    const steps = Array.from({ length: 12 }, (_, i) => ({
      id: "p" + i,
      title: "Part " + i,
      state: "passed",
      assignee: "claude-code",
      depends_on: [],
    }));
    const artifacts = Array.from({ length: 86 }, (_, i) => ({
      id: "f" + i,
      node_id: "p" + (i % 12),
      kind: "file",
      title: "File " + i,
      detail: "Saved under exports",
      version: 1,
      validation: "verified",
      path: "out/file" + i + ".csv",
      digest: "sha256:" + String(i).padStart(7, "0"),
    }));
    const t = task({ plan: { nodes: steps, edges: [] }, artifacts });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = within(screen.getByRole("region", { name: "Results" }));
    fireEvent.click(results.getByRole("button", { name: /^Results/ }));
    const groups = Array.from(screen.getByRole("region", { name: "Results" }).querySelectorAll(".tk-result-group"));
    expect(groups).toHaveLength(12);
    expect(groups.map((group) => group.querySelector(".tk-sec-title")?.textContent)).toEqual(steps.map((step) => step.title));
    for (const group of groups) {
      expect(within(group as HTMLElement).getByRole("button", { name: /^Part \d/ }).getAttribute("aria-expanded")).toBe("false");
      expect(within(group as HTMLElement).getAllByText("Saved under exports")).toHaveLength(1);
    }
    const first = groups[0] as HTMLElement;
    fireEvent.click(within(first).getByRole("button", { name: /^Part 0/ }));
    expect(within(first).getByText("File 0")).toBeTruthy();
    expect(within(first).getAllByText("Saved under exports")).toHaveLength(1);
    expect(within(first).getAllByText("v1 · Checked by Lana")[0]!.getAttribute("data-tip")).toBe("sha256:0000000");
    expect(within(first).getByText("File 0").getAttribute("data-tip-compact")).toBe("File 0");
  });

  it("opens a single result group", () => {
    const steps = Array.from({ length: 12 }, (_, i) => ({
      id: "p" + i,
      title: "Part " + i,
      state: "passed",
      assignee: "claude-code",
      depends_on: [],
    }));
    const t = task({
      plan: { nodes: steps, edges: [] },
      artifacts: [{ id: "f1", node_id: "p3", kind: "file", title: "Only file", path: "out/only.csv", digest: "sha256:1234567" }],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = within(screen.getByRole("region", { name: "Results" }));
    fireEvent.click(results.getByRole("button", { name: /^Results/ }));
    expect(results.getByRole("button", { name: /^Part 3/ }).getAttribute("aria-expanded")).toBe("true");
    expect(results.getByText("Only file")).toBeTruthy();
  });

  it("leaves the verified-changes artifact out of Results", () => {
    const t = task({ artifacts: [verified, report] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = screen.getByRole("region", { name: "Results" });
    fireEvent.click(within(results).getByRole("button", { name: /^Results/ }));
    expect(within(results).getByText("Test report")).toBeTruthy();
    expect(within(results).queryByText("Verified changes")).toBeNull();
    expect(within(results).queryByText(/task_csv/)).toBeNull();
  });

  it("hides Results when only verified changes are recorded", () => {
    const t = task({ artifacts: [verified] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    expect(screen.queryByRole("region", { name: "Results" })).toBeNull();
    expect(screen.queryByText("Verified changes")).toBeNull();
  });

  it("still shows other artifacts under Results", () => {
    const t = task({ artifacts: [report] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = screen.getByRole("region", { name: "Results" });
    fireEvent.click(within(results).getByRole("button", { name: /^Results/ }));
    expect(within(results).getByText("Test report")).toBeTruthy();
    expect(within(results).getByText("61 passed")).toBeTruthy();
  });
});

describe("collapsible overview", () => {
  const overviewSteps = () =>
    Array.from({ length: 12 }, (_, i) => ({
      id: "s" + i,
      title: "Step " + i,
      state: i < 8 ? "passed" : i === 8 ? "skipped" : i === 9 ? "running" : "pending",
      assignee: "claude-code",
      depends_on: [],
    }));

  function bigTask(over: Record<string, unknown> = {}): Task {
    return task({
      brief: "First line of the request\nMore detail below",
      plan: { nodes: overviewSteps(), edges: [] },
      progress: { completed: 9, total: 12 },
      attempts: [{ id: "at1", node_id: "s9", sequence: 1, state: "running", agent: "claude-code", model: "opus" }],
      artifacts: Array.from({ length: 86 }, (_, i) => ({ id: "a" + i, kind: "file", title: "Result " + i })),
      evidence: Array.from({ length: 26 }, (_, i) => ({
        id: "ev" + i,
        kind: "image",
        title: "Shot " + i,
        origin: "agent",
        status: "valid",
      })),
      checks: [
        { id: "c1", node_id: "s9", title: "Review", state: "passed", detail: "Fine" },
        { id: "c2", node_id: "s10", title: "Review", state: "passed", detail: "Fine" },
      ],
      done_when: Array.from({ length: 9 }, (_, i) => ({
        id: "dw" + i,
        text: "Goal " + i,
        source: "owner",
        status: "accepted",
        check: { kind: "review" },
      })),
      ...over,
    });
  }

  it("opens with the long parts folded and shows the summaries", () => {
    const t = bigTask();
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const head = (name: string, pattern: RegExp) =>
      within(screen.getByRole("region", { name })).getByRole("button", { name: pattern });

    const progress = screen.getByRole("region", { name: "Progress" });
    expect(within(progress).getByText("9 of 12 steps")).toBeTruthy();
    expect(head("Progress", /^Progress/).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("button", { name: "9 finished steps" }).getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByText("Step 9")).toBeTruthy();
    expect(screen.queryByText("Step 0")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "9 finished steps" }));
    expect(screen.getByRole("button", { name: "9 finished steps" }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Step 0")).toBeTruthy();
    expect(screen.getByText("Step 8")).toBeTruthy();
    expect(screen.getByRole("button", { name: "View graph" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Show terminal" })).toBeTruthy();

    const done = screen.getByRole("region", { name: "Done when" });
    expect(within(done).getByText("0 of 9 met")).toBeTruthy();
    expect(head("Done when", /^Done when/).getAttribute("aria-expanded")).toBe("false");
    expect(within(done).queryByText("Goal 0")).toBeNull();

    const proof = screen.getByRole("region", { name: "Proof" });
    expect(within(proof).getByText("26 items")).toBeTruthy();
    expect(head("Proof", /^Proof/).getAttribute("aria-expanded")).toBe("false");

    const request = screen.getByRole("region", { name: "Request" });
    expect(within(request).getByText("First line of the request")).toBeTruthy();
    expect(head("Request", /^Request/).getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText(/More detail below/)).toBeNull();

    const checks = screen.getByRole("region", { name: "Checks" });
    expect(within(checks).getByText("All passed")).toBeTruthy();
    expect(head("Checks", /^Checks/).getAttribute("aria-expanded")).toBe("false");
    expect(within(checks).queryByText("Fine")).toBeNull();

    const results = screen.getByRole("region", { name: "Results" });
    expect(within(results).getByText("86 files")).toBeTruthy();
    expect(head("Results", /^Results/).getAttribute("aria-expanded")).toBe("false");
    expect(within(results).queryByText("Result 0")).toBeNull();
  });

  it("lets a stored choice win for a section", () => {
    window.localStorage.setItem(SECTION_STORE_KEY, JSON.stringify({ "overview.results": true }));
    const t = bigTask();
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = screen.getByRole("region", { name: "Results" });
    expect(within(results).getByRole("button", { name: /^Results/ }).getAttribute("aria-expanded")).toBe("true");
    expect(within(results).getByText("Result 0")).toBeTruthy();
  });

  it("opens the sections that need attention even over a stored close", () => {
    window.localStorage.setItem(
      SECTION_STORE_KEY,
      JSON.stringify({
        "overview.done_when": false,
        "overview.proof": false,
        "overview.checks": false,
        "overview.request": false,
      })
    );
    const t = task({
      state: "running",
      brief: "Wait for me",
      done_when: [{ id: "dw", text: "Goal", source: "owner", status: "not_met", check: { kind: "review" } }],
      evidence_requests: [{ id: "r1", kind: "image", description: "The screen", required: true, source: "owner" }],
      checks: [{ id: "c1", node_id: "query", title: "Review", state: "failed", detail: "Broken" }],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const open = (name: string, pattern: RegExp) =>
      within(screen.getByRole("region", { name })).getByRole("button", { name: pattern }).getAttribute("aria-expanded");
    expect(open("Done when", /^Done when/)).toBe("true");
    expect(screen.getByText("Goal")).toBeTruthy();
    expect(open("Proof", /^Proof/)).toBe("true");
    expect(screen.getByText(/Waiting for: The screen/)).toBeTruthy();
    expect(open("Checks", /^Checks/)).toBe("true");
    expect(screen.getByText("Broken")).toBeTruthy();
    expect(open("Request", /^Request/)).toBe("false");
  });

  it("opens the request and Done when before the plan starts", () => {
    const t = task({
      state: "todo",
      brief: "Do it",
      done_when: [{ id: "dw", text: "Goal", source: "owner", status: "open", check: { kind: "review" } }],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    expect(within(screen.getByRole("region", { name: "Request" })).getByRole("button", { name: /^Request/ }).getAttribute("aria-expanded")).toBe("true");
    expect(within(screen.getByRole("region", { name: "Done when" })).getByRole("button", { name: /^Done when/ }).getAttribute("aria-expanded")).toBe("true");
  });

  it("opens Done when for a pending review decision", () => {
    const t = task({
      state: "needs_input",
      allowed_actions: ["cancel"],
      done_when: [{ id: "dw", text: "Goal", source: "owner", status: "open", check: { kind: "review" } }],
      decisions: [
        {
          id: "d1",
          kind: "done_when_owner",
          action: "done_when_owner",
          reason: "Confirm the remaining items.",
          open_item_ids: ["dw"],
          choices: ["approve", "retry", "cancel"],
          status: "pending",
        },
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    expect(within(screen.getByRole("region", { name: "Done when" })).getByRole("button", { name: /^Done when/ }).getAttribute("aria-expanded")).toBe("true");
  });

  it("expands and collapses every rendered section without storing", () => {
    const t = bigTask();
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = () => within(screen.getByRole("region", { name: "Results" })).getByRole("button", { name: /^Results/ });
    expect(results().getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(screen.getByRole("button", { name: "Expand all" }));
    expect(results().getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Result 0")).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Request" })).getByRole("button", { name: /^Request/ }).getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("button", { name: "Collapse all" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
    expect(results().getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Result 0")).toBeNull();
    expect(screen.getByRole("button", { name: "Expand all" })).toBeTruthy();
    expect(window.localStorage.getItem(SECTION_STORE_KEY)).toBeNull();
  });

  it("puts an old failure of a passed step under earlier runs and keeps a current failure open", () => {
    window.localStorage.setItem(SECTION_STORE_KEY, JSON.stringify({ "overview.checks": false }));
    const t = task({
      plan: {
        nodes: [
          { id: "passed", title: "Passed step", state: "passed", assignee: "claude-code", depends_on: [] },
          { id: "running", title: "Running step", state: "running", assignee: "claude-code", depends_on: [] },
        ],
        edges: [],
      },
      attempts: [
        { id: "a1", node_id: "passed", sequence: 1, state: "completed", agent: "claude-code" },
        { id: "a2", node_id: "running", sequence: 1, state: "running", agent: "claude-code" },
      ],
      checks: [
        { id: "c1", node_id: "passed", attempt_id: "a0", name: "execution_verification", status: "failed", observed: "Old attempt failed" },
        { id: "c2", node_id: "passed", attempt_id: "a1", name: "execution_verification", status: "failed", observed: "Passed step still failed" },
        { id: "c3", node_id: "running", attempt_id: "a2", name: "execution_verification", status: "failed", observed: "Now it failed" },
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const checks = within(screen.getByRole("region", { name: "Checks" }));
    expect(checks.getByRole("button", { name: /^Checks/ }).getAttribute("aria-expanded")).toBe("true");
    expect(checks.getByText("1 failed")).toBeTruthy();
    expect(checks.getByText("The run")).toBeTruthy();
    expect(checks.getByText("Running step")).toBeTruthy();
    expect(checks.getByText("Now it failed")).toBeTruthy();
    expect(checks.queryByText("Old attempt failed")).toBeNull();
    expect(checks.queryByText("Passed step")).toBeNull();
    const earlier = checks.getByRole("button", { name: "2 from earlier runs" });
    expect(earlier.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(earlier);
    expect(earlier.getAttribute("aria-expanded")).toBe("true");
    expect(checks.getByText("Old attempt failed")).toBeTruthy();
    expect(checks.getByText("Passed step still failed")).toBeTruthy();
    expect(checks.getAllByText("Passed step")).toHaveLength(2);
  });

  it("uses the first real line of the request as its summary, not a heading", () => {
    const t = task({ state: "running", brief: "GOAL\nBuild the login page\nA longer detail" });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const request = within(screen.getByRole("region", { name: "Request" }));
    expect(request.getByText("Build the login page")).toBeTruthy();
    expect(request.queryByText("GOAL")).toBeNull();
  });
});

describe("Changes section", () => {
  const diff = {
    id: "chg",
    kind: "text",
    origin: "runtime",
    title: "Candidate diff",
    excerpt: " 1 file changed, 1 insertion(+)",
    status: "valid",
  };

  it("puts View changes in the head and only the detail text in the body", () => {
    const t = task({ changed_files: ["a.ts", "b.ts"], candidate_branch: "work", evidence: [diff] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const region = screen.getByRole("region", { name: "Changes" });
    const changes = within(region);
    const toggle = changes.getByRole("button", { name: /^Changes/ });
    const view = changes.getByRole("button", { name: "View changes" });
    expect(toggle.contains(view)).toBe(false);
    expect(changes.getByText("2 files changed")).toBeTruthy();
    const body = region.querySelector(".tk-sec-body")!;
    expect(body.textContent).toBe("a.ts, b.ts");
    expect(body.querySelector("svg")).toBeNull();
    expect(body.contains(view)).toBe(false);
  });

  it("renders a static Changes head without a toggle or body when there is no detail text", () => {
    const t = task({ candidate_branch: "work", changed_files: [], evidence: [diff] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const region = screen.getByRole("region", { name: "Changes" });
    const changes = within(region);
    expect(changes.queryByRole("button", { name: /^Changes/ })).toBeNull();
    expect(changes.getByText("Changes")).toBeTruthy();
    expect(changes.getByText("Changes ready")).toBeTruthy();
    expect(changes.getByRole("button", { name: "View changes" })).toBeTruthy();
    expect(region.querySelector(".tk-sec-body")).toBeNull();
  });
});

describe("Checks step title", () => {
  const withCheck = () =>
    task({
      checks: [{ id: "c1", node_id: "query", title: "Review", state: "passed", detail: "File checked." }],
    });

  it("shows the step title next to a check only in Overview", () => {
    const t = withCheck();
    const overview = render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const checks = within(screen.getByRole("region", { name: "Checks" }));
    fireEvent.click(checks.getByRole("button", { name: /^Checks/ }));
    expect(checks.getByText("Filtered query")).toBeTruthy();
    overview.unmount();

    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    fireEvent.click(
      within(screen.getByRole("list", { name: "Steps of Export CSV" })).getByRole("button", { name: /Filtered query/ })
    );
    const stepChecks = within(screen.getByRole("region", { name: "Checks" }));
    expect(stepChecks.getByText("Review")).toBeTruthy();
    expect(stepChecks.getByText("File checked.")).toBeTruthy();
    expect(stepChecks.queryByText("Filtered query")).toBeNull();
    expect(screen.getByRole("region", { name: "Checks" }).querySelector(".tk-check-step")).toBeNull();
  });

  it("marks an invalidated check from an earlier run as outdated and keeps a current one as not run yet", () => {
    const t = task({
      state: "running",
      plan: {
        nodes: [{ id: "query", title: "Filtered query", state: "passed", assignee: "claude-code", depends_on: [] }],
        edges: [],
      },
      attempts: [{ id: "a2", node_id: "query", sequence: 2, state: "passed", agent: "claude-code" }],
      checks: [
        { id: "cur", node_id: "query", name: "Review", status: "invalidated" },
        { id: "old", node_id: "query", attempt_id: "a1", name: "Tests", status: "invalidated" },
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const checks = within(screen.getByRole("region", { name: "Checks" }));
    fireEvent.click(checks.getByRole("button", { name: /^Checks/ }));
    const current = checks.getByText("The work changed after this check, so it must run again.").closest("li") as HTMLElement;
    expect(within(current).getByText("Not run yet")).toBeTruthy();
    expect(within(current).queryByText("Outdated")).toBeNull();
    fireEvent.click(checks.getByRole("button", { name: "1 from earlier runs" }));
    const earlier = checks.getByText("An earlier run. It no longer counts.").closest("li") as HTMLElement;
    expect(within(earlier).getByText("Outdated")).toBeTruthy();
    expect(checks.getAllByText("The work changed after this check, so it must run again.")).toHaveLength(1);
  });
});

describe("controls", () => {
  it("previews a cancel and sends nothing until it is confirmed", async () => {
    vi.mocked(previewTaskAction).mockResolvedValue(impact({ consequences: ["Two agents stop"] }));
    const t = task();
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} />);
    fireEvent.click(screen.getByRole("button", { name: "Task actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Cancel task" }));
    const dialog = await screen.findByRole("dialog", { name: "Cancel this task?" });
    expect(await within(dialog).findByText("Two agents stop")).toBeTruthy();
    expect(feed.act).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel task" }));
    await waitFor(() => expect(feed.act).toHaveBeenCalledWith(t, { action: "cancel", preview_id: "p1" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("does not let a blocked change through", async () => {
    vi.mocked(previewTaskAction).mockResolvedValue(impact({ blockers: ["Review is still required"] }));
    const t = task({ allowed_actions: ["move"] });
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} stages={[{ id: "in_progress", name: "In Progress" }, { id: "done", name: "Done" }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Task actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Move to Done" }));
    expect(await screen.findByText("Review is still required")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Move to Done" }) as HTMLButtonElement).disabled).toBe(true);
    expect(feed.act).not.toHaveBeenCalled();
  });

  it("reads the preview again when the task changes under the dialog", async () => {
    const t = task();
    const { rerender } = render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("button", { name: "Task actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Cancel task" }));
    await screen.findByText("Nothing else is affected.");
    const next = { ...t, revision: 5 };
    rerender(<Detail feed={feedOf([next])} task={next} />);
    await waitFor(() => expect(previewTaskAction).toHaveBeenCalledTimes(2));
    expect(vi.mocked(previewTaskAction).mock.calls[1]?.[1].revision).toBe(5);
  });

  it("sends a message, and keeps the text when that fails", async () => {
    const t = task();
    const feed = feedOf([t]);
    vi.mocked(feed.act).mockRejectedValueOnce(new ApiError(0, "network_error", "x"));
    render(<Detail feed={feed} task={t} />);
    const box = screen.getByRole("textbox", { name: "Message to the coordinator" }) as HTMLTextAreaElement;
    fireEvent.change(box, { target: { value: "Add a test for commas" } });
    fireEvent.keyDown(box, { key: "Enter" });
    expect(await screen.findByText(/the result is not known yet/)).toBeTruthy();
    expect(box.value).toBe("Add a test for commas");
    fireEvent.keyDown(box, { key: "Enter" });
    await waitFor(() => expect(box.value).toBe(""));
    expect(feed.act).toHaveBeenLastCalledWith(t, { action: "steer", message: "Add a test for commas" });
  });

  it("previews a plan change in plain language first", async () => {
    const t = task();
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Change plan" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Change to the plan" }), { target: { value: "Skip the review" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview the change" }));
    fireEvent.click(await screen.findByRole("button", { name: "Apply new plan" }));
    await waitFor(() =>
      expect(feed.act).toHaveBeenCalledWith(t, { action: "revise_plan", message: "Skip the review", preview_id: "p1" })
    );
  });

  it("folds the attempts, and says when each one ended", () => {
    const row = (over: object) => ({ node_id: "query", agent: "claude-code", model: "opus", ...over });
    const t = task({
      attempts: [
        row({ id: "a1", sequence: 1, state: "canceled", started_at: "2026-12-27T03:05:00Z", ended_at: "2026-12-27T03:06:30Z" }),
        row({ id: "a2", sequence: 2, state: "completed", started_at: "2026-12-27T03:07:00Z", ended_at: "2026-12-27T03:13:00Z" }),
        row({ id: "a3", sequence: 3, state: "running", started_at: "2026-12-27T03:24:00Z" }),
      ],
    });
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    fireEvent.click(within(screen.getByRole("list", { name: /Steps of/ })).getByRole("button", { name: /Filtered query/ }));
    const [newest, done, stopped] = screen.getAllByRole("button", { name: /^Attempt \d/ });
    const at = (iso: string) => dateTimeOf(iso);
    expect(newest!.textContent).toContain("Started " + at("2026-12-27T03:24:00Z"));
    expect(done!.textContent).toContain("Done " + at("2026-12-27T03:13:00Z") + " · took 6 m 00 s");
    expect(stopped!.textContent).toContain("Stopped " + at("2026-12-27T03:06:30Z") + " · took 1 m 30 s");
    expect([newest, done, stopped].map((b) => b!.getAttribute("aria-expanded"))).toEqual(["true", "false", "false"]);
    fireEvent.click(done!);
    expect(done!.getAttribute("aria-expanded")).toBe("true");
    expect(within(done!.closest("li")!).getByText("Ended")).toBeTruthy();
    fireEvent.click(newest!);
    expect(newest!.getAttribute("aria-expanded")).toBe("false");
  });

  it("does not skip a step without a reason", async () => {
    const t = task();
    const feed = feedOf([t]);
    render(<Detail feed={feed} task={t} />);
    fireEvent.click(screen.getByRole("tab", { name: "Steps" }));
    fireEvent.click(within(screen.getByRole("list", { name: /Steps of/ })).getByRole("button", { name: /CSV format/ }));
    fireEvent.click(screen.getByRole("button", { name: "Skip step" }));
    const dialog = await screen.findByRole("dialog", { name: "Skip this step?" });
    await within(dialog).findByText("Nothing else is affected.");
    const confirm = within(dialog).getByRole("button", { name: "Skip step" }) as HTMLButtonElement;
    expect(confirm.disabled).toBe(true);
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Why is it not needed?" }), { target: { value: "One format is enough" } });
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(feed.act).toHaveBeenCalledWith(t, {
        action: "skip",
        node_id: "format",
        reason: "One format is enough",
        preview_id: "p1",
      })
    );
  });

  it("continues stopped work in the Workbench, but not past an open question", async () => {
    const over = { state: "needs_input", allowed_actions: ["move"] };
    const t = task(over);
    const feed = feedOf([t]);
    const { rerender } = render(<Detail feed={feed} task={t} />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Continue work" }));
    });
    expect(feed.act).toHaveBeenCalledWith(t, { action: "move", stage_id: "in_progress" });
    const asking = task({ ...over, decisions: [{ id: "d1", title: "Which separator?" }] });
    rerender(<Detail feed={feedOf([asking])} task={asking} />);
    expect(screen.queryByRole("button", { name: "Continue work" })).toBeNull();
  });

  it("shows no move, stage or board words without a board", () => {
    const t = task({ allowed_actions: ["move", "cancel"] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    fireEvent.click(screen.getByRole("button", { name: "Task actions" }));
    expect(screen.queryByRole("menuitem", { name: /Move/ })).toBeNull();
    expect(document.body.textContent).not.toMatch(/project|board/i);
  });
});

describe("InlineTaskCard", () => {
  it("shows what the daemon confirmed and opens the graph", () => {
    const t = task();
    const onViewGraph = vi.fn();
    render(<InlineTaskCard feed={feedOf([t])} task={t} onViewGraph={onViewGraph} />);
    const card = screen.getByRole("region", { name: "Lana task: Export CSV" });
    expect(within(card).getByText("task_csv")).toBeTruthy();
    expect(within(card).getByText("This session")).toBeTruthy();
    expect(within(card).getByText("0 of 3 steps")).toBeTruthy();
    fireEvent.click(within(card).getByRole("button", { name: "View graph" }));
    expect(onViewGraph).toHaveBeenCalledWith("task_csv");
  });

  it("offers Start work only when the server waits for approval", async () => {
    const t = task({ state: "todo", allowed_actions: ["start"] });
    const feed = feedOf([t]);
    const { rerender } = render(<InlineTaskCard feed={feed} task={t} onViewGraph={() => {}} />);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start work" }));
    });
    expect(feed.act).toHaveBeenCalledWith(t, { action: "start" });
    rerender(<InlineTaskCard feed={feed} task={task()} onViewGraph={() => {}} />);
    expect(screen.queryByRole("button", { name: "Start work" })).toBeNull();
  });

  it("resolves a decision in place", async () => {
    const t = task({
      state: "needs_input",
      decisions: [{ id: "d1", title: "Which separator?", reason: "Excel expects ;", choices: [{ id: "comma", label: "Comma" }, { id: "semi", label: "Semicolon" }] }],
    });
    const feed = feedOf([t]);
    render(<InlineTaskCard feed={feed} task={t} onViewGraph={() => {}} />);
    expect(screen.getByText("Excel expects ;")).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Semicolon" }));
    });
    expect(feed.decide).toHaveBeenCalledWith(t, t.decisions[0], "semi", "");
  });

  it("folds to one line, stays folded, and opens for a new question", () => {
    const card = (t: Task) => <InlineTaskCard feed={feedOf([t])} task={t} onViewGraph={() => {}} />;
    const t = task({ id: "task_fold" });
    const { unmount } = render(card(t));
    fireEvent.click(screen.getByRole("button", { name: "Collapse this card" }));
    expect(screen.queryByRole("button", { name: "View graph" })).toBeNull();
    expect(screen.getByText("Export CSV")).toBeTruthy();
    expect(screen.getByText("0 of 3 steps")).toBeTruthy();
    unmount();
    const again = render(card(t));
    expect(screen.getByRole("button", { name: "Expand this card" })).toBeTruthy();
    const asks = task({ id: "task_fold", state: "needs_input", decisions: [{ id: "d9", title: "Which separator?", reason: "Excel expects ;", choices: ["retry"], status: "pending" }] });
    again.rerender(card(asks));
    expect(screen.getByText("Excel expects ;")).toBeTruthy();
    again.rerender(card(t));
    fireEvent.click(screen.getByRole("button", { name: "Expand this card" }));
    expect(screen.getByRole("button", { name: "View graph" })).toBeTruthy();
  });

  it("is one line once the task is over", () => {
    const onViewGraph = vi.fn();
    for (const state of ["done", "canceled"] as const) {
      const t = task({ key: "NL-4", state, changed_files: ["notes.ts"], progress: { completed: 3, total: 3 } });
      const { unmount } = render(<InlineTaskCard feed={feedOf([t])} task={t} onViewGraph={onViewGraph} />);
      expect(screen.getByText("NL-4")).toBeTruthy();
      expect(screen.queryByText("notes.ts")).toBeNull();
      expect(screen.getAllByRole("button")).toHaveLength(2);
      fireEvent.click(screen.getByRole("button", { name: "View details" }));
      expect(onViewGraph).toHaveBeenLastCalledWith(t.id);
      unmount();
    }
  });

  it("stays hidden after ×, also after a reload, until the task changes state", () => {
    window.localStorage.clear();
    const running = task({ state: "running" });
    const card = (t: Task) => <InlineTaskCard feed={feedOf([t])} task={t} onViewGraph={() => {}} />;
    const { unmount } = render(card(running));
    fireEvent.click(screen.getByRole("button", { name: "Hide this card" }));
    expect(screen.queryByRole("region")).toBeNull();
    unmount();
    const again = render(card(running));
    expect(screen.queryByRole("region")).toBeNull();
    again.rerender(card(task({ state: "needs_input" })));
    expect(screen.getByRole("region")).toBeTruthy();
    window.localStorage.clear();
  });
});

describe("the laptop of a step", () => {
  it("names a linked laptop and not this one", () => {
    __setDevicesForTest([{ id: "d_2", name: "nixos", status: "online", host: "", linked_at: "", connection: "lan" } satisfies Device]);
    const nodes = [
      { id: "api", title: "API", state: "passed", assignee: "claude-code", device_id: "d_2", depends_on: [] },
      { id: "web", title: "Web", state: "passed", assignee: "claude-code", device_id: "d_1", depends_on: [] },
    ];
    const t = task({ plan: { nodes, edges: [] } });
    const { container, unmount } = render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const rows = [...container.querySelectorAll(".tk-ov-step")].map((row) => row.textContent);
    expect(rows[0]).toMatch(/ on nixos/);
    expect(rows[1]).not.toMatch(/ on /);
    unmount();
    __setDevicesForTest([]);
  });
});

describe("a long reason", () => {
  const long = "a".repeat(95000);
  const withReason = (on: string, reason: string) => {
    const base = task();
    return task({ plan: { ...base.plan, nodes: base.plan.nodes.map((n) => (n.id === on ? { ...n, reason } : n)) } });
  };

  it("folds the failure of a failed task and opens it again", () => {
    const t = task({ state: "failed", reason: long });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const alert = screen.getByRole("alert");
    expect(alert.querySelector(".is-folded")?.textContent).toHaveLength(95000);
    fireEvent.click(within(alert).getByRole("button", { name: /^Show all 95,000 characters$/ }));
    expect(alert.querySelector(".is-folded")).toBeNull();
    fireEvent.click(within(alert).getByRole("button", { name: "Show less" }));
    expect(alert.querySelector(".is-folded")?.textContent).toHaveLength(95000);
  });

  it("shows no fold button for a short failed task reason", () => {
    const t = task({ state: "failed", reason: "The agent stopped." });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const alert = screen.getByRole("alert");
    expect(alert.querySelector(".is-folded")).toBeNull();
    expect(within(alert).queryByRole("button", { name: /^Show all/ })).toBeNull();
  });

  it("folds the reason of a step and opens it again", () => {
    const t = withReason("query", long);
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("group", { name: /Graph of/ }).querySelector<HTMLElement>('[data-node="query"]')!);
    const step = screen.getByRole("region", { name: "Step: Filtered query" });
    expect(step.querySelector(".is-folded")?.textContent).toHaveLength(95000);
    fireEvent.click(within(step).getByRole("button", { name: /^Show all 95,000 characters$/ }));
    expect(step.querySelector(".is-folded")).toBeNull();
    fireEvent.click(within(step).getByRole("button", { name: "Show less" }));
    expect(step.querySelector(".is-folded")?.textContent).toHaveLength(95000);
  });

  it("shows no fold button for a short step reason", () => {
    const t = withReason("query", "Stopped for a moment.");
    render(<Detail feed={feedOf([t])} task={t} />);
    fireEvent.click(screen.getByRole("group", { name: /Graph of/ }).querySelector<HTMLElement>('[data-node="query"]')!);
    const step = screen.getByRole("region", { name: "Step: Filtered query" });
    expect(step.querySelector(".is-folded")).toBeNull();
    expect(within(step).queryByRole("button", { name: /^Show all/ })).toBeNull();
  });
});

describe("Activity timeline", () => {
  it("groups unreadable retries with their review and preserves other rounds", () => {
    const t = task({ attempts: ["a", "b", "c"].map(id => ({
      id, node_id: "review", agent: "claude-code", error: id === "a" ? "The review could not be read. Missing results." : "",
    })) });
    t.plan.nodes[3]!.kind = "review";
    const feed = feedOf([t]);
    feed.events = ["a", "b", "c"].flatMap((id, i) =>
      ["attempt.started", "review.checks", "review.blocked"].map((type, j) => ({
        type, id: id + j, cursor: i * 3 + j, task_id: t.id, attempt_id: id, review_round: i,
        node_id: "", actor: "Lana", at: "", message: "", detail: i === 0 && j === 2 ? "stale timeout" : "",
      })));
    render(<Detail task={t} feed={feed} start="activity" />);
    expect(screen.getByText("Review 2 requested changes")).toBeTruthy();
    const row = screen.getByText("Review 1 requested changes").closest("li")!;
    expect(row.parentElement?.children.length).toBe(2);
    fireEvent.click(within(row).getByText("Show details"));
    expect(row.textContent).toContain("Missing results");
    expect(row.textContent).not.toContain("stale timeout");
  });

  it("shows a reviewer request for proof as one handoff to the lead", () => {
    const t = task();
    t.plan.nodes[3]!.kind = "review";
    const feed = feedOf([t]);
    feed.events = ["attempt.started", "review.checks", "question.asked"].map((type, i) => ({
      type, id: String(i), cursor: i + 1, task_id: t.id, attempt_id: "r1", node_id: "review",
      actor: "Lana", at: "", message: "", detail: i === 2 ? "Missing browser capture" : "",
    }));
    render(<Detail task={t} feed={feed} start="activity" />);
    expect(screen.getByText("Review asked the lead to check evidence")).toBeTruthy();
    expect(screen.getByText("Missing browser capture")).toBeTruthy();
    expect(screen.queryByText("Running review checks")).toBeNull();
  });

  it("marks the return to work only while a repair is active", () => {
    const t = task({ repair_pending: true, review_round: 2, done_when: [{ text: "Export works", check: { kind: "review" } }] });
    t.plan.nodes[3]!.kind = "review";
    const { rerender } = render(<Detail task={t} feed={feedOf([t])} />);
    expect(screen.getByText("Review 2 → In Progress")).toBeTruthy();
    expect(screen.getByText("Waiting for fixes")).toBeTruthy();
    expect(screen.getByText("Sent back")).toBeTruthy();
    expect(screen.getByText("Fixing")).toBeTruthy();
    expect(document.querySelector('[data-edge="review>query"]')).toBeTruthy();
    expect(document.querySelector('[data-edge="query>review"]')).toBeNull();
    fireEvent.click(screen.getByText("View feedback"));
    expect(screen.getByText("Export works")).toBeTruthy();
    const views = screen.getByRole("tablist", { name: "Graph view" });
    fireEvent.click(within(views).getByRole("tab", { name: "Graph" }));
    const next = { ...t, state: "reviewing" as const };
    rerender(<Detail task={next} feed={feedOf([next])} />);
    expect(screen.queryByText("Review 2 → In Progress")).toBeNull();
    expect(screen.queryByText("Waiting for fixes")).toBeNull();
    expect(document.querySelector('[data-edge="query>review"]')).toBeTruthy();
  });

  it("keeps a legacy cache failure out of the timeline until its details are opened", () => {
    const t = task();
    const feed = feedOf([t]);
    const detail = 'Step "Frontend" failed after 4 tries: out-of-scope edits detected: web/ui/.npm-cache/_cacache/' + "a".repeat(95000);
    feed.events = [{ id: "error", cursor: 1, task_id: t.id, type: "decision.requested", message: "", detail, node_id: "", actor: "Lana", at: "" }];
    render(<Detail task={t} feed={feed} start="activity" />);
    expect(screen.getByText(/out-of-scope edits detected/).textContent).toMatch(/\.npm-cache\/…$/);
    expect(document.body.textContent).not.toContain("_cacache");
    const toggle = screen.getByRole("button", { name: "Show details" });
    fireEvent.click(toggle);
    expect(screen.getByRole("region", { name: "Activity details" }).textContent).toBe(detail);
    fireEvent.click(screen.getByRole("button", { name: "Hide details" }));
    expect(document.body.textContent).not.toContain("_cacache");
  });

  it("shows recent events first and reveals older events on demand", () => {
    const t = task();
    const feed = feedOf([t]);
    feed.events = Array.from({ length: 23 }, (_, i) => ({
      id: String(i), cursor: i + 1, task_id: t.id, type: "plan.revised", message: "Revision " + i,
      node_id: "", actor: "Lana", at: "",
    }));
    render(<Detail task={t} feed={feed} start="activity" />);
    expect(screen.getByText("Revision 22")).toBeTruthy();
    expect(screen.queryByText("Revision 2")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show older activity (3)" }));
    expect(screen.getByText("Revision 0")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Show older activity/ })).toBeNull();
  });
});
