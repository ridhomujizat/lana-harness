import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCSRF } from "./client";
import {
  PROJECT_COLORS,
  PROJECT_ICONS,
  createProject,
  getAgentDesk,
  getFolderInfo,
  getProject,
  getProjectInstructions,
  linkProjectChats,
  listFolderCandidates,
  listProjectAttachments,
  listProjectChats,
  listProjects,
  projectAttachmentURL,
  removeProject,
  saveProjectInstructions,
  updateProject,
} from "./projects";
import type { Project, ProjectChat, ProjectInstructionsFile } from "./projects";

function response(status: number, body: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => (body === null ? "" : JSON.stringify(body)),
  } as Response;
}

const projectFixture: Project = {
  id: "postmen",
  name: "Postmen",
  description: "Print and mail API toolkit.",
  icon: "rocket",
  color: "violet",
  folder: "/Users/ridho/.lana/workspaces/postman-creater/apikit",
  linked: true,
  lead: "postman-creater",
  members: ["ui-designer", "qa-engineer"],
  groups: [],
  instructions: { source: "folder", notes: "Short handover notes." },
  attachments_in_folder: false,
  pinned: true,
  created_at: 1766000000,
  updated_at: 1766130000,
  folder_info: {
    exists: true,
    git: true,
    git_root: "/Users/ridho/.lana/workspaces/postman-creater/apikit",
    branch: "main",
    head: "7c1e4b2",
    agents_md: true,
    project_md: false,
    claude_md: true,
  },
  attach_root: "/Users/ridho/lana/projects/postmen",
  stats: { chats: 6, needs_you: 1, working: 2, last_active: 1766130000 },
};

const chatFixture: ProjectChat = {
  session_id: "sess-postmen-api",
  agent: "postman-creater",
  title: "Design the send API",
  status: "waiting_input",
  updated_at: 1766130000000,
  created_at: 1766120000000,
  project: "postmen",
};

