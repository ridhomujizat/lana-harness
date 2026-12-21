import type { Attention, WorkflowList, WorkflowSummary } from "../api/workflows";
import { describeEffect } from "./approval";

/* The owner's decision feed rules, shared by Home and the sidebar badges.
   Home lists one card per item; the sidebar counts the same items, so the two
   numbers always agree. */

export interface WorkflowDecision {
  /* Stable key: the pending decision's id, or the workflow's id for a waiting
     run without a decision row. */
  id: string;
  workflowId: string;
  workflow: WorkflowSummary | undefined;
  attention: Attention | null;
}

export function isPendingAttention(item: Attention): boolean {
  return !item.status || item.status === "pending";
}

/* A waiting workflow needs the owner unless it is only waiting on a timed
   wait node that resumes on its own. A pending decision row counts through
   workflowDecisions() even when the summary does not say it is waiting. */
export function workflowNeedsYou(workflow: WorkflowSummary): boolean {
  if (!workflow.waiting) {
    return false;
  }
  return !(workflow.last_run && workflow.last_run.waiting_reason === "wait");
}

export function workflowDecisions(
  list: WorkflowList | null | undefined
): WorkflowDecision[] {
  if (!list) {
    return [];
  }
  const byId = new Map<string, WorkflowSummary>();
  for (const workflow of list.workflows || []) {
    byId.set(workflow.id, workflow);
  }

  const out: WorkflowDecision[] = [];
  const covered = new Set<string>();
  for (const item of list.attention || []) {
    if (!isPendingAttention(item)) {
      continue;
    }
    covered.add(item.workflow_id);
    out.push({
      id: "task:" + item.id,
      workflowId: item.workflow_id,
      workflow: byId.get(item.workflow_id),
      attention: item,
    });
  }
  for (const workflow of list.workflows || []) {
    if (!workflowNeedsYou(workflow) || covered.has(workflow.id)) {
      continue;
    }
    out.push({
      id: "workflow:" + workflow.id,
      workflowId: workflow.id,
      workflow,
      attention: null,
    });
  }
  return out;
}

export function countWorkflowDecisions(
  list: WorkflowList | null | undefined
): number {
  return workflowDecisions(list).length;
}

const FILE_CHANGE_ACTIONS = new Set([
  "write a file",
  "edit a file",
  "move a file",
  "delete a file",
]);

/* The tool name in a raw approval label: "Waiting for your approval: bash",
   "researcher wants bash: …", or "wants write_file". */
export function toolFromText(text: string): string {
  const value = String(text || "");
  const approval = /approval:\s*([A-Za-z0-9_.-]+)/i.exec(value);
  if (approval && approval[1]) {
    return approval[1].replace(/[.,]+$/, "");
  }
  const wantsUse = /\bwants\s+to\s+use\s+([A-Za-z0-9_.-]+)/i.exec(value);
  if (wantsUse && wantsUse[1]) {
    return wantsUse[1].replace(/[.,]+$/, "");
  }
  const wants = /\bwants\s+([A-Za-z0-9_.-]+)/i.exec(value);
  if (wants && wants[1] && wants[1].toLowerCase() !== "to") {
    return wants[1].replace(/[.,]+$/, "");
  }
  return "";
}

function friendlyToolName(tool: string): string {
  return String(tool || "")
    .trim()
    .replace(/[_-]+/g, " ");
}

/* The plain one-line summary of an approval, built from the same tool mapping
   the approval card uses (views/approval.tsx). */
export function permissionNeed(tool: string, argument = ""): string {
  const effect = describeEffect(tool, argument);
  if (effect.action === "run a command") {
    return "Needs permission to run a command";
  }
  if (FILE_CHANGE_ACTIONS.has(effect.action)) {
    return "Needs permission to change a file";
  }
  const name = friendlyToolName(tool);
  return name
    ? "Needs permission to use " + name
    : "Needs permission to use a tool";
}

/* A room's presence label in plain words. Problems keep their own label. */
export function presenceDecisionLabel(label: string, state = "waiting"): string {
  const text = String(label || "").trim();
  if (state === "problem") {
    return text || "Something went wrong";
  }
  const tool = toolFromText(text);
  if (/approval/i.test(text) && tool) {
    return permissionNeed(tool);
  }
  if (/waiting for your answer/i.test(text)) {
    return "Has a question for you";
  }
  return text || "Waiting for you";
}

/* A workflow attention row in plain words. */
export function attentionDecisionLabel(item: Attention): string {
  const kind = String(item.kind || "").toLowerCase();
  if (kind === "tool_approval") {
    const tool = String(item.tool || "").trim() || toolFromText(item.reason || "");
    return permissionNeed(tool, item.argument || "");
  }
  if (kind === "approval") {
    const tool = String(item.tool || "").trim() || toolFromText(item.reason || "");
    if (tool) {
      return permissionNeed(tool, item.argument || "");
    }
    return "Needs your OK to continue";
  }
  if (kind === "guardian" || kind === "question") {
    return "Has a question for you";
  }
  return "Needs your OK to continue";
}
