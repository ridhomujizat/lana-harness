import { useEffect, useMemo, useRef, useState } from "react";
import { patchRoom, retryRooms, roomNeedsYou, useRooms } from "./presence";
import { displayLabel } from "./agent-label";
import { RoomView } from "./room-timeline";
import {
  Button,
  EmptyState,
  Menu,
  MenuItem,
  SearchInput,
  Seg,
  Skeleton,
} from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { archiveRoom, clearRoom } from "../api/rooms";
import type { RoomRow } from "../api/rooms";
import { listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import { cancelTurn } from "../api/turns";
import { NewGroupRoom } from "./new-group-room";
import { RoomListRow, rowState, isArchived, rowTime } from "./room-list-row";
import {
  ArchivedChats,
  ArchivedLauncher,
  ChatMenuItems,
  ClearChatDialog,
  ListToast,
  PhoneChatRow,
  useIsPhone,
  useListToast,
} from "./chat-archive";

/* The Chats page of REQ-ROOM-001 to REQ-ROOM-005: the room list column and the
   room timeline. The list rows come from the live useRooms() store; the
   timeline lives in room-timeline.tsx. Spec 85 adds archive and clear:
   archived rooms leave the list (REQ-ARC-007) and live behind #/chats/archived
   (REQ-ARC-008); clearing empties a room's timeline (REQ-ARC-010/011). */

const FILTERS = [
  { key: "all", label: "All" },
  { key: "working", label: "Working" },
  { key: "needs", label: "Needs you" },
] as const;

type FilterKey = (typeof FILTERS)[number]["key"];

/* Spec 94 REQ-PJ-036: the list subtitle names the newest topic's project. The
   names are looked up once and cached for the page's lifetime. */
let projectNamesCache: Record<string, string> | null = null;
let projectNamesRequest: Promise<Record<string, string>> | null = null;

function loadProjectNames(): Promise<Record<string, string>> {
  if (projectNamesCache) {
    return Promise.resolve(projectNamesCache);
  }
  if (!projectNamesRequest) {
    projectNamesRequest = listProjects()
      .then((projects: Project[]) => {
        const names: Record<string, string> = {};
        for (const entry of projects || []) {
          names[entry.id] = entry.name;
        }
        projectNamesCache = names;
        return names;
      })
      .catch(() => {
        projectNamesRequest = null;
        return {} as Record<string, string>;
      });
  }
  return projectNamesRequest;
}

/* Tests reset the module cache between cases. */
export function resetProjectNamesCache(): void {
  projectNamesCache = null;
  projectNamesRequest = null;
}

/* A module-scope helper: assigning window.location inside a component function
   trips react-hooks/immutability, so navigation goes through here. */
function goTo(hash: string): void {
  window.location.hash = hash;
}

export interface ChatsPageProps {
  roomName?: string;
  restartRequired?: boolean;
  /* Spec 48: prefilled composer text for the opened room. */
  draft?: string;
  /* Spec 95: optional remote project/session target from a remote ProjectPanel. */
  project?: string;
  focusSession?: string;
  /* Spec 85 REQ-ARC-008: the #/chats/archived view. */
  archived?: boolean;
}

export function ChatsPage({
  roomName,
  draft,
  project,
  focusSession,
  archived = false,
  restartRequired,
}: ChatsPageProps) {
  const { rows, loading, error } = useRooms();
  const phone = useIsPhone();
  const { toast, show, dismiss } = useListToast();
  const newRef = useRef<HTMLSpanElement>(null);
  const [newOpen, setNewOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [clearTarget, setClearTarget] = useState<RoomRow | null>(null);
  const [clearing, setClearing] = useState(false);
  const colors = useMemo(() => {
    const out: Record<string, string> = {};
    for (const row of rows) {
      out[row.name] = row.color;
    }
    return out;
  }, [rows]);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<FilterKey>("all");
  /* Spec 94 REQ-PJ-036: id -> name for the row subtitles (once per page). */
  const [projectNames, setProjectNames] = useState<Record<string, string>>({});
  useEffect(() => {
    let alive = true;
    void loadProjectNames().then((names) => {
      if (alive) {
        setProjectNames(names);
      }
    });
    return () => {
      alive = false;
    };
  }, []);

  /* Spec 95: local-only rows for local group creation and settings. */
  const localRows = useMemo(() => rows.filter((row) => !row.device), [rows]);
  /* REQ-ARC-007: the list, the counts, the search and the default room use only
     rooms that are not archived. */
  const activeRows = useMemo(() => rows.filter((row) => !isArchived(row)), [rows]);
  const archivedRows = useMemo(
    () => rows.filter(isArchived).slice().sort((a, b) => rowTime(b) - rowTime(a)),
    [rows]
  );

  const counts = useMemo(() => {
    let working = 0;
    let needs = 0;
    for (const row of activeRows) {
      if (rowState(row) === "working") {
        working += 1;
      }
      if (roomNeedsYou(row)) {
        needs += 1;
      }
    }
    return { all: activeRows.length, working, needs };
  }, [activeRows]);

  const visible = useMemo(() => {
    const text = query.trim().toLowerCase();
    return activeRows.filter((row) => {
      if (filter === "working" && rowState(row) !== "working") {
        return false;
      }
      if (filter === "needs" && !roomNeedsYou(row)) {
        return false;
      }
      if (!text) {
        return true;
      }
      const preview = row.last_message ? row.last_message.preview : "";
      return (
        row.name.toLowerCase().includes(text) ||
        displayLabel(row).toLowerCase().includes(text) ||
        (row.title || "").toLowerCase().includes(text) ||
        (row.deviceName || "").toLowerCase().includes(text) ||
        preview.toLowerCase().includes(text)
      );
    });
  }, [activeRows, query, filter]);

  const roomKey = (row: RoomRow) => (row.device ? `${row.device}~${row.name}` : row.name);
  const selected = roomName
    ? rows.find((row) => roomKey(row) === roomName) || null
    : null;
  /* REQ-MDV-041 / MD·8: keep an open remote chat readable when its laptop goes
     offline. Clearing or navigating away drops it immediately (no cache, D8). */
  const [pinnedRemote, setPinnedRemote] = useState<RoomRow | null>(null);
  if (selected && selected.device) {
    if (pinnedRemote !== selected) {
      setPinnedRemote(selected);
    }
  } else if (
    pinnedRemote !== null &&
    (!roomName || roomKey(pinnedRemote) !== roomName)
  ) {
    setPinnedRemote(null);
  }
  const shownRoom =
    selected ||
    (roomName && pinnedRemote && roomKey(pinnedRemote) === roomName
      ? pinnedRemote
      : null);
  const shownOffline = Boolean(!selected && shownRoom && shownRoom.device);

  /* REQ-ROOM-001 and REQ-ARC-008: with no room in the URL, open the first room.
     The archived view opens the first archived row instead (or stays on the list
     when none is archived); the active view keeps opening the first active row.
     On a phone the list is its own screen, so it stays on the list. */
  useEffect(() => {
    if (roomName || phone) {
      return;
    }
    const first = archived ? archivedRows[0] : activeRows[0];
    if (!first) {
      return;
    }
    window.location.hash = "#/chats/" + encodeURIComponent(roomKey(first));
  }, [roomName, archived, activeRows, archivedRows, phone]);

  function countFor(key: FilterKey): number {
    if (key === "all") {
      return counts.all;
    }
    return key === "working" ? counts.working : counts.needs;
  }

  /* Spec 94 REQ-PJ-036: the newest topic's project joins the row subtitle.
     Spec 95 REQ-MDV-040: remote agents show their laptop label. */
  function subtitleRow(row: RoomRow): RoomRow {
    const id = row.project;
    const name = id ? projectNames[id] : "";
    const parts: string[] = [];
    if (row.title) parts.push(row.title);
    if (id && name) parts.push("in " + name);
    if (row.deviceName) parts.push(row.deviceName);
    if (parts.length === 0) {
      return row;
    }
    return {
      ...row,
      title: parts.join(" · "),
    };
  }

  /* REQ-ARC-002/007/008: archive or unarchive, patch the row at once, and show
     the toast with Undo. quiet skips the toast (the Undo itself). */
  async function setArchived(row: RoomRow, next: boolean, quiet = false) {
    if (row.device) {
      return;
    }
    try {
      const result = await archiveRoom(row.name, next);
      patchRoom(row.name, { archived_at: result.archived_at });
      if (next && roomName === row.name) {
        goTo("#/chats");
      }
      if (!quiet) {
        show(next ? "Chat archived" : "Chat unarchived", () => {
          void setArchived(row, !next, true);
        });
      }
    } catch {
      show("Could not update the chat");
    }
  }

  /* REQ-ARC-003/010/011: stop the running turn first when the room is working,
     then clear; the toast Undo restores the previous cleared_at. */
  async function confirmClear(row: RoomRow) {
    if (row.device || clearing) {
      return;
    }
    setClearing(true);
    const working = Boolean(row.presence && row.presence.state === "working");
    const sessionId = row.presence ? row.presence.session_id : "";
    try {
      if (working && sessionId) {
        await cancelTurn(sessionId);
      }
      const result = await clearRoom(row.name);
      patchRoom(row.name, { cleared_at: result.cleared_at, last_message: null, unread: 0 });
      setClearTarget(null);
      show("Chat cleared", () => {
        void clearRoom(row.name, result.previous)
          .then((restored) => patchRoom(row.name, { cleared_at: restored.cleared_at }))
          .catch(() => undefined);
      });
    } catch {
      show("Could not clear the chat");
    } finally {
      setClearing(false);
    }
  }

  /* REQ-ARC-008: an archived room opened at #/chats/<name> keeps the archived
     list column while the room itself shows in the panel. */
  const archivedView = archived || Boolean(selected && isArchived(selected));
  const searchEmpty =
    visible.length === 0 && (query.trim() !== "" || filter !== "all");

  return (
    <main
      id="main"
      className={
        "rooms-page" + (roomName ? " has-room" : "") + (archived ? " is-archived" : "")
      }
    >
      <aside className="rooms-list" aria-label="Chats">
        {archivedView ? (
          <ArchivedChats
            rows={archivedRows}
            colors={colors}
            onUnarchive={(row) => void setArchived(row, false)}
          />
        ) : (
          <>
            <header className="rooms-list-head">
              <h1 className="rooms-list-title">Chats</h1>
              <span ref={newRef} className="rooms-new">
                <Button size="sm" icon="plus" aria-haspopup="menu" aria-expanded={newOpen} onClick={() => setNewOpen((v) => !v)}>
                  New
                </Button>
              </span>
              <Menu anchorRef={newRef} open={newOpen} onClose={() => setNewOpen(false)} className="new-menu">
                <MenuItem
                  icon="user-plus"
                  onClick={() => {
                    setNewOpen(false);
                    window.location.hash = "#/agents";
                  }}
                >
                  New agent
                </MenuItem>
                <MenuItem
                  icon="users"
                  onClick={() => {
                    setNewOpen(false);
                    setCreating(true);
                  }}
                >
                  New group room
                </MenuItem>
              </Menu>
              {creating ? <NewGroupRoom rows={localRows} defaultLead="lana" onClose={() => setCreating(false)} /> : null}
            </header>
            <SearchInput
              wrapClassName="rooms-search"
              placeholder="Search agents and messages"
              aria-label="Search agents and messages"
              autoComplete="off"
              spellCheck={false}
              kbd={null}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
            <Seg
              className="rooms-filters"
              aria-label="Room filters"
              value={filter}
              onChange={(value) => setFilter(value as FilterKey)}
              options={FILTERS.map((entry) => ({
                value: entry.key,
                label: entry.label + " ",
                count: countFor(entry.key) || undefined,
              }))}
            />
            <div className="rooms-list-body">
              {loading && rows.length === 0 ? (
                <div className="rooms-skeleton" aria-hidden="true">
                  {Array.from({ length: 5 }).map((_, index) => (
                    <div className="rooms-skeleton-row" key={index}>
                      <Skeleton width={36} height={36} radius="50%" />
                      <div className="rooms-skeleton-lines">
                        <Skeleton width="60%" height={10} />
                        <Skeleton width="90%" height={10} />
                      </div>
                    </div>
                  ))}
                </div>
              ) : error && rows.length === 0 ? (
                <div className="rooms-load-error" role="alert">
                  <div className="rooms-load-error-head">
                    <span className="rooms-load-error-icon" aria-hidden="true">
                      <Ic name="circle-alert" size={18} />
                    </span>
                    <span className="rooms-load-error-title">Couldn't load chats</span>
                  </div>
                  <p className="rooms-load-error-text">
                    The list didn't load. Try again, or reload the page.
                  </p>
                  <Button size="sm" variant="secondary" onClick={() => void retryRooms()}>
                    Try again
                  </Button>
                </div>
              ) : rows.length === 0 ? (
                <EmptyState
                  size="sm"
                  icon="message-square"
                  title="No chats yet"
                  text="Create an agent to start a chat."
                  action={
                    <Button as="a" href="#/agents" variant="secondary" icon="plus">
                      New agent
                    </Button>
                  }
                />
              ) : searchEmpty ? (
                <EmptyState
                  size="sm"
                  icon="search-x"
                  title="No chats match"
                  text="Try a different search or filter."
                />
              ) : (
                <>
                  <ul className="rooms-rows">
                    {visible.map((row) => {
                      const rk = roomKey(row);
                      return (
                      <li key={rk}>
                        {phone ? (
                          <PhoneChatRow
                            row={subtitleRow(row)}
                            colors={colors}
                            active={rk === roomName}
                            href={"#/chats/" + encodeURIComponent(rk)}
                            onArchive={row.device ? undefined : () => void setArchived(row, true)}
                            onClear={row.device ? undefined : () => setClearTarget(row)}
                          />
                        ) : (
                          <RoomListRow
                            row={subtitleRow(row)}
                            colors={colors}
                            active={rk === roomName}
                            href={"#/chats/" + encodeURIComponent(rk)}
                            menu={
                              row.device ? undefined : (
                              <ChatMenuItems
                                row={row}
                                onArchive={() => void setArchived(row, true)}
                                onClear={() => setClearTarget(row)}
                              />
                              )
                            }
                          />
                        )}
                      </li>
                      );
                    })}
                  </ul>
                  {/* REQ-ARC-007: the Archived row ends the list under every
                      filter, but not while a search has text. */}
                  {query.trim() === "" && archivedRows.length > 0 ? (
                    <ArchivedLauncher
                      count={archivedRows.length}
                      names={archivedRows.map((row) => displayLabel(row)).join(", ")}
                      unread={archivedRows.reduce((sum, row) => sum + (Number(row.unread) || 0), 0)}
                    />
                  ) : null}
                </>
              )}
              <div className="rooms-history-wrap">
                <a className="rooms-history" href="#/sessions">
                  <span className="rooms-history-icon" aria-hidden="true">
                    <Ic name="archive" size={18} />
                  </span>
                  <span className="rooms-history-text">
                    <span className="rooms-history-title">History</span>
                    <span className="rooms-history-sub">Older and archived conversations</span>
                  </span>
                  <Ic name="chevron-right" size={16} className="rooms-history-chevron" />
                </a>
              </div>
            </div>
          </>
        )}
        {toast ? <ListToast toast={toast} onClose={dismiss} /> : null}
      </aside>
      <section className="rooms-panel">
        {shownRoom ? (
          <RoomView
            key={[roomKey(shownRoom), project || "", focusSession || ""].join("\0")}
            room={shownRoom}
            offline={shownOffline}
            initialDraft={draft}
            project={project}
            focusSession={focusSession}
            onArchive={shownRoom.device ? undefined : (next) => void setArchived(shownRoom, next)}
            onClear={shownRoom.device ? undefined : () => setClearTarget(shownRoom)}
          />
        ) : restartRequired && !loading ? (
          <div className="rooms-placeholder">
            <EmptyState
              icon="refresh-cw"
              title="Your agent is saved"
              text="Restart Lana to start chatting with this agent."
              action={<Button as="a" href="#/settings/general">Open settings</Button>}
            />
          </div>
        ) : rows.length === 0 && !loading && !error ? (
          <div className="rooms-placeholder">
            <EmptyState
              icon="message-square"
              title="No chats yet"
              text="Create an agent to start a chat."
              action={
                <Button as="a" href="#/agents" variant="primary" icon="plus">
                  New agent
                </Button>
              }
            />
          </div>
        ) : (
          <div className="rooms-placeholder">
            <div className="rooms-placeholder-skeleton" aria-hidden="true">
              <Skeleton width={220} height={12} />
              <Skeleton width={160} height={12} />
              <Skeleton width={200} height={12} />
            </div>
          </div>
        )}
      </section>
      {clearTarget ? (
        <ClearChatDialog
          label={displayLabel(clearTarget)}
          working={Boolean(clearTarget.presence && clearTarget.presence.state === "working")}
          busy={clearing}
          onCancel={() => setClearTarget(null)}
          onConfirm={() => void confirmClear(clearTarget)}
        />
      ) : null}
    </main>
  );
}
