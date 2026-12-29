import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  createTask,
  decideTask,
  getOrchestrationSettings,
  isCursorExpired,
  isStale,
  isTasksUnavailable,
  listTaskEvents,
  listTasks,
  runTaskAction,
  scopeKey,
} from "../api/orchestration";
import type { ActionInput, NewTask, StageAssignment, Task, TaskDecision, TaskEvent, TaskScope } from "../api/orchestration";
import { watchVisibility } from "../api/visibility";
import { taskLook } from "./task-model";
import { setScopeProfiles } from "./task-profiles";

/* Spec 99: the live tasks of one project or Workbench space. A snapshot gives
   the state, the event cursor says when to read it again. The daemon is the
   only source: nothing here guesses the result of an action. */

export type FeedStatus = "idle" | "loading" | "ready" | "error" | "unavailable";

export interface TaskFeed {
  scope: TaskScope | null;
  status: FeedStatus;
  /* Why the first load failed. */
  error: string;
  /* The tasks shown are the last known ones; the connection is lost. */
  stale: boolean;
  tasks: Task[];
  events: TaskEvent[];
  refresh: () => void;
  create: (input: NewTask) => Promise<Task>;
  act: (task: Task, input: ActionInput & { preview_id?: string }) => Promise<Task>;
  decide: (task: Task, decision: TaskDecision, response: string, comment?: string, agent?: string, assignments?: StageAssignment[]) => Promise<Task>;
}

const POLL_DELAY = 2000;
const MAX_RETRY_DELAY = 30000;
const UNAVAILABLE_DELAY = 60000;
const MAX_EVENTS = 500;
/* Some changes come without an event, such as the session of a started step,
   so a snapshot is read again when it gets this old. */
const LIVE_MAX_AGE = 10000;
const QUIET_MAX_AGE = 30000;

const NO_TASKS: Task[] = [];
const NO_EVENTS: TaskEvent[] = [];
const NO_IDS: ReadonlySet<string> = new Set();

interface FeedState {
  key: string;
  status: FeedStatus;
  error: string;
  stale: boolean;
  tasks: Task[];
  events: TaskEvent[];
}

function emptyState(key: string): FeedState {
  return { key, status: key ? "loading" : "idle", error: "", stale: false, tasks: NO_TASKS, events: NO_EVENTS };
}

/* An older reply that lands late must not undo a newer one. "keep" names the
   tasks the daemon confirmed after this list was asked for: the list may be
   too old to have them. */
export function mergeTasks(known: Task[], next: Task[], keep: ReadonlySet<string> = NO_IDS): Task[] {
  const before = new Map(known.map((t) => [t.id, t]));
  const listed = new Set(next.map((t) => t.id));
  const merged = next.map((t) => {
    const old = before.get(t.id);
    return old && old.revision > t.revision ? old : t;
  });
  const missing = known.filter((t) => keep.has(t.id) && !listed.has(t.id));
  return missing.length ? [...missing, ...merged] : merged;
}

export function mergeEvents(known: TaskEvent[], next: TaskEvent[]): TaskEvent[] {
  if (!next.length) return known;
  const seen = new Set(known.map((e) => e.id));
  const added = next.filter((e) => {
    if (seen.has(e.id)) return false;
    seen.add(e.id);
    return true;
  });
  return added.length ? [...known, ...added].slice(-MAX_EVENTS) : known;
}

/* What to tell the owner when an action fails. */
export function taskErrorText(error: unknown): string {
  if (isStale(error)) {
    return "This changed while you were looking at it. The latest state is shown now. Check it and try again.";
  }
  if (error instanceof ApiError && error.status === 0) {
    return "Lana did not answer, so the result is not known yet. Try again. The same request never runs twice.";
  }
  return errorMessage(error);
}

/* The running reader of the scope on screen. */
interface LiveFeed {
  key: string;
  refresh: () => void;
  /* The daemon confirmed this task outside a snapshot. */
  confirm: (id: string) => void;
}

