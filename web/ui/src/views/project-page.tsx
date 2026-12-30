/* eslint-disable react-hooks/set-state-in-effect -- loading a project or its chats resets its state before each request. */
import { useEffect, useRef, useState } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  getProject,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  removeProject,
  updateProject,
} from "../api/projects";
import type {
  Project,
  ProjectAttachment,
  ProjectChat,
  ProjectGroup,
} from "../api/projects";
import {
  Badge,
  Button,
  ErrorState,
  IconButton,
  Menu,
  MenuItem,
  Modal,
  Skeleton,
  Tabs,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar, AgentAvatarStack } from "./agent-avatar";
import { useAgentLabel } from "./agent-label";
import { FolderPicker } from "./agent-folder";
import { ChatWithMenu } from "./chat-with-menu";
import { ProjectChatView, ProjectComposer } from "./project-chat";
import { NewGroupDialog } from "./project-groups";
import { ProjectIcon } from "./project-icon";
import {
  ProjectAgentsTab,
  ProjectFilesTab,
  ProjectInstructionsTab,
  ProjectSettingsTab,
} from "./project-tabs";
import { ProjectTasks } from "./project-tasks";
import "../styles/pages/project-page.css";

const TAB_IDS = ["chats", "tasks", "files", "instructions", "agents", "settings"] as const;
type TabId = (typeof TAB_IDS)[number];

const SUMMARY_KEY = "lana.projects.summaryCollapsed";

export interface ProjectPageProps {
  id: string;
  tab?: string;
  agent?: string;
  session?: string;
}

/* The topbar breadcrumb names the loaded project; App reads this event so it
   can show the name instead of the id. */
const PROJECT_CRUMB_EVENT = "lana:project-crumb";

