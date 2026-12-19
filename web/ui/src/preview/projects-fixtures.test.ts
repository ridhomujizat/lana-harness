import { describe, expect, it } from "vitest";
import type { AgentDesk, Project, ProjectAttachment, ProjectChat } from "../api/projects";
import { mockApi } from "./fixtures";
import { mockProjects } from "./projects-fixtures";

function url(path: string): URL {
  return new URL("http://preview" + path);
}

function get(path: string) {
  return mockProjects("GET", url(path));
}

describe("preview projects fixtures", () => {
  it("lists the six fixture projects, pinned first", () => {
    const result = get("/v1/projects");
    expect(result.status).toBe(200);
    const projects = (result.body as { projects: Project[] }).projects;
    expect(projects.map((project) => project.name)).toEqual([
      "Postmen",
      "Skripsi Analisis Sentimen",
      "Bisnis 2027",
      "Lana Website",
      "Pernikahan",
      "Belajar Bahasa Jepang",
    ]);
    const postmen = projects[0] as Project;
    expect(postmen).toMatchObject({
      id: "postmen",
      pinned: true,
      linked: true,
      folder: "/Users/ridho/.lana/workspaces/postman-creater/apikit",
      lead: "postman-creater",
      members: ["ui-designer", "qa-engineer"],
      stats: { chats: 6, needs_you: 1, working: 2 },
    });
    expect(postmen.folder_info.git).toBe(true);
    const pernikahan = projects.find((project) => project.id === "pernikahan");
    expect(pernikahan?.description).toBeUndefined();
  });

  it("creates, lists and removes a project group", () => {
    const path = "/v1/projects/postmen/groups";
    const created = mockProjects("POST", url(path), { members: ["ui-designer", "qa-engineer"] });
    expect(created.status).toBe(201);
    expect(get(path).body).toMatchObject({
      groups: [{ name: "postmen-team" }, { name: "postmen-team-2", lead: "ui-designer" }],
    });
    expect(mockProjects("DELETE", url(path + "/postmen-team-2")).status).toBe(204);
    expect(get(path).body).toMatchObject({ groups: [{ name: "postmen-team" }] });
  });

  it("sets the listed leads and members", () => {
    const projects = (
      get("/v1/projects").body as { projects: Project[] }
    ).projects;
    const byId = (id: string) => projects.find((project) => project.id === id);
    expect(byId("skripsi-analisis-sentimen")?.lead).toBe("researcher");
    expect(byId("bisnis-2027")?.lead).toBe("lana");
    expect(byId("lana-website")?.lead).toBe("ui-designer");
    expect(byId("lana-website")?.members).toEqual(["postman-creater"]);
    expect(byId("pernikahan")?.lead).toBe("lana");
    expect(byId("belajar-bahasa-jepang")?.lead).toBe("lana");
  });

  it("answers the chats, candidates, attachments and folder-info routes", () => {
    const chats = (get("/v1/projects/postmen/chats").body as { chats: ProjectChat[] }).chats;
    expect(chats).toHaveLength(6);
    expect(chats[0]).toMatchObject({
      session_id: "sess-postmen-api",
      agent: "postman-creater",
      status: "waiting_input",
      project: "postmen",
    });

    const candidates = (
      get("/v1/projects/candidates?folder=%7E%2FLana+Projects%2Fnew").body as {
        chats: ProjectChat[];
      }
    ).chats;
    expect(candidates.length).toBeGreaterThan(0);

    const files = (
      get("/v1/projects/postmen/attachments").body as {
        files: ProjectAttachment[];
      }
    ).files;
    expect(files).toHaveLength(3);
    expect(files[0]?.path.startsWith("attachments/")).toBe(true);

    const info = (
      get(
        "/v1/projects/folder-info?folder=%2FUsers%2Fridho%2F.lana%2Fworkspaces%2Fpostman-creater%2Fapikit"
      ).body
    );
    expect(info).toMatchObject({ exists: true, git: true, taken_by: "postmen" });
  });

  it("answers the agent desk route with the agent's projects and role", () => {
    const desk = get("/v1/agents/postman-creater/desk")
      .body as AgentDesk;
    expect(desk.path).toBe("/Users/ridho/.lana/workspaces/postman-creater");
    expect(desk.projects).toEqual([
      { id: "postmen", name: "Postmen", role: "lead" },
      { id: "lana-website", name: "Lana Website", role: "member" },
    ]);
    const lana = get("/v1/agents/lana/desk").body as AgentDesk;
    expect(lana.projects.map((project) => project.id)).toEqual([
      "bisnis-2027",
      "pernikahan",
      "belajar-bahasa-jepang",
    ]);
  });

  it("is hooked into mockApi for projects and the agent desk", () => {
    const list = mockApi("GET", url("/v1/projects"));
    expect(list.status).toBe(200);
    expect(
      (list.body as { projects: Project[] }).projects.length
    ).toBeGreaterThan(0);
    const desk = mockApi("GET", url("/v1/agents/lana/desk"));
    expect(desk.status).toBe(200);
    expect((desk.body as AgentDesk).path).toBe(
      "/Users/ridho/.lana/workspaces/lana"
    );
  });

  it("creates, patches, archives and deletes a project", () => {
    const created = mockProjects("POST", url("/v1/projects"), {
      mode: "create",
      name: "Test Project",
      lead: "lana",
    });
    expect(created.status).toBe(201);
    const project = created.body as Project;
    expect(project.id).toBe("test-project");
    expect(project.folder).toBe("/Users/ridho/Lana Projects/test-project");
    expect(project.lead).toBe("lana");

    const patched = mockProjects(
      "PATCH",
      url("/v1/projects/test-project"),
      { pinned: true, archived: true }
    );
    expect(patched.status).toBe(200);
    expect(patched.body).toMatchObject({ pinned: true });
    expect((patched.body as Project).archived_at).toBeGreaterThan(0);

    const archived = mockProjects("GET", url("/v1/projects?archived=1"));
    expect(
      (archived.body as { projects: Project[] }).projects.map(
        (item) => item.id
      )
    ).toContain("test-project");

    const deleted = mockProjects("DELETE", url("/v1/projects/test-project"));
    expect(deleted.status).toBe(204);
    expect(
      (get("/v1/projects?archived=1").body as { projects: Project[] }).projects
        .length
    ).toBe(0);
  });

  it("maps the contract errors", () => {
    const conflict = mockProjects("POST", url("/v1/projects"), {
      mode: "link",
      name: "Clash",
      folder: "/Users/ridho/.lana/workspaces/postman-creater/apikit",
    });
    expect(conflict.status).toBe(409);
    expect(conflict.body).toMatchObject({
      error: { code: "folder_taken" },
    });

    const unknown = mockProjects("POST", url("/v1/projects"), {
      mode: "create",
      name: "Bad lead",
      lead: "nobody",
    });
    expect(unknown.status).toBe(400);
    expect(unknown.body).toMatchObject({
      error: { code: "unknown_agent" },
    });

    const missing = get("/v1/projects/nope");
    expect(missing.status).toBe(404);
    expect(missing.body).toMatchObject({
      error: { code: "project_not_found" },
    });
  });
});
