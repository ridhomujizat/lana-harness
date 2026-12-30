import { createPortal } from "react-dom";
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties, KeyboardEvent as ReactKeyboardEvent, PointerEvent as ReactPointerEvent } from "react";
import type { NodeState, StepProgress, Task, TaskNode, TaskState } from "../api/orchestration";
import { Badge, IconButton, cn } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import {
  COORDINATOR_ID,
  attemptsOf,
  briefText,
  dependenciesOf,
  isOpen,
  layoutGraph,
  neighbour,
  nodeLine,
  nodeLook,
  plainReason,
  repairing,
  stepOrder,
  summaryText,
  taskLook,
} from "./task-model";
import { AgentMark, StatusGlyph, useStepAgent, useTaskAgentLabel } from "./task-parts";
import { consumersOf, failureText, firstStep, groupLine, groupState, progressWords, shownPlan, shownState, stepProgress } from "./task-plan-model";
import type { PlacedEdge } from "./task-model";
import type { StepGroup } from "./task-plan-model";
import { FocusActive, GroupMenu, calmMotion, groupCount } from "./task-groups";
import type { StepGroups } from "./task-groups";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-24, REQ-OR-25: the task graph, always top to bottom, and the
   step list that says the same in words. */

export function TaskBadge({ state, label }: { state: TaskState; label?: string }) {
  const look = taskLook(state);
  return (
    <Badge tone={look.tone} className="tk-badge">
      {label ?? look.label}
    </Badge>
  );
}

export function NodeStatus({ state }: { state: NodeState }) {
  const look = nodeLook(state);
  return (
    <span className={"tk-status tone-" + look.tone}>
      <StatusGlyph glyph={look.glyph} size={13} />
      {look.label}
    </span>
  );
}

/* A short bright line that runs around the border while work is live. The box
   itself never moves. It pauses while it is off screen; reduced motion shows
   a still accent outline (tasks.css). */
export function RunBorder() {
  const ref = useRef<SVGSVGElement>(null);
  const [away, setAway] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof IntersectionObserver === "undefined") return undefined;
    const observer = new IntersectionObserver((entries) => {
      const last = entries[entries.length - 1];
      if (last) setAway(!last.isIntersecting);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return (
    <svg ref={ref} className={cn("tk-run", away && "is-away")} aria-hidden="true" focusable="false">
      <rect className="tk-run-track" x="1" y="1" rx="11" pathLength={100} />
      <rect className="tk-run-line" x="1" y="1" rx="11" pathLength={100} />
    </svg>
  );
}

export interface TaskGraphProps {
  task: Task;
  /* A step ID, COORDINATOR_ID, or "" for none. */
  selected?: string;
  onSelect: (id: string) => void;
  labelOf?: (name: string) => string;
  device?: string;
  compact?: boolean;
  /* Only a Project task has groups. With them the graph keeps every step in its
     place and marks what belongs to a step. */
  groups?: StepGroups;
  /* Zoom and scroll, kept while the graph is not on screen. */
  memory?: GraphMemory;
}

export interface GraphView {
  zoom: number | null;
  left: number;
  top: number;
}

export interface GraphMemory {
  read: () => GraphView;
  save: (part: Partial<GraphView>) => void;
}

export function useGraphMemory(): GraphMemory {
  const view = useRef<GraphView>({ zoom: null, left: 0, top: 0 });
  return useMemo(
    () => ({
      read: () => view.current,
      save: (part) => {
        view.current = { ...view.current, ...part };
      },
    }),
    []
  );
}

/* Below this scale the text of a step cannot be read. */
const READABLE = 0.8;

/* A narrower graph has no room for the coordinator between its two tool boxes. */
const TWO_TOOLS = 480;

/* Below this scale the small cards take over. */
const SMALL_CARDS = 0.6;

const ZOOM_MIN = 0.4;
const ZOOM_MAX = 1.6;

function clampZoom(value: number): number {
  return Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, value));
}

export function fitScale(room: number, width: number): number {
  return room > 0 ? Math.min(1, room / width) : 1;
}

