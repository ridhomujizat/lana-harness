import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { listBoards, scopeKey } from "../api/orchestration";
import type { Board, Task, TaskAttempt, TaskScope } from "../api/orchestration";
import { chatSay } from "../api/workbench-chat";
import { Button, EmptyState, ErrorState, Skeleton } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { ChatTaskBar, tasksOfChat } from "./task-chat-bar";
import { TaskDetail } from "./task-detail";
import type { TaskTab } from "./task-detail";
import { useTaskFeed } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { TaskBadge } from "./task-graph";
import { assigneesOf, currentLine, defaultBoard, isOpen, taskById, taskLook, taskOfSession, taskProgressText, topTasks } from "./task-model";
import { NewTaskDialog } from "./task-new";
import { AgentMarks, useTaskAgentLabel } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import { TaskSettings } from "./task-settings";
import { taskLink, useTaskFolder } from "./workbench-task-folder";
import type { TaskFolder } from "./workbench-task-folder";
import "../styles/pages/tasks.css";

/* Spec 99 in the Workbench: the tasks of the space on screen. They belong to
   the space and the session that started them, so nothing here names a
   project or a board (REQ-OR-35). The one exception is a terminal in the
   folder of a project's task: the panel then shows that task as the project
   does (owner, 2026-12-26). */

export interface WbTasksValue {
  feed: TaskFeed;
  openTaskId: string;
  openGraph: (id: string, tab?: TaskTab) => void;
  closeGraph: () => void;
  /* Opens the dialog that turns this conversation into a task. */
  adopt: (sessionId: string, title: string) => void;
  /* The project task on show, and the button of its terminal. */
  folderTaskId: string;
  toggleFolder: (taskId: string) => void;
}

/* Null outside the Workbench page: the chat then shows no task bar. */
export const WbTasksContext = createContext<WbTasksValue | null>(null);

/* The Tasks tab of the side panel, which also holds Files, Changes and
   Worktrees: one session, one panel (owner, 2026-12-30). */
export interface WbTasksTabValue {
  content: ReactNode;
  refresh: () => void;
  /* Open tasks that wait for the owner. */
  needsYou: number;
  running: number;
}

export const WbTasksTabContext = createContext<WbTasksTabValue | null>(null);

/* "2 need you" or "1 working", for the names of the Tasks buttons. */
export function tasksCountText({ needsYou, running }: { needsYou: number; running: number }): string {
  if (needsYou) return needsYou + (needsYou === 1 ? " needs you" : " need you");
  return running ? running + " working" : "";
}

export function TasksBadge({ needsYou, running }: { needsYou: number; running: number }) {
  return needsYou || running ? <span className={"wbg-badge " + (needsYou ? "tk-badge-needs" : "tk-badge-live")}>{needsYou || running}</span> : null;
}

/* The tasks of one conversation, above its messages, as in a project chat.
   A task opens in the panel beside the terminals. */
export function SessionTaskBar({ sessionId }: { sessionId: string }) {
  const context = useContext(WbTasksContext);
  const all = context?.feed.tasks;
  const tasks = useMemo(() => (all ? tasksOfChat(all, sessionId) : []), [all, sessionId]);
  if (!context || !tasks.length) return null;
  const pref = "lana.chat.task." + JSON.stringify([context.feed.scope?.device, "workbench", sessionId]);
  return (
    <ChatTaskBar
      key={pref}
      pref={pref}
      feed={context.feed}
      tasks={tasks}
      openId={context.openTaskId}
      onOpen={(id) => context.openGraph(id, "overview")}
      onClose={context.closeGraph}
    />
  );
}

/* The words the panel shows for the focused session. */
export interface FocusedSession {
  id: string;
  title: string;
  /* An agent runs in it, so it can become a task. */
  agent: boolean;
}

export interface UseWorkbenchTasksInput {
  spaceId: string | undefined;
  device?: string;
  deviceName?: string;
  phone: boolean;
  focused: FocusedSession | null;
  /* The folder of the focused terminal. */
  dir: string;
  hasSession: (id: string) => boolean;
  /* A coding agent runs in it now, so it can take a message. */
  hasAgent: (id: string) => boolean;
  openSession: (id: string) => void;
  /* The side panel is open, on any tab. */
  panelOpen: boolean;
  /* It is open on Tasks. */
  open: boolean;
  maximized: boolean;
  onShow: () => void;
  onClose: () => void;
}

export interface UseWorkbenchTasks {
  tab: WbTasksTabValue;
  dialog: ReactNode;
  context: WbTasksValue;
}

