import { Fragment, Suspense, lazy, useCallback, useEffect, useState } from "react";
import { holdLayout } from "./layout-motion";
import type { ReactNode } from "react";
import { authSession, logout as apiLogout } from "../api/auth";
import { setCSRF, setUnauthorizedHandler } from "../api/client";
import { daemonInfo as fetchDaemonInfo } from "../api/daemon";
import type { DaemonInfo } from "../api/daemon";
import {
  applyTheme,
  readTheme,
  saveTheme,
  themeLabel,
  watchSystemTheme,
} from "./theme";
import type { ThemeChoice } from "./theme";
import { DEFAULT_ROUTE, redirectHash, parseRoute, safeNextHash } from "./router";
import type { Route } from "./router";
import {
  Sidebar,
  autoRail,
  effectiveCollapsed,
  isBarePage,
  readCollapsed,
  saveCollapsed,
  useNarrow,
} from "./Sidebar";
import type { DaemonCard } from "./Sidebar";
import { dragRegion, isMacAppShell, topbarToggle } from "./shell";
import { useAnnounce } from "../ui/ui";
import { useAgentLabel } from "../views/agent-label";
import { Ic } from "../ui/icons";
import { LoginLoading, LoginPage } from "../views/login";
import { WelcomePage } from "../views/welcome";
import { ForgotPage } from "../views/forgot";
import { HomePage } from "../views/home";
import { ChatsPage } from "../views/chats";
import { WorkflowsPage } from "../views/workflows";
import { UsagePage } from "../views/usage-page";
import { LogsPage } from "../views/logs";
import { ToolDetailPage } from "../views/tool-detail";
import { SchedulesPage } from "../views/schedules";
import { CalendarPage } from "../views/calendar";
import { WorkflowPage } from "../views/workflow-page";
import { NotFoundPage } from "../views/placeholder";
import { SettingsGeneralPage } from "../views/settings-general";
import { SettingsMemoryPage } from "../views/settings-memory";
import { SettingsRemotePage } from "../views/settings-remote";
import { SettingsDevicesPage } from "../views/settings-devices";
import { SettingsWorkbenchPage } from "../views/settings-workbench";
import { SettingsHooksPage } from "../views/coding-agents";
import { PairingDialog } from "./pairing-dialog";
import { DeviceToasts } from "./device-toasts";
import { resetDevicesStore, startDevicesStore } from "../api/devices";
import { SessionsWorkspace } from "../views/sessions";
import { SessionDraftProvider } from "../views/new-session";
import { RouterPage, routerCrumbs } from "../views/router/router-page";
import {
  SettingsSecretsPage,
  SettingsConfigPage,
  SettingsAuditPage,
} from "../views/settings-pages";
import { AgentsPage } from "../views/agents";
import { AgentDetailPage } from "../views/agent-detail";
import { SkillsPage, SkillEditorPage } from "../views/skills";
import { KnowledgePage } from "../views/knowledge";
import { ConnectGooglePage, ConnectPage } from "../views/connect";
import { McpDetailPage } from "../views/mcp";
import { SetupWizard, setupNeeded } from "../views/setup";
import { ChannelsPage, TelegramPage } from "../views/channels";
import { UpdateCard } from "../views/update-card";
import { FloatingAgent } from "../views/floating-agent";

/* Spec 55: xterm.js is large, so the Workbench page loads on first visit. */
const WorkbenchPage = lazy(() => import("../views/workbench").then((m) => ({ default: m.WorkbenchPage })));
const ProjectsPage = lazy(() => import("../views/projects").then((m) => ({ default: m.ProjectsPage })));
const ProjectPage = lazy(() => import("../views/project-page").then((m) => ({ default: m.ProjectPage })));

type AuthState = "checking" | "loggedIn" | "loggedOut";

const initialTheme = readTheme();
applyTheme(initialTheme);

