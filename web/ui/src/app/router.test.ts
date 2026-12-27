import { describe, expect, it } from "vitest";
import {
  AGENT_TABS,
  LEGACY_SETTINGS_TABS,
  PROJECT_TABS,
  ROUTER_TABS,
  ROUTE_REDIRECTS,
  ROUTE_TABLE,
  SETTINGS_TABS,
  SETUP_STEPS,
  parseRoute,
  redirectHash,
  safeNextHash,
} from "./router";

const ROUTES = [
  "#/home",
  "#/chats",
  "#/chats/{name}",
  "#/projects",
  "#/projects/{id}",
  "#/projects/{id}/{tab}",
  "#/projects/{id}/chats/{agent}",
  "#/workflows",
  "#/usage",
  "#/history",
  "#/sessions",
  "#/sessions/new",
  "#/sessions/{id}",
  "#/router",
  "#/router/{tab}",
  "#/router/providers/{provider}",
  "#/agents",
  "#/agents/{name}/{tab}",
  "#/skills",
  "#/skills/{scope}/{name}",
  "#/skills/new",
  "#/connect",
  "#/connect/app/google",
  "#/connect/{name}",
  "#/channels",
  "#/channels/telegram",
  "#/settings/{tab}",
  "#/setup/{step}",
  "#/welcome",
  "#/forgot",
];

const SEGMENTS = [
  "general",
  "persona",
  "tools",
  "skills",
  "mcp",
  "rules",
  "workspace",
  "providers",
  "secrets",
  "config",
  "hooks",
  "audit",
  "unlock",
  "provider",
  "connect",
  "agent",
  "ready",
  "review",
  "chats",
  "files",
  "instructions",
  "agents",
  "settings",
];

