import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { ReactNode } from "react";
import { errorMessage } from "../api/client";
import { createBoard, exportBoard, importBoard, listBoards } from "../api/orchestration";
import type { Board, BoardStage, NewBoard, Task, TaskAttempt, TaskScope } from "../api/orchestration";
import { listProjectChats } from "../api/projects";
import type { Project } from "../api/projects";
import { sendMessage } from "../api/turns";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  ErrorState,
  Field,
  IconButton,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Modal,
  Progress,
  Radio,
  Seg,
  Select,
  Skeleton,
  cn,
} from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { BoardEditor } from "./board-editor";
import { TaskDetail, moveTo } from "./task-detail";
import type { TaskTab } from "./task-detail";
import { taskErrorText, useTaskFeed } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import { RunBorder, TaskBadge } from "./task-graph";
import {
  DEFAULT_STAGES,
  addsToStage,
  assigneesOf,
  boardTasks,
  childrenOf,
  defaultBoard,
  isOpen,
  mainAgent,
  pendingDecision,
  progressFraction,
  stageKind,
  stageOf,
  taskById,
  taskKey,
  taskLook,
  taskProgressText,
  topTasks,
} from "./task-model";
import type { StageKind } from "./task-model";
import { NewTaskDialog } from "./task-new";
import { AgentMark, AgentMarks, ImpactDialog, InlineError, StageGlyph, StatusGlyph, useTaskAgentLabel } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import { TaskSettings } from "./task-settings";
import "../styles/pages/tasks.css";

/* Spec 99 in Projects: the Tasks tab with boards, a list, the task panel and
   the board settings. */

const PHONE_QUERY = "(max-width: 720px)";

function subscribePhone(onChange: () => void): () => void {
  if (typeof window.matchMedia !== "function") return () => {};
  const query = window.matchMedia(PHONE_QUERY);
  query.addEventListener?.("change", onChange);
  return () => query.removeEventListener?.("change", onChange);
}

function readPhone(): boolean {
  return typeof window.matchMedia === "function" && window.matchMedia(PHONE_QUERY).matches;
}

function readPref(key: string): string {
  try {
    return window.localStorage.getItem(key) ?? "";
  } catch {
    return "";
  }
}

function savePref(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    /* Storage is optional. */
  }
}

type View = "board" | "list";

/* Board on a desktop, List on a phone, until the owner picks; each layout
   keeps its own choice (REQ-OR-22). */
function useTaskView(phone: boolean): [View, (view: View) => void] {
  const key = "lana.tasks.view." + (phone ? "phone" : "desktop");
  const [, redraw] = useState(0);
  const stored = readPref(key);
  const view: View = stored === "board" || stored === "list" ? stored : phone ? "list" : "board";
  return [
    view,
    (next) => {
      savePref(key, next);
      redraw((n) => n + 1);
    },
  ];
}

export function taskHash(projectId: string, taskId?: string, tab?: TaskTab): string {
  return "#/projects/" + encodeURIComponent(projectId) + "/tasks" + (taskId ? "?task=" + encodeURIComponent(taskId) + (tab ? "&view=" + tab : "") : "");
}

function taskFromHash(): string {
  const hash = window.location.hash;
  const at = hash.indexOf("?");
  return at < 0 ? "" : new URLSearchParams(hash.slice(at + 1)).get("task") ?? "";
}

function tabFromHash(): TaskTab {
  const view = new URLSearchParams(window.location.hash.split("?")[1]).get("view");
  return view === "files" || view === "activity" || view === "proof" || view === "graph" ? view : "overview";
}

function projectScope(id: string, device?: string): TaskScope {
  return { kind: "project", id, device };
}

/* The daemon always has a default board; without a list the default columns
   still place every card. */
const FALLBACK_BOARD: Board = {
  id: "",
  name: "Board",
  revision: 0,
  version: 0,
  is_default: true,
  enabled: true,
  stages: DEFAULT_STAGES.map((s) => ({ ...s, skip_when: "", gates: [], extra: {} })),
  policies: [],
};

const FINISHED_SHOWN = 20;

const STAGE_BADGE_TONE: Record<StageKind, BadgeTone> = {
  todo: "gray",
  in_progress: "amber",
  review: "violet",
  need_you: "red",
  done: "green",
  custom: "accent",
};

