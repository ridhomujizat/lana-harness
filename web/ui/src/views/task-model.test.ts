import { describe, expect, it, vi } from "vitest";
import { normalizeTask } from "../api/orchestration";
import type { Task } from "../api/orchestration";
import {
  pendingDecision,
  COORDINATOR_ID,
  DEFAULT_STAGES,
  NODE_W,
  changedFilesSummary,
  cleanCheckDetail,
  currentLine,
  displayAgentName,
  eventActor,
  eventText,
  eventView,
  isSystemLog,
  timelineEvents,
  isPlanApproval,
  layoutGraph,
  moveItem,
  neighbour,
  nodeActions,
  nodeLine,
  plainReason,
  planSentence,
  progressText,
  resultArtifacts,
  rowsOf,
  stageId,
  stageOf,
  stepOrder,
  summaryText,
  taskChanges,
  taskKey,
  taskOfSession,
  topTasks,
  workRole,
} from "./task-model";

function task(over: Record<string, unknown> = {}): Task {
  return normalizeTask({ id: "t1", title: "Task", state: "running", revision: 1, coordinator: "lead", ...over });
}

const node = (id: string, depends_on: string[] = [], state = "pending", more: object = {}) => ({
  id,
  title: id,
  state,
  assignee: "a",
  depends_on,
  ...more,
});

const PLAN = {
  nodes: [node("design", [], "skipped"), node("query", ["design"], "passed"), node("format", ["design"], "running"), node("review", ["query", "format", "design"])],
  edges: [],
};

describe("graph layout", () => {
  it("puts parallel work side by side and the review below", () => {
    const rows = rowsOf(task({ plan: PLAN }).plan).map((row) => row.map((n) => n.id));
    expect(rows).toEqual([["design"], ["query", "format"], ["review"]]);
  });

  it("centers the coordinator on top and draws every line downwards", () => {
    const layout = layoutGraph(task({ plan: PLAN }).plan);
    const at = new Map(layout.nodes.map((n) => [n.id, n]));
    const root = at.get(COORDINATOR_ID)!;
    expect(root.x + NODE_W / 2).toBe(layout.width / 2);
    expect(Math.min(...layout.nodes.map((n) => n.y))).toBe(root.y);
    expect(at.get("query")!.y).toBe(at.get("format")!.y);
    for (const edge of layout.edges) expect(at.get(edge.to)!.y).toBeGreaterThan(at.get(edge.from)!.y);
  });

  it("links the coordinator to entry steps only, as a drawing", () => {
    const visual = layoutGraph(task({ plan: PLAN }).plan).edges.filter((e) => e.look === "visual");
    expect(visual.map((e) => e.to)).toEqual(["design"]);
  });

  it("leads a long line past the row between, not through a step", () => {
    const nodes = [node("design", [], "skipped"), node("start"), node("query", ["start"]), node("format", ["start"]), node("review", ["query", "format", "design"])];
    const layout = layoutGraph(task({ plan: { nodes, edges: [] } }).plan);
    const long = layout.edges.find((e) => e.from === "design" && e.to === "review")!;
    const middle = layout.nodes.filter((n) => n.row === 2);
    /* Each vertical part that crosses the middle row must miss its steps. */
    const xs = [...long.path.matchAll(/H(-?[\d.]+)/g)].map((m) => Number(m[1]));
    const right = Math.max(...middle.map((n) => n.x + NODE_W));
    expect(Math.max(...xs)).toBeGreaterThan(right - 8);
    expect(long.look).toBe("skipped");
  });

  it("draws no line where the way already leads through another step", () => {
    const lines = layoutGraph(task({ plan: PLAN }).plan).edges.map((e) => e.id);
    expect(lines).not.toContain("design>review");
    expect(lines).toEqual(expect.arrayContaining(["design>query", "query>review", "format>review"]));
  });

  it("keeps sibling places when active or waiting states change", () => {
    const before = layoutGraph(task({ plan: PLAN }).plan).nodes.map((n) => [n.id, n.x, n.y]);
    const nodes = PLAN.nodes.map((n) => (n.state === "skipped" ? n : { ...n, state: "passed" }));
    expect(layoutGraph(task({ plan: { nodes } }).plan).nodes.map((n) => [n.id, n.x, n.y])).toEqual(before);
  });

  it("renders skipped steps as smaller pills and marks passed paths as taken", () => {
    const layout = layoutGraph(task({ plan: PLAN }).plan);
    const byId = new Map(layout.nodes.map((n) => [n.id, n]));
    expect(byId.get("design")!.h).toBeLessThan(byId.get("query")!.h);
    expect(layout.edges.find((e) => e.from === "design" && e.to === "query")?.taken).toBe(true);
    expect(layout.edges.find((e) => e.from === "format" && e.to === "review")?.taken).toBe(false);
  });

  it("survives a cycle and an edge to a missing step", () => {
    const plan = task({ plan: { nodes: [node("a", ["b"]), node("b", ["a", "ghost"])], edges: [{ from: "x", to: "a" }] } }).plan;
    expect(stepOrder(plan)).toHaveLength(2);
    expect(layoutGraph(plan).nodes).toHaveLength(3);
  });

  it("moves between steps with the arrow keys", () => {
    const layout = layoutGraph(task({ plan: PLAN }).plan);
    expect(neighbour(layout, COORDINATOR_ID, "ArrowDown")).toBe("design");
    expect(neighbour(layout, "query", "ArrowRight")).toBe("format");
    expect(neighbour(layout, "format", "ArrowDown")).toBe("review");
    expect(neighbour(layout, "review", "ArrowDown")).toBeNull();
  });
});

