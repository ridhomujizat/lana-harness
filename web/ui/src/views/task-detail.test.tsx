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
    const advanced = document.querySelector("details.tk-advanced")!;
    expect(advanced.querySelector(`[data-tip-compact="${longBranch}"]`)).not.toBeNull();
    expect(advanced.querySelector(`[data-tip-compact="${longPath}"]`)).not.toBeNull();
  });
});

describe("Overview results", () => {
  const verified = { id: "verified_changes", kind: "verified_changes", title: "Verified changes", detail: "/tmp/wt/task_csv" };
  const report = { id: "notes", kind: "report", title: "Test report", detail: "61 passed" };

  it("leaves the verified-changes artifact out of Results", () => {
    const t = task({ artifacts: [verified, report] });
    render(<Detail feed={feedOf([t])} task={t} start="overview" />);
    const results = screen.getByRole("region", { name: "Results" });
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
    expect(within(results).getByText("Test report")).toBeTruthy();
    expect(within(results).getByText("61 passed")).toBeTruthy();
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
