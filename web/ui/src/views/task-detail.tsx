import { DoneList, DonePanel, roundText, switchTaskView } from "./task-done-when";
import { effortName } from "./effort";
import { isReviewDecision } from "./task-review-decision";
import { proofTab, TaskProof } from "./task-proof";
import { TaskFiles, TaskResult } from "./task-result";
import { useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, ReactNode } from "react";
import type { ActionInput, Task, TaskAction, TaskArtifact, TaskAttempt, TaskCheck, TaskEvent, TaskNode } from "../api/orchestration";
import { useLiveDeviceName } from "../api/devices";
import { Badge, Button, IconButton, cn, Menu, MenuItem, MenuSeparator, Progress, Seg, Tabs, Textarea } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { DecisionText, ERROR_FOLD } from "./decision-text";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { NodeStatus, StepList, TaskBadge, TaskGraph, useGraphMemory } from "./task-graph";
import {
  ACTION_LABEL,
  COORDINATOR_ID,
  attemptsOf,
  changedFilesSummary,
  childrenOf,
  cleanCheckDetail,
  clockOf,
  currentLine,
  dependenciesOf,
  dayOf,
  eventActor,
  actorName,
  eventView,
  isSystemLog,
  activityRows,
  repairing,
  type ActivityRow,
  attemptTime,
  dateTimeOf,
  isOpen,
  nodeActions,
  nodeLook,
  pendingDecision,
  plainReason,
  resultArtifacts,
  stepOrder,
  summaryText,
  taskById,
  taskChanges,
  taskKey,
  taskLook,
  taskProgressText,
  taskSummary,
  timeAgo,
  upNext,
} from "./task-model";
import { AgentMark, DecisionCard, ImpactDialog, InlineError, MidCut, StatusGlyph, useStepAgent, useTaskAgentLabel } from "./task-parts";
import type { ImpactDialogProps } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import { StepTerminal, ViewChanges } from "./task-terminal";
import { FinalReport, FollowUpDialog, FollowUpOf, FollowUps, PauseStrip, PriorityPicker, StrategyDialog, reportFiles } from "./task-controls";
import { groupCount, useStepGroups } from "./task-groups";
import type { StepGroups } from "./task-groups";
import { PlanEditDialog, PlanHistory, StepPlanMenu } from "./task-plan-edit";
import { consumersOf, groupLine, groupState, strategyText, survivor, versionName } from "./task-plan-model";
import type { PlanOp, StepGroup } from "./task-plan-model";
import { ArtifactList, AttemptFacts, Recovery, StepLinks } from "./task-step-facts";
import { ExpandAllSections, Section, SectionGroup, firstTextLine } from "./task-section";
import { QUESTION_OPTIONS } from "./task-new";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-23, REQ-OR-24, REQ-OR-26: one task, the same in Projects and
   the Workbench: Overview, Graph, Activity and a message to the coordinator. */

export type TaskTab = "overview" | "graph" | "activity" | "proof" | "files";

export interface TaskDetailProps {
  feed: TaskFeed;
  task: Task;
  tab: TaskTab;
  onTab: (tab: TaskTab) => void;
  /* The host shows the TaskIdLine in its own bar. */
  idInBar?: boolean;
  /* Maximized: the graph and the activity show side by side. */
  wide?: boolean;
  /* The board's stages. Without them (Workbench) no stage or move shows. */
  stages?: { id: string; name: string }[];
  labelOf?: (name: string) => string;
  onOpenTask?: (id: string) => void;
  /* Opens the agent's session; canOpenSession says when that is possible. */
  onOpenSession?: (attempt: TaskAttempt) => void;
  canOpenSession?: (attempt: TaskAttempt) => boolean;
  /* Types a message into the leader's own session. Without it a plan change
     goes through the task service, which can only add a step. */
  onAskLeader?: (message: string) => Promise<void>;
}

interface Confirm
  extends Pick<ImpactDialogProps, "input" | "title" | "confirmLabel" | "danger" | "askReason" | "auto" | "note"> {
  /* Runs after the action went through. */
  onApplied?: () => void;
}

export function TaskDetail(props: TaskDetailProps) {
  return (
    <TaskScopeProvider scope={props.feed.scope}>
      <TaskDetailContent {...props} />
    </TaskScopeProvider>
  );
}

