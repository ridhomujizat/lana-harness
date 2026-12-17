import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import * as memoryApi from "../api/memory";
import type {
  AgentMemoryDetailResponse,
  MemoryOverviewResponse,
  MemoryReviewResponse,
} from "../api/memory";
import { SettingsMemoryPage } from "./settings-memory";

vi.mock("../api/memory", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/memory")>();
  return {
    ...actual,
    getMemoryOverview: vi.fn(),
    saveAboutYou: vi.fn(),
    getAgentMemory: vi.fn(),
    saveAgentMemory: vi.fn(),
    promoteAgentMemory: vi.fn(),
    getMemoryReview: vi.fn(),
    previewMemoryCleanup: vi.fn(),
    applyMemoryCleanup: vi.fn(),
    restoreMemoryBackup: vi.fn(),
  };
});

const baseOverview: MemoryOverviewResponse = {
  about_you: {
    content: "# About me\n\nMy name is Ridho.\n\n## Communication\n- Prefer Indonesian.",
    characters: 68,
    limit: 2000,
    version: "about-v1",
    legacy_delimiters: false,
  },
  agents: [
    {
      name: "postman-creator",
      display_name: "Postman Creator",
      memory_count: 2,
      characters: 88,
      limit: 8000,
    },
    {
      name: "coding-assistant",
      display_name: "Coding Assistant",
      memory_count: 1,
      characters: 44,
      limit: 8000,
    },
  ],
  backups: [],
};

const coderDetail: AgentMemoryDetailResponse = {
  name: "coding-assistant",
  display_name: "Coding Assistant",
  version: "coder-v1",
  characters: 44,
  limit: 8000,
  entries: [
    { id: 1, content: "Ridho prefers pnpm for JavaScript projects." },
  ],
};

const sampleReview: MemoryReviewResponse = {
  version: "about-v1",
  legacy_delimiters: false,
  characters_before: 120,
  estimated_tokens_before: 30,
  summary: { global_profile: 1, operational_instruction: 1 },
  backups: [],
  items: [
    {
      id: "u1",
      text: "My name is Ridho.",
      category: "global_profile",
      proposed_action: "keep",
      reason: "Personal identity suitable for all agents.",
      sensitive: false,
    },
    {
      id: "u2",
      text: "Always delegate coding tasks to Claude Code CLI.",
      category: "operational_instruction",
      proposed_action: "move",
      reason: "Operational instruction that should stay agent-local.",
      sensitive: false,
    },
  ],
};

