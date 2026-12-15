import { useCallback, useEffect, useState } from "react";
import type { FormEvent } from "react";
import * as routerApi from "../../api/router";
import type { CodexAccount, CodexSignIn, CodexStatus, PlanWindow } from "../../api/router";
import { Badge, Button, Checkbox, EmptyState, IconButton, Input, Modal, Panel } from "../../ui/gr8r";
import type { BadgeTone } from "../../ui/gr8r";
import { Ic } from "../../ui/icons";
import { AgentLogo } from "../agent-logo";
import { Alert, SettingsRestartBanner, StatusLine, markSettingsSaved } from "../settings-pages";
import { AccountOrderList } from "./account-order";
import type { OrderItem } from "./account-order";
import { planLabel } from "./limits";
import { RefreshControl } from "./limits-refresh";
import { useEmailText } from "../../lib/mask-email";
import { EmailText, MaskEmailsToggle } from "../mask-emails-toggle";
import { CopyButton, failureOf, inUseText, isStale } from "./router-common";
import { rememberCodexAccounts } from "./presets";

/* Router → Providers → ChatGPT (#/router/providers/codex), spec 87
   REQ-CDX-006..009: the Codex accounts with their plan, sign-in state, and
   the two quota windows ("5h" and "Weekly"); "Add account"; the Codex device
   sign-in dialog; and the account order. Sign in runs `codex login
   --device-auth` with CODEX_HOME=<home> on the daemon, which prints the link
   and one-time code. lana shows the link and the code, keeps neither, and
   never holds the tokens. */

/* How often a sign-in in progress is polled. */
export const CODEX_SIGN_IN_POLL_MS = 2000;

/* The built-in account signs in through the owner's own Codex CLI. */
export const CODEX_BUILTIN_NOTE = "Uses your Codex CLI login in ~/.codex";

export const CODEX_POOL_NOTE =
  "Your ChatGPT plan works across these accounts in order. Lana moves to the next one when an account runs out.";

const LABEL_MAX = 60;

function isActive(signIn: CodexSignIn | undefined, starting: boolean): boolean {
  return starting || signIn !== undefined && (signIn.state === "running" || signIn.state === "idle");
}

function BackLink() {
  return (
    <a className="rt-back" href="#/router/providers">
      <Ic name="arrow-left" size={14} />
      Providers
    </a>
  );
}

/* The two quota windows of an account as plan windows: used_percent is a
   percentage (42 is 42 %), which PlanWindow carries as a fraction. */
export function codexWindows(account: CodexAccount): PlanWindow[] {
  return account.windows.map((window, index) => {
    const used =
      window.used_percent === null || window.used_percent === undefined
        ? null
        : Math.max(0, Math.min(1, Number(window.used_percent) / 100));
    return {
      type: "codex-" + index + "-" + (window.label || ""),
      status: used !== null && used >= 1 ? "rejected" : "allowed",
      utilization: used,
      resets_at: window.resets_at || undefined,
      label: window.label,
    };
  });
}

/* The ChatGPT card status (spec 87): installed, or how many accounts and how
   many are signed in. */
export function codexStatus(status: CodexStatus | null, failed: boolean): { label: string; tone: BadgeTone } {
  if (!status) {
    return failed ? { label: "Status unavailable", tone: "gray" } : { label: "Checking…", tone: "gray" };
  }
  const total = status.accounts.length;
  const signedIn = status.accounts.filter((account) => account.signed_in).length;
  if (!status.installed && signedIn === 0) {
    return { label: "Not installed", tone: "gray" };
  }
  return {
    label: total + (total === 1 ? " account" : " accounts") + " · " + signedIn + " signed in",
    tone: signedIn === 0 ? "amber" : "green",
  };
}

/* ------------------------------------------------------------------ */
/* Sign-in dialog                                                      */
/* ------------------------------------------------------------------ */

export interface CodexFlow {
  name: string;
  /* The POST has not answered yet. */
  starting: boolean;
  signIn: CodexSignIn;
}

const EMPTY_SIGN_IN: CodexSignIn = { state: "running", url: "", code: "", error: "" };

