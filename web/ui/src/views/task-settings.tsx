import { ProofField } from "./task-proof";
import { useEffect, useState } from "react";
import { errorMessage } from "../api/client";
import { getOrchestrationSettings, getProfileMarkdown, isStale, patchOrchestrationSettings } from "../api/orchestration";
import type { OrchestrationProfile, OrchestrationSettings, SettingsPatch, TaskScope } from "../api/orchestration";
import { Button, ErrorState, Field, Input, Radio, Skeleton, Textarea, Toggle } from "../ui/gr8r";
import { TaskAgents } from "./task-agents";
import { InlineError } from "./task-parts";
import { setScopeProfiles } from "./task-profiles";
import { StageDoneWhen } from "./stage-done-when";
import { taskErrorText } from "./task-feed";
import { AUTONOMY_OPTIONS, QUESTION_OPTIONS } from "./task-new";
import { TaskTriggers } from "./task-triggers";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-09, REQ-OR-15, REQ-OR-17, REQ-OR-19: the advanced settings of
   one project or Workbench space, with where each group comes from. */

interface LimitField {
  key: string;
  label: string;
  hint?: string;
  /* The server ignores an empty or zero value here, so the field needs one. */
  required?: boolean;
  /* Sent as a share from 0 to 1, shown in percent. */
  percent?: boolean;
  /* Stored in seconds, shown in hours. */
  hours?: boolean;
}

const LIMITS: LimitField[] = [
  {
    key: "max_scope_concurrent",
    label: "Agents at the same time",
    hint: "Running work never stops because of a lower limit.",
    required: true,
  },
  { key: "max_device_concurrent", label: "Agents at the same time on this laptop", hint: "For all work together.", required: true },
  { key: "cpu_high_watermark", label: "Hold new work above this CPU load (%)", required: true, percent: true },
  { key: "cpu_low_watermark", label: "Start again below this CPU load (%)", required: true, percent: true },
  { key: "min_avail_ram_mb", label: "Hold new work below this free memory (MB)", required: true },
  { key: "resume_avail_ram_mb", label: "Start again above this free memory (MB)", required: true },
  { key: "default_retry_limit", label: "Retries for a failed step", required: true },
  { key: "max_handoffs", label: "Handovers to another agent", required: true },
  { key: "progress_window", label: "Repeated tool rounds before warning", required: true, hint: "Default 15. For isolated project work, Lana checks for changes before asking the lead at twice this count or restarting at three times the count without a lead." },
  { key: "max_runtime_seconds", label: "Longest run of one step (hours)", hint: "Lana stops a longer run and keeps its files. Empty means no limit.", hours: true },
  { key: "max_tokens", label: "Token limit for one task" },
  { key: "max_cost_usd", label: "Cost limit for one task (USD)" },
];

const GIT: { key: string; label: string; hint?: string }[] = [
  { key: "isolate_worktrees", label: "Give each agent its own worktree", hint: "Agents then never write in the same files." },
  { key: "auto_commit", label: "Commit verified changes" },
  { key: "auto_push", label: "Push the result", hint: "To a new branch of its own, never to your branch. Auto asks you first, Full auto does not." },
  { key: "create_pr", label: "Open a pull request", hint: "Pushes the result too. On GitHub, with your own gh sign-in." },
  { key: "cleanup_worktrees", label: "Remove finished worktrees", hint: "Only clean worktrees a task made and that are merged." },
];

/* What happens to a finished result (GitPolicy.deliver). "always" is the older
   direct_integrate switch, which also counts for a repository with a remote. */
const DELIVER: { value: string; label: string; hint: string }[] = [
  { value: "", label: "Automatic", hint: "Adds it to your files. Asks first when the repository has a remote, or when tasks ask first. With push on, a repository with a remote gets the new branch instead." },
  { value: "always", label: "Always add it", hint: "Also in a repository with a remote." },
  { value: "ask", label: "Ask me first", hint: "Every result waits for you." },
  { value: "keep", label: "Keep it apart", hint: "The result stays outside your files until you use it." },
];

const SOURCE: Record<string, string> = {
  default: "Default values.",
  device_default: "Default values for this laptop.",
  ui: "Set here.",
  chat: "Set in a chat.",
  markdown: "Set in a Markdown profile.",
};

function changed(before: Record<string, unknown>, after: Record<string, unknown>): boolean {
  return Object.keys({ ...before, ...after }).some((key) => (before[key] ?? null) !== (after[key] ?? null));
}

