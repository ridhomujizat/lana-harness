import { PROJECT_COLORS, PROJECT_ICONS } from "../api/projects";
import type {
  AgentDesk,
  CreateProjectInput,
  DeskFolder,
  DeskItem,
  FolderInfo,
  Project,
  ProjectAttachment,
  ProjectChat,
  ProjectColor,
  ProjectGroup,
  ProjectInstructions,
  ProjectPatch,
  ProjectStats,
} from "../api/projects";
import type { MockResult } from "./fixtures";
import { mockTasks } from "./tasks-fixtures";

/* Spec 94: stateful preview fixtures for the Projects pages and the agent
   Desk. Every route of api-contract §4 answers from module state, so creating,
   editing, linking, archiving and deleting work in preview.html. */

const NOW_MS = Date.now();
const NOW_SEC = Math.floor(NOW_MS / 1000);
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const DAY_SEC = 86_400;

const HOME = "/Users/ridho";
const LANA_HOME = HOME + "/lana";

export const PROJECT_FIXTURE_AGENTS = [
  "postman-creater",
  "ui-designer",
  "qa-engineer",
] as const;

const FIXTURE_AGENTS = new Set<string>([
  "lana",
  "default",
  "researcher",
  "field-team",
  "scout",
  ...PROJECT_FIXTURE_AGENTS,
]);

function baseFolderInfo(
  git = false,
  extra: Partial<FolderInfo> = {}
): FolderInfo {
  return {
    exists: true,
    git,
    agents_md: false,
    project_md: false,
    claude_md: false,
    ...extra,
  };
}

function chat(
  project: string,
  session_id: string,
  agent: string,
  title: string,
  status: string,
  updated_at: number,
  created_at: number
): ProjectChat {
  return { session_id, agent, title, status, updated_at, created_at, project };
}

const chatsByProject: Record<string, ProjectChat[]> = {
  postmen: [
    chat("postmen", "sess-postmen-api", "postman-creater", "Design the send API", "waiting_input", NOW_MS - 3 * MIN, NOW_MS - 2 * HOUR),
    chat("postmen", "sess-postmen-docs", "ui-designer", "Draft API docs", "running", NOW_MS - 8 * MIN, NOW_MS - 40 * MIN),
    chat("postmen", "sess-postmen-tests", "qa-engineer", "Smoke test the endpoints", "running", NOW_MS - 12 * MIN, NOW_MS - 50 * MIN),
    chat("postmen", "sess-postmen-onboarding", "postman-creater", "Onboarding checklist", "idle", NOW_MS - 2 * HOUR, NOW_MS - 5 * HOUR),
    chat("postmen", "sess-postmen-readme", "ui-designer", "Rewrite the README", "idle", NOW_MS - 5 * HOUR, NOW_MS - DAY),
    chat("postmen", "sess-postmen-release", "postman-creater", "Release 0.4 checklist", "failed", NOW_MS - DAY, NOW_MS - 2 * DAY),
  ],
  "skripsi-analisis-sentimen": [
    chat("skripsi-analisis-sentimen", "sess-skripsi-outline", "researcher", "Outline chapter 3", "waiting_input", NOW_MS - 20 * MIN, NOW_MS - 3 * HOUR),
    chat("skripsi-analisis-sentimen", "sess-skripsi-dataset", "researcher", "Clean the dataset", "idle", NOW_MS - 4 * HOUR, NOW_MS - 8 * HOUR),
    chat("skripsi-analisis-sentimen", "sess-skripsi-models", "researcher", "Compare IndoBERT and SVM", "idle", NOW_MS - DAY, NOW_MS - 2 * DAY),
  ],
  "bisnis-2027": [
    chat("bisnis-2027", "sess-bisnis-budget", "lana", "Draft Q1 budget", "running", NOW_MS - HOUR, NOW_MS - 4 * HOUR),
    chat("bisnis-2027", "sess-bisnis-suppliers", "lana", "Supplier shortlist", "idle", NOW_MS - 6 * HOUR, NOW_MS - DAY),
  ],
  "lana-website": [
    chat("lana-website", "sess-website-hero", "ui-designer", "Home page hero", "running", NOW_MS - 2 * HOUR, NOW_MS - 5 * HOUR),
    chat("lana-website", "sess-website-pricing", "postman-creater", "Pricing page copy", "idle", NOW_MS - 3 * HOUR, NOW_MS - 7 * HOUR),
  ],
  pernikahan: [
    chat("pernikahan", "sess-pernikahan-venue", "lana", "Guest list and venue", "idle", NOW_MS - DAY, NOW_MS - 3 * DAY),
  ],
  "belajar-bahasa-jepang": [
    chat("belajar-bahasa-jepang", "sess-jepang-n5", "lana", "N5 vocabulary deck", "idle", NOW_MS - 2 * DAY, NOW_MS - 4 * DAY),
    chat("belajar-bahasa-jepang", "sess-jepang-kana", "lana", "Kana practice plan", "idle", NOW_MS - 4 * DAY, NOW_MS - 6 * DAY),
  ],
};

