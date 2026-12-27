import { queryString, request } from "./client";
import { devicePath } from "./devices";

export type ProjectColor =
  | "gray"
  | "blue"
  | "green"
  | "violet"
  | "red"
  | "amber"
  | "teal"
  | "rose";

export interface FolderInfo {
  exists: boolean;
  git: boolean;
  git_root?: string;
  branch?: string;
  head?: string;
  agents_md: boolean;
  project_md: boolean;
  claude_md: boolean;
  taken_by?: string;
}

export interface ProjectInstructions {
  source: "folder" | "lana";
  text?: string;
  notes?: string;
}

export interface ProjectStats {
  chats: number;
  needs_you: number;
  working: number;
  last_active: number;
}

export interface Project {
  id: string;
  name: string;
  description?: string;
  icon: string;
  color: ProjectColor;
  folder: string;
  linked: boolean;
  /* Spec 95: set only on projects fetched from an online linked laptop. */
  device?: string;
  deviceName?: string;
  lead: string;
  members: string[];
  groups: string[];
  instructions: ProjectInstructions;
  attachments_in_folder: boolean;
  pinned: boolean;
  archived_at?: number;
  created_at: number;
  updated_at: number;
  folder_info: FolderInfo;
  attach_root: string;
  stats: ProjectStats;
}

export interface ProjectChat {
  session_id: string;
  agent: string;
  title: string;
  status: string;
  updated_at: number;
  created_at: number;
  project?: string;
}

export interface ProjectAttachment {
  path: string;
  name: string;
  size: number;
  mod_time: number;
}

export interface DeskItem {
  kind: "attachments" | "tmp" | "scripts";
  files: number;
  bytes: number;
}

export interface DeskFolder {
  name: string;
  path: string;
  branch: string;
  chats: number;
}

export interface AgentDesk {
  path: string;
  items: DeskItem[];
  detected: DeskFolder[];
  projects: { id: string; name: string; role: "lead" | "member" }[];
}

export interface CreateProjectInput {
  mode: "create" | "link";
  name: string;
  folder?: string;
  description?: string;
  icon?: string;
  color?: ProjectColor;
  lead?: string;
  members?: string[];
  instructions?: ProjectInstructions;
  sessions?: string[];
}

export type ProjectPatch = Partial<
  Pick<
    Project,
    | "name"
    | "description"
    | "icon"
    | "color"
    | "lead"
    | "members"
    | "instructions"
    | "attachments_in_folder"
    | "pinned"
    | "folder"
  >
> & { archived?: boolean };

export const PROJECT_ICONS: readonly string[] = [
  "folder",
  "rocket",
  "globe",
  "book-open",
  "heart",
  "briefcase",
  "languages",
  "palette",
  "code-xml",
  "pen-tool",
  "camera",
  "coffee",
  "plane",
  "leaf",
  "gem",
  "star",
];

export const PROJECT_COLORS: Record<ProjectColor, { fg: string; bg: string }> = {
  gray: { fg: "var(--text-2)", bg: "var(--surface-3)" },
  blue: {
    fg: "var(--blue)",
    bg: "color-mix(in srgb, var(--blue) 12%, transparent)",
  },
  green: {
    fg: "var(--green)",
    bg: "color-mix(in srgb, var(--green) 11%, transparent)",
  },
  violet: {
    fg: "#6d4fc2",
    bg: "color-mix(in srgb, #6d4fc2 12%, transparent)",
  },
  red: {
    fg: "var(--red)",
    bg: "color-mix(in srgb, var(--red) 10%, transparent)",
  },
  amber: {
    fg: "var(--amber)",
    bg: "color-mix(in srgb, var(--amber) 12%, transparent)",
  },
  teal: {
    fg: "#2f7f86",
    bg: "color-mix(in srgb, #2f7f86 12%, transparent)",
  },
  rose: {
    fg: "#b93d68",
    bg: "color-mix(in srgb, #b93d68 12%, transparent)",
  },
};

export function listProjects(opts?: { archived?: boolean }, device?: string): Promise<Project[]> {
  const query = opts?.archived ? "?archived=1" : "";
  return request<{ projects: Project[] }>("GET", devicePath(device, "/v1/projects" + query)).then(
    (page) => (page && page.projects) || []
  );
}

export function getProject(id: string, device?: string): Promise<Project> {
  return request<Project>("GET", devicePath(device, "/v1/projects/" + encodeURIComponent(id)));
}

