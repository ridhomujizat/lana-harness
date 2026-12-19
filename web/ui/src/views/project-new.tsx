/* eslint-disable react-hooks/set-state-in-effect -- the dialog loads agents and folder facts when it opens or the folder changes. */
import { useEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import { createPortal } from "react-dom";
import { ApiError, errorMessage } from "../api/client";
import { listAgents } from "../api/agents";
import type { Agent } from "../api/agents";
import {
  createProject,
  getFolderInfo,
  listFolderCandidates,
  PROJECT_COLORS,
  PROJECT_ICONS,
} from "../api/projects";
import type {
  CreateProjectInput,
  FolderInfo,
  Project,
  ProjectChat,
  ProjectColor,
} from "../api/projects";
import { listWorkbenchFolders } from "../api/workbench";
import type { WorkbenchFolderList } from "../api/workbench";
import {
  Button,
  Checkbox,
  Field,
  IconButton,
  Input,
  Modal,
  Popover,
  Seg,
  Select,
  Textarea,
  Toggle,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { Dialog } from "../ui/ui";
import { AgentAvatar, agentOptionIcon } from "./agent-avatar";
import { displayLabel } from "./agent-label";
import { agoLabel } from "./agent-common";
import { gr8rColor } from "./presence";
import { ProjectIcon } from "./project-icon";

/* Spec 94 REQ-PJ-022: the New project dialog. Create new makes a folder from
   the name; Use existing folder links a folder that is already there. Only the
   name is required; everything else falls back to the project defaults. */

const COLOR_ORDER: readonly ProjectColor[] = [
  "gray",
  "blue",
  "green",
  "violet",
  "red",
  "amber",
  "teal",
  "rose",
];

export function slugProject(name: string): string {
  const slug = name
    .toLowerCase()
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48)
    .replace(/-+$/, "");
  return slug || "project";
}

function folderName(folder: string): string {
  const trimmed = folder.trim().replace(/\/+$/, "");
  if (!trimmed || trimmed === "~") {
    return "";
  }
  const parts = trimmed.split("/");
  const last = parts[parts.length - 1] ?? "";
  try {
    return decodeURIComponent(last);
  } catch {
    return last;
  }
}

function joinFolder(parent: string, name: string): string {
  const base = parent.trim().replace(/\/+$/, "");
  const slug = slugProject(name);
  if (!base) {
    return "/" + slug;
  }
  return base + "/" + slug;
}

function errorCode(error: unknown): string {
  if (error instanceof ApiError) {
    return error.code;
  }
  if (
    error &&
    typeof error === "object" &&
    "code" in error &&
    typeof (error as { code: unknown }).code === "string"
  ) {
    return (error as { code: string }).code;
  }
  return "";
}

export function friendlyProjectError(error: unknown): string {
  switch (errorCode(error)) {
    case "folder_exists":
      return "That folder already exists. Choose another location or use an existing folder.";
    case "folder_taken":
      return "That folder is already linked to another project.";
    case "folder_not_found":
      return "That folder doesn't exist. Check the path or browse to it.";
    case "forbidden":
      return "Choose a folder inside your home folder.";
    case "unknown_agent":
      return "One of the selected agents no longer exists.";
    default:
      if (error instanceof ApiError) {
        return error.message || "The request failed.";
      }
      if (error instanceof Error && error.message) {
        return error.message;
      }
      return errorMessage(error);
  }
}

function chatTimeLabel(value: number): string {
  if (!value) {
    return "";
  }
  const ms = value < 1e12 ? value * 1000 : value;
  return agoLabel(ms);
}

/* ------------------------------------------------------------------ */
/* Icon & color popover content                                       */
/* ------------------------------------------------------------------ */

export interface IconColorPopoverProps {
  icon: string;
  color: ProjectColor;
  onChange: (next: { icon: string; color: ProjectColor }) => void;
}

export function IconColorPopover({ icon, color, onChange }: IconColorPopoverProps) {
  return (
    <div className="pj-icon-color">
      <div className="pj-icon-grid" role="group" aria-label="Icons">
        {PROJECT_ICONS.map((name) => (
          <button
            key={name}
            type="button"
            className="pj-icon-tile"
            aria-label={name}
            aria-pressed={name === icon}
            onClick={() => onChange({ icon: name, color })}
          >
            <Ic name={name} size={17} />
          </button>
        ))}
      </div>
      <div className="pj-color-row" role="group" aria-label="Colors">
        {COLOR_ORDER.map((name) => (
          <button
            key={name}
            type="button"
            className="pj-color-swatch"
            aria-label={name}
            aria-pressed={name === color}
            style={{ "--pj-swatch": PROJECT_COLORS[name].fg } as CSSProperties}
            onClick={() => onChange({ icon, color: name })}
          />
        ))}
      </div>
      <p className="pj-icon-color-hint">
        Optional. Pick anything that helps you spot the project.
      </p>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Folder picker (the same browser as views/agent-folder.tsx)          */
/* ------------------------------------------------------------------ */

interface FolderPickerProps {
  current: string;
  onCancel: () => void;
  onChoose: (path: string) => void;
}

function FolderPicker({ current, onCancel, onChoose }: FolderPickerProps) {
  const [path, setPath] = useState(current || "~");
  const [manual, setManual] = useState(false);
  const [typed, setTyped] = useState(current);
  const [result, setResult] = useState<{ path: string; list: WorkbenchFolderList | null }>();
  const list = result?.path === path ? result.list : undefined;
  const selection = manual ? typed.trim() : list?.display;

  useEffect(() => {
    let active = true;
    listWorkbenchFolders(path)
      .then((value) => {
        if (active) setResult({ path, list: value });
      })
      .catch(() => {
        if (active) setResult({ path, list: null });
      });
    return () => {
      active = false;
    };
  }, [path]);

  return (
    <Dialog title="Choose a working folder" className="agent-folder-picker" onClose={onCancel}>
      <p className="hint">
        Choose where the project keeps its files on the computer running Lana.
      </p>
      {manual ? (
        <Field label="Folder path" hint="Use a full path or start with ~/ for your home folder.">
          <Input
            autoFocus
            autoComplete="off"
            spellCheck={false}
            placeholder="~/Documents/Reports"
            value={typed}
            onChange={(event) => setTyped(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && !event.nativeEvent.isComposing) {
                event.preventDefault();
                if (selection) onChoose(selection);
              }
            }}
          />
        </Field>
      ) : (
        <div className="agent-folder-browser">
          <div className="agent-folder-location" data-autofocus tabIndex={-1}>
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
          <div className="agent-folder-list" key={path}>
            {list === null && (
              <div role="alert">
                <p>Can’t open this folder. You can enter a path manually.</p>
                {path !== "~" && (
                  <Button size="sm" onClick={() => setPath("~")}>
                    Go to home folder
                  </Button>
                )}
              </div>
            )}
            {list?.entries.map((entry) => (
              <button
                key={entry.path}
                className="agent-folder-entry"
                type="button"
                onClick={() => setPath(entry.path)}
              >
                <Ic name="folder" />
                <span>{entry.name}</span>
                <Ic name="chevron-right" size={14} />
              </button>
            ))}
            {list?.entries.length === 0 && <p className="hint">No subfolders here.</p>}
            {list?.truncated && (
              <p className="hint">Some folders are hidden. Enter a path to use one.</p>
            )}
          </div>
        </div>
      )}
      <div className="dialog-actions">
        <Button variant="ghost" onClick={() => setManual(!manual)}>
          {manual ? "Browse folders" : "Enter path"}
        </Button>
        <Button onClick={onCancel}>Cancel</Button>
        <Button
          variant="primary"
          disabled={!selection}
          onClick={() => selection && onChoose(selection)}
        >
          Use folder
        </Button>
      </div>
    </Dialog>
  );
}

/* ------------------------------------------------------------------ */
/* Earlier chats picker                                               */
/* ------------------------------------------------------------------ */

function ChooseChatsDialog({
  chats,
  onClose,
  onAdd,
}: {
  chats: ProjectChat[];
  onClose: () => void;
  onAdd: (ids: string[]) => void;
}) {
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const all = chats.length > 0 && selected.size === chats.length;

  function toggle(id: string, on: boolean) {
    setSelected((current) => {
      const next = new Set(current);
      if (on) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  }

  function toggleAll() {
    setSelected(all ? new Set() : new Set(chats.map((chat) => chat.session_id)));
  }

  return (
    <Modal
      title="Choose chats"
      size="lg"
      className="pj-choose-chats"
      onClose={onClose}
      footer={
        <>
          <span className="pj-chosen-count">{selected.size + " selected"}</span>
          <span className="sp" />
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            disabled={selected.size === 0}
            onClick={() => onAdd(Array.from(selected))}
          >
            {"Add " + selected.size + (selected.size === 1 ? " chat" : " chats")}
          </Button>
        </>
      }
    >
      <div className="pj-chat-tools">
        <Button size="sm" variant="ghost" onClick={toggleAll}>
          {all ? "Clear all" : "Select all"}
        </Button>
      </div>
      <div className="pj-chat-list">
        {chats.map((chat) => {
          const title = chat.title || "Untitled chat";
          const when = chatTimeLabel(chat.updated_at || chat.created_at);
          const meta = [chat.agent || "", when].filter(Boolean).join(" · ");
          return (
            <label key={chat.session_id} className="pj-chat-row">
              <Checkbox
                checked={selected.has(chat.session_id)}
                aria-label={title}
                onChange={(on) => toggle(chat.session_id, on)}
              />
              <span className="pj-chat-text">
                <span className="pj-chat-title">{title}</span>
                {meta ? <span className="pj-chat-meta">{meta}</span> : null}
              </span>
            </label>
          );
        })}
      </div>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* New project dialog                                                 */
/* ------------------------------------------------------------------ */

export interface NewProjectDialogProps {
  open: boolean;
  initialMode?: "create" | "link";
  onClose: () => void;
  onCreated: (project: Project) => void;
}

export function NewProjectDialog({
  open,
  initialMode = "create",
  onClose,
  onCreated,
}: NewProjectDialogProps) {
  const [mode, setMode] = useState<"create" | "link">(initialMode);
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [icon, setIcon] = useState("folder");
  const [color, setColor] = useState<ProjectColor>("gray");
  const [parentFolder, setParentFolder] = useState<string | null>(null);
  const [folder, setFolder] = useState("");
  const [description, setDescription] = useState("");
  const [instructions, setInstructions] = useState("");
  const [agents, setAgents] = useState<Agent[]>([]);
  const [lead, setLead] = useState("");
  const [members, setMembers] = useState<string[]>([]);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [info, setInfo] = useState<FolderInfo | null>(null);
  const [candidates, setCandidates] = useState<ProjectChat[]>([]);
  const [chosenIds, setChosenIds] = useState<string[]>([]);
  const [useFolderInstructions, setUseFolderInstructions] = useState(true);
  const [choosingChats, setChoosingChats] = useState(false);
  const [iconOpen, setIconOpen] = useState(false);
  const [picking, setPicking] = useState<"create" | "link" | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const iconBtnRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    setMode(initialMode);
    setName("");
    setNameTouched(false);
    setIcon("folder");
    setColor("gray");
    setParentFolder(null);
    setFolder("");
    setDescription("");
    setInstructions("");
    setLead("");
    setMembers([]);
    setAdvancedOpen(false);
    setInfo(null);
    setCandidates([]);
    setChosenIds([]);
    setUseFolderInstructions(true);
    setChoosingChats(false);
    setIconOpen(false);
    setPicking(null);
    setBusy(false);
    setError("");
  }, [open, initialMode]);

  useEffect(() => {
    if (!open) {
      return undefined;
    }
    let alive = true;
    listAgents()
      .then((page) => {
        if (!alive) {
          return;
        }
        const list = (page && Array.isArray(page.agents) ? page.agents : []).filter(
          (agent) => agent.kind !== "team"
        );
        setAgents(list);
        setLead(
          (current) =>
            current ||
            (list.find((agent) => agent.default) || list[0])?.name ||
            ""
        );
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [open]);

  useEffect(() => {
    if (!open || mode !== "link") {
      return undefined;
    }
    const target = folder.trim();
    if (!target) {
      setInfo(null);
      setCandidates([]);
      return undefined;
    }
    let alive = true;
    getFolderInfo(target)
      .then((value) => {
        if (alive) setInfo(value || null);
      })
      .catch(() => {
        if (alive) setInfo(null);
      });
    listFolderCandidates(target)
      .then((list) => {
        if (alive) setCandidates(Array.isArray(list) ? list : []);
      })
      .catch(() => {
        if (alive) setCandidates([]);
      });
    return () => {
      alive = false;
    };
  }, [open, mode, folder]);

  if (!open) {
    return null;
  }

  const createLocation = parentFolder
    ? joinFolder(parentFolder, name)
    : "~/Lana Projects/" + slugProject(name);
  const takenBy = info && info.taken_by ? info.taken_by : "";
  const memberOptions = agents.filter((agent) => agent.name !== lead);

  function changeFolder(next: string) {
    setFolder(next);
    setInfo(null);
    setError("");
    if (!nameTouched) {
      setName(folderName(next));
    }
  }

  function changeMode(next: string) {
    setMode(next === "link" ? "link" : "create");
    setError("");
    setIconOpen(false);
  }

  function toggleMember(agentName: string, on: boolean) {
    setMembers((current) =>
      on
        ? current.includes(agentName)
          ? current
          : current.concat([agentName])
        : current.filter((item) => item !== agentName)
    );
  }

  async function submit() {
    if (busy) {
      return;
    }
    const trimmedName = name.trim();
    if (!trimmedName) {
      return;
    }
    if (mode === "link") {
      if (!folder.trim() || takenBy) {
        return;
      }
    }
    setBusy(true);
    setError("");
    const chosenLead =
      lead || (agents.find((agent) => agent.default) || agents[0])?.name || "";
    try {
      let payload: CreateProjectInput;
      if (mode === "create") {
        payload = {
          mode: "create",
          name: trimmedName,
          icon,
          color,
        };
        if (parentFolder) {
          payload.folder = joinFolder(parentFolder, trimmedName);
        }
        if (chosenLead) {
          payload.lead = chosenLead;
        }
        if (description.trim()) {
          payload.description = description.trim();
        }
        if (members.length > 0) {
          payload.members = members;
        }
        if (instructions.trim()) {
          payload.instructions = { source: "lana", text: instructions.trim() };
        }
      } else {
        payload = {
          mode: "link",
          name: trimmedName,
          folder: folder.trim(),
          icon,
          color,
          sessions: chosenIds,
          instructions: useFolderInstructions
            ? { source: "folder" }
            : { source: "lana", text: "" },
        };
        if (chosenLead) {
          payload.lead = chosenLead;
        }
        if (description.trim()) {
          payload.description = description.trim();
        }
        if (members.length > 0) {
          payload.members = members;
        }
      }
      const created = await createProject(payload);
      onCreated(created);
      onClose();
    } catch (failure) {
      setError(friendlyProjectError(failure));
      setBusy(false);
    }
  }

  const nameField = (
    <Field
      label="Project name"
      hint={mode === "link" && folder.trim() ? "from the folder name" : undefined}
    >
      <div className="pj-name-input">
        <button
          ref={iconBtnRef}
          type="button"
          className="pj-name-icon"
          aria-label="Change icon and color"
          aria-haspopup="dialog"
          aria-expanded={iconOpen}
          onClick={() => setIconOpen((value) => !value)}
        >
          <ProjectIcon icon={icon} color={color} size={26} />
          <Ic name="chevron-down" size={12} />
        </button>
        <Input
          className="pj-name-input-field"
          value={name}
          maxLength={80}
          placeholder="Postmen"
          autoComplete="off"
          data-autofocus={mode === "create" ? true : undefined}
          onChange={(event) => {
            setName(event.target.value);
            setNameTouched(true);
            setError("");
          }}
        />
      </div>
    </Field>
  );

  const iconPopover = (
    <Popover
      anchorRef={iconBtnRef}
      open={iconOpen}
      onClose={() => setIconOpen(false)}
      align="start"
      role="dialog"
      className="pj-icon-color-pop"
      width={288}
    >
      <IconColorPopover
        icon={icon}
        color={color}
        onChange={(next) => {
          setIcon(next.icon);
          setColor(next.color);
        }}
      />
    </Popover>
  );

  const leadField = (
    <Field label="Lead agent">
      <Select
        value={lead}
        placeholder={agents.length ? "Choose an agent" : "Loading agents…"}
        options={agents.map((agent) => ({
          value: agent.name,
          label: displayLabel(agent),
          icon: agentOptionIcon(agent.name),
        }))}
        disabled={busy || agents.length === 0}
        onChange={(value) => {
          setLead(value);
          setMembers((current) => current.filter((item) => item !== value));
          setError("");
        }}
      />
    </Field>
  );

  const advancedBlock = (
    <div className="pj-advanced">
      <button
        type="button"
        className="pj-advanced-toggle"
        aria-expanded={advancedOpen}
        onClick={() => setAdvancedOpen((value) => !value)}
      >
        <Ic name={advancedOpen ? "chevron-down" : "chevron-right"} size={14} />
        Advanced options
      </button>
      {advancedOpen ? (
        <div className="pj-advanced-body">
          <Field label="Description" hint="A short note shown on the project card.">
            <Input
              value={description}
              maxLength={200}
              placeholder="Optional"
              onChange={(event) => setDescription(event.target.value)}
            />
          </Field>
          {memberOptions.length > 0 ? (
            <div className="field">
              <span className="label">More agents</span>
              <div className="pj-chip-row" role="group" aria-label="More agents">
                {memberOptions.map((agent) => {
                  const on = members.includes(agent.name);
                  return (
                    <button
                      key={agent.name}
                      type="button"
                      className={"pj-agent-chip" + (on ? " on" : "")}
                      aria-pressed={on}
                      onClick={() => toggleMember(agent.name, !on)}
                    >
                      <AgentAvatar
                        name={agent.name}
                        color={gr8rColor(agent.color)}
                        size="sm"
                      />
                      <span>{displayLabel(agent)}</span>
                      {on ? <Ic name="check" size={12} /> : null}
                    </button>
                  );
                })}
              </div>
            </div>
          ) : null}
          {mode === "create" ? (
            <Field
              label="Instructions"
              hint="Written in Lana. Left empty, the project reads instructions from its folder."
            >
              <Textarea
                value={instructions}
                rows={4}
                placeholder="Optional"
                onChange={(event) => setInstructions(event.target.value)}
              />
            </Field>
          ) : null}
        </div>
      ) : null}
    </div>
  );

  const foundBox: ReactNode = info ? (
    <div className="pj-found-box">
      <div className="pj-found-title">Found in this folder</div>
      {takenBy ? (
        <p className="pj-found-error" role="alert">
          {"Already linked to " + takenBy}
        </p>
      ) : null}
      {!info.exists ? (
        <p className="pj-found-empty">This folder doesn't exist yet.</p>
      ) : (
        <>
          {info.git ? (
            <div className="pj-found-row">
              <Ic name="git-branch" size={14} />
              <span className="pj-found-name">.git</span>
              {info.branch ? <span className="pj-found-meta">{"· " + info.branch}</span> : null}
            </div>
          ) : null}
          {info.agents_md ? (
            <div className="pj-found-row">
              <Ic name="file-text" size={14} />
              <span className="pj-found-name">AGENTS.md</span>
            </div>
          ) : null}
          {info.project_md ? (
            <div className="pj-found-row">
              <Ic name="file-text" size={14} />
              <span className="pj-found-name">PROJECT.md</span>
            </div>
          ) : null}
          {info.claude_md ? (
            <div className="pj-found-row">
              <Ic name="file-text" size={14} />
              <span className="pj-found-name">CLAUDE.md</span>
            </div>
          ) : null}
          {info.agents_md || info.project_md || info.claude_md ? (
            <label className="pj-found-toggle">
              <span>Use as instructions</span>
              <Toggle
                checked={useFolderInstructions}
                aria-label="Use as instructions"
                onChange={setUseFolderInstructions}
              />
            </label>
          ) : null}
          <p className="pj-lock-line">
            <Ic name="lock" size={13} />
            <span>
              Linking doesn't change this folder. Lana keeps its own data in ~/.lana/projects.
            </span>
          </p>
        </>
      )}
    </div>
  ) : null;

  const candidatesRow: ReactNode =
    candidates.length > 0 ? (
      <div className="pj-candidates">
        <p>
          {candidates.length +
            " earlier chats worked in this folder · None are added unless you pick them."}
        </p>
        {chosenIds.length > 0 ? (
          <span className="pj-chosen">{chosenIds.length + " chosen"}</span>
        ) : null}
        <Button size="sm" onClick={() => setChoosingChats(true)}>
          Choose chats…
        </Button>
      </div>
    ) : null;

  const canSubmit =
    !busy &&
    name.trim() !== "" &&
    (mode === "create" || (folder.trim() !== "" && !takenBy));

  return (
    <>
      <Modal
        title="New project"
        className="pj-dialog"
        dismissible={!busy}
        onClose={onClose}
        footer={
          <>
            {mode === "create" ? (
              <span className="pj-foot-note">Only the name is required.</span>
            ) : null}
            <span className="sp" />
            <Button disabled={busy} onClick={onClose}>
              Cancel
            </Button>
            <Button
              variant="primary"
              disabled={!canSubmit}
              onClick={() => void submit()}
            >
              {busy
                ? mode === "create"
                  ? "Creating…"
                  : "Linking…"
                : mode === "create"
                  ? "Create project"
                  : "Link project"}
            </Button>
          </>
        }
      >
        <Seg
          className="pj-mode-seg"
          aria-label="Project mode"
          options={[
            { value: "create", label: "Create new" },
            { value: "link", label: "Use existing folder" },
          ]}
          value={mode}
          onChange={changeMode}
        />

        {mode === "create" ? (
          <>
            {nameField}
            <div className="pj-location-row">
              <span className="pj-location-label">Location</span>
              <div className="pj-location">
                <Ic name="folder" size={14} />
                <span className="pj-location-path">{createLocation}</span>
                <Button size="sm" variant="ghost" onClick={() => setPicking("create")}>
                  Change
                </Button>
              </div>
            </div>
          </>
        ) : (
          <>
            <Field label="Folder">
              <div className="pj-folder-row">
                <Input
                  value={folder}
                  placeholder="~/Documents/My project"
                  autoComplete="off"
                  spellCheck={false}
                  data-autofocus
                  onChange={(event) => changeFolder(event.target.value)}
                />
                <Button variant="secondary" onClick={() => setPicking("link")}>
                  Browse…
                </Button>
              </div>
            </Field>
            {foundBox}
            {nameField}
            {candidatesRow}
          </>
        )}

        {leadField}
        {advancedBlock}

        {error ? (
          <p className="pj-error" role="alert">
            {error}
          </p>
        ) : null}
      </Modal>

      {iconPopover}

      {picking ? (
        createPortal(
          <FolderPicker
            current={picking === "create" ? parentFolder || "~" : folder}
            onCancel={() => setPicking(null)}
            onChoose={(path) => {
              if (picking === "create") {
                setParentFolder(path);
              } else {
                changeFolder(path);
              }
              setPicking(null);
            }}
          />,
          document.body
        )
      ) : null}

      {choosingChats ? (
        <ChooseChatsDialog
          chats={candidates}
          onClose={() => setChoosingChats(false)}
          onAdd={(ids) => {
            setChosenIds(ids);
            setChoosingChats(false);
          }}
        />
      ) : null}
    </>
  );
}