function useRoute(): Route {
  const [route, setRoute] = useState<Route>(() =>
    parseRoute(window.location.hash)
  );
  useEffect(() => {
    const update = () => {
      /* API-RTR-017: an old hash (#/settings/providers) is replaced by its
         new place without adding a history entry. */
      const target = redirectHash(window.location.hash || "");
      if (target) {
        window.history.replaceState(null, "", target);
      }
      setRoute(parseRoute(window.location.hash));
    };
    window.addEventListener("hashchange", update);
    if (!window.location.hash || window.location.hash === "#") {
      window.location.hash = DEFAULT_ROUTE;
    } else {
      update();
    }
    return () => window.removeEventListener("hashchange", update);
  }, []);
  return route;
}

function routeContent(
  route: Route,
  theme: ThemeChoice,
  onThemeChange: (choice: ThemeChoice) => void
): ReactNode {
  const params = route.params || {};
  switch (route.view) {
    case "login":
    case "welcome":
    case "forgot":
      return (
        <main id="main" className="page">
          <p className="muted">Opening sessions.</p>
        </main>
      );
    case "home":
      return <HomePage />;
    case "chats":
      return <ChatsPage />;
    case "chats-archived":
      return <ChatsPage archived />;
    case "chat":
      return (
        <ChatsPage
          roomName={params.name}
          draft={params.draft}
          project={params.project}
          focusSession={params.session}
          restartRequired={params.restart === "1"}
        />
      );
    case "usage":
      return <UsagePage />;
    case "projects":
      return (
        <Suspense fallback={<main id="main" className="page"><p className="muted">Opening Projects.</p></main>}>
          <ProjectsPage />
        </Suspense>
      );
    case "project":
      return (
        <Suspense fallback={<main id="main" className="page"><p className="muted">Opening project.</p></main>}>
          <ProjectPage key={params.id} id={params.id || ""} tab={params.tab || "chats"} agent={params.agent} />
        </Suspense>
      );
    case "logs":
      return <LogsPage />;
    case "tool":
      return <ToolDetailPage key={params.id} id={params.id || ""} />;
    case "schedules":
      return <SchedulesPage />;
    case "calendar":
      return <CalendarPage params={route.params || {}} />;
    case "workflows":
      return <WorkflowsPage />;
    case "workbench":
      return (
        <Suspense fallback={<main id="main" className="page"><p className="muted">Opening Workbench.</p></main>}>
          <WorkbenchPage />
        </Suspense>
      );
    case "workflow-new":
      return <WorkflowPage key="new" tab="editor" />;
    case "workflow":
      return <WorkflowPage key={params.id} id={params.id} tab="editor" />;
    case "workflow-runs":
      return <WorkflowPage key={params.id} id={params.id} tab="runs" />;
    case "workflow-run":
      return <WorkflowPage key={params.id} id={params.id} tab="runs" run={params.run} />;
    case "workflow-settings":
      return <WorkflowPage key={params.id} id={params.id} tab="settings" />;
    case "sessions":
      return <SessionsWorkspace />;
    case "new-session":
      return <SessionsWorkspace newSession={true} />;
    case "session":
      return <SessionsWorkspace selectedId={params.id} />;
    case "router":
      return <RouterPage tab={params.tab || "providers"} provider={params.provider} />;
    case "agents":
      return <AgentsPage />;
    case "agent":
      return <AgentDetailPage name={params.name} tab={params.tab} />;
    case "skills":
      return <SkillsPage />;
    case "knowledge":
      return <KnowledgePage params={route.params || {}} />;
    case "new-skill":
      return <SkillEditorPage isNew={true} />;
    case "skill":
      return (
        <SkillEditorPage
          key={(params.scope || "") + "/" + (params.name || "")}
          scope={params.scope}
          name={params.name}
        />
      );
    case "connect":
      return <ConnectPage />;
    case "connect-google":
      return <ConnectGooglePage />;
    case "mcp-detail":
      return <McpDetailPage key={params.name} name={params.name || ""} />;
    case "channels":
      return <ChannelsPage />;
    case "telegram":
      return <TelegramPage />;
    case "settings":
      switch (params.tab) {
        case "general":
          return (
            <SettingsGeneralPage theme={theme} onThemeChange={onThemeChange} />
          );
        case "memory":
          return <SettingsMemoryPage />;
        case "workbench":
          return <SettingsWorkbenchPage />;
        case "remote":
          return <SettingsRemotePage />;
        case "devices":
          return <SettingsDevicesPage />;
        case "secrets":
          return <SettingsSecretsPage />;
        case "config":
          return <SettingsConfigPage />;
        case "hooks":
          return <SettingsHooksPage />;
        case "audit":
          return <SettingsAuditPage />;
        default:
          return <NotFoundPage path={route.path} />;
      }
    case "setup":
      return <SetupWizard key={params.step} step={params.step} />;
    default:
      return <NotFoundPage path={route.path} />;
  }
}