export function CodexSignInDialog({
  account,
  flow,
  onCancel,
  onClose,
  onRetry,
}: {
  account: CodexAccount | undefined;
  flow: CodexFlow;
  onCancel: () => void;
  onClose: () => void;
  onRetry: () => void;
}) {
  const shown = account ? account.label || account.email || account.name : flow.name;
  const done = flow.signIn.state === "done";
  const failed = flow.signIn.state === "failed";
  const name = "Sign-in of " + flow.name;
  return (
    <Modal
      title={"Sign in " + shown}
      size="sm"
      dismissible={!flow.starting}
      onClose={onClose}
      footer={
        done ? (
          <>
            <span className="sp" />
            <Button variant="primary" onClick={onClose}>
              Done
            </Button>
          </>
        ) : failed ? (
          <>
            <span className="sp" />
            <Button variant="secondary" onClick={onClose}>
              Close
            </Button>
            <Button variant="primary" icon="rotate-ccw" onClick={onRetry}>
              Try again
            </Button>
          </>
        ) : (
          <>
            <span className="sp" />
            <Button variant="secondary" disabled={flow.starting} onClick={onCancel}>
              Cancel
            </Button>
          </>
        )
      }
    >
      {failed ? (
        <div className="rt-signin is-failed" role="alert" aria-label={name}>
          <Ic name="circle-alert" size={16} />
          <div className="rt-signin-t">
            <b>Sign-in did not finish.</b>
            {flow.signIn.error ? <span className="rt-signin-err">{flow.signIn.error}</span> : null}
          </div>
        </div>
      ) : done ? (
        <p className="rt-signin-ok" role="status" aria-label={name}>
          <Ic name="circle-check" size={14} /> Signed in{account && account.plan ? " · " + planLabel(account.plan) : ""}.
        </p>
      ) : (
        <div className="rt-signin is-running" role="status" aria-label={name}>
          <span className="rt-signin-spin" aria-hidden="true">
            <Ic name="loader-circle" size={16} />
          </span>
          <div className="rt-signin-t">
            <b>{flow.starting ? "Starting Codex sign-in…" : "Waiting for you to sign in…"}</b>
            {flow.signIn.url ? (
              <>
                <a
                  className="btn btn-primary btn-sm rt-agy-open"
                  href={flow.signIn.url}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <Ic name="external-link" size={13} />
                  Open this link
                </a>
                <span className="hint mono trunc" title={flow.signIn.url}>
                  {flow.signIn.url}
                </span>
              </>
            ) : null}
            {flow.signIn.code ? (
              <div className="rt-login">
                <span className="rt-login-k">One-time code</span>
                <span className="rt-login-cmd">
                  <code className="mono" style={{ fontSize: "1.15rem", letterSpacing: "0.14em" }}>
                    {flow.signIn.code}
                  </code>
                  <CopyButton text={flow.signIn.code} label="Copy code" />
                </span>
              </div>
            ) : null}
            <span className="hint">Keep this dialog open until the Codex CLI finishes signing in.</span>
          </div>
        </div>
      )}
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Account row                                                         */
/* ------------------------------------------------------------------ */

function LabelForm({
  account,
  busy,
  onSave,
  onCancel,
}: {
  account: CodexAccount;
  busy: boolean;
  onSave: (label: string) => void;
  onCancel: () => void;
}) {
  const [value, setValue] = useState(account.label);
  const tooLong = value.trim().length > LABEL_MAX;
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!tooLong) {
      onSave(value.trim());
    }
  }
  return (
    <form className="rt-acct-rename" onSubmit={submit}>
      <Input
        aria-label={"Label of " + account.name}
        value={value}
        disabled={busy}
        autoFocus
        maxLength={LABEL_MAX + 20}
        placeholder={account.name}
        onChange={(event) => setValue(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            onCancel();
          }
        }}
      />
      <Button type="submit" size="sm" variant="primary" loading={busy} disabled={busy || tooLong}>
        Save
      </Button>
      <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>
        Cancel
      </Button>
      {tooLong ? <span className="rt-warn">At most {LABEL_MAX} characters.</span> : null}
    </form>
  );
}

interface CodexRowProps {
  account: CodexAccount;
  /* Masks the emails in a text while email masking is on. */
  emailText: (text: string) => string;
  busy: boolean;
  flow: CodexFlow | undefined;
  highlighted: boolean;
  renaming: boolean;
  canSignIn: boolean;
  open: boolean;
  onSignIn: () => void;
  onAskRemove: () => void;
  onToggleDisabled: () => void;
  onRename: () => void;
  onSaveLabel: (label: string) => void;
  onCancelRename: () => void;
}

