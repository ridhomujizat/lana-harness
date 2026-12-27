import { useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { errorMessage } from "../api/client";
import { listChoices } from "../api/orchestration";
import type { OrchestrationSettings, ProfileChoice, StageRole, TaskScope } from "../api/orchestration";
import { Button, Field, Select } from "../ui/gr8r";
import { PolicyEditor, policyOf, withPolicy } from "./board-editor";
import { plainReason, workRole } from "./task-model";
import "../styles/pages/tasks.css";

/* Spec 99 REQ-OR-06, REQ-OR-27 to REQ-OR-30, REQ-OR-35: who leads and checks a
   task, and in a Workbench space also who works at each step, with the model
   and account. A project keeps the second part in its boards. */

export interface TaskAgentsProps {
  scope: TaskScope;
  settings: OrchestrationSettings;
  onChange: (next: Partial<OrchestrationSettings>) => void;
  /* The line that says where a group of settings comes from. */
  source: (key: string) => ReactNode;
}

export function TaskAgents({ scope, settings, onChange, source }: TaskAgentsProps) {
  const [profiles, setProfiles] = useState<ProfileChoice[] | null>(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    listChoices(scope)
      .then((list) => {
        if (!alive) return;
        setProfiles(list);
        setError("");
      })
      .catch((err) => alive && setError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, [scope, attempt]);

  /* Deduplicate unavailability notes across Coordinator and Reviewer so the
     same "not installed" notice appears once in calm text, not twice in red. */
  const unavailableNotes = useMemo(() => {
    if (!profiles) return [];
    const seen = new Set<string>();
    const notes: string[] = [];
    for (const id of [settings.coordinator, settings.reviewer]) {
      if (!id) continue;
      const found = profiles.find((p) => p.profile_id === id);
      if (!found || found.available) continue;
      const text = plainReason(found.reason || found.name + " is not available right now.");
      if (text && !seen.has(text)) {
        seen.add(text);
        notes.push(text);
      }
    }
    return notes;
  }, [profiles, settings.coordinator, settings.reviewer]);

  const retry = () => setAttempt((n) => n + 1);
  const steps = scope.kind === "workbench" ? settings.stages : [];
  const working = steps.flatMap((stage) => {
    const role = workRole(stage);
    return role ? [{ stage, role }] : [];
  });

  return (
    <>
      <section className="tk-section" aria-label="Agents">
        <h3>Agents</h3>
        {error ? (
          <div className="tk-notice" role="alert">
            <span>Could not load the agents. {error}</span>
            <Button size="sm" onClick={retry}>
              Try again
            </Button>
          </div>
        ) : null}
        <div className="tk-grid">
          <AgentField
            label="Coordinator"
            hint="Plans each task and assigns its steps."
            role="lead"
            value={settings.coordinator}
            profiles={profiles}
            onChange={(coordinator) => onChange({ coordinator })}
            source={source("coordinator")}
          />
          <AgentField
            label="Reviewer"
            hint="Checks the result before a task is done."
            role="reviewer"
            value={settings.reviewer}
            profiles={profiles}
            onChange={(reviewer) => onChange({ reviewer })}
            source={source("reviewer")}
          />
        </div>
        {unavailableNotes.map((note) => (
          <p key={note} className="tk-note" role="status">
            {note}. Choose another agent above, or install it to run tasks.
          </p>
        ))}
        {scope.kind === "project" ? (
          <p className="tk-muted">The agents, models and accounts of each stage are in the board settings.</p>
        ) : null}
      </section>

      {working.length ? (
        <section className="tk-section" aria-label="Who works at each step">
          <h3>Who works at each step</h3>
          <p>A change applies to steps that have not started yet.</p>
          {source("stages")}
          {working.map(({ stage, role }) => (
            <section key={stage.id} className="tk-route" aria-label={"Step: " + stage.name}>
              <h4>{stage.name}</h4>
              <PolicyEditor
                scope={scope}
                role={role}
                policy={policyOf(settings, stage.id, role)}
                profiles={profiles}
                /* The notice above already says it, with one button for all. */
                profilesError=""
                onRetryProfiles={retry}
                onChange={(policy) => onChange({ policies: withPolicy(settings, policy).policies })}
              />
            </section>
          ))}
        </section>
      ) : null}
    </>
  );
}

function AgentField({
  label,
  hint,
  role,
  value,
  profiles,
  onChange,
  source,
}: {
  label: string;
  hint: string;
  role: StageRole;
  value: string;
  profiles: ProfileChoice[] | null;
  onChange: (value: string) => void;
  source: ReactNode;
}) {
  const usable = (profiles ?? []).filter((p) => !p.roles.length || p.roles.includes(role));
  const current = profiles?.find((p) => p.profile_id === value);
  /* Only a missing agent ID is flagged on the field itself; unavailability of
     a real tool is shown once calmly below the grid. */
  const missing = profiles && value && !current
    ? "This agent was not found, so another one can do the work. Choose one from the list."
    : undefined;
  return (
    <div>
      <Field label={label} hint={hint} error={missing}>
        <Select
          aria-label={label}
          value={value}
          disabled={!profiles}
          onChange={onChange}
          options={[
            /* The saved agent always shows, also when it cannot be picked. */
            ...(usable.some((p) => p.profile_id === value) ? [] : [{ value, label: current?.name ?? (value || "Not set") }]),
            ...usable.map((p) => ({
              value: p.profile_id,
              label: p.name + (p.available ? "" : " (not available)"),
              group: p.kind === "agent" ? "Lana agents" : "Tools",
            })),
          ]}
        />
      </Field>
      {source}
    </div>
  );
}
