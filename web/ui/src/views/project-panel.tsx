import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Ic } from "../ui/icons";
import { FileIcon } from "../ui/file-icon";
import { FilePreviewBody } from "./file-preview-body";
import { FigcraftView } from "./workbench-figcraft";
import { isFigcraftPath } from "./workbench-figcraft-model";
import { Badge, Button, Menu, MenuItem, Modal, SearchInput, Tabs } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { ProjectIcon } from "./project-icon";
import {
  getProjectInstructions,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  listProjects,
  projectAttachmentURL,
} from "../api/projects";
import type {
  Project,
  ProjectAttachment,
  ProjectChat,
  ProjectGroup,
} from "../api/projects";
import { FilesTab } from "./workbench-files";
import { RemoteWorkbenchFiles } from "./workbench-remote-files";
import { RootFilesTab } from "./workbench-root";
import { LaptopChip } from "../components/laptop-chip";
import { useLiveDeviceName } from "../api/devices";
import {
  getGitFile,
  isTextFile,
  readPlainFile,
  readTextFile,
  type GitFileChange,
  type GitFileContent,
  type GitTextFile,
} from "../api/workbench-git";
import { openDesktopFile, type WorkbenchPreview } from "../api/workbench";
import { ApiError, errorMessage } from "../api/client";
import { CHAR_W, Code, DiffView, LINE_H, StatusLetter } from "./workbench-changes";
import { blockCommentStates } from "./workbench-git-model";
import { humanSize } from "./workbench-preview";
import { useVirtualRows } from "./workbench-virtual";
import { formatBytes } from "../lib/attachment-blocks";
import { agentLabel } from "./agent-label";
import { NewProjectDialog } from "./project-new";
import { AgentAvatar, AgentAvatarStack } from "./agent-avatar";
import { useRooms } from "./presence";
import "../styles/pages/project-panel.css";

/* Spec 94 REQ-PJ-033/034: the Project slide-over of a chat. 600 px from the
   right over a scrim, portalled on document.body like the Durable tasks session
   slider; Esc, the scrim and the ✕ close it. Files are the Workbench Files
   component rooted at the project folder. */

type PanelTab = "files" | "chats" | "instructions" | "agents";

export interface ProjectPanelProps {
  open: boolean;
  onClose: () => void;
  team?: boolean;
  chooseAnother?: boolean;
  pinned?: boolean;
  /* Spec 95: load projects from a linked laptop instead of local. */
  device?: string;
  deviceName?: string;
  projectId?: string;
  /* REQ-PJ-026: the topic this chat shows, for "This chat". */
  sessionId?: string;
  agent: string;
  onMention: (path: string) => void;
  onPick: (project: Project) => void;
}

/* The short home path used by the Workbench panel. */
function shortPath(path: string): string {
  return path.replace(/^\/(?:Users|home)\/[^/]+/, "~");
}

function baseName(path: string): string {
  const clean = path.replace(/\/+$/, "");
  return clean.slice(clean.lastIndexOf("/") + 1) || clean;
}

function dirName(path: string): string {
  const clean = path.replace(/\/+$/, "");
  const slash = clean.lastIndexOf("/");
  if (slash < 0) return "";
  return slash === 0 ? "/" : clean.slice(0, slash);
}

/* Relative path of an absolute file inside the project folder, for @mentions. */
function relativeTo(folder: string, abs: string): string {
  const base = folder.replace(/\/+$/, "");
  if (abs === base) {
    return "";
  }
  if (abs.startsWith(base + "/")) {
    return abs.slice(base.length + 1);
  }
  return abs;
}

function projectRole(project: Project, name: string): "lead" | "member" {
  return project.lead === name ? "lead" : "member";
}

interface PreviewMeta {
  language: string;
  lines: number;
  size: number;
}

/* The panel's Files tab has no status poll (its API calls stay the same), so
   the tree and the preview share this empty list rather than fetching one. */
const NO_CHANGES: GitFileChange[] = [];

/* Files the panel opens in the rendered Markdown view by default. */
function isMarkdownPath(path: string): boolean {
  return /\.(md|markdown)$/i.test(path);
}

function isMarkdownDescriptor(content: GitFileContent): content is WorkbenchPreview {
  return !isTextFile(content) && content.kind === "markdown";
}

/* The plain endpoint answers markdown and text files with a preview descriptor
   instead of their text; follow its raw_url so the preview shows the file. */
async function readPlainPreview(path: string): Promise<GitFileContent> {
  const content = await readPlainFile(path);
  if (
    !isTextFile(content) &&
    (content.kind === "markdown" || content.kind === "text") &&
    content.raw_url
  ) {
    try {
      const text = await readTextFile(path);
      const lines = text.split("\n");
      if (lines.length > 0 && lines[lines.length - 1] === "") {
        lines.pop();
      }
      const file: GitTextFile = {
        path: content.path || path,
        kind: "text",
        size: content.size || text.length,
        lines: lines.length,
        language: content.kind,
        text,
      };
      return file;
    } catch {
      return content;
    }
  }
  return content;
}

/* The code preview of one file, read-only, with the same line table as the
   Workbench viewer and only the rows on screen rendered. */