interface Crumb {
  label: string;
  /* Absent on the trail's last crumb, which is the current page. */
  href?: string;
}

function titleCase(value: string): string {
  return value ? value.charAt(0).toUpperCase() + value.slice(1) : value;
}

/* The topbar trail, e.g. "Agents / cody", "Settings / Providers". The label
   resolver turns an agent ID into its display name. */
export function crumbsFor(
  route: Route,
  label: (name: string | null | undefined) => string,
  projectCrumb?: { id: string; name: string } | null
): Crumb[] {
  const params = route.params || {};
  switch (route.view) {
    case "home":
      return [{ label: "Home" }];
    case "chats":
      return [{ label: "Chats" }];
    case "chats-archived":
      return [{ label: "Chats", href: "#/chats" }, { label: "Archived" }];
    case "chat":
      return [
        { label: "Chats", href: "#/chats" },
        { label: label(params.name) || "Chat" },
      ];
    case "usage":
      return [{ label: "Usage & cost" }];
    case "projects":
      return [{ label: "Projects" }];
    case "project":
      return [
        { label: "Projects", href: "#/projects" },
        {
          label:
            (projectCrumb &&
              projectCrumb.id === params.id &&
              projectCrumb.name) ||
            params.id ||
            "Project",
        },
      ];
    case "logs":
      return [{ label: "Logs" }];
    case "tool":
      return [{ label: "Connect", href: "#/connect" }, { label: params.id || "Tool" }];
    case "schedules":
      return [{ label: "Schedules" }];
    case "calendar":
      return [{ label: "Calendar" }];
    case "workflows":
      return [{ label: "Workflows" }];
    case "workbench":
      return [{ label: "Workbench" }];
    case "workflow-new":
      return [{ label: "Workflows", href: "#/workflows" }, { label: "New workflow" }];
    case "workflow":
    case "workflow-runs":
    case "workflow-run":
    case "workflow-settings":
      return [{ label: "Workflows", href: "#/workflows" }, { label: params.id || "Workflow" }];
    case "sessions":
    case "new-session":
    case "session":
      return [{ label: "History" }];
    case "router":
      return routerCrumbs(params.tab || "providers", params.provider);
    case "agents":
      return [{ label: "Agents" }];
    case "agent":
      return [
        { label: "Agents", href: "#/agents" },
        { label: label(params.name) || "Agent" },
      ];
    case "skills":
      return [{ label: "Skills" }];
    case "new-skill":
      return [
        { label: "Skills", href: "#/skills" },
        { label: "New skill" },
      ];
    case "skill":
      return [
        { label: "Skills", href: "#/skills" },
        { label: params.name || "Skill" },
      ];
    case "knowledge":
      return [{ label: "Knowledge" }];
    case "connect":
      return [{ label: "Connect" }];
    case "connect-google":
      return [{ label: "Connect", href: "#/connect" }, { label: "Google" }];
    case "mcp-detail":
      return [
        { label: "Connect", href: "#/connect" },
        { label: params.name || "Server" },
      ];
    case "channels":
      return [{ label: "Channels" }];
    case "telegram":
      return [
        { label: "Channels", href: "#/channels" },
        { label: "Telegram" },
      ];
    case "settings":
      return [
        { label: "Settings", href: "#/settings/general" },
        {
          label:
            params.tab === "remote"
              ? "Remote access"
              : titleCase(params.tab || "general"),
        },
      ];
    default:
      return [{ label: "Not found" }];
  }
}

