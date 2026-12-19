/* eslint-disable react-hooks/set-state-in-effect -- the tab resets its load state before each request, as in workspace.js */
import { useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, errorMessage } from "../../api/client";
import { isErrorCode, loadAgentTab, updateAgent } from "../../api/agents";
import {
  createProject,
  getAgentDesk,
  listProjects,
  updateProject,
} from "../../api/projects";
import type {
  AgentDesk,
  DeskFolder,
  DeskItem,
  Project,
} from "../../api/projects";
import { Badge, Button, Menu, MenuItem } from "../../ui/gr8r";
import { ErrorNotice, Loading } from "../../ui/ui";
import { Ic } from "../../ui/icons";
import { AgentFolder } from "../agent-folder";
import { ProjectIcon } from "../project-icon";
import "../../styles/pages/agent-desk.css";

/* REQ-PJ-032: the agent page's Desk & projects tab. Projects the agent
   belongs to, project suggestions for git folders inside the Desk, and the
   Desk itself with its folder setting under Change. */

const DISMISSED_PREFIX = "lana.desk.dismissed.";

const DESK_ITEM_META: Record<
  DeskItem["kind"],
  { label: string; icon: string }
> = {
  attachments: { label: "Attachments", icon: "paperclip" },
  tmp: { label: "Temporary files", icon: "clock" },
  scripts: { label: "Helper scripts", icon: "file-code" },
};

function readDismissed(agent: string): string[] {
  try {
    const raw = window.localStorage.getItem(DISMISSED_PREFIX + agent);
    const parsed: unknown = raw ? JSON.parse(raw) : [];
    return Array.isArray(parsed)
      ? parsed.filter((value: unknown): value is string => typeof value === "string")
      : [];
  } catch {
    return [];
  }
}

function writeDismissed(agent: string, paths: string[]): void {
  try {
    window.localStorage.setItem(DISMISSED_PREFIX + agent, JSON.stringify(paths));
  } catch {
    /* The dismissal stays for this visit when storage is unavailable. */
  }
}

/* A module-scope helper: assigning window.location inside a component function
   trips react-hooks/immutability, so navigation goes through here. */
function goTo(hash: string): void {
  window.location.hash = hash;
}

function suggestionText(folder: DeskFolder): string {
  if (folder.chats > 0) {
    return (
      "This folder has " +
      folder.chats +
      " related conversations. Keep its files and chats together."
    );
  }
  const branch = folder.branch ? " on " + folder.branch : "";
  return "It's a git repo" + branch + ". Keep its files and chats together.";
}

function statsText(project: Project | undefined): string {
  const chats = project && project.stats ? Number(project.stats.chats) || 0 : 0;
  const needs = project && project.stats ? Number(project.stats.needs_you) || 0 : 0;
  return chats + " chats" + (needs > 0 ? " · " + needs + " needs you" : "");
}

export interface WorkspaceTabProps {
  name: string;
}

