import { useState } from "react";
import { checkLabel, doneChange, sameCheck } from "../api/done-when";
import type { Task, TaskDecision } from "../api/orchestration";
import { Button } from "../ui/gr8r";
import { reviewReason, taskLook } from "./task-model";
import { DecisionText, ERROR_FOLD } from "./decision-text";
import { InlineError, MidCut } from "./task-parts";
import { taskErrorText, type TaskFeed } from "./task-feed";
import "../styles/pages/task-done-when.css";

const retryChoices: [string, string][] = [
  ["retry", "Try again"],
  ["accept", "Accept as it is"],
  ["take_over", "Take over"],
  ["cancel", "Cancel task"],
];
const changeChoices: [string, string][] = [["accept", "Change the list"], ["reject", "Keep the list"]];
const addChoices: [string, string][] = [["accept", "Add to the list"], ["reject", "Do not add"]];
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
  const main = change ? "accept" : owner ? "approve" : held ? "give_back" : "retry";
  const folder = held ? task.candidate_worktree : "";
  const diff = change ? doneChange(task.done_when, decision.done_when) : null;
  const options = (diff ? (diff.onlyAdds ? addChoices : changeChoices) : owner ? ownerChoices : held ? heldChoices : retryChoices).filter(([id]) =>
    !decision.choices.length || decision.choices.some(choice => choice.id === id));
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
    <section className="tk-decision dw-decision" aria-label={decision.title}>
      <h3>{decision.title}</h3>
      {held
        ? <p>Change the files in this folder. When you give the work back, Lana saves your changes, then runs the checks and the review again.</p>
        : decision.reason && <DecisionText text={reviewReason(decision.reason)} {...ERROR_FOLD} />}
      {folder && <p className="dw-folder"><MidCut value={folder} className="tk-mono" /></p>}
      {diff && <p>The reviewer checks this list before the task is done.{taskLook(task.state).live ? " The agents go on working while you decide." : ""}</p>}
      {diff && diff.added.map((item, i) =>
        <p key={"added-" + (item.id || i)}><b>{diff.onlyAdds ? "New" : "Added"}</b> {item.text}</p>)}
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
          {item.reason && <DecisionText text={reviewReason(item.reason)} {...ERROR_FOLD} />}
        </div>
      ))}
      <div className="tk-choices">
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
      {error && <InlineError>{error}</InlineError>}
    </section>
  );
}