describe("api/projects", () => {
  const fetchMock = vi.fn();

  beforeEach(() => {
    vi.stubGlobal("fetch", fetchMock);
    setCSRF("csrf-1");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    setCSRF("");
  });

  function call(index = 0): {
    method: string;
    path: string;
    body: unknown;
    headers: Record<string, string>;
  } {
    const [path, init] = fetchMock.mock.calls[index] as [string, RequestInit];
    return {
      method: String(init.method),
      path,
      body: init.body ? JSON.parse(String(init.body)) : undefined,
      headers: init.headers as Record<string, string>,
    };
  }

  it("lists projects with GET /v1/projects and ?archived=1", async () => {
    fetchMock.mockResolvedValue(response(200, { projects: [projectFixture] }));
    const result = await listProjects();
    expect(result).toEqual([projectFixture]);
    expect(call()).toMatchObject({
      method: "GET",
      path: "/v1/projects",
      body: undefined,
    });
    expect(call().headers["X-Lana-CSRF"]).toBeUndefined();

    await listProjects({ archived: true });
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/v1/projects?archived=1");
  });

  it("reads one project with GET /v1/projects/{id}", async () => {
    fetchMock.mockResolvedValue(response(200, projectFixture));
    const result = await getProject("post men");
    expect(result.id).toBe("postmen");
    expect(call()).toMatchObject({
      method: "GET",
      path: "/v1/projects/post%20men",
      body: undefined,
    });
  });

  it("creates with POST /v1/projects and the contract body", async () => {
    fetchMock.mockResolvedValue(response(201, projectFixture));
    const input = {
      mode: "link" as const,
      name: "Postmen",
      folder: "/Users/ridho/.lana/workspaces/postman-creater/apikit",
      description: "Print and mail API toolkit.",
      icon: "rocket",
      color: "violet" as const,
      lead: "postman-creater",
      members: ["ui-designer", "qa-engineer"],
      instructions: { source: "lana" as const, text: "Keep it small.", notes: "Notes." },
      sessions: ["sess-cand-apikit-1"],
    };
    const result = await createProject(input);
    expect(result.id).toBe("postmen");
    expect(call()).toMatchObject({
      method: "POST",
      path: "/v1/projects",
      body: input,
    });
    expect(call().headers["X-Lana-CSRF"]).toBe("csrf-1");
  });

  it("patches with PATCH /v1/projects/{id}", async () => {
    fetchMock.mockResolvedValue(response(200, { ...projectFixture, pinned: false }));
    const patch = {
      pinned: false,
      archived: true,
      name: "Postmen v2",
      attachments_in_folder: true,
    };
    const result = await updateProject("postmen", patch);
    expect(result.pinned).toBe(false);
    expect(call()).toMatchObject({
      method: "PATCH",
      path: "/v1/projects/postmen",
      body: patch,
    });
    expect(call().headers["X-Lana-CSRF"]).toBe("csrf-1");
  });

  it("removes with DELETE /v1/projects/{id} and a 204", async () => {
    fetchMock.mockResolvedValue(response(204, null));
    await expect(removeProject("postmen")).resolves.toBeUndefined();
    expect(call()).toMatchObject({
      method: "DELETE",
      path: "/v1/projects/postmen",
      body: undefined,
    });
    expect(call().headers["X-Lana-CSRF"]).toBe("csrf-1");
  });

  it("reads chats with GET /v1/projects/{id}/chats", async () => {
    fetchMock.mockResolvedValue(response(200, { chats: [chatFixture] }));
    const chats = await listProjectChats("postmen");
    expect(chats).toEqual([chatFixture]);
    expect(call()).toMatchObject({
      method: "GET",
      path: "/v1/projects/postmen/chats",
    });
  });

  it("reads earlier folder chats with GET /v1/projects/candidates?folder=", async () => {
    fetchMock.mockResolvedValue(response(200, { chats: [chatFixture] }));
    const chats = await listFolderCandidates("~/Lana Projects/New");
    expect(chats).toEqual([chatFixture]);
    const { path, method } = call();
    expect(method).toBe("GET");
    const url = new URL(path, "http://preview");
    expect(url.pathname).toBe("/v1/projects/candidates");
    expect(url.searchParams.get("folder")).toBe("~/Lana Projects/New");
  });

  it("links chats with POST /v1/projects/{id}/chats/link", async () => {
    fetchMock.mockResolvedValue(response(200, { linked: 2 }));
    const linked = await linkProjectChats("postmen", ["s1", "s2"]);
    expect(linked).toBe(2);
    expect(call()).toMatchObject({
      method: "POST",
      path: "/v1/projects/postmen/chats/link",
      body: { session_ids: ["s1", "s2"] },
    });
    expect(call().headers["X-Lana-CSRF"]).toBe("csrf-1");
  });

  it("reads attachments with GET /v1/projects/{id}/attachments", async () => {
    const files = [
      {
        path: "attachments/2026-12-15/api-spec-v3.pdf",
        name: "api-spec-v3.pdf",
        size: 482_304,
        mod_time: 1766000000000,
      },
    ];
    fetchMock.mockResolvedValue(response(200, { files }));
    const result = await listProjectAttachments("postmen");
    expect(result).toEqual(files);
    expect(call()).toMatchObject({
      method: "GET",
      path: "/v1/projects/postmen/attachments",
    });
  });

  it("builds attachment URLs with encoded segments", () => {
    expect(projectAttachmentURL("post men", "attachments/2026/My file.png")).toBe(
      "/v1/projects/post%20men/attachments/attachments/2026/My%20file.png"
    );
    expect(projectAttachmentURL("postmen", "/attachments/a.png")).toBe(
      "/v1/projects/postmen/attachments/attachments/a.png"
    );
  });

  it("reads folder info with GET /v1/projects/folder-info?folder=", async () => {
    const info = {
      exists: true,
      git: true,
      git_root: "/Users/ridho/apikit",
      branch: "main",
      head: "abc1234",
      agents_md: true,
      project_md: false,
      claude_md: false,
      taken_by: "postmen",
    };
    fetchMock.mockResolvedValue(response(200, info));
    const result = await getFolderInfo("/Users/ridho/apikit");
    expect(result.taken_by).toBe("postmen");
    const { path, method } = call();
    expect(method).toBe("GET");
    const url = new URL(path, "http://preview");
    expect(url.pathname).toBe("/v1/projects/folder-info");
    expect(url.searchParams.get("folder")).toBe("/Users/ridho/apikit");
  });

  it("reads an agent desk with GET /v1/agents/{name}/desk", async () => {
    const desk = {
      path: "/Users/ridho/.lana/workspaces/postman-creater",
      items: [{ kind: "attachments", files: 4, bytes: 123 }],
      detected: [],
      projects: [{ id: "postmen", name: "Postmen", role: "lead" }],
    };
    fetchMock.mockResolvedValue(response(200, desk));
    const result = await getAgentDesk("postman-creater");
    expect(result).toEqual(desk);
    expect(call()).toMatchObject({
      method: "GET",
      path: "/v1/agents/postman-creater/desk",
    });
  });

  it("reads and writes project instructions", async () => {
    const file: ProjectInstructionsFile = {
      file: "AGENTS.md",
      exists: true,
      text: "# Guide",
      size: 7,
      mod_time: 1766130000,
    };
    fetchMock.mockResolvedValueOnce(response(200, file));
    const got = await getProjectInstructions("post men");
    expect(got).toEqual(file);
    expect(call(0)).toMatchObject({
      method: "GET",
      path: "/v1/projects/post%20men/instructions",
      body: undefined,
    });

    fetchMock.mockResolvedValueOnce(response(200, { ...file, text: "# New", mod_time: 1766130100 }));
    const input = { file: "AGENTS.md", text: "# New", expected_mod_time: 1766130000 };
    const saved = await saveProjectInstructions("post men", input);
    expect(saved.text).toBe("# New");
    expect(call(1)).toMatchObject({
      method: "PUT",
      path: "/v1/projects/post%20men/instructions",
      body: input,
    });
    expect(call(1).headers["X-Lana-CSRF"]).toBe("csrf-1");
  });

  it("maps contract errors to ApiError", async () => {
    fetchMock.mockResolvedValueOnce(
      response(409, {
        error: {
          code: "folder_taken",
          message: "That folder already belongs to a project.",
        },
      })
    );
    await expect(
      createProject({ mode: "link", name: "Postmen", folder: "/tmp/x" })
    ).rejects.toMatchObject({
      status: 409,
      code: "folder_taken",
      message: "That folder already belongs to a project.",
    });
  });

  it("exposes the contract icons and color CSS values", () => {
    expect(PROJECT_ICONS).toEqual([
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
    ]);
    const colors = Object.keys(PROJECT_COLORS).sort();
    expect(colors).toEqual([
      "amber",
      "blue",
      "gray",
      "green",
      "red",
      "rose",
      "teal",
      "violet",
    ]);
    expect(PROJECT_COLORS.gray).toEqual({
      fg: "var(--text-2)",
      bg: "var(--surface-3)",
    });
    for (const value of Object.values(PROJECT_COLORS)) {
      expect(value.fg).toBeTruthy();
      expect(value.bg).toMatch(/var\(--|color-mix\(/);
    }
  });
});
