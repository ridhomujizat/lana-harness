import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  cancelDaemonRestart,
  daemonInfo,
  restartDaemon,
  waitForDaemonRestart,
} from "../api/daemon";
import type { DaemonInfo, DaemonTurn } from "../api/daemon";
import { ErrorDetails } from "../ui/ui";
import { Ic } from "../ui/icons";
import { Badge, Button, Modal, Skeleton } from "../ui/gr8r";

/* REQ-TFB-003: one restart flow for Settings > General and the Telegram
   connect step. start() posts the restart (API-TFB-002); a draining answer
   keeps the waiting state with the running tasks and a live countdown while
   the owner can force the restart or cancel it. The daemon's drain waits 60 s
   for running turns (cmd/lana/drain.go). */

const DRAIN_POLL_MS = 1500;
const DRAIN_GRACE_MS = 30000;
const DEFAULT_DRAIN_MS = 60000;

export type RestartPhase = "idle" | "restarting" | "waiting";

export interface DaemonRestartOptions {
  onRestarted?: () => void;
  onError?: (error: unknown) => void;
}

export interface DaemonRestartController {
  phase: RestartPhase;
  busy: boolean;
  runningTurns: number;
  tasks: DaemonTurn[];
  liveTurnIds: string[];
  secondsLeft: number;
  error: string;
  details: unknown[];
  start: (previousStartedAt: number, tasks?: DaemonTurn[]) => Promise<void>;
  force: (previousStartedAt?: number) => Promise<void>;
  cancel: () => Promise<void>;
}

export function useDaemonRestart(
  options: DaemonRestartOptions = {}
): DaemonRestartController {
  const [phase, setPhase] = useState<RestartPhase>("idle");
  const [busy, setBusy] = useState(false);
  const [runningTurns, setRunningTurns] = useState(0);
  const [tasks, setTasks] = useState<DaemonTurn[]>([]);
  const [liveTurnIds, setLiveTurnIds] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [details, setDetails] = useState<unknown[]>([]);
  const [now, setNow] = useState(() => Date.now());
  /* The deadline is mirrored in state so the countdown can render without
     reading a ref during render. */
  const [deadline, setDeadline] = useState(0);

  const optionsRef = useRef(options);
  useEffect(() => {
    optionsRef.current = options;
  });

  const previousRef = useRef(0);
  const deadlineRef = useRef(0);
  const doneRef = useRef(false);

  const setFailure = useCallback((failure: unknown) => {
    setError(errorMessage(failure));
    setDetails(failure instanceof ApiError ? failure.details : []);
  }, []);

  const reset = useCallback(() => {
    doneRef.current = false;
    deadlineRef.current = 0;
    setDeadline(0);
    setRunningTurns(0);
    setTasks([]);
    setLiveTurnIds([]);
    setPhase("idle");
  }, []);

  const complete = useCallback(() => {
    if (doneRef.current) {
      return;
    }
    doneRef.current = true;
    deadlineRef.current = 0;
    setDeadline(0);
    setRunningTurns(0);
    setTasks([]);
    setLiveTurnIds([]);
    setPhase("idle");
    const handler = optionsRef.current.onRestarted;
    if (handler) {
      handler();
    }
  }, []);

  const fail = useCallback(
    (failure: unknown) => {
      doneRef.current = false;
      setFailure(failure);
      setPhase("idle");
      const handler = optionsRef.current.onError;
      if (handler) {
        handler(failure);
      }
    },
    [setFailure]
  );

  /* API-TFB-002: while draining, poll GET /v1/daemon for the running tasks
     and the deadline. The daemon is back when its started_at changed. */
  const pollDrain = useCallback(async () => {
    if (deadlineRef.current > 0 && Date.now() > deadlineRef.current + DRAIN_GRACE_MS) {
      fail(new ApiError(0, "timeout", "The restart did not finish."));
      return;
    }
    let info: DaemonInfo;
    try {
      info = await daemonInfo();
    } catch {
      /* The daemon is down while it restarts; keep polling. */
      return;
    }
    if (info.restart && typeof info.restart.deadline === "number" && info.restart.deadline > 0) {
      deadlineRef.current = info.restart.deadline;
      setDeadline(info.restart.deadline);
      setNow(Date.now());
    }
    if (Array.isArray(info.running_turns)) {
      const turns = info.running_turns;
      setRunningTurns(turns.length);
      setLiveTurnIds(turns.map((turn) => (turn && turn.session_id) || ""));
      setTasks((current) => (current.length > 0 ? current : turns));
    }
    if (info.started_at && info.started_at !== previousRef.current) {
      complete();
      return;
    }
    if (info.restart && info.restart.state === "idle") {
      /* Another tab aborted the drain; nothing is pending here. */
      reset();
    }
  }, [complete, fail, reset]);

  useEffect(() => {
    if (phase !== "waiting") {
      return undefined;
    }
    const tick = setInterval(() => setNow(Date.now()), 1000);
    const poll = setInterval(() => {
      void pollDrain();
    }, DRAIN_POLL_MS);
    return () => {
      clearInterval(tick);
      clearInterval(poll);
    };
  }, [phase, pollDrain]);

  const start = useCallback(
    async (previousStartedAt: number, initialTasks?: DaemonTurn[]) => {
      doneRef.current = false;
      previousRef.current = Number(previousStartedAt) || 0;
      const initial = Array.isArray(initialTasks) ? initialTasks.slice() : [];
      setTasks(initial);
      setLiveTurnIds(initial.map((turn) => (turn && turn.session_id) || ""));
      setBusy(true);
      setError("");
      setDetails([]);
      try {
        const outcome = await restartDaemon(false);
        if (outcome.restart === "draining") {
          const deadline =
            typeof outcome.deadline === "number" && outcome.deadline > 0
              ? outcome.deadline
              : Date.now() + DEFAULT_DRAIN_MS;
          deadlineRef.current = deadline;
          setDeadline(deadline);
          setRunningTurns(Number(outcome.running_turns) || initial.length);
          setNow(Date.now());
          setPhase("waiting");
          return;
        }
        setPhase("restarting");
        await waitForDaemonRestart(previousRef.current);
        complete();
      } catch (failure) {
        fail(failure);
      } finally {
        setBusy(false);
      }
    },
    [complete, fail]
  );

  const force = useCallback(
    async (previousStartedAt?: number) => {
      if (previousStartedAt !== undefined) {
        previousRef.current = Number(previousStartedAt) || 0;
      }
      setBusy(true);
      setError("");
      setDetails([]);
      try {
        await restartDaemon(true);
        setPhase("restarting");
        await waitForDaemonRestart(previousRef.current);
        complete();
      } catch (failure) {
        fail(failure);
      } finally {
        setBusy(false);
      }
    },
    [complete, fail]
  );

  const cancel = useCallback(async () => {
    if (phase !== "waiting") {
      reset();
      return;
    }
    setBusy(true);
    setError("");
    setDetails([]);
    try {
      await cancelDaemonRestart();
      reset();
    } catch (failure) {
      /* A 409 invalid_state means the restart already started or is not
         pending; the error text tells the owner. */
      setFailure(failure);
    } finally {
      setBusy(false);
    }
  }, [phase, reset, setFailure]);

  const secondsLeft =
    deadline > 0 ? Math.max(0, Math.ceil((deadline - now) / 1000)) : 0;

  return {
    phase,
    busy,
    runningTurns,
    tasks,
    liveTurnIds,
    secondsLeft,
    error,
    details,
    start,
    force,
    cancel,
  };
}