describe("status text", () => {
  it("never calls zero applicable steps complete", () => {
    expect(progressText({ completed: 0, total: 0 })).toBe("No applicable steps");
    expect(progressText({ completed: 1, total: 2 })).toBe("1 of 2 steps");
  });

  it("names the live steps, then a decision before anything else", () => {
    expect(currentLine(task({ plan: PLAN }), () => "Rina")).toBe("Rina: format");
    expect(currentLine(task({ plan: PLAN, decisions: [{ id: "d", title: "Publish now?" }] }))).toBe("Publish now?");
  });

  it("formats display names, plain reasons, node status lines and plan sentences", () => {
    expect(displayAgentName("claude-code")).toBe("Claude Code");
    expect(displayAgentName("lana-rina")).toBe("Rina");
    expect(displayAgentName("rina", () => "Rina Park")).toBe("Rina Park");
    expect(plainReason('Claude Code binary "claude" is not installed on PATH')).toBe("Claude Code is not installed");
    const t = task({
      plan: {
        nodes: [
          node("code", [], "pending", { assignee: "claude-code", title: "Code" }),
          node("review", ["code"], "pending", { assignee: "lana", role: "reviewer", title: "Review" }),
        ],
      },
      decisions: [{ id: "d", action: "approve_plan", reason: "Ask first policy requires plan approval before dispatching workers" }],
    });
    expect(isPlanApproval(t.decisions[0]!)).toBe(true);
    expect(planSentence(t, displayAgentName)).toBe("Claude Code will do the work, then Lana checks it.");
    expect(nodeLine(t, t.plan.nodes[1]!)).toBe("Waiting for Code");
  });

  it("phrases same-agent worker and reviewer as a separate session", () => {
    const t = task({
      plan: {
        nodes: [
          node("work", [], "pending", { assignee: "claude-code", title: "In Progress" }),
          node("review", ["work"], "pending", { assignee: "claude-code", role: "reviewer", title: "Review" }),
        ],
      },
    });
    expect(planSentence(t, displayAgentName)).toBe("Claude Code will do the work, then check it in a separate session.");
  });

  it("prefers task key and falls back to short id", () => {
    expect(taskKey(task({ id: "task_06hb19bms699h4jn313", key: "NL-1" }))).toBe("NL-1");
    expect(taskKey(task({ id: "task_06hb19bms699h4jn313" }))).toBe("4jn313");
  });

  it("strips machine verdict markers from review check details", () => {
    expect(cleanCheckDetail("VERDICT: ACCEPTED. File checked.")).toBe("File checked.");
    expect(cleanCheckDetail("VERDICT: REJECTED: missing test")).toBe("Missing test");
    expect(cleanCheckDetail("VERDICT: ACCEPTED")).toBe("");
    expect(cleanCheckDetail("61 passed")).toBe("61 passed");
    expect(cleanCheckDetail("Missing evidence: image: Login page (evr_06HB); text: Test log (evr_07AB)")).toBe("Missing proof: Login page; Test log");
  });

  it("resolves verified candidate changes and falls back to the last step worktree", () => {
    const verified = task({
      candidate_worktree: "/tmp/wt-final",
      candidate_branch: "lana/task-final",
      candidate_ref: "abc1234",
      changed_files: ["a.ts", "b.ts", "c.ts", "d.ts", "e.ts"],
      attempts: [
        { id: "a1", node_id: "work", sequence: 1, worktree: "/tmp/wt-1", branch: "lana/wt-1" },
        { id: "a2", node_id: "review", sequence: 1, worktree: "/tmp/wt-2", branch: "lana/wt-2" },
      ],
    });
    const changes = taskChanges(verified)!;
    expect(changes.worktree).toBe("/tmp/wt-final");
    expect(changes.branch).toBe("lana/task-final");
    expect(changes.attempt?.worktree).toBe("/tmp/wt-final");
    expect(changedFilesSummary(changes.files)).toEqual({
      title: "5 files changed",
      detail: "a.ts, b.ts, c.ts, +2 more",
    });
    expect(changedFilesSummary(["only.ts"])).toEqual({
      title: "1 file changed",
      detail: "only.ts",
    });

    const fallback = task({
      plan: {
        nodes: [node("work", [], "passed"), node("review", ["work"], "passed")],
      },
      attempts: [
        { id: "a1", node_id: "work", sequence: 1, worktree: "/tmp/wt-work", branch: "b-work" },
        { id: "a2", node_id: "review", sequence: 1, worktree: "/tmp/wt-review", branch: "b-review" },
      ],
    });
    expect(taskChanges(fallback)?.worktree).toBe("/tmp/wt-review");
  });
});