function statsOf(id: string): ProjectStats {
  const chats = chatsByProject[id] || [];
  let needsYou = 0;
  let working = 0;
  let lastActive = 0;
  for (const item of chats) {
    if (item.status === "waiting_input") needsYou += 1;
    if (item.status === "running") working += 1;
    if (item.updated_at > lastActive) lastActive = item.updated_at;
  }
  return {
    chats: chats.length,
    needs_you: needsYou,
    working,
    last_active: lastActive ? Math.floor(lastActive / 1000) : 0,
  };
}

type ProjectSeed = Pick<
  Project,
  "id" | "name" | "icon" | "color" | "folder" | "lead"
> &
  Partial<
    Omit<
      Project,
      "id" | "name" | "icon" | "color" | "folder" | "lead" | "stats" | "attach_root"
    >
  >;

function makeProject(seed: ProjectSeed): Project {
  const attachmentsInFolder = seed.attachments_in_folder ?? false;
  const project: Project = {
    id: seed.id,
    name: seed.name,
    icon: seed.icon,
    color: seed.color,
    folder: seed.folder,
    linked: seed.linked ?? false,
    lead: seed.lead,
    members: seed.members ?? [],
    groups: seed.groups ?? [],
    instructions: seed.instructions ?? { source: "folder" },
    attachments_in_folder: attachmentsInFolder,
    pinned: seed.pinned ?? false,
    created_at: seed.created_at ?? NOW_SEC - 30 * DAY_SEC,
    updated_at: seed.updated_at ?? 0,
    folder_info: seed.folder_info ?? baseFolderInfo(false),
    attach_root: attachmentsInFolder
      ? seed.folder
      : LANA_HOME + "/projects/" + seed.id,
    stats: statsOf(seed.id),
  };
  if (seed.description !== undefined) {
    project.description = seed.description;
  }
  if (seed.archived_at !== undefined) {
    project.archived_at = seed.archived_at;
  }
  if (project.updated_at === 0) {
    project.updated_at = project.stats.last_active;
  }
  return project;
}

const attachmentsByProject: Record<string, ProjectAttachment[]> = {
  postmen: [
    {
      path: "attachments/2026-12-15/api-spec-v3.pdf",
      name: "api-spec-v3.pdf",
      size: 482_304,
      mod_time: NOW_MS - 2 * DAY,
    },
    {
      path: "attachments/2026-12-16/postman-endpoints.png",
      name: "postman-endpoints.png",
      size: 129_400,
      mod_time: NOW_MS - DAY,
    },
    {
      path: "attachments/2026-12-18/handover.md",
      name: "handover.md",
      size: 3_120,
      mod_time: NOW_MS - 4 * HOUR,
    },
  ],
  "skripsi-analisis-sentimen": [
    {
      path: "attachments/2026-12-10/dataset-notes.md",
      name: "dataset-notes.md",
      size: 6_840,
      mod_time: NOW_MS - 3 * DAY,
    },
  ],
  "lana-website": [
    {
      path: "attachments/2026-12-17/hero-moodboard.png",
      name: "hero-moodboard.png",
      size: 914_200,
      mod_time: NOW_MS - 8 * HOUR,
    },
  ],
};