export function useTaskFeed(scope: TaskScope | null): TaskFeed {
  const key = scope ? scopeKey(scope) : "";
  const [stored, setState] = useState<FeedState>(() => emptyState(key));
  /* Another scope starts empty at once, before its first reply. */
  const state = stored.key === key ? stored : emptyState(key);
  const liveRef = useRef<LiveFeed | null>(null);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the key names the whole scope
  const stableScope = useMemo(() => scope, [key]);

  /* Saved profile names and executors come once per scope, beside the task
     loop. A missing list only means unknown IDs stay as they are. */
  useEffect(() => {
    if (!stableScope) return undefined;
    let alive = true;
    void Promise.resolve()
      .then(() => getOrchestrationSettings(stableScope))
      .then((settings) => {
        if (alive) setScopeProfiles(key, settings?.profiles ?? []);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [key, stableScope]);

  useEffect(() => {
    if (!stableScope) return undefined;
    let alive = true;
    let running = false;
    let again = false;
    let loaded = false;
    let eventsMissing = false;
    /* The last event read, and the last one the shown snapshot surely has. */
    let cursor = 0;
    let covered = 0;
    /* How many snapshots were read, and when the last one was. */
    let reads = 0;
    let readAt = 0;
    let live = false;
    let failures = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | null = null;
    /* Tasks confirmed by a create or an action, in order of arrival. */
    let confirmations = 0;
    const confirmed = new Map<string, number>();

    const update = (change: (prev: FeedState) => Partial<FeedState>) => {
      if (!alive) return;
      setState((prev) => {
        const base = prev.key === key ? prev : emptyState(key);
        return { ...base, ...change(base) };
      });
    };

    const snapshot = async (): Promise<number> => {
      const asked = confirmations;
      const seen = cursor;
      const reply = await listTasks(stableScope);
      /* The server reads the tasks before the cursor, so an event can fall
         between the two. Only events read before the question are certain. */
      covered = loaded ? seen : reply.cursor;
      loaded = true;
      reads += 1;
      readAt = Date.now();
      live = reply.tasks.some((t) => taskLook(t.state).live || t.state === "queued" || t.state === "canceling");
      const keep = new Set<string>();
      for (const [id, order] of confirmed) {
        if (order > asked) keep.add(id);
        else confirmed.delete(id);
      }
      update((prev) => ({ status: "ready", error: "", stale: false, tasks: mergeTasks(prev.tasks, reply.tasks, keep) }));
      return reply.cursor;
    };

    /* Returns true when more events wait. */
    const readEvents = async (signal: AbortSignal): Promise<boolean> => {
      const from = cursor;
      let more = false;
      try {
        const reply = await listTaskEvents(stableScope, from, signal);
        /* One reply holds a limited number of events, but its cursor is always
           the newest one. Go on from the last event that arrived. */
        const last = reply.events[reply.events.length - 1]?.cursor ?? 0;
        more = last > from && last < reply.cursor;
        cursor = Math.max(from, more ? last : reply.cursor);
        if (reply.events.length) update((prev) => ({ events: mergeEvents(prev.events, reply.events) }));
      } catch (error) {
        if (isCursorExpired(error)) {
          cursor = await snapshot();
          covered = cursor;
          return false;
        }
        if (isTasksUnavailable(error)) {
          eventsMissing = true;
          return false;
        }
        throw error;
      }
      if (!more && cursor > covered) await snapshot();
      return more;
    };

    const schedule = (delay: number) => {
      clearTimeout(timer);
      if (alive && !visibility.blocked()) timer = setTimeout(() => void tick(), delay);
    };

    const tick = async (force = false): Promise<void> => {
      if (!alive) return;
      if (running) {
        again = again || force;
        return;
      }
      running = true;
      clearTimeout(timer);
      const { signal } = (controller = new AbortController());
      let delay = POLL_DELAY;
      if (force) eventsMissing = false;
      try {
        const before = reads;
        if (!loaded || eventsMissing) await snapshot();
        const more = eventsMissing ? false : await readEvents(signal);
        const old = !more && Date.now() - readAt >= (live ? LIVE_MAX_AGE : QUIET_MAX_AGE);
        if (reads === before && (force || old)) await snapshot();
        failures = 0;
        delay = more ? 0 : POLL_DELAY;
        update((prev) => (prev.stale ? { stale: false } : {}));
      } catch (error) {
        if (signal.aborted) {
          /* The tab was hidden: that says nothing about the connection. */
          delay = 0;
        } else if (!loaded && isTasksUnavailable(error)) {
          delay = UNAVAILABLE_DELAY;
          update(() => ({ status: "unavailable", error: errorMessage(error) }));
        } else {
          failures += 1;
          delay = Math.min(MAX_RETRY_DELAY, POLL_DELAY * 2 ** Math.min(failures, 5));
          if (!visibility.blocked()) {
            update(() => (loaded ? { stale: true } : { status: "error", error: errorMessage(error) }));
          }
        }
      } finally {
        running = false;
      }
      if (again) {
        again = false;
        /* A hidden tab reads everything again when it comes back. */
        if (!visibility.blocked()) void tick(true);
        return;
      }
      schedule(delay);
    };

    const visibility = watchVisibility({
      onRelease: () => {
        clearTimeout(timer);
        controller?.abort();
      },
      onResume: () => void tick(true),
    });
    liveRef.current = {
      key,
      refresh: () => void tick(true),
      confirm: (id) => {
        confirmations += 1;
        confirmed.set(id, confirmations);
      },
    };
    void tick();
    return () => {
      alive = false;
      clearTimeout(timer);
      controller?.abort();
      visibility.close();
      liveRef.current = null;
    };
  }, [key, stableScope]);

  const refresh = useCallback(() => liveRef.current?.refresh(), []);

  const put = useCallback(
    (task: Task) => {
      const reader = liveRef.current;
      /* The owner went to another space: this late reply is not about it. */
      if (!reader || reader.key !== key) return;
      reader.confirm(task.id);
      setState((prev) => {
        const base = prev.key === key ? prev : emptyState(key);
        const exists = base.tasks.some((t) => t.id === task.id);
        const tasks = exists
          ? base.tasks.map((t) => (t.id === task.id && t.revision <= task.revision ? task : t))
          : [task, ...base.tasks];
        return { ...base, tasks };
      });
      /* The reply is one task; its children and events come with the next read. */
      reader.refresh();
    },
    [key]
  );

  const run = useCallback(
    async (work: (scope: TaskScope) => Promise<Task>): Promise<Task> => {
      if (!stableScope) throw new ApiError(0, "no_scope", "No space is open.");
      try {
        const task = await work(stableScope);
        put(task);
        return task;
      } catch (error) {
        if (isStale(error) && liveRef.current?.key === key) liveRef.current.refresh();
        throw error;
      }
    },
    [key, put, stableScope]
  );

  const create = useCallback((input: NewTask) => run((s) => createTask(s, input)), [run]);
  const act = useCallback<TaskFeed["act"]>((task, input) => run((s) => runTaskAction(s, task, input)), [run]);
  const decide = useCallback<TaskFeed["decide"]>(
    (task, decision, response, comment, agent, assignments) =>
      run((s) => decideTask(s, task, decision, response, comment, agent, assignments)),
    [run]
  );

  return useMemo(
    () => ({
      scope: stableScope,
      status: state.status,
      error: state.error,
      stale: state.stale,
      tasks: state.tasks,
      events: state.events,
      refresh,
      create,
      act,
      decide,
    }),
    [stableScope, state.status, state.error, state.stale, state.tasks, state.events, refresh, create, act, decide]
  );
}
