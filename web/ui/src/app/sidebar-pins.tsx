import { useCallback, useEffect, useRef, useState } from "react";
import { useVisibleActivity } from "../lib/use-visible-activity";
import type { ReactNode } from "react";

import { listProjects, PROJECTS_CHANGED_EVENT, updateProject } from "../api/projects";
import type { Project } from "../api/projects";
import type { RoomRow } from "../api/rooms";
import { WORKBENCH_LAYOUT_EVENT, getWorkbenchLayout, listWorkbenchSessions, putWorkbenchLayout } from "../api/workbench";
import type { WorkbenchSession } from "../api/workbench";
import { Menu, MenuItem } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "../views/agent-avatar";
import { displayLabel } from "../views/agent-label";
import { setRoomPinned } from "../views/presence";
import { ProjectIcon } from "../views/project-icon";
import { isArchived } from "../views/room-list-row";
import { SpaceTile } from "../views/space-tile";
import { emptyLayout, parseLayout, spaceLabel, spaceSessions, statusOf } from "../views/workbench-model";
import type { WbLayout, WbSpace } from "../views/workbench-model";
import type { Route } from "./router";

/* Spec 100: the pinned projects, Workbench spaces and agents in the sidebar.
   A section with nothing pinned is not there at all; one with pins can be
   folded, and remembers it. */

const POLL_MS = 20000;

export type PinSection = "projects" | "spaces" | "agents";

export function pinSectionKey(section: PinSection): string {
  return "lana.sidebar.pins." + section;
}

function readOpen(section: PinSection): boolean {
  try {
    return window.localStorage.getItem(pinSectionKey(section)) !== "closed";
  } catch {
    return true;
  }
}

function saveOpen(section: PinSection, open: boolean): void {
  try {
    window.localStorage.setItem(pinSectionKey(section), open ? "open" : "closed");
  } catch {
    /* The section still folds for this page when storage is disabled. */
  }
}

type Dot = "needs" | "working" | "done" | "";

const DOT_LABEL: Record<Exclude<Dot, "">, string> = {
  needs: "Needs you",
  working: "Working",
  done: "Done, not opened yet",
};

/* Reads now, on focus, on the given event and every 20 seconds. */
function useRefreshed(load: () => Promise<void>, event: string): void {
  const visible = useVisibleActivity(true);
  useEffect(() => {
    if (!visible) return;
    const run = () => {
      load().catch(() => {
        /* The last known pins stay on screen. */
      });
    };
    run();
    const timer = setInterval(run, POLL_MS);
    window.addEventListener("focus", run);
    window.addEventListener(event, run);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", run);
      window.removeEventListener(event, run);
    };
  }, [load, event, visible]);
}

function useProjects(): Project[] {
  const [projects, setProjects] = useState<Project[]>([]);
  const load = useCallback(async () => {
    const list = await listProjects();
    setProjects(Array.isArray(list) ? list : []);
  }, []);
  useRefreshed(load, PROJECTS_CHANGED_EVENT);
  return projects;
}

function useSpaces(): { layout: WbLayout; sessions: Record<string, WorkbenchSession> } {
  const [state, setState] = useState<{ layout: WbLayout; sessions: Record<string, WorkbenchSession> }>(() => ({
    layout: emptyLayout(),
    sessions: {},
  }));
  const load = useCallback(async () => {
    const layout = parseLayout(await getWorkbenchLayout());
    /* The terminals only name and mark the pinned spaces. */
    const list = layout.spaces.some((sp) => sp.pinned) ? (await listWorkbenchSessions()).sessions || [] : [];
    setState({ layout, sessions: Object.fromEntries(list.map((s) => [s.id, s])) });
  }, []);
  useRefreshed(load, WORKBENCH_LAYOUT_EVENT);
  return state;
}

