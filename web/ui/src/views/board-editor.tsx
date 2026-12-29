import { ProofField } from "./task-proof";
import { useEffect, useMemo, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import { applyBoard, isStale, listChoices, previewAssignment, previewBoard } from "../api/orchestration";
import type {
  AgentChoice,
  AssignmentPreview,
  Board,
  BoardDraft,
  BoardMigration,
  BoardStage,
  Impact,
  ProfileChoice,
  StagePolicy,
  StageRole,
  Task,
  TaskScope,
} from "../api/orchestration";
import {
  Badge,
  Button,
  Checkbox,
  Field,
  IconButton,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Modal,
  Radio,
  Seg,
  Select,
  Textarea,
  cn,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { choiceLevels, effortName, keptEffort } from "./effort";
import { EffortControl } from "./effort-control";
import { taskErrorText } from "./task-feed";
import { moveItem, plainReason, stageId } from "./task-model";
import { AgentMark, ImpactList, InlineError, withTitles } from "./task-parts";
import { StageDoneWhen } from "./stage-done-when";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-03, REQ-OR-06, REQ-OR-27 to REQ-OR-30: the stages of a board
   and who can work in each. Nothing changes until the preview is applied. */

const ROLES: { value: StageRole; label: string }[] = [
  { value: "worker", label: "Worker" },
  { value: "reviewer", label: "Reviewer" },
  { value: "lead", label: "Lead" },
];

export function draftOf(board: Board): BoardDraft {
  return { evidence_requests: board.evidence_requests, name: board.name, enabled: board.enabled, stages: board.stages, policies: board.policies };
}

/* The policy of a stage and role; without one it starts empty. */
export function policyOf(draft: { policies: StagePolicy[] }, stage: string, role: StageRole): StagePolicy {
  return (
    draft.policies.find((p) => p.stage_id === stage && p.role === role) ?? {
      stage_id: stage,
      role,
      mode: "lead_chooses",
      choices: [],
    }
  );
}

/* A stage without choices has no policy: it inherits the default agent. A
   changed policy keeps its place, so an undone edit leaves no difference. */
export function withPolicy<T extends { policies: StagePolicy[] }>(draft: T, policy: StagePolicy): T {
  const same = (p: StagePolicy) => p.stage_id === policy.stage_id && p.role === policy.role;
  const policies = !policy.choices.length
    ? draft.policies.filter((p) => !same(p))
    : draft.policies.some(same)
      ? draft.policies.map((p) => (same(p) ? policy : p))
      : [...draft.policies, policy];
  return { ...draft, policies };
}

export function addChoice(policy: StagePolicy, profileId: string): StagePolicy {
  let id = profileId;
  for (let n = 2; policy.choices.some((c) => c.id === id); n++) id = profileId + "-" + n;
  return {
    ...policy,
    choices: [...policy.choices, { id, profile_id: profileId, account: { mode: "auto" }, use_for: "" }],
  };
}

export function removeChoice(policy: StagePolicy, id: string): StagePolicy {
  const choices = policy.choices.filter((c) => c.id !== id);
  /* A fixed choice that is gone must not stay the fixed one. */
  const fixed = policy.fixed_choice_id === id ? choices[0]?.id : policy.fixed_choice_id;
  return { ...policy, choices, fixed_choice_id: policy.mode === "fixed" ? fixed : undefined };
}

export interface BoardEditorProps {
  scope: TaskScope;
  board: Board;
  /* The preview names affected tasks by ID; these give their titles. */
  tasks?: Task[];
  onBack: () => void;
  onApplied: (board: Board) => void;
}

const NO_TASKS: Task[] = [];

export function BoardEditor({ scope, board: current, tasks = NO_TASKS, onBack, onApplied }: BoardEditorProps) {
  /* The version this edit started from; a newer one is a conflict. */
  const [board, setBoard] = useState(current);
  const [draft, setDraft] = useState<BoardDraft>(() => draftOf(current));
  const [stage, setStage] = useState(current.stages[0]?.id ?? "");
  const [role, setRole] = useState<StageRole>("worker");
  const [adding, setAdding] = useState("");
  const [profiles, setProfiles] = useState<ProfileChoice[] | null>(null);
  const [profilesError, setProfilesError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [reviewing, setReviewing] = useState(false);
  const [leaving, setLeaving] = useState(false);

  useEffect(() => {
    let alive = true;
    listChoices(scope)
      .then((list) => {
        if (!alive) return;
        setProfiles(list);
        setProfilesError("");
      })
      .catch((err) => alive && setProfilesError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, [scope, attempt]);

  const dirty = useMemo(() => JSON.stringify(draft) !== JSON.stringify(draftOf(board)), [draft, board]);
  const outdated = current.revision > board.revision;
  const shown = draft.stages.find((s) => s.id === stage) ?? draft.stages[0];
  const nameless = draft.stages.some((s) => !s.name.trim()) || !draft.name.trim();

  const editStage = (id: string, next: Partial<BoardStage>) =>
    setDraft((d) => ({ ...d, stages: d.stages.map((s) => (s.id === id ? { ...s, ...next } : s)) }));
  const addStage = () => {
    const name = adding.trim();
    if (!name) return;
    const id = stageId(name, [...draft.stages, ...board.stages]);
    setDraft((d) => ({ ...d, stages: [...d.stages, { id, name, skip_when: "", gates: [], extra: { kind: "custom" } }] }));
    setStage(id);
    setAdding("");
  };
  const removeStage = (id: string) => {
    setDraft((d) => ({
      ...d,
      stages: d.stages.filter((s) => s.id !== id),
      policies: d.policies.filter((p) => p.stage_id !== id),
    }));
    if (stage === id) setStage("");
  };
  const reload = () => {
    setBoard(current);
    setDraft(draftOf(current));
  };

  return (
    <div className="tk-editor">
      <header className="tk-page-head">
        <Button size="sm" variant="ghost" icon="chevron-left" onClick={() => (dirty ? setLeaving(true) : onBack())}>
          Board
        </Button>
        <h2>Board settings</h2>
        <span className="tk-spacer" />
        <Button size="sm" variant="ghost" disabled={!dirty} onClick={() => setDraft(draftOf(board))}>
          Discard
        </Button>
        <Button size="sm" variant="primary" disabled={!dirty || nameless || outdated} onClick={() => setReviewing(true)}>
          Review changes
        </Button>
      </header>

      {outdated ? (
        <div className="tk-notice" role="alert">
          <span>This board was changed somewhere else. Load the latest version before you apply anything.</span>
          <Button size="sm" onClick={reload}>
            Load latest
          </Button>
        </div>
      ) : null}
      {!draft.enabled ? (
        <div className="tk-notice" role="status">
          <span>This imported board is off. Check its agents and permissions first, then turn it on.</span>
          <Button size="sm" onClick={() => setDraft((d) => ({ ...d, enabled: true }))}>
            Turn on
          </Button>
        </div>
      ) : null}

      <Field label="Board name">
        <Input value={draft.name} onChange={(event) => setDraft((d) => ({ ...d, name: event.target.value }))} />
      </Field>

      <ProofField defaults="Board" value={draft.evidence_requests} onChange={(evidence_requests) => setDraft({ ...draft, evidence_requests })} />
      <div className="tk-editor-cols">
        <section className="tk-editor-stages" aria-label="Stages">
          <h3>Stages</h3>
          <ol>
            {draft.stages.map((s, index) => (
              <li key={s.id} className={cn(s.id === shown?.id && "is-on")}>
                <button type="button" aria-pressed={s.id === shown?.id} onClick={() => setStage(s.id)}>
                  {s.name || "Unnamed stage"}
                </button>
                <IconButton
                  size="sm"
                  icon="arrow-up"
                  tip="Move up"
                  label={"Move " + s.name + " up"}
                  disabled={index === 0}
                  onClick={() => setDraft((d) => ({ ...d, stages: moveItem(d.stages, index, index - 1) }))}
                />
                <IconButton
                  size="sm"
                  icon="arrow-down"
                  tip="Move down"
                  label={"Move " + s.name + " down"}
                  disabled={index === draft.stages.length - 1}
                  onClick={() => setDraft((d) => ({ ...d, stages: moveItem(d.stages, index, index + 1) }))}
                />
              </li>
            ))}
          </ol>
          <form
            className="tk-add-stage"
            onSubmit={(event) => {
              event.preventDefault();
              addStage();
            }}
          >
            <Input
              aria-label="New stage name"
              placeholder="New stage"
              value={adding}
              onChange={(event) => setAdding(event.target.value)}
            />
            <Button type="submit" size="sm" disabled={!adding.trim()}>
              Add
            </Button>
          </form>
        </section>

        {shown ? (
          <section key={shown.id} className="tk-editor-stage" aria-label={"Stage " + shown.name}>
            <Field label="Stage name" error={shown.name.trim() ? undefined : "A stage needs a name."}>
              <Input value={shown.name} onChange={(event) => editStage(shown.id, { name: event.target.value })} />
            </Field>
            <Field
              label="Skip this stage when the request says"
              hint="Leave it empty to use the stage for every task. A skip shows its reason on the task."
            >
              <Input
                placeholder="no visual change"
                value={shown.skip_when}
                onChange={(event) => editStage(shown.id, { skip_when: event.target.value })}
              />
            </Field>
            <Field label="Must pass before a task moves on" hint="One per line. You approve each line you add here yourself.">
              <Textarea
                rows={2}
                value={shown.gates.join("\n")}
                onChange={(event) => editStage(shown.id, { gates: event.target.value.split("\n") })}
              />
            </Field>
            <StageDoneWhen items={shown.done_when ?? []} onChange={(done_when) => editStage(shown.id, { done_when })} />

            <ProofField defaults="Stage" value={shown.evidence_requests} onChange={(evidence_requests) => editStage(shown.id, { evidence_requests })} />
            <div className="tk-who-head">
              <h3>Who can work here</h3>
              <Seg
                aria-label="Role"
                value={role}
                onChange={(value) => setRole(value as StageRole)}
                options={ROLES}
              />
            </div>
            <PolicyEditor
              key={shown.id + role}
              scope={scope}
              role={role}
              policy={policyOf(draft, shown.id, role)}
              profiles={profiles}
              profilesError={profilesError}
              onRetryProfiles={() => setAttempt((n) => n + 1)}
              onChange={(policy) => setDraft((d) => withPolicy(d, policy))}
            />

            <Button
              size="sm"
              variant="danger-ghost"
              icon="trash-2"
              className="tk-remove-stage"
              disabled={draft.stages.length <= 1}
              onClick={() => removeStage(shown.id)}
            >
              Remove this stage
            </Button>
          </section>
        ) : null}
      </div>

      {reviewing ? (
        <ApplyBoardDialog
          scope={scope}
          board={board}
          draft={draft}
          tasks={tasks}
          onClose={() => setReviewing(false)}
          onApplied={(next) => {
            setReviewing(false);
            setBoard(next);
            setDraft(draftOf(next));
            onApplied(next);
          }}
        />
      ) : null}
      {leaving ? (
        <Modal
          title="Leave without applying?"
          onClose={() => setLeaving(false)}
          footer={
            <>
              <Button variant="ghost" onClick={() => setLeaving(false)}>
                Keep editing
              </Button>
              <Button variant="danger" onClick={onBack}>
                Discard changes
              </Button>
            </>
          }
        >
          <p>Your changes to this board are not applied yet.</p>
        </Modal>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Who can work here                                                   */
/* ------------------------------------------------------------------ */

const INHERIT = "";
const AUTO = "auto";
/* Lana picks the laptop for every try of a step. */
const AUTO_LAPTOP = "auto";

function accountValue(choice: AgentChoice): string {
  return choice.account.mode === "pinned" ? (choice.account.device_id ?? "") + "|" + (choice.account.ref ?? "") : AUTO;
}

const INHERITED: Record<StageRole, string> = {
  worker: "The coordinator of the task works here.",
  reviewer: "The default reviewer works here.",
  lead: "The coordinator of the task leads here.",
};

const TAG_TONES = ["green", "violet", "accent", "amber"] as const;

/* Also used for a Workbench space, so its words name no project or board. */
export function PolicyEditor({
  scope,
  role,
  policy,
  profiles,
  profilesError,
  onRetryProfiles,
  onChange,
}: {
  scope: TaskScope;
  role: StageRole;
  policy: StagePolicy;
  profiles: ProfileChoice[] | null;
  profilesError: string;
  onRetryProfiles: () => void;
  onChange: (policy: StagePolicy) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [openIds, setOpenIds] = useState<string[]>([]);
  const addRef = useRef<HTMLSpanElement>(null);
  const usable = (profiles ?? []).filter((p) => !p.roles.length || p.roles.includes(role));
  const agents = usable.filter((p) => p.kind === "agent");
  const tools = usable.filter((p) => p.kind === "tool");
  const nameOf = (choice: AgentChoice) => profiles?.find((p) => p.profile_id === choice.profile_id)?.name ?? choice.profile_id;
  const edit = (id: string, next: Partial<AgentChoice>) =>
    onChange({ ...policy, choices: policy.choices.map((c) => (c.id === id ? { ...c, ...next } : c)) });
  const toggleOpen = (id: string) =>
    setOpenIds((list) => (list.includes(id) ? list.filter((item) => item !== id) : [...list, id]));

  /* Why the agent cannot take this role on a laptop; "" is this laptop. */
  const laptopProblem = (p: ProfileChoice, id: string): string => {
    if (id === AUTO_LAPTOP) return addProblem(p);
    if (!id) return p.available ? (role === "worker" ? (p.cannot_work ?? "") : "") : p.reason || "Not available right now.";
    const laptop = p.laptops?.find((l) => l.id === id);
    if (!laptop) return "The laptop of this agent is not online.";
    return role === "worker" ? laptop.work_reason : laptop.reason;
  };
  const addProblem = (p: ProfileChoice): string =>
    p.laptops?.some((l) => !laptopProblem(p, l.id)) ? "" : laptopProblem(p, "");

  const add = (p: ProfileChoice) => (
    <MenuItem
      key={p.profile_id}
      disabled={Boolean(addProblem(p))}
      right={addProblem(p) ? plainReason(addProblem(p)) : undefined}
      onClick={() => {
        setMenuOpen(false);
        const next = addChoice(policy, p.profile_id);
        const added = next.choices[next.choices.length - 1];
        if (added) setOpenIds((list) => (list.includes(added.id) ? list : [...list, added.id]));
        onChange(next);
      }}
    >
      {p.name}
    </MenuItem>
  );

  const addButton = !profilesError ? (
    <>
      <span ref={addRef} className="tk-anchor">
        <Button
          size="sm"
          icon="plus"
          disabled={!usable.length}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen((open) => !open)}
        >
          Add agent
        </Button>
      </span>
      <Menu anchorRef={addRef} open={menuOpen} onClose={() => setMenuOpen(false)} width={300}>
        {agents.map(add)}
        {agents.length && tools.length ? <MenuSeparator /> : null}
        {tools.map(add)}
      </Menu>
    </>
  ) : null;

  return (
    <div className="tk-policy">
      {policy.choices.length === 0 ? (
        <p className="tk-muted">{INHERITED[role]} Add an agent to choose its model and account, or to use another one.</p>
      ) : null}
      <div className="tk-policy-bar">
        {policy.choices.length > 0 ? (
          <>
            <Seg
              aria-label="How the agent is chosen"
              value={policy.mode}
              onChange={(mode) =>
                onChange(
                  mode === "fixed"
                    ? { ...policy, mode: "fixed", fixed_choice_id: policy.fixed_choice_id ?? policy.choices[0]?.id }
                    : { ...policy, mode: "lead_chooses", fixed_choice_id: undefined }
                )
              }
              options={[
                { value: "lead_chooses", label: "Lead chooses" },
                { value: "fixed", label: "Always the same agent" },
              ]}
            />
            <span className="tk-spacer" />
          </>
        ) : null}
        {addButton}
      </div>
      {policy.choices.length > 0 ? (
        <ul className="tk-choices-list">
            {policy.choices.map((choice, index) => {
              const profile = profiles?.find((p) => p.profile_id === choice.profile_id);
              const account = accountValue(choice);
              const pinned = profile?.accounts.find((a) => a.device_id + "|" + a.ref === account);
              const name = nameOf(choice);
              const model = profile?.models.find(
                (m) => m.model_id === choice.model_id && m.provider_id === (choice.provider_id ?? "")
              );
              const modelLabel = model?.label || choice.model_id || "Default model";
              const acctLabel = pinned
                ? pinned.label
                : choice.account.mode === "pinned"
                  ? (choice.account.ref ?? "Pinned")
                  : profile && !profile.auto_account
                    ? "Default"
                    : "Auto";
              const problem =
                profiles && !profile
                  ? "This agent is no longer available here."
                  : profile && laptopProblem(profile, choice.device_id ?? "")
                    ? plainReason(laptopProblem(profile, choice.device_id ?? ""))
                    : pinned && !pinned.available
                      ? plainReason(pinned.reason || "This account is not available. Sign in, or choose another one.")
                      : "";
              const expanded = openIds.includes(choice.id);
              const laptops = profile?.laptops ?? [];
              const laptop = choice.device_id === AUTO_LAPTOP ? "Any laptop" : choice.device_id ? (laptops.find((l) => l.id === choice.device_id)?.name ?? "Another laptop") : "";
              const levels = choiceLevels(model ? { efforts: model.efforts ?? [], default_effort: model.default_effort } : null);
              const sub = [profile?.kind === "agent" ? "Lana agent" : "", modelLabel, choice.effort ? effortName(choice.effort) : "", laptop].filter(Boolean).join(" / ");
              return (
                <li key={choice.id} aria-label={name} className={cn("tk-choice-item", expanded && "is-open")}>
                  <div className="tk-choice-row">
                    {policy.mode === "fixed" ? (
                      <Radio
                        name={"fixed-" + policy.stage_id + role}
                        aria-label={"Always use " + name}
                        checked={policy.fixed_choice_id === choice.id}
                        onChange={() => onChange({ ...policy, fixed_choice_id: choice.id })}
                      />
                    ) : null}
                    <button
                      type="button"
                      className="tk-choice-hit"
                      aria-expanded={expanded}
                      onClick={() => toggleOpen(choice.id)}
                    >
                      <AgentMark name={profile?.kind === "agent" ? profile.name : choice.profile_id} size={32} />
                      <span className="tk-choice-main">
                        <b>{name}</b>
                        <span className="tk-choice-sub">{sub}</span>
                      </span>
                      {policy.mode === "lead_chooses" && choice.use_for ? (
                        <Badge tone={TAG_TONES[index % TAG_TONES.length]} className="tk-choice-tag">
                          {choice.use_for}
                        </Badge>
                      ) : null}
                      <span className="tk-choice-acct">{acctLabel}</span>
                      <Ic name={expanded ? "chevron-down" : "chevron-right"} size={15} className="tk-muted" />
                    </button>
                    <IconButton
                      size="sm"
                      icon="x"
                      label={"Remove " + name}
                      onClick={() => onChange(removeChoice(policy, choice.id))}
                    />
                  </div>
                  {problem ? <InlineError>{problem}</InlineError> : null}
                  {expanded ? (
                    <div className="tk-choice-edit">
                      <div className="tk-grid">
                        <Field label="Model">
                          <Select
                            aria-label={"Model for " + name}
                            value={choice.model_id ? (choice.provider_id ?? "") + "|" + choice.model_id : INHERIT}
                            onChange={(value) => {
                              const pickedModel = profile?.models.find((m) => m.provider_id + "|" + m.model_id === value);
                              edit(choice.id, {
                                provider_id: pickedModel?.provider_id || undefined,
                                model_id: pickedModel?.model_id || undefined,
                                effort:
                                  keptEffort(
                                    choice.effort ?? "",
                                    choiceLevels(pickedModel ? { efforts: pickedModel.efforts ?? [], default_effort: pickedModel.default_effort } : null)
                                  ) || undefined,
                              });
                            }}
                            options={[
                              { value: INHERIT, label: "The agent's own model" },
                              ...(profile?.models ?? []).map((m) => ({ value: m.provider_id + "|" + m.model_id, label: m.label })),
                              ...(choice.model_id &&
                              !profile?.models.some((m) => m.model_id === choice.model_id && m.provider_id === (choice.provider_id ?? ""))
                                ? [{ value: (choice.provider_id ?? "") + "|" + choice.model_id, label: choice.model_id }]
                                : []),
                            ]}
                          />
                        </Field>
                        {levels ? (
                          <Field label="Effort">
                            <EffortControl
                              compact
                              label={"Effort for " + name}
                              levels={levels}
                              value={choice.effort ?? ""}
                              onChange={(value) => edit(choice.id, { effort: value || undefined })}
                            />
                          </Field>
                        ) : null}
                        <Field label="Account">
                          <Select
                            aria-label={"Account for " + name}
                            value={account}
                            onChange={(value) => {
                              const picked = profile?.accounts.find((a) => a.device_id + "|" + a.ref === value);
                              edit(choice.id, {
                                /* An account belongs to one laptop. */
                                ...(picked ? { device_id: undefined } : {}),
                                account: picked ? { mode: "pinned", device_id: picked.device_id, ref: picked.ref } : { mode: "auto" },
                              });
                            }}
                            options={[
                              { value: AUTO, label: profile && !profile.auto_account ? "The agent's own account" : "Auto" },
                              ...(profile?.accounts ?? []).map((a) => ({
                                value: a.device_id + "|" + a.ref,
                                label: a.label + (a.paid ? " (each call costs money)" : "") + (a.available ? "" : " (not available)"),
                              })),
                              ...(account !== AUTO && !pinned ? [{ value: account, label: choice.account.ref ?? "Pinned account" }] : []),
                            ]}
                          />
                        </Field>
                        {profile?.kind === "tool" && (laptops.length || choice.device_id) ? (
                          <Field label="Laptop">
                            <Select
                              aria-label={"Laptop for " + name}
                              value={choice.device_id ?? ""}
                              onChange={(value) =>
                                edit(choice.id, value ? { device_id: value, account: { mode: "auto" } } : { device_id: undefined })
                              }
                              options={[
                                { value: "", label: "This laptop" },
                                /* Only tasks of a project look for a laptop. */
                                ...(scope.kind === "project" || choice.device_id === AUTO_LAPTOP
                                  ? [{ value: AUTO_LAPTOP, label: "Auto: the laptop with room" }]
                                  : []),
                                ...laptops.map((l) => ({
                                  value: l.id,
                                  label: l.name + (laptopProblem(profile, l.id) ? " (not available)" : ""),
                                })),
                                ...(choice.device_id && choice.device_id !== AUTO_LAPTOP && !laptops.some((l) => l.id === choice.device_id)
                                  ? [{ value: choice.device_id, label: "Another laptop (offline)" }]
                                  : []),
                              ]}
                            />
                          </Field>
                        ) : null}
                      </div>
                      {policy.mode === "lead_chooses" ? (
                        <Field label="Use it for">
                          <Input
                            placeholder="Small, clear fixes with an existing test"
                            value={choice.use_for}
                            onChange={(event) => edit(choice.id, { use_for: event.target.value })}
                          />
                        </Field>
                      ) : null}
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
      ) : null}

      {profilesError ? (
        <div className="tk-notice">
          <span>Could not load the agents. {profilesError}</span>
          <Button size="sm" onClick={onRetryProfiles}>
            Try again
          </Button>
        </div>
      ) : profiles && !usable.length ? (
        <p className="tk-muted">No agent is allowed for this role yet.</p>
      ) : null}

      {policy.choices.length ? <TryAssignment scope={scope} policy={policy} nameOf={nameOf} /> : null}
    </div>
  );
}

function TryAssignment({
  scope,
  policy,
  nameOf,
}: {
  scope: TaskScope;
  policy: StagePolicy;
  nameOf: (choice: AgentChoice) => string;
}) {
  const [brief, setBrief] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<{ policy: StagePolicy; preview: AssignmentPreview } | null>(null);
  /* An answer for an older version of the policy says nothing about this one. */
  const preview = result && result.policy === policy ? result.preview : null;
  const label = (id: string) => {
    const choice = policy.choices.find((c) => c.id === id);
    return choice ? nameOf(choice) : id;
  };
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      setResult({ policy, preview: await previewAssignment(scope, policy, brief.trim()) });
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <form
      className="tk-try"
      aria-label="Try an example"
      onSubmit={(event) => {
        event.preventDefault();
        if (brief.trim() && !busy) void run();
      }}
    >
      <Field label="Try an example task" hint="Shows who would get it. No agent starts.">
        <Input
          placeholder="Fix the parser when a line ends with a comma"
          value={brief}
          onChange={(event) => setBrief(event.target.value)}
        />
      </Field>
      <Button type="submit" size="sm" loading={busy} disabled={!brief.trim() || busy}>
        See who gets it
      </Button>
      {error ? <InlineError>{error}</InlineError> : null}
      {preview ? (
        <div className="tk-try-result" role="status">
          <p>
            {preview.choice_id ? <b>{label(preview.choice_id)}</b> : <b>No agent fits</b>}
            {preview.reason ? ". " + preview.reason : ""}
            {preview.choice_id && !preview.available ? " It is not available right now." : ""}
          </p>
          {preview.alternatives.length ? (
            <ul className="tk-lines">
              {preview.alternatives.map((a) => (
                <li key={a.choice_id}>
                  {label(a.choice_id)}
                  {a.reason ? ": " + a.reason : ""}
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}
    </form>
  );
}

/* ------------------------------------------------------------------ */
/* Preview and apply                                                   */
/* ------------------------------------------------------------------ */

export function ApplyBoardDialog({
  scope,
  board,
  draft,
  tasks,
  onClose,
  onApplied,
}: {
  scope: TaskScope;
  board: Board;
  draft: BoardDraft;
  tasks: Task[];
  onClose: () => void;
  onApplied: (board: Board) => void;
}) {
  const [raw, setImpact] = useState<Impact | null>(null);
  const impact = useMemo<Impact | null>(
    () =>
      raw && {
        ...withTitles(raw, tasks),
        removed_stages: raw.removed_stages.map((s) => board.stages.find((known) => known.id === s.id) ?? s),
      },
    [raw, tasks, board]
  );
  const [loadError, setLoadError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [migration, setMigration] = useState<BoardMigration["migration"]>("future");
  const [picked, setPicked] = useState<string[]>([]);
  const [mapping, setMapping] = useState<Record<string, string>>({});
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");
  /* Blank lines of the conditions field are not conditions. */
  const clean = useMemo<BoardDraft>(
    () => ({
      ...draft,
      name: draft.name.trim(),
      stages: draft.stages.map((s) => ({
        ...s,
        name: s.name.trim(),
        gates: s.gates.map((g) => g.trim()).filter(Boolean),
      })),
    }),
    [draft]
  );

  useEffect(() => {
    let alive = true;
    previewBoard(scope, board, clean)
      .then((next) => alive && setImpact(next))
      .catch((err) => alive && setLoadError(taskErrorText(err)));
    return () => {
      alive = false;
    };
  }, [scope, board, clean, attempt]);

  const again = () => {
    setImpact(null);
    setLoadError("");
    setError("");
    setAttempt((n) => n + 1);
  };

  /* Tasks that move to the new version need a place when their stage goes. */
  const removed = board.stages.filter((s) => !clean.stages.some((n) => n.id === s.id));
  const moving = migration === "future" ? [] : (impact?.tasks ?? []).filter((t) => migration === "active" || picked.includes(t.id));
  const toMap = removed.filter((s) => moving.some((t) => !t.stage_id || t.stage_id === s.id));
  const ready =
    Boolean(impact) &&
    !impact?.blockers.length &&
    toMap.every((s) => mapping[s.id]) &&
    (migration !== "selected" || picked.length > 0);

  const apply = async () => {
    if (!impact || !ready) return;
    setApplying(true);
    setError("");
    try {
      const next = await applyBoard(scope, board, clean, impact.preview_id, {
        migration,
        ...(migration === "selected" ? { task_ids: picked } : {}),
        ...(toMap.length ? { stage_mapping: Object.fromEntries(toMap.map((s) => [s.id, mapping[s.id] ?? ""])) } : {}),
      });
      onApplied(next);
    } catch (err) {
      setApplying(false);
      if (isStale(err)) again();
      setError(taskErrorText(err));
    }
  };

  const option = (value: BoardMigration["migration"], label: string, hint: string) => (
    <label className="tk-option">
      <Radio name="tk-migration" checked={migration === value} onChange={() => setMigration(value)} />
      <span>
        <b>{label}</b>
        <span>{hint}</span>
      </span>
    </label>
  );

  return (
    <Modal
      title="Apply these board changes?"
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Keep editing
          </Button>
          <Button variant="primary" loading={applying} disabled={!ready || applying} onClick={() => void apply()}>
            Apply changes
          </Button>
        </>
      }
    >
      {loadError ? (
        <div className="tk-impact">
          <InlineError>{loadError}</InlineError>
          <Button size="sm" onClick={again}>
            Try again
          </Button>
        </div>
      ) : !impact ? (
        <p role="status">Checking what this affects…</p>
      ) : (
        <>
          <ImpactList impact={impact} />
          <div className="tk-options" role="radiogroup" aria-label="Which tasks use the new version">
            {option("future", "New tasks only", "Tasks that exist now keep the version they started with.")}
            {impact.tasks.length ? option("active", "All active tasks", "Running steps finish on their current plan first.") : null}
            {impact.tasks.length ? option("selected", "Tasks I pick", "The others keep their version.") : null}
          </div>
          {migration === "selected" ? (
            <ul className="tk-pick" aria-label="Tasks to move">
              {impact.tasks.map((t) => (
                <li key={t.id}>
                  <label>
                    <Checkbox
                      checked={picked.includes(t.id)}
                      onChange={(on) => setPicked((list) => (on ? [...list, t.id] : list.filter((id) => id !== t.id)))}
                    />
                    {t.title}
                  </label>
                </li>
              ))}
            </ul>
          ) : null}
          {toMap.map((s) => (
            <Field key={s.id} label={"Move tasks from " + s.name + " to"}>
              <Select
                aria-label={"New stage for " + s.name}
                placeholder="Choose a stage"
                value={mapping[s.id] ?? ""}
                onChange={(value) => setMapping((m) => ({ ...m, [s.id]: value }))}
                options={clean.stages.map((n) => ({ value: n.id, label: n.name }))}
              />
            </Field>
          ))}
        </>
      )}
      {error ? (
        <p className="tk-error" role="alert">
          <Ic name="circle-alert" size={14} />
          <span>{error}</span>
        </p>
      ) : null}
    </Modal>
  );
}