const POSTMEN_FOLDER = HOME + "/.lana/workspaces/postman-creater/apikit";
const SKRIPSI_FOLDER = HOME + "/Lana Projects/skripsi-analisis-sentimen";
const BISNIS_FOLDER = HOME + "/Lana Projects/bisnis-2027";
const WEBSITE_FOLDER = HOME + "/Lana Projects/lana-website";
const PERNIKAHAN_FOLDER = HOME + "/Lana Projects/pernikahan";
const JEPANG_FOLDER = HOME + "/Lana Projects/belajar-bahasa-jepang";

const groups = new Map<string, ProjectGroup>([
  ["postmen-team", {
    name: "postmen-team",
    display_name: "Postmen team",
    lead: "postman-creater",
    members: ["postman-creater", "ui-designer", "qa-engineer"],
    chats: 0,
  }],
]);

const projects: Project[] = [
  makeProject({
    id: "postmen",
    name: "Postmen",
    description: "Print and mail API toolkit.",
    icon: "rocket",
    color: "violet",
    folder: POSTMEN_FOLDER,
    linked: true,
    lead: "postman-creater",
    members: ["ui-designer", "qa-engineer"],
    groups: ["postmen-team"],
    instructions: {
      source: "lana",
      text: "Keep the API small and the docs current.",
      notes: "Owner prefers short handover notes.",
    },
    pinned: true,
    created_at: NOW_SEC - 21 * DAY_SEC,
    folder_info: {
      exists: true,
      git: true,
      git_root: POSTMEN_FOLDER,
      branch: "main",
      head: "7c1e4b2",
      agents_md: true,
      project_md: false,
      claude_md: true,
    },
  }),
  makeProject({
    id: "skripsi-analisis-sentimen",
    name: "Skripsi Analisis Sentimen",
    description: "Thesis on Indonesian sentiment analysis.",
    icon: "book-open",
    color: "blue",
    folder: SKRIPSI_FOLDER,
    lead: "researcher",
    instructions: {
      source: "lana",
      text: "Cite sources for every claim.",
      notes: "Campus format: APA 7.",
    },
    created_at: NOW_SEC - 45 * DAY_SEC,
  }),
  makeProject({
    id: "bisnis-2027",
    name: "Bisnis 2027",
    description: "Plan and budget for 2027.",
    icon: "briefcase",
    color: "amber",
    folder: BISNIS_FOLDER,
    lead: "lana",
    created_at: NOW_SEC - 12 * DAY_SEC,
  }),
  makeProject({
    id: "lana-website",
    name: "Lana Website",
    description: "Marketing site for Lana.",
    icon: "globe",
    color: "teal",
    folder: WEBSITE_FOLDER,
    lead: "ui-designer",
    members: ["postman-creater"],
    instructions: { source: "folder", notes: "Brand voice: calm and plain." },
    attachments_in_folder: true,
    created_at: NOW_SEC - 30 * DAY_SEC,
    folder_info: baseFolderInfo(true, {
      git_root: WEBSITE_FOLDER,
      branch: "main",
      head: "a91d03f",
      agents_md: true,
    }),
  }),
  makeProject({
    id: "pernikahan",
    name: "Pernikahan",
    icon: "heart",
    color: "rose",
    folder: PERNIKAHAN_FOLDER,
    lead: "lana",
    created_at: NOW_SEC - 60 * DAY_SEC,
  }),
  makeProject({
    id: "belajar-bahasa-jepang",
    name: "Belajar Bahasa Jepang",
    description: "Japanese from kana to N5.",
    icon: "languages",
    color: "green",
    folder: JEPANG_FOLDER,
    lead: "lana",
    created_at: NOW_SEC - 18 * DAY_SEC,
  }),
];