/* One account as a row of the accounts list: logo, name, e-mail, plan,
   sign-in state, the two usage bars, and Sign in; the sign-in state and
   errors show under the row; the folder, Disable, and Remove open with the
   details chevron. */
export function codexAccountItem(props: CodexRowProps): OrderItem {
  const { account, busy, flow, highlighted, renaming, emailText } = props;
  const display = account.label || account.email || account.name;
  const windows = codexWindows(account);
  const active = Boolean(flow && flow.name === account.name && isActive(flow.signIn, flow.starting));
  return {
    id: account.name,
    label: emailText(display),
    rowLabel: "Account " + emailText(account.name),
    rowClass: (account.disabled ? "is-off" : "") + (highlighted ? " is-new" : ""),
    windows,
    pool: account.pool,
    open: props.open,
    lead: <AgentLogo agent="codex" size={32} />,
    name: renaming ? (
      <LabelForm account={account} busy={busy} onSave={props.onSaveLabel} onCancel={props.onCancelRename} />
    ) : (
      <span className="rt-acct-name">
        <span className="trunc" title={display}>
          <EmailText text={display} />
        </span>
        {account.builtin ? <Badge>Built in</Badge> : null}
        {account.builtin ? null : (
          <IconButton icon="pencil" size="xs" label={"Rename " + account.name} disabled={busy} onClick={props.onRename} />
        )}
      </span>
    ),
    sub: (
      <>
        <span className="rt-acct-sub">
          <span className="mono">{account.name}</span>
          {account.email && display !== account.email ? <span className="trunc"> · <EmailText text={account.email} /></span> : null}
        </span>
        {account.plan ? <Badge tone="violet">{planLabel(account.plan)}</Badge> : null}
        {account.disabled ? <Badge tone="gray">Off</Badge> : null}
        {account.signed_in ? (
          <Badge tone="green" dot>
            Signed in
          </Badge>
        ) : (
          <Badge tone="amber" dot>
            Not signed in
          </Badge>
        )}
      </>
    ),
    rowActions:
      !account.signed_in && !active ? (
        <Button size="sm" variant="primary" icon="log-in" disabled={busy || !props.canSignIn} onClick={props.onSignIn}>
          Sign in
        </Button>
      ) : null,
    below:
      account.builtin || (flow && flow.name === account.name && flow.signIn.state === "done") || account.error ? (
        <>
          {account.builtin ? <p className="hint rt-agy-builtin">{CODEX_BUILTIN_NOTE}</p> : null}
          {flow && flow.name === account.name && flow.signIn.state === "done" ? (
            <p className="rt-signin-ok" role="status">
              <Ic name="circle-check" size={14} /> Signed in{account.plan ? " · " + planLabel(account.plan) : ""}
            </p>
          ) : null}
          {account.error ? (
            <p className="rt-limit-err" role="status">
              <Ic name="circle-alert" size={12} />
              <span>{account.error}</span>
            </p>
          ) : null}
        </>
      ) : null,
    details: (
      <>
        <div className="rt-acct-body">
          <dl className="rt-facts rt-acct-facts">
            <dt>Folder</dt>
            <dd className="mono trunc" title={account.home}>
              {account.home}
            </dd>
            {account.email ? (
              <>
                <dt>Email</dt>
                <dd className="trunc"><EmailText text={account.email} /></dd>
              </>
            ) : null}
            {!account.signed_in ? (
              <>
                <dt>Sign-in</dt>
                <dd>Not signed in yet.</dd>
              </>
            ) : null}
          </dl>
        </div>
        <div className="rt-acct-more-acts">
          <Button size="sm" variant="ghost" disabled={busy} onClick={props.onToggleDisabled}>
            {account.disabled ? "Enable" : "Disable"}
          </Button>
          {account.builtin ? null : (
            <Button
              size="sm"
              variant="ghost"
              icon="trash-2"
              className="rt-acct-remove"
              disabled={busy}
              onClick={props.onAskRemove}
              aria-label={"Remove " + account.name}
            >
              Remove
            </Button>
          )}
        </div>
      </>
    ),
  };
}

