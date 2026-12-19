import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Ic } from "../ui/icons";
import { Badge, Button, Menu, MenuItem, Tabs } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { ProjectIcon } from "./project-icon";
import {
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  listProjects,
} from "../api/projects";
import type {
  Project,
  ProjectAttachment,
  ProjectChat,
  ProjectGroup,
} from "../api/projects";
import { FilesTab } from "./workbench-files";
import { RootFilesTab } from "./workbench-root";
import { readPlainFile } from "../api/workbench-git";
import { agentLabel } from "./agent-label";
import { AgentAvatarStack } from "./agent-avatar";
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
  /* "" / undefined opens the "Work on a project" state (CP · 3). */
  projectId?: string;
  /* REQ-PJ-026: the topic this chat shows, for "This chat". */
  sessionId?: string;
  agent: string;
  onMention: (path: string) => void;
  onPick: (projectId: string) => void;
}

/* The short home path used by the Workbench panel. */
function shortPath(path: string): string {
  return path.replace(/^\/(?:Users|home)\/[^/]+/, "~");
}

function baseName(path: string): string {
  const clean = path.replace(/\/+$/, "");
  return clean.slice(clean.lastIndexOf("/") + 1) || clean;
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

export function ProjectPanel({
  open,
  onClose,
  projectId,
  sessionId,
  agent,
  onMention,
  onPick,
}: ProjectPanelProps) {
  const { byName } = useRooms();
  const [projects, setProjects] = useState<Project[]>([]);
  const [loading, setLoading] = useState(true);
  const [tab, setTab] = useState<PanelTab>("files");
  const [selected, setSelected] = useState<string | null>(null);
  const [attachments, setAttachments] = useState<ProjectAttachment[]>([]);
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [groups, setGroups] = useState<ProjectGroup[]>([]);
  const [instructionsText, setInstructionsText] = useState("");
  const [instructionsNote, setInstructionsNote] = useState("");
  const [toast, setToast] = useState("");
  const [switchOpen, setSwitchOpen] = useState(false);
  const [fileMenuOpen, setFileMenuOpen] = useState(false);
  const panelRef = useRef<HTMLElement>(null);
  const switchRef = useRef<HTMLButtonElement>(null);
  const fileMenuRef = useRef<HTMLButtonElement>(null);

  /* Esc closes, like every drawer in the app. */
  useEffect(() => {
    if (!open) {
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
  }, [open, onClose]);

  /* A fresh open (or another project) starts on Files with nothing selected. */
  useEffect(() => {
    if (!open) {
      return;
    }
    // eslint-disable-next-line react-hooks/set-state-in-effect -- an open (or another project) starts fresh
    setTab("files");
    setSelected(null);
    setSwitchOpen(false);
    setFileMenuOpen(false);
    setGroups([]);
  }, [open, projectId]);

  useEffect(() => {
    if (!open) {
      return undefined;
    }
    let alive = true;
    void listProjects()
      .then((all) => {
        if (alive) {
          setProjects(Array.isArray(all) ? all : []);
        }
      })
      .catch(() => {
        if (alive) {
          setProjects([]);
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
  }, [open]);

  const project = useMemo(
    () => (projectId ? projects.find((entry) => entry.id === projectId) || null : null),
    [projects, projectId]
  );
  const projectKey = project ? project.id : "";
  const agentCount = project ? 1 + (project.members ? project.members.length : 0) : 0;
  const branch = project?.folder_info.branch || "";
  const head = project?.folder_info.head || "";

  /* The agent's projects: lead or member (the same list as the chip menu). */
  const agentProjects = useMemo(
    () =>
      projects.filter(
        (entry) =>
          !entry.archived_at &&
          (entry.lead === agent || (entry.members || []).includes(agent))
      ),
    [projects, agent]
  );

  /* Chats and attachments are loaded per project while the panel is open. */
  useEffect(() => {
    if (!open || !projectKey) {
      return undefined;
    }
    let alive = true;
    void listProjectChats(projectKey)
      .then((list) => {
        if (alive) {
          setChats(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    void listProjectAttachments(projectKey)
      .then((list) => {
        if (alive) {
          setAttachments(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [open, projectKey]);

  /* Project groups name the group chats in the Chats tab. */
  useEffect(() => {
    if (!open || !projectKey || tab !== "chats") {
      return undefined;
    }
    let alive = true;
    void listProjectGroups(projectKey)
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
  }, [open, projectKey, tab]);

  /* The instructions tab is read-only: the folder's AGENTS.md, or the Lana
     text (REQ-PJ-027/028). */
  useEffect(() => {
    if (!open || tab !== "instructions" || !project) {
      return undefined;
    }
    if (project.instructions.source === "lana") {
      return undefined;
    }
    let alive = true;
    const path = project.folder.replace(/\/+$/, "") + "/AGENTS.md";
    readPlainFile(path)
      .then((file) => {
        if (!alive) {
          return;
        }
        const text =
          file && typeof (file as { text?: unknown }).text === "string"
            ? String((file as { text: string }).text)
            : "";
        setInstructionsText(text);
        setInstructionsNote("");
      })
      .catch(() => {
        if (alive) {
          setInstructionsText("");
          setInstructionsNote("No AGENTS.md in this folder.");
        }
      });
    return () => {
      alive = false;
    };
  }, [open, tab, project]);

  useEffect(() => {
    if (!toast) {
      return undefined;
    }
    const timer = window.setTimeout(() => setToast(""), 2400);
    return () => window.clearTimeout(timer);
  }, [toast]);

  /* Focus the panel on open, so Escape and Tab act inside it. */
  useEffect(() => {
    if (!open) {
      return;
    }
    panelRef.current?.focus({ preventScroll: true });
  }, [open]);

  const flash = useCallback((message: string) => setToast(message), []);

  const copyText = useCallback(
    (text: string) => {
      void navigator.clipboard?.writeText(text).catch(() => undefined);
    },
    []
  );

  function pickProject(id: string) {
    onPick(id);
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
    if (!project) {
      return;
    }
    window.location.hash = "#/projects/" + encodeURIComponent(project.id);
    onClose();
  }

  function openInWorkbench() {
    if (!project) {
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

  function revealSelected() {
    if (!selectedAbs) {
      return;
    }
    /* The daemon has no reveal call yet: copy the path and say so. */
    copyText(selectedAbs);
    flash("Path copied · Reveal in Finder is not available yet");
  }

  function renderFileViewer() {
    if (!project) {
      return null;
    }
    if (filesMode.kind === "worktree") {
      return (
        <FilesTab
          worktree={filesMode.worktree}
          changes={[]}
          selected={selected}
          onSelect={(path) => setSelected(path)}
        />
      );
    }
    return (
      <RootFilesTab
        root={{ path: project.folder, name: baseName(project.folder), repos: 0 }}
        summary={null}
        selected={selected}
        onSelect={(path) => setSelected(path)}
      />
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
      "#/projects/" +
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
      const label = group ? groupName : agentLabel(chat.agent, byName);
      const title = (chat.title || "").trim() || label;
      const status = chatStatus(chat.status);
      return (
        <a
          className={className}
          key={chat.session_id}
          href={chatsHref(chat)}
        >
          {group ? (
            <AgentAvatarStack
              size="sm"
              max={3}
              className="pj-chat-avs"
              items={members.map((name) => ({ name }))}
            />
          ) : null}
          <span className="pj-chat-main">
            <span className="pj-chat-title">{title}</span>
            <span className="pj-chat-agent">{label}</span>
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
    const fromFolder = project.instructions.source !== "lana";
    const shown = fromFolder
      ? instructionsText || instructionsNote
      : project.instructions.text || "";
    return (
      <div className="pj-instructions">
        <div className="pj-section-label">
          {fromFolder
            ? "Using AGENTS.md from the folder"
            : "Written in Lana"}
        </div>
        <pre className="pj-instructions-text">
          {shown || "No instructions yet."}
        </pre>
        <div className="pj-section-label">Extra notes</div>
        <textarea
          className="pj-notes"
          readOnly
          value={project.instructions.notes || ""}
          placeholder="No extra notes."
        />
        <div className="pj-row-end">
          <Button
            as="a"
            size="sm"
            variant="secondary"
            icon="square-pen"
            href={
              "#/projects/" +
              encodeURIComponent(project.id) +
              "/instructions"
            }
          >
            Edit in project
          </Button>
        </div>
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
          const row = byName[name];
          const status = agentStatus(row && row.presence ? row.presence.state : "");
          return (
            <div className="pj-agent-row" key={name}>
              <span className="pj-agent-main">
                <span className="pj-agent-name">{agentLabel(name, byName)}</span>
                <span className="pj-agent-activity">
                  {row && row.presence && row.presence.label
                    ? row.presence.label
                    : status.label}
                </span>
              </span>
              <span className="pj-agent-tags">
                <span className={"pj-role " + role}>{role === "lead" ? "Lead" : "Member"}</span>
                <Badge tone={status.tone}>{status.label}</Badge>
              </span>
              <span className="pj-agent-invite">
                <Button size="sm" variant="ghost" disabled>
                  Invite to this chat
                </Button>
                <span className="pj-soon">soon</span>
              </span>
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
    return (
      <div className="pj-files">
        {selected ? (
          <div className="pj-file-head">
            <button
              type="button"
              className="pj-back"
              onClick={() => setSelected(null)}
            >
              <Ic name="chevron-left" size={16} />
              Files
            </button>
            <span className="pj-file-name" title={selectedRel}>
              {baseName(selectedRel)}
            </span>
            <span className="pj-spacer" />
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
                icon="folder-open"
                onClick={() => {
                  setFileMenuOpen(false);
                  revealSelected();
                }}
              >
                Reveal in Finder
              </MenuItem>
            </Menu>
          </div>
        ) : null}
        <div className="pj-files-body">{renderFileViewer()}</div>
        <button
          type="button"
          className="pj-attachments"
          onClick={() => flash("Attachments live in the project's folder")}
        >
          <Ic name="paperclip" size={14} />
          {"Attachments · " + attachments.length}
        </button>
      </div>
    );
  }

  if (!open) {
    return null;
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
              <span className="pj-head-project-wrap">
                <button
                  type="button"
                  ref={switchRef}
                  className="pj-head-project"
                  aria-haspopup="menu"
                  aria-expanded={switchOpen}
                  onClick={() => setSwitchOpen((value) => !value)}
                >
                  <ProjectIcon
                    icon={project.icon}
                    color={project.color}
                    size={32}
                  />
                  <span className="pj-head-title">
                    <span className="pj-head-name">{project.name}</span>
                    <span className="pj-head-sub">
                      {"Project · " +
                        agentLabel(project.lead, byName) +
                        " leads · " +
                        agentCount +
                        " agents"}
                    </span>
                  </span>
                  <Ic name="chevron-down" size={14} />
                </button>
              </span>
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
                    onClick={() => pickProject(entry.id)}
                  >
                    {entry.name}
                  </MenuItem>
                ))}
              </Menu>
              <button
                type="button"
                className="pj-icon-btn pj-close"
                aria-label="Close project panel"
                onClick={onClose}
              >
                <Ic name="x" size={16} />
              </button>
            </header>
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
              <span className="pj-spacer" />
              <Button
                size="sm"
                variant="secondary"
                icon="maximize-2"
                onClick={openProject}
              >
                Open project
              </Button>
            </div>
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
                  count: project.stats.chats,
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
              <span className="pj-head-project is-plain">
                <span className="pj-head-icon">
                  <Ic name="folder" size={18} />
                </span>
                <span className="pj-head-title">
                  <span className="pj-head-name">Project</span>
                  {loading ? (
                    <span className="pj-head-sub">Loading…</span>
                  ) : null}
                </span>
              </span>
              <button
                type="button"
                className="pj-icon-btn pj-close"
                aria-label="Close project panel"
                onClick={onClose}
              >
                <Ic name="x" size={16} />
              </button>
            </header>
            <div className="pj-body pj-noproject">
              <h2 className="pj-noproject-title">Work on a project</h2>
              <p className="pj-noproject-text">
                Pick one and the next message starts a new topic in it. The agent
                works in that project's folder.
              </p>
              <div className="pj-section-label">
                {agent.toUpperCase() + "'S PROJECTS"}
              </div>
              {agentProjects.length === 0 ? (
                <p className="pj-muted">
                  {agentLabel(agent, byName)} is not in a project yet.
                </p>
              ) : (
                <div className="pj-project-rows">
                  {agentProjects.map((entry) => (
                    <button
                      type="button"
                      className="pj-project-row"
                      key={entry.id}
                      onClick={() => pickProject(entry.id)}
                    >
                      <ProjectIcon
                        icon={entry.icon}
                        color={entry.color}
                        size={30}
                      />
                      <span className="pj-project-main">
                        <span className="pj-project-name">{entry.name}</span>
                        <span className="pj-project-sub">
                          {entry.stats.chats +
                            (entry.stats.chats === 1 ? " chat" : " chats") +
                            " · " +
                            entry.stats.needs_you +
                            " needs you"}
                        </span>
                      </span>
                      <span className={"pj-role " + projectRole(entry, agent)}>
                        {projectRole(entry, agent) === "lead" ? "Lead" : "Member"}
                      </span>
                    </button>
                  ))}
                </div>
              )}
              <div className="pj-noproject-actions">
                <Button
                  as="a"
                  href="#/projects?new=1"
                  variant="secondary"
                  icon="plus"
                >
                  New project
                </Button>
                <Button as="a" href="#/projects?new=link" icon="folder-open">
                  Use existing folder
                </Button>
              </div>
              <p className="pj-noproject-foot">
                {"Right now this chat runs on " +
                  agentLabel(agent, byName) +
                  "'s Desk."}
              </p>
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