/* Only a group the owner changed goes out, so the others keep their source.
   A group goes out whole, because the server replaces it whole. */
export function settingsPatch(before: OrchestrationSettings, after: OrchestrationSettings): SettingsPatch {
  const patch: SettingsPatch = {};
  if (JSON.stringify(before.evidence_requests) !== JSON.stringify(after.evidence_requests)) {
    patch.evidence_requests = after.evidence_requests ?? [];
  }
  if (before.autonomy !== after.autonomy) patch.autonomy = after.autonomy;
  if (before.questions !== after.questions) patch.questions = after.questions;
  if (after.coordinator && before.coordinator !== after.coordinator) patch.coordinator = after.coordinator;
  if (after.reviewer && before.reviewer !== after.reviewer) patch.reviewer = after.reviewer;
  if (JSON.stringify(before.policies) !== JSON.stringify(after.policies)) {
    patch.routing = { stages: after.stages, policies: after.policies };
  }
  if (changed(before.limits, after.limits) || before.hard_budget !== after.hard_budget) {
    patch.limits = { ...before.limits, ...after.limits, hard_budget: after.hard_budget };
  }
  if (changed(before.git, after.git)) patch.git = { ...before.git, ...after.git };
  if (JSON.stringify(before.done_when ?? []) !== JSON.stringify(after.done_when ?? [])) patch.done_when = after.done_when ?? [];
  return patch;
}

