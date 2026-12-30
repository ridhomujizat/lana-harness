import { useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { getTask, listChoices } from "../api/orchestration";
import type { ActionInput, PlanChange, PlanEdit, ProfileChoice, StageRole, Task, TaskNode, TaskScope } from "../api/orchestration";
import { Button, Checkbox, Field, Input, Menu, MenuItem, MenuSeparator, Modal, Select, Textarea } from "../ui/gr8r";
import { errorMessage } from "../api/client";
import { Ic } from "../ui/icons";
import type { TaskFeed } from "./task-feed";
import { consumersOf, planOps } from "./task-plan-model";
import type { PlanOp } from "./task-plan-model";
import { actorName, dependenciesOf, stepOrder, timeAgo } from "./task-model";
import { ImpactDialog, InlineError } from "./task-parts";
import { Section } from "./task-section";
import "../styles/pages/task-plan.css";

/* Spec 99, the Project task graph: changing a plan. Each change is previewed by
   the server, shown in plain words and applied only after a yes. */

const OP: Record<PlanOp, { label: string; icon: string; title: (step: string) => string }> = {
  edit: { label: "Edit step", icon: "pencil", title: (s) => "Edit “" + s + "”" },
  reassign: { label: "Give to another agent", icon: "user", title: (s) => "Who does “" + s + "”?" },
  set_dependencies: { label: "Change what it waits for", icon: "git-branch", title: (s) => "What does “" + s + "” wait for?" },
  add_before: { label: "Add a step before", icon: "arrow-up-to-line", title: (s) => "Add a step before “" + s + "”" },
  add_after: { label: "Add a step after", icon: "arrow-down-to-line", title: (s) => "Add a step after “" + s + "”" },
  add_parallel: { label: "Add a parallel step", icon: "columns-2", title: (s) => "Add a step parallel to “" + s + "”" },
  remove: { label: "Remove step", icon: "trash-2", title: (s) => "Remove “" + s + "”?" },
};

/* The one menu with every plan change of a step. */
export function StepPlanMenu({ task, node, onPick }: { task: Task; node: TaskNode; onPick: (op: PlanOp) => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const ops = planOps(task, node);
  if (!ops.length) return null;
  const items: ReactNode[] = [];
  ops.forEach((op, i) => {
    /* Three kinds of change: the step itself, new steps, removal. */
    const kind = (o?: PlanOp) => (o === "remove" ? 2 : o?.startsWith("add_") ? 1 : 0);
    if (i && kind(ops[i - 1]) !== kind(op)) items.push(<MenuSeparator key={"sep-" + op} />);
    items.push(
      <MenuItem
        key={op}
        icon={OP[op].icon}
        danger={op === "remove"}
        onClick={() => {
          setOpen(false);
          onPick(op);
        }}
      >
        {OP[op].label}
      </MenuItem>
    );
  });
  return (
    <>
      <button ref={ref} type="button" className="btn btn-secondary btn-sm" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        <Ic name="pencil" size={14} />
        Change step
      </button>
      <Menu anchorRef={ref} open={open} onClose={() => setOpen(false)} className="tk-menu">
        {items}
      </Menu>
    </>
  );
}

function roleOf(node: TaskNode, op: PlanOp): StageRole {
  return op === "reassign" && node.role === "reviewer" ? "reviewer" : "worker";
}

export function agentOptions(agents: ProfileChoice[], lead = ""): { value: string; label: string; group: string }[] {
  return agents
    .filter((a) => a.available)
    .map((a) => ({
      value: a.profile_id,
      label: a.name + (a.profile_id === lead ? " (the lead, in a session of its own)" : ""),
      group: a.kind === "agent" ? "Lana agents" : "Tools",
    }));
}

export function PlanEditDialog({
  feed,
  task,
  node,
  op,
  onClose,
}: {
  feed: TaskFeed;
  task: Task;
  node: TaskNode;
  op: PlanOp;
  onClose: () => void;
}) {
  const adds = op.startsWith("add_");
  const [title, setTitle] = useState(op === "edit" ? node.title : "");
  const [goal, setGoal] = useState(op === "edit" ? node.goal : "");
  const [agent, setAgent] = useState("");
  const [after, setAfter] = useState<string[]>(() => dependenciesOf(task.plan).get(node.id) ?? []);
  const [agents, setAgents] = useState<ProfileChoice[]>([]);
  const [listError, setListError] = useState("");
  const [input, setInput] = useState<ActionInput | null>(() =>
    op === "remove" ? { action: "edit_plan", edits: [{ op, node_id: node.id }] } : null
  );
  const scope = feed.scope;
  const role = roleOf(node, op);
  const picksAgent = adds || op === "reassign";

  useEffect(() => {
    if (!scope || !picksAgent) return undefined;
    let alive = true;
    listChoices(scope, role).then(
      (list) => alive && setAgents(list.filter((a) => a.available && !(role === "worker" && a.cannot_work))),
      (err) => alive && setListError("Could not load the agents. " + errorMessage(err))
    );
    return () => {
      alive = false;
    };
  }, [scope, role, picksAgent]);

  const edit = (): PlanEdit => {
    const base = { op, node_id: node.id };
    if (op === "reassign") return { ...base, choice_id: agent };
    if (op === "set_dependencies") return { ...base, depends_on: after };
    const step = { title: title.trim(), goal: goal.trim() };
    if (op === "edit") return { ...base, step };
    /* A new step belongs to the group it was added to. */
    return { ...base, step: { ...step, ...(agent ? { profile: agent } : {}), ...(node.group ? { group: node.group } : {}) } };
  };
  const before = dependenciesOf(task.plan).get(node.id) ?? [];
  const same =
    op === "edit"
      ? title.trim() === node.title && goal.trim() === node.goal
      : op === "set_dependencies"
        ? after.length === before.length && after.every((id) => before.includes(id))
        : false;
  /* An empty text means "as it was" for the server, so it is no change. */
  const erased = op === "edit" && Boolean(node.goal) && !goal.trim();
  const ready = op === "reassign" ? Boolean(agent) : op === "set_dependencies" ? !same : Boolean(title.trim()) && !same && !erased;
  const heading = OP[op].title(node.title);

  if (input) {
    return (
      <ImpactDialog
        feed={feed}
        task={task}
        input={input}
        title={heading}
        confirmLabel={op === "remove" ? "Remove step" : "Apply change"}
        danger={op === "remove"}
        onBack={op === "remove" ? undefined : () => setInput(null)}
        onClose={onClose}
      />
    );
  }
  return (
    <Modal
      title={heading}
      subtitle={task.title}
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="tk-plan-edit" variant="primary" disabled={!ready}>
            Preview change
          </Button>
        </>
      }
    >
      <form
        id="tk-plan-edit"
        className="tk-form"
        onSubmit={(event) => {
          event.preventDefault();
          if (ready) setInput({ action: "edit_plan", edits: [edit()] });
        }}
      >
        {adds || op === "edit" ? (
          <>
            <Field label="Name of the step">
              <Input data-autofocus value={title} onChange={(event) => setTitle(event.target.value)} />
            </Field>
            <Field label="What should it do?">
              <Textarea rows={4} value={goal} onChange={(event) => setGoal(event.target.value)} />
            </Field>
          </>
        ) : null}
        {picksAgent ? (
          <Field label="Agent">
            <Select
              aria-label="Agent"
              value={agent}
              placeholder="Choose an agent"
              onChange={setAgent}
              options={[
                ...(adds ? [{ value: "", label: "The lead chooses" }] : []),
                ...agentOptions(op === "reassign" ? agents.filter((a) => a.profile_id !== node.assignee) : agents),
              ]}
            />
          </Field>
        ) : null}
        {op === "set_dependencies" ? <DependencyPicker task={task} node={node} value={after} onChange={setAfter} /> : null}
        {listError ? <InlineError>{listError}</InlineError> : null}
      </form>
    </Modal>
  );
}

function DependencyPicker({ task, node, value, onChange }: { task: Task; node: TaskNode; value: string[]; onChange: (ids: string[]) => void }) {
  const [query, setQuery] = useState("");
  /* What it waits for now comes first, and stays there while marks change. */
  const [first] = useState(() => new Set(value));
  /* A step cannot wait for a step that waits for it. */
  const steps = useMemo(() => {
    const later = new Set([node.id]);
    const queue = [node.id];
    for (let at = queue.pop(); at !== undefined; at = queue.pop()) {
      for (const next of consumersOf(task.plan, at)) {
        if (later.has(next.id)) continue;
        later.add(next.id);
        queue.push(next.id);
      }
    }
    const open = stepOrder(task.plan).filter((n) => !later.has(n.id));
    return [...open.filter((n) => first.has(n.id)), ...open.filter((n) => !first.has(n.id))];
  }, [task.plan, node.id, first]);
  const text = query.trim().toLowerCase();
  const found = steps.filter((n) => !text || n.title.toLowerCase().includes(text) || (n.group ?? "").toLowerCase().includes(text));
  if (!steps.length) return <p className="tk-muted">Every other step waits for this one, so it can only start first.</p>;
  return (
    <>
      <p className="tk-note">The step starts when every step you mark here is finished. Without a mark it starts at once.</p>
      {steps.length > 8 ? <Input aria-label="Find a step" placeholder="Find a step" value={query} onChange={(event) => setQuery(event.target.value)} /> : null}
      <div className="tk-pick-steps" role="group" aria-label="Steps it waits for" tabIndex={-1}>
        {found.map((n) => (
          <label key={n.id}>
            <Checkbox
              checked={value.includes(n.id)}
              onChange={(on) => onChange(on ? [...value, n.id] : value.filter((id) => id !== n.id))}
            />
            <span className="tk-row-text">
              <b>{n.title}</b>
              {n.group ? <span>{n.group}</span> : null}
            </span>
          </label>
        ))}
        {found.length ? null : <p className="tk-muted">No step has this name.</p>}
      </div>
    </>
  );
}

const HISTORY_SHOWN = 4;

/* The task list leaves the history out, so a changed plan asks for it. */
function usePlanHistory(scope: TaskScope | null, task: Task) {
  const [found, setFound] = useState<{ id: string; list?: PlanChange[] }>({ id: "" });
  const { id } = task;
  const revision = task.plan.revision;
  useEffect(() => {
    if (!scope || revision < 2) return undefined;
    let alive = true;
    getTask(scope, id)
      .then((full) => {
        if (alive) setFound({ id, list: full.plan_history ?? [] });
      })
      .catch(() => {
        if (alive) setFound((now) => (now.id === id && now.list ? now : { id }));
      });
    return () => {
      alive = false;
    };
  }, [scope, id, revision]);
  return found.id === id ? found : null;
}

/* Who changed the plan, why and what, with a way back. */
export function PlanHistory({ scope, task, labelOf, onRestore }: { scope: TaskScope | null; task: Task; labelOf: (name: string) => string; onRestore: (revision: number) => void }) {
  const [all, setAll] = useState(false);
  const found = usePlanHistory(scope, task);
  const history = useMemo(() => [...(found?.list ?? [])].sort((a, b) => b.revision - a.revision), [found]);
  if (found && !found.list) {
    return (
      <Section id="overview.plan_history" title="Plan history" defaultOpen={false}>
        <p className="tk-muted">Could not load the history of the plan.</p>
      </Section>
    );
  }
  if (!history.length) return null;
  const canRestore = task.allowed_actions.includes("restore_plan");
  const first = history[history.length - 1]!.revision - 1;
  const total = history.length + (first > 0 ? 1 : 0);
  const rows = all ? history : history.slice(0, HISTORY_SHOWN);
  const back = (revision: number) =>
    canRestore && revision !== task.plan.revision ? (
      <Button size="sm" variant="ghost" icon="undo-2" aria-label={"Restore version " + revision} onClick={() => onRestore(revision)}>
        Restore
      </Button>
    ) : null;
  return (
    <Section id="overview.plan_history" title="Plan history" summary={total + (total === 1 ? " version" : " versions")} defaultOpen={false}>
      <ul className="tk-rows tk-history">
        {rows.map((change) => (
          <li key={change.revision}>
            <span className="tk-row-text">
              <b>{change.summary || (change.restored ? "Went back to version " + change.restored : "Changed the plan")}</b>
              {change.reason && change.reason !== change.summary ? <span>{change.reason}</span> : null}
              <span>
                {["Version " + change.revision + (change.revision === task.plan.revision ? " (now)" : ""), labelOf(actorName(change.actor, task)), timeAgo(change.at)]
                  .filter(Boolean)
                  .join(" · ")}
              </span>
            </span>
            {back(change.revision)}
          </li>
        ))}
        {rows.length === history.length && first > 0 ? (
          <li>
            <span className="tk-row-text">
              <b>{first === 1 ? "First plan" : "Earlier plan"}</b>
              <span>Version {first}</span>
            </span>
            {back(first)}
          </li>
        ) : null}
      </ul>
      {history.length > HISTORY_SHOWN ? (
        <Button size="sm" variant="ghost" className="tk-more" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? "Show less" : "Show all " + total + " versions"}
        </Button>
      ) : null}
    </Section>
  );
}