const candidateChats: ProjectChat[] = [
  {
    session_id: "sess-cand-apikit-1",
    agent: "postman-creater",
    title: "Sketch the request builder",
    status: "idle",
    updated_at: NOW_MS - 4 * DAY,
    created_at: NOW_MS - 6 * DAY,
  },
  {
    session_id: "sess-cand-apikit-2",
    agent: "qa-engineer",
    title: "Check the sandbox keys",
    status: "idle",
    updated_at: NOW_MS - 7 * DAY,
    created_at: NOW_MS - 8 * DAY,
  },
  {
    session_id: "sess-cand-apikit-3",
    agent: "ui-designer",
    title: "API explorer mockup",
    status: "failed",
    updated_at: NOW_MS - 9 * DAY,
    created_at: NOW_MS - 10 * DAY,
  },
];

function slug(name: string): string {
  const text = String(name || "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48)
    .replace(/-+$/g, "");
  return text || "project";
}

function uniqueId(name: string): string {
  const base = slug(name);
  const used = new Set(projects.map((project) => project.id));
  if (!used.has(base)) {
    return base;
  }
  let suffix = 2;
  while (used.has(base + "-" + suffix)) {
    suffix += 1;
  }
  return base + "-" + suffix;
}

function dedupeMembers(members: string[], lead: string): string[] {
  const out: string[] = [];
  for (const member of members) {
    if (member && member !== lead && !out.includes(member)) {
      out.push(member);
    }
  }
  return out;
}

function expandFolder(folder: string): string {
  const raw = String(folder || "").trim();
  if (!raw) {
    return "";
  }
  const expanded =
    raw === "~" ? HOME : raw.startsWith("~/") ? HOME + raw.slice(1) : raw;
  return expanded.replace(/\/+$/, "") || "/";
}

function isProjectColor(value: unknown): value is ProjectColor {
  return typeof value === "string" && value in PROJECT_COLORS;
}

/* The AGENTS.md of a project folder. */
const PREVIEW_START = Date.now();
const INSTRUCTIONS_TEXT = [
  "# Rules for this project",
  "",
  "- Write every public text in simple English.",
  "- Run `npm test` before you report a task as done.",
  "- Keep the old send route until March.",
  "",
  "## Folders",
  "",
  "- `src/` holds the API and the pages.",
  "- `docs/` holds one page per route.",
  "",
].join("\n");

function normalizeInstructions(value: unknown): ProjectInstructions {
  if (!value || typeof value !== "object") {
    return { source: "folder" };
  }
  const input = value as Partial<ProjectInstructions>;
  const instructions: ProjectInstructions = {
    source: input.source === "lana" ? "lana" : "folder",
  };
  if (typeof input.text === "string" && input.text) {
    instructions.text = input.text;
  }
  if (typeof input.notes === "string" && input.notes) {
    instructions.notes = input.notes;
  }
  return instructions;
}

function failure(status: number, code: string, message: string): MockResult {
  return {
    status,
    body: { error: { code, message, details: [] } },
  };
}

function folderInfoFor(folder: string): FolderInfo {
  const target = expandFolder(folder);
  if (!target) {
    return {
      exists: false,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    };
  }
  const taken = projects.find(
    (project) => expandFolder(project.folder) === target
  );
  if (taken) {
    return { ...taken.folder_info, exists: true, taken_by: taken.id };
  }
  if (target.toLowerCase().includes("missing")) {
    return {
      exists: false,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    };
  }
  return baseFolderInfo(false);
}

function linkSessions(project: Project, sessionIds: string[]): number {
  let linked = 0;
  const chats = chatsByProject[project.id] || (chatsByProject[project.id] = []);
  for (const sessionId of sessionIds) {
    const index = candidateChats.findIndex(
      (item) => item.session_id === sessionId
    );
    if (index < 0) {
      continue;
    }
    const removed = candidateChats.splice(index, 1)[0];
    if (!removed) {
      continue;
    }
    chats.push({ ...removed, project: project.id });
    linked += 1;
  }
  if (linked > 0) {
    project.stats = statsOf(project.id);
    project.updated_at = Math.max(project.updated_at, project.stats.last_active);
  }
  return linked;
}

function listResponse(url: URL): MockResult {
  const archivedOnly = url.searchParams.get("archived") === "1";
  const list = projects
    .filter((project) => Boolean(project.archived_at) === archivedOnly)
    .sort((a, b) => {
      if (a.pinned !== b.pinned) {
        return a.pinned ? -1 : 1;
      }
      return b.updated_at - a.updated_at;
    });
  return { status: 200, body: { projects: list } };
}

function createResponse(body: unknown): MockResult {
  const input = (
    body && typeof body === "object" ? body : {}
  ) as Partial<CreateProjectInput>;
  const name = String(input.name || "").trim();
  if (!name) {
    return failure(400, "invalid", "Name is required.");
  }
  const mode = input.mode === "link" ? "link" : "create";
  const folder =
    mode === "link"
      ? expandFolder(input.folder || "")
      : input.folder
        ? expandFolder(input.folder)
        : HOME + "/Lana Projects/" + slug(name);
  if (!folder) {
    return failure(400, "invalid", "Folder is required.");
  }
  if (
    projects.some((project) => expandFolder(project.folder) === folder)
  ) {
    return failure(
      409,
      "folder_taken",
      "That folder already belongs to a project."
    );
  }
  const lead = String(input.lead || "default");
  if (!FIXTURE_AGENTS.has(lead)) {
    return failure(400, "unknown_agent", "Unknown agent.");
  }
  const rawMembers = Array.isArray(input.members)
    ? input.members.map(String)
    : [];
  if (rawMembers.some((member) => !FIXTURE_AGENTS.has(member))) {
    return failure(400, "unknown_agent", "Unknown agent.");
  }
  const members = dedupeMembers(rawMembers, lead);
  const color: ProjectColor = isProjectColor(input.color)
    ? input.color
    : "gray";
  const icon =
    typeof input.icon === "string" && PROJECT_ICONS.includes(input.icon)
      ? input.icon
      : "folder";
  const id = uniqueId(name);
  const now = Math.floor(Date.now() / 1000);
  const created: Project = {
    id,
    name,
    icon,
    color,
    folder,
    linked: mode === "link",
    lead,
    members,
    groups: [],
    instructions: normalizeInstructions(input.instructions),
    attachments_in_folder: false,
    pinned: false,
    created_at: now,
    updated_at: now,
    folder_info: baseFolderInfo(false),
    attach_root: LANA_HOME + "/projects/" + id,
    stats: { chats: 0, needs_you: 0, working: 0, last_active: now },
  };
  if (typeof input.description === "string" && input.description.trim()) {
    created.description = input.description.trim();
  }
  chatsByProject[id] = [];
  attachmentsByProject[id] = [];
  projects.push(created);
  const sessions = Array.isArray(input.sessions)
    ? input.sessions.map(String)
    : [];
  if (sessions.length > 0) {
    linkSessions(created, sessions);
  }
  return { status: 201, body: created };
}

function patchResponse(project: Project, body: unknown): MockResult {
  const patch = (
    body && typeof body === "object" ? body : {}
  ) as ProjectPatch;
  if (patch.folder !== undefined) {
    const folder = expandFolder(patch.folder);
    if (!folder) {
      return failure(400, "invalid", "Folder is required.");
    }
    if (
      projects.some(
        (other) =>
          other.id !== project.id && expandFolder(other.folder) === folder
      )
    ) {
      return failure(
        409,
        "folder_taken",
        "That folder already belongs to a project."
      );
    }
    project.folder = folder;
    project.linked = true;
    project.folder_info = baseFolderInfo(false);
    if (project.attachments_in_folder) {
      project.attach_root = folder;
    }
  }
  if (patch.name !== undefined) {
    const name = String(patch.name).trim();
    if (!name) {
      return failure(400, "invalid", "Name is required.");
    }
    project.name = name;
  }
  if (patch.description !== undefined) {
    project.description = String(patch.description);
  }
  if (patch.icon !== undefined && PROJECT_ICONS.includes(patch.icon)) {
    project.icon = patch.icon;
  }
  if (isProjectColor(patch.color)) {
    project.color = patch.color;
  }
  if (patch.lead !== undefined) {
    if (!FIXTURE_AGENTS.has(patch.lead)) {
      return failure(400, "unknown_agent", "Unknown agent.");
    }
    project.lead = patch.lead;
  }
  if (patch.members !== undefined) {
    if (patch.members.some((member) => !FIXTURE_AGENTS.has(member))) {
      return failure(400, "unknown_agent", "Unknown agent.");
    }
    project.members = dedupeMembers(patch.members.map(String), project.lead);
  }
  if (patch.instructions !== undefined) {
    project.instructions = normalizeInstructions(patch.instructions);
  }
  if (patch.attachments_in_folder !== undefined) {
    project.attachments_in_folder = Boolean(patch.attachments_in_folder);
    project.attach_root = project.attachments_in_folder
      ? project.folder
      : LANA_HOME + "/projects/" + project.id;
  }
  if (patch.pinned !== undefined) {
    project.pinned = Boolean(patch.pinned);
  }
  if (patch.archived !== undefined) {
    project.archived_at = patch.archived
      ? Math.floor(Date.now() / 1000)
      : 0;
  }
  project.updated_at = Math.floor(Date.now() / 1000);
  project.stats = statsOf(project.id);
  return { status: 200, body: project };
}

function deleteResponse(project: Project): MockResult {
  const index = projects.findIndex((item) => item.id === project.id);
  if (index >= 0) {
    projects.splice(index, 1);
  }
  for (const item of chatsByProject[project.id] || []) {
    const rest: ProjectChat = { ...item };
    delete rest.project;
    candidateChats.push(rest);
  }
  for (const name of project.groups) groups.delete(name);
  delete chatsByProject[project.id];
  delete attachmentsByProject[project.id];
  return { status: 204 };
}

function linkResponse(project: Project, body: unknown): MockResult {
  const input = (
    body && typeof body === "object" ? body : {}
  ) as { session_ids?: unknown };
  const ids = Array.isArray(input.session_ids)
    ? input.session_ids.map(String)
    : [];
  const linked = linkSessions(project, ids);
  return { status: 200, body: { linked } };
}

function detectedFor(agent: string): DeskFolder[] {
  const base = HOME + "/.lana/workspaces/" + agent;
  if (agent === "lana") {
    return [
      {
        name: "notes-app",
        path: base + "/notes-app",
        branch: "main",
        chats: 4,
      },
    ];
  }
  if (agent === "researcher") {
    return [
      {
        name: "thesis-data",
        path: base + "/thesis-data",
        branch: "main",
        chats: 2,
      },
    ];
  }
  return [];
}

function deskFor(name: string): AgentDesk {
  const items: DeskItem[] = [
    { kind: "attachments", files: 4, bytes: 2_340_000 },
    { kind: "tmp", files: 3, bytes: 51_200 },
    { kind: "scripts", files: 2, bytes: 8_400 },
  ];
  const deskProjects = projects
    .filter(
      (project) =>
        project.lead === name || project.members.includes(name)
    )
    .map((project) => ({
      id: project.id,
      name: project.name,
      role: (project.lead === name ? "lead" : "member") as "lead" | "member",
    }));
  return {
    path: HOME + "/.lana/workspaces/" + name,
    items,
    detected: detectedFor(name),
    projects: deskProjects,
  };
}

function decodePart(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

export function mockProjects(
  method: string,
  url: URL,
  body?: unknown
): MockResult {
  const m = String(method || "GET").toUpperCase();
  const parts = url.pathname.split("/").filter(Boolean).map(decodePart);
  const at = (index: number): string => parts[index] || "";

  if (at(0) !== "v1") {
    return failure(404, "not_found", "Unknown route.");
  }

  if (at(1) === "agents" && at(2) && at(3) === "desk") {
    if (m !== "GET") {
      return failure(405, "method_not_allowed", "Method not allowed.");
    }
    return { status: 200, body: deskFor(at(2)) };
  }

  if (at(1) !== "projects") {
    return failure(404, "not_found", "Unknown route.");
  }

  if (parts.length === 2) {
    if (m === "GET") {
      return listResponse(url);
    }
    if (m === "POST") {
      return createResponse(body);
    }
    return failure(405, "method_not_allowed", "Method not allowed.");
  }

  if (parts.length === 3 && at(2) === "candidates") {
    if (m !== "GET") {
      return failure(405, "method_not_allowed", "Method not allowed.");
    }
    return {
      status: 200,
      body: { chats: candidateChats.map((item) => ({ ...item })) },
    };
  }

  if (parts.length === 3 && at(2) === "folder-info") {
    if (m !== "GET") {
      return failure(405, "method_not_allowed", "Method not allowed.");
    }
    return {
      status: 200,
      body: folderInfoFor(url.searchParams.get("folder") || ""),
    };
  }

  const id = at(2);
  const project = projects.find((item) => item.id === id);
  if (!project) {
    return failure(404, "project_not_found", "Project not found.");
  }

  if (parts.length === 3) {
    if (m === "GET") {
      return { status: 200, body: project };
    }
    if (m === "PATCH") {
      return patchResponse(project, body);
    }
    if (m === "DELETE") {
      return deleteResponse(project);
    }
    return failure(405, "method_not_allowed", "Method not allowed.");
  }

  const tasks = mockTasks(m, { kind: "project", id }, parts.slice(3), url);
  if (tasks) {
    return tasks;
  }

  if (at(3) === "groups") {
    if (m === "GET" && parts.length === 4) {
      return { status: 200, body: { groups: project.groups.map((key) => groups.get(key)) } };
    }
    if (m === "POST" && parts.length === 4) {
      const input = (body || {}) as Partial<ProjectGroup>;
      const members = Array.from(new Set(input.members || []));
      const roster = [project.lead, ...project.members];
      if (members.length < 2 || members.some((member) => !roster.includes(member))) {
        return failure(400, "not_in_project", "Choose at least two project agents.");
      }
      const base = input.name || id + "-team";
      let name = base;
      for (let n = 2; groups.has(name); n++) name = base + "-" + n;
      const group: ProjectGroup = {
        name,
        display_name: input.display_name || project.name + " team",
        lead: members.includes(project.lead) ? project.lead : members[0]!,
        members,
        chats: 0,
      };
      groups.set(name, group);
      project.groups = [...project.groups, name];
      return { status: 201, body: { group, project } };
    }
    if (m === "DELETE" && parts.length === 5 && project.groups.includes(at(4))) {
      groups.delete(at(4));
      project.groups = project.groups.filter((key) => key !== at(4));
      return { status: 204 };
    }
  }

  if (at(3) === "chats" && parts.length === 4 && m === "GET") {
    return {
      status: 200,
      body: {
        chats: (chatsByProject[id] || []).map((item) => ({ ...item })),
      },
    };
  }

  if (at(3) === "chats" && at(4) === "link" && m === "POST") {
    return linkResponse(project, body);
  }

  if (at(3) === "instructions" && parts.length === 4) {
    const input = (body || {}) as { file?: string; text?: string };
    const text = m === "PUT" ? input.text || "" : INSTRUCTIONS_TEXT;
    return {
      status: 200,
      body: {
        file: input.file || "AGENTS.md",
        exists: true,
        text,
        size: text.length,
        mod_time: PREVIEW_START - 3_600_000,
      },
    };
  }

  if (at(3) === "attachments") {
    if (m !== "GET") {
      return failure(405, "method_not_allowed", "Method not allowed.");
    }
    if (parts.length === 4) {
      return {
        status: 200,
        body: {
          files: (attachmentsByProject[id] || []).map((file) => ({ ...file })),
        },
      };
    }
    return { status: 200, body: "" };
  }

  return failure(404, "not_found", "Unknown route.");
}