describe("summaryText", () => {
  it("reads the same block when a model labels it json, and leaves other json alone", () => {
    expect(summaryText('```json\n{\n  "delivered": ["A"],\n  "left_out": [],\n  "added": []\n}\n```')).toBe("A");
    expect(summaryText('```json\n{"port": 80}\n```')).toContain('"port"');
  });

  it("turns a lana-result block into plain lines", () => {
    const raw = '```lana-result\n{"delivered":["A","B"],"left_out":["C",{"item":"D","reason":"blocked"}],"added":["E","F"]}\n```';
    expect(summaryText(raw)).toBe("A; B\nNot done: C\nNot done: D (blocked)\nAlso added: E; F");
  });

  it("keeps the text around the block after the delivered line", () => {
    const raw = 'Before\n```lana-result\n{"delivered":["A"],"left_out":[],"added":[]}\n```\nAfter';
    expect(summaryText(raw)).toBe("A\nBefore\nAfter");
  });

  it("drops broken JSON and keeps the rest", () => {
    expect(summaryText('Before\n```lana-result\n{not json}\n```\nAfter')).toBe("Before\nAfter");
  });

  it("drops a cut-off block that has no closing fence", () => {
    expect(summaryText('Before\n```lana-result\n{"delivered":["A"]')).toBe("Before");
    expect(summaryText('```lana-result\n{"delivered":')).toBe("");
  });

  it("leaves text without a block exactly as it is", () => {
    const plain = "Plain text\nwith lines  ";
    expect(summaryText(plain)).toBe(plain);
  });

  it("ignores non-string entries", () => {
    const raw = '```lana-result\n{"delivered":[1,"A",null],"left_out":[{"item":2},{"item":"X"},"Y"],"added":[true,"Z"]}\n```';
    expect(summaryText(raw)).toBe("A\nNot done: X\nNot done: Y\nAlso added: Z");
  });
});

