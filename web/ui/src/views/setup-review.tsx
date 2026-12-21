import { useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { ApiError, errorMessage, setCSRF } from "../api/client";
import {
  getDaemonStartedAt,
  getSetup,
  pollDaemonRestart,
  saveSetup,
} from "../api/setup";
import type { SetupModel } from "../api/setup";
import { ErrorNotice, useAnnounce } from "../ui/ui";
import { Ic } from "../ui/icons";
import { Badge, Button, Field, Input, Select } from "../ui/gr8r";
import type { SelectOption } from "../ui/gr8r";
import { AgentFolder } from "./agent-folder";
import {
  AGENT_ID_HINT,
  AGENT_ID_RULE,
  MAX_DISPLAY_NAME,
  availableAgentId,
} from "./agent-label";
import { TOOL_PERMISSIONS, workingStyle } from "./agent-setup-form";
import { ModelPicker as ModelSelect } from "./model-picker";
import type { ModelOption } from "./model-picker";
import { planLabel } from "./router/limits";
import { CLAUDE_CODE_ID, presetById } from "./router/presets";
import { SetupShell, StepHeading, go } from "./setup-shell";
import { UnreachableCard } from "./unreachable";
import { BACKGROUND_NOTE, modelOptions, providerFace } from "./setup-models";
import {
  CLAUDE_CODE_DEFAULT,
  CLAUDE_CODE_MODELS,
  FIRST_AGENT_FOLDER,
  addressModel,
  addressProvider,
  availableProviders,
  clearDraft,
  defaultModelFor,
  isClaudeAddress,
  presetModels,
  readDraft,
  reconcileModels,
  summaryFor,
  validAddress,
  writeDraft,
  writeSummary,
} from "./setup-draft";
import type { SetupDraft } from "./setup-draft";

/* The review step of the shortened setup flow (step 3 of 3): one page that
   sums up the assistant, the service, the model, and the permission default
   before the first chat. Everything here can be changed later in Settings.
   The old model, agent, and persona steps redirect to this view. */

const ASSISTANT_ROLE = "general assistant";
const CUSTOM_PREFIX = "custom:";
const NO_FALLBACK = "";

/* The friendly names of the built-in recommendations, so a missing
   recommendation still names the model when the catalog leaves it out. */
const DEFAULT_MODEL_LABELS: Record<string, string> = {
  "openai/gpt-5-mini": "GPT-5 mini",
  "anthropic/claude-sonnet-5-5": "Claude Sonnet 5.5",
  "deepseek/deepseek-flash": "DeepSeek Flash",
  "openrouter/openai/gpt-5-mini": "GPT-5 mini",
  "claude-code/sonnet": "Sonnet",
  "claude-code/opus": "Opus",
  "claude-code/haiku": "Haiku",
};

interface Catalog {
  models: Record<string, SetupModel[]> | null;
  claude: SetupModel[];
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
  /* The daemon did not answer after the restart: the shared unreachable card
     (2B). The poll error itself is not shown to the owner. */
  void error;
  return <UnreachableCard onRetry={onRetry} />;
}

type SetupPhase = "edit" | "restarting" | "restart-error";

/* The daemon restarted, so the live streams opened before it are gone. Load
   the new chat from scratch instead of a hash-only navigation. */
function reloadIntoChat(name: string): void {
  const base = window.location.href.split("#")[0];
  window.location.assign(base + "#/chats/" + encodeURIComponent(name));
  window.location.reload();
}

function assistantDisplayName(agent: SetupDraft["agent"]): string {
  const display = agent.displayName.trim();
  const name = agent.name.trim();
  if (
    !display ||
    display === name ||
    (name === "default" && display.toLowerCase() === "lana") ||
    (name === "default" && display.toLowerCase() === "default")
  ) {
    return "lana";
  }
  return display;
}

function primaryProvider(draft: SetupDraft): string {
  const modelProvider = addressProvider(draft.model);
  const available = availableProviders(draft);
  if (modelProvider && available.includes(modelProvider)) {
    return modelProvider;
  }
  if (draft.claudeCode) {
    return CLAUDE_CODE_ID;
  }
  const first = draft.connections[0];
  return first ? first.id : "";
}

function recommendedAddress(provider: string): string {
  if (!provider) {
    return "";
  }
  if (provider === CLAUDE_CODE_ID) {
    return CLAUDE_CODE_DEFAULT;
  }
  const preset = presetById(provider);
  return preset ? preset.id + "/" + defaultModelFor(preset) : "";
}

function serviceValue(draft: SetupDraft, provider: string): string {
  if (!provider) {
    return "Not connected";
  }
  const label = providerFace(provider).label;
  if (provider === CLAUDE_CODE_ID) {
    const plan = planLabel(draft.claudeAccount ? draft.claudeAccount.plan : "");
    return label + " · " + (plan || "Claude plan");
  }
  return label + " · API key";
}

function knownModels(provider: string, catalog: Catalog): SetupModel[] {
  if (provider === CLAUDE_CODE_ID) {
    return catalog.claude.length > 0 ? catalog.claude : CLAUDE_CODE_MODELS;
  }
  const preset = presetById(provider);
  return preset ? presetModels(preset, catalog.models) : [];
}

function modelLabel(
  address: string,
  options: ModelOption[],
  catalog: Catalog
): string {
  if (!address) {
    return "";
  }
  const option = options.find((item) => item.value === address);
  if (option) {
    return option.label;
  }
  const model = addressModel(address);
  const known = knownModels(addressProvider(address), catalog).find(
    (item) => item.id === model
  );
  if (known && known.name) {
    return known.name;
  }
  const claudeModel = CLAUDE_CODE_MODELS.find((item) => item.id === model);
  return (
    (claudeModel && claudeModel.name) || DEFAULT_MODEL_LABELS[address] || model
  );
}

function missingModelText(label: string): string {
  return label
    ? label + " isn't offered by this account. Pick a model to use."
    : "Pick a model to use.";
}

function permissionCopy(permission: string): { value: string; sub: string } {
  if (permission === "trust") {
    return {
      value: "Run tools without asking",
      sub: "Lana runs tools without asking first.",
    };
  }
  if (permission === "never") {
    return {
      value: "Block risky tools",
      sub: "Lana won't run tools that change files or systems.",
    };
  }
  const option = TOOL_PERMISSIONS.find((item) => item.value === permission);
  return {
    value: option && permission === "ask" ? "Asks you first" : option ? option.label : "Asks you first",
    sub: "Before it changes files, runs commands, or sends messages for you.",
  };
}

/* The picker value of an address: the option itself, else the provider's
   "Other model ID…" entry. */
function pickerValue(address: string, options: SelectOption[]): string {
  if (!address) {
    return "";
  }
  if (options.some((option) => option.value === address)) {
    return address;
  }
  const provider = addressProvider(address);
  return provider ? CUSTOM_PREFIX + provider : "";
}

interface ReviewModelPickerProps {
  id: string;
  label: string;
  hint: ReactNode;
  value: string;
  options: ModelOption[];
  placeholder: string;
  error?: string;
  onChange: (address: string) => void;
}

/* A searchable, grouped model picker with a model ID field for "Other model
   ID…", reused from the old model step for the advanced choices. */
function ReviewModelPicker({
  id,
  label,
  hint,
  value,
  options,
  placeholder,
  error,
  onChange,
}: ReviewModelPickerProps) {
  const selected = pickerValue(value, options);
  const custom = selected.startsWith(CUSTOM_PREFIX);
  const provider = custom ? selected.slice(CUSTOM_PREFIX.length) : "";
  return (
    <div className="auth-group">
      <Field
        label={label}
        htmlFor={id}
        hint={custom ? undefined : hint}
        error={custom ? undefined : error}
      >
        <ModelSelect
          id={id}
          options={options}
          value={selected}
          placeholder={placeholder}
          onChange={(next) =>
            onChange(
              next.startsWith(CUSTOM_PREFIX)
                ? next.slice(CUSTOM_PREFIX.length) + "/"
                : next
            )
          }
        />
      </Field>
      {custom ? (
        <Field
          label={"Model ID on " + providerFace(provider).label}
          htmlFor={id + "-custom"}
          hint={hint}
          error={error}
        >
          <Input
            id={id + "-custom"}
            spellCheck={false}
            autoComplete="off"
            value={addressModel(value)}
            onChange={(event) =>
              onChange(provider + "/" + event.target.value)
            }
          />
        </Field>
      ) : null}
    </div>
  );
}

interface MainModelPickerProps {
  id: string;
  value: string;
  options: ModelOption[];
  placeholder: string;
  className?: string;
  required?: boolean;
  onChange: (address: string, custom: boolean) => void;
}

/* The main model picker in the Review row: a bare picker with the same
   "Other model ID…" custom-ID field the old model step uses. */
function MainModelPicker({
  id,
  value,
  options,
  placeholder,
  className,
  required,
  onChange,
}: MainModelPickerProps) {
  const selected = pickerValue(value, options);
  const custom = selected.startsWith(CUSTOM_PREFIX);
  const provider = custom ? selected.slice(CUSTOM_PREFIX.length) : "";
  return (
    <div className="auth-group">
      <ModelSelect
        id={id}
        aria-label="Model"
        aria-required={required || undefined}
        className={className}
        options={options}
        value={selected}
        placeholder={placeholder}
        onChange={(next) => {
          const isCustom = next.startsWith(CUSTOM_PREFIX);
          onChange(
            isCustom ? next.slice(CUSTOM_PREFIX.length) + "/" : next,
            isCustom
          );
        }}
      />
      {custom ? (
        <Field
          label={"Model ID on " + providerFace(provider).label}
          htmlFor={id + "-custom"}
        >
          <Input
            id={id + "-custom"}
            spellCheck={false}
            autoComplete="off"
            value={addressModel(value)}
            onChange={(event) =>
              onChange(provider + "/" + event.target.value, true)
            }
          />
        </Field>
      ) : null}
    </div>
  );
}

interface ReviewRowProps {
  icon: string;
  label: string;
  badge?: ReactNode;
  value?: ReactNode;
  sub?: ReactNode;
  action?: ReactNode;
  children?: ReactNode;
}

function ReviewRow({
  icon,
  label,
  badge,
  value,
  sub,
  action,
  children,
}: ReviewRowProps) {
  return (
    <div className="review-row">
      <span className="review-ic" aria-hidden="true">
        <Ic name={icon} size={16} />
      </span>
      <div className="review-main">
        <div className="review-label-row">
          <span className="review-label">{label}</span>
          {badge}
        </div>
        {value ? <div className="review-value">{value}</div> : null}
        {sub ? <div className="review-sub">{sub}</div> : null}
        {children}
      </div>
      {action ? <div className="review-action">{action}</div> : null}
    </div>
  );
}

function ChangeLink({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className="link review-link" onClick={onClick}>
      Change
    </button>
  );
}

export function ReviewStep() {
  const announce = useAnnounce();
  const [draft, setDraft] = useState<SetupDraft>(() => {
    const current = readDraft();
    return writeDraft({ ...current, ...reconcileModels(current) });
  });
  const [catalog, setCatalog] = useState<Catalog>({ models: null, claude: [] });
  const [renaming, setRenaming] = useState(false);
  const [nameDraft, setNameDraft] = useState(() =>
    assistantDisplayName(readDraft().agent)
  );
  const [nameError, setNameError] = useState("");
  const [idTouched, setIdTouched] = useState(() => {
    const current = readDraft();
    return (
      current.agent.name !== "default" &&
      current.agent.name !== availableAgentId(current.agent.displayName, [])
    );
  });
  const [idError, setIdError] = useState("");
  const [modelOpen, setModelOpen] = useState(false);
  const [permissionOpen, setPermissionOpen] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const [tried, setTried] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  const [phase, setPhase] = useState<SetupPhase>("edit");
  const [pollError, setPollError] = useState<unknown>(null);
  const [pollKey, setPollKey] = useState(0);
  const [restartStartedAt, setRestartStartedAt] = useState<number | null>(null);

  useEffect(() => {
    let alive = true;
    getSetup()
      .then((status) => {
        if (alive && status) {
          setCatalog({
            models: status.models || null,
            claude: Array.isArray(status.claude_code_models)
              ? status.claude_code_models
              : [],
          });
        }
      })
      .catch(() => {
        /* The picker falls back to the built-in lists. */
      });
    return () => {
      alive = false;
    };
  }, []);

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
        reloadIntoChat(draft.agent.name.trim());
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

  const provider = primaryProvider(draft);
  const service = providerFace(provider);
  const options = useMemo(
    () => modelOptions(draft, catalog, () => true),
    [draft, catalog]
  );
  const providerHasModels = Boolean(provider) && knownModels(provider, catalog).length > 0;
  const recommended = recommendedAddress(provider);
  const recommendedLabel =
    modelLabel(recommended, options, catalog) || recommended;
  const recommendedListed = Boolean(recommended) && options.some(
    (option) => option.value === recommended
  );
  /* A provider with no model list still recommends its preset default. */
  const recommendedOffered =
    Boolean(recommended) && (recommendedListed || !providerHasModels);
  const listedModel =
    Boolean(draft.model) && options.some((option) => option.value === draft.model);
  const customModel =
    validAddress(draft.model) &&
    !listedModel &&
    draft.model !== recommended &&
    addressProvider(draft.model) === provider;
  const selectedOffered = listedModel || customModel;
  const modelChosen = selectedOffered
    ? draft.model
    : recommendedOffered
      ? recommended
      : "";
  const missingModel = !modelChosen;
  const customPending =
    Boolean(provider) &&
    draft.model.startsWith(provider + "/") &&
    draft.model !== recommended &&
    !listedModel;

  function saveDraft(next: SetupDraft) {
    setDraft(writeDraft(next));
    setSaveError(null);
  }

  function updateAgent(patch: Partial<SetupDraft["agent"]>) {
    saveDraft({ ...draft, agent: { ...draft.agent, ...patch } });
  }

  function updateModel(
    patch: Partial<Pick<SetupDraft, "model" | "fallback" | "background">>
  ) {
    const merged = { ...draft, ...patch };
    saveDraft({ ...merged, ...reconcileModels(merged) });
  }

  function chooseModel(address: string, custom: boolean) {
    updateModel({ model: address });
    setModelOpen(custom);
  }

  function startRename() {
    setNameDraft(assistantDisplayName(draft.agent));
    setNameError("");
    setRenaming(true);
  }

  function commitRename() {
    const trimmed = nameDraft.trim();
    if (!trimmed) {
      setNameError("Enter a name for this agent.");
      return;
    }
    if (Array.from(trimmed).length > MAX_DISPLAY_NAME) {
      setNameError("Use up to " + MAX_DISPLAY_NAME + " characters.");
      return;
    }
    const next = { ...draft.agent, displayName: trimmed };
    if (!idTouched) {
      next.name = availableAgentId(trimmed, []);
    }
    setRenaming(false);
    setNameError("");
    updateAgent(next);
    announce("Assistant renamed to " + trimmed + ".");
  }

  function changeId(value: string) {
    setIdTouched(true);
    setIdError("");
    updateAgent({ name: value });
  }

  const permission = permissionCopy(draft.agent.permission);
  const assistantName = assistantDisplayName(draft.agent);
  const mainProvider = addressProvider(modelChosen);
  const fallbackOptions = useMemo(
    () =>
      [{ value: NO_FALLBACK, label: "No fallback" } as ModelOption].concat(
        modelOptions(draft, catalog, (entry) => entry !== mainProvider)
      ),
    [draft, catalog, mainProvider]
  );
  const backgroundOptions = useMemo(
    () => modelOptions(draft, catalog, (entry) => entry !== CLAUDE_CODE_ID),
    [draft, catalog]
  );
  const claudeMain = isClaudeAddress(modelChosen);
  const apiConnected = draft.connections.length > 0;
  const fallbackError =
    tried && draft.fallback && !validAddress(draft.fallback)
      ? "Enter the model ID or pick No fallback."
      : "";
  const backgroundError =
    tried && claudeMain && apiConnected && !validAddress(draft.background)
      ? "Pick a model or enter its ID."
      : "";

  function validateBeforeSave(): boolean {
    if (!modelChosen) {
      return false;
    }
    const display = draft.agent.displayName.trim();
    if (!display || Array.from(display).length > MAX_DISPLAY_NAME) {
      setNameError(
        display
          ? "Use up to " + MAX_DISPLAY_NAME + " characters."
          : "Enter a name for this agent."
      );
      setNameDraft(assistantDisplayName(draft.agent));
      setRenaming(true);
      return false;
    }
    const id = draft.agent.name.trim();
    if (!AGENT_ID_RULE.test(id) || id === "archived") {
      setIdError(
        id === "archived"
          ? "This ID opens the chat archive. Choose a different ID."
          : "The ID is not valid. " + AGENT_ID_HINT
      );
      setAdvanced(true);
      return false;
    }
    setTried(true);
    if (
      (draft.fallback && !validAddress(draft.fallback)) ||
      (claudeMain && apiConnected && !validAddress(draft.background))
    ) {
      setAdvanced(true);
      return false;
    }
    return true;
  }

  async function submit() {
    if (saving || phase !== "edit") return;
    if (!validateBeforeSave()) return;
    const finalDraft: SetupDraft = { ...draft, model: modelChosen };
    setSaving(true);
    setSaveError(null);
    try {
      /* Read the restart baseline before the POST, so the wait only resolves
         for the daemon instance that setup starts. */
      const startedAt = await getDaemonStartedAt();
      setRestartStartedAt(startedAt);
      await saveSetup(setupBody(finalDraft));
      writeSummary(summaryFor(finalDraft));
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
      <SetupShell step="review">
        <RestartPanel phase={phase} error={pollError} onRetry={retryPoll} />
      </SetupShell>
    );
  }

  return (
    <SetupShell step="review" size="wide">
      <StepHeading title="Ready to start">
        Check this once. Everything can change later in Settings.
      </StepHeading>

      <div className="panel review-list">
        <ReviewRow
          icon="bot"
          label="Assistant"
          value={assistantName + " · " + ASSISTANT_ROLE}
          sub="Ready to use. You can rename it later."
          action={
            renaming ? null : (
              <button
                type="button"
                className="link review-link"
                onClick={startRename}
              >
                Rename
              </button>
            )
          }
        >
          {renaming ? (
            <>
              <div className="review-inline">
                <Input
                  aria-label="Assistant name"
                  autoComplete="off"
                  value={nameDraft}
                  maxLength={MAX_DISPLAY_NAME}
                  disabled={saving}
                  invalid={Boolean(nameError)}
                  onChange={(event) => {
                    setNameDraft(event.target.value);
                    setNameError("");
                  }}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") {
                      event.preventDefault();
                      commitRename();
                    }
                  }}
                />
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={saving}
                  onClick={commitRename}
                >
                  Save
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={saving}
                  onClick={() => {
                    setRenaming(false);
                    setNameError("");
                  }}
                >
                  Cancel
                </Button>
              </div>
              {nameError ? (
                <span className="err" role="alert">
                  {nameError}
                </span>
              ) : null}
            </>
          ) : null}
        </ReviewRow>

        <ReviewRow
          icon="server"
          label="AI service"
          value={serviceValue(draft, provider)}
          action={<ChangeLink onClick={() => go("connect")} />}
        />

        <ReviewRow
          icon="cpu"
          label="Model"
          badge={
            missingModel ? <Badge tone="amber">Choose one</Badge> : undefined
          }
          value={
            missingModel ? undefined : modelLabel(modelChosen, options, catalog)
          }
          sub={
            missingModel
              ? undefined
              : "Recommended for " + (provider ? service.label : "your service") + "."
          }
          action={
            missingModel ? undefined : (
              <ChangeLink onClick={() => setModelOpen((open) => !open)} />
            )
          }
        >
          {missingModel ? (
            <>
              <MainModelPicker
                id="review-main-model"
                className="review-select"
                required
                options={options}
                value={customPending ? draft.model : ""}
                placeholder="Pick a model"
                onChange={chooseModel}
              />
              <p className="review-warn" role="status">
                {missingModelText(recommendedLabel)}
              </p>
            </>
          ) : modelOpen ? (
            <MainModelPicker
              id="review-main-model"
              className="review-select"
              options={options}
              value={customPending ? draft.model : modelChosen}
              placeholder="Pick a model"
              onChange={chooseModel}
            />
          ) : null}
        </ReviewRow>

        <ReviewRow
          icon="shield-check"
          label="Permissions"
          value={permission.value}
          sub={permission.sub}
          action={
            <ChangeLink onClick={() => setPermissionOpen((open) => !open)} />
          }
        >
          {permissionOpen ? (
            <Select
              aria-label="Permissions"
              className="review-select"
              options={TOOL_PERMISSIONS}
              value={draft.agent.permission}
              onChange={(value) => {
                updateAgent({ permission: value });
                setPermissionOpen(false);
                announce("Permissions updated.");
              }}
            />
          ) : null}
        </ReviewRow>
      </div>

      <div className="review-adv">
        <Button
          variant="ghost"
          size="sm"
          className="review-adv-toggle"
          icon={advanced ? "chevron-down" : "chevron-right"}
          aria-expanded={advanced}
          disabled={saving}
          onClick={() => setAdvanced((open) => !open)}
        >
          Advanced settings
        </Button>
        {advanced ? (
          <div className="review-adv-body auth-form">
            {fallbackOptions.length > 1 ? (
              <ReviewModelPicker
                id="setup-review-fallback-model"
                label="Fallback when it fails"
                hint="Optional. When the main model fails or hits a limit, the Router tries this one. lana saves the pair as the combo default."
                value={draft.fallback}
                options={fallbackOptions}
                placeholder="No fallback"
                error={fallbackError}
                onChange={(fallback) => updateModel({ fallback })}
              />
            ) : (
              <p className="hint">
                Connect a second provider to add a fallback model.
              </p>
            )}

            {claudeMain && apiConnected ? (
              <ReviewModelPicker
                id="setup-review-background-model"
                label="Background model"
                hint="Titles, memory, and knowledge run on this model. A cheap, fast one is enough."
                value={draft.background}
                options={backgroundOptions}
                placeholder="Pick a model"
                error={backgroundError}
                onChange={(background) => updateModel({ background })}
              />
            ) : null}
            {claudeMain && !apiConnected ? (
              <p className="hint">
                {BACKGROUND_NOTE} Connect an API key to run them; until then
                they are skipped.
              </p>
            ) : null}

            <AgentFolder
              value={draft.agent.workspace}
              defaultFolder={FIRST_AGENT_FOLDER}
              coding={draft.agent.template === "coder"}
              disabled={saving}
              onChange={(workspace) => updateAgent({ workspace })}
            />

            <Field
              label="ID"
              htmlFor="review-agent-id"
              hint="Used in links and @mentions. You can’t change it later."
              error={idError}
            >
              <Input
                id="review-agent-id"
                name="id"
                value={draft.agent.name}
                autoComplete="off"
                spellCheck={false}
                maxLength={32}
                required
                disabled={saving}
                onChange={(event) => changeId(event.target.value)}
              />
            </Field>
          </div>
        ) : null}
      </div>

      {saveError ? (
        <div className="auth-save-error" role="alert">
          <ErrorNotice
            message={errorMessage(saveError)}
            details={saveError instanceof ApiError ? saveError.details : []}
          />
        </div>
      ) : null}

      <div className="auth-actions review-actions">
        <Button variant="ghost" disabled={saving} onClick={() => go("connect")}>
          Back
        </Button>
        <span className="sp"></span>
        <Button
          type="button"
          variant="primary"
          size="lg"
          loading={saving}
          disabled={saving || missingModel}
          onClick={() => void submit()}
        >
          Start chatting →
        </Button>
      </div>
    </SetupShell>
  );
}