export function useWorkbenchTasks(input: UseWorkbenchTasksInput): UseWorkbenchTasks {
  const { spaceId, device, phone, focused, open, maximized } = input;
  const scope = useMemo<TaskScope | null>(
    () => (spaceId ? { kind: "workbench", spaceId, device } : null),
    [spaceId, device]
  );
  const feed = useTaskFeed(scope);
  const [shown, setShown] = useState("");
  const [tab, setTab] = useState<TaskTab>("graph");
  /* The task of the focused terminal's folder shows first; "Tasks" goes from
     it to the list of the space. */
  const taskFolder = useTaskFolder(input.dir);
  const folder = taskFolder?.project_id ? taskFolder : undefined;
  const [list, setList] = useState(false);
  const [child, setChild] = useState("");
  const [folderTab, setFolderTab] = useState<TaskTab>("overview");
  const detail = open && !list ? folder : undefined;
  const projectId = detail?.project_id;
  const projectScope = useMemo<TaskScope | null>(() => (projectId ? { kind: "project", id: projectId, device } : null), [projectId, device]);
  const projectFeed = useTaskFeed(projectScope);
  const [creating, setCreating] = useState<{ session?: { id: string; title: string } } | null>(null);

  /* Another space has other tasks: go back to its list. */
  const place = (device ?? "") + ":" + (spaceId ?? "");
  const [lastPlace, setLastPlace] = useState(place);
  if (lastPlace !== place) {
    setLastPlace(place);
    setShown("");
    setCreating(null);
    setList(false);
  }
  /* A panel that opens again starts at the task of the focused folder. */
  const [wasOpen, setWasOpen] = useState(input.panelOpen);
  if (wasOpen !== input.panelOpen) {
    setWasOpen(input.panelOpen);
    if (!input.panelOpen) setList(false);
  }
  const folderTask = folder?.task_id ?? "";
  const [lastFolderTask, setLastFolderTask] = useState(folderTask);
  if (lastFolderTask !== folderTask) {
    setLastFolderTask(folderTask);
    setChild("");
  }

  const latest = useRef(input);
  useEffect(() => {
    latest.current = input;
  });

  const show = useCallback(() => latest.current.onShow(), []);
  const close = useCallback(() => latest.current.onClose(), []);

  const openGraph = useCallback(
    (id: string, view: TaskTab = "graph") => {
      setShown(id);
      setTab(view);
      setList(true);
      show();
    },
    [show]
  );
  const folderTaskId = detail?.task_id ?? "";
  const toggleFolder = useCallback(
    (id: string) => {
      if (id === folderTaskId) return close();
      setList(false);
      setChild("");
      show();
    },
    [folderTaskId, close, show]
  );
  const adopt = useCallback((id: string, title: string) => setCreating({ session: { id, title } }), []);
  const context = useMemo<WbTasksValue>(
    () => ({ feed, openTaskId: open && !detail ? shown : "", openGraph, closeGraph: close, adopt, folderTaskId, toggleFolder }),
    [feed, open, detail, shown, openGraph, close, adopt, folderTaskId, toggleFolder]
  );

  const openTasks = feed.tasks.filter(isOpen);
  const needsYou = openTasks.filter((t) => t.state === "needs_input" || t.state === "failed").length;
  const running = openTasks.filter((t) => taskLook(t.state).live).length;

  const adoptable = focused && focused.agent && !taskOfSession(openTasks, focused.id) ? focused : null;
  const content = detail ? (
    <TasksPanel
      feed={projectFeed}
      folder={detail}
      deviceName={input.deviceName}
      maximized={maximized}
      shown={child || detail.task_id}
      onShow={(id) => {
        if (id) setChild(id === detail.task_id ? "" : id);
        else if (child) setChild("");
        else setList(true);
      }}
      tab={folderTab}
      onTab={setFolderTab}
      onNew={() => setCreating({})}
      canOpenSession={(attempt) => attempt.session_kind === "chat"}
      canAsk={() => false}
      onAsk={() => Promise.resolve()}
      onOpenSession={(attempt) => {
        window.location.hash = "#/sessions/" + encodeURIComponent(attempt.session_id);
      }}
    />
  ) : open ? (
    <TasksPanel
      feed={feed}
      deviceName={input.deviceName}
      session={focused?.agent ? focused : undefined}
      maximized={maximized}
      shown={shown}
      onShow={setShown}
      tab={tab}
      onTab={setTab}
      onNew={() => setCreating({})}
      onAdopt={adoptable ? () => adopt(adoptable.id, adoptable.title) : undefined}
      canOpenSession={(attempt) => input.hasSession(attempt.session_id)}
      canAsk={input.hasAgent}
      onAsk={(id, message) => chatSay(id, message, undefined, undefined, device)}
      onOpenSession={(attempt) => {
        if (phone || maximized) close();
        input.openSession(attempt.session_id);
      }}
    />
  ) : null;

  const dialog = creating ? (
    <NewTaskDialog
      feed={feed}
      session={creating.session}
      onClose={() => setCreating(null)}
      onCreated={(task) => {
        setCreating(null);
        /* An adopted conversation shows its task in its bar; the focus stays. */
        if (!creating.session) openGraph(task.id);
      }}
    />
  ) : null;

  return { tab: { content, refresh: detail ? projectFeed.refresh : feed.refresh, needsYou, running }, dialog, context };
}

