import { useEffect, useMemo, useRef, useState } from "react";
import { Ic } from "../ui/icons";
import { errorMessage } from "../api/client";
import { roomSegments, sendToRoom } from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { listProjectChats, listProjectGroups } from "../api/projects";
import type { Project, ProjectChat, ProjectGroup } from "../api/projects";
import { ProjectIcon } from "./project-icon";
import { RoomView } from "./room-timeline";
import { agentLabel } from "./agent-label";
import { AgentAvatar, AgentAvatarStack } from "./agent-avatar";
import { ChatWithMenu } from "./chat-with-menu";
import { gr8rColor, useRooms } from "./presence";
import { useProjectSessionTasks } from "./project-tasks";
import "../styles/pages/project-panel.css";
import "../styles/pages/project-chat.css";

/* Spec 94 REQ-PJ-026: the project chat view: the project's chats on the left,
   the agent's room timeline (only this project's topics) on the right. */

export interface ProjectChatViewProps {
  project: Project;
  agent: string;
  sessionId?: string;
}

type RailBucket = "needs" | "working" | "recent";
type RailChip = "needs" | "working" | "waiting" | "failed";

interface RailRow {
  key: string;
  href: string;
  selected: boolean;
  isGroup: boolean;
  agent: string;
  members: string[];
  title: string;
  subtitle: string;
  chip: RailChip | null;
  updatedAt: number;
  device?: string;
}

function chipForStatus(status: string): RailChip | null {
  switch (status) {
    case "waiting_input":
      return "needs";
    case "running":
      return "working";
    case "waiting_approval":
      return "waiting";
    case "failed":
      return "failed";
    default:
      return null;
  }
}

function chipLabel(chip: RailChip): string {
  switch (chip) {
    case "needs":
      return "Needs you";
    case "working":
      return "Working";
    case "waiting":
      return "Waiting";
    case "failed":
      return "Failed";
  }
}

function groupBucket(name: string, byName: Record<string, RoomRow>): RailBucket {
  const state = byName[name]?.presence?.state || "";
  if (state === "waiting" || state === "problem") {
    return "needs";
  }
  if (state === "working") {
    return "working";
  }
  return "recent";
}

function groupChip(name: string, byName: Record<string, RoomRow>): RailChip | null {
  const state = byName[name]?.presence?.state || "";
  if (state === "waiting") {
    return "needs";
  }
  if (state === "working") {
    return "working";
  }
  if (state === "problem") {
    return "failed";
  }
  return null;
}

function groupMembersOf(entry: ProjectGroup | null | undefined): string[] {
  if (!entry) {
    return [];
  }
  return Array.from(
    new Set([entry.lead, ...(entry.members || [])].filter(Boolean))
  );
}

function groupNameOf(
  entry: ProjectGroup | null | undefined,
  fallback: string
): string {
  return (
    ((entry && entry.display_name) || "").trim() ||
    (entry && entry.name) ||
    fallback
  );
}

function tabHref(project: Project, tab: string): string {
  return "#/projects/" + encodeURIComponent(project.id) + "/" + tab;
}

function chatHref(projectId: string, chat: ProjectChat): string {
  return (
    "#/projects/" +
    encodeURIComponent(projectId) +
    "/chats/" +
    encodeURIComponent(chat.agent) +
    "?session=" +
    encodeURIComponent(chat.session_id)
  );
}

function RailRowLink({ row }: { row: RailRow }) {
  return (
    <a
      className={
        "pcv-chat" +
        (row.isGroup ? " pcv-groupchat" : "") +
        (row.selected ? " is-on" : "")
      }
      aria-current={row.selected ? "page" : undefined}
      href={row.href}
    >
      {row.isGroup ? (
        <span className="pcv-group-avs">
          {row.members.length > 0 ? (
            <AgentAvatarStack
              size="sm"
              max={3}
              items={row.members.map((member) => ({ name: member }))}
              device={row.device}
            />
          ) : null}
        </span>
      ) : (
        <AgentAvatar name={row.agent} size="22" className="pcv-chat-av" device={row.device} />
      )}
      <span className="pcv-chat-main">
        <span className="pcv-chat-title">{row.title}</span>
        <span className="pcv-chat-agent">{row.subtitle}</span>
      </span>
      {row.chip ? (
        <span className={"pcv-chip " + row.chip}>
          {row.chip === "waiting" ? (
            <Ic name="clock" size={11} />
          ) : row.chip === "failed" ? (
            <Ic name="x" size={11} />
          ) : (
            <span className="pcv-chip-dot" />
          )}
          {chipLabel(row.chip)}
        </span>
      ) : null}
    </a>
  );
}