export function WorkspaceTab({ name }: WorkspaceTabProps) {
  const [status, setStatus] = useState<"loading" | "ready" | "error">("loading");
  const [desk, setDesk] = useState<AgentDesk | null>(null);
  const [projects, setProjects] = useState<Project[]>([]);
  const [value, setValue] = useState("");
  const [baseline, setBaseline] = useState("");
  const [version, setVersion] = useState("");
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState<"" | "saved" | "restart">("");
  const [error, setError] = useState("");
  const [details, setDetails] = useState<unknown[]>([]);
  const [stale, setStale] = useState(false);
  const [reloadToken, setReloadToken] = useState(0);
  const [dismissed, setDismissed] = useState<string[]>(() => readDismissed(name));
  const [actionError, setActionError] = useState("");
  const [menuOpen, setMenuOpen] = useState(false);
  const [addingId, setAddingId] = useState("");
  const [creatingPath, setCreatingPath] = useState("");
  const [folderOpen, setFolderOpen] = useState(false);
  const addRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    let alive = true;
    setStatus("loading");
    setError("");
    setDetails([]);
    setStale(false);
    setNotice("");
    setActionError("");
    setMenuOpen(false);
    setFolderOpen(false);
    setDesk(null);
    setProjects([]);
    setDismissed(readDismissed(name));
    Promise.all([loadAgentTab(name), getAgentDesk(name), listProjects()])
      .then(([config, agentDesk, projectList]) => {
        if (!alive) {
          return;
        }
        const workspace = config.agent.workspace
          ? String(config.agent.workspace)
          : config.row.workspace
          ? String(config.row.workspace)
          : "";
        setValue(workspace);
        setBaseline(workspace);
        setVersion(config.version);
        setDesk(agentDesk);
        setProjects(Array.isArray(projectList) ? projectList : []);
        setStatus("ready");
      })
      .catch((failure) => {
        if (!alive) {
          return;
        }
        setError(errorMessage(failure));
        setDetails(failure instanceof ApiError ? failure.details : []);
        setStatus("error");
      });
    return () => {
      alive = false;
    };
  }, [name, reloadToken]);

  const projectById = useMemo(() => {
    const byId = new Map<string, Project>();
    for (const project of projects) {
      byId.set(project.id, project);
    }
    return byId;
  }, [projects]);

  const dirty = value !== baseline;

  const deskProjects = desk && Array.isArray(desk.projects) ? desk.projects : [];
  const memberIds = new Set(deskProjects.map((entry) => entry.id));
  const addable = projects.filter(
    (project) =>
      !memberIds.has(project.id) &&
      project.lead !== name &&
      !(Array.isArray(project.members) ? project.members : []).includes(name)
  );
  const suggestions =
    desk && Array.isArray(desk.detected)
      ? desk.detected.filter((folder) => !dismissed.includes(folder.path))
      : [];
  const deskItems =
    desk && Array.isArray(desk.items)
      ? desk.items.filter(
          (item) => item && Object.prototype.hasOwnProperty.call(DESK_ITEM_META, item.kind)
        )
      : [];
  const deskPath = desk && desk.path ? desk.path : baseline || "Automatic";
  const deskHref =
    desk && desk.path
      ? "#/workbench?dir=" + encodeURIComponent(desk.path)
      : "#/workbench?dir=";

  function reload() {
    setReloadToken((current) => current + 1);
  }

  function updateValue(next: string) {
    setValue(next);
    setNotice("");
    if (!stale) {
      setError("");
      setDetails([]);
    }
  }

  function revert() {
    setValue(baseline);
    setNotice("");
    setError("");
    setDetails([]);
    setStale(false);
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (saving) {
      return;
    }
    setNotice("");
    setError("");
    setDetails([]);
    setStale(false);
    if (!version) {
      setError(
        "The config version is unavailable. Reload the page and try again."
      );
      return;
    }
    const next = value.trim();
    setSaving(true);
    try {
      const result = await updateAgent(name, { workspace: next }, version);
      setValue(next);
      setBaseline(next);
      if (result && result.version) {
        setVersion(String(result.version));
      }
      setNotice(result.restart_required ? "restart" : "saved");
    } catch (failure) {
      if (isErrorCode(failure, "stale_version")) {
        setStale(true);
        setError(
          "This agent changed since you opened it. Reload the folder settings, then save again."
        );
      } else {
        setError(errorMessage(failure));
        setDetails(failure instanceof ApiError ? failure.details : []);
      }
    } finally {
      setSaving(false);
    }
  }

  async function addToProject(project: Project) {
    if (addingId) {
      return;
    }
    setMenuOpen(false);
    setActionError("");
    setAddingId(project.id);
    try {
      const members = Array.isArray(project.members) ? project.members : [];
      const nextMembers = members.includes(name)
        ? members.slice()
        : members.concat([name]);
      const updated = await updateProject(project.id, { members: nextMembers });
      setDesk((current) =>
        current
          ? {
              ...current,
              projects: [
                ...(Array.isArray(current.projects) ? current.projects : []).filter(
                  (entry) => entry.id !== project.id
                ),
                { id: project.id, name: project.name, role: "member" as const },
              ],
            }
          : current
      );
      if (updated && updated.id) {
        setProjects((current) =>
          current.map((item) => (item.id === project.id ? updated : item))
        );
      }
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      setAddingId("");
    }
  }

  async function createFromFolder(folder: DeskFolder) {
    if (creatingPath) {
      return;
    }
    setActionError("");
    setCreatingPath(folder.path);
    try {
      const created = await createProject({
        mode: "link",
        folder: folder.path,
        name: folder.name,
        lead: name,
      });
      if (created && created.id) {
        goTo("#/projects/" + encodeURIComponent(created.id));
      }
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      setCreatingPath("");
    }
  }

  function dismissSuggestion(path: string) {
    if (dismissed.includes(path)) {
      return;
    }
    const next = dismissed.concat([path]);
    setDismissed(next);
    writeDismissed(name, next);
  }

  if (status === "loading") {
    return (
      <div className="agent-tabs-state">
        <Loading label="Loading Desk…" />
      </div>
    );
  }

  if (status === "error") {
    return (
      <div className="agent-tabs-state">
        <div role="alert">
          <ErrorNotice message={error} details={details} />
        </div>
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={reload}
        >
          Try again
        </button>
      </div>
    );
  }

  return (
    <div className="agent-desk">
      <section
        className="agent-desk-section"
        aria-labelledby="agent-desk-projects-title"
      >
        <div className="agent-desk-head">
          <h2 id="agent-desk-projects-title" className="agent-desk-title">
            Projects
          </h2>
        </div>
        {deskProjects.length === 0 ? (
          <p className="agent-desk-empty">No projects yet.</p>
        ) : null}
        <ul className="agent-desk-list">
          {deskProjects.map((entry) => {
            const full = projectById.get(entry.id);
            const role = entry.role === "lead" ? "lead" : "member";
            return (
              <li key={entry.id} className="agent-desk-row">
                <ProjectIcon
                  icon={(full && full.icon) || "folder"}
                  color={(full && full.color) || "gray"}
                  size={30}
                />
                <span className="agent-desk-row-main">
                  <span className="agent-desk-row-name">
                    {entry.name || (full && full.name) || entry.id}
                  </span>
                  <span className="agent-desk-row-meta">{statsText(full)}</span>
                </span>
                <Badge tone={role === "lead" ? "accent" : "gray"}>
                  {role === "lead" ? "Lead" : "Member"}
                </Badge>
                <Button
                  as="a"
                  size="sm"
                  href={"#/projects/" + encodeURIComponent(entry.id)}
                >
                  Open
                </Button>
              </li>
            );
          })}
          <li className="agent-desk-add-wrap">
            <button
              ref={addRef}
              type="button"
              className="agent-desk-add-row"
              aria-haspopup="menu"
              aria-expanded={menuOpen}
              disabled={Boolean(addingId)}
              onClick={() => {
                setActionError("");
                setMenuOpen((open) => !open);
              }}
            >
              <Ic name="plus" size={14} />
              <span>Add to project</span>
            </button>
            <Menu
              anchorRef={addRef}
              open={menuOpen}
              onClose={() => setMenuOpen(false)}
              width={260}
            >
              {addable.length === 0 ? (
                <p className="agent-desk-menu-empty">Already in every project.</p>
              ) : (
                addable.map((project) => (
                  <MenuItem
                    key={project.id}
                    icon={project.icon || "folder"}
                    disabled={Boolean(addingId)}
                    onClick={() => void addToProject(project)}
                  >
                    {project.name}
                  </MenuItem>
                ))
              )}
            </Menu>
          </li>
        </ul>
      </section>

      {suggestions.length > 0 ? (
        <div className="agent-desk-suggestions">
          {suggestions.map((folder) => (
            <section
              key={folder.path}
              className="agent-desk-suggest"
              aria-label={"Create a project from " + folder.name + "?"}
            >
              <span className="agent-desk-suggest-icon" aria-hidden="true">
                <Ic name="folder" size={16} />
              </span>
              <div className="agent-desk-suggest-body">
                <h3 className="agent-desk-suggest-title">
                  {"Create a project from " + folder.name + "?"}
                </h3>
                <p className="agent-desk-suggest-text">{suggestionText(folder)}</p>
                <div className="agent-desk-suggest-actions">
                  <Button
                    variant="primary"
                    size="sm"
                    loading={creatingPath === folder.path}
                    disabled={Boolean(creatingPath)}
                    onClick={() => void createFromFolder(folder)}
                  >
                    Create project
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={Boolean(creatingPath)}
                    onClick={() => dismissSuggestion(folder.path)}
                  >
                    Not now
                  </Button>
                </div>
              </div>
            </section>
          ))}
        </div>
      ) : null}

      <section
        className="agent-desk-section"
        aria-labelledby="agent-desk-title"
      >
        <div className="agent-desk-head">
          <h2 id="agent-desk-title" className="agent-desk-title">
            Agent desk
          </h2>
          <span className="agent-desk-private">Private to this agent</span>
        </div>
        {deskItems.length === 0 ? (
          <p className="agent-desk-empty">The Desk is empty</p>
        ) : (
          <ul className="agent-desk-list agent-desk-items">
            {deskItems.map((item) => {
              const meta = DESK_ITEM_META[item.kind];
              const count = Number(item.files) || 0;
              return (
                <li key={item.kind} className="agent-desk-item">
                  <Ic
                    name={meta.icon}
                    size={15}
                    className="agent-desk-item-icon"
                  />
                  <span className="agent-desk-item-label">{meta.label}</span>
                  <span className="agent-desk-item-count">
                    {count + " files"}
                  </span>
                </li>
              );
            })}
          </ul>
        )}
        <div className="agent-desk-actions">
          <Button
            as="a"
            variant="secondary"
            size="sm"
            icon="external-link"
            href={deskHref}
          >
            Open folder
          </Button>
          <Button as="a" variant="ghost" size="sm" href={deskHref}>
            Manage storage
          </Button>
        </div>

        <div className="agent-desk-folder">
          <button
            type="button"
            className="agent-desk-folder-toggle"
            aria-expanded={folderOpen}
            onClick={() => setFolderOpen((open) => !open)}
          >
            <span className="agent-desk-folder-text">
              {"Desk folder · " + deskPath + " · Change"}
            </span>
            <Ic name={folderOpen ? "chevron-up" : "chevron-down"} size={14} />
          </button>
          {folderOpen ? (
            <form className="agent-workspace-form" onSubmit={save} noValidate>
              <section
                className="agent-form-section"
                aria-labelledby="agent-workspace-title"
              >
                <div className="agent-form-copy">
                  <h2 id="agent-workspace-title">Files in new chats</h2>
                  <p>
                    New chats start in this folder. Existing chats keep their
                    original folder.
                  </p>
                </div>
                <div className="agent-form-controls">
                  <AgentFolder
                    value={value}
                    disabled={saving}
                    onChange={updateValue}
                  />
                </div>
              </section>

              <div className="agent-tabs-live" role="status" aria-live="polite">
                {notice === "saved" ? (
                  <p>Working folder saved for new chats.</p>
                ) : null}
                {notice === "restart" ? (
                  <p className="notice notice-warn agent-tabs-notice">
                    Working folder saved.{" "}
                    <a href="#/settings/general">
                      Restart Lana in Settings › General
                    </a>{" "}
                    to apply the change.
                  </p>
                ) : null}
              </div>

              {error ? (
                <div className="agent-tabs-error" role="alert">
                  <ErrorNotice message={error} details={details} />
                  {stale ? (
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={reload}
                    >
                      Reload folder settings
                    </button>
                  ) : null}
                </div>
              ) : null}

              <div className="agent-save-bar">
                <p className="agent-save-note">{dirty ? "Unsaved changes" : ""}</p>
                <div className="agent-save-actions">
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    disabled={!dirty || saving}
                    onClick={revert}
                  >
                    Revert
                  </button>
                  <button
                    type="submit"
                    className="btn btn-primary btn-sm"
                    disabled={!dirty || saving}
                  >
                    {saving ? "Saving…" : "Save"}
                  </button>
                </div>
              </div>
            </form>
          ) : null}
        </div>
      </section>

      {actionError ? (
        <div className="agent-tabs-error" role="alert">
          <ErrorNotice message={actionError} />
        </div>
      ) : null}
    </div>
  );
}