/* Changes one space of the stored layout and leaves the rest as it is. */
async function pinSpace(id: string, pinned: boolean): Promise<void> {
  const doc = (await getWorkbenchLayout()) as { spaces?: { id?: string; pinned?: boolean }[] } | null;
  const space = doc?.spaces?.find((sp) => sp.id === id);
  if (!space) return;
  if (pinned) space.pinned = true;
  else delete space.pinned;
  await putWorkbenchLayout(doc);
}

function spaceDot(space: WbSpace, sessions: Record<string, WorkbenchSession>): Dot {
  const states = spaceSessions(space).map((id) => statusOf(sessions[id]));
  if (states.includes("blocked")) return "needs";
  if (states.includes("working")) return "working";
  return states.includes("done") ? "done" : "";
}

function agentDot(row: RoomRow): Dot {
  const state = row.presence ? row.presence.state : "";
  if (state === "waiting" || state === "problem") return "needs";
  return state === "working" ? "working" : "";
}

interface PinRow {
  id: string;
  label: string;
  href: string;
  icon: ReactNode;
  dot: Dot;
  active: boolean;
  unpin: () => void;
}

interface PinChoice {
  id: string;
  label: string;
  icon: ReactNode;
  pin: () => void;
}

export interface PinGroup {
  section: PinSection;
  title: string;
  rows: PinRow[];
  choices: PinChoice[];
}

/* The three groups, empty ones left out. */
export function usePinGroups(route: Route, rooms: RoomRow[]): PinGroup[] {
  const projects = useProjects();
  const { layout, sessions } = useSpaces();
  const params = route.params || {};
  const ignore = () => {
    /* The next read puts the row back as the server has it. */
  };

  const projectIcon = (p: Project) => <ProjectIcon icon={p.icon} color={p.color} size={18} />;
  const spaceIcon = (sp: WbSpace) => (
    <SpaceTile space={sp} label={spaceLabel(sp, sessions)} size={18} letterSize={9} device="" />
  );
  const agentIcon = (row: RoomRow) => <AgentAvatar name={row.name} color={row.color} size="20" device="" />;

  const agents = rooms.filter((row) => !row.device && !isArchived(row));
  const groups: PinGroup[] = [
    {
      section: "projects",
      title: "Projects",
      /* By name: the server's newest-first order would shuffle the rows. */
      rows: projects
        .filter((p) => p.pinned)
        .sort((a, b) => a.name.localeCompare(b.name))
        .map((p) => ({
          id: p.id,
          label: p.name,
          href: "#/projects/" + encodeURIComponent(p.id),
          icon: projectIcon(p),
          dot: p.stats?.needs_you ? "needs" : p.stats?.working ? "working" : "",
          active: route.section === "projects" && params.id === p.id,
          unpin: () => void updateProject(p.id, { pinned: false }).catch(ignore),
        })),
      choices: projects
        .filter((p) => !p.pinned)
        .map((p) => ({
          id: p.id,
          label: p.name,
          icon: projectIcon(p),
          pin: () => void updateProject(p.id, { pinned: true }).catch(ignore),
        })),
    },
    {
      section: "spaces",
      title: "Spaces",
      rows: layout.spaces
        .filter((sp) => sp.pinned)
        .map((sp) => ({
          id: sp.id,
          label: spaceLabel(sp, sessions),
          href: "#/workbench?space=" + encodeURIComponent(sp.id),
          icon: spaceIcon(sp),
          dot: spaceDot(sp, sessions),
          active: route.section === "workbench" && layout.activeSpace === sp.id,
          unpin: () => void pinSpace(sp.id, false).catch(ignore),
        })),
      choices: layout.spaces
        .filter((sp) => !sp.pinned)
        .map((sp) => ({
          id: sp.id,
          label: spaceLabel(sp, sessions),
          icon: spaceIcon(sp),
          pin: () => void pinSpace(sp.id, true).catch(ignore),
        })),
    },
    {
      section: "agents",
      title: "Agents",
      rows: agents
        .filter((row) => row.pinned_at)
        .sort((a, b) => (a.pinned_at || 0) - (b.pinned_at || 0))
        .map((row) => ({
          id: row.name,
          label: displayLabel(row),
          href: "#/chats/" + encodeURIComponent(row.name),
          icon: agentIcon(row),
          dot: agentDot(row),
          active: route.view === "chat" && params.name === row.name,
          unpin: () => void setRoomPinned(row.name, false),
        })),
      choices: agents
        .filter((row) => !row.pinned_at)
        .map((row) => ({
          id: row.name,
          label: displayLabel(row),
          icon: agentIcon(row),
          pin: () => void setRoomPinned(row.name, true),
        })),
    },
  ];
  return groups.filter((group) => group.rows.length > 0);
}

