import { describe, expect, it } from "vitest";
import { normalizeTask } from "../api/orchestration";
import type { Task, TaskArtifact } from "../api/orchestration";
import { COORDINATOR_ID, NODE_W, layoutGraph } from "./task-model";
import {
  FLAT_LIMIT,
  activeSteps,
  canPreview,
  changesNothing,
  consumersOf,
  earlierVersions,
  failureText,
  finalReport,
  firstStep,
  groupLine,
  groupProgress,
  groupState,
  impactSections,
  isGroupId,
  pauseText,
  planDiff,
  planOps,
  progressWords,
  shortDigest,
  shownPlan,
  stepGroups,
  stepProgress,
  strategyText,
  survivor,
} from "./task-plan-model";

const node = (id: string, depends_on: string[] = [], state = "pending", more: object = {}) => ({
  id, title: id, state, assignee: "a", depends_on, ...more,
});

function task(nodes: object[], over: Record<string, unknown> = {}): Task {
  return normalizeTask({ id: "t1", title: "Task", state: "running", revision: 1, coordinator: "lead", plan: { revision: 1, nodes }, ...over });
}

/* A plan of n steps in groups of 20: three branches in each group, joined at
   its end, and the next group starts after that. */
function large(n: number, stateOf: (i: number) => string = () => "pending") {
  return Array.from({ length: n }, (_, i) => {
    const at = i % 20;
    const after = at === 0 ? (i ? [i - 1] : []) : at === 19 ? [i - 1, i - 2, i - 3] : [i - (at <= 3 ? at : 3)];
    return node("n" + i, after.map((k) => "n" + k), stateOf(i), { group: "Group " + Math.floor(i / 20) });
  });
}

const places = (plan: Task["plan"]) =>
  layoutGraph(plan, false, true).nodes.map((n) => [n.id, n.x + n.w / 2, n.y] as const);

describe("stable layout", () => {
  const nodes = [
    node("a"), node("b", ["a"]), node("c", ["a"]), node("d", ["a"]), node("e", ["b", "c"]), node("f", ["d", "e"]),
  ];

  it("moves no step when only states change, also to and from done", () => {
    const before = places(task(nodes).plan);
    for (const state of ["queued", "running", "passed", "failed", "needs_input"]) {
      expect(places(task(nodes.map((n, i) => (i % 2 ? n : { ...n, state }))).plan)).toEqual(before);
    }
  });

  it("puts the coordinator first, parallel steps in one row and lines downwards", () => {
    const layout = layoutGraph(task(nodes).plan, false, true);
    const at = new Map(layout.nodes.map((n) => [n.id, n]));
    expect(Math.min(...layout.nodes.map((n) => n.y))).toBe(at.get(COORDINATOR_ID)!.y);
    expect(new Set(["b", "c", "d"].map((id) => at.get(id)!.y)).size).toBe(1);
    for (const edge of layout.edges) expect(at.get(edge.to)!.y).toBeGreaterThan(at.get(edge.from)!.y);
  });

  it.each([false, true])("keeps card sizes and connectors when a step finishes (compact: %s)", (compact) => {
    const geometry = (state: string) => {
      const plan = task(nodes.map((n) => (n.id === "a" ? { ...n, state } : n))).plan;
      const { nodes: cards, edges } = layoutGraph(plan, compact, true);
      return { cards: cards.map(({ id, x, y, w, h }) => [id, x, y, w, h]), paths: edges.map((e) => e.path) };
    };
    expect(geometry("passed")).toEqual(geometry("running"));
  });

  it("lays out 300 steps fast, without two in one place", () => {
    const plan = task(large(300)).plan;
    const start = performance.now();
    const layout = layoutGraph(plan, false, true);
    expect(performance.now() - start).toBeLessThan(1000);
    const byRow = new Map<number, number[]>();
    for (const n of layout.nodes) byRow.set(n.y, [...(byRow.get(n.y) ?? []), n.x]);
    for (const xs of byRow.values()) {
      xs.sort((a, b) => a - b);
      for (let i = 1; i < xs.length; i++) expect(xs[i]! - xs[i - 1]!).toBeGreaterThanOrEqual(NODE_W);
    }
    expect(Math.min(...layout.nodes.map((n) => n.x))).toBeGreaterThanOrEqual(0);
  });
});

