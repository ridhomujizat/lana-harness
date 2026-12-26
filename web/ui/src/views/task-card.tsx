import { DoneList, EditList } from "./task-done-when";
import { TaskProof } from "./task-proof";
import { useState } from "react";
import type { Task, TaskAttempt } from "../api/orchestration";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { TaskBadge } from "./task-graph";
import {
  assigneesOf,
  changedFilesSummary,
  cleanCheckDetail,
  currentLine,
  nodeLook,
  isPlanApproval,
  pendingDecision,
  resultArtifacts,
  stepCounts,
  stepOrder,
  summaryText,
  taskChanges,
  taskKey,
  taskProgressText,
  timeAgo,
} from "./task-model";
import { AgentMark, AgentMarks, DecisionCard, InlineError, StatusGlyph, useTaskAgentLabel } from "./task-parts";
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

export function InlineTaskCard(props: InlineTaskCardProps) {
  return (
    <TaskScopeProvider scope={props.feed.scope}>
      <InlineTaskCardContent {...props} />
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
}: InlineTaskCardProps) {
  const labelOf = useTaskAgentLabel(feed.scope);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const decision = pendingDecision(task);
  const hasList = !!task.done_when?.length;
  const approval = hasList && decision && isPlanApproval(decision) ? decision : null;
  const line = currentLine(task, labelOf);
  const device = feed.scope?.device;
  const changes = taskChanges(task);
  const changeSummary = changes ? changedFilesSummary(changes.files) : null;
  const results = resultArtifacts(task.artifacts);
  const outcome = summaryText(task.outcome);
  const changed = changes?.attempt;
  const applicable = stepOrder(task.plan).filter((n) => n.state !== "skipped");
  const steps = applicable.length ? applicable : stepOrder(task.plan);
  const done = task.state === "done";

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

  const passedChecks = task.checks.filter((c) => c.state === "passed").length;
  const allChecksPassed = task.checks.length > 0 && passedChecks === task.checks.length;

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
      ) : done ? (
        hasList ? (
          changes && changes.files.length > 0 && changeSummary ? (
            <div className="tk-inline-results">
              <div className="tk-inline-result">
                <StatusGlyph glyph="check" size={15} />
                <span>
                  {changeSummary.title}
                  {changes.added !== undefined || changes.deleted !== undefined ? (
                    <span className="tk-muted tk-diff-stat">
                      {" "}
                      +{changes.added ?? 0} -{changes.deleted ?? 0}
                    </span>
                  ) : null}
                </span>
              </div>
            </div>
          ) : null
        ) : (
          <div className="tk-inline-results">
            {allChecksPassed && task.checks.length > 2 ? (
              <div className="tk-inline-result">
                <StatusGlyph glyph="check" size={15} />
                <span>All {task.checks.length} checks passed</span>
              </div>
            ) : (
              task.checks.map((c) => {
                const detail = cleanCheckDetail(c.detail);
                return (
                  <div key={c.id || c.title} className="tk-inline-result">
                    <StatusGlyph
                      glyph={c.state === "passed" ? "check" : c.state === "failed" ? "cross" : "empty"}
                      size={15}
                    />
                    <span>
                      {c.title}
                      {detail ? <span className="tk-muted"> · {detail}</span> : null}
                    </span>
                  </div>
                );
              })
            )}
            {results.map((a) => (
              <div key={a.id || a.title} className="tk-inline-result">
                <StatusGlyph glyph="check" size={15} />
                <span>
                  {a.title}
                  {a.detail ? <span className="tk-muted"> · {summaryText(a.detail)}</span> : null}
                </span>
              </div>
            ))}
            {changes && changeSummary ? (
              <div className="tk-inline-result">
                <StatusGlyph glyph="check" size={15} />
                <span>
                  {changeSummary.title}
                  {changeSummary.detail ? <span className="tk-muted"> · {changeSummary.detail}</span> : null}
                </span>
              </div>
            ) : null}
            {outcome ? <p className="tk-inline-line">{outcome}</p> : null}
            {!task.checks.length && !results.length && !changes && !outcome ? (
              <p className="tk-inline-line">{taskProgressText(task)}</p>
            ) : null}
          </div>
        )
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
