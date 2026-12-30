import {
  Fragment,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import { Ic, LanaMark } from "../ui/icons";
import { getKnowledge, REVIEW_CHANGED_EVENT } from "../api/knowledge";
import { listWorkflows, openWorkflowStream } from "../api/workflows";
import type { WorkflowList } from "../api/workflows";
import { countWorkflowDecisions } from "../views/decisions";
import { useWorkbenchAttention } from "../views/workbench-attention";
import { useRooms } from "../views/presence";
import { isArchived, needsYou } from "../views/room-list-row";
import type { Route } from "./router";
import { dragRegion, isMacAppShell } from "./shell";
import { setHidden, useFloatingAgent } from "./floating-agent-store";
import { SidebarPins, usePinGroups } from "./sidebar-pins";

export const SIDEBAR_KEY = "lana.sidebar";
/* The Router tree's manual open/closed choice ("open" | "closed"). */
export const ROUTER_TREE_KEY = "lana.sidebar.router";
/* The All tools group's manual open/closed choice ("open" | "closed"). */
export const ALL_TOOLS_KEY = "lana.sidebar.alltools";

export interface DaemonCard {
  state: string;
  title: string;
  meta: string;
}

export function readCollapsed(): boolean {
  try {
    return window.localStorage.getItem(SIDEBAR_KEY) === "collapsed";
  } catch {
    return false;
  }
}

export function saveCollapsed(collapsed: boolean): void {
  try {
    window.localStorage.setItem(
      SIDEBAR_KEY,
      collapsed ? "collapsed" : "expanded"
    );
  } catch {
    /* The sidebar still collapses for this page when storage is disabled. */
  }
}

export function readRouterTreeOpen(): boolean {
  try {
    return window.localStorage.getItem(ROUTER_TREE_KEY) === "open";
  } catch {
    return false;
  }
}

export function saveRouterTreeOpen(open: boolean): void {
  try {
    window.localStorage.setItem(ROUTER_TREE_KEY, open ? "open" : "closed");
  } catch {
    /* The tree still toggles for this page when storage is disabled. */
  }
}

export function readAllToolsOpen(): boolean {
  try {
    return window.localStorage.getItem(ALL_TOOLS_KEY) === "open";
  } catch {
    return false;
  }
}

export function saveAllToolsOpen(open: boolean): void {
  try {
    window.localStorage.setItem(ALL_TOOLS_KEY, open ? "open" : "closed");
  } catch {
    /* The group still toggles for this page when storage is disabled. */
  }
}

interface NavItem {
  key: string;
  label: string;
  icon: string;
  href: string;
  /* The accessible name when the label alone repeats another item's. */
  ariaLabel?: string;
  /* A Router page: the item matches its own router tab. */
  tab?: string;
  /* Renders the Router tree in this item's place. */
  routerTree?: boolean;
}

interface NavSection {
  /* A missing title renders the items without a group heading. */
  title?: string;
  /* The collapsible All tools group at the bottom of the sidebar. */
  allTools?: boolean;
  items: NavItem[];
}

/* The Router pages (spec 37, API-RTR-017 revision 2), in 9router's order.
   They sit under one collapsible "Router" entry at the top of Configure
   (owner request 2026-11-08: six items of their own made the menu look long). */
export const ROUTER_ITEMS: NavItem[] = [
  { key: "router-providers", label: "Providers", icon: "server", href: "#/router/providers", tab: "providers" },
  { key: "router-combos", label: "Combos", icon: "layers", href: "#/router/combos", tab: "combos" },
  { key: "router-usage", label: "Usage", icon: "chart-column", href: "#/router/usage", tab: "usage" },
  { key: "router-quota", label: "Quota", icon: "gauge", href: "#/router/quota", tab: "quota" },
  { key: "router-logs", label: "Logs", ariaLabel: "Router logs", icon: "logs", href: "#/router/logs", tab: "logs" },
  { key: "router-endpoint", label: "Endpoint", icon: "waypoints", href: "#/router/endpoint", tab: "endpoint" },
];

const ROUTER_HOME = "#/router/providers";

/* The compact sidebar (theme UX step 4): Home, Chats, Projects, Workflows,
   Workbench and Calendar stay at the top, and the technical tools sit in the
   expandable "All tools" group above Settings. Schedules lives in All tools.
   History is the existing Sessions page. Settings lives in the sidebar
   footer. */
export const ALL_TOOLS_ITEMS: NavItem[] = [
  { key: "router", label: "Router", icon: "route", href: "#/router/providers", routerTree: true },
  { key: "agents", label: "Agents", icon: "bot", href: "#/agents" },
  { key: "knowledge", label: "Knowledge", icon: "book-open", href: "#/knowledge" },
  { key: "skills", label: "Skills", icon: "sparkles", href: "#/skills" },
  { key: "connect", label: "Connect", icon: "plug", href: "#/connect" },
  { key: "channels", label: "Channels", icon: "radio-tower", href: "#/channels" },
  { key: "logs", label: "Logs", icon: "scroll-text", href: "#/logs" },
  { key: "schedules", label: "Schedules", icon: "calendar-clock", href: "#/schedules" },
  { key: "sessions", label: "History", icon: "history", href: "#/sessions" },
  { key: "usage", label: "Usage & cost", icon: "chart-column", href: "#/usage" },
];

export const NAV_SECTIONS: NavSection[] = [
  {
    items: [
      { key: "home", label: "Home", icon: "house", href: "#/home" },
      { key: "chats", label: "Chats", icon: "messages-square", href: "#/chats" },
      { key: "projects", label: "Projects", icon: "folder", href: "#/projects" },
      { key: "workflows", label: "Workflows", icon: "workflow", href: "#/workflows" },
      /* Spec 55 REQ-WB-050. */
      { key: "workbench", label: "Workbench", icon: "square-terminal", href: "#/workbench" },
      { key: "calendar", label: "Calendar", icon: "calendar-days", href: "#/calendar" },
    ],
  },
  {
    title: "All tools",
    allTools: true,
    items: ALL_TOOLS_ITEMS,
  },
];

const ALL_TOOLS_SECTIONS = new Set(ALL_TOOLS_ITEMS.map((item) => item.key));

const SETTINGS_ITEM: NavItem = {
  key: "settings",
  label: "Settings",
  icon: "settings",
  href: "#/settings/general",
};

function isActive(item: NavItem, route: Route): boolean {
  if (item.tab) {
    return route.section === "router" && (route.params || {}).tab === item.tab;
  }
  return route.section === item.key;
}

function routeInAllTools(route: Route): boolean {
  return ALL_TOOLS_SECTIONS.has(route.section);
}

/* The mobile drawer (Gr8r responsive.css, max-width 900px) always shows the
   full sidebar, so the icon-only rail and its flyout only apply above it. */
const NARROW_QUERY = "(max-width: 900px)";

function subscribeNarrow(onChange: () => void): () => void {
  if (typeof window.matchMedia !== "function") {
    return () => {};
  }
  const query = window.matchMedia(NARROW_QUERY);
  query.addEventListener?.("change", onChange);
  return () => query.removeEventListener?.("change", onChange);
}

function readNarrow(): boolean {
  return (
    typeof window.matchMedia === "function" &&
    window.matchMedia(NARROW_QUERY).matches
  );
}

/* Whether the window is at the phone drawer width. */
export function useNarrow(): boolean {
  return useSyncExternalStore(subscribeNarrow, readNarrow, () => false);
}

/* The Workbench and Knowledge fill the window with their own panels. */
export function isBarePage(view: string): boolean {
  return view === "workbench" || view === "knowledge";
}

/* Workbench UX r2 and spec 96: those pages fold the sidebar to the icon rail
   while one is open (desktop widths only), without touching the saved
   preference. override is the toggle used there (null: not toggled yet). */
export function autoRail(view: string, narrow: boolean): boolean {
  return isBarePage(view) && !narrow;
}

export function effectiveCollapsed(
  saved: boolean,
  view: string,
  narrow: boolean,
  override: boolean | null
): boolean {
  if (!autoRail(view, narrow)) {
    return saved;
  }
  return override ?? true;
}

/* Spec 46 REQ-DKN-071: the number of pending review items, shown on the
   Knowledge item. It loads once, refreshes after a review decision and when
   the window regains focus, and stays 0 when the knowledge service is off or
   the call fails. */
function useReviewPending(): number {
  const [pending, setPending] = useState(0);
  useEffect(() => {
    let alive = true;
    const load = () => {
      getKnowledge()
        .then((status) => {
          if (alive) {
            setPending(Number(status?.review_pending) || 0);
          }
        })
        .catch(() => {
          if (alive) {
            setPending(0);
          }
        });
    };
    load();
    window.addEventListener(REVIEW_CHANGED_EVENT, load);
    window.addEventListener("focus", load);
    return () => {
      alive = false;
      window.removeEventListener(REVIEW_CHANGED_EVENT, load);
      window.removeEventListener("focus", load);
    };
  }, []);
  return pending;
}

/* The Workflows badge: the same decisions Home lists, kept fresh with the
   API-WF-019 stream. It loads once, refetches on every change, and on focus. */
function useWorkflowNeedsYou(): number {
  const [list, setList] = useState<WorkflowList | null>(null);
  useEffect(() => {
    let alive = true;
    const load = () => {
      listWorkflows()
        .then((data) => {
          if (alive) {
            setList(data);
          }
        })
        .catch(() => {
          if (alive) {
            setList(null);
          }
        });
    };
    load();
    window.addEventListener("focus", load);
    const stream = openWorkflowStream(load);
    return () => {
      alive = false;
      window.removeEventListener("focus", load);
      stream.close();
    };
  }, []);
  return countWorkflowDecisions(list);
}

function SItem({
  item,
  active,
  collapsed,
  onNavigate,
  count,
  countLabel,
}: {
  item: NavItem;
  active: boolean;
  collapsed: boolean;
  onNavigate?: () => void;
  count?: number;
  countLabel?: string;
}) {
  return (
    <a
      className={"sitem" + (active ? " on" : "")}
      href={item.href}
      aria-current={active ? "page" : undefined}
      aria-label={item.ariaLabel || item.label}
      data-tip={collapsed ? item.label : undefined}
      data-tip-pos={collapsed ? "right" : undefined}
      onClick={onNavigate}
    >
      <Ic name={item.icon} />
      <span className="trunc">{item.label}</span>
      {count && count > 0 ? (
        <span className="ct dotc" aria-label={countLabel || count + " to review"}>
          {count}
        </span>
      ) : null}
    </a>
  );
}

/* Expanded sidebar and mobile drawer: "Router" with a chevron, the pages
   below it as an indented tree (Gr8r .sub). The label navigates to Providers
   and opens the tree; the chevron only toggles it. */
function RouterTree({
  route,
  onNavigate,
}: {
  route: Route;
  onNavigate?: () => void;
}) {
  const inRouter = route.section === "router";
  const listId = "sidebar-router-tree";
  /* Open on any router page (entering one re-opens it); elsewhere the
     owner's saved choice, closed by default. Adjusted during render rather
     than in an effect so the first paint is already right. */
  const [tree, setTree] = useState(() => ({
    open: inRouter || readRouterTreeOpen(),
    inRouter,
  }));
  if (tree.inRouter !== inRouter) {
    setTree({ open: inRouter || readRouterTreeOpen(), inRouter });
  }
  const open = tree.open;

  function toggle() {
    const next = !open;
    setTree({ open: next, inRouter });
    saveRouterTreeOpen(next);
  }

  /* With the tree open the current child carries the highlight and the
     parent only a quiet ancestor state; closed, the parent stands in. */
  const parentClass =
    "sitem stree-parent" + (inRouter ? (open ? " anc" : " on") : "");

  return (
    <div className="stree">
      <div className="stree-row">
        <a
          className={parentClass}
          href={ROUTER_HOME}
          aria-label="Router"
          onClick={() => {
            setTree({ open: true, inRouter });
            onNavigate?.();
          }}
        >
          <Ic name="route" />
          <span className="trunc">Router</span>
        </a>
        <button
          type="button"
          className="ibtn ibtn-xs stree-chev"
          aria-label="Router pages"
          aria-expanded={open}
          aria-controls={listId}
          onClick={toggle}
        >
          <Ic
            name="chevron-right"
            size={14}
            className={"chev" + (open ? " open" : "")}
          />
        </button>
      </div>
      <ul
        id={listId}
        className={"sub stree-sub" + (open ? " open" : "")}
        aria-label="Router pages"
        hidden={!open}
      >
        {ROUTER_ITEMS.map((item) => {
          const active = isActive(item, route);
          return (
            <li key={item.key}>
              <a
                className={"sitem stree-item" + (active ? " on" : "")}
                href={item.href}
                aria-current={active ? "page" : undefined}
                aria-label={item.ariaLabel || item.label}
                onClick={onNavigate}
              >
                <Ic name={item.icon} size={16} />
                <span className="trunc">{item.label}</span>
              </a>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/* Collapsed (icon-only) rail: the All tools icon opens a flyout with every
   tool and the Router pages, so the rail keeps the full navigation. The
   expanded sidebar and the phone drawer use the inline All tools group. */
function AllToolsRail({
  route,
  onNavigate,
}: {
  route: Route;
  onNavigate?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const menuId =
    "sidebar-alltools-flyout-" + useId().replace(/[^A-Za-z0-9_-]/g, "");
  const anchorRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);

  /* Place the flyout beside the icon, moved up when it would run off the
     bottom of the viewport. */
  useLayoutEffect(() => {
    if (!open) {
      return;
    }
    const menu = menuRef.current;
    const anchor = anchorRef.current;
    if (!menu || !anchor) {
      return;
    }
    const rect = anchor.getBoundingClientRect();
    const height = menu.offsetHeight;
    let top = rect.top - 4;
    if (top + height > window.innerHeight - 8) {
      top = Math.max(8, window.innerHeight - 8 - height);
    }
    menu.style.left = rect.right + 8 + "px";
    menu.style.top = top + "px";
  }, [open]);

  /* A pointer press outside the icon and the flyout closes it; Escape closes
     it and returns focus to the icon. */
  useEffect(() => {
    if (!open) {
      return undefined;
    }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (
        menuRef.current?.contains(target) ||
        anchorRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
        anchorRef.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener("pointerdown", onPointer, true);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onPointer, true);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  function go() {
    setOpen(false);
    onNavigate?.();
  }

  return (
    <>
      <button
        ref={anchorRef}
        type="button"
        className="sitem"
        aria-label="All tools"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        data-tip="All tools"
        data-tip-pos="right"
        onClick={() => setOpen((value) => !value)}
      >
        <Ic name="layout-grid" />
      </button>
      {open
        ? createPortal(
            <div
              ref={menuRef}
              id={menuId}
              className="pop side-fly enter"
              role="menu"
              aria-label="All tools"
              style={{ left: 0, top: 0 }}
            >
              <div className="side-fly-h" aria-hidden="true">
                All tools
              </div>
              {ALL_TOOLS_ITEMS.map((item) => {
                if (item.routerTree) {
                  return (
                    <Fragment key={item.key}>
                      <a
                        role="menuitem"
                        tabIndex={-1}
                        className={"mi" + (route.section === "router" ? " on" : "")}
                        href={item.href}
                        aria-label="Router"
                        onClick={go}
                      >
                        <Ic name={item.icon} size={16} />
                        <span className="trunc">Router</span>
                      </a>
                      {ROUTER_ITEMS.map((sub) => {
                        const active = isActive(sub, route);
                        return (
                          <a
                            key={sub.key}
                            role="menuitem"
                            tabIndex={-1}
                            className={"mi side-fly-child" + (active ? " on" : "")}
                            href={sub.href}
                            aria-current={active ? "page" : undefined}
                            aria-label={sub.ariaLabel || sub.label}
                            onClick={go}
                          >
                            <Ic name={sub.icon} size={16} />
                            <span className="trunc">{sub.label}</span>
                          </a>
                        );
                      })}
                    </Fragment>
                  );
                }
                const active = isActive(item, route);
                return (
                  <a
                    key={item.key}
                    role="menuitem"
                    tabIndex={-1}
                    className={"mi" + (active ? " on" : "")}
                    href={item.href}
                    aria-current={active ? "page" : undefined}
                    aria-label={item.ariaLabel || item.label}
                    onClick={go}
                  >
                    <Ic name={item.icon} size={16} />
                    <span className="trunc">{item.label}</span>
                  </a>
                );
              })}
            </div>,
            document.body
          )
        : null}
    </>
  );
}

export interface SidebarProps {
  route: Route;
  collapsed: boolean;
  onToggle: () => void;
  onLogout: () => void;
  onNavigate?: () => void;
  daemon: DaemonCard;
}

export function Sidebar({
  route,
  collapsed,
  onToggle,
  onLogout,
  onNavigate,
  daemon,
}: SidebarProps) {
  const daemonTip = daemon.title + " · " + daemon.meta;
  const narrow = useNarrow();
  /* The icon-only rail; the mobile drawer keeps the full tree. */
  const rail = collapsed && !narrow;
  const reviewPending = useReviewPending();
  const workbenchAttention = useWorkbenchAttention();
  const workflowNeeds = useWorkflowNeedsYou();
  const rooms = useRooms();
  /* Spec 100: a pinned row that is on screen carries the highlight, and its
     page above keeps quiet. */
  const pins = usePinGroups(route, rooms.rows);
  const pinnedPage = pins.some((group) => group.rows.some((row) => row.active));
  /* Same rule as the Chats "Needs you" filter: active rooms that are waiting
     or have a problem. Archived rooms are not counted. */
  const chatNeeds = rooms.rows.reduce(
    (total, row) => total + (!isArchived(row) && needsYou(row) ? 1 : 0),
    0
  );
  /* The inline All tools group opens on any route inside it; elsewhere the
     owner's saved choice applies, closed by default. Adjusted during render
     rather than in an effect so the first paint is already right. */
  const inTools = routeInAllTools(route);
  const [allTools, setAllTools] = useState(() => ({
    open: inTools || readAllToolsOpen(),
    inTools,
  }));
  if (allTools.inTools !== inTools) {
    setAllTools({ open: inTools || readAllToolsOpen(), inTools });
  }
  const allToolsOpen = allTools.open;
  const allToolsListId = "sidebar-all-tools";
  function toggleAllTools() {
    const next = !allToolsOpen;
    setAllTools({ open: next, inTools });
    saveAllToolsOpen(next);
  }
  function countFor(item: NavItem): { count?: number; countLabel?: string } {
    if (item.key === "chats") {
      return {
        count: chatNeeds,
        countLabel:
          chatNeeds === 1 ? "1 chat needs you" : chatNeeds + " chats need you",
      };
    }
    if (item.key === "workflows") {
      return {
        count: workflowNeeds,
        countLabel:
          workflowNeeds === 1
            ? "1 workflow needs you"
            : workflowNeeds + " workflows need you",
      };
    }
    if (item.key === "knowledge") {
      return { count: reviewPending };
    }
    if (item.key === "workbench") {
      return { count: workbenchAttention };
    }
    return {};
  }
  /* Spec 72 REQ-FA-042: a phone bubble dropped on the hide target comes back
     from here. */
  const bubbleHidden = useFloatingAgent().hidden;
  /* Spec 52: in the Lana.app window the traffic lights and the collapse
     toggle share the top row, and the brand moves below it. */
  const shell = isMacAppShell();
  const collapseButton = (
    <button
      type="button"
      className="ibtn ibtn-sm hide-m"
      aria-label="Collapse sidebar"
      aria-expanded={true}
      aria-controls="sidebar-nav"
      title="Collapse sidebar"
      onClick={onToggle}
    >
      <Ic name="panel-left" size={16} />
    </button>
  );
  return (
    <nav id="sidebar-nav" className="side" aria-label="Main">
      {shell ? (
        <div className="side-chrome" {...dragRegion(shell)}>
          {collapsed ? null : collapseButton}
        </div>
      ) : null}
      <div className="side-top">
        <div className="row" style={{ gap: 2 }}>
          <a
            className="ws grow"
            href="#/home"
            aria-label="Lana home"
            data-tip={collapsed ? daemonTip : undefined}
            data-tip-pos={collapsed ? "right" : undefined}
            onClick={onNavigate}
          >
            <LanaMark size={24} />
            <span className="ws-text grow">
              <span className="ws-name lana-word trunc">LΛNΛ</span>
              <span className="ws-sub trunc" title={daemonTip}>
                {daemon.meta}
              </span>
            </span>
          </a>
          {collapsed || shell ? null : collapseButton}
        </div>
      </div>

      <div className="side-scroll">
        {/* Spec 52: in the Lana.app window the topbar carries the expand
            toggle next to the traffic lights, so the rail does not. */}
        {collapsed && !shell ? (
          <button
            type="button"
            className="sitem"
            aria-label="Expand sidebar"
            aria-expanded={false}
            aria-controls="sidebar-nav"
            data-tip="Expand sidebar"
            data-tip-pos="right"
            onClick={onToggle}
          >
            <Ic name="panel-left" size={16} />
          </button>
        ) : null}

        {NAV_SECTIONS.map((section, index) => {
          if (section.allTools) {
            if (rail) {
              return (
                <div className="sgroup side-alltools" key={"section-" + index}>
                  <AllToolsRail route={route} onNavigate={onNavigate} />
                </div>
              );
            }
            return (
              <div className="sgroup side-alltools" key={"section-" + index}>
                <button
                  type="button"
                  className="sitem alltools-toggle"
                  aria-label="All tools"
                  aria-expanded={allToolsOpen}
                  aria-controls={allToolsListId}
                  onClick={toggleAllTools}
                >
                  <Ic name="layout-grid" />
                  <span className="trunc">{section.title || "All tools"}</span>
                  <Ic
                    name="chevron-right"
                    size={14}
                    className={"chev" + (allToolsOpen ? " open" : "")}
                  />
                </button>
                <div
                  id={allToolsListId}
                  className={"sub alltools-body" + (allToolsOpen ? " open" : "")}
                  hidden={!allToolsOpen}
                >
                  {section.items.map((item) =>
                    item.routerTree ? (
                      <RouterTree key={item.key} route={route} onNavigate={onNavigate} />
                    ) : (
                      <SItem
                        key={item.key}
                        item={item}
                        active={isActive(item, route)}
                        collapsed={collapsed}
                        onNavigate={onNavigate}
                        {...countFor(item)}
                      />
                    )
                  )}
                </div>
              </div>
            );
          }
          const items = section.items.map((item) => (
            <SItem
              key={item.key}
              item={item}
              active={isActive(item, route) && !pinnedPage}
              collapsed={collapsed}
              onNavigate={onNavigate}
              {...countFor(item)}
            />
          ));
          if (!section.title) {
            return (
              <Fragment key={"section-" + index}>
                {items}
                {pins.map((group) => (
                  <SidebarPins key={group.section} group={group} rail={rail} onNavigate={onNavigate} />
                ))}
              </Fragment>
            );
          }
          return (
            <div className="sgroup" key={section.title}>
              <div className="sgroup-h">{section.title}</div>
              {items}
            </div>
          );
        })}
      </div>

      <div className="side-bot">
        {narrow && bubbleHidden ? (
          <button
            type="button"
            className="sitem"
            onClick={() => {
              setHidden(false);
              if (onNavigate) {
                onNavigate();
              }
            }}
          >
            <Ic name="messages-square" />
            <span className="trunc">Show agent bubble</span>
          </button>
        ) : null}
        <SItem
          item={SETTINGS_ITEM}
          active={route.section === SETTINGS_ITEM.key}
          collapsed={collapsed}
          onNavigate={onNavigate}
        />
        <div className="row">
          <span
            className="av md"
            aria-hidden="true"
            style={{ background: "var(--surface-3)", color: "var(--text-2)" }}
          >
            OW
          </span>
          <span className="trunc grow">Owner</span>
          <button
            type="button"
            className="ibtn ibtn-sm"
            aria-label="Log out"
            title="Log out"
            onClick={onLogout}
          >
            <Ic name="log-out" size={16} />
          </button>
        </div>
      </div>
    </nav>
  );
}
