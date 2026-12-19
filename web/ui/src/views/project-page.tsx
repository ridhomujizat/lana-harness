/* eslint-disable react-hooks/set-state-in-effect -- loading a project or its chats resets its state before each request. */
import { useEffect, useRef, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  getProject,
  listProjectAttachments,
  listProjectChats,
  removeProject,
  updateProject,
} from "../api/projects";
import type { Project, ProjectAttachment, ProjectChat } from "../api/projects";
import { listWorkbenchFolders } from "../api/workbench";
import type { WorkbenchFolderList } from "../api/workbench";
import {
  Badge,
  Button,
  ErrorState,
  IconButton,
  Input,
  Menu,
  MenuItem,
  Modal,
  Skeleton,
  Tabs,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar, AgentAvatarStack } from "./agent-avatar";
import { ProjectChatView, ProjectComposer } from "./project-chat";
import { ProjectIcon } from "./project-icon";
import {
  ProjectAgentsTab,
  ProjectFilesTab,
  ProjectInstructionsTab,
  ProjectSettingsTab,
} from "./project-tabs";
import "../styles/pages/project-page.css";

const TAB_IDS = ["chats", "files", "instructions", "agents", "settings"] as const;
type TabId = (typeof TAB_IDS)[number];

const SUMMARY_KEY = "lana.projects.summaryCollapsed";

export interface ProjectPageProps {
  id: string;
  tab?: string;
  agent?: string;
  session?: string;
}

function normalizeTab(value?: string): TabId {
  return (TAB_IDS as readonly string[]).includes(value || "")
    ? (value as TabId)
    : "chats";
}

function projectAgents(project: Project): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const name of [project.lead, ...(project.members || [])]) {
    if (!name || seen.has(name)) continue;
    seen.add(name);
    out.push(name);
  }
  return out;
}

function shortPath(folder: string): string {
  return (folder || "").replace(/^\/(?:Users|home)\/[^/]+/, "~");
}

