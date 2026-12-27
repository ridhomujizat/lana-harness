import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, PointerEvent as ReactPointerEvent } from "react";
import type { NodeState, Task, TaskState } from "../api/orchestration";
import { Badge, IconButton, cn } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import {
  COORDINATOR_ID,
  isOpen,
  layoutGraph,
  neighbour,
  nodeLine,
  nodeLook,
  plainReason,
  stepOrder,
  summaryText,
  taskLook,
} from "./task-model";
import { AgentMark, StatusGlyph, useStepAgent, useTaskAgentLabel } from "./task-parts";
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
}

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
}: TaskGraphProps) {
  const fallbackLabelOf = useTaskAgentLabel();
  const labelOf = labelOfProp ?? fallbackLabelOf;
  const stepAgent = useStepAgent(labelOf);
  const viewRef = useRef<HTMLDivElement>(null);
  const hintId = useId();
  const [room, setRoom] = useState(0);
  /* null follows the width of the panel; a number is the owner's own zoom and
     stays through live updates. */
  const [zoom, setZoom] = useState<number | null>(null);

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

  const narrow = compact ?? (room > 0 && room < 370);
  const layout = useMemo(() => layoutGraph(task.plan, narrow), [task.plan, narrow]);
  /* Fit never overflows, also below ZOOM_MIN: a plan with many branches side
     by side would otherwise lose its first card at the edge. */
  const fit = fitScale(room, layout.width);
  const scale = zoom ?? fit;
  const sizeW = Math.floor(layout.width * scale);
  const sizeH = Math.floor(layout.height * scale);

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

  return (
    <div className={cn("tk-graph", narrow && "is-compact")}>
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
        <IconButton size="sm" icon="maximize" tip="Fit to width" on={zoom === null} onClick={() => setZoom(null)} />
      </div>
      <div
        ref={viewRef}
        className="tk-graph-view"
        role="group"
        aria-label={"Graph of " + task.title}
        aria-describedby={hintId}
        onPointerDown={startPan}
        onKeyDown={onKeyDown}
        onFocus={(event) => setFocused((event.target as HTMLElement).dataset.node ?? "")}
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
              {layout.edges.map((edge) => (
                <g
                  key={edge.id}
                  className={cn("tk-edge", "is-" + edge.look, edge.taken && "is-taken")}
                  data-edge={edge.id}
                >
                  <path className="tk-edge-line" d={edge.path} />
                  <path
                    className="tk-edge-tip"
                    d={`M${edge.tip.x - 4.5} ${edge.tip.y - 5.5}L${edge.tip.x} ${edge.tip.y}L${edge.tip.x + 4.5} ${edge.tip.y - 5.5}`}
                  />
                </g>
              ))}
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
              const look = nodeLook(node.state);
              if (node.state === "skipped") {
                const reason = node.reason ? plainReason(summaryText(node.reason)) : "Not needed";
                return (
                  <button
                    key={placed.id}
                    type="button"
                    data-node={placed.id}
                    tabIndex={tabStop === placed.id ? 0 : -1}
                    className={cn("tk-node", "is-skipped", "is-pill", on && "is-on")}
                    style={place}
                    aria-pressed={on}
                    data-tip={reason}
                    onClick={() => onSelect(node.id)}
                  >
                    <StatusGlyph glyph="dashed" size={14} />
                    <span className="tk-node-title">{node.title}</span>
                    <span className="tk-skip-tag">Skipped</span>
                    <span className="sr">{reason}</span>
                  </button>
                );
              }
              const summary = nodeLine(task, node);
              return (
                <button
                  key={placed.id}
                  type="button"
                  data-node={placed.id}
                  tabIndex={tabStop === placed.id ? 0 : -1}
                  className={cn("tk-node", "is-work", "is-" + node.state, look.live && "is-live", on && "is-on")}
                  style={place}
                  aria-pressed={on}
                  onClick={() => onSelect(node.id)}
                >
                  {look.live ? <RunBorder /> : null}
                  <span className="tk-node-head">
                    <AgentMark name={node.assignee} device={device} size={narrow ? 18 : 22} />
                    <span className="tk-node-title">{node.title}</span>
                  </span>
                  <span className="tk-node-line">{summary || "\u00A0"}</span>
                  <span className="tk-node-foot">
                    <span className="tk-node-who" data-tip-compact={stepAgent(node)}>{stepAgent(node)}</span>
                    <NodeStatus state={node.state} />
                  </span>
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

/* The same plan as a list: the coordinator first, then every step in order.
   A step is named by its title and state. Its agent and the steps it waits for
   are the description, so no button carries the name of another step. */
export function StepList({ task, selected = "", onSelect, labelOf: labelOfProp, device }: TaskGraphProps) {
  const fallbackLabelOf = useTaskAgentLabel();
  const labelOf = labelOfProp ?? fallbackLabelOf;
  const stepAgent = useStepAgent(labelOf);
  const uid = useId();
  const steps = useMemo(() => stepOrder(task.plan), [task.plan]);
  const byId = useMemo(() => new Map(task.plan.nodes.map((n) => [n.id, n.title])), [task.plan]);
  const coordinator = task.coordinator ? labelOf(task.coordinator) : "Not assigned yet";
  const coordinating = isOpen(task) && taskLook(task.state).live;
  return (
    <ol className="tk-steps" aria-label={"Steps of " + task.title}>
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
            {coordinating ? "Active" : taskLook(task.state).label}
          </Badge>
        </button>
      </li>
      {steps.map((node, index) => {
        const id = uid + "-" + index;
        const look = nodeLook(node.state);
        const after = node.depends_on.map((dep) => byId.get(dep)).filter(Boolean);
        const detail =
          node.state === "skipped"
            ? node.reason
              ? plainReason(summaryText(node.reason))
              : "Not needed"
            : node.reason
              ? plainReason(summaryText(node.reason))
              : node.activity || (after.length ? "After " + after.join(", ") : "");
        const who = !node.assignee && node.state === "skipped" ? "" : stepAgent(node);
        return (
          <li key={node.id}>
            <button
              type="button"
              data-step={node.id}
              className={cn("tk-step", "is-" + node.state, selected === node.id && "is-on")}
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
                <span id={id + "-detail"}>
                  {[who, detail].filter(Boolean).join(" · ")}
                </span>
              </span>
              <Badge id={id + "-state"} tone={look.tone} className="tk-badge">
                {look.label}
              </Badge>
            </button>
          </li>
        );
      })}
    </ol>
  );
}
