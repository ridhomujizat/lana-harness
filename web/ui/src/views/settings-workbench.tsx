import { useEffect, useState } from "react";

import { errorMessage } from "../api/client";
import { getWorkbenchRestore, setWorkbenchRestore, type WorkbenchRestoreMode } from "../api/workbench";
import { Seg, Skeleton } from "../ui/gr8r";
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

export function SettingsWorkbenchPage() {
  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="workbench" />
      <SettingsPanel
        active="workbench"
        title="Workbench"
        description="How terminal panes come back after a restart, the Workbench core, and the agent hooks."
      >
        <section className="sblock" aria-labelledby="settings-workbench-restore-title">
          <h2 id="settings-workbench-restore-title">Restore</h2>
          <RestoreRow />
          {/* Spec 84 REQ-WBR-005: the core's version and Restart Workbench. */}
          <WorkbenchCoreRow />
        </section>
        <AgentHookSection />
      </SettingsPanel>
    </main>
  );
}