function formatUptime(milliseconds: number): string {
  if (!Number.isFinite(milliseconds) || milliseconds < 0) {
    return "uptime unknown";
  }
  const totalMinutes = Math.floor(milliseconds / 60000);
  if (totalMinutes < 1) {
    return "up just now";
  }
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  if (hours > 0) {
    return "up " + hours + " h " + minutes + " min";
  }
  return "up " + minutes + " min";
}

type DaemonState = DaemonInfo | { unavailable: true };

function daemonCard(info: DaemonState | null): DaemonCard {
  if (!info) {
    return {
      state: "loading",
      title: "Checking daemon…",
      meta: window.location.host,
    };
  }
  if ("unavailable" in info) {
    return {
      state: "unavailable",
      title: "Daemon status unavailable",
      meta: window.location.host,
    };
  }
  const address = info.addr || window.location.host;
  return {
    state: "running",
    title: "Daemon running",
    meta: address + " · " + formatUptime(info.uptime_ms),
  };
}

/* The remount key of the content area. Switching tabs inside one page (agent
   profile, workflow, settings) or picking another item in a list + detail
   page (chats, history) keeps the page mounted, so it neither reloads nor
   replays the page-enter animation (owner report 2026-11-05). */
export function pageKey(route: Route): string {
  const params = route.params || {};
  switch (route.view) {
    case "agent":
      return "agent:" + (params.name || "");
    case "workflow":
    case "workflow-runs":
    case "workflow-run":
    case "workflow-settings":
      return "workflow:" + (params.id || "");
    case "settings":
      return "settings";
    case "router":
      return "router:" + (params.tab || "providers") + (params.provider ? "/" + params.provider : "");
    case "chats":
    case "chats-archived":
    case "chat":
      return "chats";
    case "projects":
      return "projects";
    case "project":
      return "project:" + (params.id || "");
    case "sessions":
    case "new-session":
    case "session":
      return "sessions";
    default:
      return route.path;
  }
}

