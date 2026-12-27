/* eslint-disable react-hooks/set-state-in-effect -- the projects lists reset their load state before each request, as on the other pages. */
import { useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, MouseEvent } from "react";
import { useOnlineDevices } from "../api/devices";
import { LaptopChip } from "../components/laptop-chip";
import { RemoteWorkbenchFiles } from "./workbench-remote-files";
import { errorMessage } from "../api/client";
import {
  getProjectInstructions,
  listProjectAttachments,
  listProjects,
  projectAttachmentURL,
  removeProject,
  updateProject,
} from "../api/projects";
import type { Project, ProjectAttachment, ProjectColor } from "../api/projects";
import {
  Badge,
  Button,
  EmptyState,
  ErrorState,
  Field,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Modal,
  Popover,
  SearchInput,
  Seg,
  Skeleton,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { agoLabel } from "./agent-common";
import { AgentAvatarStack } from "./agent-avatar";
import { IconColorPopover, NewProjectDialog } from "./project-new";
import { ProjectIcon } from "./project-icon";

/* Spec 94 REQ-PJ-021: the projects list. Cards show one piece of work with its
   chats, agents and last activity; the segmented filter, search and sort keep
   the list short. Pinned projects stay first in every sort. */

type ProjectFilter = "all" | "needs" | "working" | "archived";
type ProjectSort = "recent" | "name";

export function sortProjects(list: Project[], sort: ProjectSort): Project[] {
  return list.slice().sort((left, right) => {
    if (Boolean(left.pinned) !== Boolean(right.pinned)) {
      return left.pinned ? -1 : 1;
    }
    if (sort === "name") {
      return left.name.localeCompare(right.name, undefined, {
        sensitivity: "base",
      });
    }
    return (
      (right.updated_at || 0) - (left.updated_at || 0) ||
      left.name.localeCompare(right.name, undefined, { sensitivity: "base" })
    );
  });
}

function matchesQuery(project: Project, query: string): boolean {
  if (!query) {
    return true;
  }
  const haystack = [project.name, project.description || ""]
    .join(" ")
    .toLowerCase();
  return haystack.includes(query);
}

function lastActiveLabel(project: Project): string {
  const stats = project.stats;
  const raw = Number(stats ? stats.last_active : 0) || Number(project.updated_at) || 0;
  if (!raw) {
    return "";
  }
  const ms = raw < 1e12 ? raw * 1000 : raw;
  return agoLabel(ms);
}

function statsOf(project: Project): { chats: number; needs: number; working: number } {
  const stats = project.stats;
  return {
    chats: Number(stats ? stats.chats : 0) || 0,
    needs: Number(stats ? stats.needs_you : 0) || 0,
    working: Number(stats ? stats.working : 0) || 0,
  };
}

interface ProjectCardProps {
  project: Project;
  onPin: (project: Project) => void;
  onRename: (project: Project, name: string) => void;
  onIconColor: (project: Project, next: { icon: string; color: ProjectColor }) => void;
  onArchive: (project: Project) => void;
  onRemove: (project: Project) => void;
}

function ProjectCard({
  project,
  onPin,
  onRename,
  onIconColor,
  onArchive,
  onRemove,
}: ProjectCardProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [iconOpen, setIconOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [renameValue, setRenameValue] = useState(project.name);
  const [removing, setRemoving] = useState(false);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const href = "#/projects/" + encodeURIComponent(project.id);
  const archived = Boolean(project.archived_at);
  const stats = statsOf(project);
  const active = lastActiveLabel(project);
  const members = Array.isArray(project.members) ? project.members : [];
  const hasLead = Boolean(project.lead);
  const roster = [project.lead, ...members].filter(Boolean);
  const leadText = hasLead
    ? project.lead + (members.length > 0 ? " +" + members.length : "")
    : "";
  const chatCount =
    stats.chats + (stats.chats === 1 ? " chat" : " chats");
  const metaText =
    (hasLead ? "· " : "") + chatCount + (active ? " · " + active : "");

  function openCard(event: MouseEvent<HTMLElement>) {
    const target = event.target;
    if (target instanceof Node && !event.currentTarget.contains(target)) {
      return;
    }
    if (
      target instanceof Element &&
      target.closest("a, button, input, select, textarea, label, [role='menu'], [role='dialog']")
    ) {
      return;
    }
    window.location.hash = href;
  }

  function openFromKeyboard(event: KeyboardEvent<HTMLElement>) {
    if (event.target !== event.currentTarget) {
      return;
    }
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      window.location.hash = href;
    }
  }

  return (
    <article
      className="pj-card"
      tabIndex={0}
      onClick={openCard}
      onKeyDown={openFromKeyboard}
    >
      <div className="pj-card-head">
        <ProjectIcon icon={project.icon} color={project.color} size={34} />
        <a
          className="pj-card-name"
          href={href}
          onClick={(event) => {
            event.preventDefault();
            window.location.hash = href;
          }}
        >
          {project.name}
        </a>
        {project.pinned ? (
          <span
            className="pj-card-pin"
            role="img"
            aria-label="Pinned"
            data-tip="Pinned"
          >
            <Ic name="pin" size={14} />
          </span>
        ) : null}
        <button
          ref={triggerRef}
          type="button"
          className="ibtn pj-card-menu"
          aria-label="Project actions"
          aria-haspopup="menu"
          aria-expanded={menuOpen || iconOpen}
          data-tip="Project actions"
          onClick={(event) => {
            event.stopPropagation();
            setIconOpen(false);
            setMenuOpen((open) => !open);
          }}
        >
          <Ic name="ellipsis" size={16} />
        </button>
      </div>

      {project.description && project.description.trim() ? (
        <p className="pj-card-desc">{project.description}</p>
      ) : null}

      <div className="pj-card-spacer" />

      {stats.needs > 0 || stats.working > 0 ? (
        <div className="pj-card-chips">
          {stats.needs > 0 ? (
            <Badge tone="amber" dot>
              {stats.needs + " Needs you"}
            </Badge>
          ) : null}
          {stats.working > 0 ? (
            <Badge tone="violet" dot>
              {stats.working + " Working"}
            </Badge>
          ) : null}
        </div>
      ) : null}

      <footer className="pj-card-foot">
        {hasLead ? (
          <span className="pj-card-agents">
            <AgentAvatarStack
              items={roster.map((name) => ({ name }))}
              max={4}
              size="sm"
              device={project.device}
            />
            <span className="pj-card-lead">{leadText}</span>
          </span>
        ) : null}
        <span className="pj-card-meta">{metaText}</span>
      </footer>

      <Menu
        anchorRef={triggerRef}
        open={menuOpen}
        onClose={() => setMenuOpen(false)}
        align="end"
        width={210}
      >
        <MenuItem
          icon={project.pinned ? "pin-off" : "pin"}
          onClick={() => {
            setMenuOpen(false);
            onPin(project);
          }}
        >
          {project.pinned ? "Unpin" : "Pin"}
        </MenuItem>
        <MenuItem
          icon="pencil"
          onClick={() => {
            setMenuOpen(false);
            setRenameValue(project.name);
            setRenaming(true);
          }}
        >
          Rename
        </MenuItem>
        <MenuItem
          icon="palette"
          onClick={() => {
            setMenuOpen(false);
            setIconOpen(true);
          }}
        >
          Icon & color
        </MenuItem>
        <MenuSeparator />
        <MenuItem
          icon={archived ? "archive-restore" : "archive"}
          onClick={() => {
            setMenuOpen(false);
            onArchive(project);
          }}
        >
          {archived ? "Restore" : "Archive"}
        </MenuItem>
        <MenuItem
          icon="trash-2"
          danger
          onClick={() => {
            setMenuOpen(false);
            setRemoving(true);
          }}
        >
          Remove from Lana
        </MenuItem>
      </Menu>

      <Popover
        anchorRef={triggerRef}
        open={iconOpen}
        onClose={() => setIconOpen(false)}
        align="end"
        role="dialog"
        className="pj-icon-color-pop"
        width={288}
      >
        <IconColorPopover
          icon={project.icon}
          color={project.color}
          onChange={(next) => onIconColor(project, next)}
        />
      </Popover>

      {renaming ? (
        <Modal
          title="Rename project"
          size="sm"
          onClose={() => setRenaming(false)}
          footer={
            <>
              <span className="sp" />
              <Button onClick={() => setRenaming(false)}>Cancel</Button>
              <Button
                variant="primary"
                disabled={!renameValue.trim()}
                onClick={() => {
                  const next = renameValue.trim();
                  setRenaming(false);
                  if (next) {
                    onRename(project, next);
                  }
                }}
              >
                Save
              </Button>
            </>
          }
        >
          <Field label="Name">
            <Input
              value={renameValue}
              maxLength={80}
              autoFocus
              onChange={(event) => setRenameValue(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                  event.preventDefault();
                  const next = renameValue.trim();
                  if (next) {
                    setRenaming(false);
                    onRename(project, next);
                  }
                }
              }}
            />
          </Field>
        </Modal>
      ) : null}

      {removing ? (
        <Modal
          title="Remove from Lana"
          size="sm"
          onClose={() => setRemoving(false)}
          footer={
            <>
              <span className="sp" />
              <Button onClick={() => setRemoving(false)}>Cancel</Button>
              <Button
                variant="danger"
                onClick={() => {
                  setRemoving(false);
                  onRemove(project);
                }}
              >
                Remove from Lana
              </Button>
            </>
          }
        >
          <p className="pj-remove-text">
            The folder stays on disk. Its chats stay as No project.
          </p>
        </Modal>
      ) : null}
    </article>
  );
}