describe("route table", () => {
  it("lists the same routes as the requirement", () => {
    const paths = ROUTE_TABLE.map((entry) => entry.path);
    for (const route of ROUTES) {
      expect(paths).toContain(route);
    }
  });

  it("lists the tab and step segments", () => {
    const segments = new Set<string>();
    for (const entry of ROUTE_TABLE) {
      for (const tab of entry.tabs || []) {
        segments.add(tab);
      }
      for (const step of entry.steps || []) {
        segments.add(step);
      }
    }
    for (const segment of SEGMENTS) {
      expect(segments.has(segment)).toBe(true);
    }
    expect(AGENT_TABS).toContain("workspace");
    expect(SETTINGS_TABS).toContain("audit");
    /* Spec 57: Settings > Remote access. */
    expect(SETTINGS_TABS).toContain("remote");
    expect(LEGACY_SETTINGS_TABS).toContain("agents");
    expect(SETUP_STEPS).toContain("ready");
    expect(SETUP_STEPS).toContain("review");
  });

  it("resolves agent tabs and setup steps", () => {
    const agent = parseRoute("#/agents/coder/persona");
    expect(agent.view).toBe("agent");
    expect(agent.params).toEqual({ name: "coder", tab: "persona" });

    const setup = parseRoute("#/setup/provider");
    expect(setup.view).toBe("setup");
    expect(setup.params).toEqual({ step: "provider" });

    const review = parseRoute("#/setup/review");
    expect(review.view).toBe("setup");
    expect(review.params).toEqual({ step: "review" });

    const skill = parseRoute("#/skills/global/review");
    expect(skill.view).toBe("skill");
    expect(skill.params).toEqual({ scope: "global", name: "review" });
  });

  /* REQ-ROOM-010: the Overview tab is the default for #/agents/{name}. */
  it("defaults the agent profile to the overview tab", () => {
    const agent = parseRoute("#/agents/dana");
    expect(agent.view).toBe("agent");
    expect(agent.params).toEqual({ name: "dana", tab: "overview" });
    expect(AGENT_TABS[0]).toBe("overview");
  });

  it("parses the sign-in code from the hash query", () => {
    const welcome = parseRoute("#/welcome?code=abc123");
    expect(welcome.view).toBe("welcome");
    expect(welcome.params).toEqual({ code: "abc123" });

    expect(parseRoute("#/welcome").view).toBe("welcome");
    expect(parseRoute("#/forgot").view).toBe("forgot");
  });

  it("maps unknown routes to not-found", () => {
    expect(parseRoute("#/nope").view).toBe("not-found");
    expect(parseRoute("#/agents/coder/bogus").view).toBe("not-found");
    expect(parseRoute("#/setup/bogus").view).toBe("not-found");
    expect(parseRoute("#/settings/bogus").view).toBe("not-found");
  });

  it("keeps the rev 1 aliases and the default route", () => {
    expect(parseRoute("").path).toBe("#/chats");
    expect(parseRoute("#/").view).toBe("chats");
    expect(parseRoute("#/login").view).toBe("login");
    expect(parseRoute("#/new").path).toBe("#/sessions/new");
    expect(parseRoute("#/new").view).toBe("new-session");
  });

  /* REQ-ROOM-012: the default page is Chats; History reuses the sessions view. */
  it("resolves the chats and history routes", () => {
    const chats = parseRoute("#/chats");
    expect(chats.view).toBe("chats");
    expect(chats.section).toBe("chats");

    const chat = parseRoute("#/chats/dana");
    expect(chat.view).toBe("chat");
    expect(chat.section).toBe("chats");
    expect(chat.params).toEqual({ name: "dana" });

    const history = parseRoute("#/history");
    expect(history.view).toBe("sessions");
    expect(history.section).toBe("sessions");
  });

  /* API-RTR-017 revision 2: the Router pages, Providers by default, and one
     provider's page. */
  it("resolves the router pages and a provider page", () => {
    const home = parseRoute("#/router");
    expect(home.view).toBe("router");
    expect(home.section).toBe("router");
    expect(home.params).toEqual({ tab: "providers" });

    for (const tab of ["providers", "combos", "usage", "quota", "logs", "endpoint"]) {
      const route = parseRoute("#/router/" + tab);
      expect(route.view).toBe("router");
      expect(route.params.tab).toBe(tab);
    }
    expect(ROUTER_TABS).toEqual(["providers", "combos", "usage", "quota", "logs", "endpoint"]);
    expect(parseRoute("#/router/bogus").view).toBe("not-found");

    const detail = parseRoute("#/router/providers/gemini");
    expect(detail.view).toBe("router");
    expect(detail.params).toEqual({ tab: "providers", provider: "gemini" });
  });

  it("redirects the old router tabs", () => {
    expect(ROUTE_REDIRECTS["#/router/overview"]).toBe("#/router/usage");
    expect(ROUTE_REDIRECTS["#/router/proxy"]).toBe("#/router/endpoint");
    expect(ROUTE_REDIRECTS["#/router/models"]).toBe("#/router/providers");
    const overview = parseRoute("#/router/overview");
    expect(overview.params.tab).toBe("usage");
    expect(overview.path).toBe("#/router/usage");
    expect(parseRoute("#/router/proxy").params.tab).toBe("endpoint");
    expect(parseRoute("#/router/models").params.tab).toBe("providers");
  });

  it("redirects the old settings providers tab to the router", () => {
    const route = parseRoute("#/settings/providers");
    expect(route.view).toBe("router");
    expect(route.params.tab).toBe("providers");
    expect(route.path).toBe("#/router/providers");
    expect(SETTINGS_TABS).not.toContain("providers");
    expect(parseRoute("#/settings/secrets").view).toBe("settings");
  });

  it("accepts only safe in-app next hashes", () => {
    for (const ok of ["#/chats", "#/workflows", "#/calendar", "#/router", "#/home", "#/sessions/abc-1"]) {
      expect(safeNextHash(ok)).toBe(ok);
    }
    for (const bad of [
      undefined,
      "",
      "#/",
      "chats",
      "/#/chats",
      "https://evil.example/#/chats",
      "javascript:alert(1)",
      "#//evil.example",
      "#/welcome?code=x",
      "#/login",
      "#/forgot",
      "#/chats x",
      "#/a<b",
      "#/" + "a".repeat(300),
    ]) {
      expect(safeNextHash(bad)).toBe("");
    }
    const route = parseRoute("#/welcome?code=abc&next=%23%2Fcalendar");
    expect(route.view).toBe("welcome");
    expect(route.params.code).toBe("abc");
    expect(safeNextHash(route.params.next)).toBe("#/calendar");
  });
});

describe("spec 57 remote access route", () => {
  it("opens Settings > Remote access", () => {
    const route = parseRoute("#/settings/remote");
    expect(route.view).toBe("settings");
    expect(route.params.tab).toBe("remote");
  });
});

