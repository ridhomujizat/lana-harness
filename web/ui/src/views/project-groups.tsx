import { useEffect, useRef, useState } from "react";
import { listAgents, type Agent } from "../api/agents";
import { errorMessage } from "../api/client";
import {
  createProjectGroup,
  listProjectGroups,
  removeProjectGroup,
  type Project,
  type ProjectGroup,
} from "../api/projects";
import { agentCssColor } from "../lib/pixel-avatar";
import { Badge, Button, Checkbox, cn, Field, Input, Menu, MenuItem, Modal } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import "../styles/pages/project-groups.css";

/* Spec 94 wave 2: group chats inside a project. NewGroupDialog creates a
   project team; GroupList shows the groups on the Agents tab. */

function agentLabel(info: Agent | undefined, name: string): string {
  return (info?.display_name || "").trim() || name;
}

function agentColor(info: Agent | undefined): string {
  return agentCssColor(info?.color, "var(--violet)");
}

function groupLabel(group: ProjectGroup): string {
  return (group.display_name || "").trim() || group.name;
}

export function projectAgentNames(project: Project): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const name of [project.lead, ...(project.members || [])]) {
    if (!name || seen.has(name)) continue;
    seen.add(name);
    out.push(name);
  }
  return out;
}

export function groupChatHref(projectId: string, groupName: string): string {
  return (
    "#/projects/" +
    encodeURIComponent(projectId) +
    "/chats/" +
    encodeURIComponent(groupName)
  );
}

