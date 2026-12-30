import { useEffect, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, RefObject } from "react";
import { listAgents, type Agent } from "../api/agents";
import {
  listProjectGroups,
  type Project,
  type ProjectGroup,
} from "../api/projects";
import { agentCssColor } from "../lib/pixel-avatar";
import { Badge, cn, MenuItem, MenuSeparator, Popover } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import { MemberStack, projectAgentNames } from "./project-groups";
import "../styles/pages/project-groups.css";

/* Spec 94 wave 2: the "Chat with" picker (REQ-PJ-050). The project New chat
   split button opens it, and the composer's agent/To chip shares it. It lists
   the project's agents, its group chats, and the two create actions. */

export type ChatWithPick = { kind: "agent" | "group"; name: string };

export interface ChatWithMenuProps {
  project: Project;
  /* The agent or group name to check in the list. */
  current?: string | null;
  onPick: (pick: ChatWithPick) => void;
  onNewGroup: () => void;
  onAddAgent: () => void;
  /* Whether the menu is open, and the element it anchors to (the menu is a
     portal placed below the anchor; it closes on Escape, an outside click,
     or after an item is picked). */
  open: boolean;
  onClose: () => void;
  anchorRef: RefObject<HTMLElement | null>;
  align?: "start" | "end";
}

function agentLabel(info: Agent | undefined, name: string): string {
  return (info?.display_name || "").trim() || name;
}

export function ChatWithMenu({
  project,
  current,
  onPick,
  onNewGroup,
  onAddAgent,
  open,
  onClose,
  anchorRef,
  align = "start",
}: ChatWithMenuProps) {
  const [agents, setAgents] = useState<Agent[] | null>(null);
  const [groupState, setGroupState] = useState<{
    id: string;
    groups: ProjectGroup[];
  } | null>(null);

  useEffect(() => {
    if (!open) return undefined;
    let alive = true;
    listAgents()
      .then((result) => {
        if (alive) setAgents(result.agents || []);
      })
      .catch(() => {});
    listProjectGroups(project.id)
      .then((list) => {
        if (alive) setGroupState({ id: project.id, groups: list || [] });
      })
      .catch(() => {
        if (alive) setGroupState({ id: project.id, groups: [] });
      });
    return () => {
      alive = false;
    };
  }, [open, project.id]);

  const agentNames = projectAgentNames(project);
  const byName = new Map((agents ?? []).map((agent) => [agent.name, agent]));
  const groups = groupState && groupState.id === project.id ? groupState.groups : null;

  const pick = (value: ChatWithPick) => {
    onClose();
    onPick(value);
  };

  /* Enter and Space activate the focused row in tests and every browser. */
  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "Enter" && event.key !== " ") return;
    const target = event.target;
    if (target instanceof HTMLButtonElement && target.classList.contains("mi")) {
      event.preventDefault();
      target.click();
    }
  };

  return (
    <Popover
      anchorRef={anchorRef}
      align={align}
      open={open}
      onClose={onClose}
      role="menu"
      className="cwm"
    >
      <div className="cwm-body" onKeyDown={handleKeyDown}>
        <div className="mh">Chat with</div>
        {agentNames.map((name) => {
          const info = byName.get(name);
          const isLead = name === project.lead;
          const isCurrent = current === name;
          const label = agentLabel(info, name);
          const description = (info?.description || "").trim();
          const display = (info?.display_name || "").trim();
          const sub = description || (display && display !== name ? name : "");
          return (
            <button
              key={name}
              type="button"
              role="menuitem"
              className={cn("mi", "cwm-item", isCurrent && "is-current")}
              aria-current={isCurrent ? "true" : undefined}
              onClick={() => pick({ kind: "agent", name })}
            >
              <AgentAvatar
                name={name}
                color={agentCssColor(info?.color, "var(--violet)")}
                size="26"
                device=""
              />
              <span className="cwm-item-text">
                <span className="cwm-item-name">{label}</span>
                {isLead ? (
                  <span className="cwm-item-sub">
                    <Badge tone="accent">
                      <Ic name="crown" size={12} />
                      Lead
                    </Badge>
                  </span>
                ) : sub ? (
                  <span className="cwm-item-sub">
                    <span className="cwm-sub-text">{sub}</span>
                  </span>
                ) : null}
              </span>
              {isCurrent ? (
                <span className="ck" aria-hidden="true">
                  <Ic name="check" size={14} />
                </span>
              ) : null}
            </button>
          );
        })}
        <div className="mh">GROUPS</div>
        {groups === null ? null : groups.length === 0 ? (
          <p className="cwm-empty">No group chats yet.</p>
        ) : (
          groups.map((group) => {
            const label = (group.display_name || "").trim() || group.name;
            const isCurrent = current === group.name;
            const count = group.members.length;
            return (
              <button
                key={group.name}
                type="button"
                role="menuitem"
                className={cn("mi", "cwm-item", "cwm-group", isCurrent && "is-current")}
                aria-current={isCurrent ? "true" : undefined}
                onClick={() => pick({ kind: "group", name: group.name })}
              >
                <MemberStack members={group.members} max={3} device="" />
                <span className="cwm-item-text">
                  <span className="cwm-item-name">{label}</span>
                  <span className="cwm-item-sub">
                    <span className="cwm-sub-text">
                      {count + " agents · lead answers first"}
                    </span>
                  </span>
                </span>
                {isCurrent ? (
                  <span className="ck" aria-hidden="true">
                    <Ic name="check" size={14} />
                  </span>
                ) : null}
              </button>
            );
          })
        )}
        <MenuSeparator />
        <MenuItem
          icon="users"
          onClick={() => {
            onClose();
            onNewGroup();
          }}
        >
          New group chat…
        </MenuItem>
        <MenuItem
          icon="user-plus"
          onClick={() => {
            onClose();
            onAddAgent();
          }}
        >
          Add agent to project…
        </MenuItem>
      </div>
    </Popover>
  );
}