describe("groups", () => {
  it("keeps a small plan flat and a large one grouped", () => {
    expect(stepGroups(task(large(FLAT_LIMIT)).plan)).toEqual([]);
    expect(stepGroups(task(large(100)).plan).map((g) => [g.title, g.nodes.length])).toEqual(
      [0, 1, 2, 3, 4].map((i) => ["Group " + i, 20])
    );
  });

  it("counts every step once, and no group as work", () => {
    const t = task(large(100, (i) => (i < 30 ? "passed" : i === 30 ? "skipped" : "pending")));
    const groups = stepGroups(t.plan);
    expect(t.progress).toEqual({ completed: 30, total: 99 });
    const sum = groups.map(groupProgress).reduce((a, b) => ({ completed: a.completed + b.completed, total: a.total + b.total }));
    expect(sum).toEqual({ completed: 30, total: 99 });
    const drawn = shownPlan(t, groups, new Set());
    expect(drawn.nodes).toHaveLength(5);
    expect(drawn.nodes.every((n) => isGroupId(n.id))).toBe(true);
  });

  it("uses the stage when the lead named no group", () => {
    const nodes = large(40).map((n, i) => ({ ...n, group: "", stage_id: i < 20 ? "dev" : "qa" }));
    expect(stepGroups(task(nodes).plan, [{ id: "dev", name: "Development" }, { id: "qa", name: "Test" }]).map((g) => g.title)).toEqual(["Development", "Test"]);
  });

  it("leads a line across groups to the box of a closed group", () => {
    const t = task(large(100));
    const groups = stepGroups(t.plan);
    const drawn = shownPlan(t, groups, new Set([groups[1]!.id]));
    expect(drawn.nodes.find((n) => n.id === "n20")!.depends_on).toEqual([groups[0]!.id]);
    expect(drawn.nodes.find((n) => n.id === groups[2]!.id)!.depends_on).toEqual(["n39"]);
    expect(drawn.nodes).toHaveLength(24);
  });

  it("cuts a group in parts where two groups need each other", () => {
    const nodes = Array.from({ length: 24 }, (_, i) =>
      node("n" + i, i ? ["n" + (i - 1)] : [], "pending", { group: Math.floor(i / 6) % 2 ? "Design" : "Backend" })
    );
    const t = task(nodes);
    const groups = stepGroups(t.plan);
    expect(groups.map((g) => g.title)).toEqual(["Backend", "Backend · part 2", "Design", "Design · part 2"]);
    const layout = layoutGraph(shownPlan(t, groups, new Set()), false, true);
    expect(new Set(layout.nodes.map((n) => n.y)).size).toBe(5);
  });

  it("never moves a step to another group when its state changes", () => {
    const of = (state: string) => stepGroups(task(large(60, () => state)).plan).map((g) => [g.id, g.nodes.map((n) => n.id)]);
    expect(of("passed")).toEqual(of("pending"));
  });

  it("never hides a failure or a question in a closed group", () => {
    const t = task(large(40, (i) => (i === 5 ? "failed" : i === 7 ? "running" : i < 20 ? "passed" : "pending")), {
      decisions: [{ id: "d1", status: "pending", kind: "question", node_id: "n7" }],
    });
    const [first, second] = stepGroups(t.plan);
    expect(groupState(t, first!)).toBe("needs_input");
    expect(groupLine(t, first!)).toBe("Needs you: n7, Failed: n5");
    expect(firstStep(t, first!)?.id).toBe("n7");
    expect(groupLine(t, second!)).toBe("20 waiting");
  });

  it("groups 400 steps fast", () => {
    const t = task(large(400));
    const start = performance.now();
    shownPlan(t, stepGroups(t.plan), new Set());
    expect(performance.now() - start).toBeLessThan(1000);
  });
});

