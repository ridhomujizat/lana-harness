import { useRef, useState } from "react";
import type { ActionInput, Task, TaskArtifact, TaskStrategy } from "../api/orchestration";
import { Button, Field, Input, Menu, Modal, Select, Textarea, Toggle } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { dateTimeOf, resultArtifacts, taskKey, taskLook } from "./task-model";
import { InlineError, StatusGlyph } from "./task-parts";
import { PRIORITIES, STRATEGIES, finalReport, followUpsOf, pauseText } from "./task-plan-model";
import { ArtifactList } from "./task-step-facts";
import { TaskResult } from "./task-result";
import { Section } from "./task-section";
import "../styles/pages/task-plan.css";

/* Spec 99, the Project task graph: the controls of a whole Project task. */

type Act = (input: ActionInput) => Promise<boolean>;

/* ------------------------------------------------------------------ */
/* Pause and priority                                                  */
/* ------------------------------------------------------------------ */

export function PauseStrip({ task, busy, act }: { task: Task; busy: string; act: Act }) {
  if (!task.pause) return null;
  return (
    <div className="tk-start tk-pause">
      <span role="status">
        {pauseText(task)}
        {task.pause.reason ? <small>{task.pause.reason}</small> : null}
      </span>
      {task.allowed_actions.includes("resume") ? (
        <Button size="sm" variant="primary" icon="play" loading={busy === "resume"} disabled={Boolean(busy)} onClick={() => void act({ action: "resume" })}>
          Resume
        </Button>
      ) : null}
    </div>
  );
}

export function PriorityPicker({ task, busy, act }: { task: Task; busy: string; act: Act }) {
  const ref = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const now = task.priority ?? "normal";
  const label = PRIORITIES.find((p) => p.value === now)!.label + " priority";
  if (!task.allowed_actions.includes("set_priority")) return now === "normal" ? null : <span>{label}</span>;
  return (
    <>
      <button
        ref={ref}
        type="button"
        className={"tk-meta-btn is-" + now}
        aria-haspopup="menu"
        aria-expanded={open}
        disabled={Boolean(busy)}
        onClick={() => setOpen((v) => !v)}
      >
        {label}
        <Ic name="chevron-down" size={12} />
      </button>
      <Menu anchorRef={ref} open={open} onClose={() => setOpen(false)} className="tk-menu">
        {PRIORITIES.map((p) => (
          <button
            key={p.value}
            type="button"
            role="menuitemradio"
            aria-checked={p.value === now}
            className="mi tk-mi-tall"
            onClick={() => {
              setOpen(false);
              if (p.value !== now) void act({ action: "set_priority", priority: p.value });
            }}
          >
            <span>
              {p.label}
              {p.hint ? <small>{p.hint}</small> : null}
            </span>
            {p.value === now ? <span className="ck"><Ic name="check" size={14} /></span> : null}
          </button>
        ))}
      </Menu>
    </>
  );
}

/* ------------------------------------------------------------------ */
/* Strategy                                                            */
/* ------------------------------------------------------------------ */

export interface StrategyDraft {
  strategy: TaskStrategy;
  /* The number as typed; empty leaves it to Lana. */
  workers: string;
  exact: boolean;
}

export const NO_STRATEGY: StrategyDraft = { strategy: "auto", workers: "", exact: false };

/* The wire fields. Only a swarm has a number of workers. */
export function strategyInput(draft: StrategyDraft): { strategy: TaskStrategy; workers?: number; workers_exact?: boolean } {
  const workers = draft.strategy === "swarm" ? Math.floor(Number(draft.workers)) : 0;
  return { strategy: draft.strategy, ...(workers > 0 ? { workers, workers_exact: draft.exact } : {}) };
}

export function StrategyFields({ value, onChange }: { value: StrategyDraft; onChange: (next: StrategyDraft) => void }) {
  return (
    <>
      <Field label="Strategy" hint={STRATEGIES.find((s) => s.value === value.strategy)?.hint}>
        <Select
          aria-label="Strategy"
          value={value.strategy}
          onChange={(strategy) => onChange({ ...value, strategy: strategy as TaskStrategy })}
          options={STRATEGIES.map(({ value: v, label }) => ({ value: v, label }))}
        />
      </Field>
      {value.strategy === "swarm" ? (
        <Field label="Agents at once">
          <div className="tk-workers">
            <Select
              aria-label="How to read the number of agents"
              value={value.exact ? "exact" : "most"}
              onChange={(v) => onChange({ ...value, exact: v === "exact" })}
              options={[{ value: "most", label: "At most" }, { value: "exact", label: "Exactly" }]}
            />
            <Input
              type="number"
              min={1}
              step={1}
              inputMode="numeric"
              aria-label="Number of agents"
              placeholder="Lana decides"
              value={value.workers}
              onChange={(event) => onChange({ ...value, workers: event.target.value.replace(/\D/g, "") })}
            />
          </div>
        </Field>
      ) : null}
    </>
  );
}

