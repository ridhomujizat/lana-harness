import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { ApiError, errorMessage, setCSRF } from "../api/client";
import { ErrorNotice, useAnnounce } from "../ui/ui";
import { Ic } from "../ui/icons";
import { Button, Field, Textarea } from "../ui/gr8r";
import { AgentSetupForm, AGENT_TEMPLATES, TOOL_PERMISSIONS, workingStyle } from "./agent-setup-form";
import { openCreatedAgentRoom } from "./presence";
import {
  getDaemonStartedAt,
  getSetup,
  pollDaemonRestart,
  saveSetup,
} from "../api/setup";
import { CLAUDE_CODE_ID, presetById } from "./router/presets";
import { ProviderLogo } from "./router/provider-logo";
import { planLabel } from "./router/limits";
import { SetupShell, StepHeading, go } from "./setup-shell";
import { AddressLabel, ConnectStep, ModelStep, ROUTER_NOTE, providerFace } from "./setup-models";
import {
  clearDraft,
  FIRST_AGENT_FOLDER,
  isClaudeAddress,
  readDraft,
  readSummary,
  summaryFor,
  writeDraft,
  writeSummary,
} from "./setup-draft";
import type { SetupDraft } from "./setup-draft";
import { AgentAvatar } from "./agent-avatar";

export { SetupShell } from "./setup-shell";
export type { SetupShellProps } from "./setup-shell";

/* Setup wizard (REQ-WEB-032, REQ-WEB-033, REQ-WEB-034), Router onboarding:
   unlock → connect your models → pick a model → name your agent → ready.
   The shell and the progress are shared with the Unlock step in
   views/login.tsx; the model steps live in views/setup-models.tsx. */

/* Returns the boolean `needed` flag of API-WEB-018. Errors are rethrown, not
   turned into `false`: the caller decides whether to show the wizard, a retry,
   or an error. A silent `false` would hide first-run setup when the daemon
   cannot answer. */
export async function setupNeeded(): Promise<boolean> {
  const status = await getSetup();
  return Boolean(status && status.needed);
}

/* The POST /v1/setup body of a draft (API-WEB-021 revision 3). */
function setupBody(draft: SetupDraft) {
  const style = workingStyle(draft.agent);
  const agentMd = style.instructions || "";
  const userMd = draft.persona.userMd;
  return {
    providers: draft.connections.map((connection) => {
      const preset = presetById(connection.id);
      return {
        name: connection.id,
        kind: preset ? preset.kind : "openai_compat",
        apiKey: connection.apiKey,
        baseUrl: connection.baseUrl,
        apiKeyEnv: preset ? preset.keyEnv : "",
      };
    }),
    model: draft.model,
    fallback: draft.fallback,
    backgroundModel: isClaudeAddress(draft.model) ? draft.background : "",
    agent: {
      name: draft.agent.name.trim(),
      ...(draft.agent.displayName.trim() &&
      draft.agent.displayName.trim() !== draft.agent.name.trim()
        ? { display_name: draft.agent.displayName.trim() }
        : {}),
      ...(draft.agent.job.trim() ? { job: draft.agent.job.trim() } : {}),
      template: style.template,
      workspace: draft.agent.workspace.trim(),
      permission: draft.agent.permission,
    },
    ...(agentMd || userMd ? { persona: { agentMd, userMd } } : {}),
  };
}

interface RestartPanelProps {
  phase: string;
  error: unknown;
  onRetry: () => void;
}

function RestartPanel({ phase, error, onRetry }: RestartPanelProps) {
  if (phase === "restarting") {
    return (
      <div
        className="auth-restart"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        <span className="auth-spinner" aria-hidden="true"></span>
        <h1 className="auth-restart-title">Restarting lana…</h1>
        <p className="auth-restart-text">
          Setup is saved. The daemon restarts in place and this page reconnects
          on its own.
        </p>
      </div>
    );
  }
  return (
    <div className="auth-restart" role="alert">
      <span className="auth-restart-ic" aria-hidden="true">
        <Ic name="circle-alert" size={20} />
      </span>
      <h1 className="auth-restart-title">The daemon did not answer</h1>
      <p className="auth-restart-text">{errorMessage(error)}</p>
      <p className="hint">
        If lana is still starting, check again. You can also restart it from the
        terminal.
      </p>
      <Button variant="secondary" onClick={onRetry}>
        Check again
      </Button>
    </div>
  );
}

