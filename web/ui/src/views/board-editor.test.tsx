import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("./presence", () => ({
  useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }),
}));
vi.mock("../api/orchestration", async (orig) => ({
  ...(await orig<typeof import("../api/orchestration")>()),
  listChoices: vi.fn(),
  previewBoard: vi.fn(),
  applyBoard: vi.fn(),
  previewAssignment: vi.fn(),
  getOrchestrationSettings: vi.fn(),
  patchOrchestrationSettings: vi.fn(),
  getProfileMarkdown: vi.fn(),
  listTriggers: vi.fn(),
}));

import { ApiError } from "../api/client";
import {
  applyBoard,
  getOrchestrationSettings,
  getProfileMarkdown,
  listChoices,
  listTriggers,
  normalizeBoard,
  normalizeSettings,
  patchOrchestrationSettings,
  previewAssignment,
  previewBoard,
} from "../api/orchestration";
import type { Impact, ProfileChoice, TaskScope } from "../api/orchestration";
import { BoardEditor, addChoice, draftOf, removeChoice, withPolicy } from "./board-editor";
import { DEFAULT_STAGES } from "./task-model";
import { TaskSettings, settingsPatch } from "./task-settings";

const SCOPE: TaskScope = { kind: "project", id: "postmen" };
const BOARD = normalizeBoard({ id: "b1", name: "Main", revision: 3, stages: DEFAULT_STAGES });

const profile = (over: Partial<ProfileChoice>): ProfileChoice => ({
  profile_id: "claude-code",
  name: "Claude Code",
  kind: "tool",
  executor: "claude-code",
  roles: ["worker"],
  models: [{ provider_id: "", model_id: "claude-opus-5-6", label: "Opus 5.6", efforts: ["medium", "high"] }],
  accounts: [{ device_id: "studio", ref: "acct_work", label: "Work", available: false, reason: "Signed out" }],
  auto_account: true,
  available: true,
  reason: "",
  ...over,
});

const impact = (over: Partial<Impact> = {}): Impact => ({
  preview_id: "p1",
  summary: "",
  consequences: [],
  blockers: [],
  permissions: [],
  tasks: [],
  removed_stages: [],
  ...over,
});

beforeEach(() => {
  for (const fn of [
    listChoices,
    previewBoard,
    applyBoard,
    previewAssignment,
    getOrchestrationSettings,
    patchOrchestrationSettings,
    getProfileMarkdown,
    listTriggers,
  ]) {
    vi.mocked(fn as () => unknown).mockReset();
  }
  vi.mocked(listTriggers).mockResolvedValue([]);
  vi.mocked(listChoices).mockResolvedValue([
    profile({}),
    profile({ profile_id: "lana-rina", name: "Rina", kind: "agent", accounts: [] }),
    profile({ profile_id: "codex", name: "Codex", available: false, reason: "Not signed in" }),
  ]);
  vi.mocked(previewBoard).mockResolvedValue(impact());
  vi.mocked(applyBoard).mockImplementation((_s, b, draft) => Promise.resolve({ ...b, ...draft, revision: b.revision + 1 }));
});

function open(name: string): void {
  fireEvent.click(within(screen.getByRole("region", { name: "Stages" })).getByRole("button", { name }));
}

async function pickOption(combobox: string, option: string): Promise<void> {
  fireEvent.click(screen.getByRole("combobox", { name: combobox }));
  fireEvent.click(await screen.findByRole("option", { name: option }));
}

describe("policy rules", () => {
  const empty = { stage_id: "review", role: "worker" as const, mode: "lead_chooses" as const, choices: [] };

  it("allows the same agent twice with different IDs", () => {
    const two = addChoice(addChoice(empty, "claude-code"), "claude-code");
    expect(two.choices.map((c) => c.id)).toEqual(["claude-code", "claude-code-2"]);
  });

  it("inherits again when the last choice goes, and never keeps a missing fixed one", () => {
    const one = addChoice(empty, "claude-code");
    expect(withPolicy(withPolicy(draftOf(BOARD), one), { ...one, choices: [] }).policies).toEqual([]);
    const other = addChoice({ ...empty, stage_id: "in_progress" }, "codex");
    const both = withPolicy(withPolicy(draftOf(BOARD), one), other);
    expect(withPolicy(both, { ...one, mode: "fixed" }).policies.map((p) => p.stage_id)).toEqual(["review", "in_progress"]);
    const fixed = { ...addChoice(one, "codex"), mode: "fixed" as const, fixed_choice_id: "claude-code" };
    expect(removeChoice(fixed, "claude-code").fixed_choice_id).toBe("codex");
  });
});

