import { useEffect, useState, type ReactNode } from "react";

import { errorMessage } from "../api/client";
import {
  clearRecentFolders,
  getNewSpaceSettings,
  getRecentFolders,
  getWorkbenchDropsRetention,
  getWorkbenchRestore,
  NEW_SPACE_DEFAULTS,
  setNewSpaceSettings,
  setWorkbenchDropsRetention,
  setWorkbenchRestore,
  type NewSpaceSettings,
  type WorkbenchDropsKeepDays,
  type WorkbenchRestoreMode,
} from "../api/workbench";
import { Button, Select, Seg, Skeleton } from "../ui/gr8r";
import { AgentHookSection } from "./agent-hook-settings";
import { SettingsPanel, SettingsTabs } from "./settings-pages";
import { WorkbenchCoreRow } from "./workbench-core";

/* Spec 89 REQ-WLR-020: Settings > Workbench. Restore (how agent panes come
   back after a restart, the core's version, and Restart Workbench), then the
   agent hooks of spec 69 / spec 77. Both used to live in Settings > General. */

export const RESTORE_TITLE = "Restore agents";

export const RESTORE_CHOICES: { value: WorkbenchRestoreMode; label: string; text: string }[] = [
  {
    value: "open",
    label: "When opened",
    text: "Each agent pane comes back as its shell. Claude Code, Antigravity, and Codex resume when you first open the pane, so a restart does not start them all at once.",
  },
  {
    value: "startup",
    label: "At startup",
    text: "Every agent pane resumes its conversation as soon as the Workbench starts. Many panes use a lot of memory and CPU at once.",
  },
  {
    value: "off",
    label: "Never",
    text: "Agent panes come back as their shell only. Nothing is resumed.",
  },
];

/* REQ-WLR-022: the mode is read when the Workbench starts. */
export const RESTORE_APPLIES = "Applies the next time the Workbench starts: after a reboot or Restart Workbench.";

function RestoreRow() {
  const [mode, setMode] = useState<WorkbenchRestoreMode | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    getWorkbenchRestore()
      .then((r) => alive && setMode(r.agents))
      .catch((err) => alive && setLoadError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, []);

  const change = (next: string) => {
    if (busy || next === mode) return;
    const previous = mode;
    setMode(next as WorkbenchRestoreMode);
    setBusy(true);
    setError("");
    setWorkbenchRestore(next as WorkbenchRestoreMode)
      .then((r) => setMode(r.agents))
      .catch((err) => {
        setMode(previous);
        setError(errorMessage(err));
      })
      .finally(() => setBusy(false));
  };

  const choice = RESTORE_CHOICES.find((c) => c.value === mode);

  return (
    <>
      <div className="srow">
        <div>
          <div className="t">{RESTORE_TITLE}</div>
          <div className="d">
            {mode ? choice?.text + " " + RESTORE_APPLIES : loadError || "Reading the restore setting…"}
          </div>
        </div>
        <div className="settings-update-control settings-restore-control">
          {mode ? (
            <Seg
              aria-label={RESTORE_TITLE}
              options={RESTORE_CHOICES.map((c) => ({ value: c.value, label: c.label, disabled: busy }))}
              value={mode}
              onChange={change}
            />
          ) : loadError ? null : (
            <Skeleton width={220} height={28} />
          )}
        </div>
      </div>
      {error ? (
        <p className="settings-update-error" role="alert">
          {error}
        </p>
      ) : null}
    </>
  );
}

/* Spec 91 REQ-WNS-033: Settings > Workbench > New spaces. */
export const NEW_SPACE_START: { value: NewSpaceSettings["start"]; label: string }[] = [
  { value: "agent_shell", label: "Agent + shell" },
  { value: "agent", label: "Agent" },
  { value: "shell", label: "Shell" },
];
export const NEW_SPACE_AGENTS: { value: NewSpaceSettings["agent"]; label: string }[] = [
  { value: "last", label: "Last used" },
  { value: "claude", label: "Claude Code" },
  { value: "agy", label: "Antigravity" },
  { value: "codex", label: "Codex" },
  { value: "shell", label: "Shell" },
];
export const NEW_SPACE_ACCOUNTS: { value: NewSpaceSettings["account"]; label: string }[] = [
  { value: "auto", label: "Most room" },
  { value: "last", label: "Last used" },
];

