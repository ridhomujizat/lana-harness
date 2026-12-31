import { useCallback, useEffect, useId, useMemo, useState } from "react";
import { useVisibleActivity } from "../lib/use-visible-activity";
import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import { errorMessage } from "../api/client";
import { listSessionJobs, stopSessionJob } from "../api/jobs";
import type { BackgroundJob } from "../api/jobs";
import { Ic } from "../ui/icons";
import { useSessionDevice } from "./session-device";

/* REQ-JBN-021/022: show running jobs first and refresh on live events.
   Poll only while work is in progress. */
const JOB_POLL_MS = 3000;

function ageText(fromMs: number, toMs?: number | null): string {
  const seconds = Math.floor(Math.max(0, (toMs || Date.now()) - fromMs) / 1000);
  if (seconds < 60) {
    return seconds + "s";
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return minutes + "m";
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return hours + "h";
  }
  return Math.floor(hours / 24) + "d";
}

function jobIcon(job: BackgroundJob): { name: string; tone: string } {
  if (job.status === "running") {
    return { name: "loader-circle", tone: "running" };
  }
  if (job.status === "killed") {
    return { name: "square", tone: "stopped" };
  }
  return job.exit_code === 0
    ? { name: "circle-check", tone: "ok" }
    : { name: "circle-x", tone: "err" };
}

function jobMeta(job: BackgroundJob): string {
  if (job.status === "running") {
    return "Running · " + ageText(job.started_at);
  }
  const label = job.status === "killed" ? "Stopped" : job.exit_code === 0 ? "Completed" : "Failed";
  return label + (job.ended_at ? " · " + ageText(job.ended_at) + " ago" : "");
}

function jobDetails(job: BackgroundJob): string {
  if (job.status === "running") return job.pid ? "PID " + job.pid : "";
  return job.status === "killed" ? "" : "Exit code " + job.exit_code;
}

/* The composer's button of one tray: an icon and a count. The tooltip and
   the open tray hold the words (owner, 2026-12-30). */
export function TrayButton(props: {
  icon: string;
  count: number;
  tone: "is-running" | "is-failed" | "";
  label: string;
  summary: string;
  open: boolean;
  listId: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      className={"cx-tasks " + props.tone}
      aria-expanded={props.open}
      aria-controls={props.open ? props.listId : undefined}
      aria-label={props.label + ", " + props.summary}
      data-tip={props.label + " · " + props.summary}
      onClick={props.onClick}
    >
      <Ic name={props.icon} size={16} />
      <span>{props.count}</span>
    </button>
  );
}

/* An open tray unfolds above the field and folds back (owner, 2026-12-30). */
const FOLD_MS = 180;

/* True while the tray is open and while it folds back. */
export function useFold(open: boolean): boolean {
  const [mounted, setMounted] = useState(open);
  if (open && !mounted) setMounted(true);
  useEffect(() => {
    if (open || !mounted) return undefined;
    const timer = window.setTimeout(() => setMounted(false), FOLD_MS);
    return () => window.clearTimeout(timer);
  }, [open, mounted]);
  return mounted;
}

export function Fold({ open, children }: { open: boolean; children: ReactNode }) {
  return (
    <div className={"cx-fold" + (open ? "" : " is-closing")} inert={!open} aria-hidden={!open || undefined}>
      <div>{children}</div>
    </div>
  );
}

/* "1 running · 3 finished", beside the title of an open tray. */
export function TrayCounts({ parts }: { parts: string[] }) {
  return (
    <span className="cx-tray-sub">
      {parts.map((part) => (
        <span key={part}>{part}</span>
      ))}
    </span>
  );
}

export interface ComposerTrayProps {
  /* Without a session, /tasks opens an empty list. */
  sessionId: string;
  /* REQ-JBN-022: bumped by the session stream on a tool/result or a job
     notice, so a job started mid-visit appears without a reload. */
  refreshKey?: number;
  /* The task panel can be opened from outside (the /tasks command). */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /* Room composers use a single toolbar control for running and finished tasks. */
  taskSlot?: HTMLElement | null;
  /* Spec 95: skip polling and job actions when a remote laptop is offline. */
  offline?: boolean;
}

export function ComposerTray(props: ComposerTrayProps) {
  const device = useSessionDevice();
  const key = device ? device + "~" + props.sessionId : props.sessionId;
  // A slow request from a previous topic must not populate the current tray.
  return <SessionJobs key={key} {...props} />;
}