describe("BoardEditor", () => {
  it("adds agents to a stage, with a reason for one that cannot be used", async () => {
    render(<BoardEditor scope={SCOPE} board={BOARD} onBack={() => {}} onApplied={() => {}} />);
    open("In Progress");
    const add = screen.getByRole("button", { name: "Add agent" }) as HTMLButtonElement;
    await waitFor(() => expect(add.disabled).toBe(false));
    fireEvent.click(add);
    const codex = screen.getByRole("menuitem", { name: /Codex/ }) as HTMLButtonElement;
    expect(codex.disabled).toBe(true);
    expect(codex.textContent).toContain("Not signed in");
    fireEvent.click(screen.getByRole("menuitem", { name: "Claude Code" }));
    fireEvent.click(add);
    fireEvent.click(screen.getByRole("menuitem", { name: "Rina" }));

    await pickOption("Model for Claude Code", "Opus 5.6");
    await pickOption("Effort for Claude Code", "High");
    await pickOption("Account for Claude Code", "Work (not available)");
    expect(screen.getByText("Signed out")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
    fireEvent.click(await screen.findByRole("button", { name: "Apply changes" }));
    await waitFor(() => expect(applyBoard).toHaveBeenCalledTimes(1));
    const [, , draft, previewId, migration] = vi.mocked(applyBoard).mock.calls[0]!;
    expect(previewId).toBe("p1");
    expect(migration).toEqual({ migration: "future" });
    expect(draft.policies).toEqual([
      {
        stage_id: "in_progress",
        role: "worker",
        mode: "lead_chooses",
        choices: [
          {
            id: "claude-code",
            profile_id: "claude-code",
            provider_id: undefined,
            model_id: "claude-opus-5-6",
            effort: "high",
            account: { mode: "pinned", device_id: "studio", ref: "acct_work" },
            use_for: "",
          },
          { id: "lana-rina", profile_id: "lana-rina", account: { mode: "auto" }, use_for: "" },
        ],
      },
    ]);
  });

  it("lets Lana choose the laptop, and tells which account costs money", async () => {
    const nix = { id: "d_nix", name: "nixos", reason: "", work_reason: "" };
    vi.mocked(listChoices).mockResolvedValue([
      profile({ laptops: [nix], accounts: [{ device_id: "studio", ref: "key", label: "API key", available: true, reason: "", in_pool: true, paid: true }] }),
    ]);
    render(<BoardEditor scope={SCOPE} board={BOARD} onBack={() => {}} onApplied={() => {}} />);
    open("In Progress");
    const add = screen.getByRole("button", { name: "Add agent" }) as HTMLButtonElement;
    await waitFor(() => expect(add.disabled).toBe(false));
    fireEvent.click(add);
    fireEvent.click(screen.getByRole("menuitem", { name: "Claude Code" }));
    await pickOption("Account for Claude Code", "API key (each call costs money)");
    await pickOption("Laptop for Claude Code", "Auto: the laptop with room");
    expect(screen.getByRole("combobox", { name: "Laptop for Claude Code" }).textContent).toContain("Auto");
    expect(screen.queryByText(/not online/)).toBeNull();
    fireEvent.click(screen.getByRole("combobox", { name: "Laptop for Claude Code" }));
    expect(screen.queryByRole("option", { name: /offline/ })).toBeNull();
  });

  it("gives a stage default Done when items", async () => {
    render(<BoardEditor scope={SCOPE} board={BOARD} onBack={() => {}} onApplied={() => {}} />);
    open("Review");
    fireEvent.click(screen.getByRole("button", { name: "Add a result you expect" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Result 1" }), { target: { value: "Screens match the design" } });
    await pickOption("Check for result 1", "Proof");
    fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
    fireEvent.click(await screen.findByRole("button", { name: "Apply changes" }));
    await waitFor(() => expect(applyBoard).toHaveBeenCalledTimes(1));
    const draft = vi.mocked(applyBoard).mock.calls[0]![2];
    expect(draft.stages.find((s) => s.id === "review")?.done_when).toEqual([
      { id: "dw_1", text: "Screens match the design", kind: "evidence", command: "", evidence_kind: "image", extra: {} },
    ]);
    expect(draft.stages.filter((s) => s.done_when?.length)).toHaveLength(1);
  });

  it("needs a new stage for the tasks of a removed one", async () => {
    vi.mocked(previewBoard).mockResolvedValue(impact({ tasks: [{ id: "t1", title: "Export CSV", stage_id: "review" }] }));
    render(<BoardEditor scope={SCOPE} board={BOARD} onBack={() => {}} onApplied={() => {}} />);
    open("Review");
    fireEvent.click(screen.getByRole("button", { name: "Remove this stage" }));
    fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
    fireEvent.click(await screen.findByRole("radio", { name: /All active tasks/ }));
    const apply = screen.getByRole("button", { name: "Apply changes" }) as HTMLButtonElement;
    expect(apply.disabled).toBe(true);
    await pickOption("New stage for Review", "Need You");
    expect(apply.disabled).toBe(false);
    fireEvent.click(apply);
    await waitFor(() =>
      expect(vi.mocked(applyBoard).mock.calls[0]?.[4]).toEqual({ migration: "active", stage_mapping: { review: "need_you" } })
    );
  });

  it("reads the preview again when it went stale, and applies nothing by itself", async () => {
    vi.mocked(applyBoard).mockRejectedValueOnce(new ApiError(409, "stale_preview", "Changed"));
    render(<BoardEditor scope={SCOPE} board={BOARD} onBack={() => {}} onApplied={() => {}} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Board name" }), { target: { value: "Bugs" } });
    fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
    fireEvent.click(await screen.findByRole("button", { name: "Apply changes" }));
    expect(await screen.findByText(/This changed while you were looking/)).toBeTruthy();
    await waitFor(() => expect(previewBoard).toHaveBeenCalledTimes(2));
    expect(applyBoard).toHaveBeenCalledTimes(1);
  });

  it("stops an edit of an older version", () => {
    const props = { scope: SCOPE, onBack: () => {}, onApplied: () => {} };
    const { rerender } = render(<BoardEditor {...props} board={BOARD} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Board name" }), { target: { value: "Bugs" } });
    rerender(<BoardEditor {...props} board={{ ...BOARD, revision: 4, name: "Renamed" }} />);
    expect((screen.getByRole("button", { name: "Review changes" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Load latest" }));
    expect((screen.getByRole("textbox", { name: "Board name" }) as HTMLInputElement).value).toBe("Renamed");
  });

  it("tries an example against the draft without starting anything", async () => {
    vi.mocked(previewAssignment).mockResolvedValue({ choice_id: "claude-code", reason: "Crosses packages", available: true, alternatives: [] });
    const role_policies = { worker: { mode: "lead_chooses", choices: [{ id: "claude-code", profile_id: "claude-code" }] } };
    const board = normalizeBoard({ id: "b1", name: "Main", revision: 3, stages: [{ id: "todo", name: "Todo", role_policies }] });
    render(<BoardEditor scope={SCOPE} board={board} onBack={() => {}} onApplied={() => {}} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Try an example task" }), { target: { value: "Refactor sessions" } });
    fireEvent.click(screen.getByRole("button", { name: "See who gets it" }));
    expect(await screen.findByText(/Crosses packages/)).toBeTruthy();
    expect(vi.mocked(previewAssignment).mock.calls[0]?.[2]).toBe("Refactor sessions");
    expect(applyBoard).not.toHaveBeenCalled();
  });
});

describe("TaskSettings", () => {
  const wire = {
    revision: 5,
    autonomy: "auto",
    limits: {
      max_scope_concurrent: 3,
      max_device_concurrent: 6,
      cpu_high_watermark: 0.85,
      cpu_low_watermark: 0.7,
      min_avail_ram_mb: 2048,
      resume_avail_ram_mb: 3072,
      default_retry_limit: 1,
      max_handoffs: 2,
    },
    git: { isolate_worktrees: true, auto_push: false, require_authority: true },
    profiles: [{ id: "claude-code", name: "Claude Code" }],
    effective_sources: { autonomy: "default", limits: "chat" },
  };

  it("sends only the groups that changed, each one whole", () => {
    const before = normalizeSettings(wire);
    expect(settingsPatch(before, before)).toEqual({});
    expect(settingsPatch(before, { ...before, limits: { ...before.limits, max_cost_usd: 5 } })).toEqual({
      limits: { ...wire.limits, max_cost_usd: 5, hard_budget: false },
    });
    expect(settingsPatch(before, { ...before, git: { ...before.git, auto_push: true } })).toEqual({
      git: { isolate_worktrees: true, auto_push: true, require_authority: true },
    });
  });

  describe("agents of a Workbench space", () => {
    const SPACE: TaskScope = { kind: "workbench", spaceId: "sp" };
    const space = {
      ...wire,
      coordinator: "claude-code",
      reviewer: "claude-code",
      stages: [
        { id: "todo", name: "Todo", kind: "todo" },
        { id: "in_progress", name: "In Progress", kind: "in_progress" },
        { id: "review", name: "Review", kind: "review", gates: [{ id: "g", kind: "independent_review", name: "Review", required: true }] },
        { id: "need_you", name: "Need You", kind: "need_you" },
        { id: "done", name: "Done", kind: "done" },
      ],
    };
    const everyRole = ["lead", "worker", "reviewer"];

    beforeEach(() => {
      vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(space));
      vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...space, revision: 6 }));
      vi.mocked(listChoices).mockResolvedValue([
        profile({ roles: everyRole }),
        profile({ profile_id: "lana-rina", name: "Rina", kind: "agent", roles: everyRole, accounts: [] }),
        profile({ profile_id: "codex", name: "Codex", roles: ["worker"] }),
      ]);
    });

    it("offers a linked laptop with the reason why an agent cannot work there", async () => {
      const nix = { id: "d_nix", name: "nixos", reason: "", work_reason: "" };
      vi.mocked(listChoices).mockResolvedValue([
        profile({ roles: everyRole, laptops: [nix] }),
        profile({
          profile_id: "command-code", name: "Command Code", executor: "command-code",
          laptops: [{ ...nix, work_reason: "Command Code can only change files on a Mac, where Lana can limit what it writes" }],
        }),
      ]);
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      const step = await screen.findByRole("region", { name: "Step: In Progress" });
      const add = async (name: string) => {
        const button = within(step).getByRole("button", { name: "Add agent" }) as HTMLButtonElement;
        await waitFor(() => expect(button.disabled).toBe(false));
        fireEvent.click(button);
        fireEvent.click(screen.getByRole("menuitem", { name }));
      };
      await add("Command Code");
      await pickOption("Laptop for Command Code", "nixos (not available)");
      expect(within(step).getByText(/can only change files on a Mac/)).toBeTruthy();
      await pickOption("Laptop for Command Code", "This laptop");
      expect(within(step).queryByText(/can only change files on a Mac/)).toBeNull();
      await add("Claude Code");
      await pickOption("Laptop for Claude Code", "nixos");
      fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
      await waitFor(() => expect(patchOrchestrationSettings).toHaveBeenCalledTimes(1));
      expect(JSON.stringify(vi.mocked(patchOrchestrationSettings).mock.calls[0])).toContain('"device_id":"d_nix"');
    });

    it("saves a model and an account for one step, and sends every step back", async () => {
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      const step = await screen.findByRole("region", { name: "Step: In Progress" });
      /* Only the steps where an agent works. */
      expect(screen.getAllByRole("region", { name: /^Step: / }).map((r) => r.getAttribute("aria-label"))).toEqual([
        "Step: In Progress",
        "Step: Review",
      ]);
      const add = within(step).getByRole("button", { name: "Add agent" }) as HTMLButtonElement;
      await waitFor(() => expect(add.disabled).toBe(false));
      fireEvent.click(add);
      fireEvent.click(screen.getByRole("menuitem", { name: "Claude Code" }));
      await pickOption("Model for Claude Code", "Opus 5.6");
      await pickOption("Account for Claude Code", "Work (not available)");
      fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
      await waitFor(() => expect(patchOrchestrationSettings).toHaveBeenCalledTimes(1));
      const [scope, revision, patch] = vi.mocked(patchOrchestrationSettings).mock.calls[0]!;
      expect([scope, revision, Object.keys(patch)]).toEqual([SPACE, 5, ["routing"]]);
      expect(patch.routing?.stages.map((s) => s.id)).toEqual(["todo", "in_progress", "review", "need_you", "done"]);
      expect(patch.routing?.policies).toMatchObject([
        {
          stage_id: "in_progress",
          role: "worker",
          choices: [
            { profile_id: "claude-code", model_id: "claude-opus-5-6", account: { mode: "pinned", device_id: "studio", ref: "acct_work" } },
          ],
        },
      ]);
    });

    it("offers only agents that can do the role", async () => {
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      const review = await screen.findByRole("region", { name: "Step: Review" });
      const add = within(review).getByRole("button", { name: "Add agent" }) as HTMLButtonElement;
      await waitFor(() => expect(add.disabled).toBe(false));
      fireEvent.click(add);
      expect(screen.getAllByRole("menuitem").map((m) => m.textContent)).toEqual(["Rina", "Claude Code"]);
    });

    it("changes the coordinator and the reviewer by profile ID", async () => {
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      await waitFor(() => expect((screen.getByRole("combobox", { name: "Reviewer" }) as HTMLButtonElement).disabled).toBe(false));
      await pickOption("Reviewer", "Rina");
      fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
      await waitFor(() => expect(patchOrchestrationSettings).toHaveBeenCalledWith(SPACE, 5, { reviewer: "lana-rina" }));
    });

    it("says so when the saved coordinator is not one of the agents", async () => {
      vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...space, coordinator: "gone" }));
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      expect(await screen.findByText(/This agent was not found/)).toBeTruthy();
      expect(screen.getByRole("combobox", { name: "Coordinator" }).textContent).toContain("gone");
    });

    it("shows a single calm notice when coordinator and reviewer share an unavailable tool", async () => {
      vi.mocked(listChoices).mockResolvedValue([
        profile({
          roles: everyRole,
          available: false,
          reason: 'Claude Code binary "claude" is not installed on PATH',
        }),
        profile({ profile_id: "lana-rina", name: "Rina", kind: "agent", roles: everyRole, accounts: [] }),
      ]);
      render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      const notices = await screen.findAllByText(/Claude Code is not installed/);
      expect(notices).toHaveLength(1);
      expect(document.querySelectorAll(".err")).toHaveLength(0);
    });

    it("pins the save bar at the bottom outside the scrollable settings body", async () => {
      const { container } = render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      await screen.findByRole("button", { name: "Save settings" });
      const root = container.querySelector(".tk-settings")!;
      const body = root.querySelector(":scope > .tk-settings-body");
      const savebar = root.querySelector(":scope > .tk-savebar");
      expect(body).not.toBeNull();
      expect(savebar).not.toBeNull();
      expect(root.lastElementChild).toBe(savebar);
      expect(body!.contains(savebar)).toBe(false);
    });

    it("never names a project or a board", async () => {
      const { container } = render(<TaskSettings scope={SPACE} onBack={() => {}} />);
      await screen.findByRole("region", { name: "Step: Review" });
      expect(container.textContent).not.toMatch(/project|board/i);
    });

    it("leaves the steps of a project to its boards", async () => {
      vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...space, stages: undefined }));
      render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
      expect(await screen.findByRole("region", { name: "Agents" })).toBeTruthy();
      expect(screen.queryByRole("region", { name: "Who works at each step" })).toBeNull();
    });
  });

  it("shows load in percent and does not save an empty required limit", async () => {
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(wire));
    vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...wire, revision: 6 }));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const load = (await screen.findByLabelText("Hold new work above this CPU load (%)")) as HTMLInputElement;
    const save = screen.getByRole("button", { name: "Save settings" }) as HTMLButtonElement;
    expect(load.value).toBe("85");
    fireEvent.change(load, { target: { value: "" } });
    expect(save.disabled).toBe(true);
    fireEvent.change(load, { target: { value: "90" } });
    fireEvent.click(save);
    await waitFor(() =>
      expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, {
        limits: { ...wire.limits, cpu_high_watermark: 0.9, hard_budget: false },
      })
    );
  });

  it("defaults the loop warning locally until the owner edits it", async () => {
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(wire));
    vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...wire, revision: 6 }));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const input = await screen.findByLabelText("Repeated tool rounds before warning") as HTMLInputElement;
    expect(input.value).toBe("15");
    fireEvent.change(input, { target: { value: "8" } });
    fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, {
      limits: { ...wire.limits, progress_window: 8, hard_budget: false },
    }));
  });

  it("shows the longest run in hours and sends 0.5 as 1800 seconds", async () => {
    const withRun = { ...wire, limits: { ...wire.limits, max_runtime_seconds: 10800 } };
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(withRun));
    vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...withRun, revision: 6 }));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const input = (await screen.findByLabelText("Longest run of one step (hours)")) as HTMLInputElement;
    expect(input.value).toBe("3");
    fireEvent.change(input, { target: { value: "0.5" } });
    fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() =>
      expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, {
        limits: { ...wire.limits, max_runtime_seconds: 1800, hard_budget: false },
      })
    );
  });

  it("sends an empty longest run as no limit", async () => {
    const withRun = { ...wire, limits: { ...wire.limits, max_runtime_seconds: 10800 } };
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(withRun));
    vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...withRun, revision: 6 }));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const input = (await screen.findByLabelText("Longest run of one step (hours)")) as HTMLInputElement;
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() =>
      expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, {
        limits: { ...wire.limits, max_runtime_seconds: null, hard_budget: false },
      })
    );
  });

  it("shows a server zero longest run as empty", async () => {
    const withZero = { ...wire, limits: { ...wire.limits, max_runtime_seconds: 0 } };
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(withZero));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const input = (await screen.findByLabelText("Longest run of one step (hours)")) as HTMLInputElement;
    expect(input.value).toBe("");
    expect(input.placeholder).toBe("No limit");
  });

  it("loads the Markdown of a profile when it opens, and saves only that", async () => {
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(wire));
    vi.mocked(getProfileMarkdown).mockResolvedValue("---\nid: claude-code\n---\n");
    vi.mocked(patchOrchestrationSettings).mockResolvedValue(normalizeSettings({ ...wire, revision: 6 }));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    const box = (await screen.findByText("Claude Code")).closest("details")!;
    expect(getProfileMarkdown).not.toHaveBeenCalled();
    box.open = true;
    fireEvent(box, new Event("toggle"));
    const text = await within(box).findByLabelText("Markdown of Claude Code");
    fireEvent.change(text, { target: { value: "---\nid: claude-code\nretry_limit: 2\n---\n" } });
    fireEvent.click(within(box).getByRole("button", { name: "Save profile" }));
    await waitFor(() =>
      expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, {
        markdown_profile: "---\nid: claude-code\nretry_limit: 2\n---\n",
      })
    );
  });

  it("shows sources, saves with the revision, and stops on a conflict", async () => {
    vi.mocked(getOrchestrationSettings).mockResolvedValue(normalizeSettings(wire));
    vi.mocked(patchOrchestrationSettings).mockRejectedValue(new ApiError(409, "stale_revision", "Changed"));
    render(<TaskSettings scope={SCOPE} onBack={() => {}} />);
    expect(await screen.findByText("Set in a chat.")).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: /^Ask first/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText(/nothing was saved/)).toBeTruthy();
    expect(patchOrchestrationSettings).toHaveBeenCalledWith(SCOPE, 5, { autonomy: "ask_first" });
    fireEvent.click(screen.getByRole("button", { name: "Load latest" }));
    await waitFor(() => expect(getOrchestrationSettings).toHaveBeenCalledTimes(2));
  });
});