type SetupPhase = "edit" | "restarting" | "restart-error";

function AgentStep() {
  const announce = useAnnounce();
  const [draft, setDraft] = useState(readDraft);
  const [legacyUser] = useState(() => Boolean(draft.persona.userMd));
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  const [phase, setPhase] = useState<SetupPhase>("edit");
  const [pollError, setPollError] = useState<unknown>(null);
  const [pollKey, setPollKey] = useState(0);
  const [restartStartedAt, setRestartStartedAt] = useState<number | null>(null);

  useEffect(() => {
    if (phase !== "restarting") {
      return undefined;
    }
    let alive = true;
    const controller = new AbortController();
    pollDaemonRestart({
      startedAt: restartStartedAt ?? undefined,
      intervalMs: 1000,
      timeoutMs: 30000,
      signal: controller.signal,
    })
      .then((session) => {
        if (!alive) {
          return;
        }
        if (session && session.csrf) {
          setCSRF(session.csrf);
        }
        announce("The daemon is running again.");
        openCreatedAgentRoom(draft.agent.name.trim());
      })
      .catch((error) => {
        if (!alive) {
          return;
        }
        setPollError(error);
        setPhase("restart-error");
        announce("The daemon did not answer. Try again.");
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [phase, pollKey, restartStartedAt, announce, draft.agent.name]);

  function update(next: SetupDraft) {
    setDraft(writeDraft(next));
    setSaveError(null);
  }

  async function submit() {
    if (saving || phase !== "edit") return;
    setSaving(true);
    setSaveError(null);
    try {
      /* Read the restart baseline before the POST, so the wait only resolves
         for the daemon instance that setup starts. */
      const startedAt = await getDaemonStartedAt();
      setRestartStartedAt(startedAt);
      await saveSetup(setupBody(draft));
      writeSummary(summaryFor(draft));
      clearDraft();
      setSaving(false);
      setPhase("restarting");
      announce("Setup saved. The daemon is restarting.");
    } catch (error) {
      setSaving(false);
      setSaveError(error);
      announce("Setup was not saved. " + errorMessage(error));
    }
  }

  function retryPoll() {
    setPollError(null);
    setPhase("restarting");
    setPollKey((value) => value + 1);
  }

  if (phase === "restarting" || phase === "restart-error") {
    return (
      <SetupShell step="agent">
        <RestartPanel phase={phase} error={pollError} onRetry={retryPoll} />
      </SetupShell>
    );
  }

  return (
    <SetupShell step="agent">
      <StepHeading title="Name your first agent">
        You can add more agents later. Each one keeps its own notes as you work together.
      </StepHeading>
      <AgentSetupForm
        agent={draft.agent}
        defaultFolder={FIRST_AGENT_FOLDER}
        onChange={(agent) => update({ ...draft, agent })}
        busy={saving}
        onSubmit={submit}
        showAdvanced={legacyUser || draft.agent.template === "custom"}
        conflict={saveError instanceof ApiError && saveError.code === "invalid_state"}
        advanced={legacyUser ? (
          <Field label="About you (shared with all agents)">
            <Textarea
              maxLength={2000}
              value={draft.persona.userMd}
              disabled={saving}
              onChange={(event) => update({ ...draft, persona: { userMd: event.target.value } })}
            />
          </Field>
        ) : null}
      >
        {saveError ? (
          <div className="auth-save-error" role="alert">
            <ErrorNotice
              message={errorMessage(saveError)}
              details={saveError instanceof ApiError ? saveError.details : []}
            />
          </div>
        ) : null}

        <div className="auth-actions">
          <Button variant="ghost" disabled={saving} onClick={() => go("model")}>
            Back
          </Button>
          <span className="sp"></span>
          <Button type="submit" variant="primary" loading={saving} disabled={saving}>
            Create agent
          </Button>
        </div>
      </AgentSetupForm>
    </SetupShell>
  );
}

/* The ready summary (mockup 05, Router onboarding): what was connected,
   the models, the agent, and where to change them. */
function ReadyStep() {
  const summary = readSummary() || summaryFor(readDraft());
  const permission = TOOL_PERMISSIONS.find((item) => item.value === summary.permission)?.label || summary.permission;
  const template = AGENT_TEMPLATES.find((item) => item.value === summary.template)?.label || summary.template;
  const agentName = summary.agentName || "default";
  /* The link and the avatar use the ID; the labels show the display name. */
  const agentLabel = summary.agentLabel || agentName;
  const names = (summary.claudeCode ? [CLAUDE_CODE_ID] : []).concat(summary.providers);
  const account = summary.claudeAccount;
  const rows: { icon: string; label: string; value: ReactNode }[] = [
    {
      icon: "server",
      label: "Connected",
      value: names.length ? (
        <span className="setup-logos">
          {names.map((name) => {
            const face = providerFace(name);
            return (
              <span key={name} className="setup-logo-chip">
                <ProviderLogo logo={face.logo} name={face.label} size={16} />
                {face.label}
              </span>
            );
          })}
        </span>
      ) : (
        "Nothing yet"
      ),
    },
    {
      icon: "cpu",
      label: "Main model",
      value: summary.model ? <AddressLabel address={summary.model} /> : "Not set",
    },
  ];
  if (summary.fallback) {
    rows.push({
      icon: "layers",
      label: "Fallback · combo default",
      value: (
        <span className="setup-chain">
          <AddressLabel address={summary.model} />
          <Ic name="arrow-right" size={12} />
          <AddressLabel address={summary.fallback} />
        </span>
      ),
    });
  }
  if (isClaudeAddress(summary.model)) {
    rows.push({
      icon: "clock",
      label: "Background model",
      value: summary.background ? (
        <AddressLabel address={summary.background} />
      ) : (
        "Skipped until you connect an API key"
      ),
    });
  }
  if (summary.claudeCode) {
    rows.push({
      icon: "user",
      label: "Claude Code account",
      value: ["Signed in", account && account.email, account && account.plan ? planLabel(account.plan) : ""]
        .filter(Boolean)
        .join(" · "),
    });
  }
  rows.push(
    { icon: "bot", label: "Agent", value: agentLabel + " · " + template },
    { icon: "shield-check", label: "Tool permission", value: permission },
    { icon: "folder", label: "Working folder", value: summary.workspace || FIRST_AGENT_FOLDER }
  );

  return (
    <SetupShell step="ready">
      <span className="ready-badge">
        <Ic name="circle-check" size={22} />
      </span>
      <h1>lana is ready</h1>
      <p className="sub">
        Tell {agentLabel} what you’re working on. Give feedback as you go so it can remember what works for you.
      </p>

      <div className="panel">
        {rows.map((row) => (
          <div key={row.label} className="ready-row">
            <span className="ready-ic">
              <Ic name={row.icon} size={14} />
            </span>
            <div className="grow">
              <div className="ready-t">{row.label}</div>
              <div className="faint ready-s">{row.value}</div>
            </div>
            <span className="ready-ok">
              <Ic name="check" size={15} />
            </span>
          </div>
        ))}
      </div>

      <Button variant="primary" size="lg" block as="a" href={"#/chats/" + encodeURIComponent(agentName)}>
        Chat with {agentLabel}
      </Button>
      <p className="hint setup-ready-note">{ROUTER_NOTE}</p>
      <div className="setup-ready-links">
        <a className="link" href="#/router/providers">
          Open Router
        </a>
        <a className="link setup-agent-link" href={"#/agents/" + encodeURIComponent(agentName)}>
          <AgentAvatar name={agentName} size="sm" aria-hidden="true" />
          Open agent {agentLabel}
        </a>
      </div>
    </SetupShell>
  );
}

export interface SetupWizardProps {
  step?: string;
}

export function SetupWizard({ step }: SetupWizardProps) {
  switch (step) {
    case "model":
      return <ModelStep />;
    case "agent":
    case "persona": // Old setup bookmarks open the combined form.
      return <AgentStep />;
    case "ready":
      return <ReadyStep />;
    case "connect":
    case "provider":
    default:
      return <ConnectStep />;
  }
}