function NewSpaceSection() {
  const [settings, setSettings] = useState<NewSpaceSettings | null>(null);
  const [recent, setRecent] = useState<number | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    getNewSpaceSettings()
      .then((r) => alive && setSettings({ ...NEW_SPACE_DEFAULTS, ...r }))
      .catch((err) => alive && setLoadError(errorMessage(err)));
    getRecentFolders()
      .then((r) => alive && setRecent(r.folders?.length ?? 0))
      .catch(() => alive && setRecent(0));
    return () => {
      alive = false;
    };
  }, []);

  const change = (patch: Partial<NewSpaceSettings>) => {
    if (busy || !settings) return;
    const previous = settings;
    setSettings({ ...settings, ...patch });
    setBusy(true);
    setError("");
    setNewSpaceSettings(patch)
      .then((r) => setSettings({ ...NEW_SPACE_DEFAULTS, ...r }))
      .catch((err) => {
        setSettings(previous);
        setError(errorMessage(err));
      })
      .finally(() => setBusy(false));
  };

  const clear = () => {
    setError("");
    clearRecentFolders()
      .then(() => setRecent(0))
      .catch((err) => setError(errorMessage(err)));
  };

  const control = (node: ReactNode, width = 220) =>
    settings ? node : loadError ? null : <Skeleton width={width} height={28} />;

  return (
    <section className="sblock" aria-labelledby="settings-workbench-newspace-title">
      <h2 id="settings-workbench-newspace-title">New spaces</h2>
      {loadError ? (
        <p className="settings-update-error" role="alert">
          {loadError}
        </p>
      ) : null}
      <div className="srow">
        <div>
          <div className="t">Start a new space with</div>
          <div className="d">What New space (⇧⌘T) selects first. You can still pick another in the dialog; ⌘⏎ flips the shell beside the agent.</div>
        </div>
        <div className="settings-update-control settings-restore-control">
          {control(
            <Seg
              aria-label="Start a new space with"
              options={NEW_SPACE_START.map((c) => ({ value: c.value, label: c.label, disabled: busy }))}
              value={settings?.start ?? "agent"}
              onChange={(v) => change({ start: v as NewSpaceSettings["start"] })}
            />,
          )}
        </div>
      </div>
      <div className="srow">
        <div>
          <div className="t">Agent</div>
          <div className="d">Selected first in New space and ⌘T. Last used follows what you started last.</div>
        </div>
        <div className="settings-update-control">
          {control(
            <Select
              className="settings-newspace-select"
              aria-label="Agent"
              options={NEW_SPACE_AGENTS.map((c) => ({ value: c.value, label: c.label }))}
              value={settings?.agent ?? "last"}
              disabled={busy}
              onChange={(v) => change({ agent: v as NewSpaceSettings["agent"] })}
            />,
          )}
        </div>
      </div>
      <div className="srow">
        <div>
          <div className="t">Account</div>
          <div className="d">
            Which account Enter on an agent uses. Most room picks the signed-in account with the most left this week; Last used keeps the one you picked last. You can always pick another with →.
          </div>
        </div>
        <div className="settings-update-control">
          {control(
            <Select
              className="settings-newspace-select"
              aria-label="Account"
              options={NEW_SPACE_ACCOUNTS.map((c) => ({ value: c.value, label: c.label }))}
              value={settings?.account ?? "auto"}
              disabled={busy}
              onChange={(v) => change({ account: v as NewSpaceSettings["account"] })}
            />,
          )}
        </div>
      </div>
      <div className="srow">
        <div>
          <div className="t">Recent folders</div>
          <div className="d">
            New space lists the folders you started terminals in.{" "}
            {recent === null ? "" : recent === 1 ? "1 folder remembered." : recent + " folders remembered."}
          </div>
        </div>
        <div className="settings-update-control">
          <Button variant="secondary" size="sm" onClick={clear} disabled={!recent}>
            Clear list
          </Button>
        </div>
      </div>
      {error ? (
        <p className="settings-update-error" role="alert">
          {error}
        </p>
      ) : null}
    </section>
  );
}