interface TasksPanelProps {
  feed: TaskFeed;
  /* Set: the panel shows this task of a project, not the space's tasks. */
  folder?: TaskFolder;
  deviceName?: string;
  /* The agent session in focus: its own tasks come first. */
  session?: FocusedSession;
  maximized: boolean;
  shown: string;
  onShow: (id: string) => void;
  tab: TaskTab;
  onTab: (tab: TaskTab) => void;
  onNew: () => void;
  onAdopt?: () => void;
  canOpenSession: (attempt: TaskAttempt) => boolean;
  canAsk: (sessionId: string) => boolean;
  onAsk: (sessionId: string, message: string) => Promise<void>;
  onOpenSession: (attempt: TaskAttempt) => void;
}

function TasksPanel(props: TasksPanelProps) {
  return (
    <TaskScopeProvider scope={props.feed.scope}>
      <TasksPanelContent {...props} />
    </TaskScopeProvider>
  );
}

function TasksPanelContent(props: TasksPanelProps) {
  const { feed, folder, maximized, shown, onShow } = props;
  const labelOf = useTaskAgentLabel(feed.scope);
  /* Where the list was scrolled to, for the way back from a task. */
  const listTop = useRef(0);
  const readTop = useCallback(() => listTop.current, []);
  const saveTop = useCallback((top: number) => {
    listTop.current = top;
  }, []);
  const [settingsOpen, setSettings] = useState(false);
  const settings = settingsOpen && !folder;
  const task = shown ? taskById(feed.tasks, shown) : undefined;
  const usable = feed.status === "ready";

  return (
    <>
      <div className="wbg-branch-row tk-panel-row">
        {folder || (task && !settings) ? (
          <button type="button" className="tk-panel-back" onClick={() => onShow("")}>
            <Ic name="arrow-left" size={16} />
            {folder && shown !== folder.task_id ? folder.key : "Tasks"}
          </button>
        ) : (
          <b className="tk-panel-title" data-tip-compact={props.session?.title}>
            {props.session?.title || "Tasks in this space"}
          </b>
        )}
        <span className="wb-spacer" />
        {folder && !feed.scope?.device ? (
          <a className="wbg-icon-btn" href={taskLink(folder)} aria-label={"Open in " + (folder.project || "the project")} data-tip={"Open in " + (folder.project || "the project")}>
            <Ic name="external-link" size={16} />
          </a>
        ) : null}
        {usable && !folder ? (
          <>
            <button type="button" className="wbg-icon-btn" aria-label="New task" data-tip="New task" onClick={props.onNew}>
              <Ic name="plus" size={16} />
            </button>
            <button
              type="button"
              className="wbg-icon-btn"
              aria-label="Task settings"
              aria-pressed={settings}
              data-tip="Task settings"
              onClick={() => setSettings((v) => !v)}
            >
              <Ic name="settings" size={16} />
            </button>
          </>
        ) : null}
      </div>
      <div className="wbg-body">
        {settings && feed.scope ? (
          /* Another space has its own settings: no draft goes with it. */
          <TaskSettings key={scopeKey(feed.scope)} scope={feed.scope} onBack={() => setSettings(false)} />
        ) : folder && task ? (
          <ProjectTaskDetail {...props} task={task} labelOf={labelOf} />
        ) : folder && usable ? (
          <EmptyState size="sm" level={3} icon="waypoints" title="Task not found" text="It was removed from the project." />
        ) : task ? (
          <TaskDetail
            key={task.id}
            feed={feed}
            task={task}
            tab={props.tab}
            onTab={props.onTab}
            wide={maximized}
            labelOf={labelOf}
            onOpenTask={onShow}
            onOpenSession={props.onOpenSession}
            canOpenSession={props.canOpenSession}
            onAskLeader={
              props.canAsk(task.source_session_id) ? (message) => props.onAsk(task.source_session_id, message) : undefined
            }
          />
        ) : (
          <TaskSpaceList {...props} labelOf={labelOf} readTop={readTop} onTop={saveTop} />
        )}
      </div>
    </>
  );
}