export function App() {

  const route = useRoute();
  /* The page-enter animation plays once per page: after it, the content is
     marked settled so a tab panel or list item that mounts later shows at
     once (owner report 2026-11-05). */
  const currentPage = pageKey(route);
  const settleRoute = useCallback((node: HTMLDivElement | null) => {
    if (!node) {
      return;
    }
    window.setTimeout(() => node.classList.add("settled"), 700);
  }, []);
  const announce = useAnnounce();
  const label = useAgentLabel();
  const [projectCrumb, setProjectCrumb] = useState<{ id: string; name: string } | null>(null);
  const [auth, setAuth] = useState<AuthState>("checking");
  const [theme, setTheme] = useState<ThemeChoice>(initialTheme);
  const [savedCollapsed, setSavedCollapsed] = useState(readCollapsed);
  /* Workbench UX r2: the Workbench shows the icon rail while it is open
     (desktop widths); its toggle expands it for this visit only, so the
     saved preference stays as it is. */
  const narrow = useNarrow();
  const [workbenchOverride, setWorkbenchOverride] = useState<boolean | null>(null);
  const onAutoRail = autoRail(route.view, narrow);
  const collapsed = effectiveCollapsed(savedCollapsed, route.view, narrow, workbenchOverride);
  /* Leaving the Workbench drops its override (state adjusted while
     rendering, so no frame shows the stale value). */
  const [wasAutoRail, setWasAutoRail] = useState(onAutoRail);
  if (wasAutoRail !== onAutoRail) {
    setWasAutoRail(onAutoRail);
    if (!onAutoRail) {
      setWorkbenchOverride(null);
    }
  }
  // Pause decorative loops in background windows without rendering the app
  // again or interrupting transitions, streams and notification delivery.
  useEffect(() => {
    const root = document.documentElement;
    const sync = () => root.toggleAttribute("data-window-inactive", document.hidden || !document.hasFocus());
    sync();
    document.addEventListener("visibilitychange", sync);
    window.addEventListener("focus", sync);
    window.addEventListener("blur", sync);
    return () => {
      document.removeEventListener("visibilitychange", sync);
      window.removeEventListener("focus", sync);
      window.removeEventListener("blur", sync);
      root.removeAttribute("data-window-inactive");
    };
  }, []);

  const [mnav, setMnav] = useState(false);
  /* Pages without the topbar (the Workbench) open the phone navigation
     drawer with this event. */
  useEffect(() => {
    const open = () => setMnav(true);
    window.addEventListener("lana:open-nav", open);
    return () => window.removeEventListener("lana:open-nav", open);
  }, []);
  /* Spec 94: the project page publishes its loaded name for the topbar. */
  useEffect(() => {
    const update = (event: Event) => {
      const detail = (event as CustomEvent<{ id?: string; name?: string }>).detail;
      if (detail && detail.id && detail.name) {
        setProjectCrumb({ id: detail.id, name: detail.name });
      } else {
        setProjectCrumb(null);
      }
    };
    window.addEventListener("lana:project-crumb", update);
    return () => window.removeEventListener("lana:project-crumb", update);
  }, []);
  const [daemonInfo, setDaemonInfo] = useState<DaemonState | null>(null);

  useEffect(() => {
    applyTheme(theme);
    if (theme !== "system") {
      return undefined;
    }
    return watchSystemTheme(() => {
      applyTheme("system");
    });
  }, [theme]);

  useEffect(() => {
    let alive = true;
    setUnauthorizedHandler(() => {
      setCSRF("");
      setAuth((current) => {
        if (current === "loggedIn") {
          announce("Your session expired. Please log in again.");
        }
        return "loggedOut";
      });
    });

    authSession()
      .then((session) => {
        if (!alive) {
          return;
        }
        setCSRF(session.csrf);
        setAuth("loggedIn");
      })
      .catch(() => {
        if (!alive) {
          return;
        }
        setCSRF("");
        setAuth("loggedOut");
      });

    return () => {
      alive = false;
      setUnauthorizedHandler(null);
    };
  }, [announce]);

  useEffect(() => {
    if (
      auth === "loggedIn" &&
      (route.view === "login" ||
        route.view === "welcome" ||
        route.view === "forgot")
    ) {
      /* A signed-in browser that opens a sign-in link with next (spec #41)
         goes straight to that page. */
      const next = route.view === "welcome" ? safeNextHash(route.params.next) : "";
      window.location.hash = next || DEFAULT_ROUTE;
    }
  }, [auth, route.view, route.params.next]);

  useEffect(() => {
    if (
      auth === "loggedIn" &&
      route.view === "setup" &&
      route.params.step === "unlock"
    ) {
      /* Already unlocked: step 1 is done. React requires this hash change in
         an effect instead of the render body. */
      window.location.hash = DEFAULT_ROUTE;
    }
  }, [auth, route.view, route.params.step]);

  useEffect(() => {
    if (auth !== "loggedIn") {
      return undefined;
    }
    let alive = true;
    /* REQ-WEB-032: a fresh install continues with the setup wizard. */
    setupNeeded()
      .then((needed) => {
        if (alive && needed && !window.location.hash.startsWith("#/setup/")) {
          window.location.hash = "#/setup/connect";
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [auth]);

  useEffect(() => {
    if (auth !== "loggedIn") {
      return undefined;
    }
    let alive = true;
    fetchDaemonInfo()
      .then((info) => {
        if (alive) {
          setDaemonInfo(info);
        }
      })
      .catch(() => {
        if (alive) {
          setDaemonInfo({ unavailable: true });
        }
      });
    return () => {
      alive = false;
    };
  }, [auth]);

  useEffect(() => {
    if (auth !== "loggedIn") {
      return undefined;
    }
    return startDevicesStore();
  }, [auth]);

  function changeTheme(choice: ThemeChoice) {
    saveTheme(choice);
    setTheme(choice);
    announce("Theme set to " + themeLabel(choice) + ".");
  }

  function toggleSidebar() {
    const next = !collapsed;
    holdLayout();
    if (onAutoRail) {
      setWorkbenchOverride(next);
    } else {
      saveCollapsed(next);
      setSavedCollapsed(next);
    }
    announce(next ? "Sidebar collapsed." : "Sidebar expanded.");
  }

  function authenticated(csrf: string) {
    setCSRF(csrf);
    setAuth("loggedIn");
    /* After the claim, a sign-in link with a safe next (spec #41) opens that
       page instead of the default one. */
    const target =
      (route.view === "welcome" && safeNextHash(route.params.next)) || DEFAULT_ROUTE;
    if (window.location.hash !== target) {
      window.location.hash = target;
    }
  }

  async function logout() {
    try {
      await apiLogout();
    } catch {
      /* The cookie may already be gone; clear the page either way. */
    }
    setCSRF("");
    resetDevicesStore();
    setAuth("loggedOut");
    window.location.hash = "#/login";
    announce("Signed out.");
  }

  if (auth === "checking") {
    return <LoginLoading />;
  }

  if (auth !== "loggedIn") {
    if (route.view === "welcome") {
      return (
        <WelcomePage code={route.params.code} onLoggedIn={authenticated} />
      );
    }
    if (route.view === "forgot") {
      return <ForgotPage onLoggedIn={authenticated} />;
    }
    return <LoginPage onLoggedIn={authenticated} />;
  }

  if (route.view === "setup" && route.params.step === "unlock") {
    /* Already unlocked: step 1 is done; the effect above returns home. */
    return <LoginLoading />;
  }

  if (route.view === "setup") {
    /* The wizard is a full page with its own progress rail (mockup 02-05). */
    return <SetupWizard key={route.params.step} step={route.params.step} />;
  }

  const daemon = daemonCard(daemonInfo);
  const crumbs = crumbsFor(route, label, projectCrumb);
  const shell = isMacAppShell();
  return (
    <div
      className={
        "shell" + (collapsed ? " collapsed" : "") + (mnav ? " mnav" : "")
      }
    >
      <Sidebar
        route={route}
        collapsed={collapsed}
        onToggle={toggleSidebar}
        onLogout={logout}
        onNavigate={() => setMnav(false)}
        daemon={daemon}
      />
      {mnav ? (
        <div
          className="side-scrim"
          aria-hidden="true"
          onClick={() => setMnav(false)}
        />
      ) : null}
      {/* Spec 55 and 96: the Workbench and Knowledge fill the whole height;
          their own bars carry the navigation, so the shell topbar is hidden. */}
      <div className={isBarePage(route.view) ? "main is-bare" : "main"}>
        <header className="topbar" {...dragRegion(shell)}>
          <button
            type="button"
            className="ibtn mnav-btn"
            aria-label="Open navigation"
            onClick={() => setMnav(true)}
          >
            <Ic name="menu" size={16} />
          </button>
          {topbarToggle(shell, collapsed) ? (
            <button
              type="button"
              className="ibtn ibtn-sm hide-m topbar-toggle"
              aria-label="Expand sidebar"
              aria-expanded={false}
              aria-controls="sidebar-nav"
              title="Expand sidebar"
              onClick={toggleSidebar}
            >
              <Ic name="panel-left" size={16} />
            </button>
          ) : null}
          <nav className="crumbs trunc" aria-label="Breadcrumb">
            {crumbs.map((crumb, index) => (
              <Fragment key={crumb.label + "-" + index}>
                {index > 0 ? <span className="sep">/</span> : null}
                {crumb.href ? (
                  <a href={crumb.href}>{crumb.label}</a>
                ) : (
                  <span className="cur">{crumb.label}</span>
                )}
              </Fragment>
            ))}
          </nav>
        </header>
        <SessionDraftProvider>
          <div
            className="content fx-route"
            id="main-content"
            tabIndex={-1}
            key={currentPage}
            ref={settleRoute}
          >
            {routeContent(route, theme, changeTheme)}
          </div>
        </SessionDraftProvider>
      </div>
      {/* Spec 72: the floating agent on every page but Chats. */}
      <FloatingAgent route={route} />
      {/* Spec 36: the self-update card floats over every signed-in page. */}
      <UpdateCard />
      {/* Spec 95: global pairing dialog and offline toast. */}
      <PairingDialog />
      <DeviceToasts />
    </div>
  );
}