/* ------------------------------------------------------------------ */
/* Remove dialog                                                       */
/* ------------------------------------------------------------------ */

function RemoveDialog({
  account,
  busy,
  onCancel,
  onConfirm,
}: {
  account: CodexAccount;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (removeFolder: boolean) => void;
}) {
  const [removeFolder, setRemoveFolder] = useState(true);
  const display = account.label || account.email || account.name;
  return (
    <Modal
      title={"Remove " + display + "?"}
      size="sm"
      dismissible={!busy}
      onClose={onCancel}
      footer={
        <>
          <span className="sp" />
          <Button variant="secondary" disabled={busy} onClick={onCancel}>
            Cancel
          </Button>
          <Button variant="danger" loading={busy} disabled={busy} onClick={() => onConfirm(removeFolder)}>
            Remove
          </Button>
        </>
      }
    >
      <p className="rt-confirm-body">
        Agents and combos that use {account.name} must be changed first. A sign-in that is still running stops.
      </p>
      <label className="rt-agy-folder">
        <Checkbox checked={removeFolder} disabled={busy} onChange={setRemoveFolder} />
        <span>
          <b>Also delete the account folder</b>
          {account.home ? <span className="hint mono">{account.home}</span> : null}
        </span>
      </label>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Page                                                                */
/* ------------------------------------------------------------------ */

export function CodexDetail() {
  const emailText = useEmailText();
  const [status, setStatus] = useState<CodexStatus | null>(null);
  const [failed, setFailed] = useState(false);
  const [version, setVersion] = useState("");
  const [restartRequired, setRestartRequired] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [updatedAt, setUpdatedAt] = useState<string | null>(null);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [details, setDetails] = useState<unknown[]>([]);
  const [busyRow, setBusyRow] = useState("");
  const [adding, setAdding] = useState(false);
  const [flow, setFlow] = useState<CodexFlow | null>(null);
  const [highlight, setHighlight] = useState("");
  const [renaming, setRenaming] = useState("");
  const [removing, setRemoving] = useState<CodexAccount | null>(null);
  const [pollTick, setPollTick] = useState(0);
  const [configToken, setConfigToken] = useState(0);

  const reloadStatus = useCallback(async () => {
    try {
      const value = await Promise.resolve().then(() => routerApi.getCodex());
      rememberCodexAccounts(value.accounts.map((account) => account.name));
      setStatus(value);
      setFailed(false);
      return value;
    } catch {
      setFailed(true);
      return null;
    }
  }, []);

  useEffect(() => {
    void reloadStatus();
  }, [reloadStatus]);

  /* The config version guards the writes; Disable and Remove go through the
     generic provider endpoints (REQ-CDX-008). */
  useEffect(() => {
    let alive = true;
    Promise.resolve()
      .then(() => routerApi.listProviders())
      .then((value) => {
        if (alive && value) {
          setVersion(value.version);
          setRestartRequired(Boolean(value.restart_required));
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [configToken]);
  const reloadConfig = useCallback(() => setConfigToken((current) => current + 1), []);

  const accounts = status ? status.accounts : [];
  const installed = Boolean(status && status.installed);

  const applySignIn = useCallback(
    (name: string, state: CodexSignIn) => {
      setFlow((current) =>
        current && current.name === name ? { ...current, starting: false, signIn: state } : current
      );
      if (state.state === "done") {
        setHighlight(name);
        void reloadStatus();
      }
    },
    [reloadStatus]
  );

  /* Poll the sign-in in progress until done or failed; Cancel ends it. */
  const polling = flow && !flow.starting && isActive(flow.signIn, false) ? flow.name : "";
  useEffect(() => {
    if (!polling) {
      return undefined;
    }
    let alive = true;
    const timer = window.setTimeout(() => {
      void (async () => {
        try {
          const state = await routerApi.getCodexSignIn(polling);
          if (!alive) {
            return;
          }
          applySignIn(polling, state);
          if (isActive(state, false)) {
            setPollTick((tick) => tick + 1);
          }
        } catch (failure) {
          if (!alive) {
            return;
          }
          setFlow((current) =>
            current && current.name === polling
              ? {
                  ...current,
                  starting: false,
                  signIn: { state: "failed", url: "", code: "", error: failureOf(failure).message },
                }
              : current
          );
        }
      })();
    }, CODEX_SIGN_IN_POLL_MS);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [polling, pollTick, applySignIn]);

  function fail(failure: unknown, what: string) {
    if (isStale(failure)) {
      setError("The config changed since this page loaded. Reload the page and try again.");
      setDetails([]);
      reloadConfig();
      return;
    }
    const inUse = inUseText(failure, what);
    if (inUse) {
      setError(inUse);
      setDetails([]);
      return;
    }
    const info = failureOf(failure);
    setError(info.message);
    setDetails(info.details);
  }

  function clearNotes() {
    setError("");
    setDetails([]);
    setMessage("");
  }

  async function refresh() {
    setRefreshing(true);
    clearNotes();
    try {
      const signed = accounts.filter((account) => account.signed_in);
      if (signed.length === 0) {
        setMessage("Sign an account in first; there is no quota to refresh yet.");
      } else {
        const results = await Promise.allSettled(
          signed.map((account) => routerApi.refreshCodexUsage(account.name))
        );
        const rejected = results.find((result) => result.status === "rejected");
        if (rejected && rejected.status === "rejected") {
          setError(failureOf(rejected.reason).message);
        } else {
          setUpdatedAt(new Date().toISOString());
        }
      }
    } finally {
      await reloadStatus();
      setRefreshing(false);
    }
  }

  async function addAccount() {
    if (adding) {
      return;
    }
    setAdding(true);
    clearNotes();
    try {
      const account = await routerApi.createCodexAccount();
      markSettingsSaved();
      setHighlight(account.name);
      setMessage(
        "Account " + account.name + " added." + (account.signed_in ? "" : " Sign in to use it.")
      );
      reloadConfig();
      await reloadStatus();
    } catch (failure) {
      fail(failure, "the account");
    } finally {
      setAdding(false);
    }
  }

  async function signIn(account: CodexAccount) {
    clearNotes();
    setHighlight("");
    setFlow({ name: account.name, starting: true, signIn: EMPTY_SIGN_IN });
    try {
      const state = await routerApi.startCodexSignIn(account.name);
      applySignIn(account.name, state);
    } catch (failure) {
      const info = failureOf(failure);
      if (info.code === "sign_in_running") {
        return;
      }
      setFlow({
        name: account.name,
        starting: false,
        signIn: { state: "failed", url: "", code: "", error: info.message },
      });
    }
  }

  async function cancelSignIn(name: string) {
    try {
      const result = await routerApi.cancelCodexSignIn(name);
      if (result.state === "done") {
        applySignIn(name, result);
        return;
      }
    } catch {
      /* Closing the dialog is enough; a failure shows on the next poll. */
    }
    setFlow(null);
  }

  async function saveLabel(account: CodexAccount, label: string) {
    setBusyRow(account.name);
    clearNotes();
    try {
      const result = await routerApi.setCodexAccountLabel(account.name, label);
      markSettingsSaved();
      if (result && result.version) {
        setVersion(result.version);
      }
      setRenaming("");
      setMessage(label ? account.name + " is now shown as " + label + "." : account.name + " has no label now.");
      void reloadStatus();
    } catch (failure) {
      fail(failure, account.name);
    } finally {
      setBusyRow("");
    }
  }

  async function toggleDisabled(account: CodexAccount) {
    setBusyRow(account.name);
    clearNotes();
    try {
      const result = await routerApi.saveProvider(account.name, {
        kind: "codex",
        disabled: !account.disabled,
        expected_version: version,
      });
      markSettingsSaved();
      if (result && result.restart_required) {
        setRestartRequired(true);
      }
      setMessage(
        account.disabled ? account.name + " is on." : account.name + " is off. The router skips it."
      );
      reloadConfig();
      void reloadStatus();
    } catch (failure) {
      fail(failure, account.name);
    } finally {
      setBusyRow("");
    }
  }

  async function remove(account: CodexAccount, removeFolder: boolean) {
    setBusyRow(account.name);
    clearNotes();
    try {
      const result = await routerApi.deleteProvider(account.name, version, { removeFolder });
      markSettingsSaved();
      setFlow(null);
      setRemoving(null);
      setMessage(
        "Account " +
          account.name +
          " removed." +
          (result && result.folder_removed ? " Its folder was deleted." : removeFolder ? "" : " Its folder stays.")
      );
      if (result && result.version) {
        setVersion(result.version);
      }
      reloadConfig();
      void reloadStatus();
    } catch (failure) {
      setRemoving(null);
      fail(failure, account.name);
    } finally {
      setBusyRow("");
    }
  }

  async function saveOrder(order: string[], unpooled: string[]) {
    const result = await routerApi.savePoolOrder("codex", order, unpooled, version || undefined);
    markSettingsSaved();
    if (result.version) {
      setVersion(result.version);
    }
    void reloadStatus();
  }

  const state = codexStatus(status, failed);
  const showInstall = Boolean(status && !installed && accounts.some((account) => account.builtin && !account.signed_in));

  return (
    <div className="rt-detail-page">
      <BackLink />
      <header className="rt-dh">
        <AgentLogo agent="codex" size={52} />
        <div className="rt-dh-t">
          <h1>ChatGPT</h1>
          <p className="rt-dh-sub">
            Your ChatGPT plan through the Codex endpoint. Agents use its models with your Codex sign-in; lana keeps no
            copy of the token.
          </p>
          <div className="rt-dh-status">
            <Badge tone={state.tone} dot={state.tone !== "gray"}>
              {state.label}
            </Badge>
          </div>
        </div>
        <div className="rt-dh-acts">
          <Button variant="primary" size="sm" icon="plus" loading={adding} disabled={adding} onClick={() => void addAccount()}>
            Add account
          </Button>
        </div>
      </header>

      <SettingsRestartBanner restartRequired={restartRequired} onRestarted={reloadConfig} />
      <StatusLine text={message} />
      <Alert tone="danger" message={error} details={details} />

      {showInstall ? (
        <div className="rt-agy-install" role="note" aria-label="Install the Codex CLI to sign in">
          <Ic name="download" size={18} />
          <div>
            <b>Install the Codex CLI to sign in</b>
            <p className="hint">
              lana signs in through the codex program on this machine. Install it, then reload this page.
            </p>
          </div>
        </div>
      ) : null}

      <Panel
        title="Accounts"
        className="rt-conns-panel rt-accts-panel"
        actions={
          <>
            <MaskEmailsToggle />
            <RefreshControl refreshing={refreshing} updatedAt={updatedAt} onRefresh={() => void refresh()} />
          </>
        }
      >
        {failed && !status ? <p className="rt-limit-err">Could not read the ChatGPT status.</p> : null}
        {!status && !failed ? <div className="home-empty">Checking ChatGPT…</div> : null}
        {status && accounts.length === 0 ? (
          <EmptyState size="sm" icon="user-plus" text="No Codex account yet. Add one to use your ChatGPT plan." />
        ) : null}
        {accounts.length > 0 ? (
          <AccountOrderList
            label="ChatGPT accounts"
            sortable={accounts.length > 1}
            onSave={saveOrder}
            items={accounts.map((account) =>
              codexAccountItem({
                account,
                emailText,
                busy: busyRow === account.name,
                flow: flow && flow.name === account.name ? flow : undefined,
                highlighted: highlight === account.name,
                renaming: renaming === account.name,
                canSignIn: installed,
                open: accounts.length === 1 || highlight === account.name,
                onSignIn: () => void signIn(account),
                onAskRemove: () => setRemoving(account),
                onToggleDisabled: () => void toggleDisabled(account),
                onRename: () => setRenaming(account.name),
                onSaveLabel: (label) => void saveLabel(account, label),
                onCancelRename: () => setRenaming(""),
              })
            )}
          />
        ) : null}
        {accounts.length > 1 ? <p className="hint rt-conn-note">{CODEX_POOL_NOTE}</p> : null}
      </Panel>

      {flow ? (
        <CodexSignInDialog
          account={accounts.find((account) => account.name === flow.name)}
          flow={flow}
          onCancel={() => void cancelSignIn(flow.name)}
          onClose={() => setFlow(null)}
          onRetry={() => {
            const account = accounts.find((entry) => entry.name === flow.name);
            if (account) {
              void signIn(account);
            }
          }}
        />
      ) : null}

      {removing ? (
        <RemoveDialog
          account={removing}
          busy={busyRow === removing.name}
          onCancel={() => setRemoving(null)}
          onConfirm={(removeFolder) => void remove(removing, removeFolder)}
        />
      ) : null}
    </div>
  );
}