function PanelFileBody({
  worktree,
  path,
  plain,
  device,
  onMeta,
}: {
  worktree: string;
  path: string;
  plain: boolean;
  device?: string;
  onMeta: (meta: PreviewMeta | null) => void;
}) {
  const [file, setFile] = useState<GitFileContent | null>(null);
  const [error, setError] = useState("");
  const bodyRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let cancelled = false;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new file starts from an empty viewer
    setFile(null);
    setError("");
    (plain
      ? readPlainPreview(path)
      : device
        ? getGitFile(worktree, path, device)
        : getGitFile(worktree, path))
      .then((next) => !cancelled && setFile(next))
      .catch((err) => !cancelled && setError(errorMessage(err)));
    return () => {
      cancelled = true;
    };
  }, [worktree, path, plain, device]);

  const text = file && isTextFile(file) ? file : null;
  const lines = useMemo(() => {
    const all = text ? text.text.split("\n") : [];
    if (all.length && all[all.length - 1] === "") all.pop();
    return all;
  }, [text]);
  const heights = useMemo(() => lines.map(() => LINE_H), [lines]);
  const blocks = useMemo(() => blockCommentStates(lines, text?.language ?? ""), [lines, text?.language]);
  const longest = useMemo(() => lines.reduce((m, line) => Math.max(m, line.length), 0), [lines]);
  const win = useVirtualRows(bodyRef, heights);

  useEffect(() => {
    if (text) {
      onMeta({ language: text.language, lines: text.lines, size: text.size });
      return;
    }
    onMeta(file ? { language: file.kind, lines: 0, size: file.size } : null);
  }, [text, file, onMeta]);

  if (error) {
    return <p className="pj-preview-note">{error}</p>;
  }
  if (!file) {
    return <p className="pj-preview-note">Loading…</p>;
  }
  if (!isTextFile(file)) {
    return (
      <div className="pj-rich-preview">
        <FilePreviewBody data={file} />
      </div>
    );
  }
  return (
    <div className="pj-code wbg-code-view" ref={bodyRef}>
      <table
        className="wbg-diff-table"
        style={{ minWidth: 46 + 3 + 10 + Math.ceil(longest * CHAR_W) + 24 }}
      >
        <colgroup>
          <col className="wbg-col-ln" />
          <col className="wbg-col-gutter" />
          <col />
        </colgroup>
        <tbody>
          {win.top ? <tr className="wbg-spacer" style={{ height: win.top }} /> : null}
          {lines.slice(win.start, win.end).map((line, k) => {
            const n = win.start + k + 1;
            return (
              <tr key={n} className="wbg-dl">
                <td className="wbg-ln">{n}</td>
                <td className="wbg-gutter" />
                <td className="wbg-code">
                  <Code text={line} language={file.language} inBlock={blocks[n - 1]} />
                </td>
              </tr>
            );
          })}
          {win.bottom ? <tr className="wbg-spacer" style={{ height: win.bottom }} /> : null}
        </tbody>
      </table>
    </div>
  );
}

/* The rendered preview of a Markdown file: the plain endpoint answers it with
   a markdown descriptor; anything else falls back to the source view. */
function PanelMarkdownPreview({
  absPath,
  worktree,
  path,
  plain,
  onMeta,
}: {
  absPath: string;
  worktree: string;
  path: string;
  plain: boolean;
  onMeta: (meta: PreviewMeta | null) => void;
}) {
  const [state, setState] = useState<
    | { status: "loading" }
    | { status: "markdown"; file: WorkbenchPreview }
    | { status: "source" }
  >({ status: "loading" });

  useEffect(() => {
    let cancelled = false;
    readPlainFile(absPath)
      .then((content) => {
        if (cancelled) return;
        setState(
          isMarkdownDescriptor(content)
            ? { status: "markdown", file: content }
            : { status: "source" }
        );
      })
      .catch(() => !cancelled && setState({ status: "source" }));
    return () => {
      cancelled = true;
    };
  }, [absPath]);

  useEffect(() => {
    if (state.status === "markdown") {
      onMeta({ language: "markdown", lines: 0, size: state.file.size });
    }
  }, [state, onMeta]);

  if (state.status === "loading") {
    return <p className="pj-preview-note">Loading…</p>;
  }
  if (state.status === "source") {
    return (
      <PanelFileBody
        worktree={worktree}
        path={path}
        plain={plain}
        onMeta={onMeta}
      />
    );
  }
  return (
    <div className="pj-rich-preview">
      <FilePreviewBody data={state.file} />
    </div>
  );
}

function chatStatus(status: string): { label: string; tone: BadgeTone } {
  switch (status) {
    case "waiting_input":
    case "waiting_approval":
      return { label: "Needs you", tone: "amber" };
    case "running":
      return { label: "Working", tone: "accent" };
    case "failed":
      return { label: "Failed", tone: "red" };
    case "stopped":
      return { label: "Stopped", tone: "gray" };
    default:
      return { label: "Done", tone: "gray" };
  }
}

function agentStatus(state: string): { label: string; tone: BadgeTone } {
  switch (state) {
    case "working":
      return { label: "Working", tone: "accent" };
    case "waiting":
      return { label: "Waiting", tone: "amber" };
    case "problem":
      return { label: "Needs you", tone: "red" };
    default:
      return { label: "Idle", tone: "gray" };
  }
}