export function TaskSettings({ scope, onBack }: { scope: TaskScope; onBack: () => void }) {
  const [saved, setSaved] = useState<OrchestrationSettings | null>(null);
  const [draft, setDraft] = useState<OrchestrationSettings | null>(null);
  const [loadError, setLoadError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [conflict, setConflict] = useState(false);

  useEffect(() => {
    let alive = true;
    getOrchestrationSettings(scope)
      .then((next) => {
        if (!alive) return;
        setScopeProfiles(scope, next.profiles);
        setSaved(next);
        setDraft(next);
        setLoadError("");
        setConflict(false);
        setError("");
      })
      .catch((err) => alive && setLoadError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, [scope, attempt]);

  if (!saved || !draft) {
    return (
      <div className="tk-settings">
        <div className="tk-settings-body">
          <BackHead onBack={onBack} />
          {loadError ? (
            <ErrorState
              size="sm"
              title="Could not load the task settings"
              text={loadError}
              action={
                <Button
                  size="sm"
                  onClick={() => {
                    setLoadError("");
                    setAttempt((n) => n + 1);
                  }}
                >
                  Try again
                </Button>
              }
            />
          ) : (
            <div role="status">
              <span className="sr">Loading task settings…</span>
              <Skeleton width="100%" height={120} radius={10} />
            </div>
          )}
        </div>
      </div>
    );
  }

  const patch = settingsPatch(saved, draft);
  const dirty = Object.keys(patch).length > 0;
  const limitValue = (field: LimitField) =>
    field.key === "progress_window" && draft.limits[field.key] === undefined ? 15 : draft.limits[field.key];
  const missing = (field: LimitField) => Boolean(field.required) && !limitValue(field);
  const incomplete = Boolean(patch.limits) && LIMITS.some(missing);
  /* Projects no longer limit tokens. A limit from before can only be cleared. */
  const project = scope.kind === "project";
  const oldTokens = project ? Number(draft.limits.max_tokens) || 0 : 0;
  const change = (next: Partial<OrchestrationSettings>) => {
    setDraft({ ...draft, ...next });
    setNote("");
  };
  const source = (key: string) => {
    const from = saved.sources[key];
    return from ? <p className="tk-muted">{SOURCE[from] ?? "From " + from}</p> : null;
  };

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      const next = await patchOrchestrationSettings(scope, saved.revision, patch);
      setScopeProfiles(scope, next.profiles);
      setSaved(next);
      setDraft(next);
      setNote("Saved. New work uses these settings.");
    } catch (err) {
      if (isStale(err)) setConflict(true);
      setError(
        isStale(err)
          ? "These settings were changed somewhere else, so nothing was saved. Load the latest version and make your change again."
          : taskErrorText(err)
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="tk-settings">
      <div className="tk-settings-body">
        <BackHead onBack={onBack} />
        <section className="tk-section" aria-label="Approval">
          <h3>Approval</h3>
          <div className="tk-options" role="radiogroup" aria-label="Approval">
            {AUTONOMY_OPTIONS.map((option) => (
              <label key={option.value} className="tk-option">
                <Radio
                  name="tk-autonomy"
                  checked={draft.autonomy === option.value}
                  onChange={() => change({ autonomy: option.value })}
                />
                <span>
                  <b>{option.label}</b>
                  <span>{option.hint}</span>
                </span>
              </label>
            ))}
          </div>
          {source("autonomy")}
        </section>

        <section className="tk-section" aria-label="Questions of workers">
          <h3>Who answers questions of workers</h3>
          <div className="tk-options" role="radiogroup" aria-label="Who answers questions of workers">
            {QUESTION_OPTIONS.map((option) => (
              <label key={option.value} className="tk-option">
                <Radio
                  name="tk-questions"
                  checked={draft.questions === option.value}
                  onChange={() => change({ questions: option.value })}
                />
                <span>
                  <b>{option.label}</b>
                  <span>{option.hint}</span>
                </span>
              </label>
            ))}
          </div>
          {source("questions")}
        </section>

        <ProofField defaults="Task" value={draft.evidence_requests} onChange={(evidence_requests) => change({ evidence_requests })} />
        <TaskAgents scope={scope} settings={draft} onChange={change} source={source} />
        {scope.kind === "workbench" ? <StageDoneWhen items={draft.done_when ?? []} onChange={(done_when) => change({ done_when })} /> : null}

        <section className="tk-section" aria-label="Limits">
          <h3>Limits</h3>
          {source("limits")}
          <div className="tk-grid">
            {LIMITS.filter((field) => project ? field.key !== "max_tokens" : field.key !== "progress_window").map((field) => {
              const value = limitValue(field);
              /* A typed 0 stays visible, or "0.5" could not be typed. */
              const shown =
                value == null ? "" : field.percent ? Math.round(value * 1000) / 10 : field.hours ? Math.round((value / 3600) * 100) / 100 : value;
              return (
                <Field
                  key={field.key}
                  label={field.label}
                  hint={field.hint}
                  error={missing(field) ? "Enter a number above 0." : undefined}
                >
                  <Input
                    type="number"
                    min={0}
                    step="any"
                    inputMode="decimal"
                    placeholder={field.required ? undefined : "No limit"}
                    value={shown}
                    onChange={(event) => {
                      const text = event.target.value;
                      const number = Number(text);
                      if (!Number.isFinite(number) || number < 0) return;
                      /* Only cost and load may have decimals on the server. */
                      const next = field.percent
                        ? number / 100
                        : field.hours
                          ? Math.round(number * 3600)
                          : field.key === "max_cost_usd"
                            ? number
                            : Math.round(number);
                      change({ limits: { ...draft.limits, [field.key]: text === "" ? null : next } });
                    }}
                  />
                </Field>
              );
            })}
          </div>
          {oldTokens > 0 ? (
            <div className="tk-old-limit">
              <span>
                <b>Token limit for one task: {oldTokens.toLocaleString("en-US")}</b>
                <span>An older setting that still stops tasks. New projects have no token limit.</span>
              </span>
              <Button size="sm" onClick={() => change({ limits: { ...draft.limits, max_tokens: null } })}>
                Clear limit
              </Button>
            </div>
          ) : null}
          <label className="tk-switch">
            <span>
              <b>Strict cost limit</b>
              <span>Also stops a task when an agent does not report its cost.</span>
            </span>
            <Toggle checked={draft.hard_budget} onChange={(on) => change({ hard_budget: on })} />
          </label>
        </section>

        <section className="tk-section" aria-label="Git">
          <h3>Git</h3>
          <p className="tk-muted">Lana commits a result on this laptop only. A switch below allows more.</p>
          {source("git")}
          <div className="tk-options" role="radiogroup" aria-label="When a task is done">
            <b className="tk-options-title">When a task is done</b>
            {DELIVER.map((option) => (
              <label key={option.value} className="tk-option">
                <Radio
                  name="tk-deliver"
                  checked={(draft.git.direct_integrate === true ? "always" : String(draft.git.deliver ?? "")) === option.value}
                  onChange={() =>
                    change({
                      git: { ...draft.git, direct_integrate: option.value === "always", deliver: option.value === "always" ? "" : option.value },
                    })
                  }
                />
                <span>
                  <b>{option.label}</b>
                  <span>{option.hint}</span>
                </span>
              </label>
            ))}
          </div>
          {GIT.map(({ key, label, hint }) => (
            <label key={key} className="tk-switch">
              <span>
                <b>{label}</b>
                {hint ? <span>{hint}</span> : null}
              </span>
              <Toggle checked={draft.git[key] === true} onChange={(on) => change({ git: { ...draft.git, [key]: on } })} />
            </label>
          ))}
          <Field label="Target branch">
            <Input
              placeholder="The branch the work started from"
              value={String(draft.git.target_branch ?? "")}
              onChange={(event) => change({ git: { ...draft.git, target_branch: event.target.value } })}
            />
          </Field>
        </section>

        <TaskTriggers scope={scope} />

        <section className="tk-section" aria-label="Agent profiles">
          <h3>Agent profiles</h3>
          <p className="tk-muted">A profile is a Markdown file with the model, skills and limits of one agent. Each one is saved on its own.</p>
          {[...saved.profiles, null].map((profile) => (
            <ProfileEditor
              key={profile?.id ?? "new"}
              scope={scope}
              profile={profile}
              revision={saved.revision}
              onSaved={(next) => {
                setScopeProfiles(scope, next.profiles);
                setSaved(next);
                /* Unsaved changes above stay as they are. */
                setDraft((d) => (d ? { ...d, revision: next.revision, profiles: next.profiles, sources: next.sources } : next));
              }}
            />
          ))}
        </section>

        {error ? <InlineError>{error}</InlineError> : null}
      </div>

      <div className="tk-savebar">
        <span className="tk-muted" role="status">
          {note || (dirty ? "You have unsaved changes." : "")}
        </span>
        {conflict ? (
          <Button size="sm" onClick={() => setAttempt((n) => n + 1)}>
            Load latest
          </Button>
        ) : null}
        <Button size="sm" variant="ghost" disabled={!dirty || saving} onClick={() => setDraft(saved)}>
          Discard
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          disabled={!dirty || incomplete || saving || conflict}
          onClick={() => void save()}
        >
          Save settings
        </Button>
      </div>
    </div>
  );
}

/* It names its own ID: without one the server takes the ID of the executor,
   and that would replace the built-in profile. */
const NEW_PROFILE = "---\nid: my-agent\nname: My agent\nexecutor: claude-code\n---\n\n";

/* The text loads when the owner opens the profile. */
function ProfileEditor({
  scope,
  profile,
  revision,
  onSaved,
}: {
  scope: TaskScope;
  profile: OrchestrationProfile | null;
  revision: number;
  onSaved: (settings: OrchestrationSettings) => void;
}) {
  const blank = profile ? null : NEW_PROFILE;
  const [stored, setStored] = useState<string | null>(blank);
  const [text, setText] = useState(blank ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const run = async (work: () => Promise<void>) => {
    setBusy(true);
    setError("");
    try {
      await work();
    } catch (err) {
      setError(
        isStale(err)
          ? "The settings were changed somewhere else, so this profile was not saved. Copy your text, then open the task settings again."
          : taskErrorText(err)
      );
    } finally {
      setBusy(false);
    }
  };
  const load = () =>
    run(async () => {
      const markdown = await getProfileMarkdown(scope, profile?.id ?? "");
      setStored(markdown);
      setText(markdown);
    });
  const save = () =>
    run(async () => {
      const next = await patchOrchestrationSettings(scope, revision, { markdown_profile: text });
      setStored(blank ?? text);
      if (blank !== null) setText(blank);
      onSaved(next);
    });

  return (
    <details
      className="tk-advanced"
      onToggle={(event) => {
        if (event.currentTarget.open && stored === null && !busy) void load();
      }}
    >
      <summary>{profile ? profile.name : "Add a profile"}</summary>
      <div className="tk-form">
        {stored === null ? (
          busy ? (
            <p role="status">Loading the profile…</p>
          ) : null
        ) : (
          <Textarea
            rows={12}
            className="tk-mono"
            aria-label={profile ? "Markdown of " + profile.name : "Markdown of the new profile"}
            value={text}
            onChange={(event) => setText(event.target.value)}
          />
        )}
        {error ? <InlineError>{error}</InlineError> : null}
        <div className="tk-node-acts">
          {stored === null ? (
            error ? (
              <Button size="sm" onClick={() => void load()}>
                Try again
              </Button>
            ) : null
          ) : (
            <Button size="sm" loading={busy} disabled={busy || !text.trim() || text === stored} onClick={() => void save()}>
              Save profile
            </Button>
          )}
        </div>
      </div>
    </details>
  );
}

function BackHead({ onBack }: { onBack: () => void }) {
  return (
    <header className="tk-page-head">
      <Button size="sm" variant="ghost" icon="arrow-left" onClick={onBack}>
        Tasks
      </Button>
      <h2>Task settings</h2>
    </header>
  );
}
