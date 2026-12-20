import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";

import { listAgents, type Agent } from "../api/agents";
import { errorMessage, isErrorCode } from "../api/client";
import {
  getProjectInstructions,
  listProjectAttachments,
  listProjectChats,
  listProjectGroups,
  PROJECT_COLORS,
  PROJECT_ICONS,
  projectAttachmentURL,
  removeProject,
  saveProjectInstructions,
  updateProject,
  type Project,
  type ProjectAttachment,
  type ProjectChat,
  type ProjectColor,
  type ProjectGroup,
  type ProjectInstructionsFile,
  type ProjectPatch,
} from "../api/projects";
import { cancelTurn } from "../api/turns";
import { formatBytes } from "../lib/attachment-blocks";
import { agentCssColor } from "../lib/pixel-avatar";
import {
  Badge,
  Button,
  Checkbox,
  cn,
  Field,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Modal,
  Popover,
  SearchInput,
  Textarea,
  Toggle,
  useToast,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import { FolderPicker } from "./agent-folder";
import { GroupList, NewGroupDialog, groupChatHref } from "./project-groups";
import { ProjectIcon } from "./project-icon";
import { FilesTab } from "./workbench-files";
import { useGitStatus } from "./workbench-git-hooks";
import { baseName } from "./workbench-git-model";
import { RootFilesTab } from "./workbench-root";
import "../styles/pages/project-tabs.css";

const T0 = 1_000_000_000_000;

function timesMs(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 0;
  return value < T0 ? value * 1000 : value;
}

function agoText(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "";
  const minutes = Math.floor(Math.max(0, Date.now() - ms) / 60000);
  if (minutes < 1) return "just now";
  if (minutes < 60) return minutes + " min ago";
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return hours + " h ago";
  const days = Math.floor(hours / 24);
  if (days === 1) return "yesterday";
  if (days < 7) return days + " days ago";
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function dateText(seconds: number): string {
  const ms = timesMs(seconds);
  if (!ms) return "";
  return new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

function agentLabel(agent: Agent | undefined, name: string): string {
  const display = (agent?.display_name || "").trim();
  return display || name;
}

function agentColor(agent: Agent | undefined): string {
  return agentCssColor(agent?.color, "var(--violet)");
}

function chatHref(projectId: string, agent: string): string {
  return "#/projects/" + encodeURIComponent(projectId) + "/chats/" + encodeURIComponent(agent);
}

/* ------------------------------------------------------------------ */
/* Files (PR · 6)                                                     */
/* ------------------------------------------------------------------ */

export function ProjectFilesTab({ project }: { project: Project; onChange: (p: Project) => void }) {
  const info = project.folder_info;
  const folder = project.folder;
  const worktree = info.git_root && info.git_root !== folder ? info.git_root : folder;
  const treeKey = project.id + "|" + folder + "|" + worktree + "|" + (info.git ? "git" : "root");
  const [selection, setSelection] = useState<{ key: string; path: string | null }>({ key: "", path: null });
  const selected = selection.key === treeKey ? selection.path : null;
  const onSelect = (path: string | null) => setSelection({ key: treeKey, path });

  const { data: status } = useGitStatus(info.git ? worktree : null, "uncommitted", 4000);

  const [attResult, setAttResult] = useState<{
    id: string;
    files: ProjectAttachment[];
    error: string;
  } | null>(null);
  const [attOpen, setAttOpen] = useState(false);

  useEffect(() => {
    let cancelled = false;
    listProjectAttachments(project.id)
      .then((files) => {
        if (!cancelled) setAttResult({ id: project.id, files, error: "" });
      })
      .catch((err) => {
        if (!cancelled) setAttResult({ id: project.id, files: [], error: errorMessage(err) });
      });
    return () => {
      cancelled = true;
    };
  }, [project.id]);

  const attCurrent = attResult && attResult.id === project.id ? attResult : null;
  const attachments = attCurrent ? attCurrent.files : [];
  const attError = attCurrent ? attCurrent.error : "";

  return (
    <div className="pt-files-wrap">
      <div className="pt-files-panel">
        <div className="pt-files-body">
          {info.git ? (
            <FilesTab
              worktree={worktree}
              changes={status?.files ?? []}
              selected={selected}
              onSelect={onSelect}
            />
          ) : (
            <RootFilesTab
              root={{ path: folder, name: baseName(folder), repos: 0 }}
              summary={null}
              selected={selected}
              onSelect={onSelect}
            />
          )}
        </div>
        <div className="pt-attachments">
          <button
            type="button"
            className="pt-att-head"
            aria-expanded={attOpen}
            onClick={() => setAttOpen((open) => !open)}
          >
            <Ic name="paperclip" size={14} />
            <span>Attachments · {attachments.length}</span>
            <span className="pt-spacer" />
            <Ic name={attOpen ? "chevron-down" : "chevron-right"} size={14} />
          </button>
          {attOpen ? (
            <div className="pt-att-body">
              {attError ? (
                <p className="pt-error" role="alert">
                  {attError}
                </p>
              ) : attachments.length === 0 ? (
                <p className="pt-note">No attachments yet.</p>
              ) : (
                <ul className="pt-att-list">
                  {attachments.map((file) => (
                    <li key={file.path}>
                      <a
                        className="pt-att-row"
                        href={projectAttachmentURL(project.id, file.path)}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        <Ic name="paperclip" size={14} />
                        <span className="pt-att-name">{file.name}</span>
                        <span className="pt-att-size">{formatBytes(file.size)}</span>
                        <span className="pt-att-date">{dateText(file.mod_time)}</span>
                      </a>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ) : null}
        </div>
      </div>
      <p className="pt-note pt-files-note">
        <Ic name="info" size={14} />
        <span>
          Same Files component as Workbench. Attachments sent in this project's chats show at the
          bottom of the tree.
        </span>
      </p>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Instructions (PR · 7)                                              */
/* ------------------------------------------------------------------ */

type InstructionsResult =
  | { id: string; status: "loading" }
  | { id: string; status: "ready"; file: ProjectInstructionsFile }
  | { id: string; status: "error"; error: string };

export function ProjectInstructionsTab({
  project,
}: {
  project: Project;
  onChange: (p: Project) => void;
}) {
  const folder = project.folder;
  const folderName = baseName(folder);
  const [result, setResult] = useState<InstructionsResult | null>(null);
  const [edit, setEdit] = useState<{ id: string; draft: string } | null>(null);
  const [savingId, setSavingId] = useState<string | null>(null);
  const [staleId, setStaleId] = useState<string | null>(null);
  const [saveFailure, setSaveFailure] = useState<{ id: string; message: string } | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    let cancelled = false;
    getProjectInstructions(project.id)
      .then((next) => {
        if (!cancelled) setResult({ id: project.id, status: "ready", file: next });
      })
      .catch((err) => {
        if (!cancelled) {
          setResult({ id: project.id, status: "error", error: errorMessage(err) });
        }
      });
    return () => {
      cancelled = true;
    };
  }, [project.id]);

  const current = result && result.id === project.id ? result : null;
  const file = current && current.status === "ready" ? current.file : null;
  const loadError = current && current.status === "error" ? current.error : "";
  const fileName = file?.file || "AGENTS.md";
  const editing = edit !== null && edit.id === project.id;
  const draft = editing ? edit.draft : file?.text ?? "";
  const saving = savingId === project.id;
  const stale = staleId === project.id;
  const saveError = saveFailure && saveFailure.id === project.id ? saveFailure.message : "";
  const dirty = draft !== (file?.text ?? "");

  const startEdit = () => {
    if (!file) return;
    setEdit({ id: project.id, draft: file.text });
    setStaleId(null);
    setSaveFailure(null);
  };

  const save = useCallback(() => {
    if (!file || saving) return;
    const id = project.id;
    setSavingId(id);
    setStaleId(null);
    setSaveFailure(null);
    saveProjectInstructions(id, {
      file: file.file,
      text: draft,
      expected_mod_time: file.mod_time,
      expected_sha256: file.sha256,
      expected_exists: file.exists,
    })
      .then((next) => {
        setSavingId(null);
        setResult({ id, status: "ready", file: next });
        setEdit(null);
      })
      .catch((err: unknown) => {
        setSavingId(null);
        if (isErrorCode(err, "stale_file")) {
          setStaleId(id);
        } else {
          setSaveFailure({ id, message: errorMessage(err) });
        }
      });
  }, [project.id, file, draft, saving]);

  const cancel = useCallback(() => {
    if (dirty && !window.confirm("Discard unsaved changes?")) return;
    setEdit(null);
    setStaleId(null);
    setSaveFailure(null);
  }, [dirty]);

  const reload = useCallback(() => {
    const id = project.id;
    setStaleId(null);
    setSaveFailure(null);
    getProjectInstructions(id)
      .then((next) => {
        setResult({ id, status: "ready", file: next });
        setEdit((cur) => (cur && cur.id === id ? { id, draft: next.text } : cur));
      })
      .catch((err) => {
        setSaveFailure({ id, message: errorMessage(err) });
      });
  }, [project.id]);

  useEffect(() => {
    if (!editing) return;
    const onKey = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
        event.preventDefault();
        save();
      } else if (event.key === "Escape") {
        event.preventDefault();
        cancel();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [editing, save, cancel]);

  useEffect(() => {
    const element = textareaRef.current;
    if (!editing || !element) return;
    element.style.height = "auto";
    if (element.scrollHeight > 0) {
      element.style.height = Math.max(320, element.scrollHeight) + "px";
    }
  }, [editing, draft]);

  return (
    <div className="pt-tab pt-instructions">
      <p className="pt-note">Agents read this file at the start of every chat.</p>

      <div className="pt-file-box">
        <div className="pt-file-head">
          <Ic name="file-text" size={15} />
          <span className="pt-file-name">
            {folderName}/{fileName}
          </span>
          <span className="pt-spacer" />
          {!editing && file ? (
            <Button size="sm" icon="square-pen" onClick={startEdit}>
              {file.exists ? "Edit" : `Create ${fileName}`}
            </Button>
          ) : null}
        </div>

        {editing ? (
          <>
            <div className="pt-file-body is-editing">
              {stale ? (
                <div className="pt-file-stale" role="alert">
                  <span>The file changed on disk. Reload it?</span>
                  <Button size="sm" onClick={reload}>
                    Reload
                  </Button>
                </div>
              ) : null}
              <textarea
                ref={textareaRef}
                className="textarea pt-file-textarea"
                aria-label={fileName}
                value={draft}
                onChange={(event) =>
                  setEdit((cur) =>
                    cur && cur.id === project.id
                      ? { id: cur.id, draft: event.target.value }
                      : cur
                  )
                }
                style={{
                  fontFamily: "var(--mono)",
                  fontSize: 13,
                  lineHeight: 1.65,
                }}
              />
              {saveError ? (
                <p className="pt-error" role="alert">
                  {saveError}
                </p>
              ) : null}
            </div>
            <div className="pt-file-foot">
              <span className="pt-muted">
                Saved to {folderName}/{fileName}
              </span>
              <span className="pt-spacer" />
              <Button size="sm" onClick={cancel} disabled={saving}>
                Cancel
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={saving}
                disabled={saving}
                onClick={save}
              >
                Save
              </Button>
            </div>
          </>
        ) : (
          <div className="pt-file-body">
            {loadError ? (
              <p className="pt-error" role="alert">
                {loadError}
              </p>
            ) : !file ? (
              <p className="pt-note">Loading…</p>
            ) : !file.exists ? (
              <p className="pt-file-empty-line">No {fileName} in this folder yet.</p>
            ) : (
              <pre
                className="pt-file-text"
                style={{
                  fontFamily: "var(--mono)",
                  fontSize: 13,
                  lineHeight: 1.65,
                  whiteSpace: "pre-wrap",
                }}
              >
                {file.text}
              </pre>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Agents (PR · 8)                                                    */
/* ------------------------------------------------------------------ */

type AgentDialog = { kind: "lead" | "remove"; agent: string } | null;

function groupLabel(group: ProjectGroup): string {
  return (group.display_name || "").trim() || group.name;
}

function chatMatchesAgent(
  chat: ProjectChat,
  groupsByName: Map<string, ProjectGroup>,
  name: string
): boolean {
  if (chat.agent === name) return true;
  const group = groupsByName.get(chat.agent);
  return !!group && group.members.includes(name);
}

// Keep an unanswered request visible even after a newer task finishes.
function agentActivity(
  chats: ProjectChat[],
  groupsByName: Map<string, ProjectGroup>,
  name: string
): ProjectChat | undefined {
  const priority = (chat: ProjectChat) =>
    chat.status === "waiting_input" ? 2 : chat.status === "running" ? 1 : 0;
  let best: ProjectChat | undefined;
  for (const chat of chats) {
    if (!chatMatchesAgent(chat, groupsByName, name)) continue;
    if (!best || priority(chat) > priority(best) ||
        (priority(chat) === priority(best) && chat.updated_at > best.updated_at)) {
      best = chat;
    }
  }
  return best;
}

function chatTitle(chat: ProjectChat, groupsByName: Map<string, ProjectGroup>): string {
  const title = (chat.title || "").trim();
  if (title) return title;
  const group = groupsByName.get(chat.agent);
  if (group) return groupLabel(group);
  return "Untitled chat";
}

type AgentState = "working" | "needs" | "idle";

function agentState(chat: ProjectChat | undefined): AgentState {
  if (chat?.status === "running") return "working";
  if (chat?.status === "waiting_input") return "needs";
  return "idle";
}

function StateChip({ state }: { state: AgentState }) {
  if (state === "working") {
    return (
      <Badge tone="violet" dot>
        Working
      </Badge>
    );
  }
  if (state === "needs") {
    return (
      <Badge tone="amber" dot>
        Needs you
      </Badge>
    );
  }
  return (
    <Badge tone="gray" dot>
      Idle
    </Badge>
  );
}

function AgentRow({
  project,
  name,
  isLead,
  info,
  chat,
  groupsByName,
  onMakeLead,
  onRemove,
}: {
  project: Project;
  name: string;
  isLead: boolean;
  info: Agent | undefined;
  chat: ProjectChat | undefined;
  groupsByName: Map<string, ProjectGroup>;
  onMakeLead: (name: string) => void;
  onRemove: (name: string) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const anchorRef = useRef<HTMLButtonElement | null>(null);
  const label = agentLabel(info, name);
  const state = agentState(chat);
  const activity = chat && chatTitle(chat, groupsByName);
  const group = chat && groupsByName.get(chat.agent);

  return (
    <li className="pt-agent-row">
      <AgentAvatar name={name} color={agentColor(info)} size="auto" className="pt-agent-avatar" />
      <div className="pt-agent-main">
        <div className="pt-agent-title">
          <span className="pt-agent-name">{label}</span>
          {isLead ? (
            <span className="pt-role pt-role-lead">
              <Ic name="crown" size={11} />
              Lead
            </span>
          ) : (
            <span className="pt-role">Member</span>
          )}
        </div>
        {chat ? (
          <a
            className="pt-agent-activity"
            href={chatHref(project.id, chat.agent) + "?session=" + encodeURIComponent(chat.session_id)}
            title={activity}
          >
            {group ? <Ic name="users" size={12} /> : null}
            {activity}
            {state === "idle" ? " · " + (agoText(timesMs(chat.updated_at)) || "recently") : ""}
          </a>
        ) : (
          <span className="pt-agent-activity">No chats yet</span>
        )}
      </div>
      <div className="pt-agent-actions">
        <StateChip state={state} />
        <Button as="a" size="sm" href={chatHref(project.id, name)}>
          Chat
        </Button>
        <button
          type="button"
          ref={anchorRef}
          className="ibtn ibtn-sm"
          aria-label={"More actions for " + label}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          data-tip="More"
          onClick={() => setMenuOpen((open) => !open)}
        >
          <Ic name="ellipsis" size={15} />
        </button>
        <Menu anchorRef={anchorRef} align="end" open={menuOpen} onClose={() => setMenuOpen(false)}>
          {!isLead ? (
            <MenuItem
              icon="crown"
              onClick={() => {
                setMenuOpen(false);
                onMakeLead(name);
              }}
            >
              Make lead
            </MenuItem>
          ) : null}
          <MenuItem
            icon="message-circle"
            onClick={() => {
              setMenuOpen(false);
              window.location.hash = chatHref(project.id, name);
            }}
          >
            Chat with {label}
          </MenuItem>
          {!isLead ? (
            <>
              <MenuSeparator />
              <MenuItem
                icon="user-minus"
                danger
                onClick={() => {
                  setMenuOpen(false);
                  onRemove(name);
                }}
              >
                Remove from project
              </MenuItem>
            </>
          ) : null}
        </Menu>
      </div>
    </li>
  );
}

export function ProjectAgentsTab({
  project,
  onChange,
  addOnOpen = false,
}: {
  project: Project;
  addOnOpen?: boolean;
  onChange: (p: Project) => void;
}) {
  const [chatState, setChatState] = useState<{ id: string; chats: ProjectChat[] } | null>(null);
  const [groupState, setGroupState] = useState<{ id: string; groups: ProjectGroup[] } | null>(null);
  const [agents, setAgents] = useState<Agent[] | null>(null);
  const [dialog, setDialog] = useState<AgentDialog>(null);
  const [busy, setBusy] = useState(false);
  const [dialogError, setDialogError] = useState("");
  const [addOpen, setAddOpen] = useState(addOnOpen);
  const [addQuery, setAddQuery] = useState("");
  const [picked, setPicked] = useState<Set<string>>(() => new Set());
  const [adding, setAdding] = useState(false);
  const [addError, setAddError] = useState("");
  const [groupOpen, setGroupOpen] = useState(false);
  const [groupVersion, setGroupVersion] = useState(0);

  useEffect(() => {
    let cancelled = false;
    listProjectChats(project.id)
      .then((chats) => {
        if (!cancelled) setChatState({ id: project.id, chats });
      })
      .catch(() => {
        if (!cancelled) setChatState({ id: project.id, chats: [] });
      });
    return () => {
      cancelled = true;
    };
  }, [project.id]);

  useEffect(() => {
    let cancelled = false;
    listProjectGroups(project.id)
      .then((groups) => {
        if (!cancelled) setGroupState({ id: project.id, groups: groups || [] });
      })
      .catch(() => {
        if (!cancelled) setGroupState({ id: project.id, groups: [] });
      });
    return () => {
      cancelled = true;
    };
  }, [project.id, groupVersion]);

  useEffect(() => {
    let cancelled = false;
    listAgents()
      .then((result) => {
        if (!cancelled) setAgents(result.agents);
      })
      .catch(() => {
        if (!cancelled) setAgents([]);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const chats = chatState && chatState.id === project.id ? chatState.chats : [];
  const groupsByName = useMemo(() => {
    const groups = groupState && groupState.id === project.id ? groupState.groups : [];
    return new Map(groups.map((group) => [group.name, group]));
  }, [groupState, project.id]);
  const byName = useMemo(
    () => new Map((agents ?? []).map((agent) => [agent.name, agent])),
    [agents]
  );
  const agentNames = useMemo(() => {
    const names: string[] = [];
    for (const name of [project.lead, ...project.members]) {
      if (name && !names.includes(name)) names.push(name);
    }
    return names;
  }, [project.lead, project.members]);

  const openDialog = (next: AgentDialog) => {
    setDialogError("");
    setDialog(next);
  };

  const confirmMakeLead = () => {
    if (!dialog || dialog.kind !== "lead") return;
    const agent = dialog.agent;
    const oldLead = project.lead;
    const members = [
      ...project.members.filter((member) => member !== agent && member !== oldLead),
      oldLead,
    ].filter(Boolean);
    setBusy(true);
    setDialogError("");
    updateProject(project.id, { lead: agent, members })
      .then((updated) => {
        setBusy(false);
        setDialog(null);
        onChange(updated);
      })
      .catch((err) => {
        setBusy(false);
        setDialogError(errorMessage(err));
      });
  };

  const runningChats = dialog?.kind === "remove"
    ? chats.filter((chat) => chat.agent === dialog.agent && chat.status === "running")
    : [];
  const activeRunning = runningChats[0];
  const affectedGroups = dialog?.kind === "remove"
    ? [...groupsByName.values()].filter((group) => group.members.includes(dialog.agent))
    : [];

  const confirmRemove = () => {
    if (!dialog || dialog.kind !== "remove") return;
    const agent = dialog.agent;
    const members = project.members.filter((member) => member !== agent);
    setBusy(true);
    setDialogError("");
    const work = async () => {
      await Promise.all(runningChats.map((chat) => cancelTurn(chat.session_id)));
      const updated = await updateProject(project.id, { members });
      onChange(updated);
    };
    work()
      .then(() => {
        setBusy(false);
        setDialog(null);
      })
      .catch((err) => {
        setBusy(false);
        setDialogError(errorMessage(err));
      });
  };

  const openAdd = () => {
    setAddQuery("");
    setPicked(new Set());
    setAddError("");
    setAddOpen(true);
    listAgents()
      .then((result) => setAgents(result.agents))
      .catch(() => {});
  };

  const togglePicked = (name: string, on: boolean) => {
    setPicked((current) => {
      const next = new Set(current);
      if (on) next.add(name);
      else next.delete(name);
      return next;
    });
  };

  const confirmAdd = () => {
    const additions = Array.from(picked).filter(
      (name) => name !== project.lead && !project.members.includes(name)
    );
    if (!additions.length) return;
    setAdding(true);
    setAddError("");
    updateProject(project.id, { members: [...project.members, ...additions] })
      .then((updated) => {
        setAdding(false);
        setAddOpen(false);
        setPicked(new Set());
        onChange(updated);
      })
      .catch((err) => {
        setAdding(false);
        setAddError(errorMessage(err));
      });
  };

  const inProject = (name: string) => project.lead === name || project.members.includes(name);
  const addQueryText = addQuery.trim().toLowerCase();
  const filteredAgents = (agents ?? []).filter((agent) => {
    if (agent.kind === "team") return false;
    return !addQueryText || [agentLabel(agent, agent.name), agent.name, agent.title]
      .join(" ")
      .toLowerCase()
      .includes(addQueryText);
  });

  const dialogAgent = dialog?.agent ?? "";
  const dialogLabel = agentLabel(byName.get(dialogAgent), dialogAgent);

  return (
    <div className="pt-tab pt-agents">
      <div className="pt-head-row">
        <h2>Agents</h2>
        <span className="pt-spacer" />
        <Button size="sm" icon="user-plus" onClick={openAdd}>
          Add agent
        </Button>
      </div>
      <p className="pt-agents-hint">
        The lead answers new chats by default.
      </p>
      <ul className="pt-agent-list">
        {agentNames.map((name) => {
          const info = byName.get(name);
          return (
            <AgentRow
              key={name}
              project={project}
              name={name}
              isLead={name === project.lead}
              info={info}
              chat={agentActivity(chats, groupsByName, name)}
              groupsByName={groupsByName}
              onMakeLead={(agent) => openDialog({ kind: "lead", agent })}
              onRemove={(agent) => openDialog({ kind: "remove", agent })}
            />
          );
        })}
      </ul>
      <section className="cpg-section" aria-labelledby="pt-group-chats-title">
        <div className="pt-head-row">
          <h2 id="pt-group-chats-title">Group chats</h2>
          <span className="pt-spacer" />
          <Button size="sm" icon="users" onClick={() => setGroupOpen(true)}>
            New group chat
          </Button>
        </div>
        <p className="pt-agents-hint">
          Use @ to ask one agent. Otherwise, everyone in the group receives your message.
        </p>
        <GroupList
          key={groupVersion}
          project={project}
          onOpen={(group) => {
            window.location.hash = groupChatHref(project.id, group.name);
          }}
          onChanged={() => setGroupVersion((value) => value + 1)}
        />
        <NewGroupDialog
          project={project}
          open={groupOpen}
          onClose={() => setGroupOpen(false)}
          onCreated={() => {
            setGroupOpen(false);
            setGroupVersion((value) => value + 1);
          }}
        />
      </section>
      {dialog?.kind === "lead" ? (
        <Modal
          title={`Make ${dialogLabel} the lead?`}
          onClose={() => {
            if (!busy) setDialog(null);
          }}
          className="pt-confirm-dialog"
          footer={
            <>
              <Button onClick={() => setDialog(null)} disabled={busy}>
                Cancel
              </Button>
              <Button variant="primary" loading={busy} disabled={busy} onClick={confirmMakeLead}>
                Make lead
              </Button>
            </>
          }
        >
          <p className="pt-dialog-note">
            New chats in {project.name} will start with {dialogLabel}. Existing chats keep their
            agents.
          </p>
          {dialogError ? (
            <p className="pt-error" role="alert">
              {dialogError}
            </p>
          ) : null}
        </Modal>
      ) : null}

      {dialog?.kind === "remove" ? (
        <Modal
          title={`Remove ${dialogLabel} from ${project.name}?`}
          onClose={() => {
            if (!busy) setDialog(null);
          }}
          className="pt-confirm-dialog"
          footer={
            <>
              <Button onClick={() => setDialog(null)} disabled={busy}>
                Cancel
              </Button>
              <Button variant="danger" loading={busy} disabled={busy} onClick={confirmRemove}>
                {activeRunning ? "Stop and remove" : "Remove"}
              </Button>
            </>
          }
        >
          {activeRunning ? (
            <div className="pt-warning-row">
              <Ic name="circle-alert" size={14} />
              <span>
                {runningChats.length > 1
                  ? "This will stop all " + runningChats.length + " running chats with " + dialogLabel + "."
                  : dialogLabel + " is working in “" + (activeRunning.title || "Untitled chat") + "”."}
              </span>
            </div>
          ) : null}
          <p className="pt-dialog-note">Its chats and results stay in the project.</p>
          {affectedGroups.length > 0 ? (
            <p className="pt-dialog-note">
              {affectedGroups.map(groupLabel).join(", ")} will be read-only until you add {dialogLabel} back.
            </p>
          ) : null}
          {dialogError ? (
            <p className="pt-error" role="alert">
              {dialogError}
            </p>
          ) : null}
        </Modal>
      ) : null}

      {addOpen ? (
        <Modal
          title="Add agents"
          onClose={() => {
            if (!adding) setAddOpen(false);
          }}
          className="pt-add-dialog"
          footer={
            <>
              <span className="pt-muted">{picked.size} selected</span>
              <span className="pt-spacer" />
              <Button onClick={() => setAddOpen(false)} disabled={adding}>
                Cancel
              </Button>
              <Button
                variant="primary"
                loading={adding}
                disabled={adding || picked.size === 0}
                onClick={confirmAdd}
              >
                {picked.size === 0 ? "Add agents" : picked.size === 1 ? "Add 1 agent" : `Add ${picked.size} agents`}
              </Button>
            </>
          }
        >
          <SearchInput
            aria-label="Search agents"
            placeholder="Search agents"
            value={addQuery}
            kbd={null}
            onChange={(event) => setAddQuery(event.target.value)}
          />
          {agents === null ? (
            <p className="pt-note">Loading…</p>
          ) : filteredAgents.length === 0 ? (
            <p className="pt-note">No agents match.</p>
          ) : (
            <ul className="pt-add-list">
              {filteredAgents.map((agent) => {
                const member = inProject(agent.name);
                const label = agentLabel(agent, agent.name);
                return (
                  <li key={agent.name}>
                    <label className={cn("pt-add-row", member && "is-in")}>
                      <Checkbox
                        checked={member || picked.has(agent.name)}
                        disabled={member}
                        aria-label={"Add " + label}
                        onChange={(on) => togglePicked(agent.name, on)}
                      />
                      <AgentAvatar
                        name={agent.name}
                        color={agentColor(agent)}
                        size="auto"
                        className="pt-agent-avatar"
                      />
                      <span className="pt-add-name">
                        {label}
                        {agent.title ? <small>{agent.title}</small> : null}
                      </span>
                      {member ? <span className="pt-in-project">In project</span> : null}
                    </label>
                  </li>
                );
              })}
            </ul>
          )}
          {addError ? (
            <p className="pt-error" role="alert">
              {addError}
            </p>
          ) : null}
        </Modal>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Settings (PR · 9)                                                  */
/* ------------------------------------------------------------------ */

function chatsLine(count: number): string {
  return "Its " + count + (count === 1 ? " chat stays" : " chats stay") + " as No project.";
}

export function ProjectSettingsTab({
  project,
  onChange,
}: {
  project: Project;
  onChange: (p: Project) => void;
}) {
  const toast = useToast();
  const savedKey = [
    project.id,
    project.name,
    project.icon,
    project.color,
    project.description ?? "",
  ].join("\0");

  const [name, setName] = useState(project.name);
  const [description, setDescription] = useState(project.description ?? "");
  const [icon, setIcon] = useState(project.icon);
  const [color, setColor] = useState<ProjectColor>(project.color);
  const [identityError, setIdentityError] = useState("");
  const [savingIdentity, setSavingIdentity] = useState(false);
  const [iconOpen, setIconOpen] = useState(false);
  const iconBtnRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a new saved identity resets the draft
    setName(project.name);
    setDescription(project.description ?? "");
    setIcon(project.icon);
    setColor(project.color);
    setIdentityError("");
    // eslint-disable-next-line react-hooks/exhaustive-deps -- savedKey covers the identity fields
  }, [savedKey]);

  const identityDirty =
    name !== project.name ||
    description !== (project.description ?? "") ||
    icon !== project.icon ||
    color !== project.color;

  const saveIdentity = () => {
    const trimmed = name.trim();
    if (!trimmed) {
      setIdentityError("Enter a name.");
      return;
    }
    const patch: ProjectPatch = {};
    if (trimmed !== project.name) patch.name = trimmed;
    if (description !== (project.description ?? "")) patch.description = description.trim();
    if (icon !== project.icon) patch.icon = icon;
    if (color !== project.color) patch.color = color;
    if (Object.keys(patch).length === 0) return;
    setSavingIdentity(true);
    setIdentityError("");
    updateProject(project.id, patch)
      .then((updated) => {
        setSavingIdentity(false);
        onChange(updated);
      })
      .catch((err) => {
        setSavingIdentity(false);
        setIdentityError(errorMessage(err));
      });
  };

  const copyFolder = () => {
    const clip = navigator.clipboard;
    if (clip) void clip.writeText(project.folder).catch(() => {});
    toast.show({ title: "Folder path copied", body: project.folder });
  };

  const [relinkOpen, setRelinkOpen] = useState(false);
  const [folderError, setFolderError] = useState("");

  const chooseFolder = (path: string) => {
    setFolderError("");
    updateProject(project.id, { folder: path })
      .then((updated) => {
        setRelinkOpen(false);
        onChange(updated);
      })
      .catch((err) => {
        setRelinkOpen(false);
        setFolderError(errorMessage(err));
      });
  };

  const [attachBusy, setAttachBusy] = useState(false);
  const [attachError, setAttachError] = useState("");
  const attachRoot = project.attach_root || project.folder;

  const toggleAttachments = (next: boolean) => {
    setAttachBusy(true);
    setAttachError("");
    updateProject(project.id, { attachments_in_folder: next })
      .then((updated) => {
        setAttachBusy(false);
        onChange(updated);
      })
      .catch((err) => {
        setAttachBusy(false);
        setAttachError(errorMessage(err));
      });
  };

  const [archiveOpen, setArchiveOpen] = useState(false);
  const [archiveBusy, setArchiveBusy] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const [restoreBusy, setRestoreBusy] = useState(false);
  const [restoreError, setRestoreError] = useState("");
  const [removeOpen, setRemoveOpen] = useState(false);
  const [removeBusy, setRemoveBusy] = useState(false);
  const [removeError, setRemoveError] = useState("");

  const archived = (project.archived_at ?? 0) > 0;

  const confirmArchive = () => {
    setArchiveBusy(true);
    setArchiveError("");
    updateProject(project.id, { archived: true })
      .then((updated) => {
        setArchiveBusy(false);
        setArchiveOpen(false);
        onChange(updated);
      })
      .catch((err) => {
        setArchiveBusy(false);
        setArchiveError(errorMessage(err));
      });
  };

  const restore = () => {
    setRestoreBusy(true);
    setRestoreError("");
    updateProject(project.id, { archived: false })
      .then((updated) => {
        setRestoreBusy(false);
        onChange(updated);
      })
      .catch((err) => {
        setRestoreBusy(false);
        setRestoreError(errorMessage(err));
      });
  };

  const confirmRemove = () => {
    setRemoveBusy(true);
    setRemoveError("");
    removeProject(project.id)
      .then(() => {
        setRemoveBusy(false);
        setRemoveOpen(false);
        window.location.hash = "#/projects";
      })
      .catch((err) => {
        setRemoveBusy(false);
        setRemoveError(errorMessage(err));
      });
  };

  return (
    <div className="pt-tab pt-settings">
      <section className="pt-section">
        <div className="pt-section-copy">
          <h2>Identity</h2>
          <p>How this project looks in Projects and in its chats.</p>
        </div>
        <div className="pt-section-body">
          <div className="pt-identity-fields">
            <Field label="Name">
              <Input
                value={name}
                maxLength={80}
                onChange={(event) => {
                  setName(event.target.value);
                  setIdentityError("");
                }}
              />
            </Field>
            <div className="pt-icon-row">
              <ProjectIcon icon={icon} color={color} size={44} />
              <div className="pt-swatches" role="group" aria-label="Color">
                {(Object.keys(PROJECT_COLORS) as ProjectColor[]).map((value) => (
                  <button
                    key={value}
                    type="button"
                    className={cn("pt-swatch", value === color && "is-on")}
                    style={{ "--sw": PROJECT_COLORS[value].fg } as CSSProperties}
                    aria-label={"Color " + value}
                    aria-pressed={value === color}
                    data-tip={value}
                    onClick={() => setColor(value)}
                  />
                ))}
              </div>
              <button
                ref={iconBtnRef}
                type="button"
                className="btn btn-secondary btn-sm"
                aria-haspopup="dialog"
                aria-expanded={iconOpen}
                onClick={() => setIconOpen((open) => !open)}
              >
                Change icon
              </button>
              <Popover
                anchorRef={iconBtnRef}
                open={iconOpen}
                onClose={() => setIconOpen(false)}
                role="dialog"
                align="start"
                width={268}
                className="pt-icon-pop"
              >
                <div className="pt-icon-grid" role="group" aria-label="Choose icon">
                  {PROJECT_ICONS.map((value) => (
                    <button
                      key={value}
                      type="button"
                      className={cn("pt-icon-choice", value === icon && "is-on")}
                      aria-label={value}
                      aria-pressed={value === icon}
                      data-tip={value}
                      onClick={() => {
                        setIcon(value);
                        setIconOpen(false);
                      }}
                    >
                      <Ic name={value} size={17} />
                    </button>
                  ))}
                </div>
              </Popover>
            </div>
            <Field label="Description" hint="Optional">
              <Textarea
                rows={2}
                value={description}
                onChange={(event) => {
                  setDescription(event.target.value);
                  setIdentityError("");
                }}
              />
            </Field>
          </div>
          <div className="pt-inline-save">
            <Button
              variant="primary"
              size="sm"
              disabled={!identityDirty || savingIdentity}
              loading={savingIdentity}
              onClick={saveIdentity}
            >
              Save changes
            </Button>
            {identityError ? (
              <p className="pt-error" role="alert">
                {identityError}
              </p>
            ) : null}
          </div>
        </div>
      </section>

      <section className="pt-section">
        <div className="pt-section-copy">
          <h2>Folder</h2>
          <p>Chats in this project run here. Relink if the folder moved.</p>
        </div>
        <div className="pt-section-body">
          <div className="pt-folder-row">
            <span className="pt-folder-icon">
              <Ic name="folder" size={16} />
            </span>
            <span className="pt-folder-path" title={project.folder}>
              {project.folder}
            </span>
            <span className="pt-spacer" />
            <Button size="sm" onClick={copyFolder}>
              Reveal
            </Button>
            <Button
              size="sm"
              onClick={() => {
                setFolderError("");
                setRelinkOpen(true);
              }}
            >
              Relink…
            </Button>
          </div>
          {folderError && !relinkOpen ? (
            <p className="pt-error" role="alert">
              {folderError}
            </p>
          ) : null}
        </div>
      </section>

      <section className="pt-section">
        <div className="pt-section-copy">
          <h2>Attachments</h2>
          <p>Lana never changes the folder unless you turn this on.</p>
        </div>
        <div className="pt-section-body">
          <label className="pt-toggle-row">
            <Toggle
              checked={project.attachments_in_folder}
              disabled={attachBusy}
              onChange={toggleAttachments}
            />
            <span>
              <span className="pt-toggle-title">Save attachments inside the project folder</span>
              <span className="hint">
                Off: Lana keeps them in {attachRoot}. On: they go to attachments/ in the folder.
              </span>
            </span>
          </label>
          {attachError ? (
            <p className="pt-error" role="alert">
              {attachError}
            </p>
          ) : null}
        </div>
      </section>

      <section className="pt-section">
        <div className="pt-section-copy">
          <h2>Archive or remove</h2>
          <p>Neither one deletes the folder.</p>
        </div>
        <div className="pt-section-body">
          <div className="pt-action-row">
            {archived ? (
              <Button size="sm" loading={restoreBusy} disabled={restoreBusy} onClick={restore}>
                Restore
              </Button>
            ) : (
              <Button
                size="sm"
                onClick={() => {
                  setArchiveError("");
                  setArchiveOpen(true);
                }}
              >
                Archive project
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              className="pt-danger-outline"
              onClick={() => {
                setRemoveError("");
                setRemoveOpen(true);
              }}
            >
              Remove from Lana
            </Button>
          </div>
          {restoreError ? (
            <p className="pt-error" role="alert">
              {restoreError}
            </p>
          ) : null}
        </div>
      </section>

      {relinkOpen ? (
        <FolderPicker
          current={project.folder}
          title="Relink project folder"
          onCancel={() => {
            setRelinkOpen(false);
            setFolderError("");
          }}
          onChoose={chooseFolder}
        />
      ) : null}

      {archiveOpen ? (
        <Modal
          title={`Archive ${project.name}?`}
          onClose={() => {
            if (!archiveBusy) setArchiveOpen(false);
          }}
          className="pt-confirm-dialog"
          footer={
            <>
              <Button onClick={() => setArchiveOpen(false)} disabled={archiveBusy}>
                Cancel
              </Button>
              <Button
                variant="primary"
                loading={archiveBusy}
                disabled={archiveBusy}
                onClick={confirmArchive}
              >
                Archive project
              </Button>
            </>
          }
        >
          <p className="pt-dialog-note">
            It moves to Projects › Archived. Its chats become read-only until you restore it.
            Nothing on disk changes.
          </p>
          {archiveError ? (
            <p className="pt-error" role="alert">
              {archiveError}
            </p>
          ) : null}
        </Modal>
      ) : null}

      {removeOpen ? (
        <Modal
          title={`Remove ${project.name} from Lana?`}
          onClose={() => {
            if (!removeBusy) setRemoveOpen(false);
          }}
          className="pt-confirm-dialog"
          footer={
            <>
              <Button onClick={() => setRemoveOpen(false)} disabled={removeBusy}>
                Cancel
              </Button>
              <Button
                variant="danger"
                loading={removeBusy}
                disabled={removeBusy}
                onClick={confirmRemove}
              >
                Remove from Lana
              </Button>
            </>
          }
        >
          <p className="pt-dialog-note">{project.folder} stays on disk with all its files.</p>
          <p className="pt-dialog-note">{chatsLine(project.stats.chats)}</p>
          {removeError ? (
            <p className="pt-error" role="alert">
              {removeError}
            </p>
          ) : null}
        </Modal>
      ) : null}
    </div>
  );
}
