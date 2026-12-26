import { DoneList, EditList } from "./task-done-when";
import { TaskProof } from "./task-proof";
import { useState } from "react";
import type { Task, TaskAttempt } from "../api/orchestration";
import { Badge, Button, IconButton } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { TaskBadge } from "./task-graph";
import {
  assigneesOf,
  currentLine,
  nodeLook,
  isPlanApproval,
  pendingDecision,
  stepCounts,
  stepOrder,
  taskChanges,
  taskKey,
  taskProgressText,
  timeAgo,
} from "./task-model";
import { AgentMark, AgentMarks, DecisionCard, InlineError, useTaskAgentLabel } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-34: the task inside the conversation that started it. It
   shows only what the daemon confirmed, never what an agent wrote. */

export interface InlineTaskCardProps {
  feed: TaskFeed;
  task: Task;
  /* When the side graph panel is open for this task, collapse to W5/W7 strip. */
  graphOpen?: boolean;
  proofOpen?: boolean;
  onViewProof?: (id: string) => void;
  onViewGraph: (id: string) => void;
  onHideGraph?: () => void;
  onOpenChanges?: (attempt?: TaskAttempt) => void;
}

/* A hidden card stays away until its task moves to another state, so a
   question or a result is never missed. */
const HIDDEN_KEY = "lana.task-card.hidden.";

function useHiddenCard(task: Task): [boolean, () => void] {
  const key = HIDDEN_KEY + task.id;
  const [local, setLocal] = useState("");
  let saved = local;
  try {
    saved = window.localStorage.getItem(key) ?? local;
  } catch {
    /* Storage is off: the card stays hidden until the page reloads. */
  }
  const hide = () => {
    setLocal(task.state);
    try {
      window.localStorage.setItem(key, task.state);
    } catch {
      /* As above. */
    }
  };
  return [saved === task.state, hide];
}

export function InlineTaskCard(props: InlineTaskCardProps) {
  const [hidden, hide] = useHiddenCard(props.task);
  if (hidden) return null;
  return (
    <TaskScopeProvider scope={props.feed.scope}>
      <InlineTaskCardContent {...props} onHide={hide} />
    </TaskScopeProvider>
  );
}

function InlineTaskCardContent({
  feed,
  task,
  graphOpen = false,
  proofOpen = false,
  onViewProof,
  onViewGraph,
  onHideGraph,
  onOpenChanges,
  onHide,
}: InlineTaskCardProps & { onHide: () => void }) {
  const labelOf = useTaskAgentLabel(feed.scope);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const decision = pendingDecision(task);
  const hasList = !!task.done_when?.length;
  const approval = hasList && decision && isPlanApproval(decision) ? decision : null;
  const line = currentLine(task, labelOf);
  const device = feed.scope?.device;
  const changes = taskChanges(task);
  const changed = changes?.attempt;
  const applicable = stepOrder(task.plan).filter((n) => n.state !== "skipped");
  const steps = applicable.length ? applicable : stepOrder(task.plan);
  const done = task.state === "done";
  const over = done || task.state === "canceled";

  const start = async () => {
    setStarting(true);
    setError("");
    try {
      if (approval) await feed.decide(task, approval, "approve");
      else await feed.act(task, { action: "start" });
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setStarting(false);
    }
  };

  const hide = <IconButton icon="x" size="sm" label="Hide this card" onClick={onHide} />;

  /* Finished: one line. The results are one click away. */
  if (over && !graphOpen && !proofOpen) {
    return (
      <section className="tk-inline is-line" aria-label={"Lana task: " + task.title}>
        <span className="tk-mono tk-inline-id">{taskKey(task)}</span>
        <span className="tk-inline-status" data-tip-compact={task.title}>{task.title}</span>
        <TaskBadge state={task.state} />
        <Button size="sm" icon="workflow" onClick={() => onViewGraph(task.id)}>
          View details
        </Button>
        {hide}
      </section>
    );
  }

  return (
    <section className={"tk-inline" + (graphOpen ? " is-compact" : "")} aria-label={"Lana task: " + task.title}>
      <div className="tk-inline-top">
        <span className="tk-mono tk-inline-id">{taskKey(task)}</span>
        <span className="tk-muted" aria-hidden="true">
          /
        </span>
        <span className="tk-muted">This session</span>
        <span className="tk-spacer" />
        <TaskBadge state={task.state} />
        {hide}
      </div>
      <h3>{task.title}</h3>

      {hasList && !graphOpen && !proofOpen && <DoneList task={task} feed={feed} labelOf={labelOf} />}
      {!!approval?.uncommitted_files && !graphOpen && <p className="tk-muted">Uncommitted files excluded from the plan · {approval.uncommitted_files}</p>}
      {proofOpen && task.evidence?.length ? (
        <TaskProof mode="chat" feed={feed} task={task} onHide={onHideGraph} />
      ) : graphOpen ? (
        <div className="tk-inline-compact">
          <AgentMarks names={assigneesOf(task)} labelOf={labelOf} device={device} size={22} />
          <span className="tk-inline-status">
            {decision ? decision.title : stepCounts(task)}
          </span>
          <span className="tk-spacer" />
          {onOpenChanges && changed ? (
            <Button size="sm" icon="git-compare" onClick={() => onOpenChanges(changed)}>
              Open changes
            </Button>
          ) : null}
          <Button
            size="sm"
            icon="panel-right-close"
            onClick={() => (onHideGraph ? onHideGraph() : onViewGraph(task.id))}
          >
            Hide graph
          </Button>
        </div>
      ) : hasList ? null : steps.length ? (
        <ul className="tk-inline-steps">
          {steps.map((node) => {
            const look = nodeLook(node.state);
            return (
              <li key={node.id} className="tk-inline-step">
                <AgentMark name={node.assignee} device={device} size={20} />
                <span className="tk-inline-step-title">{node.title}</span>
                <span className="tk-inline-step-who">{node.assignee ? labelOf(node.assignee) : ""}</span>
                <Badge tone={look.tone} className="tk-badge">
                  {look.label}
                </Badge>
              </li>
            );
          })}
        </ul>
      ) : line ? (
        <p className="tk-inline-line">{line}</p>
      ) : null}

      {!graphOpen && !decision && <TaskProof mode="chat" feed={feed} task={task} onView={onViewProof ? () => onViewProof(task.id) : undefined} />}
      {feed.stale ? (
        <p className="tk-stale" role="status">
          <Ic name="cloud-off" size={14} />
          Connection lost. This is the last known state.
        </p>
      ) : null}
      {!graphOpen && decision && !approval ? (
        <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} plain />
      ) : null}
      {error ? <InlineError>{error}</InlineError> : null}

      {!graphOpen ? (
        <div className="tk-inline-acts">
          {approval || task.allowed_actions.includes("start") ? (
            <Button size="sm" variant="primary" icon="play" loading={starting} onClick={() => void start()}>
              Start work
            </Button>
          ) : null}
          {hasList && !done && <EditList task={task} feed={feed} />}
          {hasList || !done || !onOpenChanges || !changed ? (
            <Button size="sm" icon="workflow" onClick={() => onViewGraph(task.id)}>
              {hasList && done ? "View details" : "View graph"}
            </Button>
          ) : null}
          {onOpenChanges && changed ? (
            <Button size="sm" icon="git-compare" onClick={() => onOpenChanges(changed)}>
              Open changes
            </Button>
          ) : null}
          {!hasList && <span className="tk-inline-meta">
            {taskProgressText(task)}
            {task.updated_at ? " · Updated " + timeAgo(task.updated_at) : ""}
          </span>}
        </div>
      ) : null}
    </section>
  );
}