function ProjectPicker({
  agent,
  team,
  current,
  pinned,
  device,
  projects,
  loading,
  failed,
  retry,
  onClose,
  onSelect,
}: {
  agent: string;
  team?: boolean;
  current?: string;
  pinned?: boolean;
  device?: string;
  projects: Project[];
  loading: boolean;
  failed: boolean;
  retry: () => void;
  onClose: () => void;
  onSelect: (project: Project) => void;
}) {
  const { byName } = useRooms();
  const [mode, setMode] = useState<"create" | "link" | null>(null);
  const [query, setQuery] = useState("");
  const label = device ? agentLabel(device + "~" + agent, byName) : agentLabel(agent, byName);
  const filter = query.trim().toLowerCase();
  const matches = projects.filter((entry) =>
    entry.name.toLowerCase().includes(filter)
  );

  if (mode && !device) {
    return (
      <NewProjectDialog
        open
        initialMode={mode}
        chatAgent={agent}
        onClose={() => setMode(null)}
        onCreated={onSelect}
      />
    );
  }

  return (
    <Modal
      className="pj-picker"
      title={current ? "Choose another project" : "Choose a project"}
      onClose={onClose}
      footer={team || device ? null : (
        <>
          <Button icon="plus" onClick={() => setMode("create")}>
            New project
          </Button>
          <Button icon="folder-open" variant="ghost" onClick={() => setMode("link")}>
            Use existing folder
          </Button>
        </>
      )}
    >
      <p className="pj-picker-help">
        {pinned
          ? "Open a chat with " + label + " in the selected project."
          : "Your next message starts a topic in the selected project."}
      </p>
      {!current ? (
        <div className="pj-picker-context">
          <AgentAvatar name={agent} size="sm" device={device} />
          <span className="pj-picker-source">{label}'s Desk</span>
          <Badge>Current</Badge>
        </div>
      ) : null}
      {projects.length > 5 ? (
        <SearchInput
          aria-label="Search projects"
          placeholder="Search projects"
          value={query}
          kbd={null}
          onChange={(event) => setQuery(event.target.value)}
        />
      ) : null}
      {loading ? (
        <span className="pj-muted" role="status">Loading projects…</span>
      ) : failed ? (
        <div className="pj-picker-error" role="alert">
          Couldn’t load projects.
          <Button size="sm" onClick={retry}>Try again</Button>
        </div>
      ) : !matches.length ? (
        <p className="pj-muted" role="status">
          {filter ? "No matching projects." : current
            ? "No other projects for " + label + "."
            : label + " isn’t in any projects yet."}
        </p>
      ) : (
        <div className="pj-project-rows">
          {matches.map((entry) => (
            <button
              type="button"
              className="pj-project-row"
              key={entry.id}
              onClick={() => onSelect(entry)}
            >
              <ProjectIcon icon={entry.icon} color={entry.color} size={36} />
              <span className="pj-project-main">
                <span className="pj-project-name" title={entry.name}>{entry.name}</span>
                <span className="pj-project-sub">
                  {entry.stats.chats === 0 ? "No chats yet" :
                    entry.stats.chats === 1 ? "1 chat" : entry.stats.chats + " chats"}
                  {entry.stats.needs_you > 0 ? " · " + entry.stats.needs_you + " needs you" : ""}
                </span>
              </span>
              {!team && entry.lead === agent ? <span className="pj-role lead">Lead</span> : null}
              <Ic name="chevron-right" size={16} />
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}

export function ProjectPanel(props: ProjectPanelProps) {
  const key = props.device ? props.device + "~" + (props.projectId || "") : props.projectId;
  return props.open ? <OpenProjectPanel key={key} {...props} /> : null;
}

function OpenProjectPanel({
  team,
  chooseAnother,
  pinned,
  device,
  deviceName,
  onClose,
  projectId,
  sessionId,
  agent,
  onMention,
  onPick,
}: ProjectPanelProps) {
  const { byName } = useRooms();
  const liveDeviceName = useLiveDeviceName(device, deviceName);
  const [projects, setProjects] = useState<Project[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [tab, setTab] = useState<PanelTab>("files");
  const [selected, setSelected] = useState<string | null>(null);
  const [attachments, setAttachments] = useState<ProjectAttachment[]>([]);
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [groups, setGroups] = useState<ProjectGroup[]>([]);
  const [instructionFile, setInstructionFile] = useState<{
    path: string;
    status: "ready" | "error";
    text?: string;
    error?: string;
  } | null>(null);
  const [toast, setToast] = useState("");
  const [switchOpen, setSwitchOpen] = useState(false);
  const [fileMenuOpen, setFileMenuOpen] = useState(false);
  const [attOpen, setAttOpen] = useState(false);
  const [previewMode, setPreviewMode] = useState<"file" | "diff">("file");
  const [markdownView, setMarkdownView] = useState<"rendered" | "source">("rendered");
  const [previewMeta, setPreviewMeta] = useState<PreviewMeta | null>(null);
  const panelRef = useRef<HTMLElement>(null);
  const switchRef = useRef<HTMLButtonElement>(null);
  const fileMenuRef = useRef<HTMLButtonElement>(null);
  const treeScrollRef = useRef<HTMLDivElement>(null);
  const savedTreeScroll = useRef(0);
  const choosing = !projectId || chooseAnother;

  function retry() {
    setLoading(true);
    setFailed(false);
    setProjects([]);
    setAttempt((n) => n + 1);
  }

  /* Esc closes, like every drawer in the app. */
  useEffect(() => {
    if (choosing) {
      return undefined;
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        onClose();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [choosing, onClose]);

  useEffect(() => {
    let alive = true;
    void (device ? listProjects(undefined, device) : listProjects())
      .then((all) => {
        if (alive) {
          setProjects(Array.isArray(all) ? all : []);
        }
      })
      .catch(() => {
        if (alive) {
          setFailed(true);
        }
      })
      .finally(() => {
        if (alive) {
          setLoading(false);
        }
      });
    return () => {
      alive = false;
    };
  }, [attempt, device]);

  const project = useMemo(
    () => (!choosing ? projects.find((entry) => entry.id === projectId) || null : null),
    [projects, projectId, choosing]
  );
  const projectKey = project ? project.id : "";
  const agentCount = project ? 1 + (project.members ? project.members.length : 0) : 0;
  const branch = project?.folder_info.branch || "";
  const head = project?.folder_info.head || "";
  const instructionFileName = project
    ? project.folder_info.agents_md
      ? "AGENTS.md"
      : project.folder_info.claude_md
        ? "CLAUDE.md"
        : project.folder_info.project_md
          ? "PROJECT.md"
          : ""
    : "";
  const instructionPath =
    project && instructionFileName
      ? project.folder.replace(/\/+$/, "") + "/" + instructionFileName
      : "";

  /* A group is eligible only in projects it belongs to. */
  const agentProjects = useMemo(
    () =>
      projects.filter(
        (entry) =>
          !entry.archived_at &&
          (!chooseAnother || entry.id !== projectId) &&
          (team ? entry.groups?.includes(agent)
            : entry.lead === agent || entry.members?.includes(agent))
      ),
    [projects, agent, team, chooseAnother, projectId]
  );

  /* Chats and attachments are loaded per project while the panel is open. */
  useEffect(() => {
    if (!projectKey) {
      return undefined;
    }
    let alive = true;
    void (device ? listProjectChats(projectKey, device) : listProjectChats(projectKey))
      .then((list) => {
        if (alive) {
          setChats(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    void (device
      ? listProjectAttachments(projectKey, device)
      : listProjectAttachments(projectKey))
      .then((list) => {
        if (alive) {
          setAttachments(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [projectKey, device]);

  /* Project groups name the group chats in the Chats tab. */
  useEffect(() => {
    if (!projectKey || tab !== "chats") {
      return undefined;
    }
    let alive = true;
    void (device ? listProjectGroups(projectKey, device) : listProjectGroups(projectKey))
      .then((list) => {
        if (alive) {
          setGroups(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => {
        if (alive) {
          setGroups([]);
        }
      });
    return () => {
      alive = false;
    };
  }, [projectKey, tab, device]);

  /* The instructions tab is read-only: the folder's AGENTS.md, CLAUDE.md or
     PROJECT.md, the first that exists (REQ-PJ-027/028). */
  useEffect(() => {
    if (tab !== "instructions") {
      return undefined;
    }
    if (device) {
      if (!projectKey) {
        return undefined;
      }
      let alive = true;
      const keyPath = instructionPath || projectKey;
      getProjectInstructions(projectKey, device)
        .then((res) => {
          if (alive) {
            setInstructionFile({
              path: keyPath,
              status: "ready",
              text: res && typeof res.text === "string" ? res.text : "",
            });
          }
        })
        .catch((err) => {
          if (alive) {
            setInstructionFile({
              path: keyPath,
              status: "error",
              error: errorMessage(err),
            });
          }
        });
      return () => {
        alive = false;
      };
    }
    if (!instructionPath) {
      return undefined;
    }
    let alive = true;
    readTextFile(instructionPath)
      .then((text) => {
        if (alive) {
          setInstructionFile({
            path: instructionPath,
            status: "ready",
            text,
          });
        }
      })
      .catch((err) => {
        if (!alive) {
          return;
        }
        let message: string;
        if (err instanceof ApiError) {
          message = errorMessage(err);
        } else if (err instanceof Error && err.message) {
          message =
            err.message === "not text"
              ? "This file is not shown as text."
              : err.message;
        } else {
          message = errorMessage(err);
        }
        setInstructionFile({
          path: instructionPath,
          status: "error",
          error: message,
        });
      });
    return () => {
      alive = false;
    };
  }, [tab, instructionPath, device, projectKey]);

  useEffect(() => {
    if (!toast) {
      return undefined;
    }
    const timer = window.setTimeout(() => setToast(""), 2400);
    return () => window.clearTimeout(timer);
  }, [toast]);

  /* Focus the panel on open, so Escape and Tab act inside it. */
  useEffect(() => {
    panelRef.current?.focus({ preventScroll: true });
  }, [choosing]);

  const flash = useCallback((message: string) => setToast(message), []);

  const copyText = useCallback(
    (text: string) => {
      void navigator.clipboard?.writeText(text).catch(() => undefined);
    },
    []
  );

  const reportPreviewMeta = useCallback(
    (meta: PreviewMeta | null) => setPreviewMeta(meta),
    []
  );

  /* The tree stays mounted behind the preview, so the filter and its loaded
     folders survive; this also brings back the scroll position on Back. */
  function selectFile(path: string | null) {
    if (path) {
      savedTreeScroll.current = treeScrollRef.current?.scrollTop ?? 0;
      setSelected(path);
      setPreviewMode("file");
      setMarkdownView("rendered");
      setPreviewMeta(null);
      return;
    }
    setSelected(null);
  }

  useLayoutEffect(() => {
    if (!selected) {
      const el = treeScrollRef.current;
      if (el) {
        el.scrollTop = savedTreeScroll.current;
      }
    }
  }, [selected]);

  function pickProject(entry: Project) {
    onPick(entry);
    onClose();
  }

  /* Files mode: the folder when it is the repo root, the repo root when the
     folder sits inside one, a plain root tree otherwise. */
  const filesMode = useMemo<{ kind: "worktree"; worktree: string } | { kind: "root" }>(() => {
    if (!project) {
      return { kind: "root" };
    }
    const root = project.folder_info.git_root;
    if (root && root !== project.folder) {
      return { kind: "worktree", worktree: root };
    }
    if (root === project.folder) {
      return { kind: "worktree", worktree: project.folder };
    }
    return { kind: "root" };
  }, [project]);

  /* Absolute path and folder-relative path of the open file. */
  const selectedAbs = useMemo(() => {
    if (!selected || !project) {
      return "";
    }
    if (filesMode.kind === "root") {
      return selected;
    }
    return filesMode.worktree.replace(/\/+$/, "") + "/" + selected;
  }, [selected, project, filesMode]);
  const selectedRel = useMemo(() => {
    if (!selected || !project) {
      return "";
    }
    const rel = relativeTo(project.folder, selectedAbs);
    return rel || selected;
  }, [selected, project, selectedAbs]);

  function openProject() {
    if (!project || device) {
      return;
    }
    window.location.hash = "#/projects/" + encodeURIComponent(project.id);
    onClose();
  }

  function openInWorkbench() {
    if (!project || device) {
      return;
    }
    window.location.hash =
      "#/workbench?dir=" + encodeURIComponent(project.folder);
    onClose();
  }

  function mentionSelected() {
    if (!selectedRel) {
      return;
    }
    onMention(selectedRel);
    onClose();
  }

  function openWithAppSelected() {
    if (!selectedAbs || device) {
      return;
    }
    openDesktopFile(selectedAbs, "open")
      .then(() => flash("Opened in default app"))
      .catch((err) => flash(errorMessage(err)));
  }

  function revealSelected() {
    if (!selectedAbs || device) {
      return;
    }
    openDesktopFile(selectedAbs, "reveal")
      .then(() => flash("Revealed in Finder"))
      .catch(() => {
        copyText(selectedAbs);
        flash("Path copied · Reveal in Finder unavailable");
      });
  }

  /* Only the tree: no split pane and no empty-viewer placeholder. The preview
     replaces it, and FilesTab stays mounted so its filter survives Back. */
  function renderFileTree() {
    if (!project) {
      return null;
    }
    if (filesMode.kind === "worktree") {
      return (
        <FilesTab
          worktree={filesMode.worktree}
          changes={NO_CHANGES}
          selected={null}
          onSelect={selectFile}
        />
      );
    }
    return (
      <RootFilesTab
        root={{ path: project.folder, name: baseName(project.folder), repos: 0 }}
        summary={null}
        selected={null}
        onSelect={selectFile}
      />
    );
  }

  function renderPreview() {
    if (!project || !selected) {
      return null;
    }
    const plain = filesMode.kind === "root";
    const worktree = filesMode.kind === "worktree" ? filesMode.worktree : project.folder;
    const change = NO_CHANGES.find((entry) => entry.path === selected);
    const markdown = isMarkdownPath(selectedRel);
    return (
      <div className="pj-preview">
        <header className="pj-preview-head">
          <button
            type="button"
            className="pj-preview-back"
            aria-label="Back to files"
            onClick={() => selectFile(null)}
          >
            <Ic name="chevron-left" size={16} />
          </button>
          <FileIcon name={selectedRel} size={15} className="pj-preview-fileicon" />
          <span className="pj-preview-name" title={selectedRel}>
            {baseName(selectedRel)}
          </span>
          {change ? <StatusLetter status={change.status} /> : null}
          <span className="pj-spacer" />
          {plain ? null : (
            <span className="pj-file-seg" role="group" aria-label="View">
              <button
                type="button"
                className={previewMode === "file" ? "is-on" : ""}
                onClick={() => setPreviewMode("file")}
              >
                File
              </button>
              <button
                type="button"
                className={previewMode === "diff" ? "is-on" : ""}
                onClick={() => setPreviewMode("diff")}
              >
                Diff
              </button>
            </span>
          )}
          {markdown && previewMode === "file" ? (
            <span className="pj-file-seg" role="group" aria-label="Markdown view">
              <button
                type="button"
                className={markdownView === "rendered" ? "is-on" : ""}
                onClick={() => setMarkdownView("rendered")}
              >
                Preview
              </button>
              <button
                type="button"
                className={markdownView === "source" ? "is-on" : ""}
                onClick={() => setMarkdownView("source")}
              >
                Source
              </button>
            </span>
          ) : null}
          <span ref={fileMenuRef} className="pj-file-more">
            <button
              type="button"
              className="pj-icon-btn"
              aria-label="File actions"
              aria-haspopup="menu"
              aria-expanded={fileMenuOpen}
              onClick={() => setFileMenuOpen((value) => !value)}
            >
              <Ic name="ellipsis" size={16} />
            </button>
          </span>
          <Menu
            anchorRef={fileMenuRef}
            open={fileMenuOpen}
            onClose={() => setFileMenuOpen(false)}
            className="pj-file-menu"
          >
            <MenuItem icon="at-sign" onClick={mentionSelected}>
              Mention in chat
            </MenuItem>
            <MenuItem icon="external-link" onClick={openInWorkbench}>
              Open in Workbench
            </MenuItem>
            <MenuItem
              icon="copy"
              onClick={() => {
                setFileMenuOpen(false);
                copyText(selectedAbs);
                flash("Path copied");
              }}
            >
              Copy path
            </MenuItem>
            <MenuItem
              icon="app-window"
              onClick={() => {
                setFileMenuOpen(false);
                openWithAppSelected();
              }}
            >
              Open with default app
            </MenuItem>
            <MenuItem
              icon="folder-open"
              onClick={() => {
                setFileMenuOpen(false);
                revealSelected();
              }}
            >
              Reveal in Finder
            </MenuItem>
          </Menu>
        </header>
        <div className="pj-preview-body">
          {previewMode === "diff" && !plain ? (
            <div className="pj-preview-diff">
              <DiffView
                worktree={worktree}
                path={selected}
                scope="uncommitted"
                change={change}
              />
            </div>
          ) : isFigcraftPath(selectedRel) ? (
            <div className="pj-rich-preview">
              <FigcraftView
                key={(plain ? dirName(selectedAbs) : worktree) + "\0" + (plain ? baseName(selectedAbs) : selected)}
                worktree={plain ? dirName(selectedAbs) : worktree}
                path={plain ? baseName(selectedAbs) : selected}
                change={change}
              />
            </div>
          ) : markdown && markdownView === "rendered" ? (
            <PanelMarkdownPreview
              key={selectedAbs}
              absPath={selectedAbs}
              worktree={worktree}
              path={plain ? selectedAbs : selected}
              plain={plain}
              onMeta={reportPreviewMeta}
            />
          ) : (
            <PanelFileBody
              worktree={worktree}
              path={plain ? selectedAbs : selected}
              plain={plain}
              device={device}
              onMeta={reportPreviewMeta}
            />
          )}
        </div>
        <footer className="pj-preview-foot">
          <span className="pj-preview-meta">
            {previewMeta
              ? previewMeta.language +
                " · " +
                previewMeta.lines.toLocaleString() +
                " lines · " +
                humanSize(previewMeta.size)
              : ""}
          </span>
          <span className="pj-spacer" />
          <button
            type="button"
            className="pj-preview-mention"
            onClick={mentionSelected}
          >
            Mention in chat
          </button>
        </footer>
      </div>
    );
  }

  function renderChats() {
    if (!project) {
      return null;
    }
    const thisChat =
      chats.find((chat) => sessionId && chat.session_id === sessionId) ||
      chats.find((chat) => chat.agent === agent) ||
      null;
    const others = chats.filter(
      (chat) => !thisChat || chat.session_id !== thisChat.session_id
    );
    const chatsHref = (chat: ProjectChat) =>
      device
        ? "#/chats/" +
          encodeURIComponent(device + "~" + chat.agent) +
          "?project=" +
          encodeURIComponent(project.id) +
          "&session=" +
          encodeURIComponent(chat.session_id)
        : "#/projects/" +
          encodeURIComponent(project.id) +
          "/chats/" +
          encodeURIComponent(chat.agent) +
          "?session=" +
          encodeURIComponent(chat.session_id);
    const groupsByName: Record<string, ProjectGroup> = {};
    for (const entry of groups) {
      if (entry && entry.name) {
        groupsByName[entry.name] = entry;
      }
    }
    const groupFor = (name: string): ProjectGroup | null => {
      if (!name) {
        return null;
      }
      if (groupsByName[name]) {
        return groupsByName[name];
      }
      if ((project.groups || []).includes(name)) {
        return {
          name,
          display_name: name,
          lead: "",
          members: [],
          chats: 0,
        };
      }
      return null;
    };
    const renderChatRow = (chat: ProjectChat, className: string) => {
      const group = groupFor(chat.agent);
      const groupName = group
        ? (group.display_name || "").trim() || group.name
        : "";
      const members = group
        ? Array.from(
            new Set([group.lead, ...(group.members || [])].filter(Boolean))
          )
        : [];
      const label = group
        ? groupName
        : agentLabel(device ? device + "~" + chat.agent : chat.agent, byName);
      const title = (chat.title || "").trim() || label;
      const status = chatStatus(chat.status);
      return (
        <a
          className={className}
          key={chat.session_id}
          href={chatsHref(chat)}
          onClick={onClose}
        >
          {group ? (
            <AgentAvatarStack
              size="sm"
              max={3}
              className="pj-chat-avs"
              items={members.map((name) => ({ name }))}
              device={device}
            />
          ) : <AgentAvatar name={chat.agent} size="sm" device={device} />}
          <span className="pj-chat-main">
            <span className="pj-chat-title">{title}</span>
            {title !== label ? <span className="pj-chat-agent">{label}</span> : null}
          </span>
          <Badge tone={status.tone}>{status.label}</Badge>
        </a>
      );
    };
    return (
      <div className="pj-chats">
        <div className="pj-section-label">This chat</div>
        {thisChat ? (
          renderChatRow(thisChat, "pj-chat-row is-this")
        ) : (
          <p className="pj-muted">This room has not written here yet.</p>
        )}
        <div className="pj-section-label">
          {"Other chats in " + project.name}
        </div>
        {others.length === 0 ? (
          <p className="pj-muted">No other chats in this project.</p>
        ) : (
          others.map((chat) => renderChatRow(chat, "pj-chat-row"))
        )}
      </div>
    );
  }

  function renderInstructions() {
    if (!project) {
      return null;
    }
    const folder = project.folder;
    const openFolderHref = "#/projects/" + encodeURIComponent(project.id) + "/instructions";
    const keyPath = instructionPath || project.id;
    const fileCurrent =
      instructionFile && instructionFile.path === keyPath
        ? instructionFile
        : null;
    const remoteLaptop = liveDeviceName || "remote device";
    return (
      <div className="pj-instructions">
        <p className="pj-instructions-note">
          Agents read this file at the start of every chat.
        </p>
        {instructionFileName || (device && fileCurrent && fileCurrent.status === "ready" && fileCurrent.text) ? (
          <div className="pj-instructions-box">
            <div className="pj-instructions-head">
              <Ic name="file-text" size={15} />
              <span className="pj-instructions-file">
                {baseName(folder) + "/" + (instructionFileName || "AGENTS.md")}
              </span>
              <span className="pj-spacer" />
              {device ? (
                <span className="pj-muted">Edit on {remoteLaptop}</span>
              ) : (
                <Button as="a" size="sm" href={openFolderHref}>
                  Edit
                </Button>
              )}
            </div>
            <div className="pj-instructions-body">
              {!fileCurrent ? (
                <p className="pj-instructions-note">Loading…</p>
              ) : fileCurrent.status === "error" ? (
                <p className="pj-instructions-error" role="alert">
                  {fileCurrent.error}
                </p>
              ) : (
                <pre className="pj-instructions-text">
                  {fileCurrent.text ?? ""}
                </pre>
              )}
            </div>
          </div>
        ) : (
          <div className="pj-instructions-empty">
            <p>No AGENTS.md in this folder yet.</p>
            {device ? (
              <p className="pj-muted">Edit on {remoteLaptop}.</p>
            ) : (
              <Button as="a" size="sm" href={openFolderHref}>
                Create AGENTS.md
              </Button>
            )}
          </div>
        )}
      </div>
    );
  }

  function renderAgents() {
    if (!project) {
      return null;
    }
    const names = [project.lead, ...(project.members || [])].filter(Boolean);
    return (
      <div className="pj-agents">
        {names.map((name) => {
          const role = projectRole(project, name);
          const lookupKey = device ? device + "~" + name : name;
          const row = byName[lookupKey];
          const status = agentStatus(row && row.presence ? row.presence.state : "");
          const agentChatHref = device
            ? "#/chats/" +
              encodeURIComponent(device + "~" + name) +
              "?project=" +
              encodeURIComponent(project.id)
            : "#/projects/" + encodeURIComponent(project.id) + "/chats/" + encodeURIComponent(name);
          return (
            <div className="pj-agent-row" key={name}>
              <AgentAvatar name={name} size="md" device={device} />
              <span className="pj-agent-main">
                <span className="pj-agent-name">{agentLabel(lookupKey, byName)}</span>
                <span className="pj-agent-activity">{role === "lead" ? "Lead" : "Member"}</span>
              </span>
              <Badge tone={status.tone} title={row?.presence?.label}>{status.label}</Badge>
              {name === agent ? (
                <span className="pj-agent-activity">This chat</span>
              ) : (
                <Button as="a" size="sm" variant="ghost" icon="messages-square"
                  href={agentChatHref}
                  onClick={onClose}>
                  Chat
                </Button>
              )}
            </div>
          );
        })}
      </div>
    );
  }

  function renderProjectBody() {
    if (!project) {
      return null;
    }
    if (tab === "chats") {
      return renderChats();
    }
    if (tab === "instructions") {
      return renderInstructions();
    }
    if (tab === "agents") {
      return renderAgents();
    }
    if (device) {
      return (
        <div className="pj-files">
          <div className="pj-files-tree">
            {project.folder ? (
              <div style={{ minHeight: 280, display: "flex", flex: "1 1 auto" }}>
                <RemoteWorkbenchFiles
                  deviceId={device}
                  deviceName={liveDeviceName || "Remote"}
                  dir={project.folder}
                  fullWidth
                  hideDeviceChip
                  onClose={onClose}
                />
              </div>
            ) : null}
            <div className="pj-att">
              <div className="pj-att-divider" />
              <button
                type="button"
                className="pj-att-row"
                aria-expanded={attOpen}
                onClick={() => setAttOpen((value) => !value)}
              >
                <Ic name="paperclip" size={14} />
                <span className="pj-att-label">
                  {"Attachments · " + attachments.length}
                </span>
                <Ic
                  name={attOpen ? "chevron-down" : "chevron-right"}
                  size={13}
                  className="pj-att-chev"
                />
              </button>
              {attOpen ? (
                attachments.length ? (
                  attachments.map((file) => (
                    <a
                      className="pj-att-file"
                      key={file.path}
                      href={projectAttachmentURL(project.id, file.path, device)}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <FileIcon name={file.name} size={15} />
                      <span className="pj-att-file-name">{file.name}</span>
                      <span className="pj-att-file-size">
                        {formatBytes(file.size)}
                      </span>
                    </a>
                  ))
                ) : (
                  <p className="pj-att-empty">No attachments yet.</p>
                )
              ) : null}
            </div>
          </div>
        </div>
      );
    }
    return (
      <div className="pj-files">
        <div
          className="pj-files-tree"
          ref={treeScrollRef}
          hidden={!!selected}
          aria-hidden={selected ? true : undefined}
        >
          {renderFileTree()}
          <div className="pj-att">
            <div className="pj-att-divider" />
            <button
              type="button"
              className="pj-att-row"
              aria-expanded={attOpen}
              onClick={() => setAttOpen((value) => !value)}
            >
              <Ic name="paperclip" size={14} />
              <span className="pj-att-label">
                {"Attachments · " + attachments.length}
              </span>
              <Ic
                name={attOpen ? "chevron-down" : "chevron-right"}
                size={13}
                className="pj-att-chev"
              />
            </button>
            {attOpen ? (
              attachments.length ? (
                attachments.map((file) => (
                  <a
                    className="pj-att-file"
                    key={file.path}
                    href={projectAttachmentURL(project.id, file.path)}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    <FileIcon name={file.name} size={15} />
                    <span className="pj-att-file-name">{file.name}</span>
                    <span className="pj-att-file-size">
                      {formatBytes(file.size)}
                    </span>
                  </a>
                ))
              ) : (
                <p className="pj-att-empty">No attachments yet.</p>
              )
            ) : null}
          </div>
        </div>
        {selected ? renderPreview() : null}
      </div>
    );
  }

  if (choosing) {
    return (
      <ProjectPicker
        agent={agent}
        team={team}
        current={projectId}
        pinned={pinned}
        device={device}
        projects={agentProjects}
        loading={loading}
        failed={failed}
        retry={retry}
        onClose={onClose}
        onSelect={pickProject}
      />
    );
  }

  return createPortal(
    <>
      <div className="scrim enter pj-panel-scrim" onClick={onClose} />
      <aside
        className="pj-panel enter"
        role="dialog"
        aria-modal="true"
        aria-label="Project"
        ref={panelRef}
        tabIndex={-1}
      >
        {project ? (
          <>
            <header className="pj-head">
              <div className="pj-head-row">
                <ProjectIcon
                  icon={project.icon}
                  color={project.color}
                  size={32}
                />
                <button
                  type="button"
                  ref={switchRef}
                  className="pj-head-project"
                  aria-haspopup="menu"
                  aria-expanded={switchOpen}
                  onClick={() => setSwitchOpen((value) => !value)}
                >
                  <span className="pj-head-name-row">
                    <span className="pj-head-name">{project.name}</span>
                    {device && liveDeviceName ? <LaptopChip name={liveDeviceName} /> : null}
                    <Ic
                      name="chevron-down"
                      size={13}
                      className="pj-head-caret"
                    />
                  </span>
                  <span className="pj-head-sub">
                    {"Project · " +
                      agentLabel(device ? device + "~" + project.lead : project.lead, byName) +
                      " leads · " +
                      agentCount +
                      (agentCount === 1 ? " agent" : " agents")}
                  </span>
                </button>
                <span className="pj-head-actions">
                  {device ? null : (
                    <Button
                      size="sm"
                      variant="secondary"
                      icon="maximize-2"
                      onClick={openProject}
                    >
                      Open project
                    </Button>
                  )}
                  <button
                    type="button"
                    className="pj-icon-btn pj-close"
                    aria-label="Close project panel"
                    onClick={onClose}
                  >
                    <Ic name="x" size={16} />
                  </button>
                </span>
              </div>
              <div className="pj-facts">
                {project.folder_info.git && branch ? (
                  <span className="pj-branch" data-tip={branch + " · " + head}>
                    <Ic name="git-branch" size={13} />
                    <span className="mono">
                      {branch + (head ? " · " + head : "")}
                    </span>
                  </span>
                ) : null}
                <span className="pj-path mono" title={project.folder}>
                  {shortPath(project.folder)}
                </span>
              </div>
              <Menu
                anchorRef={switchRef}
                open={switchOpen}
                onClose={() => setSwitchOpen(false)}
                className="pj-switch-menu"
              >
                <div className="pj-menu-head">
                  <span className="pj-menu-head-title">Switch project</span>
                </div>
                {agentProjects.map((entry) => (
                  <MenuItem
                    key={entry.id}
                    checked={entry.id === project.id}
                    onClick={() => pickProject(entry)}
                  >
                    {entry.name}
                  </MenuItem>
                ))}
              </Menu>
            </header>
            <Tabs
              className="pj-tabs"
              value={tab}
              onChange={(value) => setTab(value as PanelTab)}
              items={[
                { value: "files", label: "Files", icon: "files" },
                {
                  value: "chats",
                  label: "Chats",
                  icon: "message-square",
                  count: project.stats.chats || undefined,
                },
                {
                  value: "instructions",
                  label: "Instructions",
                  icon: "book-open",
                },
                {
                  value: "agents",
                  label: "Agents",
                  icon: "users",
                  count: agentCount,
                },
              ]}
            />
            <div className="pj-body">{renderProjectBody()}</div>
          </>
        ) : (
          <>
            <header className="pj-head">
              <div className="pj-head-row">
                <span className="pj-head-name">Project</span>
                <button type="button" className="pj-icon-btn pj-close pj-head-actions"
                  aria-label="Close project panel" onClick={onClose}>
                  <Ic name="x" size={16} />
                </button>
              </div>
            </header>
            <div className="pj-picker-error" role="status">
              {loading ? "Loading project…" : failed ? "Couldn’t load projects." : "Project unavailable."}
              {!loading ? <Button size="sm" onClick={retry}>Try again</Button> : null}
            </div>
          </>
        )}
        {toast ? (
          <div className="pj-toast" role="status">
            {toast}
          </div>
        ) : null}
      </aside>
    </>,
    document.body
  );
}
