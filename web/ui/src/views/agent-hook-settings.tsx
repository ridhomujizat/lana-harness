import { useEffect, useState } from "react";

import { errorMessage } from "../api/client";
import { getAgentHook, setAgentHook, type AgentHookFolder, type AgentHookState } from "../api/workbench";
import { Button, Skeleton, Toggle } from "../ui/gr8r";

/* Spec 69 / spec 77 REQ-WRA-009: the Workbench hooks Lana adds to Claude Code
   and Antigravity (SessionStart and the pre-edit hook), so an agent knows it
   runs in a Workbench pane and reports the worktree its edits land in. The
   switch lives in Settings > Workbench (spec 89); the Workbench keeps its install notice
   and the Accounts popup a one-line summary that links here. */

export const AGENT_HOOK_TITLE = "Connect Claude Code, Antigravity and Codex to the Workbench";
export const AGENT_HOOK_TEXT =
  "Lana's hooks in Claude Code, Antigravity and Codex, so the Workbench can follow what they work on.";
/* Spec 90 REQ-WCH-005: Codex runs a new or changed hook only after it is
   trusted once in Codex. */
export const CODEX_HOOK_TRUST = "Codex asks you to trust new hooks once: run /hooks in Codex and trust Lana's.";
export const AGENT_HOOK_SETTINGS_HREF = "#/settings/workbench";

/* Spec 77 REQ-WRA-009, spec 90 REQ-WCH-005: "Installed in 4 of 4 folders
   (Claude 2, Antigravity 1, Codex 1)". A kind with no folder is left out of
   the brackets. */
export function agentHookCount(folders: AgentHookFolder[]): string {
  const installed = folders.filter((f) => f.installed).length;
  const agy = folders.filter((f) => f.kind === "antigravity").length;
  const codex = folders.filter((f) => f.kind === "codex").length;
  const claude = folders.length - agy - codex;
  const parts: string[] = [];
  if (claude > 0) parts.push("Claude " + claude);
  if (agy > 0) parts.push("Antigravity " + agy);
  if (codex > 0) parts.push("Codex " + codex);
  return (
    "Installed in " + installed + " of " + folders.length + " folders" + (parts.length ? " (" + parts.join(", ") + ")" : "") + "."
  );
}

/* The Accounts popup footer: "Hooks: 2/3 folders", or "Hooks off". */
export function agentHookSummary(state: AgentHookState): string {
  if (!state.enabled) return "Hooks off";
  return "Hooks: " + state.folders.filter((f) => f.installed).length + "/" + state.folders.length + " folders";
}

/* Settings > Workbench > Agent hooks: the hook switch with the folder count,
   and Install while a folder lacks the hooks (the Workbench notice's action,
   so the owner can install here after dismissing the notice there). A folder
   that could not be updated is listed under the row. */
export function AgentHookSection() {
  const [state, setState] = useState<AgentHookState | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    getAgentHook()
      .then((s) => !cancelled && setState(s))
      .catch((err) => !cancelled && setLoadError(errorMessage(err)));
    return () => {
      cancelled = true;
    };
  }, []);

  const write = (enabled: boolean) => {
    setBusy(true);
    setError("");
    setAgentHook(enabled)
      .then(setState)
      .catch((err) => setError(errorMessage(err)))
      .finally(() => setBusy(false));
  };

  let body;
  if (!state) {
    body = loadError ? (
      <p className="settings-update-error" role="alert">
        {loadError}
      </p>
    ) : (
      <div className="settings-loading-inline" aria-busy="true">
        <span className="sr">Loading the Workbench hooks…</span>
        <Skeleton width={200} height={12} />
      </div>
    );
  } else {
    const broken = state.folders.filter((f) => f.error);
    body = (
      <>
        <div className="srow">
          <div>
            <div className="t">{AGENT_HOOK_TITLE}</div>
            <div className="d">
              {AGENT_HOOK_TEXT}
              {state.enabled ? " " + agentHookCount(state.folders) : ""}
              {state.enabled && state.folders.some((f) => f.kind === "codex") ? " " + CODEX_HOOK_TRUST : ""}
            </div>
          </div>
          <div className="settings-update-control">
            {state.needs_install ? (
              <Button variant="secondary" disabled={busy} loading={busy} onClick={() => write(true)}>
                {busy ? "Installing…" : "Install"}
              </Button>
            ) : null}
            <Toggle aria-label={AGENT_HOOK_TITLE} checked={state.enabled} disabled={busy} onChange={write} />
          </div>
        </div>
        {broken.length ? (
          <div className="settings-hook-broken" role="status">
            <p className="settings-update-error">Some agent folders could not be updated</p>
            {broken.map((f) => (
              <p key={f.dir} className="settings-update-error mono">
                {f.dir}: {f.error}
              </p>
            ))}
          </div>
        ) : null}
        {error ? (
          <p className="settings-update-error" role="alert">
            {error}
          </p>
        ) : null}
      </>
    );
  }

  return (
    <section className="sblock" aria-labelledby="settings-agent-hooks-title">
      <h2 id="settings-agent-hooks-title">Agent hooks</h2>
      {body}
    </section>
  );
}