function TaskDetailContent(props: TaskDetailProps) {
  const { feed, task, tab, onTab, idInBar = false, wide, stages } = props;
  const defaultLabelOf = useTaskAgentLabel(feed.scope);
  const labelOf = props.labelOf ?? defaultLabelOf;
  /* The controls of the Project task graph stay out of the Workbench. */
  const project = feed.scope?.kind === "project";
  const groups = useStepGroups(task, stages);
  const [stepTools, setStepTools] = useState<HTMLElement | null>(null);
  const memory = useGraphMemory();
  const [node, openNode] = useState("");
  const [gone, setGone] = useState("");
  const setNode = (id: string) => {
    openNode(id);
    setGone("");
    if (id) groups.reveal(id);
  };
  /* The open step left the plan: go to what is left of its branch, and say so. */
  const [plan, setPlan] = useState(task.plan);
  if (plan !== task.plan) {
    setPlan(task.plan);
    if (project && node && node !== COORDINATOR_ID && !task.plan.nodes.some((n) => n.id === node)) {
      const next = survivor(plan, task.plan, node);
      const name = (id: string, nodes: TaskNode[]) => nodes.find((n) => n.id === id)?.title ?? "the coordinator";
      openNode(next);
      groups.reveal(next);
      setGone("“" + name(node, plan.nodes) + "” is no longer in the plan. This is " + (next === COORDINATOR_ID ? "the coordinator" : "“" + name(next, task.plan.nodes) + "”, the step before it") + ".");
    }
  }
  const [dialog, setDialog] = useState<{ kind: "follow_up" | "strategy" } | { kind: "plan"; op: PlanOp; node: TaskNode } | null>(null);
  const hasList = !!task.done_when?.length;
  const [selection, setGraphView] = useState<string>();
  const graphView = !hasList && selection === "done_when" ? "graph" :
    selection ?? (hasList && isReviewDecision(pendingDecision(task)) ? "done_when" : "graph");
  const [confirm, setConfirm] = useState<Confirm | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLButtonElement>(null);
  const splitRef = useRef<HTMLDivElement>(null);
  const lastNode = useRef("");
  /* Opening a step replaces the view, and "All steps" restores it. When the
     previously focused button disappears, hand focus to its counterpart. */
  useEffect(() => {
    const before = lastNode.current;
    lastNode.current = node;
    const lost = !document.activeElement || document.activeElement === document.body;
    if (before === node || !lost) return;
    const split = splitRef.current;
    const buttons = Array.from(split?.querySelectorAll<HTMLElement>("[data-step], [data-node]") ?? []);
    const target = node
      ? split?.querySelector<HTMLElement>(".tk-back")
      : (buttons.find((b) => b.dataset.step === before) ?? buttons.find((b) => b.dataset.node === before));
    target?.focus();
  }, [node]);

  const allowed = task.allowed_actions;
  const events = useMemo(() => feed.events.filter((e) => e.task_id === task.id), [feed.events, task.id]);
  const decision = pendingDecision(task);
  const stage = stages?.find((s) => s.id === task.stage_id);
  const device = feed.scope?.device;

  const run = async (name: string, work: () => Promise<unknown>): Promise<boolean> => {
    if (busy) return false;
    setBusy(name);
    setError("");
    try {
      await work();
      return true;
    } catch (err) {
      setError(taskErrorText(err));
      return false;
    } finally {
      setBusy("");
    }
  };
  /* An action on a Done Project task can start a new one: go there. */
  const follow = (next: Task) => {
    if (project && next?.id && next.id !== task.id) props.onOpenTask?.(next.id);
  };
  const act = (input: ActionInput) => run(input.action, async () => follow(await feed.act(task, input)));

  const failedStep = task.plan.nodes.some((n) => n.state === "failed");
  const menu: ReactNode[] = [];
  const add = (action: TaskAction, icon: string, onClick: () => void, danger = false) => {
    if (!allowed.includes(action)) return;
    menu.push(
      <MenuItem
        key={action}
        icon={icon}
        danger={danger}
        onClick={() => {
          setMenuOpen(false);
          onClick();
        }}
      >
        {ACTION_LABEL[action]}
      </MenuItem>
    );
  };
  if (stages && allowed.includes("move")) {
    for (const s of stages) {
      if (s.id === task.stage_id) continue;
      menu.push(
        <MenuItem
          key={"move-" + s.id}
          icon="arrow-right"
          onClick={() => {
            setMenuOpen(false);
            setConfirm(moveTo(s));
          }}
        >
          Move to {s.name}
        </MenuItem>
      );
    }
  }
  /* A failed step has its own Retry; the task shows one only without it. */
  if (!failedStep) add("retry", "refresh-cw", () => void act({ action: "retry" }));
  if (project && allowed.includes("set_strategy")) add("set_strategy", "users-round", () => setDialog({ kind: "strategy" }));
  if (project && allowed.includes("follow_up")) add("follow_up", "corner-down-right", () => setDialog({ kind: "follow_up" }));
  /* A follow-up does what reopening a finished Project task did. */
  else add("reopen", "undo-2", () =>
    setConfirm({ input: { action: "reopen" }, title: "Reopen this task?", confirmLabel: "Reopen task" })
  );
  if (menu.length && allowed.includes("cancel")) menu.push(<MenuSeparator key="sep" />);
  add(
    "cancel",
    "ban",
    () =>
      setConfirm({
        input: { action: "cancel" },
        title: "Cancel this task?",
        confirmLabel: "Cancel task",
        danger: true,
        askReason: "Reason (optional)",
      }),
    true
  );

  const selected = task.plan.nodes.find((n) => n.id === node) ?? null;
  const restoreFile = (item: TaskArtifact) =>
    setConfirm({
      input: { action: "restore_artifact", artifact: { id: item.id } },
      title: "Restore " + versionName(item) + "?",
      confirmLabel: "Restore this version",
      note:
        "It becomes the current version again. " +
        (task.state === "done" ? "" : "Lana checks the steps that use it again. ") +
        "The other versions stay, and Lana never overwrites a file that you changed yourself.",
    });
  const nodeView =
    node === COORDINATOR_ID ? (
      <CoordinatorDetail task={task} labelOf={labelOf} device={device} onBack={() => setNode("")} project={project} />
    ) : selected ? (
      <NodeDetail
        {...props}
        key={selected.id}
        labelOf={labelOf}
        node={selected}
        busy={busy}
        act={act}
        onConfirm={setConfirm}
        onRestoreFile={restoreFile}
        onBack={() => setNode("")}
        onSelect={setNode}
        onPlan={(op) => setDialog({ kind: "plan", op, node: selected })}
      />
    ) : null;

  const graph = (
    <>
      {repairing(task) && (
        <div className="tk-review-return" role="status">
          <Ic name="undo-2" size={16} />
          <b>Review{task.review_round ? " " + task.review_round : ""} → In Progress</b>
          {hasList && !wide && (
            <Button size="sm" variant="ghost" onClick={() => setGraphView("done_when")}>View feedback</Button>
          )}
        </div>
      )}
      <TaskGraph
        task={task}
        selected={node}
        onSelect={setNode}
        labelOf={labelOf}
        device={device}
        {...(project ? { groups, memory } : {})}
      />
    </>
  );
  const goneNote = gone ? (
    <p className="tk-note" role="status">
      {gone}
    </p>
  ) : null;
  const activity = <Activity key={task.id} task={task} events={events} labelOf={labelOf} device={device} showDays={Boolean(wide)} />;
  const summary = taskSummary(task, labelOf);
  const nextStep = upNext(task, labelOf);
  /* Wide has no Activity tab: it sits beside the graph. */
  const proof = proofTab(task);
  const showProof = tab === "proof" && proof.length > 0;
  const hasFiles = task.changed_files.length > 0;
  const showFiles = () => onTab("files");
  const shown: TaskTab = tab === "files" && !hasFiles ? "overview" : tab === "proof" || (wide && tab === "activity") ? "graph" : tab;

  const openStep = (id: string) => {
    setNode(id);
    onTab("graph");
  };
  const openGroup = (id: string) => {
    groups.reveal(id);
    onTab("graph");
  };
  const restore = (revision: number) =>
    setConfirm({
      input: { action: "restore_plan", plan_revision: revision },
      title: "Go back to version " + revision + " of the plan?",
      confirmLabel: "Restore this plan",
      askReason: "Reason (optional)",
    });

  return (
    <div className={"tk-detail" + (wide ? " is-wide" : "")}>
      <header className="tk-detail-head">
        <div className="tk-detail-title">
          <div className="tk-detail-heading">
            {idInBar ? null : <TaskIdLine task={task} />}
            <h2 data-tip-compact={task.title}>{task.title}</h2>
          </div>
          {project && !task.pause && allowed.includes("pause") ? (
            <Button
              size="sm"
              icon="pause"
              data-tip="Stops every agent now. Finished work stays."
              loading={busy === "pause"}
              disabled={Boolean(busy)}
              onClick={() => void act({ action: "pause" })}
            >
              Pause
            </Button>
          ) : null}
          {menu.length ? (
            <>
              <IconButton
                ref={menuRef}
                size="sm"
                icon="ellipsis"
                label="Task actions"
                aria-haspopup="menu"
                aria-expanded={menuOpen}
                onClick={() => setMenuOpen((open) => !open)}
              />
              <Menu anchorRef={menuRef} open={menuOpen} onClose={() => setMenuOpen(false)} align="end">
                {menu}
              </Menu>
            </>
          ) : null}
        </div>
        <div className="tk-detail-meta">
          <TaskBadge state={task.state} label={task.pause ? (task.pause.state === "paused" ? "Paused" : "Pausing") : undefined} />
          {stage && !task.pause && !(stage.id === "need_you" && task.state === "needs_input") && stage.name !== taskLook(task.state).label ? <span>{stage.name}</span> : null}
          {task.coordinator ? (
            <span className="tk-lead-chip">
              <AgentMark name={task.coordinator} device={device} size={18} />
              <b>{labelOf(task.coordinator)}</b>
              <span className="tk-muted">Coordinator</span>
            </span>
          ) : null}
          {project ? <PriorityPicker task={task} busy={busy} act={act} /> : null}
          {project ? <FollowUpOf tasks={feed.tasks} task={task} onOpenTask={props.onOpenTask} /> : null}
        </div>
        {feed.stale ? (
          <p className="tk-stale" role="status">
            <Ic name="cloud-off" size={14} />
            Connection lost. This is the last known state.
          </p>
        ) : null}
        {project ? <PauseStrip task={task} busy={busy} act={act} /> : null}
        {allowed.includes("start") && !task.pause ? (
          <div className="tk-start">
            <span>{task.plan.nodes.length ? "The plan is ready. Nothing runs until you start it." : "Nothing has started yet."}</span>
            <Button
              size="sm"
              variant="primary"
              icon="play"
              loading={busy === "start"}
              onClick={() => void act({ action: "start" })}
            >
              Start work
            </Button>
          </div>
        ) : null}
        {/* After a stopped step nothing asks a question and nothing runs. A
            board has its columns for this; the Workbench needs a button. */}
        {!stages && task.state === "needs_input" && !decision && allowed.includes("move") ? (
          <div className="tk-start">
            <span>The work is stopped.</span>
            <Button
              size="sm"
              variant="primary"
              icon="play"
              loading={busy === "move"}
              onClick={() => void act({ action: "move", stage_id: "in_progress" })}
            >
              Continue work
            </Button>
          </div>
        ) : null}
        {error ? <InlineError>{error}</InlineError> : null}
      </header>

      <SectionGroup>
      <div className="tk-tabbar">
      <Tabs
        aria-label="Task sections"
        className="tk-tabs"
        value={shown}
        onChange={(value) => onTab(value as TaskTab)}
        items={[
          { value: "overview", label: "Overview" },
          ...(wide
            ? [{ value: "graph", label: "Graph and activity" }]
            : [{ value: "graph", label: "Graph" }, { value: "activity", label: "Activity" }]),
          ...(hasFiles ? [{ value: "files", label: "Files", count: task.changed_files.length }] : []),
        ]}
      />
      {shown === "overview" ? <ExpandAllSections /> : null}
      </div>

      {shown === "overview" ? (
        <div className="tk-scroll tk-overview">
          <Overview
            {...props}
            labelOf={labelOf}
            onSelectStep={openStep}
            groups={project ? groups : undefined}
            onOpenGroup={openGroup}
            onRestore={restore}
            onRestoreFile={restoreFile}
            onFollowUp={() => setDialog({ kind: "follow_up" })}
            busy={busy}
            act={act}
          />
        </div>
      ) : shown === "files" ? (
        <TaskFiles feed={feed} task={task} />
      ) : shown === "graph" ? (
        wide && !showProof ? (
          <div ref={splitRef} className="tk-graph-split">
            <div className="tk-graph-stage">{graph}</div>
            <div className="tk-scroll tk-graph-side">
              {!nodeView && decision ? (
                <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} onFiles={hasFiles ? showFiles : undefined} />
              ) : null}
              {goneNote}
              {nodeView ?? (
                <>
                  <section className="tk-side-activity" aria-label="Activity">
                    <h3>Activity</h3>
                    {activity}
                  </section>
                  {nextStep ? (
                    <section className="tk-up-next" aria-label="Up next">
                      <h4>Up next</h4>
                      <p>
                        <AgentMark name={nextStep.agent || task.coordinator || "Lana"} device={device} size={22} />
                        <span>{nextStep.text}</span>
                      </p>
                    </section>
                  ) : null}
                </>
              )}
            </div>
          </div>
        ) : (
          <div ref={splitRef} className="tk-graph-pane">
            {nodeView && !showProof ? (
              <div className="tk-scroll">
                {goneNote}
                {nodeView}
              </div>
            ) : (
              <>
                <div className="tk-graph-bar">
                  <Seg
                    aria-label="Graph view"
                    onKeyDown={switchTaskView}
                    value={showProof ? tab : graphView}
                    onChange={(value) => {
                      if (value === "proof") return onTab("proof");
                      if (tab === "proof") onTab("graph");
                      setGraphView(value);
                    }}
                    options={[
                      { value: "graph", label: "Graph", icon: "workflow" },
                      { value: "steps", label: "Steps", icon: "list" },
                      ...(hasList ? [{ value: "done_when", label: "Done when", icon: "list-checks" }] : []),
                      ...proof,
                    ]}
                  />
                  <span ref={setStepTools} className="tk-bar-tools" />
                  <span className="tk-graph-prog">{!showProof && graphView === "done_when" ? roundText(task) : taskProgressText(task)}</span>
                </div>
                {showProof ? (
                  <div className="tk-scroll"><TaskProof mode="panel" feed={feed} task={task} onOpenTask={props.onOpenTask} /></div>
                ) : graphView === "done_when" ? (
                  <DonePanel task={task} feed={feed} labelOf={labelOf} />
                ) : graphView === "graph" ? (
                  <div className="tk-graph-wrap">
                    {graph}
                    {decision ? (
                      <div className="tk-graph-below">
                        <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} onFiles={hasFiles ? showFiles : undefined} />
                      </div>
                    ) : summary.title || summary.detail ? (
                      <div className="tk-graph-foot">
                        <div className="tk-graph-foot-text">
                          {summary.title ? <b>{summary.title}</b> : null}
                          {summary.detail ? <DecisionText text={summary.detail} {...ERROR_FOLD} /> : null}
                        </div>
                        <Button size="sm" icon="activity" onClick={() => onTab("activity")}>
                          Activity
                        </Button>
                      </div>
                    ) : null}
                  </div>
                ) : (
                  <div className="tk-scroll">
                    {decision ? (
                      <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} onFiles={hasFiles ? showFiles : undefined} />
                    ) : null}
                    <StepList
                      task={task}
                      toolsIn={stepTools}
                      selected={node}
                      onSelect={setNode}
                      labelOf={labelOf}
                      device={device}
                      groups={project ? groups : undefined}
                    />
                  </div>
                )}
              </>
            )}
          </div>
        )
      ) : (
        <div className="tk-scroll">{activity}</div>
      )}
      </SectionGroup>

      <Composer
        task={task}
        busy={busy}
        leadName={task.coordinator ? labelOf(task.coordinator) : "the coordinator"}
        onSend={(message) => act({ action: "steer", message })}
        asksLeader={Boolean(props.onAskLeader)}
        about={project && selected ? selected.title : ""}
        onPlan={(message, done) => {
          const ask = props.onAskLeader;
          /* The step on screen is what the owner means by "this". */
          const step = project ? selected : null;
          if (!ask) setConfirm({ ...planChange(message, step?.id), onApplied: done });
          else {
            const about = project ? " (plan version " + task.plan.revision + ")" + (step ? ", at the step “" + step.title + "” (" + step.id + ")" : "") : "";
            void run("ask", () => ask("Change the plan of Lana task " + taskKey(task) + about + ": " + message)).then((ok) => ok && done());
          }
        }}
      />

      {dialog?.kind === "follow_up" ? (
        <FollowUpDialog feed={feed} task={task} onClose={() => setDialog(null)} onOpenTask={props.onOpenTask} />
      ) : dialog?.kind === "strategy" ? (
        <StrategyDialog feed={feed} task={task} onClose={() => setDialog(null)} />
      ) : dialog?.kind === "plan" ? (
        <PlanEditDialog feed={feed} task={task} node={dialog.node} op={dialog.op} onClose={() => setDialog(null)} />
      ) : null}

      {confirm ? (
        <ImpactDialog
          feed={feed}
          task={task}
          input={confirm.input}
          title={confirm.title}
          confirmLabel={confirm.confirmLabel}
          danger={confirm.danger}
          askReason={confirm.askReason}
          auto={confirm.auto}
          note={confirm.note}
          onClose={() => setConfirm(null)}
          onDone={(next) => {
            confirm.onApplied?.();
            follow(next);
          }}
        />
      ) : null}
    </div>
  );
}

