import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjects: vi.fn(), updateProject: vi.fn() };
});

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return { ...actual, sendToRoom: vi.fn() };
});

vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, listEvents: vi.fn() };
});

import { listProjects, updateProject } from "../api/projects";
import type { Project } from "../api/projects";
import { sendToRoom } from "../api/rooms";
import { listEvents } from "../api/sessions";
import type { SessionEvent } from "../api/sessions";
import { ContinueElsewhereDialog } from "./project-continue";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "alpha",
    name: "Alpha",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Lana Projects/alpha",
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
    attach_root: "/Users/me/.lana/projects/alpha",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
    ...overrides,
  };
}

function event(overrides: Partial<SessionEvent> = {}): SessionEvent {
  return {
    seq: 1,
    kind: "user/message",
    turn_id: "t1",
    created_at: 1,
    payload: { content: [{ type: "text", text: "Hello there" }] },
    ...overrides,
  };
}

const fromProject = project();
const destination = project({
  id: "beta",
  name: "Beta",
  folder: "/Users/me/Lana Projects/beta",
  attach_root: "/Users/me/.lana/projects/beta",
});

beforeEach(() => {
  window.location.hash = "#/projects/alpha/chats/coder?session=s1";
  vi.mocked(listProjects).mockResolvedValue([fromProject, destination]);
  vi.mocked(updateProject).mockResolvedValue(destination);
  vi.mocked(listEvents).mockResolvedValue({
    events: [
      event({ seq: 1, payload: { content: [{ type: "text", text: "Hello there" }] } }),
      event({
        seq: 2,
        kind: "assistant/message",
        payload: { content: [{ type: "text", text: "Working on it" }] },
      }),
    ],
    last_seq: 2,
  });
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s9",
    created: true,
    turn: "t9",
  });
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("ContinueElsewhereDialog", () => {
  it("adds the agent, sends the summary with the link, and opens the chat", async () => {
    const onClose = vi.fn();
    render(
      <ContinueElsewhereDialog
        fromProject={fromProject}
        agent="coder"
        sessionId="s1"
        open
        onClose={onClose}
      />
    );

    const summary = screen.getByLabelText("Summary") as HTMLTextAreaElement;
    await waitFor(() =>
      expect(summary.value).toContain("• Hello there\n• Working on it")
    );
    await waitFor(() =>
      expect(
        (
          screen.getByRole("button", {
            name: "Start chat",
          }) as HTMLButtonElement
        ).disabled
      ).toBe(false)
    );

    fireEvent.click(screen.getByRole("button", { name: "Start chat" }));

    await waitFor(() =>
      expect(vi.mocked(updateProject)).toHaveBeenCalledWith("beta", {
        members: ["coder"],
      })
    );
    await waitFor(() =>
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("coder", {
        text: expect.stringContaining(
          "From: #/projects/alpha/chats/coder?session=s1"
        ),
        project: "beta",
        new_topic: true,
      })
    );
    await waitFor(() =>
      expect(window.location.hash).toBe("#/projects/beta/chats/coder")
    );
    expect(onClose).toHaveBeenCalled();
  });

  it("keeps an existing member and sends without the link when unchecked", async () => {
    vi.mocked(listProjects).mockResolvedValue([
      fromProject,
      project({
        id: "beta",
        name: "Beta",
        members: ["coder"],
        folder: "/Users/me/Lana Projects/beta",
        attach_root: "/Users/me/.lana/projects/beta",
      }),
    ]);
    render(
      <ContinueElsewhereDialog
        fromProject={fromProject}
        agent="coder"
        sessionId="s1"
        open
        onClose={() => {}}
      />
    );

    const summary = screen.getByLabelText("Summary") as HTMLTextAreaElement;
    await waitFor(() => expect(summary.value).toContain("• Hello there"));

    fireEvent.click(
      screen.getByRole("checkbox", { name: "Link back to the original chat" })
    );
    fireEvent.click(screen.getByRole("button", { name: "Start chat" }));

    await waitFor(() =>
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("coder", {
        text: "• Hello there\n• Working on it",
        project: "beta",
        new_topic: true,
      })
    );
    expect(vi.mocked(updateProject)).not.toHaveBeenCalled();
  });
});
