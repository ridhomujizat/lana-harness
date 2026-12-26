import { useState } from "react";
import type { DoneItem } from "../api/done-when";
import { checkLabel, proofKindLabel } from "../api/done-when";
import type { Task, TaskDecision } from "../api/orchestration";
import { Button } from "../ui/gr8r";
import { MidCut } from "./task-parts";
import { taskErrorText, type TaskFeed } from "./task-feed";
import "../styles/pages/task-done-when.css";

const retryChoices: [string, string][] = [
  ["retry", "Try again"],
  ["accept", "Accept as it is"],
  ["take_over", "Take over"],
  ["cancel", "Cancel task"],
];
const changeChoices: [string, string][] = [["accept", "Accept change"], ["reject", "Reject change"]];
const ownerChoices: [string, string][] = [
  ["approve", "Confirm"],
  ["retry", "Try again"],
  ["cancel", "Cancel task"],
];
const heldChoices: [string, string][] = [["give_back", "Give back"], ["cancel", "Cancel task"]];

export function isReviewDecision(decision?: TaskDecision | null) {
  return decision?.kind === "review_not_converging" ||
    decision?.kind === "owner_takeover" ||
    decision?.kind === "done_when_change" ||
    decision?.kind === "done_when_owner";
}

function sameCheck(before: DoneItem["check"], after: DoneItem["check"]) {
  return before.kind === after.kind &&
    (before.command ?? "") === (after.command ?? "") &&
    (before.request_id ?? "") === (after.request_id ?? "") &&
    proofKindLabel(before.evidence_kind) === proofKindLabel(after.evidence_kind);
}

function doneChange(task: Task, decision: TaskDecision) {
  const current = task.done_when ?? [];
  const proposed = decision.done_when ?? [];
  const known = new Set(current.map(item => item.id));
  const next = new Set(proposed.map(item => item.id));
  const changed: { before: DoneItem; after: DoneItem }[] = [];
  for (const item of proposed) {
    const old = current.find(entry => entry.id === item.id);
    if (old && (old.text !== item.text || !sameCheck(old.check, item.check))) changed.push({ before: old, after: item });
  }
  return {
    added: proposed.filter(item => !known.has(item.id)),
    removed: current.filter(item => !next.has(item.id)),
    changed,
  };
}

export function ReviewDecision({ task, decision, feed }: {
  task: Task;
  decision: TaskDecision;
  feed: TaskFeed;
}) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const change = decision.kind === "done_when_change";
  const owner = decision.kind === "done_when_owner";
  const held = decision.kind === "owner_takeover";
  const main = owner ? "approve" : held ? "give_back" : "retry";
  const folder = held ? task.candidate_worktree : "";
  const options = (change ? changeChoices : owner ? ownerChoices : held ? heldChoices : retryChoices).filter(([id]) =>
    !decision.choices.length || decision.choices.some(choice => choice.id === id));
  const diff = change ? doneChange(task, decision) : null;
  const openItems = owner
    ? (task.done_when ?? []).filter(item => (decision.open_item_ids ?? []).includes(item.id))
    : [];
  async function answer(id: string) {
    setBusy(id);
    setError("");
    try {
      await feed.decide(task, decision, id);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setBusy("");
    }
  }
  return (
    <section className="dw-decision" aria-label={decision.title}>
      <b>{decision.title}</b>
      {held
        ? <p>Change the files in this folder. When you give the work back, Lana saves your changes, then runs the checks and the review again.</p>
        : decision.reason && <p>{decision.reason}</p>}
      {folder && <p className="dw-folder"><MidCut value={folder} className="tk-mono" /></p>}
      {diff && diff.added.map(item =>
        <p key={"added-" + item.id}><b>Added</b> {item.text}</p>)}
      {diff && diff.removed.map(item =>
        <p key={"removed-" + item.id}><b>Removed</b> {item.text}</p>)}
      {diff && diff.changed.map(({ before, after }) => (
        <div key={"changed-" + before.id}>
          {before.text !== after.text && <>
            <p><b>Before</b> {before.text}</p>
            <p><b>Proposed</b> {after.text}</p>
          </>}
          {!sameCheck(before.check, after.check) && <>
            <p><b>Before</b> {checkLabel(before.check, task.evidence_requests)}</p>
            <p><b>Proposed</b> {checkLabel(after.check, task.evidence_requests)}</p>
          </>}
        </div>
      ))}
      {openItems.map(item => (
        <div key={item.id}>
          <p><b>{item.text}</b></p>
          {item.reason && <p>{item.reason}</p>}
        </div>
      ))}
      <div className="dw-actions">
        {options.map(([id, label]) => (
          <Button key={id} size="sm" disabled={!!busy} loading={busy === id}
            variant={id === main ? "primary" : "secondary"} onClick={() => void answer(id)}>
            {label}
          </Button>
        ))}
        {/* The folder is on the laptop that owns the task. */}
        {folder && !feed.scope?.device &&
          <Button size="sm" as="a" href={"#/workbench?dir=" + encodeURIComponent(folder)} icon="square-terminal">Open in Workbench</Button>}
      </div>
      {!change && !owner && options.some(([id]) => id === "accept") &&
        <small>Accepting marks the task Done and records the open results.</small>}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}