export function ProjectChatView({ project, agent, sessionId }: ProjectChatViewProps) {
  const { byName } = useRooms();
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [projectGroups, setProjectGroups] = useState<ProjectGroup[]>([]);
  const live = byName[agent];

  /* Load again when the room moves, so a chat started here is listed. */
  useEffect(() => {
    let alive = true;
    void listProjectChats(project.id)
      .then((list) => {
        if (alive) {
          setChats(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [
    project.id,
    live?.last_active_at,
    live?.presence?.state,
    live?.presence?.since,
    live?.presence?.session_id,
  ]);

  useEffect(() => {
    let alive = true;
    void listProjectGroups(project.id)
      .then((list) => {
        if (alive) {
          setProjectGroups(Array.isArray(list) ? list : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [project.id]);

  const sessionFooter = useProjectSessionTasks(project);

  /* A link without a chat opens the agent's newest one, the row the rail
     marks. */
  const newestChat = chats
    .filter((chat) => chat.agent === agent)
    .reduce<ProjectChat | undefined>(
      (best, chat) => (!best || chat.updated_at > best.updated_at ? chat : best),
      undefined
    )?.session_id;

  /* The room row gives the timeline its color, title and presence; a room that
     has not loaded yet still renders a usable shell. */
  const fallbackRoom = useMemo<RoomRow>(
    () => ({
      name: agent,
      kind: "agent",
      title: "",
      color: "gray",
      members: [],
      lead: "",
      presence: { state: "offline", label: "", since: 0, session_id: "" },
      last_message: null,
      unread: 0,
      turns_7d: 0,
      last_active_at: 0,
    }),
    [agent]
  );

  const groupByName = useMemo(() => {
    const map: Record<string, ProjectGroup> = {};
    for (const entry of projectGroups) {
      if (entry && entry.name) {
        map[entry.name] = entry;
      }
    }
    return map;
  }, [projectGroups]);

  // Newly created groups may open before the room stream has refreshed.
  const group = groupByName[agent];
  const room: RoomRow = byName[agent] || (group ? {
    ...fallbackRoom,
    kind: "team",
    mode: "group",
    display_name: group.display_name,
    lead: group.lead,
    members: group.members.filter((name) => name !== group.lead),
  } : fallbackRoom);

  const groupNames = useMemo(() => {
    const names = new Set<string>(project.groups || []);
    for (const entry of projectGroups) {
      if (entry && entry.name) {
        names.add(entry.name);
      }
    }
    return names;
  }, [project.groups, projectGroups]);

  const roster = new Set([project.lead, ...project.members]);
  const missing = groupNames.has(agent)
    ? groupMembersOf(group).filter((name) => !roster.has(name))
    : roster.has(agent) ? [] : [agent];
  let readOnlyReason: string | undefined;
  if (project.archived_at) {
    readOnlyReason = "This project is archived. Restore it to send messages.";
  } else if (project.folder_info?.exists === false) {
    readOnlyReason = "Project folder not found. Relink the folder to send messages.";
  } else if (missing.length) {
    readOnlyReason = "This chat is read-only. Add " + missing.join(", ") + " to the project to continue.";
  }

  const groups = useMemo(() => {
    const buckets: Record<RailBucket, RailRow[]> = {
      needs: [],
      working: [],
      recent: [],
    };
    const recentChats: RailRow[] = [];
    const shownGroups = new Set<string>();
    const latest = new Map<string, ProjectChat>();
    for (const chat of chats) {
      const previous = latest.get(chat.agent);
      if (!previous || chat.updated_at > previous.updated_at) latest.set(chat.agent, chat);
    }
    for (const chat of chats) {
      const entry = groupByName[chat.agent] || null;
      const isGroup = Boolean(entry) || groupNames.has(chat.agent);
      if (isGroup) {
        shownGroups.add(chat.agent);
      }
      const presence = byName[chat.agent]?.presence;
      const newest = latest.get(chat.agent) === chat;
      const live = presence?.session_id ? presence.session_id === chat.session_id : newest;
      /* A turn that waits for an approval still has the status "running". */
      const waitsForOwner =
        presence?.state === "waiting" && presence.session_id === chat.session_id;
      const effectiveStatus = waitsForOwner
        ? "waiting_input"
        : isGroup && live && presence?.state === "working" && chat.status !== "waiting_input"
          ? "running"
          : chat.status;
      const bucket: RailBucket =
        effectiveStatus === "waiting_input"
          ? "needs"
          : effectiveStatus === "running"
            ? "working"
            : "recent";
      const name = isGroup
        ? groupNameOf(entry, agentLabel(chat.agent, byName))
        : agentLabel(chat.agent, byName);
      const selected = sessionId
        ? chat.session_id === sessionId
        : agent === chat.agent && newest;
      const row: RailRow = {
        key: chat.session_id,
        href: chatHref(project.id, chat),
        selected,
        isGroup,
        agent: chat.agent,
        members: isGroup ? groupMembersOf(entry) : [],
        title: (chat.title || "").trim() || (isGroup ? name : "Untitled chat"),
        subtitle: isGroup && !(chat.title || "").trim() ? "Group chat" : name,
        chip: chipForStatus(effectiveStatus),
        updatedAt: chat.updated_at,
        ...(project.device ? { device: project.device } : {}),
      };
      if (bucket === "recent") {
        recentChats.push(row);
      } else {
        buckets[bucket].push(row);
      }
    }
    recentChats.sort((a, b) => b.updatedAt - a.updatedAt);
    buckets.recent.push(...recentChats);
    for (const entry of projectGroups) {
      if (!entry || shownGroups.has(entry.name)) {
        continue;
      }
      const bucket = groupBucket(entry.name, byName);
      const name = groupNameOf(entry, entry.name);
      buckets[bucket].push({
        key: "group-" + entry.name,
        href:
          "#/projects/" +
          encodeURIComponent(project.id) +
          "/chats/" +
          encodeURIComponent(entry.name),
        selected: agent === entry.name,
        isGroup: true,
        agent: entry.name,
        members: groupMembersOf(entry),
        title: name,
        subtitle: "Group chat",
        chip: groupChip(entry.name, byName),
        updatedAt: 0,
        ...(project.device ? { device: project.device } : {}),
      });
    }
    return [
      {
        key: "needs" as const,
        label: "Needs you",
        count: buckets.needs.length,
        showCount: true,
        rows: buckets.needs,
      },
      {
        key: "working" as const,
        label: "Working",
        count: buckets.working.length,
        showCount: true,
        rows: buckets.working,
      },
      {
        key: "recent" as const,
        label: "Recent",
        count: buckets.recent.length,
        showCount: false,
        rows: buckets.recent,
      },
    ];
  }, [
    chats,
    projectGroups,
    groupByName,
    groupNames,
    byName,
    sessionId,
    agent,
    project.id,
    project.device,
  ]);

  return (
    <div className="pcv">
      <aside className="pcv-rail" aria-label="Project chats">
        <div className="pcv-rail-head">
          <a
            className="pcv-back-btn"
            href={"#/projects/" + encodeURIComponent(project.id)}
            aria-label="Back to project page"
          >
            <Ic name="chevron-left" size={15} />
          </a>
          <ProjectIcon icon={project.icon} color={project.color} size={22} />
          <span className="pcv-project-name" title={project.name}>
            {project.name}
          </span>
          <a
            className="pcv-new"
            href={"#/projects/" + encodeURIComponent(project.id) + "/chats?new=1"}
            aria-label="New chat"
            data-tip="New chat"
          >
            <Ic name="plus" size={15} />
          </a>
        </div>
        <nav className="pcv-tabs" aria-label="Project tabs">
          {(
            [
              ["chats", "Chats"],
              ["tasks", "Tasks"],
              ["files", "Files"],
              ["instructions", "Instructions"],
              ["agents", "Agents"],
            ] as const
          ).map(([key, label]) => (
            <a
              key={key}
              className={"pcv-tab" + (key === "chats" ? " is-on" : "")}
              href={tabHref(project, key)}
            >
              {label}
            </a>
          ))}
        </nav>
        <div className="pcv-chats">
          {groups.map((group) =>
            group.rows.length === 0 ? null : (
              <div className="pcv-group" key={group.key}>
                <div className={"pcv-group-title " + group.key}>
                  <span className="pcv-group-label">{group.label}</span>
                  {group.showCount ? (
                    <span className="pcv-group-count">{group.count}</span>
                  ) : null}
                </div>
                {group.rows.map((row) => (
                  <RailRowLink key={row.key} row={row} />
                ))}
              </div>
            )
          )}
        </div>
      </aside>
      <section className="pcv-main">
        <a
          className="pcv-back"
          href={"#/projects/" + encodeURIComponent(project.id)}
          aria-label="Back to project"
        >
          <Ic name="chevron-left" size={18} />
        </a>
        <RoomView
          key={project.id + ":" + agent}
          room={room}
          project={project.id}
          focusSession={sessionId || newestChat}
          readOnlyReason={readOnlyReason}
          sessionFooter={sessionFooter}
        />
      </section>
    </div>
  );
}

/* Spec 94 REQ-PJ-023: the standalone composer of an empty project. The first
   message creates the chat in this project. */

export interface ProjectComposerProps {
  project: Project;
  agent: string;
  onSent: (sessionId: string) => void;
  placeholder?: string;
  onPickAgent?: (name: string) => void;
  onPickGroup?: (name: string) => void;
  onNewGroup?: () => void;
  onAddAgent?: () => void;
}

export function ProjectComposer({
  project,
  agent,
  onSent,
  placeholder,
  onPickAgent,
  onPickGroup,
  onNewGroup,
  onAddAgent,
}: ProjectComposerProps) {
  const { byName } = useRooms();
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [chatWithOpen, setChatWithOpen] = useState(false);
  const chatChipRef = useRef<HTMLSpanElement>(null);

  async function send() {
    const text = draft.trim();
    if (!text || sending) {
      return;
    }
    setSending(true);
    setError("");
    try {
      const result = await sendToRoom(agent, {
        text,
        new_topic: true,
        project: project.id,
      });
      setDraft("");
      let id = result.session_id;
      if (!id) {
        const page = await roomSegments(agent, {
          project: project.id,
          limit: 1,
        });
        const list = page.segments || [];
        const last = list.length > 0 ? list[list.length - 1] : null;
        id = last ? last.session_id : "";
      }
      if (id) {
        onSent(id);
      }
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSending(false);
    }
  }

  const label = agentLabel(agent, byName);
  const row = byName[agent];
  return (
    <div className="pj-composer">
      <div className="cx is-compact">
        <div className="cx-shell">
          <div className="cbox cx-field">
            <div className="cx-field-row">
              <textarea
                rows={2}
                aria-label={"Message " + label + " in " + project.name}
                placeholder={
                  placeholder || "Write a message…"
                }
                value={draft}
                disabled={sending}
                onChange={(event) => setDraft(event.target.value)}
                onKeyDown={(event) => {
                  if (
                    event.key === "Enter" &&
                    !event.shiftKey &&
                    !event.nativeEvent.isComposing
                  ) {
                    event.preventDefault();
                    void send();
                  }
                }}
              />
            </div>
          </div>
          <div className="room-composer-bar cx-bar">
            <span className="gc-chat-chip-wrap" ref={chatChipRef}>
              <button
                type="button"
                className="gc-chat-chip"
                aria-label="Agent of this chat"
                aria-haspopup="menu"
                aria-expanded={chatWithOpen}
                data-tip="Answers this chat"
                onClick={() => setChatWithOpen((value) => !value)}
              >
                <AgentAvatar
                  name={agent}
                  color={row ? gr8rColor(row.color) : undefined}
                  size="sm"
                  device={project.device}
                  className="pj-agent-av"
                  aria-hidden="true"
                />
                <span className="gc-to-name">{label}</span>
                <Ic name="chevron-down" size={12} />
              </button>
              <ChatWithMenu
                project={project}
                current={agent}
                open={chatWithOpen}
                onClose={() => setChatWithOpen(false)}
                anchorRef={chatChipRef}
                onPick={(pick) => {
                  if (pick.kind === "agent") {
                    onPickAgent?.(pick.name);
                  } else {
                    onPickGroup?.(pick.name);
                  }
                }}
                onNewGroup={() => {
                  setChatWithOpen(false);
                  onNewGroup?.();
                }}
                onAddAgent={() => {
                  setChatWithOpen(false);
                  onAddAgent?.();
                }}
              />
            </span>
            <span className="room-composer-spacer"></span>
            <span className="cx-send">
              <button
                type="button"
                className="cx-send-btn"
                aria-label="Send message"
                title="Send message"
                disabled={sending || !draft.trim()}
                onClick={() => void send()}
              >
                <Ic name="arrow-up" size={19} />
              </button>
            </span>
          </div>
        </div>
      </div>
      {error ? (
        <p className="pj-composer-error" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