describe("SettingsMemoryPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(memoryApi.getMemoryOverview).mockResolvedValue(baseOverview);
    vi.mocked(memoryApi.saveAboutYou).mockResolvedValue({
      version: "about-v2",
      characters: 80,
      limit: 2000,
    });
    vi.mocked(memoryApi.getAgentMemory).mockResolvedValue(coderDetail);
    vi.mocked(memoryApi.saveAgentMemory).mockResolvedValue({
      ...coderDetail,
      version: "coder-v2",
      entries: [],
      characters: 0,
    });
    vi.mocked(memoryApi.promoteAgentMemory).mockResolvedValue({
      about_version: "about-v2",
      about_content:
        baseOverview.about_you.content +
        "\n\nRidho prefers pnpm for JavaScript projects.",
      about_characters: 112,
      agent_version: "coder-v2",
      agent_entries: [],
      agent_characters: 0,
      already_in_about: false,
    });
    vi.mocked(memoryApi.getMemoryReview).mockResolvedValue(sampleReview);
    vi.mocked(memoryApi.previewMemoryCleanup).mockResolvedValue({
      version: "about-v1",
      about_you_after: "My name is Ridho.",
      characters_before: 120,
      characters_after: 17,
      estimated_tokens_before: 30,
      estimated_tokens_after: 5,
      kept: 1,
      moved: {
        "coding-assistant": ["Always delegate coding tasks to Claude Code CLI."],
      },
      removed: 0,
    });
    vi.mocked(memoryApi.applyMemoryCleanup).mockResolvedValue({
      version: "about-v3",
      backup: "USER.md.20261217T150000Z.bak",
      kept: 1,
      moved: 1,
      removed: 0,
      characters_before: 120,
      characters_after: 17,
    });
  });

  afterEach(() => vi.clearAllMocks());

  it("edits About you as natural Markdown, previews it, and hides internal filenames and § delimiters", async () => {
    render(<SettingsMemoryPage />);

    const editor = (await screen.findByLabelText(
      "About you Markdown"
    )) as HTMLTextAreaElement;
    expect(editor.value).toBe(baseOverview.about_you.content);
    expect(screen.getByText("Information shared with all your agents.")).toBeTruthy();
    expect(screen.getByText("Shared across all agents")).toBeTruthy();
    expect(screen.queryByText(/USER\.md|MEMORY\.md|§/)).toBeNull();

    // Preview rendered Markdown.
    fireEvent.click(screen.getByRole("tab", { name: "Preview" }));
    const preview = screen.getByLabelText("About you preview");
    expect(within(preview).getByRole("heading", { name: "About me" })).toBeTruthy();

    // Switch back to Edit, update Markdown, see unsaved changes, and save.
    fireEvent.click(screen.getByRole("tab", { name: "Edit" }));
    const nextText = baseOverview.about_you.content + "\n- Timezone: Asia/Jakarta.";
    fireEvent.change(screen.getByLabelText("About you Markdown"), {
      target: { value: nextText },
    });
    expect(screen.getByText("Unsaved changes")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(memoryApi.saveAboutYou).toHaveBeenCalledWith(nextText, "about-v1");
    });
    expect(await screen.findByText("Saved for all agents.")).toBeTruthy();
  });

  it("displays agent memories with explicit scope, delete confirmation, and promote to About you", async () => {
    render(<SettingsMemoryPage />);
    expect(await screen.findByText("Postman Creator")).toBeTruthy();
    expect(screen.getByText("2 memories")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /Coding Assistant/i }));
    expect(
      await screen.findByText("Ridho prefers pnpm for JavaScript projects.")
    ).toBeTruthy();
    expect(screen.getByText("Private to Coding Assistant")).toBeTruthy();

    // Delete requires explicit confirmation.
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(screen.getByText("Delete memory?")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    // Explicitly share with all agents (promote).
    fireEvent.click(
      screen.getByRole("button", { name: "Share with all agents" })
    );
    expect(screen.getByText("Share with all agents?")).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Share in About you" })
    );
    await waitFor(() => {
      expect(memoryApi.promoteAgentMemory).toHaveBeenCalledWith({
        agent: "coding-assistant",
        entry_id: 1,
        expected_agent_version: "coder-v1",
        expected_about_version: "about-v1",
        remove_from_agent: true,
      });
    });
  });

  it("requires explicit destination agent and preview confirmation during Review memories", async () => {
    render(<SettingsMemoryPage />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Review memories" })
    );

    expect(
      await screen.findByText("Always delegate coding tasks to Claude Code CLI.")
    ).toBeTruthy();

    // Preview button stays disabled until user explicitly selects a target agent for the moved item.
    const previewBtn = screen.getByRole("button", {
      name: "Preview changes",
    }) as HTMLButtonElement;
    expect(previewBtn.disabled).toBe(true);

    // Select destination agent via Gr8r Select combobox.
    const agentSelect = screen.getByRole("combobox", {
      name: "Destination agent for item u2",
    });
    fireEvent.click(agentSelect);
    fireEvent.click(
      await screen.findByRole("option", { name: "Coding Assistant" })
    );

    await waitFor(() => {
      expect(previewBtn.disabled).toBe(false);
    });

    fireEvent.click(previewBtn);
    expect(
      await screen.findByText("Preview cleanup changes")
    ).toBeTruthy();
    expect(screen.getByText("30 → 5")).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", { name: "Confirm and apply cleanup" })
    );
    await waitFor(() => {
      expect(memoryApi.applyMemoryCleanup).toHaveBeenCalledWith(
        "about-v1",
        true,
        [
          { id: "u1", action: "keep" },
          { id: "u2", action: "move", target_agent: "coding-assistant" },
        ]
      );
    });
  });
});
