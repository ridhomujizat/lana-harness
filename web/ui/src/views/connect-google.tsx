/* eslint-disable react-hooks/set-state-in-effect -- loads on mount like the other settings pages. */
import { useCallback, useEffect, useState } from "react";
import type { FormEvent } from "react";
import { getAuthSession } from "../api/auth";
import { getGoogle } from "../api/calendar";
import type { GoogleLink } from "../api/calendar";
import { errorMessage } from "../api/client";
import {
  addGoogleAccount,
  listGoogleAccounts,
  removeGoogleAccount,
  setGoogleApproval,
  startGoogleSignIn,
} from "../api/google";
import type { GoogleAccount, GoogleApproval, GoogleProduct } from "../api/google";
import { Badge, Button, Input, Modal, Select, Skeleton, Textarea } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { CalendarSync } from "./connect-google-calendar";
import { EmailText, MaskEmailsToggle } from "./mask-emails-toggle";
import { Alert } from "./settings-pages";
import "../styles/pages/devices.css";
import "../styles/pages/connect.css";

/* Google's guided page: it turns the APIs on and makes a Desktop client for
   an app that only its owner uses, so Google needs no review. */
export const GOOGLE_SETUP_URL =
  "https://console.cloud.google.com/auth/overview/personal?apis=ws,wsmcp,tasksmcp&clientType=desktop&isAgent=true";

const ALIAS_RE = /^[a-z][a-z0-9]{0,14}$/;
const POLL_MS = 2500;
const APPROVAL_OPTIONS = [
  { value: "ask", label: "Ask me" },
  { value: "auto", label: "Approve automatically" },
];

function accountBadge(account: GoogleAccount): { tone: BadgeTone; label: string } {
  if (account.signing_in) return { tone: "amber", label: "Waiting for Google" };
  if (account.state === "linked") return { tone: "green", label: "Connected" };
  if (account.state === "needs_reauth") return { tone: "red", label: "Sign in again" };
  return { tone: "gray", label: "Not signed in" };
}

function productBadge(product: GoogleProduct): { tone: BadgeTone; label: string; tip?: string } {
  if (!product.granted) return { tone: "gray", label: product.label + ": not allowed", tip: "Sign in again and allow it to use it" };
  if (product.reason) return { tone: "red", label: product.label + ": not reachable", tip: product.reason };
  if (product.state === "running") return { tone: "green", label: product.label };
  return { tone: "gray", label: product.label + ": connecting…" };
}

/* A sign-in or a first connection ends on its own; the page follows it. */
function changing(account: GoogleAccount): boolean {
  return (
    account.signing_in ||
    (account.state === "linked" && account.products.some((p) => p.granted && !p.reason && p.state !== "running"))
  );
}

/* The first pass of the calendar sync runs right after it is turned on. */
function firstSync(link: GoogleLink | null): boolean {
  return link?.state === "syncing" || (link?.state === "linked" && !link.last_sync);
}

/* Connect › Google: the accounts whose Gmail, Drive, Docs and Sheets every
   agent can use, and the one that syncs with Lana's calendar. */
