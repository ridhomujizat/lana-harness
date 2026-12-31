import { useCallback, useEffect, useId, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { errorMessage } from "../api/client";
import { listSessionJobs, stopSessionJob } from "../api/jobs";
import type { BackgroundJob } from "../api/jobs";
import { Ic } from "../ui/icons";
import { useSessionDevice } from "./session-device";
import { CodingAgentsTray } from "./coding-agent-tray";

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
  /* Spec 101: where the chat header shows the "N coding agents" button. */
  agentSlot?: HTMLElement | null;
  /* The Lana agent of this chat, for its name in the coding agent messages. */
  agentName?: string;
  /* Spec 95: skip polling and job actions when a remote laptop is offline. */
  offline?: boolean;
}

export function ComposerTray(props: ComposerTrayProps) {
  const device = useSessionDevice();
  const key = device ? device + "~" + props.sessionId : props.sessionId;
  // A slow request from a previous topic must not populate the current tray.
  return (
    <>
      <CodingAgentsTray
        key={"cga:" + key}
        chatId={props.sessionId}
        lanaAgent={props.agentName}
        agentSlot={props.agentSlot}
        offline={(props.offline ?? false) || Boolean(device)}
      />
      <SessionJobs key={key} {...props} />
    </>
  );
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

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  const runningCount = jobs.filter((job) => job.status === "running").length;
  const hasRunning = runningCount > 0;

  useEffect(() => {
    if (!hasRunning || offline) {
      return undefined;
    }
    const timer = window.setInterval(() => {
      void load();
    }, JOB_POLL_MS);
    return () => window.clearInterval(timer);
  }, [hasRunning, offline, load]);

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
    ? runningCount + (runningCount === 1 ? " background task" : " background tasks") + " running"
    : "Background";

  if (!jobs.length && !open && !loadError) return null;

  const summary = [
    runningCount && runningCount + " running",
    done && done + " completed",
    stopped && stopped + " stopped",
    failed && failed + " failed",
  ].filter(Boolean).join(", ");
  const toggle = taskSlot && jobs.length ? createPortal(
    <button
      type="button"
      className="cx-tasks"
      aria-expanded={open}
      aria-controls={open ? listId : undefined}
      aria-label={"Background tasks, " + summary}
      title={"Background tasks · " + summary}
      onClick={() => setOpen(!open)}
    >
      {hasRunning ? (
        <>
          <Ic name="loader-circle" className="cx-spin cx-run" size={15} />
          <span>{runningCount}<span className="cx-tasks-label"> running</span></span>
          {runningCount === 1 && longestRunning && (
            <span className="cx-tasks-time">· {ageText(longestRunning.started_at)}</span>
          )}
        </>
      ) : (
        <>
          <Ic
            name={failed ? "circle-alert" : stopped ? "layers" : "circle-check"}
            className={failed ? "cx-failed" : stopped ? "" : "cx-tasks-ok"}
            size={15}
          />
          <span className="cx-tasks-label">Tasks</span>
          <span className="cx-tasks-count">{finished.length}</span>
        </>
      )}
    </button>,
    taskSlot
  ) : null;

  const tray = toggle && !open && !loadError ? null : (
    <div className={"cx-tray" + (open ? " is-open" : "")}>
      <div className="cx-tray-headrow">
        <button
          type="button"
          className="cx-tray-head"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          aria-label={open ? "Close background tasks" : title}
          onClick={() => setOpen(!open)}
        >
          <Ic
            name={hasRunning && !toggle ? "loader-circle" : "layers"}
            size={15}
            className={hasRunning && !toggle ? "cx-spin cx-run" : ""}
          />
          <span className="cx-tray-title">{open && (toggle || !hasRunning) ? "Background tasks" : title}</span>
          {!open && longestRunning ? (
            <span className="cx-tray-elapsed">
              {runningCount > 1 ? "Longest " : ""}{ageText(longestRunning.started_at)}
            </span>
          ) : null}
          {!hasRunning && !open ? (
            <span className="cx-tray-sub">
              {done > 0 && <span>{done} done</span>}
              {stopped > 0 && <span>{stopped} stopped</span>}
              {failed > 0 && <span className="cx-failed">{failed} failed</span>}
            </span>
          ) : null}
          <Ic name={open ? "chevron-down" : "chevron-up"} size={15} className="cx-tray-chevron" />
        </button>
        {open && runningCount > 1 ? (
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
      {open ? (
        <div className="cx-tray-list" id={listId} role="list" aria-label="Background tasks">
          {!rows.length && !loadError ? (
            <p className="cx-tasks-empty" role="status">
              {loading ? "Loading tasks…" : "No background tasks in this session."}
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
                      size={13}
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
                      Logs <Ic name={logsOpen ? "chevron-up" : "chevron-down"} size={13} />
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

  // Keep the toolbar button mounted so it retains focus when toggled.
  return <>{toggle}{tray}</>;
}