export function StrategyDialog({ feed, task, onClose }: { feed: TaskFeed; task: Task; onClose: () => void }) {
  const [draft, setDraft] = useState<StrategyDraft>({
    strategy: task.strategy ?? "auto",
    workers: task.workers ? String(task.workers) : "",
    exact: task.workers_exact === true,
  });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const save = async () => {
    setSaving(true);
    setError("");
    try {
      await feed.act(task, { action: "set_strategy", ...strategyInput(draft) });
      onClose();
    } catch (err) {
      setError(taskErrorText(err));
      setSaving(false);
    }
  };
  return (
    <Modal
      title="Change the strategy"
      subtitle={task.title}
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={saving} disabled={saving} onClick={() => void save()}>Save strategy</Button>
        </>
      }
    >
      <StrategyFields value={draft} onChange={setDraft} />
      <p className="tk-muted">Work that already runs goes on.</p>
      {error ? <InlineError>{error}</InlineError> : null}
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Follow-ups                                                          */
/* ------------------------------------------------------------------ */

export function FollowUpDialog({ feed, task, onClose, onOpenTask }: { feed: TaskFeed; task: Task; onClose: () => void; onOpenTask?: (id: string) => void }) {
  const [text, setText] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const send = async () => {
    const message = text.trim();
    if (!message || saving) return;
    setSaving(true);
    setError("");
    try {
      const next = await feed.act(task, { action: "follow_up", message });
      onClose();
      onOpenTask?.(next.id);
    } catch (err) {
      setError(taskErrorText(err));
      setSaving(false);
    }
  };
  return (
    <Modal
      title="Follow up"
      subtitle={task.title}
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" loading={saving} disabled={!text.trim() || saving} onClick={() => void send()}>
            Start follow-up
          </Button>
        </>
      }
    >
      <Field label="What should happen next?" hint="This makes a new task that knows this result. The finished task stays as it is.">
        <Textarea rows={4} data-autofocus value={text} onChange={(event) => setText(event.target.value)} />
      </Field>
      {error ? <InlineError>{error}</InlineError> : null}
    </Modal>
  );
}

/* The task this one continues. */
export function FollowUpOf({ tasks, task, onOpenTask }: { tasks: Task[]; task: Task; onOpenTask?: (id: string) => void }) {
  if (!task.follow_up_of) return null;
  const from = tasks.find((t) => t.id === task.follow_up_of);
  return (
    <span className="tk-followup">
      Follow-up of{" "}
      {from && onOpenTask ? (
        <button type="button" className="tk-inline-link" onClick={() => onOpenTask(from.id)}>
          {from.title}
        </button>
      ) : (
        from?.title ?? "an earlier task"
      )}
    </span>
  );
}

export function FollowUps({ tasks, task, onOpenTask }: { tasks: Task[]; task: Task; onOpenTask?: (id: string) => void }) {
  const next = followUpsOf(tasks, task.id);
  if (!next.length) return null;
  return (
    <Section id="overview.follow_ups" title="Follow-ups" summary={next.length + (next.length === 1 ? " task" : " tasks")} defaultOpen>
      <ul className="tk-rows">
        {next.map((t) => (
          <li key={t.id}>
            <button type="button" className="tk-link-row" disabled={!onOpenTask} onClick={() => onOpenTask?.(t.id)}>
              <StatusGlyph glyph={taskLook(t.state).glyph} size={15} />
              <span className="tk-row-text">
                <b>{t.title}</b>
                <span>{[t.key ? taskKey(t) : "", taskLook(t.state).label].filter(Boolean).join(" · ")}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
    </Section>
  );
}

/* ------------------------------------------------------------------ */
/* The final report                                                    */
/* ------------------------------------------------------------------ */

/* The results that are files, which the report offers itself. */
export function reportFiles(task: Task) {
  return resultArtifacts(task.artifacts).filter((a) => a.stored);
}

export function FinalReport({
  feed,
  task,
  labelOf,
  busy,
  act,
  onFiles,
  onProof,
  onFollowUp,
  onRestore,
}: {
  feed: TaskFeed;
  task: Task;
  labelOf: (name: string) => string;
  busy: string;
  act: Act;
  onFiles?: () => void;
  onProof: () => void;
  onFollowUp: () => void;
  onRestore: (item: TaskArtifact) => void;
}) {
  const report = finalReport(task, labelOf);
  const allowed = task.allowed_actions;
  const files = reportFiles(task);
  const asked = (task.evidence_requests ?? []).length > 0;
  return (
    <section className="tk-report" aria-label="Final report">
      <div className="tk-report-head">
        <StatusGlyph glyph="check" size={16} />
        <b>Done</b>
        {task.done_at ? <span className="tk-muted">{dateTimeOf(task.done_at)}</span> : null}
      </div>
      {report.summary ? <p className="tk-pre">{report.summary}</p> : null}
      {report.facts.length ? <p className="tk-report-facts">{report.facts.join(" · ")}</p> : null}
      <TaskResult feed={feed} task={task} onFiles={onFiles} compact />
      <ArtifactList title="Files" scope={feed.scope} task={task} items={files} onRestore={onRestore} />
      {asked || allowed.includes("follow_up") ? (
        <div className="tk-node-acts">
          {allowed.includes("follow_up") ? (
            <Button size="sm" icon="corner-down-right" onClick={onFollowUp}>
              Follow up
            </Button>
          ) : null}
          {asked ? (
            <Button size="sm" icon="image" onClick={onProof}>
              View proof
            </Button>
          ) : null}
        </div>
      ) : null}
      {task.cleaned_at ? (
        <p className="tk-report-facts">
          The temporary files were removed on {dateTimeOf(task.cleaned_at)}. The result and the history stay.
        </p>
      ) : allowed.includes("keep_workspace") ? (
        <label className="tk-switch">
          <span>
            <b>Keep workspace</b>
            <span>Else Lana removes the temporary files of this task after seven days.</span>
          </span>
          <Toggle
            checked={task.keep_workspace === true}
            disabled={Boolean(busy)}
            onChange={(keep) => void act({ action: "keep_workspace", keep })}
          />
        </label>
      ) : null}
    </section>
  );
}
