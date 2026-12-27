import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { createTrigger, deleteTrigger, fireTrigger, listTriggers, setTriggerEnabled } from "../api/orchestration";
import type { TaskScope, TaskTrigger } from "../api/orchestration";
import { Button, Field, IconButton, Input, Modal, Seg, Select, Textarea, Toggle } from "../ui/gr8r";
import { InlineError } from "./task-parts";
import { taskErrorText } from "./task-feed";
import { titleFrom } from "./task-new";

/* Spec 99 REQ-OR-19: tasks that start by themselves. The daemon reads a cron
   line in UTC; the owner only sees the time of this laptop. */

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const EVERY_DAY = "0,1,2,3,4,5,6";
const WEEKDAYS = "1,2,3,4,5";

const two = (n: number) => String(n).padStart(2, "0");

function shiftDays(days: string, by: number): string {
  return days
    .split(",")
    .map((d) => (Number(d) + by + 7) % 7)
    .sort((a, b) => a - b)
    .join(",");
}

/* time is "HH:MM" here, days the weekdays here (0 is Sunday). */
export function cronFor(time: string, days: string): string {
  const at = new Date();
  at.setHours(Number(time.slice(0, 2)), Number(time.slice(3, 5)), 0, 0);
  const utc = shiftDays(days, at.getUTCDay() - at.getDay());
  return at.getUTCMinutes() + " " + at.getUTCHours() + " * * " + (utc === EVERY_DAY ? "*" : utc);
}

export function triggerText(trigger: Pick<TaskTrigger, "kind" | "cron" | "run_at">): string {
  if (trigger.kind === "one_shot") {
    const at = new Date(trigger.run_at);
    return Number.isNaN(at.getTime())
      ? "Once"
      : "Once, " + at.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  }
  if (trigger.kind !== "recurring") return trigger.kind === "manual" ? "Only when you run it" : "Started by an event";
  const parts = /^(\d+) (\d+) \* \* (\*|[0-6](?:,[0-6])*)$/.exec(trigger.cron);
  if (!parts) return "Repeats: " + trigger.cron + " (UTC)";
  const at = new Date();
  at.setUTCHours(Number(parts[2]), Number(parts[1]), 0, 0);
  const days = shiftDays(parts[3] === "*" ? EVERY_DAY : (parts[3] ?? ""), at.getDay() - at.getUTCDay());
  const when = " at " + two(at.getHours()) + ":" + two(at.getMinutes());
  if (days === EVERY_DAY) return "Every day" + when;
  if (days === WEEKDAYS) return "Every weekday" + when;
  return "Every " + days.split(",").map((d) => DAYS[Number(d)]).join(", ") + when;
}

export function TaskTriggers({ scope }: { scope: TaskScope }) {
  const [triggers, setTriggers] = useState<TaskTrigger[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const [note, setNote] = useState("");
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<TaskTrigger | null>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    listTriggers(scope)
      .then((list) => {
        if (!alive) return;
        setTriggers(list);
        setError("");
      })
      .catch((err) => alive && setError(taskErrorText(err)));
    return () => {
      alive = false;
    };
  }, [scope, attempt]);

  const run = async (id: string, work: () => Promise<void>) => {
    setBusy(id);
    setError("");
    setNote("");
    try {
      await work();
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setBusy("");
    }
  };

  return (
    <section className="tk-section" aria-label="Schedules">
      <h3>Schedules</h3>
      {triggers && !triggers.length ? <p className="tk-muted">No task starts by itself yet.</p> : null}
      {triggers?.length ? (
        <ul className="tk-rows">
          {triggers.map((trigger) => (
            <li key={trigger.id}>
              <span className="tk-row-text">
                <b>{trigger.name}</b>
                <span>{triggerText(trigger)}</span>
              </span>
              <IconButton
                size="sm"
                icon="play"
                tip="Run now"
                label={"Run " + trigger.name + " now"}
                disabled={Boolean(busy)}
                onClick={() =>
                  void run(trigger.id, async () => {
                    const task = await fireTrigger(scope, trigger.id);
                    setNote("Created the task “" + task.title + "”.");
                    /* A one-time schedule is off after it ran. */
                    setAttempt((n) => n + 1);
                  })
                }
              />
              <IconButton
                size="sm"
                icon="trash-2"
                tip="Delete"
                label={"Delete " + trigger.name}
                disabled={Boolean(busy)}
                onClick={() => setRemoving(trigger)}
              />
              <Toggle
                checked={trigger.enabled}
                aria-label={trigger.name}
                disabled={Boolean(busy)}
                onChange={(enabled) =>
                  void run(trigger.id, async () => {
                    const next = await setTriggerEnabled(scope, trigger, enabled);
                    setTriggers((list) => (list ?? []).map((t) => (t.id === next.id ? next : t)));
                  })
                }
              />
            </li>
          ))}
        </ul>
      ) : null}
      {note ? (
        <p className="tk-muted" role="status">
          {note}
        </p>
      ) : null}
      {error ? <InlineError>{error}</InlineError> : null}
      <div className="tk-node-acts">
        {error && !triggers ? (
          <Button size="sm" onClick={() => setAttempt((n) => n + 1)}>
            Try again
          </Button>
        ) : null}
        {triggers ? (
          <Button size="sm" icon="plus" onClick={() => setAdding(true)}>
            Add schedule
          </Button>
        ) : null}
      </div>
      {adding ? (
        <NewSchedule
          scope={scope}
          onClose={() => setAdding(false)}
          onCreated={(trigger) => {
            setAdding(false);
            setTriggers((list) => [...(list ?? []), trigger]);
          }}
        />
      ) : null}
      {removing ? (
        <Modal
          title="Delete this schedule?"
          onClose={() => setRemoving(null)}
          footer={
            <>
              <Button variant="ghost" onClick={() => setRemoving(null)}>
                Keep it
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  const gone = removing;
                  setRemoving(null);
                  void run(gone.id, async () => {
                    await deleteTrigger(scope, gone.id);
                    setTriggers((list) => (list ?? []).filter((t) => t.id !== gone.id));
                  });
                }}
              >
                Delete schedule
              </Button>
            </>
          }
        >
          <p>“{removing.name}” starts no more tasks. The tasks it already created stay.</p>
        </Modal>
      ) : null}
    </section>
  );
}

