import { useRef, useState } from "react";
import type { Task } from "../api/orchestration";
import { Badge, Menu, MenuItem, MenuSeparator, Progress, cn } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import type { TaskFeed } from "./task-feed";
import { TaskBadge } from "./task-graph";
import { isOpen, pendingDecision, progressFraction, taskById, taskKey, taskLook, taskProgressText } from "./task-model";
import "../styles/pages/tasks.css";

/* The tasks of one chat, in a bar above its messages: in a project and in the
   Workbench. It stays in place while the chat scrolls; the page decides where
   the task opens. */

export function readPref(key: string): string {
  try {
    return window.localStorage.getItem(key) ?? "";
  } catch {
    return "";
  }
}

export function savePref(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    /* Storage is optional. */
  }
}

/* Only tasks started in this chat: first those that wait for the owner, then
   the open ones, then the newest. */
export function tasksOfChat(tasks: Task[], sessionId: string): Task[] {
  return tasks
    .filter((task) => task.source_session_id === sessionId)
    .sort((a, b) =>
      Number(needsOwner(b)) - Number(needsOwner(a)) ||
      Number(isOpen(b)) - Number(isOpen(a)) ||
      b.created_at.localeCompare(a.created_at)
    );
}

function needsOwner(task: Task) {
  return isOpen(task) && (task.state === "needs_input" || !!pendingDecision(task));
}

function chatRecovering(task: Task) {
  return task.recovering && !task.pause && ["queued", "running", "reviewing"].includes(task.state) && !needsOwner(task);
}

function chatCounts(tasks: Task[]) {
  const counts = new Map<string, number>();
  for (const task of tasks) {
    const label = needsOwner(task) ? "need you" : task.pause ? "paused" : chatRecovering(task) ? "recovering" :
      taskLook(task.state).live ? "running" : taskLook(task.state).label.toLowerCase();
    counts.set(label, (counts.get(label) ?? 0) + 1);
  }
  const order = ["need you", "failed", "recovering", "running", "queued", "paused", "todo", "done", "canceled"];
  return [...counts].sort(([a], [b]) => order.indexOf(a) - order.indexOf(b));
}

function ChatTaskCounts({ counts }: { counts: [string, number][] }) {
  return (
    <span className="tk-chat-counts">
      {counts.map(([label, count]) => (
        <span key={label} className={cn(label === "need you" && "tone-amber", label === "failed" && "tone-red",
          label === "recovering" && "tone-accent")}>{count} {label}</span>
      ))}
    </span>
  );
}

function ChatTaskStatus({ task }: { task: Task }) {
  if (needsOwner(task)) return <TaskBadge state="needs_input" />;
  if (chatRecovering(task)) return <TaskBadge state="running" label="Recovering" />;
  const paused = task.pause ? (task.pause.state === "paused" ? "Paused" : "Pausing") : undefined;
  return <TaskBadge state={task.state} label={paused} />;
}

function ChatTaskPicker({ tasks, selected, onPick }: {
  tasks: Task[];
  selected: Task;
  onPick: (task: Task) => void;
}) {
  const anchor = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const active = tasks.filter(isOpen);
  const finished = tasks.filter((task) => !isOpen(task));
  const waiting = active.filter(needsOwner).length;
  const counts = tasks.length >= 3 ? chatCounts(tasks) : [];
  const summary = counts.map(([label, count]) => count + " " + label).join(" · ");
  const item = (task: Task) => (
    <MenuItem
      key={task.id}
      role="menuitemradio"
      aria-checked={selected.id === task.id}
      title={task.title}
      right={<ChatTaskStatus task={task} />}
      onFocus={(event) => event.currentTarget.scrollIntoView?.({ block: "nearest" })}
      onClick={() => {
        setOpen(false);
        onPick(task);
      }}
    >
      <span className="tk-mono">{taskKey(task)}</span>
      {task.title}
    </MenuItem>
  );
  return (
    <>
      <button
        type="button"
        className="tk-chat-picker"
        ref={anchor}
        aria-haspopup="menu"
        aria-expanded={open}
        data-tip={summary || undefined}
        aria-label={tasks.length + " tasks in this chat" + (summary ? ", " + summary : waiting ? ", " + waiting + " awaiting your input" : "")}
        onClick={() => {
          setExpanded(!isOpen(selected));
          setOpen(!open);
        }}
      >
        <Ic name="workflow" size={16} />
        <span>{tasks.length}<span className="tk-chat-unit"> Tasks</span></span>
        {!!counts.length && counts.length <= 4 && <ChatTaskCounts counts={counts} />}
        {waiting > 0 && !needsOwner(selected) && <Ic name="circle-alert" size={14} className="tone-amber" />}
        <Ic name="chevron-down" size={14} />
      </button>
      <Menu anchorRef={anchor} open={open} onClose={() => setOpen(false)} className="tk-chat-menu" width="min(430px, 100vw - 16px)">
        {open && !!counts.length && <ChatTaskCounts counts={counts} />}
        {open && active.map(item)}
        {!!finished.length && (
          <>
            {!!active.length && <MenuSeparator />}
            <MenuItem
              icon={expanded ? "chevron-down" : "chevron-right"}
              aria-expanded={expanded}
              onFocus={(event) => event.currentTarget.scrollIntoView?.({ block: "nearest" })}
              onClick={() => setExpanded(!expanded)}
            >
              Finished ({finished.length})
            </MenuItem>
            {open && expanded && finished.map(item)}
          </>
        )}
      </Menu>
    </>
  );
}

export function ChatTaskBar({ feed, tasks, pref, openId, onOpen, onClose, dialog = false }: {
  feed: TaskFeed;
  tasks: Task[];
  /* Where the chosen task is kept. */
  pref: string;
  /* The task on show, or "". */
  openId: string;
  onOpen: (id: string) => void;
  onClose: () => void;
  /* The task opens in a dialog. */
  dialog?: boolean;
}) {
  const [picked, setPicked] = useState(() => readPref(pref));
  const task = taskById(tasks, openId) ?? taskById(tasks, picked) ?? tasks[0];
  if (!task) return null;
  const pick = (next: Task) => {
    setPicked(next.id);
    savePref(pref, next.id);
    onOpen(next.id);
  };
  const opened = openId === task.id;
  const showProgress = task.progress.total > 0 && isOpen(task);
  return (
    <div className="tk-chat-bar">
      {tasks.length > 1 && <ChatTaskPicker tasks={tasks} selected={task} onPick={pick} />}
      <button
        type="button"
        className="tk-chat-summary"
        aria-haspopup={dialog ? "dialog" : undefined}
        aria-expanded={opened}
        title={task.title}
        onClick={() => (opened ? onClose() : pick(task))}
      >
        {tasks.length === 1 && <Ic name="workflow" size={16} />}
        <span className="tk-mono">{taskKey(task)}</span>
        <span className="tk-chat-title">{task.title}</span>
        {showProgress && (
          <span className="tk-chat-progress">
            <Progress value={task.progress.completed / task.progress.total} aria-label={taskProgressText(task)} />
            {progressFraction(task)}
          </span>
        )}
        <span aria-live="polite">
          {feed.stale ? <Badge tone="gray">Offline</Badge> : <ChatTaskStatus task={task} />}
        </span>
        <Ic name="chevron-right" size={16} />
      </button>
    </div>
  );
}
