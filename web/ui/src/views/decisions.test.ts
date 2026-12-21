import { describe, expect, it } from "vitest";
import type {
  Attention,
  Run,
  WorkflowList,
  WorkflowSummary,
} from "../api/workflows";
import {
  attentionDecisionLabel,
  countWorkflowDecisions,
  permissionNeed,
  presenceDecisionLabel,
  workflowDecisions,
  workflowNeedsYou,
} from "./decisions";

/* The shared rule behind the Home feed and the sidebar Workflows badge. */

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
    waiting: false,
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
    kind: "tool_approval",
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

function list(overrides: Partial<WorkflowList> = {}): WorkflowList {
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

describe("workflow needs you", () => {
  it("counts a waiting workflow unless it waits on a timed wait node", () => {
    expect(workflowNeedsYou(workflow({ waiting: true }))).toBe(true);
    expect(
      workflowNeedsYou(workflow({ waiting: true, last_run: run({ waiting_reason: "wait" }) }))
    ).toBe(false);
    expect(
      workflowNeedsYou(workflow({ waiting: true, last_run: run({ waiting_reason: "approval" }) }))
    ).toBe(true);
    expect(workflowNeedsYou(workflow({ waiting: false }))).toBe(false);
  });

  it("counts each pending decision plus waiting runs without one", () => {
    const data = list({
      workflows: [
        workflow({ id: "a", waiting: true }),
        workflow({ id: "b", waiting: true }),
        workflow({ id: "c", waiting: true, last_run: run({ waiting_reason: "wait" }) }),
        workflow({ id: "d", waiting: false }),
      ],
      attention: [
        attention({ id: "d1", workflow_id: "a" }),
        attention({ id: "d2", workflow_id: "d", kind: "guardian" }),
        attention({ id: "d3", workflow_id: "a", status: "applied" }),
      ],
    });
    const items = workflowDecisions(data);
    expect(items.map((item) => item.id)).toEqual([
      "task:d1",
      "task:d2",
      "workflow:b",
    ]);
    expect(countWorkflowDecisions(data)).toBe(3);
  });

  it("returns nothing before the list loads", () => {
    expect(workflowDecisions(null)).toEqual([]);
    expect(countWorkflowDecisions(undefined)).toBe(0);
  });
});

describe("plain decision labels", () => {
  it("turns the deploy.sh approval into a plain permission need", () => {
    expect(
      attentionDecisionLabel(
        attention({
          kind: "approval",
          reason:
            "wants bash: ./scripts/deploy.sh staging — not in the locked tool list.",
        })
      )
    ).toBe("Needs permission to run a command");
  });

  it("turns a write_file approval into a plain permission need", () => {
    expect(presenceDecisionLabel("Waiting for your approval: write_file")).toBe(
      "Needs permission to change a file"
    );
    expect(permissionNeed("write_file")).toBe(
      "Needs permission to change a file"
    );
    expect(permissionNeed("edit_file")).toBe(
      "Needs permission to change a file"
    );
    expect(permissionNeed("delete_file")).toBe(
      "Needs permission to change a file"
    );
  });

  it("names an unknown tool in plain words", () => {
    expect(permissionNeed("web_search")).toBe(
      "Needs permission to use web search"
    );
    expect(permissionNeed("")).toBe("Needs permission to use a tool");
  });

  it("maps questions and generic workflow decisions", () => {
    expect(presenceDecisionLabel("Waiting for your answer")).toBe(
      "Has a question for you"
    );
    expect(
      attentionDecisionLabel(attention({ kind: "guardian", reason: "Retry?" }))
    ).toBe("Has a question for you");
    expect(
      attentionDecisionLabel(attention({ kind: "approval", reason: "Send it?" }))
    ).toBe("Needs your OK to continue");
  });
});
