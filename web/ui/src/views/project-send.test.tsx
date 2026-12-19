import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";

vi.mock("../api/projects", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/projects")>();
  return { ...actual, listProjectChats: vi.fn() };
});

vi.mock("../api/rooms", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/rooms")>();
  return { ...actual, sendToRoom: vi.fn() };
});

import { listProjectChats } from "../api/projects";
import type { Project, ProjectChat } from "../api/projects";
import { sendToRoom } from "../api/rooms";
import { ToastProvider } from "../ui/gr8r";
import { SendToAgentDialog } from "./project-send";

function project(overrides: Partial<Project> = {}): Project {
  return {
    id: "postmen",
    name: "Postmen",
    icon: "folder",
    color: "gray",
    folder: "/Users/me/Lana Projects/postmen",
    linked: false,
    lead: "lana",
    members: ["coder"],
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

function chat(overrides: Partial<ProjectChat> = {}): ProjectChat {
  return {
    session_id: "s1",
    agent: "coder",
    title: "Fix tests",
    status: "done",
    updated_at: 2,
    created_at: 1,
    ...overrides,
  };
}

function renderDialog(node: ReactElement) {
  return render(<ToastProvider>{node}</ToastProvider>);
}

beforeEach(() => {
  vi.mocked(listProjectChats).mockResolvedValue([]);
  vi.mocked(sendToRoom).mockResolvedValue({
    session_id: "s2",
    created: true,
    turn: "t1",
  });
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("SendToAgentDialog", () => {
  it("sends the file into a new chat when the agent has none", async () => {
    const onClose = vi.fn();
    renderDialog(
      <SendToAgentDialog
        project={project()}
        file={{ path: "attachments/report.md", name: "report.md" }}
        fromAgent="lana"
        open
        onClose={onClose}
      />
    );

    expect(screen.getByText("report.md")).toBeTruthy();
    expect(screen.getByText("From lana")).toBeTruthy();
    expect(
      screen.getByRole("combobox", { name: "Send to" }).textContent
    ).toContain("coder");

    const startNew = screen.getByRole("radio", {
      name: "Start a new chat",
    }) as HTMLInputElement;
    expect(startNew.checked).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Send" }));

    await waitFor(() =>
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("coder", {
        text: "Here is report.md.",
        project: "postmen",
        attachments: ["attachments/report.md"],
        new_topic: true,
      })
    );
    expect(onClose).toHaveBeenCalled();
    expect(await screen.findByText("Sent to coder")).toBeTruthy();
  });

  it("continues the newest chat with the typed message", async () => {
    vi.mocked(listProjectChats).mockResolvedValue([
      chat({ session_id: "old", updated_at: 1 }),
      chat({ session_id: "new", title: "Newest chat", updated_at: 5 }),
    ]);
    renderDialog(
      <SendToAgentDialog
        project={project()}
        file={{ path: "attachments/report.md", name: "report.md" }}
        fromAgent="lana"
        open
        onClose={() => {}}
      />
    );

    const continueRadio = (await screen.findByRole("radio", {
      name: /Continue in/,
    })) as HTMLInputElement;
    await waitFor(() => expect(continueRadio.checked).toBe(true));
    expect(continueRadio.closest("label")?.textContent).toContain(
      "Continue in “Newest chat”"
    );

    fireEvent.change(screen.getByLabelText("Message"), {
      target: { value: "Please review this." },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));

    await waitFor(() =>
      expect(vi.mocked(sendToRoom)).toHaveBeenCalledWith("coder", {
        text: "Please review this.",
        project: "postmen",
        attachments: ["attachments/report.md"],
      })
    );
  });
});
