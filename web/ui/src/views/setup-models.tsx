import { useCallback, useEffect, useMemo, useState } from "react";
import type { ClipboardEvent, FormEvent, ReactNode } from "react";
import { errorMessage } from "../api/client";
import { getSetup, testProvider } from "../api/setup";
import type { SetupModel, SetupTestProviderResponse } from "../api/setup";
import * as routerApi from "../api/router";
import type { ClaudeAccount, ClaudeAgentStatus, ClaudeSignIn } from "../api/router";
import { useAnnounce } from "../ui/ui";
import { Ic } from "../ui/icons";
import { Badge, Button, Field, IconButton, Input, cn } from "../ui/gr8r";
import type { SelectOption } from "../ui/gr8r";
import { ModelPicker as ModelSelect } from "./model-picker";
import type { ModelOption } from "./model-picker";
import { useClaudeAccounts } from "./router/claude-code";
import { SIGN_IN_HELP, SIGN_IN_POLL_MS } from "./router/claude-code-page";
import type { SignInFlow } from "./router/claude-code-page";
import { planLabel } from "./router/limits";
import { CLAUDE_CODE_ID, presetById } from "./router/presets";
import type { ProviderPreset } from "./router/presets";
import { ProviderLogo } from "./router/provider-logo";
import { failureOf } from "./router/router-common";
import { SetupShell, StepHeading, go } from "./setup-shell";
import {
  CLAUDE_CODE_MODELS,
  MORE_PRESETS,
  addressModel,
  addressProvider,
  isClaudeAddress,
  presetModels,
  readDraft,
  reconcileModels,
  updateDraft,
  validAddress,
} from "./setup-draft";
import type { SetupClaudeAccount, SetupConnection, SetupDraft } from "./setup-draft";

/* The Router onboarding steps (spec 37 Router, spec 39 Claude Code):
   "Connect your models" connects Claude Code and any number of API key
   providers; "Pick a model" picks the default agent's main model, an
   optional fallback (the default combo), and the background model of a
   Claude Code agent (REQ-CCT-007). */

/* The Claude Code docs, where the owner installs the claude program. */
export const CLAUDE_CODE_DOCS = "https://docs.claude.com/en/docs/claude-code/overview";

export const BACKGROUND_NOTE =
  "Background tasks (session titles, memory, and knowledge) never run on Claude Code. They use an API model.";

export const ROUTER_NOTE = "Change it later in Router → Providers or in the agent's settings.";

const CUSTOM_PREFIX = "custom:";

/* ------------------------------------------------------------------ */
/* Labels                                                              */
/* ------------------------------------------------------------------ */

/* The family label and logo of a provider name of this wizard. */
export function providerFace(name: string): { label: string; logo: string } {
  if (name === CLAUDE_CODE_ID) {
    return { label: "Claude Code", logo: "claude" };
  }
  const preset = presetById(name);
  return preset ? { label: preset.label, logo: preset.logo } : { label: name, logo: "" };
}

/* "OpenAI · gpt-5-mini" with its logo. */
export function AddressLabel({ address }: { address: string }) {
  const provider = addressProvider(address);
  const face = providerFace(provider);
  return (
    <span className="setup-addr">
      <ProviderLogo logo={face.logo} name={face.label} size={16} />
      <span className="trunc">
        {face.label} · <span className="mono">{addressModel(address)}</span>
      </span>
    </span>
  );
}

function providerFailure(result: SetupTestProviderResponse | null): string {
  if (result && typeof result.message === "string" && result.message) {
    return result.message;
  }
  const status = Number(result && result.status);
  if (Number.isFinite(status) && status > 0) {
    return "The provider answered with status " + status + ".";
  }
  return "The provider did not answer.";
}

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

/* ------------------------------------------------------------------ */
/* Claude Code card                                                    */
/* ------------------------------------------------------------------ */

/* The built-in account (~/.claude): the setup signs in only that one. */
function builtinAccount(accounts: ClaudeAccount[]): ClaudeAccount | undefined {
  return accounts.find((account) => account.builtin) || accounts.find((account) => account.name === CLAUDE_CODE_ID);
}

/* Whether a Claude Code account is ready. Signed in is kept separate from
   selected: the owner still taps "Use Claude Code" or "Use for Lana". */
type ClaudeState = "loading" | "unavailable" | "missing" | "signed-out" | "signed-in";

function claudeStateOf(
  status: ClaudeAgentStatus | null,
  accounts: ClaudeAccount[],
  failed: boolean
): ClaudeState {
  if (failed) {
    return "unavailable";
  }
  if (!status) {
    return "loading";
  }
  const account = builtinAccount(accounts);
  const installed = Boolean(status.binary || (account && account.binary && account.version));
  if (!installed) {
    return "missing";
  }
  return account && account.logged_in ? "signed-in" : "signed-out";
}

type ClaudeCardMode = "choice" | "highlight" | "selected" | "row";

interface ClaudeCodeCardProps {
  status: ClaudeAgentStatus | null;
  accounts: ClaudeAccount[];
  failed: boolean;
  reload: () => Promise<ClaudeAgentStatus | null>;
  mode: ClaudeCardMode;
  saved?: SetupClaudeAccount | null;
  onSelect: (account: ClaudeAccount | undefined) => void;
  onDeselect?: () => void;
}