export function moveTo(stage: { id: string; name: string }): Confirm {
  return {
    input: { action: "move", stage_id: stage.id },
    title: "Move to " + stage.name + "?",
    confirmLabel: "Move to " + stage.name,
    auto: true,
  };
}

function planChange(message: string, step?: string): Confirm {
  return {
    input: { action: "revise_plan", message, ...(step ? { node_id: step } : {}) },
    title: "Change the plan?",
    confirmLabel: "Apply new plan",
  };
}

/* The key and the age of a task. A host with its own bar shows it there. */
export function TaskIdLine({ task }: { task: Task }) {
  return (
    <span className="tk-detail-id">
      {taskKey(task) ? <span className="tk-mono">{taskKey(task)}</span> : null}
      {task.updated_at ? <span>Updated {timeAgo(task.updated_at)}</span> : null}
    </span>
  );
}

/* Overview (D1) */

const CHECK_LOOK = {
  passed: { glyph: "check", tone: "green", label: "Passed" },
  failed: { glyph: "cross", tone: "red", label: "Failed" },
  running: { glyph: "half", tone: "accent", label: "Running" },
  pending: { glyph: "empty", tone: "gray", label: "Not run yet" },
} as const;

function checkStepTitle(task: Task, check: TaskCheck): string {
  if (!check.node_id) return "";
  return task.plan.nodes.find((node) => node.id === check.node_id)?.title ?? "";
}