describe("nodeLine running and waiting steps", () => {
  it("shows when a running step started, not its goal", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-26T12:00:00Z"));
    try {
      const t = task({
        plan: { nodes: [node("work", [], "running", { goal: "Do the whole job", title: "Work" })] },
        attempts: [{ id: "a1", node_id: "work", sequence: 1, state: "running", started_at: "2026-12-26T11:57:00Z" }],
      });
      expect(nodeLine(t, t.plan.nodes[0]!)).toBe("Started 3m ago");
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps activity first for a running step", () => {
    const t = task({
      plan: { nodes: [node("work", [], "running", { activity: "go test ./..." })] },
      attempts: [{ id: "a1", node_id: "work", sequence: 1, state: "running", started_at: "2026-12-26T11:57:00Z" }],
    });
    expect(nodeLine(t, t.plan.nodes[0]!)).toBe("go test ./...");
  });

  it("says Running when the running step has no start time", () => {
    const t = task({ plan: { nodes: [node("work", [], "running", { title: "Work" })] } });
    expect(nodeLine(t, t.plan.nodes[0]!)).toBe("Running");
  });

  it("names the step titles a waiting step waits for", () => {
    const t = task({
      plan: {
        nodes: [
          node("core", [], "running", { title: "Core akun, build.sh dan Info.plist" }),
          node("next", ["core"], "pending", { reason: "waiting for core (running)" }),
        ],
      },
    });
    expect(nodeLine(t, t.plan.nodes[1]!)).toBe("Waiting for Core akun, build.sh dan Info.plist");
  });

  it("joins several known steps with joinNames", () => {
    const t = task({
      plan: {
        nodes: [
          node("a", [], "running", { title: "Core akun" }),
          node("b", [], "running", { title: "build.sh" }),
          node("next", ["a", "b"], "pending", { reason: "waiting for a (running), b (running)" }),
        ],
      },
    });
    expect(nodeLine(t, t.plan.nodes[2]!)).toBe("Waiting for Core akun and build.sh");
  });

  it("keeps plainReason when the waiting id is not in the plan", () => {
    const t = task({
      plan: { nodes: [node("next", [], "pending", { reason: "waiting for ghost (running)" })] },
    });
    expect(nodeLine(t, t.plan.nodes[0]!)).toBe(plainReason("waiting for ghost (running)"));
  });

  it("shows a passed step summary without the lana-result block", () => {
    const t = task({
      plan: { nodes: [node("work", [], "passed")] },
      attempts: [
        {
          id: "a1",
          node_id: "work",
          sequence: 1,
          state: "passed",
          summary: 'Fixed it.\n```lana-result\n{"delivered":["Parser fixed"],"left_out":[],"added":[]}\n```',
          ended_at: "2026-12-26T11:57:00Z",
        },
      ],
    });
    const line = nodeLine(t, t.plan.nodes[0]!);
    expect(line).toBe("Parser fixed");
    expect(line).not.toContain("```");
    expect(line).not.toContain("{");
  });
});

describe("resultArtifacts", () => {
  it("drops the verified-changes artifact by id, kind, title or name and keeps the rest", () => {
    const verified = { id: "verified_changes", kind: "verified_changes", title: "Changes", node_id: "", detail: "/tmp/wt" };
    const backendVerified = {
      id: "art_06HB2OWR43",
      kind: "code",
      name: "verified_changes",
      title: "verified_changes",
      node_id: "",
      detail: "Verified changes preserved for inspection at /private/tmp/wt",
    };
    const report = { id: "report", kind: "report", title: "Report", node_id: "", detail: "ok" };
    expect(resultArtifacts([verified, backendVerified, report])).toEqual([report]);
    expect(resultArtifacts([{ ...report, id: "verified_changes" }])).toEqual([]);
    expect(resultArtifacts([{ ...report, kind: "verified_changes" }])).toEqual([]);
    expect(resultArtifacts([{ ...report, title: "verified_changes" }])).toEqual([]);
    expect(resultArtifacts([{ ...report, name: "verified_changes" }])).toEqual([]);
  });
});

