import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return {
    ...actual,
    listProjectGroups: vi.fn(),
    createProjectGroup: vi.fn(),
    updateProject: vi.fn(),
  };
});

import {
  createProjectGroup,
  listProjectGroups,
  updateProject,
} from "../api/projects";
import type { Project, ProjectGroup } from "../api/projects";
import { buildContextBlock, InviteDialog } from "./project-invite";
import type { ContextMessage } from "./project-invite";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Lana Projects/postmen",
    linked: false,
    lead: "lana",
    members: [],
    groups: [],
    instructions: { source: "folder" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 1,
    updated_at: 1,
    folder_info: {
      exists: true,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    },
    attach_root: "/Users/me/.lana/projects/postmen",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    ...overrides,
  };
}

function group(overrides: Partial<ProjectGroup> = {}): ProjectGroup {
  return {
    name: "lana-bob",
    display_name: "Lana and Bob",
    lead: "lana",
    members: ["lana", "bob"],
    chats: 0,
    ...overrides,
  };
}

beforeEach(() => {
  vi.mocked(listProjectGroups).mockResolvedValue([]);
  vi.mocked(createProjectGroup).mockResolvedValue({
    group: group(),
    project: project(),
  });
  vi.mocked(updateProject).mockResolvedValue(project());
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("InviteDialog", () => {
  it("reuses the existing pair group inside the project", async () => {
    vi.mocked(listProjectGroups).mockResolvedValue([group()]);
    const onInvited = vi.fn();
    const onClose = vi.fn();
    render(
      <InviteDialog
        project={project()}
        fromAgent="lana"
        invitee="bob"
        inProject
        open
        onClose={onClose}
        onInvited={onInvited}
      />
    );

    expect(screen.getByText("Invite bob to this chat?")).toBeTruthy();
    expect(
      screen.getByText(/Your original chat stays here/)
    ).toBeTruthy();
    expect(screen.getByText("lana + bob")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Invite" }));

    await waitFor(() => expect(onInvited).toHaveBeenCalledWith("lana-bob"));
    expect(vi.mocked(listProjectGroups)).toHaveBeenCalledWith("postmen");
    expect(vi.mocked(createProjectGroup)).not.toHaveBeenCalled();
    expect(vi.mocked(updateProject)).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("keeps the dialog open if the first message fails", async () => {
    vi.mocked(listProjectGroups).mockResolvedValue([group()]);
    const onClose = vi.fn();
    render(
      <InviteDialog project={project()} fromAgent="lana" invitee="bob" inProject open
        onClose={onClose} onInvited={async () => { throw new ApiError(409, "send_failed", "Message failed"); }} />
    );
    fireEvent.click(screen.getByRole("button", { name: "Invite" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Message failed");
    expect(onClose).not.toHaveBeenCalled();
  });

  it("creates the pair group when the project has none", async () => {
    const onInvited = vi.fn();
    render(
      <InviteDialog
        project={project({ members: ["cara"] })}
        fromAgent="lana"
        invitee="bob"
        inProject
        open
        onClose={() => {}}
        onInvited={onInvited}
      />
    );

    fireEvent.click(screen.getByRole("button", { name: "Invite" }));

    await waitFor(() =>
      expect(vi.mocked(createProjectGroup)).toHaveBeenCalledWith("postmen", {
        members: ["lana", "bob"],
      })
    );
    await waitFor(() => expect(onInvited).toHaveBeenCalledWith("lana-bob"));
  });

  it("adds the invitee to the project before making the group", async () => {
    const onInvited = vi.fn();
    const notInProject = project({ members: ["cara"] });
    vi.mocked(updateProject).mockResolvedValue(
      project({ members: ["cara", "bob"] })
    );
    render(
      <InviteDialog
        project={notInProject}
        fromAgent="lana"
        invitee="bob"
        inProject={false}
        open
        onClose={() => {}}
        onInvited={onInvited}
      />
    );

    expect(screen.getByText("Add bob to Postmen and invite?")).toBeTruthy();
    expect(
      screen.getByText(/Its personal memory and Desk stay its own/)
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Add & invite" }));

    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenCalledWith("postmen", {
        members: ["cara", "bob"],
      })
    );
    await waitFor(() => expect(onInvited).toHaveBeenCalledWith("lana-bob"));

    const updateOrder =
      vi.mocked(updateProject).mock.invocationCallOrder[0] ?? 0;
    const listOrder =
      vi.mocked(listProjectGroups).mock.invocationCallOrder[0] ?? 0;
    expect(updateOrder).toBeLessThan(listOrder);
  });
});

describe("buildContextBlock", () => {
  it("quotes the last six messages under the header", () => {
    const messages: ContextMessage[] = Array.from(
      { length: 8 },
      (_, index) => ({
        role: index % 2 === 0 ? "owner" : "agent",
        text: "message " + index,
      })
    );

    const block = buildContextBlock("lana", messages);
    const lines = block.split("\n");

    expect(lines[0]).toBe("Context from your chat with lana:");
    expect(lines).toHaveLength(7);
    expect(lines[1]).toBe("> message 2");
    expect(lines[6]).toBe("> message 7");
    expect(block).not.toContain("message 1");
  });

  it("does not route a new message to mentions in quoted history", () => {
    expect(buildContextBlock("lana", [{ role: "owner", text: "@lana review" }])).not.toContain("@lana");
  });

  it("caps the block at about 1500 characters", () => {
    const block = buildContextBlock("lana", [
      { role: "owner", text: "x".repeat(3000) },
    ]);

    expect(block.length).toBeLessThanOrEqual(1500);
    expect(block.endsWith("…")).toBe(true);
  });
});