export function GoogleAccounts() {
  const [accounts, setAccounts] = useState<GoogleAccount[] | null>(null);
  const [link, setLink] = useState<GoogleLink | null>(null);
  const [remote, setRemote] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState("");
  const [signInURL, setSignInURL] = useState<Record<string, string>>({});
  const [adding, setAdding] = useState(false);
  const [autoTarget, setAutoTarget] = useState("");
  const [removeTarget, setRemoveTarget] = useState("");

  const load = useCallback(async () => {
    try {
      const [list, calendar] = await Promise.all([listGoogleAccounts(), getGoogle().catch(() => null)]);
      setAccounts(list.accounts);
      setLink(calendar);
      setError("");
    } catch (failure) {
      setError(errorMessage(failure));
    }
  }, []);

  useEffect(() => {
    void load();
    getAuthSession().then(
      (session) => setRemote(Boolean(session.remote)),
      () => undefined
    );
  }, [load]);

  const follow = Boolean(accounts?.some(changing)) || firstSync(link);
  useEffect(() => {
    if (!follow) return;
    const timer = window.setInterval(() => void load(), POLL_MS);
    return () => window.clearInterval(timer);
  }, [follow, load]);

  async function run(alias: string, action: () => Promise<void>) {
    setBusy(alias);
    setError("");
    setNotice("");
    try {
      await action();
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setBusy("");
    }
  }

  const signIn = (alias: string) =>
    run(alias, async () => {
      const { auth_url } = await startGoogleSignIn(alias);
      setSignInURL((current) => ({ ...current, [alias]: auth_url }));
      await load();
    });

  const approve = (alias: string, mode: GoogleApproval) =>
    run(alias, async () => {
      setAutoTarget("");
      setAccounts((await setGoogleApproval(alias, mode)).accounts);
    });

  const remove = (alias: string) =>
    run(alias, async () => {
      setRemoveTarget("");
      const { revoked } = await removeGoogleAccount(alias);
      await load();
      setNotice(
        revoked
          ? ""
          : "Removed here, but Google did not confirm that the access ended. Remove it at myaccount.google.com/connections."
      );
    });

  return (
    <section aria-labelledby="connect-google">
      <header className="ph">
        <div>
          <h1 id="connect-google">Google</h1>
          <p>Gmail, Drive, Docs, Sheets and Calendar with one sign-in. Every agent can use every account here.</p>
        </div>
        <div className="acts">
          {accounts?.length ? <MaskEmailsToggle size="md" /> : null}
          <Button variant="primary" icon="plus" disabled={remote || !accounts} onClick={() => setAdding(true)}>
            Add account
          </Button>
        </div>
      </header>
      <div className="connect-body">
          {remote ? (
            <Alert tone="info" icon="info" message="Open Lana on the laptop it runs on to add or change an account." />
          ) : null}
          {error ? <Alert tone="danger" message={error} /> : null}
          {notice ? <Alert tone="warn" message={notice} /> : null}
          {accounts === null ? (
            error ? null : <Skeleton height={120} />
          ) : accounts.length === 0 ? (
            <div className="mdv-list">
              <div className="mdv-row">
                <p className="mdv-help">
                  No Google account yet. This works with personal @gmail.com accounts. One sign-in covers mail, files
                  and the sync with Lana Calendar.
                </p>
              </div>
            </div>
          ) : (
            <div className="mdv-list">
              {accounts.map((account) => {
                const badge = accountBadge(account);
                const url = account.signing_in ? signInURL[account.alias] : "";
                const locked = remote || busy === account.alias;
                return (
                  <div className="mdv-row" key={account.alias} role="group" aria-label={account.alias}>
                    <div className="mdv-row-main">
                      <div className="mdv-row-title">
                        <span>{account.alias}</span>
                        <Badge tone={badge.tone}>{badge.label}</Badge>
                      </div>
                      {account.email ? (
                        <div className="mdv-row-meta">
                          <EmailText text={account.email} />
                        </div>
                      ) : null}
                      {account.state === "linked" ? (
                        <div className="gacc-products">
                          {account.products.map((product) => {
                            const view = productBadge(product);
                            return (
                              <Badge key={product.id} tone={view.tone} data-tip={view.tip}>
                                {view.label}
                              </Badge>
                            );
                          })}
                        </div>
                      ) : null}
                      {account.error && !account.signing_in ? <Alert tone="danger" message={account.error} /> : null}
                    </div>
                    <div className="mdv-row-actions">
                      <Select
                        aria-label={"Sending and sharing with " + account.alias}
                        value={account.approval}
                        disabled={locked}
                        options={APPROVAL_OPTIONS}
                        onChange={(mode) => {
                          if (mode === account.approval) return;
                          if (mode === "auto") setAutoTarget(account.alias);
                          else void approve(account.alias, "ask");
                        }}
                      />
                      <Button
                        variant="secondary"
                        disabled={locked}
                        onClick={() => void signIn(account.alias)}
                      >
                        {account.signing_in ? "Start over" : account.state === "new" ? "Sign in" : "Sign in again"}
                      </Button>
                      <Button variant="danger-ghost" disabled={locked} onClick={() => setRemoveTarget(account.alias)}>
                        Remove
                      </Button>
                    </div>
                    {link && (account.state === "linked" || link.alias === account.alias) ? (
                      <CalendarSync account={account} link={link} onChanged={load} />
                    ) : null}
                    {url ? (
                      <div className="gacc-open">
                        <a className="btn btn-primary btn-sm" href={url} target="_blank" rel="noopener noreferrer">
                          <Ic name="external-link" size={14} />
                          Open Google sign-in
                        </a>
                        <span className="mdv-help">Use a browser on this laptop. The link works for 10 minutes.</span>
                      </div>
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
          {accounts?.length ? (
            <p className="mdv-help">
              <strong>Ask me</strong> shows you Google&apos;s own question in the chat. Google decides when to ask, for
              example before mail to a new recipient or before something goes to the trash. It does not ask for mail to
              your own address or for edits in Docs and Sheets.
            </p>
          ) : null}
      </div>

      {adding ? (
        <AddAccount
          taken={(accounts ?? []).map((a) => a.alias)}
          onClose={() => setAdding(false)}
          onAdded={(alias) => {
            setAdding(false);
            void signIn(alias);
          }}
        />
      ) : null}
      {autoTarget ? (
        <Modal
          title={"Approve automatically for " + autoTarget + "?"}
          size="sm"
          onClose={() => setAutoTarget("")}
          footer={
            <>
              <span className="sp" />
              <Button variant="secondary" onClick={() => setAutoTarget("")}>
                Cancel
              </Button>
              <Button variant="danger" onClick={() => void approve(autoTarget, "auto")}>
                Approve automatically
              </Button>
            </>
          }
        >
          <p className="mdv-help">
            Lana then says yes to Google for you. Any agent can send mail, share files and move mail to the trash from
            this account without asking. A mail or a file that an agent reads can contain text that tries to make it do
            this.
          </p>
        </Modal>
      ) : null}
      {removeTarget ? (
        <Modal
          title={"Remove " + removeTarget + "?"}
          size="sm"
          onClose={() => setRemoveTarget("")}
          footer={
            <>
              <span className="sp" />
              <Button variant="secondary" onClick={() => setRemoveTarget("")}>
                Cancel
              </Button>
              <Button variant="danger" onClick={() => void remove(removeTarget)}>
                Remove
              </Button>
            </>
          }
        >
          <p className="mdv-help">
            Agents and workflows lose access to this account, and its calendar sync ends. Your mail, files and events stay
            as they are. What agents already
            read stays in their chat history.
          </p>
        </Modal>
      ) : null}
    </section>
  );
}

function AddAccount({
  taken,
  onClose,
  onAdded,
}: {
  taken: string[];
  onClose: () => void;
  onAdded: (alias: string) => void;
}) {
  const [alias, setAlias] = useState("");
  const [client, setClient] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!ALIAS_RE.test(alias)) {
      setError("The name needs 1 to 15 lowercase letters or digits, and starts with a letter.");
      return;
    }
    if (taken.includes(alias)) {
      setError("You already have an account with this name.");
      return;
    }
    setSaving(true);
    setError("");
    try {
      await addGoogleAccount(alias, client);
      onAdded(alias);
    } catch (failure) {
      setError(errorMessage(failure));
      setSaving(false);
    }
  }

  return (
    <Modal title="Add Google account" onClose={onClose}>
      <form onSubmit={submit}>
        <ol className="gacc-steps">
          <li>
            <span className="mdv-field-label">1. Create the access at Google</span>
            <p className="mdv-help">
              Sign in with the account you want to add, tick &quot;Use this client for an AI-powered agent&quot;, choose
              Create Client, then download the JSON file.
            </p>
            <a className="btn btn-secondary btn-sm" href={GOOGLE_SETUP_URL} target="_blank" rel="noopener noreferrer">
              <Ic name="external-link" size={14} />
              Open Google setup
            </a>
          </li>
          <li>
            <label className="mdv-field-label" htmlFor="gacc-file">
              2. Give Lana the JSON file
            </label>
            <input
              id="gacc-file"
              type="file"
              accept=".json,application/json"
              onChange={(event) => {
                const file = event.target.files?.[0];
                if (file) file.text().then(setClient, () => setError("The file could not be read."));
              }}
            />
            <Textarea
              aria-label="Contents of the JSON file"
              className="mono"
              rows={3}
              spellCheck={false}
              autoComplete="off"
              placeholder="or paste its contents here"
              value={client}
              onChange={(event) => setClient(event.target.value)}
            />
          </li>
          <li>
            <label className="mdv-field-label" htmlFor="gacc-alias">
              3. Name the account
            </label>
            <Input
              id="gacc-alias"
              type="text"
              placeholder="personal"
              maxLength={15}
              autoComplete="off"
              value={alias}
              onChange={(event) => setAlias(event.target.value.toLowerCase())}
            />
            <p className="mdv-help">Agents use this name to pick the account.</p>
          </li>
        </ol>
        {error ? <Alert tone="danger" message={error} /> : null}
        <div className="gacc-actions">
          <Button variant="secondary" disabled={saving} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" loading={saving} disabled={saving || !alias || !client.trim()}>
            Connect
          </Button>
        </div>
      </form>
    </Modal>
  );
}