function SessionJobs({
  sessionId,
  refreshKey = 0,
  open: openProp,
  onOpenChange,
  taskSlot,
  offline = false,
}: ComposerTrayProps) {
  const device = useSessionDevice();
  const listId = useId();
  const [jobs, setJobs] = useState<BackgroundJob[]>([]);
  const [loading, setLoading] = useState(Boolean(sessionId));
  const [openState, setOpenState] = useState(false);
  const [openLogs, setOpenLogs] = useState<string[]>([]);
  const [stopping, setStopping] = useState<string[]>([]);
  const [stopErrors, setStopErrors] = useState<Record<string, string>>({});
  const [loadError, setLoadError] = useState("");
  const open = openProp === undefined ? openState : openProp;
  const mounted = useFold(open);

  function setOpen(next: boolean) {
    if (openProp === undefined) {
      setOpenState(next);
    }
    if (onOpenChange) {
      onOpenChange(next);
    }
  }

  const load = useCallback(async () => {
    if (!sessionId) {
      setJobs([]);
      return;
    }
    if (offline) {
      return;
    }
    try {
      const list = await (device ? listSessionJobs(sessionId, device) : listSessionJobs(sessionId));
      setJobs(Array.isArray(list) ? list : []);
      setLoadError("");
    } catch (failure: unknown) {
      setLoadError(errorMessage(failure));
    } finally {
      setLoading(false);
    }
  }, [sessionId, device, offline]);

  const visible = useVisibleActivity(!!sessionId && !offline);
  useEffect(() => {
    if (visible) void load();
  }, [load, refreshKey, visible]);

  const runningCount = jobs.filter((job) => job.status === "running").length;
  const hasRunning = runningCount > 0;

  useEffect(() => {
    if (!hasRunning || !visible) {
      return undefined;
    }
    const timer = window.setInterval(() => {
      void load();
    }, JOB_POLL_MS);
    return () => window.clearInterval(timer);
  }, [hasRunning, visible, load]);

  /* Running jobs first, then ended, each newest first. */
  const rows = useMemo(
    () =>
      jobs.slice().sort((left, right) => {
        const leftRank = left.status === "running" ? 0 : 1;
        const rightRank = right.status === "running" ? 0 : 1;
        if (leftRank !== rightRank) {
          return leftRank - rightRank;
        }
        return right.started_at - left.started_at;
      }),
    [jobs]
  );
  const finished = rows.slice(runningCount);
  const failed = finished.filter((job) => job.status !== "killed" && job.exit_code !== 0).length;
  const stopped = finished.filter((job) => job.status === "killed").length;
  const done = finished.length - failed - stopped;

  function toggleLogs(jobId: string) {
    setOpenLogs((current) =>
      current.includes(jobId)
        ? current.filter((id) => id !== jobId)
        : current.concat([jobId])
    );
  }

  async function stop(jobId: string) {
    if (offline) {
      return;
    }
    setStopping((current) =>
      current.includes(jobId) ? current : current.concat([jobId])
    );
    setStopErrors((current) => {
      const next = { ...current };
      delete next[jobId];
      return next;
    });
    try {
      const stopped = await (device
        ? stopSessionJob(sessionId, jobId, device)
        : stopSessionJob(sessionId, jobId));
      setJobs((current) =>
        current.map((job) => (job.id === jobId ? stopped : job))
      );
    } catch (failure: unknown) {
      setStopErrors((current) => ({
        ...current,
        [jobId]: errorMessage(failure),
      }));
    } finally {
      setStopping((current) => current.filter((id) => id !== jobId));
    }
  }

  async function stopAll() {
    for (const job of rows) {
      if (job.status === "running") await stop(job.id);
    }
  }

  const longestRunning = rows[runningCount - 1];
  const title = hasRunning
    ? runningCount + (runningCount === 1 ? " background job" : " background jobs") + " running"
    : "Background";

  if (!jobs.length && !mounted && !loadError) return null;

  const counts = [
    runningCount && runningCount + " running",
    done && done + " completed",
    stopped && stopped + " stopped",
    failed && failed + " failed",
  ].filter((part): part is string => Boolean(part));
  const summary = counts.join(", ");
  const toggle = taskSlot && jobs.length ? createPortal(
    <TrayButton
      icon="square-terminal"
      count={runningCount || finished.length}
      tone={hasRunning ? "is-running" : failed ? "is-failed" : ""}
      label="Background jobs"
      summary={summary}
      open={open}
      listId={listId}
      onClick={() => setOpen(!open)}
    />,
    taskSlot
  ) : null;

  /* A tray that folds back keeps its list until it is gone. */
  const listed = toggle ? mounted : open;
  const body = (
    <div className={"cx-tray" + (listed ? " is-open" : "")}>
      <div className="cx-tray-headrow">
        <button
          type="button"
          className="cx-tray-head"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          aria-label={open ? "Close background jobs" : title}
          onClick={() => setOpen(!open)}
        >
          <Ic
            name={toggle ? "square-terminal" : hasRunning ? "loader-circle" : "layers"}
            size={16}
            className={hasRunning && !toggle ? "cx-spin cx-run" : ""}
          />
          <span className="cx-tray-title">{listed && (toggle || !hasRunning) ? "Background jobs" : title}</span>
          {listed && toggle ? <TrayCounts parts={counts} /> : null}
          {!listed && longestRunning ? (
            <span className="cx-tray-elapsed">
              {runningCount > 1 ? "Longest " : ""}{ageText(longestRunning.started_at)}
            </span>
          ) : null}
          {!hasRunning && !listed ? (
            <span className="cx-tray-sub">
              {done > 0 && <span>{done} done</span>}
              {stopped > 0 && <span>{stopped} stopped</span>}
              {failed > 0 && <span className="cx-failed">{failed} failed</span>}
            </span>
          ) : null}
          <Ic name={listed ? "chevron-down" : "chevron-up"} size={16} className="cx-tray-chevron" />
        </button>
        {listed && runningCount > 1 ? (
          <button
            type="button"
            className="cx-job-btn cx-job-stop"
            disabled={stopping.length > 0}
            onClick={() => void stopAll()}
          >
            Stop all
          </button>
        ) : null}
      </div>
      {loadError ? (
        <div className="cx-tray-error">
          <span role="alert">{loadError}</span>
          <button type="button" className="cx-job-btn" onClick={() => void load()}>Retry</button>
        </div>
      ) : null}
      {listed ? (
        <div className="cx-tray-list" id={listId} role="list" aria-label="Background jobs">
          {!rows.length && !loadError ? (
            <p className="cx-tasks-empty" role="status">
              {loading ? "Loading tasks…" : "No background jobs in this session."}
            </p>
          ) : null}
          {rows.map((job, index) => {
            const logsId = listId + "-" + job.id;
            const commandId = logsId + "-command";
            const logsOpen = openLogs.includes(job.id);
            const busy = stopping.includes(job.id);
            const icon = jobIcon(job);
            const details = jobDetails(job);
            return (
              <div key={job.id} role="listitem">
                {hasRunning && index === runningCount ? <div className="cx-group">Finished</div> : null}
                <div className={"cx-job" + (logsOpen ? " is-open" : "") + (job.status === "running" ? "" : " is-done")}>
                  <div className="cx-job-head">
                    <Ic
                      name={icon.name}
                      size={14}
                      className={"cx-job-ico tone-" + icon.tone + (icon.tone === "running" ? " cx-spin" : "")}
                    />
                    <div className="cx-job-detail">
                      <span className="cx-job-cmd" id={commandId} title={job.command}>{job.command}</span>
                      <span className={"cx-job-meta tone-" + icon.tone}>{jobMeta(job)}</span>
                    </div>
                    <button
                      type="button"
                      className={"cx-job-btn" + (logsOpen ? " is-on" : "")}
                      aria-expanded={logsOpen}
                      aria-controls={logsOpen ? logsId : undefined}
                      aria-describedby={commandId}
                      onClick={() => toggleLogs(job.id)}
                    >
                      Logs <Ic name={logsOpen ? "chevron-up" : "chevron-down"} size={14} />
                    </button>
                    {job.status === "running" ? (
                      <button
                        type="button"
                        className="cx-job-btn cx-job-stop"
                        aria-describedby={commandId}
                        disabled={busy}
                        onClick={() => void stop(job.id)}
                      >
                        {busy ? "Stopping…" : "Stop"}
                      </button>
                    ) : null}
                  </div>
                  {logsOpen ? (
                    <div id={logsId}>
                      <pre className="cx-job-log" tabIndex={0}>{job.tail || "No output yet."}</pre>
                      {details && <div className="cx-job-logfoot">{details}</div>}
                    </div>
                  ) : null}
                  {stopErrors[job.id] ? (
                    <p className="cx-job-error" role="alert">
                      {stopErrors[job.id]}
                    </p>
                  ) : null}
                </div>
              </div>
            );
          })}
        </div>
      ) : null}
    </div>
  );

  const tray = !toggle ? body : mounted || loadError ? <Fold open={open || Boolean(loadError)}>{body}</Fold> : null;

  // Keep the toolbar button mounted so it retains focus when toggled.
  return <>{toggle}{tray}</>;
}