export function ProjectsPage() {
  const [filter, setFilter] = useState<ProjectFilter>("all");
  const [sort, setSort] = useState<ProjectSort>("recent");
  const [query, setQuery] = useState("");
  const [active, setActive] = useState<Project[]>([]);
  const [activeStatus, setActiveStatus] = useState<"loading" | "ready" | "error">("loading");
  const [activeError, setActiveError] = useState("");
  const [archivedList, setArchivedList] = useState<Project[]>([]);
  const [archivedStatus, setArchivedStatus] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [archivedError, setArchivedError] = useState("");
  const [reloadToken, setReloadToken] = useState(0);
  const [archivedToken, setArchivedToken] = useState(0);
  const [sortOpen, setSortOpen] = useState(false);
  const sortRef = useRef<HTMLButtonElement>(null);
  const onlineDevices = useOnlineDevices();
  const onlineKey = onlineDevices.map((d) => d.id).join(",");
  const [remoteProjects, setRemoteProjects] = useState<Project[]>([]);
  const [openRemoteProject, setOpenRemoteProject] = useState<Project | null>(null);
  const [remoteFiles, setRemoteFiles] = useState<ProjectAttachment[]>([]);
  const [remoteInstr, setRemoteInstr] = useState<string>("");
  const [dialog, setDialog] = useState<{ mode: "create" | "link" } | null>(null);
  const onlineNameById = useMemo(
    () => new Map(onlineDevices.map((d) => [d.id, d.name])),
    [onlineDevices]
  );
  const liveRemoteProjects = useMemo(
    () =>
      remoteProjects.map((p) => {
        const liveName = p.device ? onlineNameById.get(p.device) : undefined;
        return liveName && liveName !== p.deviceName ? { ...p, deviceName: liveName } : p;
      }),
    [remoteProjects, onlineNameById]
  );

  useEffect(() => {
    if (onlineDevices.length === 0) {
      setRemoteProjects([]);
      setOpenRemoteProject(null);
      return undefined;
    }
    let alive = true;
    Promise.all(
      onlineDevices.map((dev) =>
        listProjects(undefined, dev.id)
          .then((list) =>
            (Array.isArray(list) ? list : []).map((p): Project => ({
              ...p,
              device: dev.id,
              deviceName: dev.name,
            }))
          )
          .catch(() => [] as Project[])
      )
    ).then((groups) => {
      if (alive) setRemoteProjects(groups.flat());
    });
    return () => {
      alive = false;
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onlineKey]);

  const activeOpenRemote = useMemo(() => {
    if (!openRemoteProject || !openRemoteProject.device) return null;
    const dev = onlineDevices.find((d) => d.id === openRemoteProject.device);
    if (!dev) return null;
    return dev.name !== openRemoteProject.deviceName
      ? { ...openRemoteProject, deviceName: dev.name }
      : openRemoteProject;
  }, [openRemoteProject, onlineDevices]);

  useEffect(() => {
    if (!activeOpenRemote || !activeOpenRemote.device) {
      setRemoteFiles([]);
      setRemoteInstr("");
      return undefined;
    }
    let alive = true;
    const devId = activeOpenRemote.device;
    listProjectAttachments(activeOpenRemote.id, devId)
      .then((list) => {
        if (alive) setRemoteFiles(Array.isArray(list) ? list : []);
      })
      .catch(() => {
        if (alive) setRemoteFiles([]);
      });
    getProjectInstructions(activeOpenRemote.id, devId)
      .then((res) => {
        if (alive) setRemoteInstr(res?.text || "");
      })
      .catch(() => {
        if (alive) setRemoteInstr("");
      });
    return () => {
      alive = false;
    };
  }, [activeOpenRemote]);

  useEffect(() => {
    let alive = true;
    setActiveStatus("loading");
    setActiveError("");
    listProjects()
      .then((list) => {
        if (!alive) {
          return;
        }
        setActive(Array.isArray(list) ? list : []);
        setActiveStatus("ready");
      })
      .catch((failure) => {
        if (!alive) {
          return;
        }
        setActiveError(errorMessage(failure));
        setActiveStatus("error");
      });
    return () => {
      alive = false;
    };
  }, [reloadToken]);

  useEffect(() => {
    if (filter !== "archived") {
      return undefined;
    }
    let alive = true;
    setArchivedStatus("loading");
    setArchivedError("");
    listProjects({ archived: true })
      .then((list) => {
        if (!alive) {
          return;
        }
        setArchivedList(Array.isArray(list) ? list : []);
        setArchivedStatus("ready");
      })
      .catch((failure) => {
        if (!alive) {
          return;
        }
        setArchivedError(errorMessage(failure));
        setArchivedStatus("error");
      });
    return () => {
      alive = false;
    };
  }, [filter, archivedToken]);

  const needsCount = useMemo(
    () => active.reduce((total, project) => total + statsOf(project).needs, 0),
    [active]
  );
  const workingCount = useMemo(
    () => active.reduce((total, project) => total + statsOf(project).working, 0),
    [active]
  );

  const visible = useMemo(() => {
    let list = filter === "archived" ? archivedList : active;
    if (filter === "needs") {
      list = list.filter((project) => statsOf(project).needs > 0);
    } else if (filter === "working") {
      list = list.filter((project) => statsOf(project).working > 0);
    }
    const search = query.trim().toLowerCase();
    if (search) {
      list = list.filter((project) => matchesQuery(project, search));
    }
    return sortProjects(list, sort);
  }, [active, archivedList, filter, query, sort]);

  const loadingView =
    filter === "archived"
      ? archivedStatus === "idle" || archivedStatus === "loading"
      : activeStatus === "loading";
  const errorText =
    filter === "archived" ? (archivedStatus === "error" ? archivedError : "") : activeStatus === "error" ? activeError : "";
  const ready =
    filter === "archived" ? archivedStatus === "ready" : activeStatus === "ready";

  function updateLocal(projectId: string, updated: Project) {
    setActive((list) =>
      list.map((project) => (project.id === projectId ? updated : project))
    );
    setArchivedList((list) =>
      list.map((project) => (project.id === projectId ? updated : project))
    );
  }

  async function handlePin(project: Project) {
    const optimistic = { ...project, pinned: !project.pinned };
    updateLocal(project.id, optimistic);
    try {
      const result = await updateProject(project.id, { pinned: optimistic.pinned });
      updateLocal(project.id, result && result.id ? result : optimistic);
    } catch {
      updateLocal(project.id, project);
    }
  }

  async function handleRename(project: Project, name: string) {
    const optimistic = { ...project, name };
    updateLocal(project.id, optimistic);
    try {
      const result = await updateProject(project.id, { name });
      updateLocal(project.id, result && result.id ? result : optimistic);
    } catch {
      updateLocal(project.id, project);
    }
  }

  async function handleIconColor(
    project: Project,
    next: { icon: string; color: ProjectColor }
  ) {
    const optimistic = { ...project, icon: next.icon, color: next.color };
    updateLocal(project.id, optimistic);
    try {
      const result = await updateProject(project.id, {
        icon: next.icon,
        color: next.color,
      });
      /* The card keeps its place in "Recent" while the picker is open on it. */
      updateLocal(project.id, result && result.id ? { ...result, updated_at: project.updated_at } : optimistic);
    } catch {
      updateLocal(project.id, project);
    }
  }

  async function handleArchive(project: Project) {
    const archived = Boolean(project.archived_at);
    try {
      await updateProject(project.id, { archived: !archived });
      if (archived) {
        setArchivedList((list) => list.filter((item) => item.id !== project.id));
      } else {
        setActive((list) => list.filter((item) => item.id !== project.id));
      }
    } catch {
      /* Keep the card in place when the request fails. */
    }
  }

  async function handleRemove(project: Project) {
    try {
      await removeProject(project.id);
      setActive((list) => list.filter((item) => item.id !== project.id));
      setArchivedList((list) => list.filter((item) => item.id !== project.id));
    } catch {
      /* Keep the card in place when the request fails. */
    }
  }

  function handleCreated(project: Project) {
    setDialog(null);
    if (!project) {
      return;
    }
    setActive((list) =>
      list.some((item) => item.id === project.id) ? list : [project, ...list]
    );
    if (project.id) {
      window.location.hash = "#/projects/" + encodeURIComponent(project.id);
    }
  }

  return (
    <main id="main" className="page projects-page">
      <header className="ph">
        <div>
          <h1>Projects</h1>
        </div>
        <div className="acts">
          <Button
            variant="primary"
            icon="plus"
            onClick={() => setDialog({ mode: "create" })}
          >
            New project
          </Button>
        </div>
      </header>

      <div className="pj-toolbar">
        <Seg
          className="pj-filter"
          aria-label="Project filters"
          options={[
            { value: "all", label: "All" },
            { value: "needs", label: "Needs you", count: needsCount },
            { value: "working", label: "Working", count: workingCount },
            { value: "archived", label: "Archived" },
          ]}
          value={filter}
          onChange={(value) => setFilter(value as ProjectFilter)}
        />
        <span className="pj-toolbar-spacer" aria-hidden="true" />
        <SearchInput
          wrapClassName="pj-search"
          aria-label="Search projects"
          placeholder="Search projects"
          autoComplete="off"
          spellCheck={false}
          kbd={null}
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
        <div className="pj-sort">
          <button
            ref={sortRef}
            type="button"
            className="btn btn-secondary btn-sm pj-sort-btn"
            aria-haspopup="menu"
            aria-expanded={sortOpen}
            data-tip="Sort projects"
            onClick={() => setSortOpen((open) => !open)}
          >
            <span>{sort === "recent" ? "Recent" : "Name"}</span>
            <Ic name="chevron-down" size={13} />
          </button>
          <Menu
            anchorRef={sortRef}
            open={sortOpen}
            onClose={() => setSortOpen(false)}
            align="end"
            width={160}
          >
            <MenuItem
              checked={sort === "recent"}
              onClick={() => {
                setSort("recent");
                setSortOpen(false);
              }}
            >
              Recent
            </MenuItem>
            <MenuItem
              checked={sort === "name"}
              onClick={() => {
                setSort("name");
                setSortOpen(false);
              }}
            >
              Name
            </MenuItem>
          </Menu>
        </div>
      </div>

      {errorText && !loadingView ? (
        <div className="panel" role="alert">
          <ErrorState
            icon="cloud-alert"
            title="Could not load projects"
            text={errorText}
            action={
              <Button
                variant="secondary"
                onClick={() => {
                  if (filter === "archived") {
                    setArchivedToken((value) => value + 1);
                  } else {
                    setReloadToken((value) => value + 1);
                  }
                }}
              >
                Try again
              </Button>
            }
          />
        </div>
      ) : null}

      {loadingView && !errorText ? (
        <div className="projects-grid">
          {Array.from({ length: 6 }).map((_, index) => (
            <div key={index} className="pj-card pj-skeleton">
              <div className="pj-card-head">
                <Skeleton width={34} height={34} radius={10} />
                <div className="pj-card-id">
                  <Skeleton width="55%" height={14} />
                </div>
              </div>
              <Skeleton width="100%" height={12} />
              <Skeleton width="80%" height={12} />
              <Skeleton width="60%" height={12} />
            </div>
          ))}
        </div>
      ) : null}

      {ready && !loadingView && !errorText && filter !== "archived" && active.length === 0 ? (
        <div className="panel pj-empty">
          <EmptyState
            icon="folder"
            title="Start your first project"
            text="A project keeps one piece of work together: its chats, files and instructions."
            action={
              <div className="pj-empty-actions">
                <Button
                  variant="primary"
                  icon="plus"
                  onClick={() => setDialog({ mode: "create" })}
                >
                  New project
                </Button>
                <Button variant="secondary" onClick={() => setDialog({ mode: "link" })}>
                  Use existing folder
                </Button>
              </div>
            }
          />
        </div>
      ) : null}

      {ready &&
      !loadingView &&
      !errorText &&
      filter !== "archived" &&
      active.length > 0 &&
      visible.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon="search-x"
            size="sm"
            title="No projects match"
            text={
              query.trim()
                ? "No projects match “" + query.trim() + "”."
                : "No projects in this view yet."
            }
            action={
              query.trim() ? (
                <Button variant="secondary" onClick={() => setQuery("")}>
                  Clear search
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : null}

      {ready && !loadingView && !errorText && filter === "archived" && visible.length === 0 ? (
        <div className="panel">
          <EmptyState
            icon="archive"
            size="sm"
            title={query.trim() ? "No archived projects match" : "No archived projects"}
            text={
              query.trim()
                ? "No archived projects match “" + query.trim() + "”."
                : "Projects you archive show up here."
            }
            action={
              query.trim() ? (
                <Button variant="secondary" onClick={() => setQuery("")}>
                  Clear search
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : null}

      {ready && !loadingView && !errorText && visible.length > 0 ? (
        <div className="projects-grid">
          {visible.map((project) => (
            <ProjectCard
              key={project.id}
              project={project}
              onPin={(item) => void handlePin(item)}
              onRename={(item, name) => void handleRename(item, name)}
              onIconColor={(item, next) => void handleIconColor(item, next)}
              onArchive={(item) => void handleArchive(item)}
              onRemove={(item) => void handleRemove(item)}
            />
          ))}
        </div>
      ) : null}

      {filter !== "archived" && liveRemoteProjects.length > 0 ? (
        <section style={{ marginTop: 20 }}>
          <div className="projects-grid">
            {liveRemoteProjects
              .filter((p) => {
                const s = query.trim().toLowerCase();
                return (
                  !s ||
                  matchesQuery(p, s) ||
                  (p.deviceName || "").toLowerCase().includes(s)
                );
              })
              .map((project) => (
                <article
                  key={`${project.device}:${project.id}`}
                  className="pj-card"
                  style={{ cursor: "pointer" }}
                  onClick={() => setOpenRemoteProject(project)}
                >
                  <div className="pj-card-head">
                    <ProjectIcon icon={project.icon} color={project.color} size={34} />
                    <div className="pj-card-id">
                      <strong>{project.name}</strong>
                      {project.deviceName ? (
                        <div style={{ marginTop: 2 }}>
                          <LaptopChip name={project.deviceName} />
                        </div>
                      ) : null}
                    </div>
                  </div>
                  {project.description ? (
                    <p style={{ margin: 0, fontSize: 12.5, color: "var(--text-muted)" }}>
                      {project.description}
                    </p>
                  ) : null}
                  {project.folder ? (
                    <code style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                      {project.folder}
                    </code>
                  ) : null}
                </article>
              ))}
          </div>
        </section>
      ) : null}

      {activeOpenRemote && activeOpenRemote.device ? (
        <Modal
          title={
            <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
              <span>{activeOpenRemote.name}</span>
              {activeOpenRemote.deviceName ? (
                <LaptopChip name={activeOpenRemote.deviceName} />
              ) : null}
            </span>
          }
          size="lg"
          onClose={() => setOpenRemoteProject(null)}
        >
          <p style={{ marginTop: 0, fontSize: 12.5, color: "var(--text-muted)" }}>
            Read-only view from {activeOpenRemote.deviceName || "linked laptop"}.
          </p>
          {activeOpenRemote.folder ? (
            <div style={{ height: 320, display: "flex", border: "1px solid var(--border)", borderRadius: 8, overflow: "hidden", marginBottom: 12 }}>
              <RemoteWorkbenchFiles
                deviceId={activeOpenRemote.device}
                deviceName={activeOpenRemote.deviceName || "Remote"}
                dir={activeOpenRemote.folder}
                fullWidth
                hideDeviceChip
                onClose={() => setOpenRemoteProject(null)}
              />
            </div>
          ) : null}
          {remoteFiles.length > 0 ? (
            <div style={{ marginBottom: 12 }}>
              <strong style={{ fontSize: 12.5 }}>Attachments</strong>
              <ul style={{ margin: "6px 0 0", paddingLeft: 18, fontSize: 12.5 }}>
                {remoteFiles.map((f) => (
                  <li key={f.path}>
                    <a
                      href={projectAttachmentURL(activeOpenRemote.id, f.path, activeOpenRemote.device)}
                      target="_blank"
                      rel="noreferrer"
                    >
                      {f.path}
                    </a>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
          {remoteInstr ? (
            <div>
              <strong style={{ fontSize: 12.5 }}>Instructions</strong>
              <pre style={{ margin: "6px 0 0", padding: 10, maxHeight: 180, overflow: "auto", fontSize: 11.5, background: "var(--surface-2)", borderRadius: 8 }}>
                {remoteInstr}
              </pre>
            </div>
          ) : null}
        </Modal>
      ) : null}

      {dialog ? (
        <NewProjectDialog
          open
          initialMode={dialog.mode}
          onClose={() => setDialog(null)}
          onCreated={handleCreated}
        />
      ) : null}
    </main>
  );
}
