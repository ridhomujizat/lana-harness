import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage } from "../api/client";
import { formatLastSeen } from "../api/devices";
import { getMemorySync, putMemorySync, syncMemoryNow } from "../api/memory-sync";
import type {
  MemorySyncChange,
  MemorySyncDevice,
  MemorySyncHeld,
  MemorySyncProject,
  MemorySyncState,
  MemorySyncStatus,
} from "../api/memory-sync";
import { Badge, Button, Skeleton, Toggle } from "../ui/gr8r";
import type { BadgeProps } from "../ui/gr8r";
import { noteHref, projectHref } from "./knowledge-shared";
import { Alert } from "./settings-pages";

/* Spec 97 REQ-MSY-020 to 023: the switches and the state of shared memory sync.
   Settings › Devices mounts it only while a laptop is linked. */

const POLL_MS = 5000;

const STATES: Record<MemorySyncState, { label: string; tone: BadgeProps["tone"] }> = {
  synced: { label: "Synced", tone: "green" },
  pending: { label: "Pending", tone: "amber" },
  offline: { label: "Offline", tone: "gray" },
  conflict: { label: "Conflict", tone: "red" },
};

const HELD: { reason: MemorySyncHeld["reason"]; one: string; many: string }[] = [
  {
    reason: "credential",
    one: "looks like it holds a password or key",
    many: "look like they hold a password or key",
  },
  {
    reason: "invalid",
    one: "has no valid header",
    many: "have no valid header",
  },
];

function useMemorySync() {
  const [data, setData] = useState<MemorySyncStatus>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const acting = useRef(false);
  /* Only the newest answer counts, so a slow poll never undoes a switch. */
  const latest = useRef(0);

  const run = useCallback(async (ask: () => Promise<MemorySyncStatus>) => {
    const mine = ++latest.current;
    try {
      const next = await ask();
      if (mine !== latest.current) return;
      setData(next);
      setError("");
    } catch (failure) {
      if (mine === latest.current) setError(errorMessage(failure));
    }
  }, []);

  useEffect(() => {
    const poll = () => {
      if (!document.hidden && !acting.current) void run(getMemorySync);
    };
    poll();
    const timer = window.setInterval(poll, POLL_MS);
    document.addEventListener("visibilitychange", poll);
    return () => {
      latest.current += 1;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [run]);

  const act = async (ask: () => Promise<MemorySyncStatus>) => {
    acting.current = true;
    setBusy(true);
    await run(ask);
    acting.current = false;
    setBusy(false);
  };

  return {
    data,
    error,
    busy,
    change: (change: MemorySyncChange) => act(() => putMemorySync(change)),
    syncNow: () => act(async () => {
      await syncMemoryNow();
      return getMemorySync();
    }),
  };
}

function DeviceState({ device }: { device: MemorySyncDevice }) {
  const state = STATES[device.state] || { label: device.state, tone: "gray" };
  const last = formatLastSeen(device.last_sync);
  return (
    <li className={device.message ? "is-full" : undefined}>
      <span>{device.name}</span>
      <Badge tone={state.tone}>{state.label}</Badge>
      {device.message ? <span>{device.message}</span> : null}
      {last ? (
        <span>{device.state === "synced" ? last : "Last sync " + last}</span>
      ) : device.message ? null : (
        <span>Never synced</span>
      )}
    </li>
  );
}

function ProjectRow({ project, enabled, busy, onSwitch }: {
  project: MemorySyncProject;
  enabled: boolean;
  busy: boolean;
  onSwitch: (sync: boolean) => void;
}) {
  const on = enabled && project.sync;
  const devices = project.devices || [];
  const conflicts = project.conflicts || [];
  /* With sync off the laptops differ only in how many changes wait. */
  const [behind] = [...devices].sort((a, b) => b.pending - a.pending);
  return (
    <li className="mdv-sync-row" aria-label={project.id}>
      <a className="mdv-sync-name" href={projectHref(project.id)}>{project.id}</a>
      <div className="mdv-sync-state">
        {on ? (
          <ul className="mdv-sync-devices">
            {devices.map((device) => <DeviceState key={device.id} device={device} />)}
          </ul>
        ) : (
          <p>
            <Badge tone="gray">Not in sync</Badge>{" "}
            {behind?.message || "Sync is off. Changes stay on this laptop."}
          </p>
        )}
        {conflicts.length > 0 ? (
          <p>
            Open to choose:{" "}
            {conflicts.map((note, index) => (
              <span key={note.id}>
                {index > 0 ? ", " : ""}
                <a href={noteHref(project.id, note.id)}>{note.description || note.id}</a>
              </span>
            ))}
          </p>
        ) : null}
        {HELD.map(({ reason, one, many }) => {
          const ids = (project.held || []).filter((note) => note.reason === reason).map((note) => note.id);
          if (ids.length === 0) return null;
          return (
            <p key={reason}>
              {ids.length === 1
                ? "1 note stays on this laptop because it " + one + ": "
                : ids.length + " notes stay on this laptop because they " + many + ": "}
              {ids.join(", ")}
            </p>
          );
        })}
      </div>
      <Toggle
        checked={project.sync}
        disabled={busy || !enabled}
        aria-label={"Sync " + project.id}
        onChange={onSwitch}
      />
    </li>
  );
}

export function MemorySyncPanel() {
  const { data, error, busy, change, syncNow } = useMemorySync();
  const projects = data?.projects || [];
  const canSync = Boolean(data?.enabled && projects.some((project) => project.sync));
  return (
    <section className="sblock" aria-labelledby="mdv-memory-title">
      <div className="settings-card-head">
        <div>
          <h2 id="mdv-memory-title">Shared memory</h2>
          <p>
            Notes that your coding agents and Lana share in a project. Linked laptops keep them the same by themselves,
            also while they are not connected above. Connect Claude Code, Codex and Antigravity in{" "}
            <a href="#/settings/hooks">Settings › Hooks</a>.
          </p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          icon="refresh-cw"
          disabled={busy || !canSync}
          onClick={() => void syncNow()}
        >
          Sync now
        </Button>
      </div>
      {error ? <Alert tone="danger" message={error} /> : null}
      {data ? (
        <div className="mdv-list">
          <div className="mdv-row mdv-sync-all">
            <div className="mdv-toggle-text">
              <strong>Sync shared memory</strong>
              <span>
                {data.enabled
                  ? "This laptop sends and receives notes. A project syncs when both laptops share it under the same name."
                  : "Sync is off, so this laptop is not in sync. Notes are not sent or received, and changes wait here until you turn it on."}
              </span>
            </div>
            <Toggle
              checked={data.enabled}
              disabled={busy}
              aria-label="Sync shared memory"
              onChange={(enabled) => void change({ enabled })}
            />
          </div>
          {projects.length === 0 ? (
            <div className="mdv-row">
              <p className="mdv-help">
                No shared projects on this laptop yet. Run <code>lana memory init</code> in a project folder to make one.
              </p>
            </div>
          ) : (
            <ul className={"mdv-sync-list" + (data.enabled ? "" : " is-off")} aria-label="Shared projects">
              {projects.map((project) => (
                <ProjectRow
                  key={project.id}
                  project={project}
                  enabled={data.enabled}
                  busy={busy}
                  onSwitch={(sync) => void change({ project: project.id, sync })}
                />
              ))}
            </ul>
          )}
        </div>
      ) : error ? null : (
        <div className="settings-card-body">
          <Skeleton height={96} />
        </div>
      )}
    </section>
  );
}