function ClaudeCodeCard({
  status,
  accounts,
  failed,
  reload,
  mode,
  saved,
  onSelect,
  onDeselect,
}: ClaudeCodeCardProps) {
  const announce = useAnnounce();
  const [flow, setFlow] = useState<SignInFlow | null>(null);
  const [pollTick, setPollTick] = useState(0);
  const account = builtinAccount(accounts);
  const state = claudeStateOf(status, accounts, failed);
  const email = (account && account.email) || "";

  const finish = useCallback(
    async (result: ClaudeSignIn) => {
      if (result.state === "succeeded") {
        setFlow(null);
        await reload();
        announce("Signed in to Claude Code. Choose Use Claude Code to use it.");
        return;
      }
      setFlow((current) =>
        current
          ? {
              ...current,
              phase: result.state === "cancelled" ? "cancelled" : "failed",
              error: result.state === "cancelled" ? "" : result.error || "The sign-in stopped. Try again.",
            }
          : current
      );
    },
    [announce, reload]
  );

  /* Poll the running sign-in each SIGN_IN_POLL_MS. */
  const running = Boolean(flow && flow.phase === "running");
  useEffect(() => {
    if (!running) {
      return undefined;
    }
    let alive = true;
    const timer = window.setTimeout(() => {
      void (async () => {
        try {
          const result = await routerApi.getClaudeSignIn(CLAUDE_CODE_ID);
          if (!alive) {
            return;
          }
          if (result.state === "running") {
            setPollTick((tick) => tick + 1);
          } else {
            await finish(result);
          }
        } catch (failure) {
          if (alive) {
            await finish({ state: "failed", error: failureOf(failure).message, started_at: null, finished_at: null });
          }
        }
      })();
    }, SIGN_IN_POLL_MS);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [running, pollTick, finish]);

  async function signIn() {
    setFlow({
      name: CLAUDE_CODE_ID,
      phase: "running",
      error: "",
      command: (account && account.login_command) || "claude auth login",
    });
    announce("Opening Claude Code sign-in in your browser.");
    try {
      const result = await routerApi.startClaudeSignIn(CLAUDE_CODE_ID);
      if (result.state !== "running") {
        await finish(result);
      }
    } catch (failure) {
      const info = failureOf(failure);
      if (info.code === "sign_in_running") {
        setFlow(
          (current) =>
            current ?? {
              name: CLAUDE_CODE_ID,
              phase: "running",
              error: "",
              command: (account && account.login_command) || "claude auth login",
            }
        );
        return;
      }
      setFlow((current) => (current ? { ...current, phase: "failed", error: info.message } : current));
    }
  }

  async function cancel() {
    try {
      const result = await routerApi.cancelClaudeSignIn(CLAUDE_CODE_ID);
      if (result.state === "succeeded") {
        await finish(result);
        return;
      }
      setFlow((current) => (current ? { ...current, phase: "cancelled", error: "" } : current));
    } catch (failure) {
      setFlow((current) => (current ? { ...current, phase: "failed", error: failureOf(failure).message } : current));
    }
  }

  /* A failed or cancelled sign-in reported by the status call still shows
     inside the card while the owner is signed out. */
  const statusFlow: SignInFlow | null =
    mode === "choice" &&
    account &&
    !account.logged_in &&
    (account.sign_in.state === "failed" || account.sign_in.state === "cancelled")
      ? {
          name: CLAUDE_CODE_ID,
          phase: account.sign_in.state,
          error:
            account.sign_in.state === "failed"
              ? account.sign_in.error || account.error || "The sign-in stopped. Try again."
              : "",
          command: account.login_command || "claude auth login",
        }
      : null;
  const activeFlow = flow || statusFlow;

  function flowPanel(active: SignInFlow): ReactNode {
    if (active.phase === "succeeded") {
      return null;
    }
    if (active.phase === "running") {
      return (
        <div className="setup-signin is-running" role="status" aria-label="Claude Code sign-in">
          <span className="setup-signin-ic" aria-hidden="true">
            <Ic name="loader-circle" size={16} />
          </span>
          <div className="setup-signin-text">
            <b>Opening Claude Code sign-in in your browser… Finish signing in there.</b>
            <span className="hint">{SIGN_IN_HELP}</span>
          </div>
          <Button size="sm" variant="secondary" onClick={() => void cancel()}>
            Cancel
          </Button>
        </div>
      );
    }
    if (active.phase === "cancelled") {
      return (
        <div className="setup-signin is-cancelled" role="status" aria-label="Claude Code sign-in">
          <Ic name="circle-slash" size={16} />
          <div className="setup-signin-text">
            <b>Sign-in was cancelled. Nothing was connected.</b>
          </div>
          <Button size="sm" variant="primary" icon="rotate-ccw" onClick={() => void signIn()}>
            Try again
          </Button>
        </div>
      );
    }
    return (
      <div className="setup-signin is-failed" role="alert" aria-label="Claude Code sign-in">
        <Ic name="circle-alert" size={16} />
        <div className="setup-signin-text">
          <span className="setup-signin-title">
            <Badge tone="red">Sign-in failed</Badge>
          </span>
          <p className="setup-signin-desc">The sign-in did not finish. Try again.</p>
          <details className="setup-signin-details">
            <summary>Show error</summary>
            <pre className="setup-error-raw">{active.error || "The sign-in stopped. Try again."}</pre>
          </details>
        </div>
        <Button size="sm" variant="primary" icon="rotate-ccw" onClick={() => void signIn()}>
          Try again
        </Button>
      </div>
    );
  }

  if (mode === "highlight") {
    return (
      <div className="setup-ready-card" aria-label="Claude Code">
        <div className="setup-acct-head">
          <span className="setup-acct-logo">
            <ProviderLogo logo="claude" name="Claude Code" size={32} />
          </span>
          <div className="setup-acct-info">
            <div className="setup-acct-title">
              <span className="setup-acct-name">Claude Code</span>
              <Badge tone="green" dot>
                Signed in
              </Badge>
            </div>
            {email ? (
              <div className="setup-acct-meta">
                <span className="setup-acct-email setup-email">{email}</span>
              </div>
            ) : null}
          </div>
        </div>
        <p className="setup-cost">
          <Ic name="info" size={14} className="setup-cost-ic" />
          <span>Uses your Claude plan. Messages count toward the plan's usage limits. Lana adds no charge.</span>
        </p>
        <Button variant="primary" size="lg" block onClick={() => onSelect(account)}>
          Use Claude Code
        </Button>
      </div>
    );
  }

  if (mode === "selected") {
    const savedEmail = (saved && saved.email) || "";
    const savedPlan = (saved && saved.plan) || "";
    const plan = (account && account.plan) || savedPlan;
    const shownEmail = email || savedEmail;
    return (
      <div className="setup-acct is-selected" aria-label="Claude Code">
        <div className="setup-acct-head">
          <span className="setup-acct-logo">
            <ProviderLogo logo="claude" name="Claude Code" size={28} />
          </span>
          <div className="setup-acct-info">
            <div className="setup-acct-title">
              <span className="setup-acct-name">Claude Code</span>
              <Badge tone="violet">✓ Selected</Badge>
            </div>
            <div className="setup-acct-meta">
              {plan ? <span className="setup-acct-plan">{planLabel(plan)}</span> : null}
              {shownEmail ? <span className="setup-acct-email setup-email">{shownEmail}</span> : null}
            </div>
          </div>
          <button type="button" className="link setup-change" onClick={() => onDeselect?.()}>
            Change
          </button>
        </div>
      </div>
    );
  }

  if (mode === "row") {
    return (
      <div className="setup-svc-item" aria-label="Claude Code">
        <div className="setup-svc-row">
          <ProviderLogo logo="claude" name="Claude Code" size={24} />
          <span className="setup-svc-text">
            <span className="setup-svc-name">Claude Code</span>
            <span className="setup-svc-sub">
              <Badge tone="green" dot>
                Signed in
              </Badge>
              {email ? <span className="setup-email">{email}</span> : null}
            </span>
          </span>
          <Button size="sm" variant="secondary" onClick={() => onSelect(account)}>
            Use for Lana
          </Button>
        </div>
      </div>
    );
  }

  const hasFlow = Boolean(activeFlow && activeFlow.phase !== "succeeded");
  let action: ReactNode;
  if (state === "loading") {
    action = (
      <Button size="sm" variant="primary" icon="log-in" onClick={() => void signIn()}>
        Sign in to Claude
      </Button>
    );
  } else if (state === "unavailable") {
    action = (
      <span className="hint">
        Claude Code status is not available. You can connect it later in Router → Providers.
      </span>
    );
  } else if (state === "missing") {
    action = (
      <span className="hint">
        Claude Code is not installed.{" "}
        <a className="link" href={CLAUDE_CODE_DOCS} target="_blank" rel="noreferrer">
          Get Claude Code
          <Ic name="arrow-up-right" size={12} />
        </a>
      </span>
    );
  } else if (state === "signed-in") {
    action = (
      <>
        <Badge tone="green" dot>
          Signed in
        </Badge>
        {email ? <span className="setup-email">{email}</span> : null}
        <Button size="sm" variant="secondary" onClick={() => onSelect(account)}>
          Use for Lana
        </Button>
      </>
    );
  } else {
    action = hasFlow ? null : (
      <Button size="sm" variant="primary" icon="log-in" onClick={() => void signIn()}>
        Sign in to Claude
      </Button>
    );
  }

  return (
    <div className="setup-choice setup-cc" aria-label="Claude Code">
      <span className="setup-choice-ic">
        <ProviderLogo logo="claude" name="Claude Code" size={20} />
      </span>
      <div className="setup-choice-body">
        <div className="setup-choice-title">I pay for Claude</div>
        <p className="setup-choice-sub">
          Sign in with that plan. Messages count toward the plan's limits; Lana adds no charge.
        </p>
        <div className="setup-choice-acts">{action}</div>
        {activeFlow ? flowPanel(activeFlow) : null}
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* API key card                                                        */
/* ------------------------------------------------------------------ */

type KeyErrorKind = "" | "rejected" | "no-models" | "failed";

/* Map the provider's own HTTP status and message to the card's error state.
   A 401/403 is a rejected key; a 404 or quota/billing refusal means the key
   was accepted but no usable model answered. */
function classifyProviderFailure(result: SetupTestProviderResponse | null): KeyErrorKind {
  const status = Number(result && result.status);
  const message = String((result && result.message) || "").toLowerCase();
  if (
    status === 401 ||
    status === 403 ||
    /\b(401|403)\b/.test(message) ||
    /unauthoriz|invalid[ _-]?(api[ _-]?)?key|incorrect api key|api key (?:is )?(?:not valid|invalid|expired|revoked)|authentication/.test(
      message
    )
  ) {
    return "rejected";
  }
  if (
    status === 404 ||
    status === 402 ||
    /no [a-z -]*models?|models? (?:not found|not available|unavailable|empty)|model not found|unsupported model|model .*not (?:allowed|available)|no model access|does not have access|insufficient_quota|insufficient quota|no credit|billing/.test(
      message
    )
  ) {
    return "no-models";
  }
  return "failed";
}

const BILLING_URLS: Record<string, string> = {
  openai: "https://platform.openai.com/settings/organization/billing/overview",
  anthropic: "https://console.anthropic.com/settings/billing",
  openrouter: "https://openrouter.ai/settings/credits",
  gemini: "https://aistudio.google.com/app/billing",
  deepseek: "https://platform.deepseek.com/top_up",
  xai: "https://console.x.ai",
};

function billingUrl(preset: ProviderPreset): string {
  return BILLING_URLS[preset.id] || preset.keysUrl;
}

interface ProviderCardProps {
  preset: ProviderPreset;
  connection: SetupConnection | undefined;
  open: boolean;
  mode?: "row" | "form";
  onToggle: () => void;
  onConnected: (connection: SetupConnection) => void;
  onRemove: () => void;
  onUseAnother?: () => void;
}

function ProviderCard({
  preset,
  connection,
  open,
  mode = "row",
  onToggle,
  onConnected,
  onRemove,
  onUseAnother,
}: ProviderCardProps) {
  const announce = useAnnounce();
  const compat = preset.kind === "openai_compat";
  const [apiKey, setApiKey] = useState(() => (connection ? connection.apiKey : ""));
  const [baseUrl, setBaseUrl] = useState(() => (connection && connection.baseUrl) || preset.baseUrl);
  const [keyShown, setKeyShown] = useState(false);
  const [testing, setTesting] = useState(false);
  const [errorKind, setErrorKind] = useState<KeyErrorKind>("");
  const [error, setError] = useState("");
  const [urlError, setUrlError] = useState("");
  const bodyId = "setup-pc-" + preset.id;
  const keyId = "setup-key-" + preset.id;

  useEffect(() => {
    if (open && !connection) {
      document.getElementById(keyId)?.focus({ preventScroll: true });
    }
  }, [open, connection, keyId]);

  /* The base_url the save writes: empty for a native preset's own URL. */
  function storedBaseUrl(value: string): string {
    const typed = value.trim().replace(/\/+$/, "");
    if (compat) {
      return typed;
    }
    return typed === preset.baseUrl.replace(/\/+$/, "") ? "" : typed;
  }

  async function runTest(key: string, url: string) {
    const trimmed = key.trim();
    if (testing) {
      return;
    }
    if (!trimmed) {
      setErrorKind("failed");
      setError("Paste the API key.");
      return;
    }
    if (!isHttpUrl(url.trim())) {
      setUrlError("Use a complete URL that starts with http or https.");
      return;
    }
    setTesting(true);
    setError("");
    setErrorKind("");
    setUrlError("");
    announce("Testing the " + preset.label + " key.");
    try {
      const result = await testProvider({ kind: preset.kind, baseUrl: storedBaseUrl(url), apiKey: trimmed });
      if (result && result.ok) {
        const latency = Number(result.latency_ms) || 0;
        onConnected({ id: preset.id, apiKey: trimmed, baseUrl: storedBaseUrl(url), latencyMs: latency });
        announce(preset.label + " is connected.");
      } else {
        const kind = classifyProviderFailure(result);
        const message = providerFailure(result);
        setErrorKind(kind);
        setError(message);
        announce(kind === "rejected" ? preset.label + " rejected this key." : "Could not connect " + preset.label + ".");
      }
    } catch (failure) {
      const message = errorMessage(failure);
      setErrorKind("failed");
      setError(message);
      announce("Could not test the key. " + message);
    } finally {
      setTesting(false);
    }
  }

  function onPaste(event: ClipboardEvent<HTMLInputElement>) {
    const pasted = event.clipboardData ? event.clipboardData.getData("text") : "";
    if (!pasted.trim()) {
      return;
    }
    event.preventDefault();
    setApiKey(pasted.trim());
    setError("");
    setErrorKind("");
    void runTest(pasted, baseUrl);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void runTest(apiKey, baseUrl);
  }

  const rejected = errorKind === "rejected";
  const form = connection ? (
    <div className="setup-pc-ok" role="status">
      <Ic name="circle-check" size={15} />
      <span className="grow">
        Connected{connection.latencyMs ? " · answered in " + connection.latencyMs + " ms" : ""}. The key is saved to
        secrets.env as {preset.keyEnv} when you finish.
      </span>
      <Button size="sm" variant="ghost" onClick={onRemove}>
        Remove
      </Button>
    </div>
  ) : (
    <form className="auth-form" onSubmit={submit}>
      <Field
        label="API key"
        htmlFor={keyId}
        hint={
          <>
            Paste it and Lana tests it. It stays on this machine.{" "}
            <a className="link" href={preset.keysUrl} target="_blank" rel="noreferrer">
              Get a key
              <Ic name="arrow-up-right" size={12} />
            </a>
          </>
        }
        error={
          rejected ? (
            <>
              {preset.label} rejected this key. Check that you copied all of it, and that it isn't revoked.{" "}
              <a className="link" href={preset.keysUrl} target="_blank" rel="noreferrer">
                Get a key
              </a>
            </>
          ) : undefined
        }
      >
        <div className="pw-field">
          <Input
            id={keyId}
            type={keyShown ? "text" : "password"}
            autoComplete="off"
            spellCheck={false}
            value={apiKey}
            disabled={testing}
            invalid={rejected}
            onPaste={onPaste}
            onChange={(event) => {
              setApiKey(event.target.value);
              setError("");
              setErrorKind("");
            }}
          />
          <IconButton
            size="sm"
            className="pw-eye"
            icon={keyShown ? "eye-off" : "eye"}
            label={keyShown ? "Hide API key" : "Show API key"}
            on={keyShown}
            disabled={testing}
            onClick={() => setKeyShown((current) => !current)}
          />
        </div>
      </Field>
      {errorKind === "failed" && error ? (
        <p className="setup-form-error" role="alert">
          {error}
        </p>
      ) : null}
      {errorKind === "no-models" ? (
        <div className="setup-key-error" role="alert">
          <p>
            Connected, but this key has no models Lana can use. Often the account has no credit yet, or the key's
            project has no model access.
          </p>
          <div className="setup-key-error-acts">
            <a className="link setup-billing" href={billingUrl(preset)} target="_blank" rel="noreferrer">
              Open {preset.label} billing
              <Ic name="arrow-up-right" size={12} />
            </a>
            <Button
              size="sm"
              variant="secondary"
              loading={testing}
              disabled={testing}
              onClick={() => void runTest(apiKey, baseUrl)}
            >
              Check again
            </Button>
            <Button size="sm" variant="ghost" onClick={onUseAnother}>
              Use another service
            </Button>
          </div>
        </div>
      ) : null}
      <details className="setup-adv" open={urlError ? true : undefined}>
        <summary>Advanced</summary>
        <Field
          label="Base URL"
          htmlFor={"setup-url-" + preset.id}
          hint="Change it only for a proxy or a gateway."
          error={urlError}
        >
          <Input
            id={"setup-url-" + preset.id}
            type="url"
            spellCheck={false}
            value={baseUrl}
            disabled={testing}
            onChange={(event) => {
              setBaseUrl(event.target.value);
              setUrlError("");
            }}
          />
        </Field>
      </details>
      <div className="setup-pc-acts">
        <span className="hint grow">{testing ? "Testing the key…" : "Saved to secrets.env as " + preset.keyEnv + "."}</span>
        <Button type="submit" size="sm" variant="primary" loading={testing} disabled={testing}>
          Connect
        </Button>
      </div>
    </form>
  );

  if (mode === "form") {
    return (
      <div className="setup-pc setup-pc-form" aria-label={preset.label}>
        <div className="setup-pc-head is-static">
          <ProviderLogo logo={preset.logo} name={preset.label} size={32} />
          <span className="setup-pc-text">
            <span className="setup-pc-name">{preset.label}</span>
            <span className="setup-pc-status">
              <span className="setup-pc-none">Pay per use, billed by {preset.label}</span>
            </span>
          </span>
        </div>
        {open ? (
          <div className="setup-pc-body" id={bodyId}>
            {form}
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <div className="setup-svc-item">
      <div className="setup-svc-row">
        <ProviderLogo logo={preset.logo} name={preset.label} size={24} />
        <span className="setup-svc-text">
          <span className="setup-svc-name">{preset.label}</span>
          <span className="setup-svc-sub">Pay per use, billed by {preset.label}</span>
        </span>
        {connection ? (
          <Badge tone="green" dot>
            Connected
          </Badge>
        ) : (
          <Button
            size="sm"
            variant="secondary"
            aria-expanded={open}
            aria-controls={bodyId}
            onClick={onToggle}
          >
            Add key
          </Button>
        )}
      </div>
      {open ? (
        <div className="setup-pc-body setup-svc-body" id={bodyId}>
          {form}
        </div>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Step: Connect an AI service                                         */
/* ------------------------------------------------------------------ */

const KEY_PRESET_IDS = ["openai", "anthropic", "openrouter", "gemini", "deepseek", "xai"];

const DEFAULT_KEY_PRESET = presetById("openai") as ProviderPreset;

const KEY_PRESETS: ProviderPreset[] = KEY_PRESET_IDS.map((id) => presetById(id)).filter(
  (preset): preset is ProviderPreset => Boolean(preset)
);

const EXTRA_PRESETS: ProviderPreset[] = MORE_PRESETS.filter((preset) => !KEY_PRESET_IDS.includes(preset.id));

export function ConnectStep() {
  const announce = useAnnounce();
  const [draft, setDraft] = useState<SetupDraft>(readDraft);
  const claude = useClaudeAccounts();
  const [openId, setOpenId] = useState("");
  const [keyOpen, setKeyOpen] = useState(false);
  const [keyProviderId, setKeyProviderId] = useState(DEFAULT_KEY_PRESET.id);
  const [extraKeys, setExtraKeys] = useState(false);
  const [diffOpen, setDiffOpen] = useState(false);
  const [more, setMore] = useState(() =>
    readDraft().connections.some((connection) => EXTRA_PRESETS.some((preset) => preset.id === connection.id))
  );

  const save = useCallback((change: Partial<SetupDraft>) => {
    setDraft(updateDraft(change));
  }, []);

  const selectClaude = useCallback(
    (account: ClaudeAccount | undefined) => {
      save({
        claudeCode: true,
        claudeAccount: { email: (account && account.email) || "", plan: (account && account.plan) || "" },
      });
      announce("Claude Code selected.");
    },
    [announce, save]
  );

  const deselectClaude = useCallback(() => {
    save({ claudeCode: false, claudeAccount: null });
    announce("Claude Code not selected.");
  }, [announce, save]);

  function connected(connection: SetupConnection) {
    const others = readDraft().connections.filter((entry) => entry.id !== connection.id);
    save({ connections: others.concat(connection) });
    setKeyOpen(false);
    setOpenId("");
    setKeyProviderId(DEFAULT_KEY_PRESET.id);
  }

  function remove(id: string) {
    save({ connections: readDraft().connections.filter((entry) => entry.id !== id) });
    setOpenId("");
    announce(providerFace(id).label + " removed.");
  }

  function openKeyFlow(providerId: string = DEFAULT_KEY_PRESET.id) {
    setKeyOpen(true);
    setKeyProviderId(providerId);
    setExtraKeys(false);
  }

  function closeKeyFlow() {
    setKeyOpen(false);
    setOpenId("");
  }

  const connections = draft.connections;
  const claudeAccount = builtinAccount(claude.accounts);
  const claudeState = claudeStateOf(claude.status, claude.accounts, claude.failed);
  const signedIn = claudeState === "signed-in" ? claudeAccount : undefined;
  const chosenClaude = draft.claudeCode;
  const anyChosen = chosenClaude || connections.length > 0;
  const showOneReady = !anyChosen && Boolean(signedIn);
  const showChoices = !anyChosen && !signedIn;
  const ready = anyChosen;
  const plainSignedInCard = anyChosen && Boolean(signedIn) && !chosenClaude;
  const pickedPreset = presetById(keyProviderId) || DEFAULT_KEY_PRESET;

  function providerRow(preset: ProviderPreset) {
    const connection = connections.find((entry) => entry.id === preset.id);
    return (
      <ProviderCard
        key={preset.id}
        preset={preset}
        connection={connection}
        open={openId === preset.id}
        mode="row"
        onToggle={() => setOpenId((current) => (current === preset.id ? "" : preset.id))}
        onConnected={connected}
        onRemove={() => remove(preset.id)}
        onUseAnother={() => {
          setOpenId("");
          setDiffOpen(false);
        }}
      />
    );
  }

  function serviceList() {
    const openPresets = KEY_PRESETS.filter(
      (preset) => !connections.some((connection) => connection.id === preset.id)
    );
    const extraOpen = EXTRA_PRESETS.filter(
      (preset) => !connections.some((connection) => connection.id === preset.id)
    );
    return (
      <div className="setup-svc-list">
        {anyChosen && signedIn && !chosenClaude ? (
          <ClaudeCodeCard
            status={claude.status}
            accounts={claude.accounts}
            failed={claude.failed}
            reload={claude.reload}
            mode="row"
            onSelect={selectClaude}
          />
        ) : null}
        {openPresets.map(providerRow)}
        {more ? extraOpen.map(providerRow) : null}
        <button
          type="button"
          className="setup-more"
          aria-expanded={more}
          onClick={() => setMore((current) => !current)}
        >
          <Ic name={more ? "chevron-up" : "chevron-down"} size={14} />
          {more ? "Fewer services" : "More: " + EXTRA_PRESETS.map((preset) => preset.label).join(", ")}
        </button>
      </div>
    );
  }

  function providerPick(preset: ProviderPreset) {
    const on = keyProviderId === preset.id;
    return (
      <button
        key={preset.id}
        type="button"
        className={cn("setup-provider-pick", on && "is-on")}
        aria-pressed={on}
        onClick={() => setKeyProviderId(preset.id)}
      >
        <ProviderLogo logo={preset.logo} name={preset.label} size={16} />
        <span>{preset.label}</span>
      </button>
    );
  }

  let lead = "Lana needs an AI service to understand and answer you. Nothing is connected yet. Pick what you have.";
  if (showOneReady) {
    lead = "Lana found one account ready on this Mac.";
  } else if (anyChosen) {
    lead = "Lana will use this service. You can change it later.";
  }

  return (
    <SetupShell step="connect" size="wide">
      <StepHeading title="Connect an AI service">{lead}</StepHeading>

      {showChoices ? (
        <>
          <div className="setup-choices">
            <ClaudeCodeCard
              status={claude.status}
              accounts={claude.accounts}
              failed={claude.failed}
              reload={claude.reload}
              mode="choice"
              onSelect={selectClaude}
            />
            <div className="setup-choice">
              <span className="setup-choice-ic">
                <Ic name="key-round" size={16} />
              </span>
              <div className="setup-choice-body">
                <div className="setup-choice-title">I have an API key</div>
                <p className="setup-choice-sub">
                  Paste a key from OpenAI, Anthropic, OpenRouter, Gemini, DeepSeek, or xAI. The provider bills you per
                  use.
                </p>
                <div className="setup-choice-acts">
                  <Button
                    size="sm"
                    variant="secondary"
                    aria-expanded={keyOpen}
                    onClick={() => (keyOpen ? closeKeyFlow() : openKeyFlow())}
                  >
                    Paste a key
                  </Button>
                </div>
              </div>
            </div>
            <div className="setup-choice">
              <span className="setup-choice-ic">
                <Ic name="compass" size={16} />
              </span>
              <div className="setup-choice-body">
                <div className="setup-choice-title">I have neither</div>
                <p className="setup-choice-sub">
                  Create an API key with any provider. You add credit to their account first, then pay as you use it.
                </p>
                <div className="setup-choice-acts">
                  <a
                    className="link setup-how"
                    href={DEFAULT_KEY_PRESET.keysUrl}
                    target="_blank"
                    rel="noreferrer"
                  >
                    Show me how
                    <Ic name="arrow-up-right" size={12} />
                  </a>
                  <span className="hint">Opens a short guide</span>
                </div>
              </div>
            </div>
          </div>

          {keyOpen ? (
            <section className="setup-keyflow" aria-label="Key form">
              <div className="setup-provider-picks" role="group" aria-label="Provider">
                {KEY_PRESETS.map(providerPick)}
                {extraKeys ? EXTRA_PRESETS.map(providerPick) : null}
              </div>
              <button
                type="button"
                className="setup-more"
                aria-expanded={extraKeys}
                onClick={() => setExtraKeys((current) => !current)}
              >
                <Ic name={extraKeys ? "chevron-up" : "chevron-down"} size={14} />
                {extraKeys ? "Fewer services" : "More: " + EXTRA_PRESETS.map((preset) => preset.label).join(", ")}
              </button>
              <ProviderCard
                key={pickedPreset.id}
                preset={pickedPreset}
                connection={connections.find((entry) => entry.id === pickedPreset.id)}
                open
                mode="form"
                onToggle={closeKeyFlow}
                onConnected={connected}
                onRemove={() => remove(pickedPreset.id)}
                onUseAnother={closeKeyFlow}
              />
            </section>
          ) : null}
        </>
      ) : null}

      {showOneReady ? (
        <>
          <ClaudeCodeCard
            status={claude.status}
            accounts={claude.accounts}
            failed={claude.failed}
            reload={claude.reload}
            mode="highlight"
            onSelect={selectClaude}
          />
          <div className="setup-diff">
            <button
              type="button"
              className="setup-diff-toggle"
              aria-expanded={diffOpen}
              onClick={() => setDiffOpen((current) => !current)}
            >
              <Ic name={diffOpen ? "chevron-up" : "chevron-down"} size={14} />
              Use a different service
            </button>
            {diffOpen ? serviceList() : null}
          </div>
        </>
      ) : null}

      {anyChosen ? (
        <>
          <div className="setup-chosen">
            {chosenClaude ? (
              <ClaudeCodeCard
                status={claude.status}
                accounts={claude.accounts}
                failed={claude.failed}
                reload={claude.reload}
                mode="selected"
                saved={draft.claudeAccount}
                onSelect={selectClaude}
                onDeselect={deselectClaude}
              />
            ) : null}
            {connections.map((connection) => {
              const preset = presetById(connection.id);
              if (!preset) {
                return null;
              }
              return (
                <div key={connection.id} className="setup-acct is-selected" aria-label={preset.label}>
                  <div className="setup-acct-head">
                    <span className="setup-acct-logo">
                      <ProviderLogo logo={preset.logo} name={preset.label} size={28} />
                    </span>
                    <div className="setup-acct-info">
                      <div className="setup-acct-title">
                        <span className="setup-acct-name">{preset.label}</span>
                        <Badge tone="violet">✓ Selected</Badge>
                      </div>
                      <div className="setup-acct-meta">
                        <span className="setup-acct-plan">Pay per use</span>
                        <span className="setup-acct-sub">billed by {preset.label}</span>
                      </div>
                    </div>
                    <button type="button" className="link setup-change" onClick={() => remove(connection.id)}>
                      Change
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
          <div className="setup-diff">
            <button
              type="button"
              className="setup-diff-toggle"
              aria-expanded={diffOpen}
              onClick={() => setDiffOpen((current) => !current)}
            >
              <Ic name={diffOpen ? "chevron-up" : "chevron-down"} size={14} />
              Use a different service
            </button>
            {diffOpen ? serviceList() : null}
          </div>
        </>
      ) : null}

      <p className="setup-privacy">
        <Ic name="lock" size={13} />
        <span>Lana sends your messages, the files you share, and its own instructions to the service you pick.</span>
      </p>

      <div className="setup-foot">
        {ready ? null : (
          <p className="setup-continue-reason" role="note">
            {plainSignedInCard
              ? "Choose a service to continue: tap “Use for Lana”, or connect a key."
              : "Choose a service to continue."}
          </p>
        )}
        <div className="auth-actions setup-actions">
          <Button variant="ghost" onClick={() => go("unlock")}>
            Back
          </Button>
          <span className="sp"></span>
          <Button variant="primary" size="lg" iconRight="arrow-right" disabled={!ready} onClick={() => go("review")}>
            Continue
          </Button>
        </div>
      </div>
    </SetupShell>
  );
}

/* ------------------------------------------------------------------ */
/* Step: Pick a model                                                  */
/* ------------------------------------------------------------------ */

interface Catalog {
  models: Record<string, SetupModel[]> | null;
  claude: SetupModel[];
}

/* The grouped picker options: Claude Code first, then each connected
   provider with its logo, each group ending with "Other model ID…". */
export function modelOptions(
  draft: SetupDraft,
  catalog: Catalog,
  include: (provider: string) => boolean
): ModelOption[] {
  const out: ModelOption[] = [];
  const group = (provider: string, models: SetupModel[]) => {
    if (!include(provider)) {
      return;
    }
    const face = providerFace(provider);
    const icon = <ProviderLogo logo={face.logo} name={face.label} size={16} />;
    /* Claude Code models read "Claude Code · Sonnet", as in the Router's
       agent picker (API-CCT-004). */
    const prefix = provider === CLAUDE_CODE_ID ? face.label + " · " : "";
    for (const model of models) {
      out.push({ value: provider + "/" + model.id, label: prefix + (model.name || model.id), group: face.label, icon });
    }
    out.push({ value: CUSTOM_PREFIX + provider, label: "Other model ID…", group: face.label, icon, meta: "" });
  };
  if (draft.claudeCode) {
    group(CLAUDE_CODE_ID, catalog.claude.length > 0 ? catalog.claude : CLAUDE_CODE_MODELS);
  }
  for (const connection of draft.connections) {
    const preset = presetById(connection.id);
    if (preset) {
      group(preset.id, presetModels(preset, catalog.models));
    }
  }
  return out;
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

interface ModelPickerProps {
  id: string;
  label: string;
  hint: ReactNode;
  value: string;
  options: ModelOption[];
  placeholder: string;
  error?: string;
  onChange: (address: string) => void;
}

/* A searchable, grouped model picker with a model ID field for "Other model ID…". */
function ModelPicker({ id, label, hint, value, options, placeholder, error, onChange }: ModelPickerProps) {
  const selected = pickerValue(value, options);
  const custom = selected.startsWith(CUSTOM_PREFIX);
  const provider = custom ? selected.slice(CUSTOM_PREFIX.length) : "";
  return (
    <div className="auth-group">
      <Field label={label} htmlFor={id} hint={custom ? undefined : hint} error={custom ? undefined : error}>
        <ModelSelect
          id={id}
          options={options}
          value={selected}
          placeholder={placeholder}
          onChange={(next) => onChange(next.startsWith(CUSTOM_PREFIX) ? next.slice(CUSTOM_PREFIX.length) + "/" : next)}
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
            onChange={(event) => onChange(provider + "/" + event.target.value)}
          />
        </Field>
      ) : null}
    </div>
  );
}

const NO_FALLBACK = "";

export function ModelStep() {
  const [draft, setDraft] = useState<SetupDraft>(() => {
    const current = readDraft();
    return updateDraft(reconcileModels(current));
  });
  const [catalog, setCatalog] = useState<Catalog>({ models: null, claude: [] });
  const [tried, setTried] = useState(false);

  useEffect(() => {
    let alive = true;
    getSetup()
      .then((status) => {
        if (alive && status) {
          setCatalog({
            models: status.models || null,
            claude: Array.isArray(status.claude_code_models) ? status.claude_code_models : [],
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

  const mainProvider = addressProvider(draft.model);
  const mainOptions = useMemo(() => modelOptions(draft, catalog, () => true), [draft, catalog]);
  const fallbackOptions = useMemo(
    () =>
      [{ value: NO_FALLBACK, label: "No fallback" } as ModelOption].concat(
        modelOptions(draft, catalog, (provider) => provider !== mainProvider)
      ),
    [draft, catalog, mainProvider]
  );
  const backgroundOptions = useMemo(
    () => modelOptions(draft, catalog, (provider) => provider !== CLAUDE_CODE_ID),
    [draft, catalog]
  );
  const claudeMain = isClaudeAddress(draft.model);
  const apiConnected = draft.connections.length > 0;

  function change(next: Partial<SetupDraft>) {
    const merged = { ...readDraft(), ...next };
    /* A new main model drops a fallback on the same provider and gives a
       Claude Code main model its background model. */
    setDraft(updateDraft({ ...next, ...reconcileModels(merged) }));
  }

  const mainError = tried && !validAddress(draft.model) ? "Pick a model or enter its ID." : "";
  const fallbackError =
    tried && draft.fallback && !validAddress(draft.fallback) ? "Enter the model ID or pick No fallback." : "";
  const backgroundError =
    tried && claudeMain && apiConnected && !validAddress(draft.background) ? "Pick a model or enter its ID." : "";

  function continueNext() {
    setTried(true);
    if (!validAddress(draft.model) || (draft.fallback && !validAddress(draft.fallback))) {
      return;
    }
    if (claudeMain && apiConnected && !validAddress(draft.background)) {
      return;
    }
    go("agent");
  }

  return (
    <SetupShell step="model" size="wide">
      <StepHeading title="Pick a model">
        Your first agent uses this model. {ROUTER_NOTE}
      </StepHeading>

      <div className="auth-form">
        <ModelPicker
          id="setup-main-model"
          label="Main model"
          hint="Every turn of the agent starts on this model."
          value={draft.model}
          options={mainOptions}
          placeholder="Pick a model"
          error={mainError}
          onChange={(model) => change({ model })}
        />

        {claudeMain ? (
          <div className="setup-note" role="note">
            <ProviderLogo logo="claude" name="Claude Code" size={18} />
            <p>
              Runs in Claude Code with your Claude plan. {BACKGROUND_NOTE}{" "}
              {apiConnected
                ? "Pick the one they use below."
                : "Connect an API key to run them; until then they are skipped."}
            </p>
          </div>
        ) : null}

        {fallbackOptions.length > 1 ? (
          <ModelPicker
            id="setup-fallback-model"
            label="Fallback when it fails"
            hint="Optional. When the main model fails or hits a limit, the Router tries this one. lana saves the pair as the combo default."
            value={draft.fallback}
            options={fallbackOptions}
            placeholder="No fallback"
            error={fallbackError}
            onChange={(fallback) => change({ fallback })}
          />
        ) : (
          <p className="hint">Connect a second provider to add a fallback model.</p>
        )}

        {claudeMain && apiConnected ? (
          <ModelPicker
            id="setup-background-model"
            label="Background model"
            hint="Titles, memory, and knowledge run on this model. A cheap, fast one is enough."
            value={draft.background}
            options={backgroundOptions}
            placeholder="Pick a model"
            error={backgroundError}
            onChange={(background) => change({ background })}
          />
        ) : null}
      </div>

      <div className="auth-actions">
        <Button variant="ghost" onClick={() => go("connect")}>
          Back
        </Button>
        <span className="sp"></span>
        <Button variant="primary" size="lg" iconRight="arrow-right" onClick={continueNext}>
          Continue
        </Button>
      </div>
    </SetupShell>
  );
}