describe("selection", () => {
  const before = task([node("a"), node("b", ["a"]), node("c", ["b"]), node("d", ["c"])]).plan;

  it("goes to the closest step before one that is gone", () => {
    expect(survivor(before, task([node("a"), node("d", ["a"])]).plan, "c")).toBe("a");
    expect(survivor(before, task([node("a"), node("b"), node("d")]).plan, "c")).toBe("b");
    expect(survivor(before, task([node("z")]).plan, "c")).toBe(COORDINATOR_ID);
  });

  it("knows what waits for a step and what runs", () => {
    expect(consumersOf(before, "b").map((n) => n.id)).toEqual(["c"]);
    expect(activeSteps(task([node("a", [], "running"), node("b", [], "queued"), node("c", ["a"], "reviewing")])).map((n) => n.id)).toEqual(["a", "c"]);
  });
});

describe("plan changes", () => {
  const nodes = [node("a", [], "passed"), node("b", ["a"], "running"), node("r", ["b"], "pending", { kind: "review", role: "reviewer" })];

  it("offers only what the server allows for this step", () => {
    const allowed = task(nodes, { allowed_actions: ["edit_plan"] });
    expect(planOps(task(nodes), allowed.plan.nodes[1]!)).toEqual([]);
    expect(planOps(allowed, allowed.plan.nodes[0]!)).toEqual(["add_after", "add_parallel"]);
    expect(planOps(allowed, allowed.plan.nodes[1]!)).toContain("remove");
    expect(planOps(allowed, allowed.plan.nodes[2]!)).not.toContain("remove");
  });

  it("says the impact in plain words, with kept work as a count", () => {
    const none = { added: [], changed: [], removed: [], dependencies: [], stopped: [], rechecked: [], checks: [], kept: [], needs_owner: [] };
    const ref = (title: string, note = "") => ({ id: title, title, note });
    const parts = impactSections({ ...none, added: [ref("Tests")], stopped: [ref("API", "runs on this laptop")], kept: [ref("Schema")], needs_owner: ["More access"] });
    expect(parts.map((p) => [p.title, p.items, p.tone, p.quiet])).toEqual([
      ["Only you can allow this", ["More access"], "warn", false],
      ["New steps", ["Tests"], "", false],
      ["Running work that stops", ["API: runs on this laptop"], "warn", false],
      ["Work that stays as it is", ["Schema"], "", true],
    ]);
    expect(changesNothing({ ...none, kept: [ref("Schema")] })).toBe(true);
    expect(changesNothing({ ...none, added: [ref("Tests")] })).toBe(false);
  });

  it("reads the impact of a proposed plan from the two plans", () => {
    const next = task([node("a", [], "passed"), node("b", ["a"], "running", { goal: "Other" }), node("t", ["a"]), node("r", ["b", "t"])]).plan;
    const diff = planDiff(task(nodes).plan, next);
    expect(diff.added.map((s) => s.id)).toEqual(["t"]);
    expect(diff.changed.map((s) => s.id)).toEqual(["b"]);
    expect(diff.stopped.map((s) => s.id)).toEqual(["b"]);
    expect(diff.dependencies).toEqual([{ id: "r", title: "r", note: "after b, t" }]);
  });
});