describe("stages", () => {
  const state = (s: string, stage_id = "elsewhere") => stageOf(task({ state: s, stage_id }), DEFAULT_STAGES);

  it("has the exact default labels in order", () => {
    expect(DEFAULT_STAGES.map((s) => s.name)).toEqual(["Todo", "In Progress", "Review", "Need You", "Done"]);
  });

  it("trusts the server's stage and maps the state only without one", () => {
    expect(state("needs_input", "review")).toBe("review");
    expect(state("queued")).toBe("in_progress");
    expect(state("reviewing")).toBe("review");
    expect(state("failed")).toBe("need_you");
    expect(stageOf(task({ state: "done", stage_id: "gone" }), [{ id: "first" }])).toBe("first");
  });

  it("knows which role the daemon fills in a stage", () => {
    const role = (kind: string, name: string) => workRole({ id: "s", name, skip_when: "", gates: [], extra: { kind } });
    expect(["todo", "need_you", "done"].map((kind) => role(kind, "Review"))).toEqual([null, null, null]);
    expect(role("in_progress", "In Progress")).toBe("worker");
    expect(role("review", "Check")).toBe("reviewer");
    expect(role("custom", "Brand Review")).toBe("reviewer");
  });

  it("makes stable unique stage IDs and reorders without losing one", () => {
    const stages = [{ id: "code", name: "Code", skip_when: "", gates: [], extra: {} }];
    expect(stageId("Code", stages)).toBe("code_2");
    expect(stageId("!!!", stages)).toBe("stage");
    expect(moveItem(["a", "b", "c"], 2, 0)).toEqual(["c", "a", "b"]);
    expect(moveItem(["a"], 0, 1)).toEqual(["a"]);
  });
});

describe("controls", () => {
  const running = node("n", [], "running");
  const first = (over: Record<string, unknown>) => {
    const t = task({ plan: { nodes: [running] }, ...over });
    return nodeActions(t, t.plan.nodes[0]!);
  };

  it("shows only what the server allows", () => {
    expect(first({ allowed_actions: [] })).toEqual([]);
    expect(first({ allowed_actions: ["steer", "stop_attempt", "retry"] })).toEqual(["steer", "stop_attempt"]);
  });

  it("lets an attempt narrow the task's actions", () => {
    expect(first({ allowed_actions: ["steer", "take_over"], attempts: [{ id: "a", node_id: "n", allowed_actions: ["steer"] }] })).toEqual(["steer"]);
  });

  it("offers Give back, not Steer, while the owner has the input", () => {
    const attempts = [{ id: "a", node_id: "n", input_owner: "owner" }];
    expect(first({ allowed_actions: ["steer", "take_over", "give_back"], attempts })).toEqual(["give_back"]);
  });

  it("retries a waiting step only when no decision asks for the answer", () => {
    const over = { plan: { nodes: [node("n", [], "needs_input")] }, allowed_actions: ["retry"] };
    const actions = (t: Task) => nodeActions(t, t.plan.nodes[0]!);
    expect(actions(task(over))).toEqual(["retry"]);
    expect(actions(task({ ...over, decisions: [{ id: "d", title: "Which one?" }] }))).toEqual([]);
  });
});

describe("eventText", () => {
  it("says what happened and why, also for an event it does not know", () => {
    expect(eventText({ type: "node.skipped", message: "", detail: "No visual change" })).toBe("Skipped a step: No visual change");
    expect(eventText({ type: "worktree.cleaned_up", message: "" })).toBe("Worktree cleaned up");
  });
});