/* An old run of a step, or a failed check that the passed step outgrew. */
function isEarlierCheck(task: Task, check: TaskCheck): boolean {
  if (!check.attempt_id || !check.node_id) return false;
  const newest = attemptsOf(task, check.node_id)[0];
  if (newest && check.attempt_id !== newest.id) return true;
  const node = task.plan.nodes.find((n) => n.id === check.node_id);
  return check.title === "The run" && check.state === "failed" && node?.state === "passed";
}

function splitChecks(task: Task, checks: TaskCheck[]) {
  const current: TaskCheck[] = [];
  const earlier: TaskCheck[] = [];
  for (const check of checks) (isEarlierCheck(task, check) ? earlier : current).push(check);
  return { current, earlier };
}

function checksSummary(groups: { current: TaskCheck[]; earlier: TaskCheck[] }): string {
  const failed = groups.current.filter((c) => c.state === "failed").length;
  if (failed) return failed + " failed";
  if (groups.current.length) {
    if (groups.current.every((c) => c.state === "passed")) return "All passed";
    const passed = groups.current.filter((c) => c.state === "passed").length;
    return passed + " of " + groups.current.length + " passed";
  }
  return groups.earlier.length ? groups.earlier.length + " earlier" : "";
}

const OUTDATED_LOOK = { glyph: "empty", tone: "gray", label: "Outdated" } as const;

function Checks({ task, checks, showStep = false }: { task: Task; checks: TaskCheck[]; showStep?: boolean }) {
  const { current, earlier } = splitChecks(task, checks);
  const stepTitle = (check: TaskCheck) => (showStep ? checkStepTitle(task, check) : "");
  return (
    <>
      {current.length ? (
        <ul className="tk-rows">
          {current.map((check, index) => (
            <CheckRow key={check.id || check.title + "-" + index} check={check} stepTitle={stepTitle(check)} />
          ))}
        </ul>
      ) : null}
      {earlier.length ? <EarlierChecks checks={earlier} stepTitle={stepTitle} /> : null}
    </>
  );
}

function EarlierChecks({ checks, stepTitle }: { checks: TaskCheck[]; stepTitle: (check: TaskCheck) => string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="tk-earlier-checks">
      <button type="button" className="tk-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
        {checks.length} from earlier runs
        <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
      </button>
      {open ? (
        <ul className="tk-rows tk-earlier-list">
          {checks.map((check, index) => (
            <CheckRow key={check.id || check.title + "-" + index} check={check} stepTitle={stepTitle(check)} earlier />
          ))}
        </ul>
      ) : null}
    </div>
  );
}

function Fold({ open, what, onToggle }: { open: boolean; what: string; onToggle: () => void }) {
  return (
    <button type="button" className="tk-fold" aria-expanded={open} onClick={onToggle}>
      {(open ? "Hide " : "Show ") + what}
      <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
    </button>
  );
}