/* A hidden tab measures its scroller as 0. Keeping the last real width stops
   the graph from shrinking and bringing scrollbars back on return. */
export function measuredRoom(previous: number, measured: number): number {
  return measured > 0 ? measured : previous;
}

export function TaskGraph({
  task,
  selected = "",
  onSelect,
  labelOf: labelOfProp,
  device,
  compact,
  groups,
  memory,
}: TaskGraphProps) {
  const fallbackLabelOf = useTaskAgentLabel();
  const labelOf = labelOfProp ?? fallbackLabelOf;
  const stepAgent = useStepAgent(labelOf);
  const viewRef = useRef<HTMLDivElement>(null);
  const hintId = useId();
  const [room, setRoom] = useState(0);
  /* null follows the width of the panel; a number is the owner's own zoom and
     stays through live updates. */
  const [zoom, setZoom] = useState<number | null>(() => memory?.read().zoom ?? null);

  useEffect(() => {
    const el = viewRef.current;
    if (!el) return undefined;
    const measure = () => setRoom((previous) => measuredRoom(previous, el.clientWidth));
    measure();
    if (typeof ResizeObserver === "undefined") return undefined;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const phone = compact ?? (room > 0 && room < 370);
  const shown = useMemo(() => (groups ? shownPlan(task, groups.list, groups.open) : task.plan), [task, groups]);
  const boxes = useMemo(() => new Map(groups?.list.map((g) => [g.id, g])), [groups]);
  const usual = useMemo(() => layoutGraph(shown, phone, Boolean(groups)), [shown, phone, groups]);
  /* Many parallel steps in a side panel: small cards stay larger on screen than
     big ones that must shrink to fit. */
  const narrow = phone || (Boolean(groups) && compact === undefined && fitScale(room, usual.width) < SMALL_CARDS);
  const layout = useMemo(() => (narrow === phone ? usual : layoutGraph(shown, true, true)), [usual, shown, narrow, phone]);
  /* Fit never overflows, also below ZOOM_MIN: a plan with many branches side
     by side would otherwise lose its first card at the edge. */
  const fit = fitScale(room, layout.width);
  // Route the return over the existing dependency, without adding a cycle to the plan.
  const feedback = repairing(task) ? task.checks.filter(c => c.review_feedback && !c.invalidated).at(-1) : undefined;
  const candidates = repairing(task) ? layout.nodes.filter(({ node }) => node && node.kind !== "review" &&
    (feedback ? node.id === feedback.node_id : node.state === "running")) : [];
  const target = candidates.length === 1 ? candidates[0] : undefined;
  const returns = target ? layout.edges.filter(edge => {
    if (edge.from !== target.id) return false;
    const node = layout.nodes.find(n => n.id === edge.to)?.node;
    return node?.state === "pending" && (node.kind === "review" || node.role === "reviewer");
  }) : [];
  const back = returns.length === 1 ? returns[0] : undefined;
  const [fitRequested, setFitRequested] = useState(false);
  const focusRepair = back && !fitRequested && zoom === null;
  const scale = zoom ?? (focusRepair ? 1 : fit);
  const sizeW = Math.floor(layout.width * scale);
  const sizeH = Math.floor(layout.height * scale);

  /* The scroll comes back once the graph has its real size. */
  const restored = useRef(false);
  useLayoutEffect(() => {
    const el = viewRef.current;
    if (!el || !memory || !room || restored.current) return;
    restored.current = true;
    const { left, top } = memory.read();
    el.scrollLeft = left;
    el.scrollTop = top;
  }, [memory, room]);
  useEffect(() => {
    memory?.save({ zoom });
  }, [memory, zoom]);

  // Center once per return, leaving manual pan and zoom alone on live updates.
  const centered = useRef("");
  useLayoutEffect(() => {
    const view = viewRef.current;
    if (!back) centered.current = "";
    if (!view || !room || !target || !back || !focusRepair) return;
    const key = [task.id, task.review_round, back.id].join("/");
    if (centered.current === key) return;
    centered.current = key;
    view.scrollLeft = (target.x + target.w / 2 + back.tip.x - view.clientWidth) / 2;
    view.scrollTop = target.y - Math.max(0, (view.clientHeight - (back.tip.y + target.h - target.y)) / 2);
  }, [back, target, focusRepair, room, task.id, task.review_round]);

  /* A step to go to. Its group may have to open first, so it waits for the
     drawing that has it. */
  const [goal, setGoal] = useState<{ id: string } | null>(null);
  const goTo = useCallback(
    (id: string, readable = false) => {
      groups?.reveal(id);
      if (readable) setZoom((now) => ((now ?? fit) < READABLE ? READABLE : now));
      setGoal({ id });
    },
    [groups, fit]
  );
  useEffect(() => {
    const view = viewRef.current;
    const place = goal && layout.nodes.find((n) => n.id === goal.id);
    if (!view || !place) return;
    const el = Array.from(view.querySelectorAll<HTMLElement>("[data-node]")).find((b) => b.dataset.node === place.id);
    el?.focus({ preventScroll: true });
    view.scrollTo?.({
      left: (place.x + place.w / 2) * scale - view.clientWidth / 2,
      top: (place.y + place.h / 2) * scale - view.clientHeight / 2,
      behavior: calmMotion() ? "auto" : "smooth",
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- one move for each request, not for every new layout
  }, [goal]);

  /* Drag the empty canvas to pan; touch pans with the normal scroll. */
  const startPan = (event: ReactPointerEvent<HTMLDivElement>) => {
    const el = viewRef.current;
    if (!el || event.pointerType !== "mouse" || event.button !== 0) return;
    if ((event.target as Element).closest("button")) return;
    const from = { x: event.clientX, y: event.clientY, left: el.scrollLeft, top: el.scrollTop };
    const move = (e: PointerEvent) => {
      el.scrollLeft = from.left - (e.clientX - from.x);
      el.scrollTop = from.top - (e.clientY - from.y);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", up);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
  };

  /* The graph is one Tab stop: the arrows move inside it. The stop follows the
     focus, and falls back when its step leaves the plan. */
  const [focused, setFocused] = useState("");
  const [inside, setInside] = useState(false);
  const has = (id: string) => layout.nodes.some((n) => n.id === id);
  const tabStop = has(focused) ? focused : has(selected) ? selected : COORDINATOR_ID;

  const onKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const from = (event.target as HTMLElement).dataset.node;
    if (!from || event.altKey || event.ctrlKey || event.metaKey) return;
    const next =
      event.key === "Home"
        ? layout.nodes[0]?.id
        : event.key === "End"
          ? layout.nodes[layout.nodes.length - 1]?.id
          : event.key.startsWith("Arrow")
            ? neighbour(layout, from, event.key)
            : null;
    if (!next) return;
    event.preventDefault();
    const buttons = viewRef.current?.querySelectorAll<HTMLElement>("[data-node]") ?? [];
    Array.from(buttons)
      .find((b) => b.dataset.node === next)
      ?.focus();
  };

  const coordinator = task.coordinator ? labelOf(task.coordinator) : "Not assigned yet";

  /* What the open or focused step waits for, and what waits for it. */
  const subject = groups ? (has(selected) ? selected : inside && has(focused) ? focused : "") : "";
  const before = useMemo(() => new Set(subject ? dependenciesOf(shown).get(subject) : []), [shown, subject]);
  const after = useMemo(() => new Set(subject ? consumersOf(shown, subject).map((n) => n.id) : []), [shown, subject]);
  const related = (edge: PlacedEdge) => Boolean(subject) && edge.look !== "visual" && (edge.from === subject || edge.to === subject);
  /* Marked lines lie over the ones that share their way. */
  const edges = subject ? [...layout.edges.filter((e) => !related(e)), ...layout.edges.filter(related)] : layout.edges;
  const relation = (id: string) => (before.has(id) ? "is-before" : after.has(id) ? "is-after" : "");
  const relationText = (id: string) =>
    before.has(id) ? "Needed by the selected step." : after.has(id) ? "Waits for the selected step." : "";

  return (
    <div className={cn("tk-graph", narrow && "is-compact", groups && room > 0 && room < TWO_TOOLS && "has-bar")}>
      {groups ? (
        <div className="tk-graph-tools is-start" role="group" aria-label="Steps">
          <FocusActive task={task} agentOf={stepAgent} onFocus={(id) => goTo(id, true)} />
          <GroupMenu task={task} groups={groups} />
        </div>
      ) : null}
      <div className="tk-graph-tools" role="group" aria-label="Zoom">
        <IconButton
          size="sm"
          icon="zoom-out"
          tip="Zoom out"
          disabled={scale <= ZOOM_MIN}
          onClick={() => setZoom(clampZoom(scale - 0.15))}
        />
        <IconButton
          size="sm"
          icon="zoom-in"
          tip="Zoom in"
          disabled={scale >= ZOOM_MAX}
          onClick={() => setZoom(clampZoom(scale + 0.15))}
        />
        <IconButton size="sm" icon="maximize" tip="Fit to width" on={zoom === null && !focusRepair} onClick={() => { setFitRequested(true); setZoom(null); }} />
      </div>
      <div
        ref={viewRef}
        className="tk-graph-view"
        role="group"
        aria-label={"Graph of " + task.title}
        aria-describedby={hintId}
        onPointerDown={startPan}
        onScroll={
          memory
            ? (event) => {
                if (restored.current) memory.save({ left: event.currentTarget.scrollLeft, top: event.currentTarget.scrollTop });
              }
            : undefined
        }
        onKeyDown={onKeyDown}
        onFocus={(event) => {
          setFocused((event.target as HTMLElement).dataset.node ?? "");
          setInside(true);
        }}
        onBlur={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget)) setInside(false);
        }}
      >
        <span id={hintId} className="sr">
          Use the arrow keys to move between the steps.
        </span>
        <div className="tk-graph-size" style={{ width: sizeW, height: sizeH }}>
          <div
            className="tk-graph-canvas"
            style={{ width: layout.width, height: layout.height, transform: `scale(${scale})` }}
          >
            <svg className="tk-edges" width={layout.width} height={layout.height} aria-hidden="true">
              {edges.filter(edge => edge !== back).map((edge) => (
                <g
                  key={edge.id}
                  className={cn(
                    "tk-edge",
                    "is-" + edge.look,
                    edge.taken && "is-taken",
                    related(edge) && "is-related"
                  )}
                  data-edge={edge.id}
                >
                  <path className="tk-edge-line" d={edge.path} />
                  <path
                    className="tk-edge-tip"
                    d={`M${edge.tip.x - 4.5} ${edge.tip.y - 5.5}L${edge.tip.x} ${edge.tip.y}L${edge.tip.x + 4.5} ${edge.tip.y - 5.5}`}
                  />
                </g>
              ))}
              {back && target && (
                <g className="tk-edge" data-edge={back.to + ">" + target.id}>
                  <path className="tk-edge-line" d={back.path} />
                  <path
                    className="tk-edge-tip"
                    transform={`translate(${target.x + target.w / 2} ${target.y + target.h + 2})`}
                    d="M-4.5 5.5 L0 0 L4.5 5.5"
                  />
                </g>
              )}
            </svg>
            {layout.nodes.map((placed) => {
              const node = placed.node;
              const place = { left: placed.x, top: placed.y, width: placed.w, height: placed.h };
              const on = selected === placed.id;
              if (!node) {
                return (
                  <button
                    key={placed.id}
                    type="button"
                    data-node={placed.id}
                    tabIndex={tabStop === placed.id ? 0 : -1}
                    className={cn("tk-node", "is-coordinator", on && "is-on")}
                    style={place}
                    aria-pressed={on}
                    onClick={() => onSelect(COORDINATOR_ID)}
                  >
                    <AgentMark name={task.coordinator || "Lana"} device={device} size={narrow ? 28 : 34} />
                    <span className="tk-node-lead-text">
                      <span className="tk-node-lead-role">Coordinator</span>
                      <span className="tk-node-lead-name">{coordinator}</span>
                    </span>
                    <Ic name="chevron-right" size={14} className="tk-node-chev" />
                  </button>
                );
              }
              const group = boxes.get(placed.id);
              const common = {
                "data-node": placed.id,
                tabIndex: tabStop === placed.id ? 0 : -1,
                style: place,
              };
              if (group) {
                return (
                  <GroupCard
                    key={placed.id}
                    {...common}
                    task={task}
                    group={group}
                    className={relation(placed.id)}
                    relation={relationText(placed.id)}
                    onOpen={() => {
                      groups?.toggle(group.id);
                      setGoal({ id: firstStep(task, group)?.id ?? "" });
                    }}
                  />
                );
              }
              /* A question makes a step wait for you before its own state says so. */
              const state = groups ? shownState(task, node) : node.state;
              const look = nodeLook(state);
              if (node.state === "skipped") {
                const reason = node.reason ? plainReason(summaryText(node.reason)) : "Not needed";
                return (
                  <button
                    key={placed.id}
                    type="button"
                    data-node={placed.id}
                    tabIndex={tabStop === placed.id ? 0 : -1}
                    className={cn("tk-node", "is-skipped", "is-pill", on && "is-on", relation(placed.id))}
                    style={place}
                    aria-pressed={on}
                    data-tip={briefText(reason)}
                    onClick={() => onSelect(node.id)}
                  >
                    <StatusGlyph glyph="dashed" size={14} />
                    <span className="tk-node-title">{node.title}</span>
                    <span className="tk-skip-tag">Skipped</span>
                    <span className="sr">{briefText(reason)}</span>
                  </button>
                );
              }
              const sentBack = back?.to === node.id;
              const fixing = back?.from === node.id;
              const progress = groups ? stepProgress(task, node) : undefined;
              /* A failed step says why, also when only its last run knows. */
              const summary =
                (groups && state === "failed" && !node.reason && failureText(attemptsOf(task, node.id)[0])) || nodeLine(task, node);
              return (
                <button
                  key={placed.id}
                  type="button"
                  data-node={placed.id}
                  tabIndex={tabStop === placed.id ? 0 : -1}
                  className={cn("tk-node", "is-work", "is-" + state, sentBack && "is-returned", fixing && "is-fixing", look.live && "is-live", on && "is-on", relation(placed.id))}
                  style={place}
                  aria-pressed={on}
                  onClick={() => onSelect(node.id)}
                >
                  {look.live ? <RunBorder /> : null}
                  <span className="tk-node-head">
                    <AgentMark name={node.assignee} device={device} size={narrow ? 18 : 22} />
                    <span className="tk-node-title" data-tip-compact={groups ? node.title : undefined}>{node.title}</span>
                  </span>
                  <span className="tk-node-line" data-tip-compact={groups && summary ? briefText(summary) : undefined}>
                    {progress ? <b>{progressWords(progress)}</b> : null}
                    {progress && node.activity ? " · " + node.activity : progress ? "" : summary || "\u00A0"}
                  </span>
                  <span className="tk-node-foot">
                    {progress ? <Measured progress={progress} /> : null}
                    <span className="tk-node-who" data-tip-compact={stepAgent(node)}>{stepAgent(node)}</span>
                    {sentBack ? (
                      <span className="tk-status tone-amber"><Ic name="undo-2" size={14} />Sent back</span>
                    ) : fixing && state === "running" ? (
                      <span className="tk-status tone-blue"><StatusGlyph glyph="pie" size={13} />Fixing</span>
                    ) : groups && state === "passed" ? <TaskBadge state="done" /> : <NodeStatus state={state} />}
                  </span>
                  {relation(placed.id) ? <span className="sr">{relationText(placed.id)}</span> : null}
                </button>
              );
            })}
          </div>
        </div>
      </div>
      {task.plan.nodes.length === 0 ? (
        <p className="tk-graph-note" role="status">
          {isOpen(task) ? "The coordinator is still preparing the plan. Steps show here when it is ready." : "This task has no steps."}
        </p>
      ) : null}
    </div>
  );
}

/* The line on top of the foot of a step, as long as what was counted. */
export function Measured({ progress }: { progress: StepProgress }) {
  return (
    <span className="tk-measured" aria-hidden="true">
      <i style={{ width: (progress.done / progress.total) * 100 + "%" }} />
    </span>
  );
}

/* A closed group: how far it is, and what in it needs attention. */
function GroupCard({
  task,
  group,
  className,
  relation,
  onOpen,
  ...rest
}: {
  task: Task;
  group: StepGroup;
  className: string;
  relation: string;
  onOpen: () => void;
  "data-node": string;
  tabIndex: number;
  style: CSSProperties;
}) {
  const state = groupState(task, group);
  const line = groupLine(task, group);
  const skipped = state === "skipped";
  return (
    <button
      type="button"
      {...rest}
      className={cn("tk-node", "is-work", "is-group", "is-" + state, skipped && "is-small", className)}
      aria-expanded={false}
      onClick={onOpen}
    >
      {skipped ? (
        <>
          <StatusGlyph glyph={nodeLook(state).glyph} size={15} />
          <span className="tk-node-title">{group.title}</span>
          <span className="tk-group-count">{group.nodes.length} steps</span>
        </>
      ) : (
        <>
          <span className="tk-node-head">
            <Ic name="layers" size={16} />
            <span className="tk-node-title" data-tip-compact={group.title}>{group.title}</span>
          </span>
          <span className="tk-node-line" data-tip-compact={line}>{line}</span>
          <span className="tk-node-foot">
            <span className="tk-node-who">{groupCount(group)}</span>
            {state === "passed" ? <TaskBadge state="done" /> : <NodeStatus state={state} />}
          </span>
        </>
      )}
      <span className="sr">Group. Open it to see its steps. {relation}</span>
    </button>
  );
}

/* The same plan as a list: the coordinator first, then every step in order.
   A step is named by its title and state. Its agent and the steps it waits for
   are the description, so no button carries the name of another step. */
/* toolsIn: a place in the toolbar of the host, so the tools need no row of their own. */
export function StepList({ task, selected = "", onSelect, labelOf: labelOfProp, device, groups, toolsIn }: TaskGraphProps & { toolsIn?: HTMLElement | null }) {
  const fallbackLabelOf = useTaskAgentLabel();
  const labelOf = labelOfProp ?? fallbackLabelOf;
  const stepAgent = useStepAgent(labelOf);
  const uid = useId();
  const listRef = useRef<HTMLOListElement>(null);
  const steps = useMemo(() => stepOrder(task.plan), [task.plan]);
  const byId = useMemo(() => new Map(task.plan.nodes.map((n) => [n.id, n.title])), [task.plan]);
  const coordinator = task.coordinator ? labelOf(task.coordinator) : "Not assigned yet";
  const coordinating = isOpen(task) && taskLook(task.state).live && !task.pause;

  const [goal, setGoal] = useState<{ id: string } | null>(null);
  useEffect(() => {
    const el = goal && Array.from(listRef.current?.querySelectorAll<HTMLElement>("[data-step]") ?? []).find((b) => b.dataset.step === goal.id);
    if (!el) return;
    el.focus({ preventScroll: true });
    el.scrollIntoView?.({ block: "center", behavior: calmMotion() ? "auto" : "smooth" });
  }, [goal]);

  const row = (node: TaskNode, index: number) => {
    const id = uid + "-" + index;
    const state = groups ? shownState(task, node) : node.state;
    const look = nodeLook(state);
    const progress = groups ? stepProgress(task, node) : undefined;
    const after = node.depends_on.map((dep) => byId.get(dep)).filter(Boolean);
    const detail =
      node.state === "skipped"
        ? node.reason
          ? plainReason(summaryText(node.reason))
          : "Not needed"
        : node.reason
          ? plainReason(summaryText(node.reason))
          : (groups && state === "failed" && failureText(attemptsOf(task, node.id)[0])) || node.activity || (after.length ? "After " + after.join(", ") : "");
    const who = !node.assignee && node.state === "skipped" ? "" : stepAgent(node);
    return (
      <li key={node.id}>
        <button
          type="button"
          data-step={node.id}
          className={cn("tk-step", "is-" + state, selected === node.id && "is-on")}
          aria-pressed={selected === node.id}
          aria-labelledby={id + "-title " + id + "-state"}
          aria-describedby={id + "-detail"}
          onClick={() => onSelect(node.id)}
        >
          {node.state === "skipped" ? (
            <span className="tk-step-skipped-ic" aria-hidden="true">
              <StatusGlyph glyph="dashed" size={20} />
            </span>
          ) : (
            <AgentMark name={node.assignee} device={device} size={30} />
          )}
          <span className="tk-step-text">
            <b id={id + "-title"}>{node.title}</b>
            <span id={id + "-detail"} className="tk-clamp-2">
              {[who, progress ? progressWords(progress) : "", detail].filter(Boolean).join(" · ")}
            </span>
          </span>
          <Badge id={id + "-state"} tone={look.tone} className="tk-badge">
            {look.label}
          </Badge>
        </button>
      </li>
    );
  };

  /* A group stands where its first step would. */
  const home = new Map(groups?.list.flatMap((g) => g.nodes.map((n) => [n.id, g] as const)));
  const drawn = new Set<string>();
  const place = new Map(steps.map((n, i) => [n.id, i]));
  const tools = groups ? (
    <div className="tk-steps-tools" role="group" aria-label="Steps">
      <FocusActive
        task={task}
        agentOf={stepAgent}
        onFocus={(id) => {
          groups.reveal(id);
          setGoal({ id });
        }}
      />
      <GroupMenu task={task} groups={groups} />
    </div>
  ) : null;
  return (
    <>
      {toolsIn ? createPortal(tools, toolsIn) : tools}
      <ol ref={listRef} className="tk-steps" aria-label={"Steps of " + task.title}>
        <li>
          <button
            type="button"
            data-step={COORDINATOR_ID}
            className={cn("tk-step", selected === COORDINATOR_ID && "is-on")}
            aria-pressed={selected === COORDINATOR_ID}
            aria-labelledby={uid + "-lead"}
            aria-describedby={uid + "-lead-who"}
            onClick={() => onSelect(COORDINATOR_ID)}
          >
            <AgentMark name={task.coordinator || "Lana"} device={device} size={30} />
            <span className="tk-step-text">
              <b id={uid + "-lead"}>Coordinator</b>
              <span id={uid + "-lead-who"}>{coordinator}</span>
            </span>
            <Badge tone={coordinating ? "accent" : taskLook(task.state).tone} className="tk-badge">
              {coordinating ? "Active" : task.pause ? "Paused" : taskLook(task.state).label}
            </Badge>
          </button>
        </li>
        {steps.map((node, index) => {
          const group = home.get(node.id);
          if (!group) return row(node, index);
          if (drawn.has(group.id)) return null;
          drawn.add(group.id);
          const open = Boolean(groups?.open.has(group.id));
          const look = nodeLook(groupState(task, group));
          return (
            <li key={group.id}>
              <button type="button" data-step={group.id} className="tk-step is-group" aria-expanded={open} onClick={() => groups?.toggle(group.id)}>
                <span className="tk-step-skipped-ic" aria-hidden="true">
                  <Ic name={open ? "chevron-down" : "chevron-right"} size={16} />
                </span>
                <span className="tk-step-text">
                  <b>{group.title}</b>
                  <span>{groupCount(group) + " · " + groupLine(task, group)}</span>
                </span>
                <Badge tone={look.tone} className="tk-badge">
                  {look.label}
                </Badge>
              </button>
              {open ? <ol className="tk-steps is-nested">{group.nodes.map((n) => row(n, place.get(n.id) ?? 0))}</ol> : null}
            </li>
          );
        })}
      </ol>
    </>
  );
}
