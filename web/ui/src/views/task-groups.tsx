import { useCallback, useMemo, useRef, useState } from "react";
import type { Task, TaskNode } from "../api/orchestration";
import { IconButton, Menu, MenuItem, MenuSeparator } from "../ui/gr8r";
import { activeSteps, groupProgress, groupState, stepGroups } from "./task-plan-model";
import type { StepGroup } from "./task-plan-model";
import { nodeLook } from "./task-model";
import { StatusGlyph } from "./task-parts";

/* Spec 99, the Project task graph: which groups of a large plan are open, and
   the small tools that the graph and the step list share. */

export interface StepGroups {
  /* None: the plan is small enough to show every step. */
  list: StepGroup[];
  open: ReadonlySet<string>;
  toggle: (id: string) => void;
  setAll: (open: boolean) => void;
  /* Opens the group of a step, so that the step can be seen. */
  reveal: (stepId: string) => void;
}

const NO_STAGES: { id: string; name: string }[] = [];

export function useStepGroups(task: Task, stages: { id: string; name: string }[] = NO_STAGES): StepGroups {
  const list = useMemo(() => stepGroups(task.plan, stages), [task.plan, stages]);
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set());
  const toggle = useCallback((id: string) => {
    setOpen((now) => {
      const next = new Set(now);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  }, []);
  const setAll = useCallback((all: boolean) => setOpen(new Set(all ? list.map((g) => g.id) : [])), [list]);
  const reveal = useCallback(
    (stepId: string) => {
      const group = list.find((g) => g.id === stepId || g.nodes.some((n) => n.id === stepId));
      if (group) setOpen((now) => (now.has(group.id) ? now : new Set(now).add(group.id)));
    },
    [list]
  );
  return useMemo(() => ({ list, open, toggle, setAll, reveal }), [list, open, toggle, setAll, reveal]);
}

export function groupCount(group: StepGroup): string {
  const { completed, total } = groupProgress(group);
  return completed + " of " + total + (total === 1 ? " step" : " steps");
}

/* Goes to the step that runs now, and asks which one when several do. */
export function FocusActive({ task, agentOf, onFocus }: { task: Task; agentOf: (node: TaskNode) => string; onFocus: (id: string) => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const active = activeSteps(task);
  if (!active.length) return null;
  const several = active.length > 1;
  return (
    <>
      <IconButton
        ref={ref}
        size="sm"
        icon="locate-fixed"
        tip="Focus active step"
        {...(several ? { "aria-haspopup": "menu" as const, "aria-expanded": open } : {})}
        onClick={() => (several ? setOpen((v) => !v) : onFocus(active[0]!.id))}
      />
      <Menu anchorRef={ref} open={open && several} onClose={() => setOpen(false)} className="tk-menu">
        {active.map((node) => (
          <MenuItem
            key={node.id}
            right={<span className="tk-muted">{agentOf(node)}</span>}
            onClick={() => {
              setOpen(false);
              onFocus(node.id);
            }}
          >
            {node.title}
          </MenuItem>
        ))}
      </Menu>
    </>
  );
}

/* Opens and closes the groups of a large plan. */
export function GroupMenu({ task, groups }: { task: Task; groups: StepGroups }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  if (!groups.list.length) return null;
  const all = groups.list.every((g) => groups.open.has(g.id));
  return (
    <>
      <IconButton
        ref={ref}
        size="sm"
        icon="layers"
        tip="Groups"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      />
      <Menu anchorRef={ref} open={open} onClose={() => setOpen(false)} className="tk-menu">
        {groups.list.map((group) => (
          <button
            key={group.id}
            type="button"
            role="menuitemcheckbox"
            aria-checked={groups.open.has(group.id)}
            className="mi"
            onClick={() => groups.toggle(group.id)}
          >
            <StatusGlyph glyph={nodeLook(groupState(task, group)).glyph} size={14} />
            <span className="trunc">{group.title}</span>
            <span className="r tk-muted">{groups.open.has(group.id) ? "Open" : groupCount(group)}</span>
          </button>
        ))}
        <MenuSeparator />
        <MenuItem icon={all ? "chevrons-down-up" : "chevrons-up-down"} onClick={() => groups.setAll(!all)}>
          {all ? "Collapse all groups" : "Expand all groups"}
        </MenuItem>
      </Menu>
    </>
  );
}


/* The owner asked for less motion, in the system or in Lana. */
export function calmMotion(): boolean {
  return (
    document.documentElement.dataset.motion === "reduce" ||
    (typeof window.matchMedia === "function" && window.matchMedia("(prefers-reduced-motion: reduce)")?.matches === true)
  );
}