function NewSchedule({
  scope,
  onClose,
  onCreated,
}: {
  scope: TaskScope;
  onClose: () => void;
  onCreated: (trigger: TaskTrigger) => void;
}) {
  const [brief, setBrief] = useState("");
  const [kind, setKind] = useState<"recurring" | "one_shot">("recurring");
  const [days, setDays] = useState(EVERY_DAY);
  const [time, setTime] = useState("09:00");
  const [date, setDate] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const ready = Boolean(brief.trim()) && Boolean(kind === "recurring" ? time : date);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready || saving) return;
    const at = new Date(date);
    if (kind === "one_shot" && !(at.getTime() > Date.now())) {
      setError("This time has passed. Choose a later one.");
      return;
    }
    setSaving(true);
    setError("");
    const title = titleFrom(brief);
    try {
      onCreated(
        await createTrigger(scope, {
          name: title,
          kind,
          ...(kind === "recurring" ? { cron: cronFor(time, days) } : { run_at: at.toISOString() }),
          title_template: title,
          brief_template: brief.trim(),
          enabled: true,
        })
      );
    } catch (err) {
      setError(taskErrorText(err));
      setSaving(false);
    }
  };

  return (
    <Modal
      title="Add schedule"
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Close
          </Button>
          <Button type="submit" form="tk-new-schedule" variant="primary" loading={saving} disabled={!ready || saving}>
            Add schedule
          </Button>
        </>
      }
    >
      <form id="tk-new-schedule" className="tk-form" onSubmit={(event) => void submit(event)}>
        <Field label="What should each task do?">
          <Textarea data-autofocus rows={3} value={brief} onChange={(event) => setBrief(event.target.value)} />
        </Field>
        <Seg
          aria-label="How often"
          value={kind}
          onChange={(value) => setKind(value === "one_shot" ? "one_shot" : "recurring")}
          options={[
            { value: "recurring", label: "Repeats" },
            { value: "one_shot", label: "Once" },
          ]}
        />
        {kind === "recurring" ? (
          <div className="tk-grid">
            <Field label="Days">
              <Select
                aria-label="Days"
                value={days}
                onChange={setDays}
                options={[
                  { value: EVERY_DAY, label: "Every day" },
                  { value: WEEKDAYS, label: "Every weekday" },
                  ...DAYS.map((label, index) => ({ value: String(index), label })),
                ]}
              />
            </Field>
            <Field label="Time">
              <Input type="time" value={time} onChange={(event) => setTime(event.target.value)} />
            </Field>
          </div>
        ) : (
          <Field label="Date and time">
            <Input type="datetime-local" value={date} onChange={(event) => setDate(event.target.value)} />
          </Field>
        )}
        {error ? <InlineError>{error}</InlineError> : null}
      </form>
    </Modal>
  );
}