describe("task lookup", () => {
  it("prefers the open task of a session", () => {
    const old = task({ id: "old", state: "done", source_session_id: "s", created_at: "2026-12-26T03:00:00Z" });
    const open = task({ id: "open", source_session_id: "s", created_at: "2026-12-26T01:00:00Z" });
    expect(taskOfSession([old, open], "s")?.id).toBe("open");
    expect(taskOfSession([old, open], "other")).toBeNull();
  });

  it("shows a child whose parent is not here", () => {
    const list = [task({ id: "p" }), task({ id: "c", parent_task_id: "p" }), task({ id: "orphan", parent_task_id: "gone" })];
    expect(topTasks(list).map((t) => t.id)).toEqual(["p", "orphan"]);
  });
});

describe("open questions", () => {
  it("shows the newest of several questions about one step", () => {
    const ask = (id: string, node_id: string, status = "pending") => ({ id, node_id, status, kind: "review_unclear", choices: ["retry"] });
    const of = (...decisions: unknown[]) => pendingDecision(normalizeTask({ id: "t", title: "T", decisions } as never))?.id;
    expect(of(ask("old", "review"), ask("new", "review"), ask("other", "app"))).toBe("new");
    expect(of(ask("old", "review"), ask("done", "review", "resolved"))).toBe("old");
    expect(of()).toBeUndefined();
  });
});

describe("activity of a step", () => {
  it("shows the lead as the coordinator, and Lana's own notes as log lines", () => {
    const t = task({ coordinator: "dev-lana" });
    const at = (type: string, actor: string, extra = {}) => ({ type, actor, message: "", node_id: "", ...extra });
    expect(eventActor(at("question.answered", "The lead"), t)).toBe("dev-lana");
    expect(isSystemLog("resource.queued", "Lana")).toBe(true);
    expect(isSystemLog("decision.requested", "Lana")).toBe(false);
    expect(isSystemLog("attempt.started", "dev-lana")).toBe(false);
    expect(eventView(at("attempt.started", "Lana", { node_id: "answer_dec_1" }), t).title).toBe("Started to read a question");
  });

  it("keeps the instructions for the lead out of a question", () => {
    const t = task({ plan: { nodes: [node("a", [], "failed", { assignee: "command-code" })] } });
    const asked = { type: "question.asked", message: "", node_id: "a", detail: "command-code failed 1 times: Terminated.\n\nWhat must the worker do differently? Identify the cause." };
    expect(eventView(asked, t, () => "Command Code").detail).toBe("Command Code failed: Terminated.");
  });

  const event = (type: string, node_id: string, more = {}) => ({ type, node_id, message: "", actor: "Lana", ...more });

  it("shows one line for a wait in the queue, and a new one for a later wait", () => {
    const events = [
      event("resource.queued", "a"), event("resource.queued", "b"), event("resource.queued", "a"),
      event("attempt.session_bound", "a", { quiet: true }), event("attempt.started", "a"), event("resource.queued", "b"), event("resource.queued", "a"),
    ];
    expect(timelineEvents(events).map((e) => e.type + " " + e.node_id)).toEqual([
      "resource.queued a", "resource.queued b", "attempt.started a", "resource.queued a",
    ]);
  });

  it("names the agent that ran the step, and Lana for the queue", () => {
    const t = task({ attempts: [{ id: "att_1", node_id: "a", executor: "command-code", profile_id: "deepseek-flash" }] });
    expect(eventActor(event("attempt.completed", "a", { attempt_id: "att_1" }), t)).toBe("deepseek-flash");
    expect(eventActor(event("resource.queued", "a"), t)).toBe("Lana");
    expect(eventView(event("resource.queued", "a", { detail: "queued: waiting for device pressure to recover (cpu 145%, ram 4096 MB)" }), t).detail)
      .toBe("This computer is busy. The step starts when the load drops");
  });
});
