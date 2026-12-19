import { useEffect, useMemo, useState } from "react";
import { Ic } from "../ui/icons";
import { AttachButton } from "./attachments";
import { errorMessage } from "../api/client";
import { roomSegments, sendToRoom } from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { listProjectChats, listProjectGroups } from "../api/projects";
import type { Project, ProjectChat, ProjectGroup } from "../api/projects";
import { ProjectIcon } from "./project-icon";
import { RoomView } from "./room-timeline";
import { agentLabel } from "./agent-label";
import { AgentAvatarStack } from "./agent-avatar";
import { useRooms } from "./presence";
import "../styles/pages/project-panel.css";
import "../styles/pages/project-chat.css";

/* Spec 94 REQ-PJ-026: the project chat view: the project's chats on the left,
   the agent's room timeline (only this project's topics) on the right. */

export interface ProjectChatViewProps {
  project: Project;
  agent: string;
  sessionId?: string;
}

function isNeeds(status: string): boolean {
  return status === "waiting_input" || status === "waiting_approval";
}

function isWorking(status: string): boolean {
  return status === "running";
}

type RailBucket = "needs" | "working" | "recent";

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

function statusTone(status: string): string {
  if (isNeeds(status)) {
    return "amber";
  }
  if (isWorking(status)) {
    return "accent";
  }
  return "gray";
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

function groupAgentsLabel(count: number): string {
  return count + (count === 1 ? " agent" : " agents");
}

function groupChatsLabel(count: number): string {
  return count + (count === 1 ? " chat" : " chats");
}

function tabHref(project: Project, tab: string): string {
  return "#/projects/" + encodeURIComponent(project.id) + "/" + tab;
}

export function ProjectChatView({ project, agent, sessionId }: ProjectChatViewProps) {
  const { byName } = useRooms();
  const [chats, setChats] = useState<ProjectChat[]>([]);
  const [projectGroups, setProjectGroups] = useState<ProjectGroup[]>([]);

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
  }, [project.id]);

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
  const room = byName[agent] || fallbackRoom;

  const groupByName = useMemo(() => {
    const map: Record<string, ProjectGroup> = {};
    for (const entry of projectGroups) {
      if (entry && entry.name) {
        map[entry.name] = entry;
      }
    }
    return map;
  }, [projectGroups]);

  const groupNames = useMemo(() => {
    const names = new Set<string>(project.groups || []);
    for (const entry of projectGroups) {
      if (entry && entry.name) {
        names.add(entry.name);
      }
    }
    return names;
  }, [project.groups, projectGroups]);

  const groups = useMemo(() => {
    const buckets = [
      {
        key: "needs" as const,
        label: "Needs you",
        items: chats.filter((chat) => isNeeds(chat.status)),
      },
      {
        key: "working" as const,
        label: "Working",
        items: chats.filter((chat) => isWorking(chat.status)),
      },
      {
        key: "recent" as const,
        label: "Recent",
        items: chats.filter(
          (chat) => !isNeeds(chat.status) && !isWorking(chat.status)
        ),
      },
    ];
    const shownGroups = new Set<string>();
    for (const chat of chats) {
      if (groupNames.has(chat.agent)) {
        shownGroups.add(chat.agent);
      }
    }
    return buckets.map((bucket) => ({
      ...bucket,
      orphanGroups: projectGroups.filter(
        (entry) =>
          entry &&
          !shownGroups.has(entry.name) &&
          groupBucket(entry.name, byName) === bucket.key
      ),
    }));
  }, [chats, projectGroups, groupNames, byName]);

  function chatHref(chat: ProjectChat): string {
    return (
      "#/projects/" +
      encodeURIComponent(project.id) +
      "/chats/" +
      encodeURIComponent(chat.agent) +
      "?session=" +
      encodeURIComponent(chat.session_id)
    );
  }

  return (
    <div className="pcv">
      <aside className="pcv-rail" aria-label="Project chats">
        <div className="pcv-rail-head">
          <a
            className="pj-icon-btn"
            href={"#/projects/" + encodeURIComponent(project.id)}
            aria-label="Back to project page"
          >
            <Ic name="chevron-left" size={18} />
          </a>
          <ProjectIcon icon={project.icon} color={project.color} size={22} />
          <span className="pcv-project-name" title={project.name}>
            {project.name}
          </span>
          <a
            className="pj-icon-btn pcv-new"
            href={"#/projects/" + encodeURIComponent(project.id)}
            aria-label="New chat"
            data-tip="New chat"
          >
            <Ic name="plus" size={16} />
          </a>
        </div>
        <nav className="pcv-tabs" aria-label="Project tabs">
          {(
            [
              ["chats", "Chats"],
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
            group.items.length === 0 && group.orphanGroups.length === 0 ? null : (
              <div className="pcv-group" key={group.key}>
                <div className="pj-section-label">{group.label}</div>
                {group.items.map((chat) => {
                  const entry = groupByName[chat.agent] || null;
                  if (!entry && !groupNames.has(chat.agent)) {
                    return (
                      <a
                        key={chat.session_id}
                        className={
                          "pcv-chat" +
                          (sessionId && chat.session_id === sessionId
                            ? " is-on"
                            : "")
                        }
                        href={chatHref(chat)}
                      >
                        <span className="pcv-chat-main">
                          <span className="pcv-chat-title">
                            {chat.title || agentLabel(chat.agent, byName)}
                          </span>
                          <span className="pcv-chat-agent">
                            {agentLabel(chat.agent, byName)}
                          </span>
                        </span>
                        <span
                          className={"pcv-chat-dot " + statusTone(chat.status)}
                        />
                      </a>
                    );
                  }
                  const name = groupNameOf(
                    entry,
                    agentLabel(chat.agent, byName)
                  );
                  const members = groupMembersOf(entry);
                  const title = (chat.title || "").trim() || name;
                  const chatsCount = entry ? entry.chats || 0 : 0;
                  const meta =
                    title === name
                      ? (members.length > 0
                          ? groupAgentsLabel(members.length)
                          : name) +
                        (chatsCount > 0 ? " · " + groupChatsLabel(chatsCount) : "")
                      : name +
                        (members.length > 0
                          ? " · " + groupAgentsLabel(members.length)
                          : "");
                  return (
                    <a
                      key={chat.session_id}
                      className={
                        "pcv-chat pcv-groupchat" +
                        ((sessionId && chat.session_id === sessionId) ||
                        (!sessionId && agent === chat.agent)
                          ? " is-on"
                          : "")
                      }
                      href={chatHref(chat)}
                    >
                      {members.length > 0 ? (
                        <AgentAvatarStack
                          size="sm"
                          max={3}
                          className="pcv-group-avs"
                          items={members.map((member) => ({ name: member }))}
                        />
                      ) : null}
                      <span className="pcv-chat-main">
                        <span className="pcv-chat-title">{title}</span>
                        <span className="pcv-chat-agent">{meta}</span>
                      </span>
                      <span
                        className={"pcv-chat-dot " + statusTone(chat.status)}
                      />
                    </a>
                  );
                })}
                {group.orphanGroups.map((entry) => {
                  const members = groupMembersOf(entry);
                  const name = groupNameOf(entry, entry.name);
                  const chatsCount = entry.chats || 0;
                  return (
                    <a
                      key={"group-" + entry.name}
                      className={
                        "pcv-chat pcv-groupchat" +
                        (agent === entry.name ? " is-on" : "")
                      }
                      href={
                        "#/projects/" +
                        encodeURIComponent(project.id) +
                        "/chats/" +
                        encodeURIComponent(entry.name)
                      }
                    >
                      {members.length > 0 ? (
                        <AgentAvatarStack
                          size="sm"
                          max={3}
                          className="pcv-group-avs"
                          items={members.map((member) => ({ name: member }))}
                        />
                      ) : null}
                      <span className="pcv-chat-main">
                        <span className="pcv-chat-title">{name}</span>
                        <span className="pcv-chat-agent">
                          {groupAgentsLabel(members.length) +
                            " · " +
                            groupChatsLabel(chatsCount)}
                        </span>
                      </span>
                      <span
                        className={
                          "pcv-chat-dot " +
                          (group.key === "working"
                            ? "accent"
                            : group.key === "needs"
                              ? "amber"
                              : "")
                        }
                      />
                    </a>
                  );
                })}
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
          focusSession={sessionId}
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
}

export function ProjectComposer({
  project,
  agent,
  onSent,
  placeholder,
}: ProjectComposerProps) {
  const { byName } = useRooms();
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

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
  return (
    <div className="pj-composer">
      <div className="pj-composer-chips">
        <span className="pj-chip is-locked">
          <ProjectIcon icon={project.icon} color={project.color} size={16} />
          <span className="pj-chip-name">{project.name}</span>
          <Ic name="lock" size={11} />
        </span>
        <span className="pj-agent-chip">
          <Ic name="user-round" size={13} />
          {label}
        </span>
      </div>
      <div className="pj-composer-row">
        <span
          className="room-attach pj-composer-attach"
          title="Send a message first to attach files."
        >
          <AttachButton disabled onFiles={() => undefined} />
        </span>
        <textarea
          className="pj-composer-input"
          rows={2}
          aria-label={"Message " + label + " in " + project.name}
          placeholder={
            placeholder || "Message " + label + " in " + project.name + "…"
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
        <button
          type="button"
          className="cx-send-btn pj-composer-send"
          aria-label="Send message"
          title="Send message"
          disabled={sending || !draft.trim()}
          onClick={() => void send()}
        >
          <Ic name="arrow-up" size={16} />
        </button>
      </div>
      {error ? (
        <p className="pj-composer-error" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