/* A request of many lines shows its start until the owner opens it. */
function LongText({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 500 || text.split("\n").length > 8;
  return (
    <>
      <p className={cn("tk-pre", long && !open && "tk-clamp")}>{text}</p>
      {long ? <Fold open={open} what="full request" onToggle={() => setOpen(!open)} /> : null}
    </>
  );
}

/* The output of a command and a long explanation stay closed until asked for.
   The output of a failed command starts open: it says what went wrong. */
function CheckRow({ check, stepTitle = "", earlier = false }: { check: TaskCheck; stepTitle?: string; earlier?: boolean }) {
  const outdated = earlier && check.invalidated;
  const look = outdated ? OUTDATED_LOOK : CHECK_LOOK[check.state];
  const detail = outdated ? "An earlier run. It no longer counts." : cleanCheckDetail(check.detail);
  const output = detail.includes("\n");
  const long = output || detail.length > 160;
  const [chosen, setChosen] = useState<boolean | null>(null);
  const open = chosen ?? (output && check.state === "failed");
  const name = check.title === "evidence_missing" ? "Proof" : check.title;
  return (
    <li className="tk-check">
      <StatusGlyph glyph={look.glyph} size={16} />
      <span className="tk-row-text">
        <span className="tk-check-name">
          <b>{name}</b>
          {stepTitle ? <span className="tk-check-step">{stepTitle}</span> : null}
        </span>
        {detail && !output ? <span className={cn(long && !open && "tk-clamp")}>{detail}</span> : null}
        {long ? (
          <Fold open={open} what={output ? "output" : "details"} onToggle={() => setChosen(!open)} />
        ) : null}
      </span>
      <Badge tone={look.tone} className="tk-badge">
        {look.label}
      </Badge>
      {output && open ? <pre className="tk-check-output" tabIndex={0} aria-label={"Output of " + name}>{detail}</pre> : null}
    </li>
  );
}

/* A Lana agent works in a chat, a coding tool in a Workbench terminal. */
const sessionLabel = (a: TaskAttempt) => (a.session_kind === "chat" ? "Open chat" : "Go to terminal");
const sessionIcon = (a: TaskAttempt) => (a.session_kind === "chat" ? "messages-square" : "square-terminal");

const AUTONOMY_LABEL: Record<string, string> = { ask_first: "Ask first", auto: "Auto", full_auto: "Full auto" };

type ProgressRow =
  | { kind: "group"; key: string; group: StepGroup; finished: boolean }
  | { kind: "node"; key: string; node: TaskNode; finished: boolean };

function Overview({
  feed,
  task,
  labelOf,
  onTab,
  onOpenTask,
  onOpenSession,
  canOpenSession,
  onSelectStep,
  groups,
  onOpenGroup,
  onRestore,
  onRestoreFile,
  onFollowUp,
  busy,
  act,
}: TaskDetailProps & {
  labelOf: (name: string) => string;
  onSelectStep: (id: string) => void;
  /* Only for a Project task. */
  groups?: StepGroups;
  onOpenGroup: (id: string) => void;
  onRestore: (revision: number) => void;
  onRestoreFile: (item: TaskArtifact) => void;
  onFollowUp: () => void;
  busy: string;
  act: (input: ActionInput) => Promise<boolean>;
}) {
  const decision = pendingDecision(task);
  const now = currentLine(task, labelOf);
  const stepAgent = useStepAgent(labelOf);
  const [finishedOpen, setFinishedOpen] = useState(false);
  const steps = useMemo(() => stepOrder(task.plan), [task.plan]);
  const children = childrenOf(feed.tasks, task.id);
  const parent = task.parent_id ? taskById(feed.tasks, task.parent_id) : undefined;
  const changes = taskChanges(task);
  const changeSummary = changes ? changedFilesSummary(changes.files) : null;
  const results = resultArtifacts(task.artifacts);
  const outcome = summaryText(task.outcome);
  /* A finished Project task starts with its report, which has the outcome, the
     files and, when the owner asked for some, the proof. */
  const report = Boolean(groups) && task.state === "done";
  const listed = report ? results.filter((a) => !reportFiles(task).includes(a)) : results;
  const home = new Map(groups?.list.flatMap((g) => g.nodes.map((n) => [n.id, g] as const)));
  const openable = useMemo(
    () =>
      task.attempts.find(
        (a) => Boolean(a.session_id && onOpenSession && (!canOpenSession || canOpenSession(a)))
      ),
    [task.attempts, onOpenSession, canOpenSession]
  );
  const working = task.attempts.find((a) => a.state === "running");

  const seen = new Set<string>();
  const stepRows: ProgressRow[] = [];
  for (const node of steps) {
    const group = home.get(node.id);
    if (group) {
      if (seen.has(group.id)) continue;
      seen.add(group.id);
      stepRows.push({
        kind: "group",
        key: group.id,
        group,
        finished: group.nodes.every((n) => n.state === "passed" || n.state === "skipped"),
      });
      continue;
    }
    stepRows.push({ kind: "node", key: node.id, node, finished: node.state === "passed" || node.state === "skipped" });
  }
  const folding = steps.length > 6;
  const activeRows = folding ? stepRows.filter((row) => !row.finished) : stepRows;
  const finishedRows = folding ? stepRows.filter((row) => row.finished) : [];
  const finishedCount = finishedRows.reduce((total, row) => total + (row.kind === "group" ? row.group.nodes.length : 1), 0);
  const checkGroups = splitChecks(task, task.checks);
  const requestLine = firstTextLine(task.brief);
  const linked = children.length ? children : parent ? [parent] : [];
  const linkedTitle = children.length ? "Child tasks" : "Part of";
  const linkedSummary = children.length
    ? children.length + (children.length === 1 ? " child" : " children")
    : "1 parent";

  const progressRow = (row: ProgressRow) => {
    if (row.kind === "group") {
      const group = row.group;
      const state = nodeLook(groupState(task, group));
      return (
        <button type="button" className="tk-ov-step" onClick={() => onOpenGroup(group.id)}>
          <StatusGlyph glyph={state.glyph} size={16} />
          <span className="tk-ov-step-text">
            <b>{group.title}</b>
            <span className="tk-clamp-2">{groupCount(group) + " · " + groupLine(task, group)}</span>
          </span>
          <Badge tone={state.tone} className="tk-badge">
            {state.label}
          </Badge>
          <Ic name="chevron-right" size={14} className="tk-muted" />
        </button>
      );
    }
    const node = row.node;
    const look = nodeLook(node.state);
    const sub =
      node.state === "skipped"
        ? node.reason
          ? plainReason(summaryText(node.reason))
          : "Not needed"
        : stepAgent(node);
    return (
      <button type="button" className="tk-ov-step" onClick={() => onSelectStep(node.id)}>
        <StatusGlyph glyph={look.glyph} size={16} />
        <span className="tk-ov-step-text">
          <b>{node.title}</b>
          <span className="tk-clamp-2">{sub}</span>
        </span>
        <Badge tone={look.tone} className="tk-badge">
          {look.label}
        </Badge>
        <Ic name="chevron-right" size={14} className="tk-muted" />
      </button>
    );
  };

  const onFiles = task.changed_files.length ? () => onTab("files") : undefined;

  /* A question comes first, except one about the list, which follows the list. */
  const reviewing = isReviewDecision(decision);
  const question = decision ? (
    <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} onFiles={onFiles} />
  ) : null;

  return (
    <>
      {report ? (
        <FinalReport
          feed={feed}
          task={task}
          labelOf={labelOf}
          busy={busy}
          act={act}
          onFiles={onFiles}
          onProof={() => onTab("proof")}
          onFollowUp={onFollowUp}
          onRestore={onRestoreFile}
        />
      ) : (
        <TaskResult feed={feed} task={task} onFiles={onFiles} />
      )}
      {reviewing ? null : question}
      {!!task.done_when?.length && <DoneList task={task} feed={feed} labelOf={labelOf} />}
      {reviewing ? question : null}
      {task.state === "failed" ? (
        <InlineError>{task.reason ? plainReason(task.reason) : "A step failed and could not recover. Retry it, change the plan, or cancel the task."}</InlineError>
      ) : null}
      {task.state === "canceling" ? (
        <p className="tk-note" role="status">
          Stopping the agents. The task is canceled when every one of them confirms.
        </p>
      ) : null}
      <Section id="overview.progress" title="Progress" summary={taskProgressText(task)} defaultOpen>
        {task.progress.total > 0 ? (
          <Progress
            value={task.progress.completed / task.progress.total}
            tone={task.state === "done" ? "green" : undefined}
            aria-label={taskProgressText(task)}
          />
        ) : null}
        {steps.length ? (
          <ul className="tk-ov-steps">
            {activeRows.map((row) => (
              <li key={row.key}>{progressRow(row)}</li>
            ))}
            {folding && finishedRows.length ? (
              <li key="__finished">
                <button
                  type="button"
                  className="tk-ov-step tk-ov-finish"
                  aria-expanded={finishedOpen}
                  onClick={() => setFinishedOpen(!finishedOpen)}
                >
                  <Ic name={finishedOpen ? "chevron-down" : "chevron-right"} size={16} />
                  <span className="tk-ov-step-text">
                    <b>{finishedCount} finished {finishedCount === 1 ? "step" : "steps"}</b>
                  </span>
                </button>
                {finishedOpen ? (
                  <ul className="tk-ov-finished">
                    {finishedRows.map((row) => (
                      <li key={row.key}>{progressRow(row)}</li>
                    ))}
                  </ul>
                ) : null}
              </li>
            ) : null}
          </ul>
        ) : (
          <p className="tk-clamp-2">{(task.state === "done" ? "" : now) || taskProgressText(task)}</p>
        )}
        <div className="tk-ov-acts">
          <Button size="sm" icon="workflow" onClick={() => onTab("graph")}>
            View graph
          </Button>
          {openable ? (
            <Button size="sm" icon={sessionIcon(openable)} onClick={() => onOpenSession?.(openable)}>
              {sessionLabel(openable)}
            </Button>
          ) : working ? (
            <Button size="sm" icon="square-terminal" onClick={() => onSelectStep(working.node_id)}>
              Show terminal
            </Button>
          ) : null}
        </div>
      </Section>
      {report && !task.evidence_requests?.length ? null : (
        <TaskProof mode="overview" feed={feed} task={task} onView={() => onTab("proof")} onOpenTask={onOpenTask} />
      )}
      {outcome && !report ? (
        <Section id="overview.outcome" title="Outcome" defaultOpen>
          <p className="tk-pre">{outcome}</p>
        </Section>
      ) : null}
      {task.brief ? (
        <Section id="overview.request" className="tk-previewed" title="Request" summary={requestLine} defaultOpen={task.state === "todo"}>
          <LongText key={task.id} text={task.brief} />
        </Section>
      ) : null}
      {linked.length ? (
        <Section id="overview.children" title={linkedTitle} summary={linkedSummary} defaultOpen>
          <ul className="tk-rows">
            {linked.map((t) => (
              <li key={t.id}>
                <button type="button" className="tk-link-row" disabled={!onOpenTask} onClick={() => onOpenTask?.(t.id)}>
                  <span className="tk-row-text">
                    <b>{t.title}</b>
                    <span>{taskProgressText(t)}</span>
                  </span>
                  <TaskBadge state={t.state} />
                </button>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
      {groups ? <FollowUps tasks={feed.tasks} task={task} onOpenTask={onOpenTask} /> : null}
      {task.checks.length ? (
        <Section
          id="overview.checks"
          title="Checks"
          summary={checksSummary(checkGroups)}
          defaultOpen={false}
          attention={checkGroups.current.some((c) => c.state === "failed")}
        >
          <Checks task={task} checks={task.checks} showStep />
        </Section>
      ) : null}
      {changes && changeSummary ? (
        <Section
          id="overview.changes"
          title="Changes"
          summary={changeSummary.title}
          defaultOpen
          static={!changeSummary.detail}
          actions={<ViewChanges feed={feed} task={task} />}
        >
          {changeSummary.detail ? <p>{changeSummary.detail}</p> : null}
        </Section>
      ) : null}
      {groups ? (
        <ArtifactList
          title="Results"
          sectionId="overview.results"
          defaultOpen={false}
          scope={feed.scope}
          task={task}
          items={listed}
          onRestore={onRestoreFile}
        />
      ) : (
        <ArtifactList
          title="Results"
          sectionId="overview.results"
          defaultOpen={false}
          scope={feed.scope}
          task={task}
          items={results}
          onRestore={onRestoreFile}
        />
      )}
      {groups ? <PlanHistory scope={feed.scope} task={task} labelOf={labelOf} onRestore={onRestore} /> : null}
      <Section id="overview.advanced" title="Advanced" defaultOpen={false} className="tk-advanced">
        <dl>
          <Fact label="Task ID" value={task.id} mono />
          <Fact label="Branch" value={changes?.branch ?? ""} mono midCut />
          <Fact label="Worktree" value={changes?.worktree ?? ""} mono midCut />
          <Fact label="Candidate" value={changes?.ref ?? ""} mono />
          <Fact label="Coordinator" value={task.coordinator ? labelOf(task.coordinator) : "Not assigned"} />
          <Fact label="Approval" value={AUTONOMY_LABEL[task.autonomy] ?? task.autonomy} />
          <Fact label="Strategy" value={groups && (task.strategy !== "auto" || task.workers) ? strategyText(task) : ""} />
          <Fact label="Questions go to" value={QUESTION_OPTIONS.find((o) => o.value === task.questions)?.label ?? ""} />
          <Fact label="Plan version" value={task.plan.revision ? String(task.plan.revision) : ""} />
          <Fact label="Source session" value={task.source_session_id} mono />
        </dl>
      </Section>
    </>
  );
}

/* Named only when it is not this laptop. */
function LaptopFact({ id }: { id: string }) {
  return <Fact label="Laptop" value={useLiveDeviceName(id) ?? ""} />;
}

function Fact({ label, value, mono, midCut }: { label: string; value: string; mono?: boolean; midCut?: boolean }) {
  if (!value) return null;
  return (
    <div>
      <dt>{label}</dt>
      <dd className={mono && !midCut ? "tk-mono" : undefined}>
        {midCut ? <MidCut value={value} className={mono ? "tk-mono" : undefined} /> : value}
      </dd>
    </div>
  );
}

function elapsed(ms: number) {
  if (ms < 1000) return "<1 s";
  const seconds = Math.floor(ms / 1000);
  return seconds < 60 ? seconds + " s" : Math.floor(seconds / 60) + " m " + (seconds % 60) + " s";
}

function RunMetrics({ attempt }: { attempt: TaskAttempt }) {
  const m = attempt.metrics;
  if (!m) return null;
  return (
    <section className="tk-run-metrics" aria-label="Run activity">
      {m.warning && <p role="status">{m.warning}</p>}
      <dl>
        <Fact label="Activity" value={m.phase} />
        <Fact label="Last progress" value={m.last_progress_at ? dateTimeOf(m.last_progress_at) : ""} />
        {m.tools > 0 && <>
          <Fact label="Tool calls" value={m.tools + " in " + m.turns + " rounds"} />
          <Fact label="Tool time" value={elapsed(m.tool_ms)} />
          {m.wait_rounds > 0 && <Fact label="Of which waiting" value={elapsed(m.wait_ms) + " in " + m.wait_rounds + " rounds"} />}
          <Fact label="Model and overhead (est.)" value={elapsed(m.estimated_model_ms)} />
          <Fact label="Reads" value={m.reads + (m.unique_reads ? " across " + m.unique_reads + " files" : "") + " · " + m.repeated_reads + " repeated"} />
          <Fact label="Edits and commands" value={m.edits + " edits · " + m.commands + " commands"} />
          <Fact label="Rounds without progress" value={String(m.stalled_turns)} />
        </>}
        {m.files > 0 && <Fact label="Files changed" value={String(m.files)} />}
        {m.context_tokens > 0 && <Fact label="Last input" value={m.context_tokens.toLocaleString() + " tokens"} />}
        {m.checks > 0 && <Fact label="Verification" value={m.checks + " checks · " + m.reused_checks + " reused · " + elapsed(m.check_ms)} />}
      </dl>
    </section>
  );
}

/* One step */

function BackRow({ onBack }: { onBack: () => void }) {
  return (
    <Button variant="ghost" size="sm" icon="arrow-left" className="tk-back" onClick={onBack}>
      All steps
    </Button>
  );
}

function CoordinatorDetail({
  task,
  labelOf,
  device,
  onBack,
  project,
}: {
  task: Task;
  labelOf: (name: string) => string;
  device?: string;
  onBack: () => void;
  project: boolean;
}) {
  return (
    <section className="tk-node-detail" aria-label="Coordinator">
      <BackRow onBack={onBack} />
      <h3>Coordinator</h3>
      <p className="tk-who">
        {task.coordinator ? <AgentMark name={task.coordinator} device={device} size={24} /> : null}
        {task.coordinator ? labelOf(task.coordinator) : "Not assigned yet"}
      </p>
      <p className="tk-muted">
        Plans the steps, assigns them and checks the results. It is not a step itself, so it does not count in the progress.
      </p>
      {project && task.allowed_actions.includes("revise_plan") ? (
        <p className="tk-muted">To change the whole plan, choose “Change plan” in the message field below.</p>
      ) : null}
    </section>
  );
}

function Lines({ id, title, items, single = true }: { id: string; title: string; items: string[]; single?: boolean }) {
  if (!items.length) return null;
  const summary = single && items.length === 1 ? items[0] : items.length + (items.length === 1 ? " item" : " items");
  return (
    <Section id={id} title={title} summary={summary} defaultOpen={false}>
      <ul className="tk-lines">
        {items.map((item, index) => (
          <li key={index}>{item}</li>
        ))}
      </ul>
    </Section>
  );
}

interface NodeDetailProps extends TaskDetailProps {
  node: TaskNode;
  labelOf: (name: string) => string;
  busy: string;
  act: (input: ActionInput) => Promise<boolean>;
  onConfirm: (confirm: Confirm) => void;
  onRestoreFile: (item: TaskArtifact) => void;
  onBack: () => void;
  onSelect: (id: string) => void;
  onPlan: (op: PlanOp) => void;
}

const NODE_ICON: Partial<Record<TaskAction, string>> = {
  take_over: "keyboard",
  give_back: "undo-2",
  stop_attempt: "square",
  retry: "refresh-cw",
  skip: "skip-forward",
};

function NodeDetail({
  feed,
  task,
  node,
  labelOf,
  busy,
  act,
  onConfirm,
  onRestoreFile,
  onBack,
  onOpenSession,
  canOpenSession,
  onSelect,
  onPlan,
}: NodeDetailProps) {
  const project = feed.scope?.kind === "project";
  const stepAgent = useStepAgent(labelOf);
  /* Words for the running agent, or for the next try of a failed step. */
  const [guiding, setGuiding] = useState<"" | "steer" | "retry">("");
  const [guidance, setGuidance] = useState("");
  // The attempt whose terminal is open.
  const [shown, setShown] = useState("");
  /* The newest attempt shows open, the earlier ones closed, until the owner
     changes that. */
  const [folded, setFolded] = useState<Record<string, boolean>>({});
  const attempts = attemptsOf(task, node.id);
  const attempt = attempts[0];
  const actions = nodeActions(task, node);
  /* Stop comes last, after the menu that changes the step. */
  const steps: (TaskAction | "plan")[] = project
    ? [...actions.filter((a) => a !== "stop_attempt"), "plan", ...actions.filter((a) => a === "stop_attempt")]
    : actions;
  const checks = task.checks.filter((c) => c.node_id === node.id);
  const checkGroups = splitChecks(task, checks);
  const before = node.depends_on.map((id) => task.plan.nodes.find((n) => n.id === id)?.title ?? id);
  const beforeSteps = project ? (dependenciesOf(task.plan).get(node.id) ?? []).flatMap((id) => task.plan.nodes.find((n) => n.id === id) ?? []) : [];
  const made = project ? resultArtifacts(task.artifacts).filter((a) => a.node_id === node.id) : [];
  const target = { node_id: node.id, attempt_id: attempt?.id || undefined };
  const openable = (a: TaskAttempt) => Boolean(a.session_id && onOpenSession && (!canOpenSession || canOpenSession(a)));
  const terminalButton = (a: TaskAttempt, ghost = false) =>
    a.agent !== "You" && !openable(a) ? (
      <Button size="sm" variant={ghost ? "ghost" : "secondary"} icon="square-terminal" aria-expanded={shown === a.id} onClick={() => setShown(shown === a.id ? "" : a.id)}>
        {shown === a.id ? "Hide terminal" : "Show terminal"}
      </Button>
    ) : null;
  const owned = attempt?.input_owner === "owner";
  const reason = node.reason ? plainReason(summaryText(node.reason)) : "";
  const goalLong = node.goal.length > 300;
  const goalFirst = firstTextLine(node.goal);
  /* The step says that it needs the owner, so it also takes the answer. */
  const question = task.decisions.find((d) => d.pending && d.node_id === node.id);
  const answered = task.decisions.filter((d) => d.kind === "worker_question" && d.node_id === node.id && d.response);

  const run = async (action: TaskAction) => {
    if (project && action === "retry") {
      setGuiding((now) => (now === "retry" ? "" : "retry"));
    } else if (action === "skip") {
      onConfirm({
        input: { action, node_id: node.id },
        title: "Skip this step?",
        confirmLabel: "Skip step",
        askReason: "Why is it not needed?",
      });
    } else if (action === "stop_attempt") {
      onConfirm({
        input: { action, ...target },
        title: "Stop this step?",
        confirmLabel: "Stop step",
        danger: true,
      });
    } else if ((await act({ action, ...target })) && action === "take_over" && attempt && openable(attempt)) {
      onOpenSession?.(attempt);
    }
  };

  return (
    <section className="tk-node-detail" aria-label={"Step: " + node.title}>
      <BackRow onBack={onBack} />
      <div className="tk-node-head">
        <h3>{node.title}</h3>
        <NodeStatus state={node.state} />
      </div>
      <p className="tk-who">
        {node.assignee ? <AgentMark name={node.assignee} device={feed.scope?.device} size={22} /> : null}
        {stepAgent(node)}
        {node.role ? <span className="tk-muted">{node.role}</span> : null}
      </p>
      {question ? (
        <DecisionCard key={question.id} feed={feed} task={task} decision={question} labelOf={labelOf} />
      ) : reason ? (
        node.state === "failed" ? (
          <InlineError quiet>{reason}</InlineError>
        ) : (
          <div className="tk-note">
            <DecisionText text={reason} {...ERROR_FOLD} />
          </div>
        )
      ) : null}
      {project && node.recovery !== attempt?.recovery ? <Recovery text={node.recovery} /> : null}
      {attempt || actions.length || project ? (
        <div className="tk-node-acts">
          {attempt && openable(attempt) ? (
            <Button size="sm" icon={sessionIcon(attempt)} onClick={() => onOpenSession?.(attempt)}>
              {sessionLabel(attempt)}
            </Button>
          ) : null}
          {attempt ? terminalButton(attempt) : null}
          {steps.map((action) =>
            action === "plan" ? (
              <StepPlanMenu key={action} task={task} node={node} onPick={onPlan} />
            ) : action === "steer" ? (
              <Button key={action} size="sm" icon="message-square" aria-expanded={guiding === "steer"} onClick={() => setGuiding((now) => (now === "steer" ? "" : "steer"))}>
                {ACTION_LABEL.steer}
              </Button>
            ) : (
              <Button
                key={action}
                size="sm"
                icon={NODE_ICON[action]}
                variant={action === "stop_attempt" ? "danger-ghost" : action === "retry" && !guiding ? "primary" : "secondary"}
                className={action === "stop_attempt" ? "tk-stop" : undefined}
                loading={busy === action}
                disabled={Boolean(busy)}
                aria-expanded={project && action === "retry" ? guiding === "retry" : undefined}
                onClick={() => void run(action)}
              >
                {ACTION_LABEL[action]}
              </Button>
            )
          )}
        </div>
      ) : null}
      {guiding === "retry" && actions.includes("retry") ? (
        <form
          className="tk-guide"
          onSubmit={(event) => {
            event.preventDefault();
            const message = guidance.trim();
            void act({ action: "retry", ...target, ...(message ? { message } : {}) }).then((ok) => {
              if (!ok) return;
              setGuidance("");
              setGuiding("");
            });
          }}
        >
          <Textarea
            rows={2}
            autoFocus
            aria-label={"Guidance for the next try of " + node.title}
            placeholder="What should it do differently? (optional)"
            value={guidance}
            onChange={(event) => setGuidance(event.target.value)}
          />
          <Button type="submit" size="sm" variant="primary" loading={busy === "retry"} disabled={Boolean(busy)}>
            {guidance.trim() ? "Retry with guidance" : "Retry"}
          </Button>
        </form>
      ) : null}
      {guiding === "steer" && actions.includes("steer") ? (
        <form
          className="tk-guide"
          onSubmit={(event) => {
            event.preventDefault();
            const message = guidance.trim();
            if (!message) return;
            void act({ action: "steer", message, ...target }).then((ok) => {
              if (!ok) return;
              setGuidance("");
              setGuiding("");
            });
          }}
        >
          <Textarea
            rows={2}
            autoFocus
            aria-label={"Guidance for " + node.title}
            placeholder="Tell this agent what to do differently"
            value={guidance}
            onChange={(event) => setGuidance(event.target.value)}
          />
          <Button type="submit" size="sm" variant="primary" loading={busy === "steer"} disabled={!guidance.trim()}>
            Send
          </Button>
        </form>
      ) : null}
      {attempt && feed.scope && shown === attempt.id ? <StepTerminal key={attempt.id} scope={feed.scope} task={task} attempt={attempt} /> : null}
      {node.activity ? (
        <p className="tk-running">
          <Ic name="square-terminal" size={14} />
          <span className="tk-mono">{node.activity}</span>
        </p>
      ) : null}
      {owned ? (
        <p className="tk-note" role="status">
          You control this session. The coordinator waits until you give it back.
        </p>
      ) : null}
      {node.goal && node.goal !== node.title ? (
        <Section id="step.goal" title="Goal" summary={goalLong ? goalFirst : undefined} defaultOpen={!goalLong}>
          <p className="tk-pre">{node.goal}</p>
        </Section>
      ) : null}
      {answered.length ? (
        <Section id="step.questions" title="Questions" defaultOpen>
          <ul className="tk-answered">
            {answered.map((d) => (
              <li key={d.id}>
                <DecisionText text={d.reason} {...ERROR_FOLD} />
                <p className="tk-question">
                  <b>{labelOf(actorName(d.actor, task))}</b>: {d.response}
                </p>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
      <TaskProof mode="step" feed={feed} task={task} node={node.id} />
      {project ? (
        <>
          <StepLinks title="Starts after" nodes={beforeSteps} onSelect={onSelect} />
          <StepLinks title="Used by" nodes={consumersOf(task.plan, node.id)} onSelect={onSelect} />
        </>
      ) : (
        <Lines id="step.starts_after" title="Starts after" items={before} />
      )}
      <Lines id="step.inputs" title="Inputs" items={node.inputs} />
      <Lines id="step.contracts" title="Works from these agreements" items={project ? node.contracts ?? [] : []} />
      <ArtifactList title="Results" scope={feed.scope} task={task} items={made} onRestore={onRestoreFile} />
      <Lines id="step.expected_results" title="Expected results" items={node.outputs} />
      <Lines id="step.done_when" title="Done when" items={node.acceptance} single={false} />
      {checks.length ? (
        <Section id="step.checks" title="Checks" summary={checksSummary(checkGroups)} defaultOpen>
          <Checks task={task} checks={checks} />
        </Section>
      ) : null}
      {attempts.length ? (
        <Section
          id="step.attempts"
          title={attempts.length === 1 ? "Attempt" : "Attempts"}
          summary={attempts.length + (attempts.length === 1 ? " run" : " runs")}
          defaultOpen
        >
          <ul className="tk-attempts">
            {attempts.map((a) => {
              const open = folded[a.id] ?? a === attempt;
              return (
                <li key={a.id}>
                  <button
                    type="button"
                    className="tk-attempt-head"
                    aria-expanded={open}
                    onClick={() => setFolded((now) => ({ ...now, [a.id]: !open }))}
                  >
                    <Ic name={open ? "chevron-down" : "chevron-right"} size={14} />
                    <span className="tk-attempt-name">
                      <b>Attempt {a.sequence}</b>
                      <small>{attemptTime(a)}</small>
                    </span>
                    <NodeStatus state={a.state} />
                  </button>
                  {open ? (
                    <div className="tk-attempt-body">
                      {project ? <AttemptFacts task={task} attempt={a} /> : null}
                      <RunMetrics attempt={a} />
                      <dl>
                        <Fact label="Agent" value={a.agent ? labelOf(a.agent) : ""} />
                        <Fact label="Model" value={a.model || (project ? "Unknown" : "")} />
                        <Fact label="Effort" value={effortName(a.effort ?? "")} />
                        <Fact label="Provider" value={a.provider} />
                        <Fact label="Account" value={a.account} />
                        <LaptopFact id={a.device} />
                        <Fact label="Why this agent" value={a.reason} />
                        <Fact label="Usage" value={a.usage || "Unknown"} />
                        <Fact label="Started" value={dateTimeOf(a.started_at)} />
                        <Fact label="Ended" value={dateTimeOf(a.ended_at)} />
                      </dl>
                      <div className="tk-node-acts">
                        <ViewChanges feed={feed} task={task} attempt={a.id} ghost />
                        {a !== attempt ? terminalButton(a, true) : null}
                      </div>
                      {a !== attempt && shown === a.id && feed.scope ? <StepTerminal scope={feed.scope} task={task} attempt={a} /> : null}
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        </Section>
      ) : null}
    </section>
  );
}

/* Activity timeline (D7, WG) and the message field */

const ACTIVITY_PAGE = 20;

/* Older runs can contain thousands of cache paths in a single event.
   Keep the cause visible without mounting the whole log until asked. */
function activityPreview(text: string, limit: number) {
  if (text.length <= limit && text.split("\n").length <= 2) return text;
  const start = text.slice(0, limit).replace(/\s+/g, " ").trim();
  const cache = /(?:^|\s)([^\s,]*\.npm-cache\/)/.exec(start);
  if (cache && cache[1]) return start.slice(0, cache.index + cache[0].length) + "…";
  return start + "…";
}

function ActivityText({ title, detail, when, history }: { title: string; detail: string; when: string; history?: string }) {
  const [open, setOpen] = useState(false);
  const heading = activityPreview(title, 110);
  const preview = activityPreview(detail, 160);
  const long = heading !== title || preview !== detail || !!history;
  return (
    <div className="tk-tl-body">
      <div className="tk-tl-head">
        <b className="tk-activity-text">{heading}</b>
        {when ? <time className="tk-tl-time">{when}</time> : null}
      </div>
      {preview && !open && <div className={cn("tk-tl-sub", long && "tk-clamp-2")}>{preview}</div>}
      {long && (
        <button type="button" className="tk-tl-toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Hide details" : "Show details"}
          <Ic name={open ? "chevron-up" : "chevron-down"} size={14} />
        </button>
      )}
      {open && (
        <div className="tk-tl-log" role="region" aria-label="Activity details" tabIndex={0}>
          {heading !== title && <b>{title}</b>}
          {history ? <div>{history}</div> : detail && <div>{detail}</div>}
        </div>
      )}
    </div>
  );
}

function Activity({
  task,
  events,
  labelOf,
  device,
  showDays,
}: {
  task: Task;
  events: TaskEvent[];
  labelOf: (name: string) => string;
  device?: string;
  showDays?: boolean;
}) {
  const [limit, setLimit] = useState(ACTIVITY_PAGE);
  const shown = activityRows(events, task);
  if (!shown.length) {
    return <p className="tk-muted">No activity yet. Every step, decision and change of the plan shows here.</p>;
  }
  const ordered = shown.slice(-limit).reverse();
  const groups: { day: string; items: ActivityRow[] }[] = [];
  for (const event of ordered) {
    const day = dayOf(event.at);
    const last = groups[groups.length - 1];
    if (last && last.day === day) last.items.push(event);
    else groups.push({ day, items: [event] });
  }
  const showHeader = showDays || groups.length > 1;
  return (
    <div className="tk-timeline-wrap">
      {groups.map((group, gi) => (
        <div key={group.day || gi} className="tk-timeline-day">
          {showHeader && group.day ? <p className="tk-timeline-day-label">{group.day}</p> : null}
          <ol className="tk-timeline">
            {group.items.map((event) => {
              const view = eventView(event, task, labelOf);
              const when = clockOf(event.at) || timeAgo(event.at);
              const actor = eventActor(event, task);
              const actorName = labelOf(actor);
              const log = isSystemLog(event.type, actor);
              const sub = view.detail || (log ? "" : actorName);
              const history = event.phases && event.phases.length > 1 ? event.phases.map(phase => {
                const entry = eventView(phase, task, labelOf);
                return [clockOf(phase.at), entry.title, entry.detail].filter(Boolean).join(" · ");
              }).join("\n") : undefined;
              return (
                <li key={event.id} className={log ? "is-log" : undefined}>
                  <span className="tk-tl-rail">
                    {log ? <i className="tk-tl-dot" aria-hidden="true" /> : <AgentMark name={actor} device={device} size={28} />}
                  </span>
                  <ActivityText title={view.title} detail={sub} when={when} history={history} />
                </li>
              );
            })}
          </ol>
        </div>
      ))}
      {shown.length > limit && (
        <Button size="sm" variant="ghost" icon="chevron-down" onClick={() => setLimit(limit + ACTIVITY_PAGE)}>
          Show older activity ({shown.length - limit})
        </Button>
      )}
    </div>
  );
}

function Composer({
  task,
  busy,
  leadName,
  asksLeader,
  about,
  onSend,
  onPlan,
}: {
  task: Task;
  busy: string;
  leadName: string;
  asksLeader: boolean;
  /* The step that a plan change is about, or "" for the whole plan. */
  about: string;
  onSend: (message: string) => Promise<boolean>;
  onPlan: (message: string, done: () => void) => void;
}) {
  const canSteer = task.allowed_actions.includes("steer");
  const canPlan = task.allowed_actions.includes("revise_plan");
  const [picked, setPicked] = useState<"steer" | "plan">("steer");
  const [text, setText] = useState("");
  const [sent, setSent] = useState(false);
  if (!canSteer && !canPlan) {
    return isOpen(task) ? <p className="tk-composer-off">The coordinator does not take messages right now.</p> : null;
  }
  const mode = !canSteer ? "plan" : !canPlan ? "steer" : picked;
  const send = () => {
    const message = text.trim();
    if (!message || busy) return;
    const done = () => {
      setText("");
      setSent(true);
    };
    if (mode === "plan") onPlan(message, done);
    else void onSend(message).then((ok) => ok && done());
  };
  const onKeyDown = (event: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== "Enter" || event.shiftKey || event.nativeEvent.isComposing) return;
    event.preventDefault();
    send();
  };
  return (
    <div className="tk-composer">
      {canSteer && canPlan ? (
        <Seg
          aria-label="What to send"
          value={mode}
          onChange={(value) => setPicked(value === "plan" ? "plan" : "steer")}
          options={[
            { value: "steer", label: "Message" },
            { value: "plan", label: "Change plan" },
          ]}
        />
      ) : null}
      {mode === "plan" && about ? <span className="tk-muted tk-composer-about">About the step “{about}”</span> : null}
      <div className="tk-composer-row">
        <Textarea
          rows={1}
          aria-label={mode === "plan" ? "Change to the plan" : "Message to the coordinator"}
          placeholder={mode === "plan" ? "Ask " + leadName + " to change the plan..." : "Message " + leadName + "..."}
          value={text}
          onChange={(event) => {
            setText(event.target.value);
            setSent(false);
          }}
          onKeyDown={onKeyDown}
        />
        <IconButton
          icon="arrow-up"
          className="tk-send"
          label={mode === "plan" && !asksLeader ? "Preview the change" : "Send message"}
          disabled={!text.trim() || Boolean(busy)}
          onClick={send}
        />
      </div>
      <span className="sr" role="status">
        {sent ? "Sent" : ""}
      </span>
    </div>
  );
}