/* The overlapping 24 px member avatars shared by the picker and the list. */
export function MemberStack({
  members,
  max = 3,
  device,
}: {
  members: string[];
  max?: number;
  device?: string;
}) {
  const shown = members.slice(0, max);
  const extra = members.length - shown.length;
  return (
    <span className="cpg-avstack" aria-hidden="true">
      {shown.map((name) => (
        <AgentAvatar key={name} name={name} size="24" device={device} />
      ))}
      {extra > 0 ? (
        <span className="agent-avatar avatar-24 cpg-avstack-more">+{extra}</span>
      ) : null}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/* New group dialog                                                   */
/* ------------------------------------------------------------------ */

export interface NewGroupDialogProps {
  project: Project;
  open: boolean;
  onClose: () => void;
  onCreated: (group: ProjectGroup) => void;
}

export function NewGroupDialog({ project, open, onClose, onCreated }: NewGroupDialogProps) {
  if (!open) return null;
  return (
    <NewGroupDialogBody
      key={project.id}
      project={project}
      onClose={onClose}
      onCreated={onCreated}
    />
  );
}

function NewGroupDialogBody({
  project,
  onClose,
  onCreated,
}: Omit<NewGroupDialogProps, "open">) {
  const agentNames = projectAgentNames(project);
  const [name, setName] = useState(() => project.name + " team");
  const [selected, setSelected] = useState<string[]>(() =>
    project.lead ? [project.lead] : []
  );
  const [byName, setByName] = useState<Record<string, Agent>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    listAgents()
      .then((result) => {
        if (!alive) return;
        const map: Record<string, Agent> = {};
        for (const agent of result.agents || []) {
          map[agent.name] = agent;
        }
        setByName(map);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  const members = agentNames.filter((agent) => selected.includes(agent));

  const toggle = (agent: string, on: boolean) => {
    setSelected((current) =>
      on ? (current.includes(agent) ? current : [...current, agent]) : current.filter((item) => item !== agent)
    );
    setError("");
  };

  const canCreate = name.trim().length > 0 && members.length >= 2 && !busy;

  const submit = () => {
    const trimmed = name.trim();
    if (!trimmed || members.length < 2 || busy) return;
    setBusy(true);
    setError("");
    createProjectGroup(project.id, { display_name: trimmed, members })
      .then((result) => {
        setBusy(false);
        onCreated(result.group);
      })
      .catch((err) => {
        setBusy(false);
        setError(errorMessage(err));
      });
  };

  return (
    <Modal
      title="New group chat"
      onClose={() => {
        if (!busy) onClose();
      }}
      className="cpg-dialog"
      footer={
        <>
          <span className="cpg-foot-note">Starts when you send the first message.</span>
          <span className="sp" />
          <Button onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="primary" loading={busy} disabled={!canCreate} onClick={submit}>
            Create group
          </Button>
        </>
      }
    >
      <div className="cpg-dialog-body">
        <Field label="Name">
          <Input
            value={name}
            maxLength={80}
            data-autofocus
            onChange={(event) => {
              setName(event.target.value);
              setError("");
            }}
          />
        </Field>
        <div className="cpg-members">
          <div className="cpg-members-head">
            <span className="cpg-label">Members</span>
            <span className="cpg-count">{members.length} selected</span>
          </div>
          <ul className="cpg-member-list">
            {agentNames.map((agentName) => {
              const info = byName[agentName];
              const label = agentLabel(info, agentName);
              const isLead = agentName === project.lead;
              const checked = selected.includes(agentName);
              const description = (info?.description || "").trim();
              const display = (info?.display_name || "").trim();
              const sub =
                description || (display && display !== agentName ? agentName : "");
              return (
                <li key={agentName}>
                  <label className={cn("cpg-member-row", isLead && "is-lead")}>
                    <Checkbox
                      checked={checked}
                      aria-label={"Include " + label}
                      onChange={(on) => toggle(agentName, on)}
                    />
                    <AgentAvatar name={agentName} color={agentColor(info)} size="26" device="" />
                    <span className="cpg-member-text">
                      <span className="cpg-member-name">{label}</span>
                      {sub ? <span className="cpg-member-sub">{sub}</span> : null}
                    </span>
                    {isLead ? (
                      <Badge tone="accent">
                        <Ic name="crown" size={12} />
                        Lead
                      </Badge>
                    ) : null}
                  </label>
                </li>
              );
            })}
          </ul>
          {members.length < 2 ? (
            <p className="cpg-hint">Pick at least 2 agents.</p>
          ) : null}
        </div>
        <p className="cpg-note">
          <Ic name="info" size={14} />
          <span>
            Without an @mention everyone may answer, lead first. Agents hand over with
            @mentions.
          </span>
        </p>
        {error ? (
          <p className="cpg-error" role="alert">
            {error}
          </p>
        ) : null}
      </div>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Group list                                                         */
/* ------------------------------------------------------------------ */

export interface GroupListProps {
  project: Project;
  /* Called when Open is chosen; when omitted, the Open link itself navigates. */
  onOpen?: (group: ProjectGroup) => void;
  /* Called after a group is removed. */
  onChanged?: () => void;
}

interface GroupListState {
  id: string;
  groups: ProjectGroup[];
  status: "ready" | "error";
  error: string;
}

function GroupRow({
  project,
  group,
  onOpen,
  onRemove,
}: {
  project: Project;
  group: ProjectGroup;
  onOpen?: (group: ProjectGroup) => void;
  onRemove: (group: ProjectGroup) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const anchorRef = useRef<HTMLButtonElement | null>(null);
  const label = groupLabel(group);
  const count = group.members.length;
  const agentsLine = count === 1 ? "1 agent" : count + " agents";
  const chatsLine = group.chats === 1 ? "1 chat" : group.chats + " chats";
  return (
    <li className="cpg-group-row">
      <MemberStack members={group.members} device="" />
      <div className="cpg-group-main">
        <span className="cpg-group-name">{label}</span>
        <span className="cpg-group-sub">{agentsLine + " · " + chatsLine}</span>
      </div>
      <div className="cpg-group-actions">
        <Button
          as="a"
          size="sm"
          href={groupChatHref(project.id, group.name)}
          onClick={(event) => {
            if (onOpen) {
              event.preventDefault();
              onOpen(group);
            }
          }}
        >
          Open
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
          <Ic name="ellipsis" size={16} />
        </button>
        <Menu
          anchorRef={anchorRef}
          align="end"
          open={menuOpen}
          onClose={() => setMenuOpen(false)}
        >
          <MenuItem
            icon="trash-2"
            danger
            onClick={() => {
              setMenuOpen(false);
              onRemove(group);
            }}
          >
            Remove group
          </MenuItem>
        </Menu>
      </div>
    </li>
  );
}

export function GroupList({ project, onOpen, onChanged }: GroupListProps) {
  const [state, setState] = useState<GroupListState | null>(null);
  const [removeTarget, setRemoveTarget] = useState<ProjectGroup | null>(null);
  const [removing, setRemoving] = useState(false);
  const [removeError, setRemoveError] = useState("");

  useEffect(() => {
    let alive = true;
    listProjectGroups(project.id)
      .then((groups) => {
        if (!alive) return;
        setState({ id: project.id, groups: groups || [], status: "ready", error: "" });
      })
      .catch((err) => {
        if (!alive) return;
        setState({
          id: project.id,
          groups: [],
          status: "error",
          error: errorMessage(err),
        });
      });
    return () => {
      alive = false;
    };
  }, [project.id]);

  const current = state && state.id === project.id ? state : null;
  const groups = current ? current.groups : [];

  const openRemove = (group: ProjectGroup) => {
    setRemoveError("");
    setRemoveTarget(group);
  };

  const confirmRemove = () => {
    if (!removeTarget || removing) return;
    const target = removeTarget;
    setRemoving(true);
    setRemoveError("");
    removeProjectGroup(project.id, target.name)
      .then(() => {
        setRemoving(false);
        setRemoveTarget(null);
        setState((previous) => {
          if (!previous || previous.id !== project.id) return previous;
          return {
            ...previous,
            groups: previous.groups.filter((group) => group.name !== target.name),
          };
        });
        onChanged?.();
      })
      .catch((err) => {
        setRemoving(false);
        setRemoveError(errorMessage(err));
      });
  };

  return (
    <div className="cpg-group-list-wrap">
      {!current ? (
        <p className="cpg-empty">Loading…</p>
      ) : current.status === "error" ? (
        <p className="cpg-error" role="alert">
          {current.error}
        </p>
      ) : groups.length === 0 ? (
        <p className="cpg-empty">No group chats yet.</p>
      ) : (
        <ul className="cpg-group-list">
          {groups.map((group) => (
            <GroupRow
              key={group.name}
              project={project}
              group={group}
              onOpen={onOpen}
              onRemove={openRemove}
            />
          ))}
        </ul>
      )}
      {removeTarget ? (
        <Modal
          title={"Remove " + groupLabel(removeTarget) + "?"}
          onClose={() => {
            if (!removing) setRemoveTarget(null);
          }}
          className="cpg-confirm-dialog"
          footer={
            <>
              <Button
                onClick={() => {
                  if (!removing) setRemoveTarget(null);
                }}
                disabled={removing}
              >
                Cancel
              </Button>
              <Button variant="danger" loading={removing} disabled={removing} onClick={confirmRemove}>
                Remove
              </Button>
            </>
          }
        >
          <div className="cpg-confirm-body">
            <p className="cpg-dialog-note">Its chats stay in the project.</p>
            {removeError ? (
              <p className="cpg-error" role="alert">
                {removeError}
              </p>
            ) : null}
          </div>
        </Modal>
      ) : null}
    </div>
  );
}