function RestartError({ message, details }: { message: string; details: unknown[] }) {
  return (
    <div className="alert danger" role="alert">
      <Ic name="circle-alert" size={15} />
      <div className="grow">
        <p className="settings-alert-msg">{message}</p>
        <ErrorDetails details={details} />
      </div>
    </div>
  );
}

function TaskPill({ done }: { done: boolean }) {
  return done ? (
    <Badge tone="green" dot className="restart-pill">
      Done
    </Badge>
  ) : (
    <Badge tone="violet" dot className="restart-pill">
      Working
    </Badge>
  );
}

export interface RestartDaemonDialogProps {
  controller: DaemonRestartController;
  onClose: () => void;
  /* The Telegram connect step starts the restart itself, so it shows the
     dialog only while a restart is waiting. */
  confirmFirst?: boolean;
}

export function RestartDaemonDialog({
  controller,
  onClose,
  confirmFirst = true,
}: RestartDaemonDialogProps) {
  const [info, setInfo] = useState<DaemonInfo | null>(null);
  const [loading, setLoading] = useState(confirmFirst);
  const [loadError, setLoadError] = useState("");
  const [loadDetails, setLoadDetails] = useState<unknown[]>([]);

  useEffect(() => {
    if (!confirmFirst) {
      return undefined;
    }
    let alive = true;
    daemonInfo()
      .then((value) => {
        if (!alive) {
          return;
        }
        setInfo(value);
        setLoading(false);
      })
      .catch((failure: unknown) => {
        if (!alive) {
          return;
        }
        setLoadError(errorMessage(failure));
        setLoadDetails(failure instanceof ApiError ? failure.details : []);
        setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [confirmFirst]);

  if (!confirmFirst && controller.phase === "idle") {
    return null;
  }

  if (controller.phase === "waiting") {
    return (
      <Modal
        title="Waiting to restart"
        className="restart-dialog"
        dismissible={false}
        onClose={onClose}
        footer={
          <>
            <Button
              variant="secondary"
              disabled={controller.busy}
              onClick={() => {
                void controller.cancel();
              }}
            >
              Cancel restart
            </Button>
            <span className="sp" />
            <Button
              variant="danger"
              disabled={controller.busy}
              loading={controller.busy}
              onClick={() => {
                void controller.force();
              }}
            >
              Restart now
            </Button>
          </>
        }
      >
        <div className="settings-dialog-form">
          <p className="restart-lead">
            Lana restarts when these tasks finish, or in 1 minute at most. You
            can send new messages once Lana is back.
          </p>
          {controller.tasks.length > 0 ? (
            <ul className="restart-tasks" aria-label="Tasks before restart">
              {controller.tasks.map((task, index) => {
                const running = controller.liveTurnIds.includes(
                  (task && task.session_id) || ""
                );
                return (
                  <li
                    key={((task && task.session_id) || "task") + ":" + index}
                    className="restart-task"
                  >
                    <TaskPill done={!running} />
                    <span className="restart-task-name">
                      {(task && task.title) || "Untitled session"}
                    </span>
                  </li>
                );
              })}
            </ul>
          ) : null}
          <p
            className="restart-time"
            role="status"
            aria-live="polite"
            aria-atomic="true"
          >
            {controller.secondsLeft} s left
          </p>
          {controller.error ? (
            <RestartError
              message={controller.error}
              details={controller.details}
            />
          ) : null}
        </div>
      </Modal>
    );
  }

  if (controller.phase === "restarting") {
    return (
      <Modal
        title="Restarting Lana"
        className="restart-dialog"
        dismissible={false}
        onClose={onClose}
      >
        <div className="settings-dialog-form">
          <p className="restart-lead">
            Waiting for Lana to come back. This page reconnects when Lana is
            back.
          </p>
        </div>
      </Modal>
    );
  }

  const turns =
    info && Array.isArray(info.running_turns) ? info.running_turns : [];
  const supported = !info || info.restart_supported;
  const hasTurns = turns.length > 0;
  const count = turns.length;

  return (
    <Modal
      title="Restart Lana?"
      className="restart-dialog"
      dismissible={!controller.busy}
      onClose={onClose}
      footer={
        hasTurns ? (
          <>
            <Button
              variant="secondary"
              disabled={controller.busy}
              onClick={onClose}
            >
              Cancel
            </Button>
            <span className="sp" />
            <Button
              variant="primary"
              disabled={controller.busy || loading || !info || !supported}
              loading={controller.busy}
              onClick={() => {
                void controller.start(info ? info.started_at : 0, turns);
              }}
            >
              Wait and restart
            </Button>
          </>
        ) : (
          <>
            <span className="sp" />
            <Button
              variant="secondary"
              disabled={controller.busy}
              onClick={onClose}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              disabled={controller.busy || loading || !info || !supported}
              loading={controller.busy}
              onClick={() => {
                void controller.start(info ? info.started_at : 0, turns);
              }}
            >
              Restart Lana
            </Button>
          </>
        )
      }
    >
      <div className="settings-dialog-form">
        {loading ? (
          <div className="settings-dialog-loading" aria-busy="true">
            <span className="sr">Checking Lana…</span>
            <Skeleton width="60%" height={12} />
          </div>
        ) : null}
        {loadError ? (
          <RestartError message={loadError} details={loadDetails} />
        ) : null}
        {info ? (
          hasTurns ? (
            <>
              <p className="restart-lead">
                {count === 1
                  ? "1 task is still running. Lana can wait up to 1 minute for it to finish. If it is still running after that, it is stopped."
                  : count +
                    " tasks are still running. Lana can wait up to 1 minute for them to finish. Tasks still running after that are stopped."}
              </p>
              <ul className="restart-tasks" aria-label="Running tasks">
                {turns.map((turn, index) => (
                  <li
                    key={((turn && turn.session_id) || "task") + ":" + index}
                    className="restart-task"
                  >
                    <TaskPill done={false} />
                    <span className="restart-task-name">
                      {(turn && turn.title) || "Untitled session"}
                    </span>
                  </li>
                ))}
              </ul>
              <p className="restart-force">
                <button
                  type="button"
                  className="restart-danger-link"
                  disabled={controller.busy}
                  onClick={() => {
                    void controller.force(info.started_at);
                  }}
                >
                  Restart now
                </button>
                <span>stops the running tasks</span>
              </p>
            </>
          ) : (
            <p className="restart-lead">
              Lana restarts in place. This page reconnects when Lana is back.
            </p>
          )
        ) : null}
        {info && !supported ? (
          <p className="settings-warning-text">
            Restarting from the browser is not supported on this platform.
          </p>
        ) : null}
        {controller.error ? (
          <RestartError
            message={controller.error}
            details={controller.details}
          />
        ) : null}
      </div>
    </Modal>
  );
}