/* Spec 71 REQ-WC-057a: Settings > Workbench > Dropped files. */
export const DROPPED_FILES_TITLE = "Dropped files";
export const DROPPED_FILES_DESCRIPTION =
  "Files uploaded from a browser, a phone, a pasted image or a screenshot thumbnail are kept in the Lana home folder. Older ones are deleted once a day.";
export const DROPPED_FILES_CHOICES: {
  value: string;
  keepDays: WorkbenchDropsKeepDays;
  label: string;
}[] = [
  { value: "7", keepDays: 7, label: "7 days" },
  { value: "30", keepDays: 30, label: "30 days" },
  { value: "90", keepDays: 90, label: "90 days" },
  { value: "0", keepDays: 0, label: "Forever" },
];

function DroppedFilesRow() {
  const [keepDays, setKeepDays] = useState<WorkbenchDropsKeepDays | null>(null);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    getWorkbenchDropsRetention()
      .then((r) => alive && setKeepDays(r.keep_days))
      .catch((err) => alive && setLoadError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, []);

  const change = (next: string) => {
    if (busy || keepDays === null || next === String(keepDays)) return;
    const choice = DROPPED_FILES_CHOICES.find((c) => c.value === next);
    if (!choice) return;
    const previous = keepDays;
    setKeepDays(choice.keepDays);
    setBusy(true);
    setError("");
    setWorkbenchDropsRetention(choice.keepDays)
      .then((r) => setKeepDays(r.keep_days))
      .catch((err) => {
        setKeepDays(previous);
        setError(errorMessage(err));
      })
      .finally(() => setBusy(false));
  };

  return (
    <>
      <div className="srow">
        <div>
          <div className="t">{DROPPED_FILES_TITLE}</div>
          <div className="d">{DROPPED_FILES_DESCRIPTION}</div>
        </div>
        <div className="settings-update-control settings-restore-control">
          {keepDays !== null ? (
            <Seg
              aria-label={DROPPED_FILES_TITLE}
              options={DROPPED_FILES_CHOICES.map((c) => ({ value: c.value, label: c.label, disabled: busy }))}
              value={String(keepDays)}
              onChange={change}
            />
          ) : loadError ? null : (
            <Skeleton width={220} height={28} />
          )}
        </div>
      </div>
      {loadError ? (
        <p className="settings-update-error" role="alert">
          {loadError}
        </p>
      ) : null}
      {error ? (
        <p className="settings-update-error" role="alert">
          {error}
        </p>
      ) : null}
    </>
  );
}

function DroppedFilesSection() {
  return (
    <section className="sblock" aria-labelledby="settings-workbench-drops-title">
      <h2 id="settings-workbench-drops-title">Dropped files</h2>
      <DroppedFilesRow />
    </section>
  );
}

export function SettingsWorkbenchPage() {
  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="workbench" />
      <SettingsPanel
        active="workbench"
        title="Workbench"
        description="New spaces, how terminal panes come back after a restart, the Workbench core, dropped files, and the agent hooks."
      >
        <NewSpaceSection />
        <section className="sblock" aria-labelledby="settings-workbench-restore-title">
          <h2 id="settings-workbench-restore-title">Restore</h2>
          <RestoreRow />
          {/* Spec 84 REQ-WBR-005: the core's version and Restart Workbench. */}
          <WorkbenchCoreRow />
        </section>
        <DroppedFilesSection />
        <AgentHookSection />
      </SettingsPanel>
    </main>
  );
}