export function SidebarPins({
  group,
  rail,
  onNavigate,
}: {
  group: PinGroup;
  /* The icon-only rail: the icons with their names as tooltips. */
  rail: boolean;
  onNavigate?: () => void;
}) {
  const { section, title, rows, choices } = group;
  const [open, setOpen] = useState(() => readOpen(section));
  const [adding, setAdding] = useState(false);
  const addRef = useRef<HTMLButtonElement>(null);
  const listId = "sidebar-pins-" + section;
  const waiting = rows.filter((row) => row.dot === "needs").length;

  return (
    <div className="sgroup side-pins" data-pins={section}>
      <div className="sgroup-h side-pins-h">
        <button
          type="button"
          className="side-pins-toggle"
          aria-expanded={open}
          aria-controls={listId}
          onClick={() => {
            setOpen(!open);
            saveOpen(section, !open);
          }}
        >
          <span>{title}</span>
          <Ic name="chevron-right" size={12} className={"chev" + (open ? " open" : "")} />
          {!open && waiting ? <i className="side-dot is-needs" role="img" aria-label={waiting + " need you"} /> : null}
        </button>
        <button
          ref={addRef}
          type="button"
          className="ibtn ibtn-xs"
          aria-label={"Pin more " + title.toLowerCase()}
          aria-haspopup="menu"
          aria-expanded={adding}
          data-tip={adding ? undefined : "Pin more"}
          onClick={() => setAdding((value) => !value)}
        >
          <Ic name="plus" size={14} />
        </button>
        <Menu anchorRef={addRef} open={adding} onClose={() => setAdding(false)} className="side-pins-menu" width={220}>
          {choices.length ? (
            choices.map((choice) => (
              <MenuItem
                key={choice.id}
                onClick={() => {
                  setAdding(false);
                  choice.pin();
                }}
              >
                <span className="side-pins-choice">
                  {choice.icon}
                  <span className="trunc">{choice.label}</span>
                </span>
              </MenuItem>
            ))
          ) : (
            <p className="side-pins-none">Everything is pinned.</p>
          )}
        </Menu>
      </div>
      <ul id={listId} className="side-pins-list" aria-label={"Pinned " + title.toLowerCase()} hidden={!open && !rail}>
        {rows.map((row) => (
          <li key={row.id} className="side-pin">
            <a
              className={"sitem" + (row.active ? " on" : "")}
              href={row.href}
              aria-current={row.active ? "page" : undefined}
              aria-label={row.label + (row.dot ? ", " + DOT_LABEL[row.dot].toLowerCase() : "")}
              data-tip={rail ? row.label : undefined}
              data-tip-pos={rail ? "right" : undefined}
              onClick={onNavigate}
            >
              <span className="pico side-pin-ico">{row.icon}</span>
              <span className="trunc">{row.label}</span>
              <i className={"side-dot" + (row.dot ? " is-" + row.dot : "")} aria-hidden="true" />
            </a>
            <button type="button" className="ibtn ibtn-xs side-unpin" aria-label={"Unpin " + row.label} data-tip="Unpin" onClick={row.unpin}>
              <Ic name="pin-off" size={14} />
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}