describe("spec 94 projects routes (REQ-PJ-020)", () => {
  it("opens the projects list at #/projects", () => {
    const route = parseRoute("#/projects");
    expect(route.view).toBe("projects");
    expect(route.section).toBe("projects");
    expect(route.params).toEqual({});
    expect(route.path).toBe("#/projects");
  });

  it("opens a project with the chats tab by default", () => {
    const route = parseRoute("#/projects/postmen");
    expect(route.view).toBe("project");
    expect(route.section).toBe("projects");
    expect(route.params).toEqual({ id: "postmen", tab: "chats" });
  });

  it("resolves every project tab and rejects an unknown one", () => {
    expect(PROJECT_TABS).toEqual([
      "chats",
      "tasks",
      "files",
      "instructions",
      "agents",
      "settings",
    ]);
    for (const tab of PROJECT_TABS) {
      const route = parseRoute("#/projects/postmen/" + tab);
      expect(route.view).toBe("project");
      expect(route.section).toBe("projects");
      expect(route.params).toEqual({ id: "postmen", tab });
    }
    expect(parseRoute("#/projects/postmen/bogus").view).toBe("not-found");
  });

  it("resolves the project chat view at #/projects/{id}/chats/{agent}", () => {
    const route = parseRoute("#/projects/postmen/chats/qa-engineer");
    expect(route.view).toBe("project");
    expect(route.section).toBe("projects");
    expect(route.params).toEqual({
      id: "postmen",
      tab: "chats",
      agent: "qa-engineer",
    });
  });
});

describe("spec 97 hooks settings route", () => {
  it("opens Settings > Hooks", () => {
    expect(parseRoute("#/settings/hooks").params.tab).toBe("hooks");
  });
});

describe("spec 89 workbench settings route", () => {
  it("opens Settings > Workbench", () => {
    const route = parseRoute("#/settings/workbench");
    expect(route.view).toBe("settings");
    expect(route.params.tab).toBe("workbench");
  });
});

describe("theme UX 4 tasks and usage routes", () => {
  it("redirects the old Tasks links to Workflows and Schedules", () => {
    expect(ROUTE_REDIRECTS["#/tasks"]).toBe("#/workflows");

    const route = parseRoute("#/tasks");
    expect(route.view).toBe("workflows");
    expect(route.section).toBe("workflows");
    expect(route.params).toEqual({});
    expect(route.path).toBe("#/workflows");

    const automations = parseRoute("#/tasks?tab=automations");
    expect(automations.view).toBe("workflows");
    expect(automations.path).toBe("#/workflows");

    const schedules = parseRoute("#/tasks?tab=schedules");
    expect(schedules.view).toBe("schedules");
    expect(schedules.section).toBe("schedules");
    expect(schedules.params).toEqual({});
    expect(schedules.path).toBe("#/schedules");
  });

  it("rewrites the old Tasks hashes in the address bar", () => {
    expect(redirectHash("#/tasks")).toBe("#/workflows");
    expect(redirectHash("#/tasks?tab=automations")).toBe("#/workflows");
    expect(redirectHash("#/tasks?tab=schedules")).toBe("#/schedules");
    expect(redirectHash("#/settings/providers?tab=x")).toBe("#/router/providers?tab=x");
    expect(redirectHash("#/workflows")).toBe("");
  });

  it("opens Usage & cost at #/usage", () => {
    const route = parseRoute("#/usage");
    expect(route.view).toBe("usage");
    expect(route.section).toBe("usage");
    expect(route.path).toBe("#/usage");
  });

  it("resolves the workflows and schedules routes", () => {
    const workflows = parseRoute("#/workflows");
    expect(workflows.view).toBe("workflows");
    expect(workflows.section).toBe("workflows");
    expect(workflows.path).toBe("#/workflows");

    const schedules = parseRoute("#/schedules");
    expect(schedules.view).toBe("schedules");
    expect(schedules.section).toBe("schedules");
    expect(schedules.path).toBe("#/schedules");

    const workflow = parseRoute("#/workflows/wf-1/runs/2");
    expect(workflow.view).toBe("workflow-run");
    expect(workflow.section).toBe("workflows");
  });

  it("keeps Chats as the default route", () => {
    expect(parseRoute("").path).toBe("#/chats");
    expect(parseRoute("#/").view).toBe("chats");
  });
});

describe("Connect page links", () => {
  it("sends old MCP links to Connect", () => {
    expect(redirectHash("#/mcp")).toBe("#/connect");
    expect(redirectHash("#/tools")).toBe("#/connect");
    expect(redirectHash("#/tools/obscura")).toBe("");
    expect(redirectHash("#/mcp/my%20server")).toBe("#/connect/my%20server");
    expect(redirectHash("#/connect")).toBe("");
  });
});