/* Spec 100: sent after a project was created, changed or removed here, so the
   sidebar pins follow at once. */
export const PROJECTS_CHANGED_EVENT = "lana:projects-changed";

function announce<T>(value: T): T {
  window.dispatchEvent(new Event(PROJECTS_CHANGED_EVENT));
  return value;
}

export function createProject(input: CreateProjectInput): Promise<Project> {
  return request<Project>("POST", "/v1/projects", input).then(announce);
}

export function updateProject(id: string, patch: ProjectPatch): Promise<Project> {
  return request<Project>(
    "PATCH",
    "/v1/projects/" + encodeURIComponent(id),
    patch
  ).then(announce);
}

export async function removeProject(id: string): Promise<void> {
  await request<null>("DELETE", "/v1/projects/" + encodeURIComponent(id));
  announce(null);
}

export function listProjectChats(id: string, device?: string): Promise<ProjectChat[]> {
  return request<{ chats: ProjectChat[] }>(
    "GET",
    devicePath(device, "/v1/projects/" + encodeURIComponent(id) + "/chats")
  ).then((page) => (page && page.chats) || []);
}

export function listFolderCandidates(folder: string): Promise<ProjectChat[]> {
  return request<{ chats: ProjectChat[] }>(
    "GET",
    "/v1/projects/candidates" + queryString({ folder })
  ).then((page) => (page && page.chats) || []);
}

export function linkProjectChats(id: string, sessionIds: string[]): Promise<number> {
  return request<{ linked: number }>(
    "POST",
    "/v1/projects/" + encodeURIComponent(id) + "/chats/link",
    { session_ids: sessionIds }
  ).then((page) => (page && page.linked) || 0);
}

export function listProjectAttachments(id: string, device?: string): Promise<ProjectAttachment[]> {
  return request<{ files: ProjectAttachment[] }>(
    "GET",
    devicePath(device, "/v1/projects/" + encodeURIComponent(id) + "/attachments")
  ).then((page) => (page && page.files) || []);
}

export function projectAttachmentURL(id: string, path: string, device?: string): string {
  const clean = String(path || "").replace(/^\/+/, "");
  const encoded = clean.split("/").map(encodeURIComponent).join("/");
  return devicePath(
    device,
    "/v1/projects/" + encodeURIComponent(id) + "/attachments/" + encoded
  );
}

export function getFolderInfo(folder: string, device?: string): Promise<FolderInfo> {
  return request<FolderInfo>(
    "GET",
    devicePath(device, "/v1/projects/folder-info" + queryString({ folder }))
  );
}

export function getAgentDesk(name: string): Promise<AgentDesk> {
  return request<AgentDesk>(
    "GET",
    "/v1/agents/" + encodeURIComponent(name) + "/desk"
  );
}

export interface ProjectGroup { name: string; display_name: string; lead: string; members: string[]; chats: number }
export function listProjectGroups(id: string, device?: string): Promise<ProjectGroup[]> {
  return request<{ groups: ProjectGroup[] }>("GET", devicePath(device, `/v1/projects/${encodeURIComponent(id)}/groups`)).then((r) => r.groups);
}
export function createProjectGroup(id: string, input: { name?: string; display_name?: string; members: string[] }): Promise<{ group: ProjectGroup; project: Project }> {
  return request("POST", `/v1/projects/${encodeURIComponent(id)}/groups`, input);
}
export function removeProjectGroup(id: string, name: string): Promise<void> {
  return request("DELETE", `/v1/projects/${encodeURIComponent(id)}/groups/${encodeURIComponent(name)}`);
}

export interface ProjectInstructionsFile {
  file: string;
  exists: boolean;
  text: string;
  size: number;
  mod_time: number;
  sha256?: string;
}

export function getProjectInstructions(id: string, device?: string): Promise<ProjectInstructionsFile> {
  return request<ProjectInstructionsFile>(
    "GET",
    devicePath(device, `/v1/projects/${encodeURIComponent(id)}/instructions`)
  );
}

export function saveProjectInstructions(
  id: string,
  input: {
    file?: string;
    text: string;
    expected_mod_time?: number;
    expected_sha256?: string;
    expected_exists?: boolean;
  }
): Promise<ProjectInstructionsFile> {
  return request<ProjectInstructionsFile>(
    "PUT",
    `/v1/projects/${encodeURIComponent(id)}/instructions`,
    input
  );
}
