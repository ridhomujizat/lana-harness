import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  applyBoard,
  artifactURL,
  createTask,
  createTrigger,
  decideTask,
  deleteTrigger,
  fireTrigger,
  importBoard,
  isCursorExpired,
  isStale,
  isTasksUnavailable,
  listChoices,
  listTaskEvents,
  listTasks,
  listTriggers,
  normalizeBoard,
  normalizeSettings,
  normalizeTask,
  patchOrchestrationSettings,
  previewTaskAction,
  runTaskAction,
  scopeBase,
  setTriggerEnabled,
  unclearQuestion,
} from "./orchestration";
import type { TaskScope } from "./orchestration";
import { ApiError } from "./client";

const PROJECT: TaskScope = { kind: "project", id: "post men" };
const SPACE: TaskScope = { kind: "workbench", spaceId: "space_notes" };

const fetchMock = vi.fn();

function reply(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function sent(index = 0): { method: string; path: string; body: Record<string, unknown> } {
  const [path, init] = fetchMock.mock.calls[index] as [string, RequestInit];
  return { method: String(init.method), path, body: init.body ? JSON.parse(String(init.body)) : {} };
}

const WIRE_TASK = {
  id: "task_csv",
  title: "Export CSV",
  brief: "Add a CSV export",
  state: "running",
  stage_id: "in_progress",
  revision: 12,
  coordinator: "claude-code",
  plan: {
    nodes: [
      { id: "design", title: "Design", state: "skipped", assignee: "", reason: "No visual change", depends_on: [] },
      { id: "query", title: "Query", state: "passed", assignee: "claude-code", depends_on: ["design"] },
      { id: "format", title: "Format", state: "running", assignee: "lana-rina", depends_on: ["design"] },
    ],
    edges: [{ from: "design", to: "query" }],
  },
  attempts: [],
  decisions: [],
  allowed_actions: ["steer", "cancel", "launch_rocket"],
  progress: { completed: 1, total: 2 },
};

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("orchestration scopes", () => {
  it("uses the project and space bases of the contract", () => {
    expect(scopeBase(PROJECT)).toBe("/v1/projects/post%20men");
    expect(scopeBase(SPACE)).toBe("/v1/workbench/spaces/space_notes");
    expect(scopeBase({ ...SPACE, device: "studio" })).toBe("/v1/devices/studio/api/workbench/spaces/space_notes");
  });

  it("lists tasks and events as JSON with a cursor", async () => {
    fetchMock.mockResolvedValueOnce(reply({ tasks: [WIRE_TASK], cursor: 7 }));
    fetchMock.mockResolvedValueOnce(
      reply({
        events: [
          { id: "e8", cursor: 8, type: "node.skipped", task_id: "task_csv", actor: "owner:local", data: { node_id: "design", reason: "No visual change" } },
        ],
        cursor: 8,
      })
    );
    const list = await listTasks(SPACE);
    expect(list.cursor).toBe(7);
    expect(list.tasks[0]?.title).toBe("Export CSV");
    /* The server hides these by default; the views hide them themselves. */
    expect(sent().path).toBe("/v1/workbench/spaces/space_notes/tasks?include_canceled=1&show_children=1");
    const events = await listTaskEvents(SPACE, 7);
    expect(events).toMatchObject({
      cursor: 8,
      events: [{ id: "e8", task_id: "task_csv", node_id: "design", actor: "You", detail: "No visual change" }],
    });
    expect(sent(1).path).toBe("/v1/workbench/spaces/space_notes/tasks/events?after=7");
  });

  it("says what an event of a Project task is about", async () => {
    const wire: [string, object, string][] = [
      ["plan.revised", { summary: "Adds \"Docs\".", reason: "The owner asked" }, "Adds \"Docs\". The owner asked"],
      ["task.priority_changed", { priority: "high" }, "High"],
      /* Auto is saved as nothing. */
      ["task.strategy_changed", { strategy: "", workers: 3 }, "Auto, at most 3 workers"],
      ["artifact.restored", { name: "notes", version: 3 }, "notes (version 3)"],
      ["input.rejected", { input: "schema", version: 2, reason: "No id column" }, "schema (version 2): No id column"],
      ["knowledge.saved", { notes: ["n1", "n2"] }, "2 notes of this project"],
      ["attempt.fallback", { reason: "The first account has no quota" }, "The first account has no quota"],
    ];
    fetchMock.mockResolvedValueOnce(reply({ events: wire.map(([type, data], i) => ({ id: "e" + i, cursor: i + 1, type, data })), cursor: 9 }));
    const { events } = await listTaskEvents(PROJECT, 0);
    expect(events.map((e) => e.detail)).toEqual(wire.map((w) => w[2]));
  });

  it("asks for a new snapshot when the server forgot the cursor", async () => {
    fetchMock.mockResolvedValueOnce(reply({ events: [], cursor: 90, resync_required: true }));
    await expect(listTaskEvents(SPACE, 7)).rejects.toSatisfy(isCursorExpired);
  });
});

describe("normalizeTask", () => {
  it("keeps known actions only and survives missing lists", () => {
    const task = normalizeTask(WIRE_TASK);
    expect(task.allowed_actions).toEqual(["steer", "cancel"]);
    expect(task.checks).toEqual([]);
    const bare = normalizeTask({ id: "t", state: "sleeping" });
    expect(bare.state).toBe("unknown");
    expect(bare.plan.nodes).toEqual([]);
  });

  it("does not count skipped steps when the server sends no progress", () => {
    expect(normalizeTask({ ...WIRE_TASK, progress: undefined }).progress).toEqual({ completed: 1, total: 2 });
  });

  it("reads a decision as pending until it has a response", () => {
    const task = normalizeTask({
      ...WIRE_TASK,
      decisions: [
        { id: "d1", title: "Publish?" },
        { id: "d2", title: "Merge?", response: "approve" },
      ],
    });
    expect(task.decisions.map((d) => d.pending)).toEqual([true, false]);
  });

  it("normalizes a proposed done_when list and the open items of a decision", () => {
    const items = [
      { id: "dw_1", text: "Keep commas", source: "owner", check: { kind: "review" }, status: "open" },
      { id: "dw_2", text: "Screens match", source: "agent", check: { kind: "evidence", evidence_kind: "image" }, status: "open" },
    ];
    const task = normalizeTask({
      ...WIRE_TASK,
      done_when: items,
      decisions: [
        { id: "d1", action: "done_when_change", done_when: items },
        { id: "d2", action: "done_when_owner", reason: "Confirm the remaining items.", open_item_ids: ["dw_2"] },
      ],
    });
    expect(task.decisions[0]?.done_when).toEqual(task.done_when);
    expect(task.decisions[1]).toMatchObject({
      title: "Confirm these results",
      open_item_ids: ["dw_2"],
    });
  });

  it("turns decision codes into words and drops an answer that needs a chosen agent", () => {
    const task = normalizeTask({
      ...WIRE_TASK,
      decisions: [
        { id: "d1", action: "resolve_unavailable_tool", status: "pending", choices: ["wait", "sign_in", "reassign"] },
        { id: "d2", action: "approve_plan", status: "invalidated", choices: ["approve"] },
      ],
    });
    expect(task.decisions[0]).toMatchObject({ title: "The agent for this step is not available", pending: true });
    expect(task.decisions[0]?.choices.map((c) => c.id)).toEqual(["wait", "sign_in"]);
    expect(task.decisions[1]?.pending).toBe(false);
  });

  it("reads an attempt, a check and a result the way the daemon stores them", () => {
    const task = normalizeTask({
      ...WIRE_TASK,
      parent_task_id: "task_root",
      attempts: [
        {
          id: "a1",
          node_id: "format",
          executor: "lana",
          profile_id: "lana-rina",
          state: "completed",
          external_session_id: "s7",
          usage: { input_tokens: 1200, output_tokens: 300, cost_usd: 0.05 },
        },
        { id: "a2", node_id: "query", executor: "codex", profile_id: "codex", state: "uncertain" },
      ],
      checks: [{ id: "c1", name: "go test", status: "invalidated", observed: "ok" }],
      artifacts: [
        { id: "old", title: "Draft", valid: false },
        { id: "new", title: "Final", producer_node: "format", valid: true },
      ],
    });
    expect(task.parent_id).toBe("task_root");
    expect(task.attempts[0]).toMatchObject({
      agent: "rina",
      state: "passed",
      session_id: "s7",
      session_kind: "chat",
      usage: "1,500 tokens, $0.05",
    });
    expect(task.attempts[1]).toMatchObject({ agent: "codex", state: "needs_input", session_kind: "workbench" });
    expect(task.checks[0]).toMatchObject({ state: "pending", detail: expect.stringContaining("must run again") });
    expect(task.artifacts.map((a) => a.id)).toEqual(["new"]);
  });
});

describe("mutations", () => {
  it("creates a standalone task without any project or board", async () => {
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    await createTask(SPACE, { title: "Export CSV", brief: "Add it" });
    const { method, path, body } = sent();
    expect(method + " " + path).toBe("POST /v1/workbench/spaces/space_notes/tasks");
    expect(body).toEqual({ title: "Export CSV", brief: "Add it", command_id: expect.any(String) });
  });

  it("links a conversation through activate, unless the owner chose how it runs", async () => {
    fetchMock.mockImplementation(() => Promise.resolve(reply({ command_id: "c", task: WIRE_TASK })));
    const input = { title: "Export CSV", brief: "Add it", source_session_id: "s1" };
    expect((await createTask(SPACE, input)).id).toBe("task_csv");
    expect(sent().path).toBe("/v1/workbench/spaces/space_notes/tasks/activate");
    expect(sent().body).toMatchObject({ source_session_id: "s1", title: "Export CSV", goal: "Add it", manual_convert: true });
    await createTask(SPACE, { ...input, autonomy: "ask_first" });
    expect(sent(1).path).toBe("/v1/workbench/spaces/space_notes/tasks");
    expect(sent(1).body).toMatchObject({ source_session_id: "s1", autonomy: "ask_first" });
  });

  it("sends a plan change in words in its own field", async () => {
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    await runTaskAction(SPACE, normalizeTask(WIRE_TASK), { action: "revise_plan", message: "Skip the review", preview_id: "p1" });
    expect(sent().body).toMatchObject({ action: "revise_plan", chat_instruction: "Skip the review", preview_id: "p1" });
    expect(sent().body).not.toHaveProperty("message");
  });

  it("follows a 202 receipt to the task", async () => {
    fetchMock.mockResolvedValueOnce(reply({ command_id: "c", task_id: "task_csv" }, 202));
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    const task = await createTask(SPACE, { title: "a", brief: "b" });
    expect(task.id).toBe("task_csv");
    expect(sent(1)).toMatchObject({ method: "GET", path: "/v1/workbench/spaces/space_notes/tasks/task_csv" });
  });

  it("repeats the command ID after a lost reply, and only then", async () => {
    const task = normalizeTask(WIRE_TASK);
    fetchMock.mockRejectedValueOnce(new TypeError("offline"));
    fetchMock.mockImplementation(() => Promise.resolve(reply(WIRE_TASK)));
    await expect(runTaskAction(PROJECT, task, { action: "retry" })).rejects.toMatchObject({ status: 0 });
    await runTaskAction(PROJECT, task, { action: "retry" });
    await runTaskAction(PROJECT, task, { action: "retry" });
    const ids = [0, 1, 2].map((i) => sent(i).body.command_id);
    expect(ids[1]).toBe(ids[0]);
    expect(ids[2]).not.toBe(ids[1]);
    expect(sent().body.expected_revision).toBe(12);
  });

  it("uses a new command ID after the server refused one", async () => {
    const task = normalizeTask(WIRE_TASK);
    fetchMock.mockResolvedValueOnce(reply({ error: { code: "stale_revision", message: "Changed" } }, 409));
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    await expect(runTaskAction(PROJECT, task, { action: "retry" })).rejects.toSatisfy(isStale);
    await runTaskAction(PROJECT, task, { action: "retry" });
    expect(sent(1).body.command_id).not.toBe(sent(0).body.command_id);
  });

  it("previews without a command ID, because a preview changes nothing", async () => {
    const warnings = ["review is still required", "active attempt att_1 on node format will stop"];
    fetchMock.mockResolvedValueOnce(
      reply({ preview_id: "p1", warnings, affected_tasks: ["t2"], details: { blocked_by: { gate_id: "review" } } })
    );
    fetchMock.mockResolvedValueOnce(reply({ preview_id: "p2", warnings, affected_tasks: [] }));
    const input = { action: "move", stage_id: "done" } as const;
    const impact = await previewTaskAction(PROJECT, normalizeTask(WIRE_TASK), input);
    expect(sent().body).toEqual({ action: "move", stage_id: "done", expected_revision: 12 });
    expect(impact).toMatchObject({
      preview_id: "p1",
      blockers: ["Review is still required"],
      consequences: ["The running step format will stop"],
      tasks: [{ id: "t2" }],
    });
    /* Without blocked_by a warning is a consequence, not a refusal. */
    const open = await previewTaskAction(PROJECT, normalizeTask(WIRE_TASK), input);
    expect(open.blockers).toEqual([]);
    expect(open.consequences).toHaveLength(2);
  });

  it("reads the impact of a plan change", async () => {
    fetchMock.mockResolvedValueOnce(reply({ preview_id: "p1", impact: { added: [{ id: "x", title: "Tests" }], stopped: [{ id: "format" }], needs_owner: ["More access"] } }));
    const impact = await previewTaskAction(PROJECT, normalizeTask(WIRE_TASK), { action: "edit_plan", edits: [{ op: "add_after", node_id: "format", step: { title: "Tests" } }] });
    expect(sent().body).toEqual({ action: "edit_plan", edits: [{ op: "add_after", node_id: "format", step: { title: "Tests" } }], expected_revision: 12 });
    expect(impact.preview_id).toBe("p1");
    expect(impact.plan).toMatchObject({ added: [{ id: "x", title: "Tests" }], stopped: [{ id: "format", title: "format" }], removed: [], needs_owner: ["More access"] });
  });

  it("asks back only for an unclear change", () => {
    expect(unclearQuestion(new ApiError(422, "edit_unclear", "unclear", [{ question: "Which step?" }]))).toBe("Which step?");
    expect(unclearQuestion(new ApiError(422, "edit_unclear", "Say which step"))).toBe("Say which step");
    expect(unclearQuestion(new ApiError(409, "stale_revision", "old"))).toBe("");
  });

  it("sends one answer for all missing stages", async () => {
    const task = normalizeTask({ ...WIRE_TASK, decisions: [{ id: "d1", kind: "stage_assignment", missing: [{ stage_id: "dev", stage_name: "Development", role: "coordinator", node_ids: ["format"] }] }] });
    expect(task.decisions[0]).toMatchObject({ title: "Who does this work?", missing: [{ stage_id: "dev", role: "lead" }] });
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    await decideTask(PROJECT, task, task.decisions[0]!, "assign", undefined, undefined, [{ stage_id: "dev", role: "worker", choice_id: "rina", persist: true }]);
    expect(sent().body).toMatchObject({ decision_id: "d1", response: "assign", assignments: [{ stage_id: "dev", role: "worker", choice_id: "rina", persist: true }] });
  });

  it("links only to files the server keeps", () => {
    const artifacts = [
      { id: "a1", kind: "document", title: "Guide", path: "docs/guide.md", digest: "sha256:11aa" },
      { id: "a2", kind: "document", title: "Only named", path: "docs/other.md" },
      { id: "a3", kind: "code", title: "Commit", path: "src", digest: "tree:22bb" },
    ];
    const task = normalizeTask({ ...WIRE_TASK, artifacts });
    const link = (i: number, download?: boolean) => artifactURL(PROJECT, task.id, task.artifacts[i]!, download);
    expect(link(0)).toMatch(/\/v1\/projects\/post%20men\/tasks\/task_csv\/artifacts\/a1$/);
    expect(link(0, true)).toContain("download=1");
    expect([link(1), link(2)]).toEqual(["", ""]);
  });

  it("answers a decision with its ID and candidate", async () => {
    const task = normalizeTask({ ...WIRE_TASK, decisions: [{ id: "d1", title: "Merge?", candidate_ref: "abc123" }] });
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    await decideTask(PROJECT, task, task.decisions[0]!, "approve");
    expect(sent().path).toBe("/v1/projects/post%20men/tasks/task_csv/decisions");
    expect(sent().body).toMatchObject({ decision_id: "d1", candidate_ref: "abc123", response: "approve", expected_revision: 12 });
  });

  it("tells a pending gate, a stale revision and a missing service apart", () => {
    expect(isStale(new ApiError(409, "gate_pending", "Review"))).toBe(false);
    expect(isStale(new ApiError(409, "stale_preview", "Changed"))).toBe(true);
    expect(isStale(new ApiError(409, "device_offline", "Offline"))).toBe(false);
    expect(isTasksUnavailable(new ApiError(404, "not_found", ""))).toBe(true);
    expect(isTasksUnavailable(new ApiError(503, "orchestration_unavailable", ""))).toBe(true);
    expect(isTasksUnavailable(new ApiError(500, "internal_error", ""))).toBe(false);
  });

  it("keeps the details object of an error", async () => {
    fetchMock.mockResolvedValueOnce(
      reply({ error: { code: "gate_pending", message: "Review is still required", details: { node_id: "review" } } }, 409)
    );
    await expect(runTaskAction(PROJECT, normalizeTask(WIRE_TASK), { action: "start" })).rejects.toMatchObject({
      code: "gate_pending",
      details: [{ node_id: "review" }],
    });
  });
});

describe("boards and settings", () => {
  it("sends back stage fields it does not edit", async () => {
    const wire = { id: "b1", name: "Main", revision: 3, stages: [{ id: "todo", name: "Todo", transitions: ["in_progress"] }] };
    const board = normalizeBoard(wire);
    fetchMock.mockResolvedValueOnce(reply(wire));
    await applyBoard(PROJECT, board, board, "p9", { migration: "selected", task_ids: ["t1"], stage_mapping: { old: "todo" } });
    expect(sent().path).toBe("/v1/projects/post%20men/boards/b1/apply");
    expect(sent().body).toMatchObject({
      preview_id: "p9",
      expected_revision: 3,
      migration_scope: "selected",
      selected_task_ids: ["t1"],
      stage_mappings: { old: "todo" },
      stages: [{ id: "todo", name: "Todo", transitions: ["in_progress"] }],
    });
  });

  it("round-trips gates, skip rules and role policies of a stage", async () => {
    const review = { id: "review", kind: "agent_review", name: "Agent review", required: true };
    const rule = { id: "design_skip", description: "Backend only", skip_when: "backend only", allow_skip: true };
    const policy = {
      mode: "fixed",
      fixed_choice_id: "deep",
      choices: [{ id: "deep", profile_id: "claude-code", model_id: "claude-opus-5-6", account: { mode: "auto" }, use_for: "Hard work" }],
    };
    const wire = {
      id: "b1",
      name: "Main",
      revision: 3,
      inactive: true,
      stages: [{ id: "design", name: "Design", kind: "custom", gates: [review], applicability_rules: [rule], role_policies: { coordinator: policy } }],
    };
    const board = normalizeBoard(wire);
    expect(board.enabled).toBe(false);
    expect(board.stages[0]).toMatchObject({ skip_when: "backend only", gates: ["Agent review"] });
    expect(board.policies).toMatchObject([{ stage_id: "design", role: "lead", mode: "fixed", fixed_choice_id: "deep" }]);

    fetchMock.mockImplementation(() => Promise.resolve(reply(wire)));
    await applyBoard(PROJECT, board, board, "p", { migration: "future" });
    type Stage = { gates: unknown[]; applicability_rules: unknown[]; role_policies: Record<string, unknown> };
    const same = (sent().body.stages as Stage[])[0]!;
    expect(same.gates).toEqual([review]);
    expect(same.applicability_rules).toEqual([rule]);
    /* "auto" is left out, because a tool without an account pool refuses it. */
    expect(same.role_policies).toEqual({
      coordinator: {
        stage_id: "design",
        role: "coordinator",
        mode: "fixed",
        fixed_choice_id: "deep",
        choices: [{ id: "deep", profile_id: "claude-code", model_id: "claude-opus-5-6", use_for: "Hard work" }],
      },
    });

    const stage = { ...board.stages[0]!, skip_when: "", gates: ["Agent review", "Brand check"] };
    await applyBoard(PROJECT, board, { ...board, stages: [stage] }, "p", { migration: "future" });
    const edited = (sent(1).body.stages as Stage[])[0]!;
    expect(edited.applicability_rules).toEqual([]);
    expect(edited.gates).toEqual([review, { id: "gate_brand_check", kind: "human_approval", name: "Brand check", required: true }]);
  });

  it("imports a board switched off", async () => {
    fetchMock.mockResolvedValueOnce(reply({ board: { id: "b2", name: "Shared", inactive: true }, active: false }));
    const board = await importBoard(PROJECT, { name: "Shared" });
    expect(sent().body).toMatchObject({ template: { name: "Shared" }, enable: false });
    expect(board).toMatchObject({ id: "b2", enabled: false });
  });

  it("asks for the agents of one role in the words of the server", async () => {
    fetchMock.mockResolvedValueOnce(
      reply({
        choices: [
          { profile_id: "lana-rina", name: "Rina", kind: "native_agent", roles: ["coordinator"], models: [{ id: "opus", provider_id: "claude", name: "Opus" }], account_modes: ["pinned"] },
        ],
      })
    );
    const choices = await listChoices(PROJECT, "lead");
    expect(sent().path).toBe("/v1/projects/post%20men/orchestration/choices?role=coordinator");
    expect(choices[0]).toMatchObject({
      kind: "agent",
      roles: ["lead"],
      auto_account: false,
      models: [{ provider_id: "claude", model_id: "opus", label: "Opus" }],
    });
  });

  it("tells for each agent what a linked laptop can do", async () => {
    fetchMock.mockResolvedValueOnce(
      reply({
        choices: [
          { profile_id: "flash", name: "Flash", executor: "command-code" },
          { profile_id: "codex", name: "Codex", executor: "codex" },
          { profile_id: "lana-rina", name: "Rina", kind: "native_agent", executor: "lana" },
        ],
        laptops: [
          { id: "d_nix", name: "nixos", tools: ["command-code"], cannot_work: { "command-code": "Only on a Mac" } },
          { id: "d_old", name: "old", reason: "Lana on old is too old to take a step. Update it there", tools: [], cannot_work: {} },
        ],
      })
    );
    const [flash, codex, rina] = await listChoices(PROJECT);
    expect(flash!.laptops![0]).toEqual({ id: "d_nix", name: "nixos", reason: "", work_reason: "Only on a Mac" });
    expect(codex!.laptops![0]!.reason).toBe("Codex is not installed on nixos.");
    expect(rina!.laptops![0]!.work_reason).toContain("is an agent of this laptop");
    expect(flash!.laptops![1]!.reason).toContain("too old");
  });

  it("defaults to Auto and keeps the source of each group", () => {
    const settings = normalizeSettings({
      revision: 2,
      limits: { max_scope_concurrent: 3, hard_budget: true },
      effective_sources: { limits: "chat" },
      profiles: [{ id: "claude-code", name: "Claude Code", executor: "claude-code" }],
    });
    expect(settings).toMatchObject({
      autonomy: "auto",
      limits: { max_scope_concurrent: 3 },
      hard_budget: true,
      sources: { limits: "chat" },
      profiles: [{ id: "claude-code", name: "Claude Code", executor: "claude-code" }],
    });
  });

  it("keeps the longest run in seconds and reads zero as no limit", () => {
    expect(normalizeSettings({ revision: 2, limits: { max_runtime_seconds: 10800 } }).limits.max_runtime_seconds).toBe(10800);
    expect(normalizeSettings({ revision: 2, limits: { max_runtime_seconds: 0 } }).limits.max_runtime_seconds).toBeNull();
  });

  it("keeps the executor and agent name of saved profiles", () => {
    const settings = normalizeSettings({
      revision: 2,
      profiles: [
        { id: "luna-high", name: "GPT-6 Luna High", executor: "codex", model_id: "gpt-6-luna" },
        { id: "luna-lead", name: "Luna Lead", executor: "lana", agent_name: "rina" },
      ],
    });
    expect(settings.profiles).toMatchObject([
      { id: "luna-high", name: "GPT-6 Luna High", executor: "codex" },
      { id: "luna-lead", name: "Luna Lead", executor: "lana", agent_name: "rina" },
    ]);
  });

  it("sends the routing of a space as whole steps with their policies", async () => {
    const wire = {
      revision: 4,
      coordinator: "claude-code",
      reviewer: "lana-rina",
      stages: [
        { id: "todo", name: "Todo", kind: "todo" },
        {
          id: "in_progress",
          name: "In Progress",
          kind: "in_progress",
          role_policies: { worker: { mode: "lead_chooses", choices: [{ id: "codex", profile_id: "codex", use_for: "Tests" }] } },
        },
      ],
    };
    const settings = normalizeSettings(wire);
    expect(settings).toMatchObject({ coordinator: "claude-code", reviewer: "lana-rina" });
    expect(settings.policies).toMatchObject([{ stage_id: "in_progress", role: "worker", choices: [{ profile_id: "codex" }] }]);

    fetchMock.mockResolvedValueOnce(reply({ ...wire, revision: 5 }));
    const choice = {
      ...settings.policies[0]!.choices[0]!,
      model_id: "gpt-6-luna",
      account: { mode: "pinned" as const, device_id: "studio", ref: "acct_work" },
    };
    const policies = [{ ...settings.policies[0]!, choices: [choice] }];
    await patchOrchestrationSettings({ kind: "workbench", spaceId: "sp" }, 4, {
      coordinator: "codex",
      routing: { stages: settings.stages, policies },
    });
    expect(sent().path).toBe("/v1/workbench/spaces/sp/orchestration/settings");
    expect(sent().body).toMatchObject({
      expected_revision: 4,
      coordinator: "codex",
      stages: [
        { id: "todo", kind: "todo" },
        {
          id: "in_progress",
          kind: "in_progress",
          role_policies: {
            worker: {
              role: "worker",
              choices: [
                {
                  id: "codex",
                  profile_id: "codex",
                  model_id: "gpt-6-luna",
                  account: { mode: "pinned", device_id: "studio", ref: "acct_work" },
                  use_for: "Tests",
                },
              ],
            },
          },
        },
      ],
    });
    expect(sent().body).not.toHaveProperty("routing");
    expect((sent().body.stages as object[])[0]).not.toHaveProperty("role_policies");
  });
});

describe("schedules", () => {
  const WIRE = { id: "tr1", name: "Nightly", kind: "recurring", cron: "0 2 * * *", title_template: "Nightly", board_id: "b1", enabled: true };

  it("saves a new one under the same ID when the first reply was lost", async () => {
    const input = { name: "Nightly", kind: "recurring", cron: "0 2 * * *", title_template: "Nightly", brief_template: "Run it", enabled: true } as const;
    fetchMock.mockRejectedValueOnce(new TypeError("offline"));
    fetchMock.mockResolvedValueOnce(reply(WIRE));
    await expect(createTrigger(SPACE, input)).rejects.toMatchObject({ status: 0 });
    await createTrigger(SPACE, input);
    expect(sent().body.id).toEqual(expect.any(String));
    expect(sent(1).body).toEqual(sent().body);
  });

  it("switches one off without losing what this screen does not show", async () => {
    fetchMock.mockResolvedValueOnce(reply({ triggers: [WIRE] }));
    fetchMock.mockResolvedValueOnce(reply({ ...WIRE, enabled: false }));
    const [trigger] = await listTriggers(SPACE);
    expect((await setTriggerEnabled(SPACE, trigger!, false)).enabled).toBe(false);
    expect(sent(1).body).toEqual({ ...WIRE, enabled: false });
  });

  it("runs one now with a key of its own, and deletes it", async () => {
    fetchMock.mockResolvedValueOnce(reply(WIRE_TASK));
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    expect((await fireTrigger(SPACE, "tr1")).id).toBe("task_csv");
    expect(sent().path).toBe("/v1/workbench/spaces/space_notes/orchestration/triggers/tr1/fire");
    expect(sent().body).toEqual({ occurrence_key: expect.any(String) });
    await deleteTrigger(SPACE, "tr1");
    expect(sent(1).method).toBe("DELETE");
  });
});

describe("checks", () => {
  it("hides an old check that ran again and a finished repair request", () => {
    const task = normalizeTask({
      id: "t1",
      checks: [
        { id: "a", node_id: "review", name: "Review", status: "invalidated" },
        { id: "b", node_id: "work", name: "review_feedback", status: "invalidated" },
        { id: "c", node_id: "review", name: "Review", status: "passed" },
        { id: "d", node_id: "test", name: "Tests", status: "invalidated" },
        { id: "e", node_id: "work", name: "review_feedback", status: "failed" },
      ],
    });
    expect(task.checks.map((c) => [c.id, c.title, c.state])).toEqual([
      ["c", "Review", "passed"],
      ["d", "Tests", "pending"],
      ["e", "Review asked for changes", "failed"],
    ]);
  });

  it("keeps the attempt of a check and names execution verification in plain words", () => {
    const task = normalizeTask({
      id: "t1",
      checks: [
        { id: "a", node_id: "work", attempt_id: "at1", name: "execution_verification", status: "failed", observed: "boom" },
        { id: "b", node_id: "work", attempt_id: "at2", name: "execution_verification", status: "passed" },
      ],
    });
    expect(task.checks.map((c) => [c.title, c.attempt_id, c.state])).toEqual([
      ["The run", "at1", "failed"],
      ["The run", "at2", "passed"],
    ]);
  });
});