describe("the state of a task and a step", () => {
  it("says how many steps still have to stop", () => {
    const attempts = [
      { id: "1", node_id: "a", state: "canceling" },
      { id: "2", node_id: "b", state: "uncertain" },
      { id: "3", node_id: "c", state: "canceled", ended_at: "2026-12-01T00:00:00Z" },
    ];
    const nodes = [node("a", [], "canceling"), node("b", [], "canceling"), node("c")];
    expect(pauseText(task(nodes, { attempts, pause: { state: "pausing" } }))).toBe("Pausing. Waiting for 2 steps to confirm.");
    expect(pauseText(task(nodes, { attempts, pause: { state: "paused" } }))).toBe("Paused. Nothing runs until you resume it.");
    expect(pauseText(task(nodes))).toBe("");
  });

  it("shows only progress that was counted, and only while the step runs", () => {
    const attempts = [{ id: "1", node_id: "a", state: "running", progress: { done: 3, total: 8, unit: "files" } }, { id: "2", node_id: "b", state: "running", progress: { done: 3 } }];
    const t = task([node("a", [], "running"), node("b", [], "running")], { attempts });
    expect(progressWords(stepProgress(t, t.plan.nodes[0]!)!)).toBe("3 of 8 files");
    expect(stepProgress(t, t.plan.nodes[1]!)).toBeUndefined();
    const over = task([node("a", [], "failed")], { attempts });
    expect(stepProgress(over, over.plan.nodes[0]!)).toBeUndefined();
  });

  it("puts an error code in plain words and keeps an unknown one readable", () => {
    const run = (more: object) => task([node("a")], { attempts: [{ id: "1", node_id: "a", state: "failed", ...more }] }).attempts[0];
    expect(failureText(run({ error_code: "output_missing", error: "No report.md in the folder" }))).toBe("A result it named was not there. No report.md in the folder");
    expect(failureText(run({ error_code: "disk_full" }))).toBe("Disk full");
    expect(failureText(run({}))).toBe("");
  });

  it("names the strategy with its number of workers", () => {
    expect(strategyText({ strategy: "swarm", workers: 4, workers_exact: true })).toBe("Swarm, exactly 4 workers");
    expect(strategyText({ strategy: "swarm", workers: 1 })).toBe("Swarm, at most 1 worker");
    expect(strategyText({})).toBe("Auto");
  });

  it("lists older versions of the same result only", () => {
    const art = (id: string, version: number, valid: boolean, name = "schema") => ({ id, node_id: "a", kind: "contract", name, title: name, version, valid, digest: "sha256:9f2c1e07ab" });
    const t = task([node("a")], { artifacts: [art("1", 1, false), art("2", 2, false), art("3", 3, true), art("4", 1, false, "other")] });
    expect(t.artifacts.map((a) => a.id)).toEqual(["3"]);
    expect(earlierVersions(t, t.artifacts[0]!).map((a) => a.id)).toEqual(["2", "1"]);
    expect(shortDigest(t.artifacts[0]!.digest!)).toBe("9f2c1e0");
    expect(canPreview({ ...t.artifacts[0]!, path: "out/report.pdf" })).toBe(true);
    expect(canPreview({ ...t.artifacts[0]!, path: "out/data.zip" })).toBe(false);
  });

  it("offers a preview only for files that the server opens in the browser", () => {
    const names = (list: string) => list.split(" ").filter((ext) => canPreview({ id: "a", path: "out/file." + ext } as TaskArtifact));
    const open = "pdf png jpg jpeg gif webp mp4 webm mov mp3 wav m4a txt md csv json log";
    expect(names(open).join(" ")).toBe(open);
    expect(names("html htm svg xml js zip docx")).toEqual([]);
  });

  it("reports only what Lana confirmed", () => {
    const t = task([node("a", [], "passed"), node("r", ["a"], "passed", { kind: "review", role: "reviewer", assignee: "rina" })], {
      state: "done",
      usage: { attempts: 2, unknown: 1, input_tokens: 1200, output_tokens: 300, cost_usd: 0.4, steps: {}, agents: {} },
      attempts: [{ id: "1", node_id: "a", state: "passed", result: { outcome: "completed", summary: "The export works.", checks: [{ name: "go test", status: "passed" }] } }],
      checks: [{ id: "c", name: "Tests", state: "passed" }, { id: "d", name: "Lint", state: "failed" }],
    });
    const report = finalReport(t, (name) => name.toUpperCase());
    expect(report.summary).toBe("The export works.");
    expect(report.facts).toContain("1 check passed");
    expect(report.facts).toContain("Reviewed by RINA");
    /* One tool reported nothing, so the sum is only a minimum. */
    expect(report.facts).toContain("Used at least 1,500 tokens, $0.40");
  });
});
