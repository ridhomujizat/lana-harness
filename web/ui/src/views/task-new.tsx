import { useEffect, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { DoneFields, doneInputs, validList, type Draft } from "./task-done-editor";
import { getOrchestrationSettings, listChoices, type StagePolicy } from "../api/orchestration";
import { ProofField } from "./task-proof";
import { getRouter } from "../api/router";
import type { RouterChoice, RouterOverview } from "../api/router";
import { choiceOptions } from "./agent-runtime";
import { choiceLevels, keptEffort } from "./effort";
import { EffortControl } from "./effort-control";
import { ModelPicker } from "./model-picker";
import type { EvidenceRequest } from "../api/orchestration";
import type { Autonomy, ProfileChoice, QuestionMode, Task, TaskPriority } from "../api/orchestration";
import { Button, Field, Input, Modal, Select, Textarea } from "../ui/gr8r";
import { InlineError } from "./task-parts";
import { NO_STRATEGY, StrategyFields, strategyInput } from "./task-controls";
import { PRIORITIES } from "./task-plan-model";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import "../styles/pages/tasks.css";

/* Omitted settings use the defaults of the space or project. */

export const AUTONOMY_OPTIONS: { value: Autonomy; label: string; hint: string }[] = [
  { value: "ask_first", label: "Ask first", hint: "You approve the plan before anything runs." },
  { value: "auto", label: "Auto", hint: "Work starts at once. Sensitive actions still ask you." },
  { value: "full_auto", label: "Full auto", hint: "Like Auto. It also pushes without asking when push is on in the task settings." },
];

/* A worker that needs a decision stops its step and asks. */
export const QUESTION_OPTIONS: { value: QuestionMode; label: string; hint: string }[] = [
  { value: "auto", label: "Same as approval", hint: "You with Ask first. The lead with Auto and Full auto." },
  { value: "lead", label: "The lead", hint: "It passes on what only you can decide, such as access or a payment." },
  { value: "owner", label: "Me", hint: "Every question waits for you. Other steps go on." },
];

/* The address of a model, as in every other model picker. */
const modelKey = (m: ProfileChoice["models"][number]) => (m.provider_id ? m.provider_id + "/" : "") + m.model_id;

/* The first line of the request, short enough for a card. */
export function titleFrom(text: string): string {
  const line = (text.trim().split("\n")[0] ?? "").trim();
  return line.length > 80 ? line.slice(0, 79).trimEnd() + "…" : line;
}

export interface NewTaskDialogProps {
  feed: TaskFeed;
  boardId?: string;
  policies?: StagePolicy[];
  /* The conversation that becomes a task ("Make this a task"). */
  session?: { id: string; title: string };
  onClose: () => void;
  onCreated: (task: Task) => void;
}

export function NewTaskDialog({ feed, boardId, policies, session, onClose, onCreated }: NewTaskDialogProps) {
  const [rows, setRows] = useState<Draft[]>([]);
  const [worker, setWorker] = useState("");
  const [spacePolicies, setSpacePolicies] = useState<StagePolicy[]>([]);
  const [proof, setProof] = useState<EvidenceRequest[]>([]);
  const [brief, setBrief] = useState("");
  const [title, setTitle] = useState(session?.title ?? "");
  const [autonomy, setAutonomy] = useState("");
  const [questions, setQuestions] = useState("");
  const [lead, setLead] = useState("");
  const [model, setModel] = useState("");
  const [effort, setEffort] = useState("");
  const [router, setRouter] = useState<RouterOverview | null>(null);
  const [choices, setChoices] = useState<ProfileChoice[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [strategy, setStrategy] = useState(NO_STRATEGY);
  const [priority, setPriority] = useState<TaskPriority>("normal");
  const scope = feed.scope;
  const project = scope?.kind === "project";

  useEffect(() => {
    if (!scope) return undefined;
    let alive = true;
    if (scope.kind === "workbench") {
      getOrchestrationSettings(scope).then(settings => alive && setSpacePolicies(settings.policies)).catch(() => {});
    }
    listChoices(scope, "lead")
      .then((list) => alive && setChoices(list))
      .catch(() => {
        /* The picker is optional: without the list the default agent leads. */
      });
    /* Only for the logos and group names of the model list. */
    Promise.resolve().then(getRouter).then((value) => alive && setRouter(value)).catch(() => {});
    return () => {
      alive = false;
    };
  }, [scope]);

  const workers = (policies ?? spacePolicies).filter(p => p.role === "worker").flatMap(p =>
    p.choices.map(c => ({ stage: p.stage_id, id: c.id, value: JSON.stringify([p.stage_id, c.id]), label: p.stage_id + " · " + (c.use_for || c.profile_id) }))
  );
  const selected = workers.find(option => option.value === worker);

  // "default" is the same as no choice, which the list already starts with.
  const leadChoice = session ? undefined : choices.find((c) => c.profile_id === lead);
  const leadModels = useMemo(() => (leadChoice?.models ?? []).filter((m) => m.model_id !== "default"), [leadChoice]);
  const leadModel = leadModels.find((m) => modelKey(m) === model);
  const modelOptions = useMemo(() => {
    const known = new Map(router?.choices.map((c) => [c.value, c]));
    return [
      { value: "", label: "Default" },
      ...choiceOptions(
        leadModels.map((m): RouterChoice => ({
          value: modelKey(m), label: m.label, efforts: m.efforts, default_effort: m.default_effort,
          group: known.get(modelKey(m))?.group ?? (leadChoice?.kind === "tool" ? leadChoice.name : m.provider_id),
        })),
        router?.providers, undefined, true
      ),
    ];
  }, [leadChoice, leadModels, router]);
  /* Without a model, the levels show only when every model has the same ones. */
  const levelsOf = (key: string) => {
    const picked = leadModels.find((m) => modelKey(m) === key);
    const same = leadModels.every((m) => String(m.efforts) === String(leadModels[0]?.efforts));
    const source = picked ?? (same ? leadModels[0] : undefined);
    /* No default level: "Default (Extra high)" would wrap the row. */
    return choiceLevels({ efforts: source?.efforts ?? [] });
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const text = brief.trim();
    if (!text || saving || !validList(rows)) return;
    setSaving(true);
    setError("");
    try {
      const task = await feed.create({
        title: title.trim() || titleFrom(text),
        brief: text,
        ...(rows.length ? { done_when: doneInputs(rows) } : {}),
        ...(selected ? { stage_overrides: { [selected.stage]: selected.id } } : {}),
        ...(proof.length ? { evidence_requests: proof } : {}),
        ...(boardId ? { board_id: boardId } : {}),
        ...(session ? { source_session_id: session.id } : {}),
        ...(autonomy ? { autonomy: autonomy as Autonomy } : {}),
        ...(questions ? { questions: questions as QuestionMode } : {}),
        ...(lead ? { coordinator: lead } : {}),
        ...(leadModel ? { coordinator_provider_id: leadModel.provider_id, coordinator_model_id: leadModel.model_id } : {}),
        ...(effort ? { coordinator_effort: effort } : {}),
        /* Only what differs from the default, so an older daemon still takes it. */
        ...(project && strategy.strategy !== "auto" ? strategyInput(strategy) : {}),
        ...(project && priority !== "normal" ? { priority } : {}),
      });
      onCreated(task);
    } catch (err) {
      setError(taskErrorText(err));
      setSaving(false);
    }
  };

  const mode = AUTONOMY_OPTIONS.find((o) => o.value === autonomy);
  return (
    <Modal
      title={session ? "Make this a task" : "New task"}
      subtitle={session ? "The agent in this session keeps its work and continues it as the task." : undefined}
      onClose={onClose}
      className="tk-dialog dw-dialog"
      footer={
        <>
          <Button onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="tk-new" variant="primary" loading={saving} disabled={!brief.trim() || saving || !validList(rows)}>
            {session ? "Make it a task" : autonomy === "ask_first" ? "Preview plan" : "Create task"}
          </Button>
        </>
      }
    >
      <form id="tk-new" className="tk-form" onSubmit={(event) => void submit(event)}>
        <Input className="dw-title" aria-label="Title (optional)" placeholder="Task title (optional)"
          value={title} onChange={event => setTitle(event.target.value)} />
        <Textarea data-autofocus rows={2} aria-label={session ? "What should be finished?" : "What do you want done?"}
          value={brief} placeholder="Describe the result, and anything it must not change."
          onChange={event => setBrief(event.target.value)} />
        <DoneFields rows={rows} change={setRows} optional />
        <div className="dw-settings">
          <Field label="Lead">
            <Select
              aria-label="Lead"
              value={lead}
              onChange={(value) => {
                setLead(value);
                setModel("");
                setEffort("");
              }}
              options={[
                { value: "", label: "Default" },
                ...choices
                  .filter((c) => c.available)
                  .map((c) => ({ value: c.profile_id, label: c.name, group: c.kind === "agent" ? "Lana agents" : "Tools" })),
              ]}
            />
          </Field>
          {leadModels.length ? (
            <Field label="Model">
              <ModelPicker
                aria-label="Model of the lead"
                value={model}
                options={modelOptions}
                onChange={(value) => {
                  setModel(value);
                  setEffort(keptEffort(effort, levelsOf(value)));
                }}
              />
            </Field>
          ) : null}
          {levelsOf(model) ? (
            <Field label="Effort">
              <EffortControl label="Effort of the lead" levels={levelsOf(model)} value={effort} onChange={setEffort} />
            </Field>
          ) : null}
          <Field label="Workers">
            <Select aria-label="Workers" value={worker} onChange={setWorker}
              options={[{ value: "", label: "Use stage settings" }, ...workers]} />
          </Field>
          <Field label="Approval" hint={mode?.hint}>
            <Select
              aria-label="Approval"
              value={autonomy}
              onChange={setAutonomy}
              options={[
                { value: "", label: "Default" },
                ...AUTONOMY_OPTIONS.map(({ value, label }) => ({ value, label })),
              ]}
            />
          </Field>
          <Field label="Questions of workers" hint={QUESTION_OPTIONS.find((o) => o.value === questions)?.hint}>
            <Select
              aria-label="Who answers questions of workers"
              value={questions}
              onChange={setQuestions}
              options={[
                { value: "", label: "Default" },
                ...QUESTION_OPTIONS.map(({ value, label }) => ({ value, label })),
              ]}
            />
          </Field>
          {project ? (
            <>
              <StrategyFields value={strategy} onChange={setStrategy} />
              <Field label="Priority" hint={PRIORITIES.find((p) => p.value === priority)?.hint}>
                <Select
                  aria-label="Priority"
                  value={priority}
                  onChange={(value) => setPriority(value as TaskPriority)}
                  options={PRIORITIES.map(({ value, label }) => ({ value, label }))}
                />
              </Field>
            </>
          ) : null}
          <ProofField value={proof} onChange={setProof} />
        </div>
        {error ? <InlineError>{error}</InlineError> : null}
      </form>
    </Modal>
  );
}