function relativeTime(value: number): string {
  if (!value) return "";
  const ms = value < 1e12 ? value * 1000 : value;
  const diff = Math.max(0, Date.now() - ms);
  const sec = Math.floor(diff / 1000);
  if (sec < 60) return "just now";
  const min = Math.floor(sec / 60);
  if (min < 60) return min + "m ago";
  const hr = Math.floor(min / 60);
  if (hr < 24) return hr + "h ago";
  const day = Math.floor(hr / 24);
  if (day < 30) return day + "d ago";
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function hasFolderInstructions(project: Project): boolean {
  const info = project.folder_info;
  return Boolean(info?.agents_md || info?.project_md);
}

function instructionsLabel(project: Project): string {
  if (project.instructions?.source === "lana") return "Written in Lana";
  return hasFolderInstructions(project) ? "AGENTS.md from the folder" : "None yet";
}

function noInstructionsYet(project: Project): boolean {
  const source = project.instructions?.source === "lana" ? "lana" : "folder";
  if (source !== "folder") return false;
  if (hasFolderInstructions(project)) return false;
  return !(project.instructions?.notes || "").trim();
}

function hashQuery(key: string): string {
  const hash = window.location.hash || "";
  const index = hash.indexOf("?");
  if (index < 0) return "";
  return new URLSearchParams(hash.slice(index + 1)).get(key) || "";
}

function chatHash(projectId: string, agent: string, sessionId?: string): string {
  let hash =
    "#/projects/" +
    encodeURIComponent(projectId) +
    "/chats/" +
    encodeURIComponent(agent);
  if (sessionId) hash += "?session=" + encodeURIComponent(sessionId);
  return hash;
}

function goHash(hash: string): void {
  window.location.hash = hash;
}

function readSummaryOpen(): boolean {
  try {
    return window.localStorage.getItem(SUMMARY_KEY) !== "1";
  } catch {
    return true;
  }
}

function byUpdated(a: ProjectChat, b: ProjectChat): number {
  return b.updated_at - a.updated_at;
}

/* ------------------------------------------------------------------ */
/* Chat rows                                                           */
/* ------------------------------------------------------------------ */

interface ChatRowProps {
  chat: ProjectChat;
  projectId: string;
  variant: "attention" | "working" | "recent";
  folderMissing: boolean;
  onOpen: (hash: string) => void;
}

function ChatRow({ chat, projectId, variant, folderMissing, onOpen }: ChatRowProps) {
  const title = (chat.title || "").trim() || "Untitled chat";
  const href = chatHash(projectId, chat.agent, chat.session_id);
  const open = () => onOpen(href);
  return (
    <div
      className={
        "pj-chat-row" +
        (variant === "attention"
          ? " is-attention"
          : variant === "working"
            ? " is-working"
            : " is-recent")
      }
    >
      <a
        className="pj-chat-hit"
        href={href}
        onClick={(event) => {
          event.preventDefault();
          open();
        }}
      >
        <AgentAvatar name={chat.agent} size="28" className="pj-chat-avatar" />
        <span className="pj-chat-text">
          <span className="pj-chat-title">{title}</span>
          <span className="pj-chat-sub">
            {chat.agent} · {relativeTime(chat.updated_at)}
          </span>
        </span>
      </a>
      {variant === "attention" ? (
        <Button variant="primary" size="sm" className="pj-answer-btn" onClick={open}>
          Answer
        </Button>
      ) : variant === "working" ? (
        <span className="pj-working-chip">{folderMissing ? "Paused" : "Working"}</span>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Empty state / composer                                              */
/* ------------------------------------------------------------------ */

interface ProjectStartProps {
  project: Project;
  agent: string;
  variant: "empty" | "new-chat";
  onOpenTab: (tab: TabId) => void;
  onSent: (sessionId: string) => void;
}

function ProjectStart({ project, agent, variant, onOpenTab, onSent }: ProjectStartProps) {
  const showNoGit = !project.folder_info?.git;
  const showNoInstructions = noInstructionsYet(project);
  return (
    <section
      className={"pj-empty" + (variant === "new-chat" ? " is-newchat" : "")}
      aria-label={variant === "new-chat" ? "New chat" : "Start a chat"}
    >
      <ProjectIcon icon={project.icon} color={project.color} size={56} className="pj-empty-icon" />
      <h2 className="pj-empty-name">{project.name}</h2>
      <p className="pj-empty-q">What would you like to work on?</p>
      <div className="pj-empty-actions">
        <Button variant="secondary" icon="paperclip" onClick={() => onOpenTab("files")}>
          Add files
        </Button>
        <Button variant="secondary" icon="file-text" onClick={() => onOpenTab("instructions")}>
          Add instructions
        </Button>
      </div>
      <div className="pj-empty-composer">
        <ProjectComposer project={project} agent={agent} onSent={onSent} />
      </div>
      <p className="pj-empty-note">A chat is created when you send the first message.</p>
      <p className="pj-empty-meta">
        <span className="pj-mono">{shortPath(project.folder)}</span>
        {showNoGit ? (
          <>
            <span className="pj-meta-sep"> · </span>
            <span>Not a git repo</span>
          </>
        ) : null}
        {showNoInstructions ? (
          <>
            <span className="pj-meta-sep"> · </span>
            <span>No instructions yet</span>
          </>
        ) : null}
      </p>
    </section>
  );
}

/* ------------------------------------------------------------------ */
/* Relink folder picker (local helper until agent-folder exports one)   */
/* ------------------------------------------------------------------ */

interface FolderPickerDialogProps {
  onCancel: () => void;
  onChoose: (path: string) => void;
}

function FolderPickerDialog({ onCancel, onChoose }: FolderPickerDialogProps) {
  const [path, setPath] = useState("~");
  const [manual, setManual] = useState(false);
  const [typed, setTyped] = useState("");
  const [result, setResult] = useState<{ path: string; list: WorkbenchFolderList | null }>();
  const list = result?.path === path ? result.list : undefined;
  const selection = manual ? typed.trim() : list?.display || "";

  useEffect(() => {
    let active = true;
    listWorkbenchFolders(path)
      .then((next) => {
        if (active) setResult({ path, list: next });
      })
      .catch(() => {
        if (active) setResult({ path, list: null });
      });
    return () => {
      active = false;
    };
  }, [path]);

  return (
    <Modal
      title="Relink project folder"
      onClose={onCancel}
      footer={
        <div className="pj-picker-actions">
          <Button variant="ghost" onClick={() => setManual((value) => !value)}>
            {manual ? "Browse folders" : "Enter path"}
          </Button>
          <Button onClick={onCancel}>Cancel</Button>
          <Button variant="primary" disabled={!selection} onClick={() => selection && onChoose(selection)}>
            Use folder
          </Button>
        </div>
      }
    >
      {manual ? (
        <div className="pj-picker-manual">
          <label className="label" htmlFor="pj-picker-path">
            Folder path
          </label>
          <Input
            id="pj-picker-path"
            autoComplete="off"
            spellCheck={false}
            placeholder="~/Documents/Project"
            value={typed}
            onChange={(event) => setTyped(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && selection) {
                event.preventDefault();
                onChoose(selection);
              }
            }}
          />
          <p className="hint">Use a full path or start with ~/ for your home folder.</p>
        </div>
      ) : (
        <div className="pj-picker-browser">
          <div className="pj-picker-location">
            <IconButton
              icon="arrow-up"
              label="Go to parent folder"
              disabled={!list?.parent}
              onClick={() => list?.parent && setPath(list.parent)}
            />
            <span aria-live="polite">
              {list
                ? list.parent
                  ? list.display
                  : "Home"
                : list === null
                  ? "Folder unavailable"
                  : "Loading folders…"}
            </span>
          </div>
          <div className="pj-picker-list">
            {list === null ? (
              <p role="alert">Can’t open this folder. You can enter a path manually.</p>
            ) : null}
            {list?.entries.map((entry) => (
              <button
                key={entry.path}
                type="button"
                className="pj-picker-entry"
                onClick={() => setPath(entry.path)}
              >
                <Ic name="folder" size={15} />
                <span>{entry.name}</span>
                <Ic name="chevron-right" size={14} />
              </button>
            ))}
            {list && list.entries.length === 0 ? (
              <p className="hint">No subfolders here.</p>
            ) : null}
          </div>
        </div>
      )}
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Page                                                                */
/* ------------------------------------------------------------------ */

export function ProjectPage({ id, tab, agent, session }: ProjectPageProps) {
  const [project, setProject] = useState<Project | null>(null);
  const [status, setStatus] = useState<"loading" | "ready" | "error" | "missing">("loading");
  const [loadError, setLoadError] = useState("");
  const [reloadKey, setReloadKey] = useState(0);
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [chatsStatus, setChatsStatus] = useState<"loading" | "ready" | "error">("loading");
  const [chatsError, setChatsError] = useState("");
  const [attachments, setAttachments] = useState<ProjectAttachment[]>([]);
  const [activeTab, setActiveTab] = useState<TabId>(() => (agent ? "chats" : normalizeTab(tab)));
  const [newChatAgent, setNewChatAgent] = useState<string | null>(null);
  const [agentMenuOpen, setAgentMenuOpen] = useState(false);
  const agentMenuRef = useRef<HTMLButtonElement>(null);
  const [showAllRecent, setShowAllRecent] = useState(false);
  const [summaryOpen, setSummaryOpen] = useState(readSummaryOpen);
  const [relinkOpen, setRelinkOpen] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    let alive = true;
    setStatus("loading");
    setLoadError("");
    setNewChatAgent(null);
    setShowAllRecent(false);
    setActionError("");
    getProject(id)
      .then((next) => {
        if (!alive) return;
        setProject(next);
        setChats([]);
        setAttachments([]);
        setChatsStatus("loading");
        setStatus("ready");
      })
      .catch((err) => {
        if (!alive) return;
        if (err instanceof ApiError && err.status === 404) {
          setStatus("missing");
          return;
        }
        setLoadError(errorMessage(err));
        setStatus("error");
      });
    return () => {
      alive = false;
    };
  }, [id, reloadKey]);

  useEffect(() => {
    setActiveTab(agent ? "chats" : normalizeTab(tab));
  }, [tab, agent]);

  const projectId = project?.id || "";

  useEffect(() => {
    if (status !== "ready" || !projectId || projectId !== id) return;
    let alive = true;
    setChatsStatus("loading");
    setChatsError("");
    listProjectChats(id)
      .then((list) => {
        if (!alive) return;
        setChats(list || []);
        setChatsStatus("ready");
      })
      .catch((err) => {
        if (!alive) return;
        setChatsError(errorMessage(err));
        setChatsStatus("error");
      });
    listProjectAttachments(id)
      .then((list) => {
        if (alive) setAttachments(list || []);
      })
      .catch(() => {
        if (alive) setAttachments([]);
      });
    return () => {
      alive = false;
    };
  }, [id, status, projectId, reloadKey]);

  if (status === "loading") {
    return (
      <main id="main" className="page project-page">
        <span className="sr" role="status">
          Loading project…
        </span>
        <Skeleton width={220} height={24} />
        <Skeleton width="100%" height={72} radius={12} />
        <Skeleton width="100%" height={260} radius={12} />
      </main>
    );
  }

  if (status === "error") {
    return (
      <main id="main" className="page project-page">
        <div className="panel" role="alert">
          <ErrorState
            icon="cloud-alert"
            title="Could not load the project"
            text={loadError}
            action={
              <Button variant="secondary" onClick={() => setReloadKey((value) => value + 1)}>
                Try again
              </Button>
            }
          />
        </div>
        <div className="pj-state-actions">
          <Button as="a" variant="secondary" href="#/projects">
            Back to projects
          </Button>
        </div>
      </main>
    );
  }

  if (status === "missing" || !project) {
    return (
      <main id="main" className="page project-page">
        <header className="ph">
          <div>
            <h1>Project not found</h1>
            <p>
              No project exists with the id <code>{id}</code>.
            </p>
          </div>
          <div className="acts">
            <Button as="a" variant="secondary" href="#/projects">
              Back to projects
            </Button>
          </div>
        </header>
      </main>
    );
  }

  const agents = projectAgents(project);
  const folderInfo = project.folder_info;
  const folderMissing = folderInfo?.exists === false;
  const archived = Boolean(project.archived_at);
  const newChatDisabled = folderMissing || archived;
  const chatsCount = project.stats?.chats ?? chats.length;
  const sessionId = session || hashQuery("session") || undefined;

  const waiting = chats.filter((chat) => chat.status === "waiting_input").sort(byUpdated);
  const working = chats.filter((chat) => chat.status === "running").sort(byUpdated);
  const recent = chats
    .filter((chat) => chat.status !== "waiting_input" && chat.status !== "running")
    .sort(byUpdated);

  const openTab = (next: TabId) => {
    setNewChatAgent(null);
    setActiveTab(next);
    goHash("#/projects/" + encodeURIComponent(id) + "/" + next);
  };

  const switchTab = (value: string) => openTab(normalizeTab(value));

  const openNewChat = (name: string) => {
    setAgentMenuOpen(false);
    if (newChatDisabled) return;
    setActiveTab("chats");
    setNewChatAgent(name);
  };

  const toggleSummary = () => {
    setSummaryOpen((open) => {
      const next = !open;
      try {
        window.localStorage.setItem(SUMMARY_KEY, next ? "0" : "1");
      } catch {
        /* Storage is optional. */
      }
      return next;
    });
  };

  const copyFolder = () => {
    try {
      void navigator.clipboard?.writeText(project.folder);
    } catch {
      /* Clipboard is optional. */
    }
  };

  const restoreArchived = async () => {
    setActionError("");
    try {
      const updated = await updateProject(id, { archived: false });
      setProject(updated);
    } catch (err) {
      setActionError(errorMessage(err));
    }
  };

  const relinkFolder = async (folder: string) => {
    setRelinkOpen(false);
    setActionError("");
    try {
      const updated = await updateProject(id, { folder });
      setProject(updated);
    } catch (err) {
      setActionError(errorMessage(err));
    }
  };

  const removeFromLana = async () => {
    setRemoving(true);
    setActionError("");
    try {
      await removeProject(id);
      setConfirmRemove(false);
      goHash("#/projects");
    } catch (err) {
      setConfirmRemove(false);
      setActionError(errorMessage(err));
    } finally {
      setRemoving(false);
    }
  };

  const summary = (
    <aside
      className={"pj-summary-col" + (summaryOpen ? "" : " is-collapsed")}
      aria-label="Project summary"
    >
      <section className="pj-summary-card">
        <div className="pj-summary-head">
          {summaryOpen ? <h2 className="pj-summary-title">Summary</h2> : null}
          <IconButton
            size="sm"
            icon={summaryOpen ? "chevron-right" : "chevron-left"}
            tip={summaryOpen ? "Hide summary" : "Show summary"}
            label={summaryOpen ? "Hide summary" : "Show summary"}
            onClick={toggleSummary}
          />
        </div>
        {summaryOpen ? (
          <dl className="pj-summary-list">
            <div className="pj-summary-row">
              <dt>Folder</dt>
              <dd className="pj-summary-dd">
                <span className="pj-mono pj-summary-path" data-tip={project.folder}>
                  {shortPath(project.folder)}
                </span>
                <IconButton
                  size="xs"
                  icon="copy"
                  tip="Copy path"
                  label="Copy folder path"
                  onClick={copyFolder}
                />
              </dd>
            </div>
            <div className="pj-summary-row">
              <dt>Git</dt>
              <dd className="pj-summary-dd">
                {folderInfo?.git ? (
                  <>
                    <span className="pj-git-line">
                      <Ic name="git-branch" size={13} />
                      <span className="pj-mono">{folderInfo.branch || "detached"}</span>
                      {folderInfo.head ? (
                        <>
                          <span className="pj-summary-dot"> · </span>
                          <span className="pj-mono pj-summary-sha">{folderInfo.head}</span>
                        </>
                      ) : null}
                    </span>
                    {folderInfo.branch ? (
                      <Badge tone="green" className="pj-clean-chip">
                        Clean
                      </Badge>
                    ) : null}
                  </>
                ) : (
                  <span className="pj-muted">Not a git repo</span>
                )}
              </dd>
            </div>
            <div className="pj-summary-row">
              <dt>Agents</dt>
              <dd className="pj-summary-dd">
                <AgentAvatarStack
                  size="sm"
                  max={4}
                  items={agents.map((name) => ({ name }))}
                />
                <span>
                  {agents.length} {agents.length === 1 ? "agent" : "agents"}
                </span>
              </dd>
            </div>
            <div className="pj-summary-row">
              <dt>Instructions</dt>
              <dd className="pj-summary-dd">
                <span>{instructionsLabel(project)}</span>
              </dd>
            </div>
            <div className="pj-summary-row">
              <dt>Files</dt>
              <dd className="pj-summary-dd">
                <span>
                  {attachments.length}{" "}
                  {attachments.length === 1 ? "attachment" : "attachments"}
                </span>
              </dd>
            </div>
          </dl>
        ) : null}
      </section>
    </aside>
  );

  const startAgent = newChatAgent ?? project.lead;

  const chatsBody = (
    <div className="pj-layout">
      <div className="pj-chats-col">
        {newChatAgent && chats.length > 0 ? (
          <ProjectStart
            project={project}
            agent={newChatAgent}
            variant="new-chat"
            onOpenTab={openTab}
            onSent={(sid) => goHash(chatHash(id, newChatAgent, sid))}
          />
        ) : null}
        {chatsStatus === "loading" ? (
          <div className="pj-loading" role="status">
            <span className="sr">Loading chats…</span>
            <Skeleton width="100%" height={52} radius={8} />
            <Skeleton width="100%" height={52} radius={8} />
            <Skeleton width="100%" height={52} radius={8} />
          </div>
        ) : chatsStatus === "error" ? (
          <ErrorState
            icon="cloud-alert"
            size="sm"
            title="Could not load chats"
            text={chatsError}
            action={
              <Button size="sm" onClick={() => setReloadKey((value) => value + 1)}>
                Try again
              </Button>
            }
          />
        ) : chats.length === 0 ? (
          <ProjectStart
            project={project}
            agent={startAgent}
            variant="empty"
            onOpenTab={openTab}
            onSent={(sid) => goHash(chatHash(id, startAgent, sid))}
          />
        ) : (
          <>
            {waiting.length > 0 ? (
              <section className="pj-section pj-section-attention" aria-label="Needs your attention">
                <h3 className="pj-section-title">NEEDS YOUR ATTENTION {waiting.length}</h3>
                {waiting.map((chat) => (
                  <ChatRow
                    key={chat.session_id}
                    chat={chat}
                    projectId={id}
                    variant="attention"
                    folderMissing={folderMissing}
                    onOpen={goHash}
                  />
                ))}
              </section>
            ) : null}
            {working.length > 0 ? (
              <section className="pj-section pj-section-working" aria-label="Working">
                <h3 className="pj-section-title">WORKING {working.length}</h3>
                {working.map((chat) => (
                  <ChatRow
                    key={chat.session_id}
                    chat={chat}
                    projectId={id}
                    variant="working"
                    folderMissing={folderMissing}
                    onOpen={goHash}
                  />
                ))}
              </section>
            ) : null}
            {recent.length > 0 ? (
              <section className="pj-section pj-section-recent" aria-label="Recent">
                <h3 className="pj-section-title">RECENT</h3>
                {recent
                  .slice(0, showAllRecent ? recent.length : 8)
                  .map((chat) => (
                    <ChatRow
                      key={chat.session_id}
                      chat={chat}
                      projectId={id}
                      variant="recent"
                      folderMissing={folderMissing}
                      onOpen={goHash}
                    />
                  ))}
                {!showAllRecent && recent.length > 8 ? (
                  <button
                    type="button"
                    className="pj-older-btn"
                    onClick={() => setShowAllRecent(true)}
                  >
                    Show {recent.length - 8} older chats
                  </button>
                ) : null}
              </section>
            ) : null}
          </>
        )}
      </div>
      {summary}
    </div>
  );

  const tabBody =
    agent && activeTab === "chats" ? (
      <div className="pj-chat-view">
        <ProjectChatView project={project} agent={agent} sessionId={sessionId} />
      </div>
    ) : activeTab === "files" ? (
      <ProjectFilesTab project={project} onChange={setProject} />
    ) : activeTab === "instructions" ? (
      <ProjectInstructionsTab project={project} onChange={setProject} />
    ) : activeTab === "agents" ? (
      <ProjectAgentsTab project={project} onChange={setProject} />
    ) : activeTab === "settings" ? (
      <ProjectSettingsTab project={project} onChange={setProject} />
    ) : (
      chatsBody
    );

  return (
    <main id="main" className="page project-page">
      <header className="ph pj-header">
        <div className="pj-identity">
          <ProjectIcon
            icon={project.icon}
            color={project.color}
            size={44}
            className="pj-header-icon"
          />
          <div className="pj-heading">
            <h1 className="pj-name">{project.name}</h1>
            <p className="pj-meta">
              <AgentAvatarStack
                size="sm"
                max={4}
                items={agents.map((name) => ({ name }))}
              />
              <span>
                {project.lead} leads · {agents.length}{" "}
                {agents.length === 1 ? "agent" : "agents"}
              </span>
              <span className="pj-meta-sep" aria-hidden="true">
                ·
              </span>
              <span>
                {chatsCount} {chatsCount === 1 ? "chat" : "chats"}
              </span>
              {folderInfo?.git && folderInfo.branch ? (
                <>
                  <span className="pj-meta-sep" aria-hidden="true">
                    ·
                  </span>
                  <span className="pj-meta-branch">
                    <Ic name="git-branch" size={13} />
                    <span className="pj-mono">{folderInfo.branch}</span>
                  </span>
                </>
              ) : null}
            </p>
          </div>
        </div>
        <div className="acts pj-header-actions">
          <Button
            variant="secondary"
            icon="terminal"
            className="pj-workbench-btn"
            onClick={() => goHash("#/workbench?dir=" + encodeURIComponent(project.folder))}
          >
            Open in Workbench
          </Button>
          <div className="pj-newchat">
            <Button
              variant="primary"
              icon="plus"
              className="pj-newchat-main"
              disabled={newChatDisabled}
              onClick={() => openNewChat(project.lead)}
            >
              New chat
            </Button>
            <button
              ref={agentMenuRef}
              type="button"
              className="btn btn-primary pj-newchat-more"
              aria-label="Choose agent"
              aria-haspopup="menu"
              aria-expanded={agentMenuOpen}
              disabled={newChatDisabled}
              onClick={() => setAgentMenuOpen((open) => !open)}
            >
              <Ic name="chevron-down" size={14} />
            </button>
            <Menu
              anchorRef={agentMenuRef}
              align="end"
              open={agentMenuOpen}
              onClose={() => setAgentMenuOpen(false)}
              className="pj-agent-menu"
            >
              {agents.map((name) => (
                <MenuItem
                  key={name}
                  right={
                    name === project.lead ? (
                      <span className="pj-lead-tag">Lead</span>
                    ) : undefined
                  }
                  onClick={() => openNewChat(name)}
                >
                  {name}
                </MenuItem>
              ))}
            </Menu>
          </div>
        </div>
      </header>

      {archived ? (
        <div className="pj-banner pj-banner-info" role="status">
          <Ic name="archive" size={18} className="pj-banner-icon" />
          <div className="pj-banner-text">
            <strong>Archived · chats are read-only</strong>
          </div>
          <div className="pj-banner-actions">
            <Button variant="secondary" size="sm" onClick={() => void restoreArchived()}>
              Restore
            </Button>
          </div>
        </div>
      ) : null}

      {folderMissing ? (
        <div className="pj-banner pj-banner-error" role="alert">
          <Ic name="folder-x" size={18} className="pj-banner-icon" />
          <div className="pj-banner-text">
            <strong>Folder not found</strong>
            <p>
              <span className="pj-mono">{project.folder}</span> was moved or deleted. Chats are
              still here, but agents can't work until you relink the folder.
            </p>
          </div>
          <div className="pj-banner-actions">
            <Button variant="secondary" size="sm" onClick={() => setRelinkOpen(true)}>
              Relink folder…
            </Button>
            <Button variant="danger-ghost" size="sm" onClick={() => setConfirmRemove(true)}>
              Remove from Lana
            </Button>
          </div>
        </div>
      ) : null}

      {actionError ? (
        <div className="pj-banner pj-banner-error" role="alert">
          <Ic name="circle-alert" size={16} className="pj-banner-icon" />
          <div className="pj-banner-text">{actionError}</div>
        </div>
      ) : null}

      <div className="pj-tabbar">
        <Tabs
          aria-label="Project sections"
          value={activeTab}
          onChange={switchTab}
          items={[
            { value: "chats", label: "Chats", count: chatsCount },
            { value: "files", label: "Files" },
            { value: "instructions", label: "Instructions" },
            { value: "agents", label: "Agents", count: agents.length },
            { value: "settings", label: "Settings" },
          ]}
        />
      </div>

      <div className="pj-body">{tabBody}</div>

      {relinkOpen ? (
        <FolderPickerDialog
          onCancel={() => setRelinkOpen(false)}
          onChoose={(folder) => void relinkFolder(folder)}
        />
      ) : null}

      {confirmRemove ? (
        <Modal
          title="Remove from Lana"
          onClose={() => setConfirmRemove(false)}
          footer={
            <>
              <Button variant="ghost" onClick={() => setConfirmRemove(false)}>
                Cancel
              </Button>
              <Button
                variant="danger"
                loading={removing}
                onClick={() => void removeFromLana()}
              >
                Remove from Lana
              </Button>
            </>
          }
        >
          <p>
            Remove <strong>{project.name}</strong> from Lana? Its chats stay as chats without a
            project. The folder itself is never deleted.
          </p>
        </Modal>
      ) : null}
    </main>
  );
}