function publishProjectCrumb(id: string, name: string): void {
  if (typeof window === "undefined") {
    return;
  }
  window.dispatchEvent(
    new CustomEvent(PROJECT_CRUMB_EVENT, { detail: { id, name } })
  );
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

function sessionsChatLookup(
  chats: ProjectChat[],
  sessionId: string | undefined,
  agent: string
): ProjectChat | null {
  if (sessionId) {
    const exact = chats.find((chat) => chat.session_id === sessionId);
    if (exact) {
      return exact;
    }
  }
  return chats.find((chat) => chat.agent === agent) || null;
}

function groupDisplayName(group: ProjectGroup): string {
  return ((group.display_name || "").trim() || group.name || "").trim();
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
  group: ProjectGroup | null;
  labelOf: (name: string) => string;
  onOpen: (hash: string) => void;
  device?: string;
}

function ChatRow({
  chat,
  projectId,
  variant,
  folderMissing,
  group,
  labelOf,
  onOpen,
  device,
}: ChatRowProps) {
  const groupName = group ? groupDisplayName(group) : "";
  const members = group
    ? Array.from(new Set([group.lead, ...(group.members || [])].filter(Boolean)))
    : [];
  const title =
    (chat.title || "").trim() || (group ? groupName : "Untitled chat");
  const when = relativeTime(chat.updated_at);
  const displayName = group ? groupName : labelOf(chat.agent) || chat.agent;
  const preview = ((chat as ProjectChat & { preview?: string }).preview || "").trim();
  const subtitle = group && title === displayName
    ? members.map((name) => labelOf(name) || name).join(", ")
    : displayName;
  const sub = [subtitle, preview].filter(Boolean).join(" · ");
  const href = chatHash(projectId, chat.agent, chat.session_id);
  const open = () => onOpen(href);
  return (
    <div
      className={
        "pj-page-chat-row" +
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
        {group ? (
          <AgentAvatarStack
            size="sm"
            max={3}
            className="pj-chat-avatar"
            items={members.map((name) => ({ name }))}
            device={device}
          />
        ) : (
          <AgentAvatar name={chat.agent} size="28" className="pj-chat-avatar" device={device} />
        )}
        <span className="pj-page-chat-text">
          <span className="pj-page-chat-title">{title}</span>
          <span className="pj-chat-sub">{sub}</span>
        </span>
      </a>
      <span className="pj-chat-side">
        {variant === "attention" ? (
          <Button size="sm" className="pj-answer-btn" onClick={open}>
            Answer
          </Button>
        ) : null}
        {variant === "working" ? (
          <Badge tone={folderMissing ? "gray" : "violet"} dot className="pj-working-chip">
            {folderMissing ? "Paused" : "Working"}
          </Badge>
        ) : null}
        {variant !== "attention" && when ? (
          <span className="pj-chat-time">{when}</span>
        ) : null}
      </span>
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
  onSent: (sessionId: string) => void;
  onPickAgent: (name: string) => void;
  onPickGroup: (name: string) => void;
  onNewGroup: () => void;
  onAddAgent: () => void;
}

function ProjectStart({
  project,
  agent,
  variant,
  onSent,
  onPickAgent,
  onPickGroup,
  onNewGroup,
  onAddAgent,
}: ProjectStartProps) {
  const showNoGit = !project.folder_info?.git;
  const showNoInstructions = noInstructionsYet(project);
  return (
    <section
      className={"pj-empty" + (variant === "new-chat" ? " is-newchat" : "")}
      aria-label={variant === "new-chat" ? "New chat" : "Start a chat"}
    >
      {variant === "empty" ? (
        <>
          <ProjectIcon icon={project.icon} color={project.color} size={56} className="pj-empty-icon" />
          <h2 className="pj-empty-name">{project.name}</h2>
          <p className="pj-empty-q">What would you like to work on?</p>
        </>
      ) : null}
      <div className="pj-empty-composer">
        <ProjectComposer
          project={project}
          agent={agent}
          onSent={onSent}
          onPickAgent={onPickAgent}
          onPickGroup={onPickGroup}
          onNewGroup={onNewGroup}
          onAddAgent={onAddAgent}
        />
      </div>
      {variant === "empty" ? (
        <>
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
        </>
      ) : null}
    </section>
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
  const [projectGroups, setProjectGroups] = useState<ProjectGroup[]>([]);
  const [chatsStatus, setChatsStatus] = useState<"loading" | "ready" | "error">("loading");
  const [chatsError, setChatsError] = useState("");
  const [attachments, setAttachments] = useState<ProjectAttachment[]>([]);
  const [activeTab, setActiveTab] = useState<TabId>(() => (agent ? "chats" : normalizeTab(tab)));
  const [newChatAgent, setNewChatAgent] = useState<string | null>(null);
  const [agentMenuOpen, setAgentMenuOpen] = useState(false);
  const [phoneMenuOpen, setPhoneMenuOpen] = useState(false);
  const [groupDialogOpen, setGroupDialogOpen] = useState(false);
  const agentMenuRef = useRef<HTMLButtonElement>(null);
  const phoneMenuRef = useRef<HTMLSpanElement>(null);
  const labelOf = useAgentLabel();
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
    setAgentMenuOpen(false);
    setPhoneMenuOpen(false);
    setGroupDialogOpen(false);
    setShowAllRecent(false);
    setActionError("");
    getProject(id)
      .then((next) => {
        if (!alive) return;
        setProject(next);
        setChats([]);
        setProjectGroups([]);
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
    listProjectGroups(id)
      .then((list) => {
        if (alive) setProjectGroups(Array.isArray(list) ? list : []);
      })
      .catch(() => {
        if (alive) setProjectGroups([]);
      });
    return () => {
      alive = false;
    };
  }, [id, status, projectId, reloadKey]);

  /* A chat that started since the last request shows on the way back to the page.
     The current list stays when the request fails. */
  const chatsShown = useRef("");
  useEffect(() => {
    chatsShown.current = chatsStatus === "ready" ? projectId : "";
  }, [chatsStatus, projectId]);
  useEffect(() => {
    if (agent || chatsShown.current !== id) return;
    let alive = true;
    Promise.all([getProject(id), listProjectChats(id)])
      .then(([next, list]) => {
        if (!alive) return;
        setProject((current) => (current && current.id === id ? { ...current, stats: next.stats } : current));
        setChats(list || []);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [id, agent, activeTab]);

  const sessionId = session || hashQuery("session") || undefined;
  const crumbId = project?.id || "";
  const crumbName = project?.name || "";
  const routeChat = agent
    ? sessionsChatLookup(chats, sessionId, agent)
    : null;
  const routeChatTitle = (routeChat?.title || "").trim();
  // The room header already names the recipient. Only add a distinct topic.
  const routeGroup = projectGroups.find((entry) => entry.name === agent);
  const roomLabel = routeGroup ? groupDisplayName(routeGroup) : agent && labelOf(agent);
  const crumbLabel = routeChatTitle && routeChatTitle !== roomLabel && routeChatTitle !== agent
    ? crumbName + " / " + routeChatTitle
    : crumbName;
  useEffect(() => {
    if (!crumbId) {
      return undefined;
    }
    publishProjectCrumb(crumbId, crumbLabel);
    return () => publishProjectCrumb(crumbId, "");
  }, [crumbId, crumbLabel]);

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

  if (agent) {
    return (
      <main id="main" className="page project-page is-chat">
        <div className="pj-chat-view">
          <ProjectChatView project={project} agent={agent} sessionId={sessionId} />
        </div>
      </main>
    );
  }

  const agents = projectAgents(project);
  const folderInfo = project.folder_info;
  const folderMissing = folderInfo?.exists === false;
  const archived = Boolean(project.archived_at);
  const newChatDisabled = folderMissing || archived;
  const chatsCount = project.stats?.chats ?? chats.length;

  const groupByName: Record<string, ProjectGroup> = {};
  for (const entry of projectGroups) {
    if (entry && entry.name) {
      groupByName[entry.name] = entry;
    }
  }
  const groupFor = (agentName: string): ProjectGroup | null => {
    if (!agentName) {
      return null;
    }
    if (groupByName[agentName]) {
      return groupByName[agentName];
    }
    if ((project.groups || []).includes(agentName)) {
      return {
        name: agentName,
        display_name: agentName,
        lead: "",
        members: [],
        chats: 0,
      };
    }
    return null;
  };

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

  const openGroupChat = (name: string) => {
    setAgentMenuOpen(false);
    setNewChatAgent(null);
    setActiveTab("chats");
    goHash(chatHash(id, name));
  };

  const openNewGroupDialog = () => {
    setAgentMenuOpen(false);
    setGroupDialogOpen(true);
  };

  const openAddAgentTab = () => {
    setAgentMenuOpen(false);
    setActiveTab("agents");
    goHash("#/projects/" + encodeURIComponent(id) + "/agents?add=1");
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
                      <Ic name="git-branch" size={14} />
                      <span className="pj-mono">{folderInfo.branch || "detached"}</span>
                      {folderInfo.head ? (
                        <>
                          <span className="pj-summary-dot"> · </span>
                          <span className="pj-mono pj-summary-sha">{folderInfo.head}</span>
                        </>
                      ) : null}
                    </span>
                  </>
                ) : (
                  <span className="pj-page-muted">Not a git repo</span>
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
                  device={project.device}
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
  const showComposer = !newChatDisabled && (newChatAgent !== null || hashQuery("new") === "1");
  const composing = activeTab === "chats" && !newChatDisabled &&
    (showComposer || (chatsStatus === "ready" && chats.length === 0));

  const chatsBody = (
    <div className="pj-layout">
      <div className="pj-chats-col">
        {showComposer && chats.length > 0 ? (
          <ProjectStart
            project={project}
            agent={startAgent}
            variant="new-chat"
            onSent={(sid) => goHash(chatHash(id, startAgent, sid))}
            onPickAgent={openNewChat}
            onPickGroup={openGroupChat}
            onNewGroup={openNewGroupDialog}
            onAddAgent={openAddAgentTab}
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
        ) : chats.length === 0 && newChatDisabled ? null : chats.length === 0 ? (
          <ProjectStart
            project={project}
            agent={startAgent}
            variant="empty"
            onSent={(sid) => goHash(chatHash(id, startAgent, sid))}
            onPickAgent={openNewChat}
            onPickGroup={openGroupChat}
            onNewGroup={openNewGroupDialog}
            onAddAgent={openAddAgentTab}
          />
        ) : (
          <>
            {waiting.length > 0 ? (
              <section className="pj-section pj-section-attention" aria-label="Needs your attention">
                <h3 className="pj-section-title">NEEDS YOUR ATTENTION {waiting.length}</h3>
                <div className="pj-chat-box">
                  {waiting.map((chat) => (
                    <ChatRow
                      key={chat.session_id}
                      chat={chat}
                      projectId={id}
                      variant="attention"
                      folderMissing={folderMissing}
                      group={groupFor(chat.agent)}
                      labelOf={labelOf}
                      onOpen={goHash}
                      device={project.device}
                    />
                  ))}
                </div>
              </section>
            ) : null}
            {working.length > 0 ? (
              <section className="pj-section pj-section-working" aria-label="Working">
                <h3 className="pj-section-title">WORKING {working.length}</h3>
                <div className="pj-chat-box">
                  {working.map((chat) => (
                    <ChatRow
                      key={chat.session_id}
                      chat={chat}
                      projectId={id}
                      variant="working"
                      folderMissing={folderMissing}
                      group={groupFor(chat.agent)}
                      labelOf={labelOf}
                      onOpen={goHash}
                      device={project.device}
                    />
                  ))}
                </div>
              </section>
            ) : null}
            {recent.length > 0 ? (
              <section className="pj-section pj-section-recent" aria-label="Recent">
                <h3 className="pj-section-title">RECENT</h3>
                <div className="pj-chat-box">
                  {recent
                    .slice(0, showAllRecent ? recent.length : 8)
                    .map((chat) => (
                      <ChatRow
                        key={chat.session_id}
                        chat={chat}
                        projectId={id}
                        variant="recent"
                        folderMissing={folderMissing}
                        group={groupFor(chat.agent)}
                        labelOf={labelOf}
                        onOpen={goHash}
                        device={project.device}
                      />
                    ))}
                </div>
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

  /* Only one filled button per view: these tabs have their own main action. */
  const newChatVariant = ["tasks", "instructions", "settings"].includes(activeTab) ? "secondary" : "primary";

  const tabBody =
    activeTab === "tasks" ? (
      <ProjectTasks key={project.id} project={project} />
    ) : activeTab === "files" ? (
      <ProjectFilesTab project={project} onChange={setProject} />
    ) : activeTab === "instructions" ? (
      <ProjectInstructionsTab project={project} onChange={setProject} />
    ) : activeTab === "agents" ? (
      <ProjectAgentsTab project={project} onChange={setProject} addOnOpen={hashQuery("add") === "1"} />
    ) : activeTab === "settings" ? (
      <ProjectSettingsTab project={project} onChange={setProject} />
    ) : (
      chatsBody
    );

  return (
    <main id="main" className={"page project-page" + (activeTab === "tasks" ? " is-tasks" : "")}>
      <header className="pj-phone-bar">
        <a
          className="pj-icon-btn pj-phone-back"
          href="#/projects"
          aria-label="Back to projects"
        >
          <Ic name="arrow-left" size={20} />
        </a>
        <ProjectIcon icon={project.icon} color={project.color} size={26} />
        <span className="pj-phone-name" title={project.name}>
          {project.name}
        </span>
        <span ref={phoneMenuRef} className="pj-phone-more">
          <IconButton
            size="sm"
            icon="ellipsis"
            label="Project actions"
            aria-haspopup="menu"
            aria-expanded={phoneMenuOpen}
            onClick={() => setPhoneMenuOpen((open) => !open)}
          />
        </span>
        <Menu
          anchorRef={phoneMenuRef}
          open={phoneMenuOpen}
          onClose={() => setPhoneMenuOpen(false)}
          align="end"
        >
          <MenuItem
            icon="square-terminal"
            onClick={() => {
              setPhoneMenuOpen(false);
              goHash("#/workbench?dir=" + encodeURIComponent(project.folder));
            }}
          >
            Open in Workbench
          </MenuItem>
          <MenuItem
            icon="settings"
            onClick={() => {
              setPhoneMenuOpen(false);
              openTab("settings");
            }}
          >
            Settings
          </MenuItem>
        </Menu>
      </header>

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
                device={project.device}
              />
              <span>
                {labelOf(project.device ? project.device + "~" + project.lead : project.lead)} leads · {agents.length}{" "}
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
                    <Ic name="git-branch" size={14} />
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
            icon="square-terminal"
            className="pj-workbench-btn"
            onClick={() => goHash("#/workbench?dir=" + encodeURIComponent(project.folder))}
          >
            Open in Workbench
          </Button>
          <div className="pj-newchat">
            <Button
              variant={newChatVariant}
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
              className={"btn btn-" + newChatVariant + " pj-newchat-more"}
              aria-label="Choose agent"
              aria-haspopup="menu"
              aria-expanded={agentMenuOpen}
              disabled={newChatDisabled}
              onClick={() => setAgentMenuOpen((open) => !open)}
            >
              <Ic name="chevron-down" size={14} />
            </button>
            <ChatWithMenu
              project={project}
              current={newChatAgent ?? agent ?? project.lead}
              open={agentMenuOpen}
              onClose={() => setAgentMenuOpen(false)}
              anchorRef={agentMenuRef}
              align="end"
              onPick={(pick) => {
                if (pick.kind === "agent") {
                  openNewChat(pick.name);
                } else {
                  openGroupChat(pick.name);
                }
              }}
              onNewGroup={openNewGroupDialog}
              onAddAgent={openAddAgentTab}
            />
          </div>
        </div>
      </header>

      {archived ? (
        <div className="pj-banner pj-banner-info" role="status">
          <Ic name="archive" size={20} className="pj-banner-icon" />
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
          <Ic name="folder-x" size={20} className="pj-banner-icon" />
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
            { value: "tasks", label: "Tasks" },
            { value: "files", label: "Files" },
            { value: "instructions", label: "Instructions" },
            { value: "agents", label: "Agents", count: agents.length },
            { value: "settings", label: "Settings" },
          ]}
        />
      </div>

      <div className="pj-page-body">{tabBody}</div>

      {!composing && activeTab !== "tasks" ? (
        <div className="pj-phone-newbar">
          <Button
            variant="primary"
            icon="plus"
            disabled={newChatDisabled}
            onClick={() => openNewChat(project.lead)}
          >
            New chat in {project.name}
          </Button>
        </div>
      ) : null}

      {relinkOpen ? (
        <FolderPicker
          current=""
          title="Relink project folder"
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

      <NewGroupDialog
        project={project}
        open={groupDialogOpen}
        onClose={() => setGroupDialogOpen(false)}
        onCreated={(group) => {
          setGroupDialogOpen(false);
          openGroupChat(group.name);
        }}
      />
    </main>
  );
}