export function ProjectTasks({ project }: { project: Project }) {
  const scope = useMemo(() => projectScope(project.id, project.device), [project.id, project.device]);
  const feed = useTaskFeed(scope);
  const labelOf = useTaskAgentLabel(scope);
  const phone = useSyncExternalStore(subscribePhone, readPhone, () => false);
  const [view, setView] = useTaskView(phone);
  const [page, setPage] = useState<"tasks" | "board" | "settings">("tasks");
  const [boards, setBoards] = useState<Board[] | null>(null);
  const [boardsError, setBoardsError] = useState("");
  const [boardsAttempt, setBoardsAttempt] = useState(0);
  const boardKey = "lana.tasks.board." + project.id;
  const [boardId, setBoardId] = useState(() => readPref(boardKey));
  const [showCanceled, setShowCanceled] = useState(false);
  const [showChildren, setShowChildren] = useState(false);
  const [opened, setOpened] = useState(taskFromHash);
  const [tab, setTab] = useState<TaskTab>(tabFromHash);
  const [wide, setWide] = useState(false);
  const [dialog, setDialog] = useState<"new-task" | "new-board" | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [moving, setMoving] = useState<{ id: string; stage: { id: string; name: string } } | null>(null);
  const [error, setError] = useState("");
  const menuRef = useRef<HTMLButtonElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const readOnly = Boolean(project.archived_at);

  /* Another client can change a board: its event reads the boards again. */
  const boardEvents = feed.events.filter((e) => e.type.startsWith("board")).length;
  const usable = feed.status === "ready";
  useEffect(() => {
    if (!usable) return undefined;
    let alive = true;
    listBoards(scope)
      .then((list) => {
        if (!alive) return;
        setBoards(list);
        setBoardsError("");
      })
      .catch((err) => alive && setBoardsError(errorMessage(err)));
    return () => {
      alive = false;
    };
  }, [scope, usable, boardEvents, boardsAttempt]);

  const main = defaultBoard(boards ?? []);
  const board = boards?.find((b) => b.id === boardId) ?? main ?? FALLBACK_BOARD;
  const pickBoard = (id: string) => {
    setBoardId(id);
    savePref(boardKey, id);
  };
  const putBoard = (next: Board) =>
    setBoards((list) => (list?.some((b) => b.id === next.id) ? list.map((b) => (b.id === next.id ? next : b)) : [...(list ?? []), next]));

  const open = useCallback(
    (id: string) => {
      setOpened(id);
      if (!id) setWide(false);
      /* The link names the task without a new history entry or a reload. */
      window.history.replaceState(window.history.state, "", taskHash(project.id, id));
    },
    [project.id]
  );
  /* A link to a task also works while this page is open. */
  useEffect(() => {
    const follow = () => {
      if (window.location.hash.split("?")[0] !== taskHash(project.id)) return;
      setOpened(taskFromHash());
      setTab(tabFromHash());
    };
    window.addEventListener("hashchange", follow);
    return () => window.removeEventListener("hashchange", follow);
  }, [project.id]);
  const closeTask = useCallback(() => {
    /* Escape closes the dialog or menu on top first, not the task below it. */
    if (document.querySelector(".modal, .pop.floating")) return;
    open("");
  }, [open]);

  if (feed.status === "loading" || feed.status === "idle") {
    return (
      <div className="tk-page" role="status">
        <span className="sr">Loading tasks…</span>
        <Skeleton width="100%" height={36} radius={8} />
        <Skeleton width="100%" height={280} radius={12} />
      </div>
    );
  }
  if (feed.status === "unavailable") {
    return (
      <EmptyState
        icon="waypoints"
        title="Tasks are not available"
        text="The Lana that owns this project cannot run tasks yet. Update it, then check again. Chats and files keep working."
        action={<Button onClick={feed.refresh}>Check again</Button>}
      />
    );
  }
  if (feed.status === "error") {
    return (
      <ErrorState
        title="Could not load the tasks"
        text={feed.error}
        action={<Button onClick={feed.refresh}>Try again</Button>}
      />
    );
  }

  if (page === "settings") return <TaskSettings scope={scope} onBack={() => setPage("tasks")} />;
  if (page === "board" && board.id) {
    return (
      <BoardEditor
        key={board.id}
        scope={scope}
        board={board}
        tasks={feed.tasks}
        onBack={() => setPage("tasks")}
        onApplied={(next) => {
          putBoard(next);
          feed.refresh();
        }}
      />
    );
  }

  const own = boardTasks(feed.tasks, board, !board.id || board.id === main?.id);
  const cards = (showChildren ? own : topTasks(own)).filter((t) => showCanceled || t.state !== "canceled");
  const canceled = own.filter((t) => t.state === "canceled").length;
  const task = opened ? taskById(feed.tasks, opened) : undefined;
  const movingTask = moving ? taskById(feed.tasks, moving.id) : undefined;
  const boardOptions = boards && boards.length ? boards : [board];

  const work = async (run: () => Promise<Board | undefined>) => {
    setError("");
    try {
      const next = await run();
      if (!next) return;
      putBoard(next);
      pickBoard(next.id);
    } catch (err) {
      setError(taskErrorText(err));
    }
  };
  const save = () =>
    work(async () => {
      const definition = await exportBoard(scope, board);
      const url = URL.createObjectURL(new Blob([JSON.stringify(definition, null, 2)], { type: "application/json" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = (board.name.toLowerCase().replace(/[^a-z0-9]+/g, "-") || "board") + ".board.json";
      link.click();
      URL.revokeObjectURL(url);
      return undefined;
    });
  const load = (file: File) =>
    work(async () => {
      let definition: unknown;
      try {
        definition = JSON.parse(await file.text());
      } catch {
        setError(file.name + " is not a board file. Choose a .json file that was exported from Lana.");
        return undefined;
      }
      return importBoard(scope, definition);
    });

  const item = (icon: string, label: string, run: () => void, extra?: { checked?: boolean; disabled?: boolean }) => (
    <MenuItem
      icon={icon}
      checked={extra?.checked}
      disabled={extra?.disabled}
      onClick={() => {
        setMenuOpen(false);
        run();
      }}
    >
      {label}
    </MenuItem>
  );

  const openSession = (attempt: TaskAttempt) => {
    window.location.hash = "#/sessions/" + encodeURIComponent(attempt.session_id);
  };
  const views: CardsProps = {
    cards,
    all: feed.tasks,
    board,
    labelOf,
    device: project.device,
    readOnly,
    phone,
    opened,
    onOpen: (id) => {
      setTab("overview");
      open(id);
    },
    onMove: (id, stage) => setMoving({ id, stage }),
    onNewTask: () => setDialog("new-task"),
  };

  return (
    <div className="tk-page">
      <div className="tk-toolbar">
        <Select
          size="sm"
          aria-label="Board"
          className="tk-board-pick"
          value={board.id}
          onChange={pickBoard}
          options={boardOptions.map((b) => ({ value: b.id, label: b.name + (b.enabled ? "" : " (off)") }))}
        />
        <Seg
          aria-label="View"
          value={view}
          onChange={(value) => setView(value === "list" ? "list" : "board")}
          options={[
            { value: "board", label: "Board", icon: "columns-3" },
            { value: "list", label: "List", icon: "list" },
          ]}
        />
        <span className="tk-spacer" />
        <Button
          icon="sliders-horizontal"
          className="tk-board-settings-btn"
          disabled={!board.id || readOnly}
          onClick={() => setPage("board")}
        >
          Board settings
        </Button>
        <IconButton
          ref={menuRef}
          icon="ellipsis"
          label="Board actions"
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen((v) => !v)}
        />
        <Menu anchorRef={menuRef} open={menuOpen} onClose={() => setMenuOpen(false)} align="end" width={250}>
          {item("eye", "Show canceled tasks" + (canceled ? " (" + canceled + ")" : ""), () => setShowCanceled((v) => !v), {
            checked: showCanceled,
          })}
          {item("list-tree", "Show child tasks as cards", () => setShowChildren((v) => !v), { checked: showChildren })}
          <MenuSeparator />
          {item("columns-3", "Board settings", () => setPage("board"), { disabled: !board.id || readOnly })}
          {item("settings", "Task settings", () => setPage("settings"), { disabled: readOnly })}
          <MenuSeparator />
          {item("plus", "New board", () => setDialog("new-board"), { disabled: readOnly })}
          {item(
            "copy",
            "Duplicate board",
            () => void work(() => createBoard(scope, { name: board.name + " copy", source: "duplicate", from_board_id: board.id })),
            { disabled: !board.id || readOnly }
          )}
          {item("download", "Export board", () => void save(), { disabled: !board.id })}
          <MenuItem
            icon="upload"
            disabled={readOnly}
            onClick={() => {
              setMenuOpen(false);
              fileRef.current?.click();
            }}
          >
            Import board
          </MenuItem>
        </Menu>
        <input
          ref={fileRef}
          type="file"
          accept="application/json,.json"
          hidden
          aria-label="Board file"
          onChange={(event) => {
            const file = event.target.files?.[0];
            event.target.value = "";
            if (file) void load(file);
          }}
        />
        <Button variant="primary" icon="plus" disabled={readOnly || !board.enabled} onClick={() => setDialog("new-task")}>
          New task
        </Button>
      </div>

      {feed.stale ? (
        <p className="tk-stale" role="status">
          <Ic name="cloud-off" size={14} />
          Connection lost. This is the last known state.
        </p>
      ) : null}
      {boardsError ? (
        <div className="tk-notice" role="alert">
          <span>Could not load the boards. {boardsError}</span>
          <Button size="sm" onClick={() => setBoardsAttempt((n) => n + 1)}>
            Try again
          </Button>
        </div>
      ) : null}
      {!board.enabled ? (
        <div className="tk-notice" role="status">
          <span>This board is off until you check its agents and turn it on.</span>
          <Button size="sm" onClick={() => setPage("board")}>
            Check board
          </Button>
        </div>
      ) : null}
      {error ? <InlineError>{error}</InlineError> : null}

      <TaskScopeProvider scope={scope}>
        {view === "board" ? <BoardView {...views} /> : phone ? <PhoneListView {...views} /> : <TableListView {...views} />}
      </TaskScopeProvider>
      {!cards.length ? (
        <EmptyState
          size="sm"
          level={3}
          icon="waypoints"
          title="No tasks on this board"
          text="Describe a result you want. Lana plans the steps, assigns agents and checks the work."
        />
      ) : null}
      {canceled > 0 ? (
        <button type="button" className="tk-canceled-toggle" onClick={() => setShowCanceled((v) => !v)}>
          <StatusGlyph glyph="dashed" size={14} />
          <span>
            {showCanceled
              ? "Hide canceled tasks"
              : "Show " + canceled + (canceled === 1 ? " canceled task" : " canceled tasks")}
          </span>
        </button>
      ) : null}

      {opened && !task ? (
        <Drawer title="Task" className="tk-drawer" onClose={closeTask}>
          <EmptyState
            icon="waypoints"
            title="Task not found"
            text="It may belong to another project, or it was removed."
            action={<Button onClick={() => open("")}>Close</Button>}
          />
        </Drawer>
      ) : null}
      {task ? (
        <Drawer
          title={task.title}
          className={cn("tk-drawer", wide && "is-max")}
          onClose={closeTask}
          header={
            <IconButton
              size="sm"
              className="tk-max"
              icon={wide ? "minimize-2" : "maximize-2"}
              tip={wide ? "Restore" : "Maximize"}
              onClick={() => setWide((v) => !v)}
            />
          }
        >
          <TaskDetail
            key={task.id}
            feed={feed}
            task={task}
            tab={tab}
            onTab={setTab}
            wide={wide}
            stages={board.stages}
            labelOf={labelOf}
            onOpenTask={open}
            onOpenSession={openSession}
            canOpenSession={(attempt) => attempt.session_kind === "chat"}
            onAskLeader={
              /* The lead reads the wish and changes the right steps, in the
                 chat that the task came from. The owner follows it there. */
              task.source_session_id && !project.device
                ? async (message) => {
                    await sendMessage(task.source_session_id, message);
                    const chats = await listProjectChats(project.id).catch(() => []);
                    const agent = chats.find((chat) => chat.session_id === task.source_session_id)?.agent;
                    if (agent)
                      window.location.hash =
                        "#/projects/" + encodeURIComponent(project.id) + "/chats/" + encodeURIComponent(agent) +
                        "?session=" + encodeURIComponent(task.source_session_id);
                  }
                : undefined
            }
          />
        </Drawer>
      ) : null}
      {moving && movingTask ? (
        <ImpactDialog feed={feed} task={movingTask} {...moveTo(moving.stage)} onClose={() => setMoving(null)} />
      ) : null}
      {dialog === "new-task" ? (
        <NewTaskDialog
          feed={feed}
          boardId={board.id || undefined}
          policies={board.policies}
          onClose={() => setDialog(null)}
          onCreated={(created) => {
            setDialog(null);
            setTab("overview");
            open(created.id);
          }}
        />
      ) : null}
      {dialog === "new-board" ? (
        <NewBoardDialog
          onClose={() => setDialog(null)}
          onCreate={async (input) => {
            const next = await createBoard(scope, input);
            putBoard(next);
            pickBoard(next.id);
            setDialog(null);
          }}
        />
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Board (P1) and List (P2 desktop table / M1 phone grouped list)      */
/* ------------------------------------------------------------------ */

interface CardsProps {
  cards: Task[];
  all: Task[];
  board: Board;
  labelOf: (name: string) => string;
  device?: string;
  readOnly: boolean;
  phone: boolean;
  opened: string;
  onOpen: (id: string) => void;
  onMove: (id: string, stage: { id: string; name: string }) => void;
  onNewTask: () => void;
}

function byStage(cards: Task[], board: Board): { id: string; name: string; stage: BoardStage; tasks: Task[] }[] {
  return board.stages.map((stage) => ({
    id: stage.id,
    name: stage.name,
    stage,
    tasks: cards
      .filter((t) => stageOf(t, board.stages) === stage.id)
      .sort((a, b) => b.updated_at.localeCompare(a.updated_at)),
  }));
}

function BoardView(props: CardsProps) {
  const [dragged, setDragged] = useState("");
  const [over, setOver] = useState("");
  const columns = byStage(props.cards, props.board);
  const source = props.cards.find((t) => t.id === dragged);
  const from = source ? stageOf(source, props.board.stages) : "";
  return (
    <div className="tk-board" role="group" aria-label={props.board.name}>
      {columns.map((column) => {
        const target = Boolean(dragged) && column.id !== from;
        return (
          <section
            key={column.id}
            className={cn("tk-column", target && over === column.id && "is-over")}
            aria-label={column.name}
            onDragOver={(event) => {
              if (!target) return;
              event.preventDefault();
              event.dataTransfer.dropEffect = "move";
              setOver(column.id);
            }}
            onDragLeave={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setOver("");
            }}
            onDrop={(event) => {
              event.preventDefault();
              if (target) props.onMove(dragged, column);
              setDragged("");
              setOver("");
            }}
          >
            <div className="tk-col-head">
              <StageGlyph stage={column.stage} size={15} />
              <h3>{column.name}</h3>
              <span className="tk-count">{column.tasks.length}</span>
              <span className="tk-spacer" />
              {!props.readOnly && props.board.enabled ? (
                <IconButton
                  size="xs"
                  icon="plus"
                  tip="Add task"
                  label={"Add task in " + column.name}
                  onClick={props.onNewTask}
                />
              ) : null}
            </div>
            <CardList
              {...props}
              tasks={column.tasks}
              stage={column.stage}
              onDrag={(id) => {
                setDragged(id);
                if (!id) setOver("");
              }}
            />
            {!props.readOnly && props.board.enabled ? (
              <button type="button" className="tk-add-card" onClick={props.onNewTask}>
                <Ic name="plus" size={14} />
                <span>Add task</span>
              </button>
            ) : null}
          </section>
        );
      })}
    </div>
  );
}

/* Desktop list (P2): a table with status icon, title, assignee with avatar,
   status, and progress. */
function TableListView(props: CardsProps) {
  const rows = byStage(props.cards, props.board).flatMap((group) =>
    group.tasks.map((task) => ({ task, stage: group.stage }))
  );
  if (!rows.length) return null;
  return (
    <div className="tk-table-wrap">
      <table className="tk-table" aria-label={props.board.name + " tasks"}>
        <thead>
          <tr>
            <th>Task</th>
            <th className="tk-col-agent">Assigned to</th>
            <th className="tk-col-status">Status</th>
            <th className="tk-col-prog">Progress</th>
            <th className="tk-col-act">
              <span className="sr">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ task, stage }) => (
            <TableRow key={task.id} {...props} task={task} stage={stage} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

function TableRow({
  task,
  stage,
  all,
  board,
  labelOf,
  device,
  readOnly,
  opened,
  onOpen,
  onMove,
}: Omit<CardsProps, "cards"> & { task: Task; stage: BoardStage }) {
  const [menu, setMenu] = useState(false);
  const anchor = useRef<HTMLButtonElement>(null);
  const movable = !readOnly && task.allowed_actions.includes("move");
  const who = mainAgent(task);
  const kind = stageKind(stage);
  const children = childrenOf(all, task.id).length;
  const decision = pendingDecision(task);
  const statusTone: BadgeTone =
    task.state === "canceled"
      ? "gray"
      : task.state === "failed"
        ? "red"
        : STAGE_BADGE_TONE[kind];
  const statusLabel =
    task.state === "canceled"
      ? "Canceled"
      : task.state === "failed"
        ? "Failed"
        : stage.name;
  const progValue =
    task.state === "done" ? 1 : task.progress.total > 0 ? task.progress.completed / task.progress.total : 0;
  const progLabel =
    task.state === "done" ? "Done" : task.progress.total > 0 ? progressFraction(task) : "—";

  return (
    <tr className={cn(opened === task.id && "is-on", task.state === "canceled" && "is-dim")}>
      <td>
        <button type="button" className="tk-table-hit" onClick={() => onOpen(task.id)}>
          <StageGlyph stage={stage} size={15} />
          <span className="tk-table-id tk-mono">{taskKey(task)}</span>
          <span className="tk-table-title">{task.title}</span>
          {decision ? <span className="tk-table-note">{decision.title}</span> : null}
          {children ? (
            <span className="tk-table-children">{children === 1 ? "1 child task" : children + " child tasks"}</span>
          ) : null}
        </button>
      </td>
      <td>
        <span className="tk-table-agent">
          {who ? <AgentMark name={who} device={device} size={20} /> : null}
          <span>{who ? labelOf(who) : "Unassigned"}</span>
        </span>
      </td>
      <td>
        <Badge tone={statusTone} className="tk-badge">
          {statusLabel}
        </Badge>
      </td>
      <td>
        <span className="tk-table-prog">
          <Progress
            value={progValue}
            tone={task.state === "done" ? "green" : undefined}
            aria-label={taskProgressText(task)}
          />
          <span className="tk-table-frac">{progLabel}</span>
        </span>
      </td>
      <td className="tk-col-act">
        {movable ? (
          <>
            <IconButton
              ref={anchor}
              size="xs"
              icon="ellipsis"
              label={"Move " + task.title}
              aria-haspopup="menu"
              aria-expanded={menu}
              onClick={() => setMenu((v) => !v)}
            />
            <Menu anchorRef={anchor} open={menu} onClose={() => setMenu(false)} align="end">
              {board.stages.map((s) => (
                <MenuItem
                  key={s.id}
                  checked={s.id === stage.id}
                  disabled={s.id === stage.id}
                  onClick={() => {
                    setMenu(false);
                    onMove(task.id, s);
                  }}
                >
                  {s.id === stage.id ? s.name : "Move to " + s.name}
                </MenuItem>
              ))}
            </Menu>
          </>
        ) : null}
      </td>
    </tr>
  );
}

/* Phone list (M1): grouped by stage, clean rows with avatar, title, id/agent
   and chevron. */
function PhoneListView(props: CardsProps) {
  const groups = byStage(props.cards, props.board).filter((group) => group.tasks.length);
  return (
    <div className="tk-listview">
      {groups.map((group) => (
        <section key={group.id} aria-label={group.name}>
          <div className="tk-col-head">
            <StageGlyph stage={group.stage} size={15} />
            <h3>{group.name}</h3>
            <span className="tk-count">{group.tasks.length}</span>
          </div>
          <ul className="tk-phone-list">
            {group.tasks.map((task) => {
              const who = mainAgent(task);
              const decision = pendingDecision(task);
              const children = childrenOf(props.all, task.id).length;
              const frac = progressFraction(task);
              const sub = [
                taskKey(task),
                who ? props.labelOf(who) : "",
                decision ? decision.title : frac && frac !== "Done" ? frac : "",
                children ? (children === 1 ? "1 child task" : children + " child tasks") : "",
              ]
                .filter(Boolean)
                .join(" · ");
              return (
                <li key={task.id} className={cn("tk-phone-item", task.state === "canceled" && "is-dim")}>
                  <button type="button" className="tk-phone-row" onClick={() => props.onOpen(task.id)}>
                    <AgentMark name={who} device={props.device} size={30} />
                    <span className="tk-phone-row-text">
                      <b>{task.title}</b>
                      {sub ? <span>{sub}</span> : null}
                    </span>
                    <Ic name="chevron-right" size={16} className="tk-muted" />
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </div>
  );
}

/* Long finished columns show their newest cards first and the rest on demand. */
function CardList({
  tasks,
  stage,
  onDrag,
  ...props
}: CardsProps & { tasks: Task[]; stage: BoardStage; onDrag?: (id: string) => void }) {
  const [all, setAll] = useState(false);
  const finished = tasks.every((t) => t.state === "done" || t.state === "canceled");
  const shown = all || !finished ? tasks : tasks.slice(0, FINISHED_SHOWN);
  return (
    <>
      <ul className="tk-cards">
        {shown.map((task) => (
          <TaskCardItem key={task.id} {...props} task={task} stage={stage} onDrag={onDrag} />
        ))}
      </ul>
      {shown.length < tasks.length ? (
        <Button size="sm" variant="ghost" onClick={() => setAll(true)}>
          Show all {tasks.length}
        </Button>
      ) : null}
    </>
  );
}

function TaskCardItem({
  task,
  stage,
  all,
  board,
  labelOf,
  device,
  readOnly,
  opened,
  onOpen,
  onMove,
  onDrag,
}: Omit<CardsProps, "cards"> & { task: Task; stage: BoardStage; onDrag?: (id: string) => void }) {
  const [menu, setMenu] = useState(false);
  const anchor = useRef<HTMLButtonElement>(null);
  const movable = !readOnly && task.allowed_actions.includes("move");
  const decision = pendingDecision(task);
  const children = childrenOf(all, task.id).length;
  const kind = stageKind(stage);
  const showState = !decision && addsToStage(task.state, kind) && taskLook(task.state).label !== stage.name;
  const frac = progressFraction(task);
  /* The agents go on while the owner decides about the list. */
  const waits = Boolean(decision) && decision?.kind !== "done_when_change";
  const showProg = task.progress.total > 0 && task.state !== "done" && !waits;

  return (
    <li
      className={cn("tk-card", opened === task.id && "is-on", task.state === "canceled" && "is-dim")}
      draggable={movable && Boolean(onDrag)}
      onDragStart={(event) => {
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("text/plain", task.title);
        onDrag?.(task.id);
      }}
      onDragEnd={() => onDrag?.("")}
    >
      {taskLook(task.state).live && !waits ? <RunBorder /> : null}
      <button type="button" className="tk-card-hit" onClick={() => onOpen(task.id)}>
        <span className="tk-card-title">{task.title}</span>
        {decision ? (
          <span className="tk-card-decision">
            <StatusGlyph glyph="alert" size={13} />
            <span>{decision.title}</span>
          </span>
        ) : showState ? (
          <TaskBadge state={task.state} />
        ) : null}
        {showProg ? (
          <span className="tk-card-prog">
            <Ic name="list-checks" size={12} className="tk-muted" />
            <span className="tk-card-frac">{frac}</span>
            <Progress value={task.progress.completed / task.progress.total} aria-label={taskProgressText(task)} />
          </span>
        ) : null}
        {children ? <span className="tk-card-line">{children === 1 ? "1 child task" : children + " child tasks"}</span> : null}
        <span className="tk-card-foot">
          <span className="tk-card-id tk-mono">{taskKey(task)}</span>
          <span className="tk-spacer" />
          <AgentMarks names={assigneesOf(task)} labelOf={labelOf} device={device} max={3} size={22} />
        </span>
      </button>
      {movable ? (
        <>
          <IconButton
            ref={anchor}
            size="sm"
            icon="ellipsis"
            className="tk-card-more"
            label={"Move " + task.title}
            aria-haspopup="menu"
            aria-expanded={menu}
            onClick={() => setMenu((v) => !v)}
          />
          <Menu anchorRef={anchor} open={menu} onClose={() => setMenu(false)} align="end">
            {board.stages.map((s) => (
              <MenuItem
                key={s.id}
                checked={s.id === stage.id}
                disabled={s.id === stage.id}
                onClick={() => {
                  setMenu(false);
                  onMove(task.id, s);
                }}
              >
                {s.id === stage.id ? s.name : "Move to " + s.name}
              </MenuItem>
            ))}
          </Menu>
        </>
      ) : null}
    </li>
  );
}

/* ------------------------------------------------------------------ */
/* New board                                                           */
/* ------------------------------------------------------------------ */

/* The kind says what a column means to the scheduler: where work waits, runs,
   is checked, asks the owner and ends. */
const gate = (id: string, kind: string, name: string) => ({ id, kind, name, required: true });
const VIDEO_STAGES: NonNullable<NewBoard["stages"]> = [
  { id: "ideas", name: "Ideas", kind: "todo" },
  { id: "research", name: "Research", kind: "custom" },
  { id: "script", name: "Script", kind: "custom" },
  { id: "generate_video", name: "Generate Video", kind: "in_progress" },
  { id: "editing", name: "Editing", kind: "custom" },
  { id: "review", name: "Review", kind: "review", gates: [gate("brand_review", "agent_review", "Brand review")] },
  { id: "approval", name: "Approval", kind: "need_you", gates: [gate("owner_approval", "human_approval", "Your approval")] },
  { id: "published", name: "Published", kind: "done", gates: [gate("receipt", "publication_receipt", "Publication receipt")] },
];

const START_FROM: { value: string; label: string; hint: string; input: Omit<NewBoard, "name"> }[] = [
  {
    value: "default",
    label: "Standard",
    hint: DEFAULT_STAGES.map((s) => s.name).join(", "),
    input: { source: "default" },
  },
  {
    value: "video",
    label: "Video content",
    hint: VIDEO_STAGES.map((s) => s.name).join(", "),
    input: { source: "draft", stages: VIDEO_STAGES },
  },
  { value: "blank", label: "Blank", hint: "Todo and Done. Add the stages between them yourself.", input: { source: "blank" } },
];

function NewBoardDialog({ onClose, onCreate }: { onClose: () => void; onCreate: (input: NewBoard) => Promise<void> }) {
  const [name, setName] = useState("");
  const [from, setFrom] = useState("default");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const ready = Boolean(name.trim());

  const submit = async () => {
    const start = START_FROM.find((s) => s.value === from);
    if (!ready || !start || saving) return;
    setSaving(true);
    setError("");
    try {
      await onCreate({ name: name.trim(), ...start.input });
    } catch (err) {
      setError(taskErrorText(err));
      setSaving(false);
    }
  };

  return (
    <Modal
      title="New board"
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Close
          </Button>
          <Button type="submit" form="tk-new-board" variant="primary" loading={saving} disabled={!ready || saving}>
            Create board
          </Button>
        </>
      }
    >
      <form
        id="tk-new-board"
        className="tk-form"
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        <Field label="Name">
          <Input data-autofocus value={name} onChange={(event) => setName(event.target.value)} />
        </Field>
        <div className="tk-options" role="radiogroup" aria-label="Start from">
          {START_FROM.map((start) => (
            <label key={start.value} className="tk-option">
              <Radio name="tk-board-from" checked={from === start.value} onChange={() => setFrom(start.value)} />
              <span>
                <b>{start.label}</b>
                <span>{start.hint}</span>
              </span>
            </label>
          ))}
        </div>
        {error ? <InlineError>{error}</InlineError> : null}
      </form>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* In a project chat                                                   */
/* ------------------------------------------------------------------ */

/* Only tasks started in this chat belong in its picker. */
export function ProjectSessionTask({
  project,
  sessionId,
  feed,
}: {
  project: Project;
  sessionId: string;
  feed?: TaskFeed;
}) {
  const scope = useMemo(() => (feed ? null : projectScope(project.id, project.device)), [feed, project.id, project.device]);
  const own: TaskFeed = useTaskFeed(scope);
  const active = feed ?? own;
  const tasks = useMemo(
    () => active.tasks
      .filter((task) => task.source_session_id === sessionId)
      .sort((a, b) =>
        Number(needsOwner(b)) - Number(needsOwner(a)) ||
        Number(isOpen(b)) - Number(isOpen(a)) ||
        b.created_at.localeCompare(a.created_at)
      ),
    [active.tasks, sessionId]
  );
  if (!tasks.length) return null;
  const pref = "lana.chat.task." + JSON.stringify([project.device, project.id, sessionId]);
  return <ChatTaskBar key={pref} pref={pref} project={project} feed={active} tasks={tasks} />;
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

function ChatTaskBar({ project, feed, tasks, pref }: { project: Project; feed: TaskFeed; tasks: Task[]; pref: string }) {
  const [picked, setPicked] = useState(() => readPref(pref));
  const [tab, setTab] = useState<TaskTab | null>(null);
  const task = taskById(tasks, picked) ?? tasks[0];
  if (!task) return null;
  const pick = (next: Task) => {
    setPicked(next.id);
    savePref(pref, next.id);
    setTab("overview");
  };
  const showProgress = task.progress.total > 0 && isOpen(task);
  const opened = picked === task.id && tab;
  return (
    <>
      <div className="tk-chat-bar">
        {tasks.length > 1 && <ChatTaskPicker tasks={tasks} selected={task} onPick={pick} />}
        <button
          type="button"
          className="tk-chat-summary"
          aria-haspopup="dialog"
          aria-expanded={!!opened}
          title={task.title}
          onClick={() => opened ? setTab(null) : pick(task)}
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
          <Ic name="chevron-right" size={15} />
        </button>
      </div>
      {opened && (
        <Drawer
          key={task.id}
          title={task.title}
          className="tk-drawer"
          onClose={() => setTab(null)}
          header={
            <Button
              variant="ghost"
              size="sm"
              icon="external-link"
              onClick={() => { window.location.hash = taskHash(project.id, task.id, opened); }}
            >
              Open in Tasks
            </Button>
          }
        >
          <TaskDetail
            task={task}
            feed={feed}
            tab={opened}
            onTab={setTab}
            onOpenTask={(id) => { window.location.hash = taskHash(project.id, id); }}
            onOpenSession={(attempt) => { window.location.hash = "#/sessions/" + encodeURIComponent(attempt.session_id); }}
            canOpenSession={(attempt) => attempt.session_kind === "chat"}
            onAskLeader={project.device || project.archived_at ? undefined : async (message) => {
              await sendMessage(task.source_session_id, message);
              setTab(null);
            }}
          />
        </Drawer>
      )}
    </>
  );
}

/* Share one live feed as the owner switches between project chats. */
export function useProjectSessionTasks(project: Project): (sessionId: string) => ReactNode {
  const scope = useMemo(() => projectScope(project.id, project.device), [project.id, project.device]);
  const feed = useTaskFeed(scope);
  return useCallback(
    (sessionId: string) => {
      return <ProjectSessionTask project={project} sessionId={sessionId} feed={feed} />;
    },
    [feed, project]
  );
}