/* A task as its project shows it, with the stages of its board. */
function ProjectTaskDetail({ feed, task, labelOf, ...props }: TasksPanelProps & { task: Task; labelOf: (name: string) => string }) {
  const { scope } = feed;
  const [boards, setBoards] = useState<Board[]>([]);
  useEffect(() => {
    if (!scope) return undefined;
    let alive = true;
    /* Without the boards only the stage does not show. */
    listBoards(scope)
      .then((list) => alive && setBoards(list))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [scope]);
  const board = boards.find((b) => b.id === task.board_id) ?? defaultBoard(boards);
  return (
    <TaskDetail
      key={task.id}
      feed={feed}
      task={task}
      tab={props.tab}
      onTab={props.onTab}
      wide={props.maximized}
      stages={board?.stages}
      labelOf={labelOf}
      onOpenTask={props.onShow}
      onOpenSession={props.onOpenSession}
      canOpenSession={props.canOpenSession}
    />
  );
}

function TaskSpaceList({
  feed,
  deviceName,
  session,
  onShow,
  onNew,
  onAdopt,
  labelOf,
  readTop,
  onTop,
}: TasksPanelProps & { labelOf: (name: string) => string; readTop: () => number; onTop: (top: number) => void }) {
  const [finished, setFinished] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  /* Back from a task: the list is where it was. */
  useEffect(() => {
    if (ref.current) ref.current.scrollTop = readTop();
  }, [readTop]);

  if (feed.status === "loading" || feed.status === "idle") {
    return (
      <div className="tk-scroll" role="status">
        <span className="sr">Loading tasks…</span>
        <Skeleton width="100%" height={76} radius={10} />
        <Skeleton width="100%" height={76} radius={10} />
      </div>
    );
  }
  if (feed.status === "unavailable") {
    return (
      <EmptyState
        size="sm"
        icon="waypoints"
        title={deviceName ? "Tasks are not available on " + deviceName : "Tasks are not available"}
        text="This version of Lana cannot run tasks in this space. Update Lana, then check again. Your terminals and chats keep working."
        action={
          <Button size="sm" onClick={feed.refresh}>
            Check again
          </Button>
        }
      />
    );
  }
  if (feed.status === "error") {
    return (
      <ErrorState
        size="sm"
        title="Could not load the tasks"
        text={feed.error}
        action={
          <Button size="sm" onClick={feed.refresh}>
            Try again
          </Button>
        }
      />
    );
  }

  const top = topTasks(feed.tasks);
  const mine = session ? tasksOfChat(top, session.id) : [];
  const others = top.filter((t) => !mine.includes(t));
  const open = others.filter(isOpen);
  const done = others.filter((t) => !isOpen(t));
  const row = (task: (typeof top)[number]) => {
    const line = currentLine(task, labelOf);
    return (
      <li key={task.id}>
        <button type="button" className="tk-row-card" onClick={() => onShow(task.id)}>
          <span className="tk-row-card-top">
            <b>{task.title}</b>
            <TaskBadge state={task.state} />
          </span>
          {line ? <span className="tk-row-card-line tk-clamp-2">{line}</span> : null}
          <span className="tk-row-card-foot">
            <AgentMarks names={assigneesOf(task)} labelOf={labelOf} device={feed.scope?.device} />
            <span>{taskProgressText(task)}</span>
          </span>
        </button>
      </li>
    );
  };

  return (
    <div ref={ref} className="tk-scroll" onScroll={(event) => onTop(event.currentTarget.scrollTop)}>
      {feed.stale ? (
        <p className="tk-stale" role="status">
          <Ic name="cloud-off" size={14} />
          Connection lost. This is the last known state.
        </p>
      ) : null}
      {mine.length ? <ul className="tk-list">{mine.map(row)}</ul> : null}
      {session && !mine.length ? (
        <EmptyState
          size="sm"
          level={3}
          icon="waypoints"
          title="No task in this session yet"
          text="A task splits the work into steps and checks the result."
          action={
            onAdopt ? (
              <Button size="sm" variant="primary" onClick={onAdopt}>
                Make this a task
              </Button>
            ) : null
          }
        />
      ) : null}
      {session && others.length ? <h3 className="tk-panel-group">Other tasks in this space</h3> : null}
      {open.length ? <ul className="tk-list">{open.map(row)}</ul> : null}
      {!session && !open.length ? (
        <EmptyState
          size="sm"
          level={3}
          icon="waypoints"
          title="No open tasks in this space"
          text="Ask your agent to use a Lana task for the work, or create one here."
          action={
            <Button size="sm" variant="primary" icon="plus" onClick={onNew}>
              New task
            </Button>
          }
        />
      ) : null}
      {done.length ? (
        <>
          <Button
            size="sm"
            variant="ghost"
            icon={finished ? "chevron-down" : "chevron-right"}
            aria-expanded={finished}
            onClick={() => setFinished((v) => !v)}
          >
            Finished and canceled ({done.length})
          </Button>
          {finished ? <ul className="tk-list">{done.map(row)}</ul> : null}
        </>
      ) : null}
    </div>
  );
}
