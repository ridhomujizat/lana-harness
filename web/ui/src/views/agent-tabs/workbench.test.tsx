import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("../../api/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/agents")>();
  return { ...actual, loadAgentTab: vi.fn(), updateAgent: vi.fn() };
});
vi.mock("../../api/workbench-options", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("../../api/workbench-options")>();
  return { ...actual, getWorkbenchOptions: vi.fn() };
});
vi.mock("../../api/workbench", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/workbench")>();
  return { ...actual, listWorkbenchFolders: vi.fn() };
});

import { ApiError } from "../../api/client";
import { loadAgentTab, updateAgent } from "../../api/agents";
import { getWorkbenchOptions } from "../../api/workbench-options";
import type { WorkbenchOptionsResponse } from "../../api/workbench-options";
import { listWorkbenchFolders } from "../../api/workbench";
import type { WorkbenchFolderList } from "../../api/workbench";
import type { ConfigAgent, ConfigWorkbench } from "../../api/settings";
import { WorkbenchTab } from "./workbench";

/* API-WBA-002 double: the six tools with their choices, fixed parts and limits. */
const OPTIONS: WorkbenchOptionsResponse = {
  agents: [
    {
      id: "claude-code",
      name: "Claude Code",
      installed: true,
      ready: "signed_in",
      accounts: [{ id: "main", label: "Main" }],
      models: [
        { id: "opus", label: "Opus" },
        { id: "sonnet", label: "Sonnet" },
        { id: "haiku", label: "Haiku" },
      ],
      permissions: [
        { id: "ask", label: "Ask" },
        { id: "accept-edits", label: "Accept edits" },
        { id: "plan", label: "Plan" },
        { id: "bypass", label: "Never ask", needs_full_auto: true },
      ],
      fixed: { account: "" },
      limits: [],
    },
    {
      id: "codex",
      name: "Codex",
      installed: true,
      ready: "signed_in",
      accounts: [{ id: "main", label: "Main" }],
      models: [{ id: "", label: "Default" }],
      permissions: [
        { id: "workspace", label: "Workspace, ask" },
        { id: "read-only", label: "Read only" },
        { id: "bypass", label: "Never ask", needs_full_auto: true },
      ],
      fixed: { account: "" },
      limits: [],
    },
    {
      id: "antigravity",
      name: "Antigravity",
      installed: true,
      ready: "signed_in",
      accounts: [{ id: "main", label: "Main" }],
      models: [{ id: "", label: "Default" }],
      permissions: [
        { id: "accept-edits", label: "Accept edits" },
        { id: "plan", label: "Plan" },
        { id: "bypass", label: "Never ask", needs_full_auto: true },
      ],
      fixed: { account: "" },
      limits: [],
    },
    {
      id: "command-code",
      name: "Command Code",
      installed: true,
      ready: "signed_in",
      accounts: [],
      models: [{ id: "", label: "Default" }],
      permissions: [
        { id: "ask", label: "Ask" },
        { id: "accept-edits", label: "Accept edits" },
        { id: "dont-ask", label: "Never ask", needs_full_auto: true },
      ],
      fixed: { account: "Own sign-in" },
      limits: [
        "Command Code signs in from its own file; Lana cannot choose an account.",
      ],
    },
    {
      id: "omp",
      name: "OMP",
      installed: true,
      ready: "signed_in",
      accounts: [
        { id: "", label: "Default" },
        { id: "work", label: "Work" },
      ],
      models: [{ id: "", label: "Default" }],
      permissions: [
        { id: "ask-to-run", label: "Ask to run" },
        { id: "ask", label: "Ask" },
        { id: "yolo", label: "Never ask", needs_full_auto: true },
      ],
      fixed: {},
      limits: [],
    },
    {
      id: "dsh",
      name: "dsh",
      installed: true,
      ready: "key_set",
      accounts: [],
      models: [{ id: "", label: "Default" }],
      permissions: [{ id: "ask", label: "Ask" }],
      fixed: { account: "API key" },
      limits: ["dsh always asks and has no permission modes."],
    },
  ],
};

/* Screen 1 (design/export/workbench-agents-1): the saved state. */
const SCREEN_ONE: ConfigWorkbench = {
  enabled: true,
  max_agents: 3,
  answers: "light",
  folders: ["~/coding/project/apikit"],
  agents: [
    {
      id: "claude-code",
      account: "main",
      model: "opus",
      permission: "accept-edits",
    },
    { id: "codex", account: "main", model: "", permission: "workspace" },
    { id: "omp", account: "", model: "", permission: "ask-to-run" },
  ],
};

const FOLDER_LIST: WorkbenchFolderList = {
  path: "/Users/ridho/coding/project/apikit",
  display: "~/coding/project/apikit",
  parent: "/Users/ridho/coding/project",
  branch: "main",
  entries: [],
  truncated: false,
};

const originalMatchMedia = window.matchMedia;

function mockPhone(matches: boolean) {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => ({
      matches,
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      addListener: () => undefined,
      removeListener: () => undefined,
      dispatchEvent: () => false,
    }),
  });
}

function mockLoad(workbench: ConfigWorkbench | undefined, version = "v1") {
  const agent: ConfigAgent = workbench ? { workbench } : {};
  vi.mocked(loadAgentTab).mockResolvedValue({
    version,
    agent,
    row: {
      name: "postman-creater",
      display_name: "",
      color: "brand",
    },
  });
  vi.mocked(getWorkbenchOptions).mockResolvedValue(OPTIONS);
  vi.mocked(listWorkbenchFolders).mockResolvedValue(FOLDER_LIST);
  vi.mocked(updateAgent).mockResolvedValue({
    name: "postman-creater",
    version: "v2",
    restart_required: false,
  });
}

async function renderTab() {
  const result = render(<WorkbenchTab name="postman-creater" />);
  await screen.findByRole("switch", { name: "Run coding agents" });
  return result;
}

beforeEach(() => {
  mockLoad(SCREEN_ONE);
});

afterEach(() => {
  vi.clearAllMocks();
  if (originalMatchMedia) {
    window.matchMedia = originalMatchMedia;
  } else {
    delete (window as unknown as { matchMedia?: unknown }).matchMedia;
  }
});

describe("Workbench tab (API-WBA-001, API-WBA-002)", () => {
  it("is off by default and hides the sections until turned on", async () => {
    mockLoad(undefined);
    await renderTab();

    const toggle = screen.getByRole("switch", {
      name: "Run coding agents",
    }) as HTMLInputElement;
    expect(toggle.checked).toBe(false);
    expect(
      screen.getByText(
        "Off for every agent until you turn it on. An agent that is off does not get the tool."
      )
    ).toBeTruthy();
    expect(screen.queryByText("Coding agents")).toBeNull();
    expect(screen.queryByText("Folders")).toBeNull();
    expect(screen.queryByText("Limits and answers")).toBeNull();
    expect(
      (screen.getByRole("button", { name: "Save changes" }) as HTMLButtonElement)
        .disabled
    ).toBe(true);
  });

  it("renders screen 1 from the config and the options", async () => {
    await renderTab();

    const run = screen.getByRole("switch", {
      name: "Run coding agents",
    }) as HTMLInputElement;
    expect(run.checked).toBe(true);
    expect(
      screen.getByText(
        /postman-creater can start Claude Code, Codex and others in the Workbench, steer them and report in the chat\. It never touches a terminal it did not start\./
      )
    ).toBeTruthy();

    expect(screen.getByText("3 on")).toBeTruthy();
    expect(screen.getAllByText("Signed in")).toHaveLength(5);
    expect(screen.getByText("API key set")).toBeTruthy();
    expect(screen.getByText("Own sign-in")).toBeTruthy();
    expect(screen.getByText("API key")).toBeTruthy();
    expect(
      within(screen.getByText("dsh").closest("li")!).getByText("Ask")
    ).toBeTruthy();

    expect(
      screen.getByRole("combobox", { name: "Claude Code account" }).textContent
    ).toContain("Main");
    expect(
      screen.getByRole("combobox", { name: "Claude Code model" }).textContent
    ).toContain("Opus");
    expect(
      screen.getByRole("combobox", { name: "Claude Code permission" })
        .textContent
    ).toContain("Accept edits");
    expect(
      screen.getByRole("combobox", { name: "Codex model" }).textContent
    ).toContain("Default");
    expect(
      screen.getByRole("combobox", { name: "Codex permission" }).textContent
    ).toContain("Workspace, ask");
    expect(
      screen.getByRole("combobox", { name: "OMP account" }).textContent
    ).toContain("Default");
    expect(
      screen.getByRole("combobox", { name: "OMP permission" }).textContent
    ).toContain("Ask to run");
    expect(
      screen.queryByRole("combobox", { name: "Command Code account" })
    ).toBeNull();
    expect(
      screen.queryByRole("combobox", { name: "dsh permission" })
    ).toBeNull();

    expect(
      (
        screen.getByRole("switch", {
          name: "Allow Claude Code",
        }) as HTMLInputElement
      ).checked
    ).toBe(true);
    expect(
      (
        screen.getByRole("switch", {
          name: "Allow Antigravity",
        }) as HTMLInputElement
      ).checked
    ).toBe(false);
    expect(
      (
        screen.getByRole("switch", {
          name: "Allow OMP",
        }) as HTMLInputElement
      ).checked
    ).toBe(true);

    expect(
      screen.getByText(
        "Command Code signs in from its own file; Lana cannot choose an account."
      )
    ).toBeTruthy();
    expect(
      screen.getByText("dsh always asks and has no permission modes.")
    ).toBeTruthy();

    expect(await screen.findByText("~/coding/project/apikit")).toBeTruthy();
    expect(await screen.findByText("git · main")).toBeTruthy();
    expect(listWorkbenchFolders).toHaveBeenCalledWith("~/coding/project/apikit");

    const stepper = screen.getByRole("group", { name: "Most at once" });
    expect(within(stepper).getByText("3")).toBeTruthy();

    expect(
      (
        screen.getByRole("radio", {
          name: "Light requests only",
        }) as HTMLInputElement
      ).checked
    ).toBe(true);
    expect(
      (screen.getByRole("radio", { name: "Full auto" }) as HTMLInputElement)
        .checked
    ).toBe(false);
    expect(screen.getByText("Answers by itself")).toBeTruthy();
    expect(screen.getByText("Asks you")).toBeTruthy();
    expect(screen.getByText("Edit files in its worktree")).toBeTruthy();
    expect(screen.getByText("git push, publish or deploy")).toBeTruthy();
    expect(
      screen.getByText("Used by the next coding agent that starts.")
    ).toBeTruthy();
  });

  it("edits every value, saves the workbench object and reloads the same values", async () => {
    mockLoad(undefined);
    const first = await renderTab();

    fireEvent.click(screen.getByRole("switch", { name: "Run coding agents" }));
    fireEvent.click(screen.getByRole("switch", { name: "Allow Claude Code" }));

    expect(
      screen.getByRole("combobox", { name: "Claude Code account" }).textContent
    ).toContain("Default");
    expect(
      screen.getByRole("combobox", { name: "Claude Code permission" })
        .textContent
    ).toContain("Ask");

    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code account" })
    );
    fireEvent.click(await screen.findByRole("option", { name: "Main" }));

    fireEvent.click(screen.getByRole("combobox", { name: "Claude Code model" }));
    fireEvent.click(await screen.findByRole("option", { name: "Opus" }));

    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code permission" })
    );
    fireEvent.click(
      await screen.findByRole("option", { name: "Accept edits" })
    );

    fireEvent.click(
      screen.getByRole("button", { name: "Increase most at once" })
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Increase most at once" })
    );
    expect(
      within(screen.getByRole("group", { name: "Most at once" })).getByText("5")
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Add folder" }));
    fireEvent.change(screen.getByLabelText("New folder path"), {
      target: { value: "~/coding/project/apikit" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("~/coding/project/apikit")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(updateAgent).toHaveBeenCalledWith(
        "postman-creater",
        {
          workbench: {
            enabled: true,
            max_agents: 5,
            answers: "light",
            folders: ["~/coding/project/apikit"],
            agents: [
              {
                id: "claude-code",
                account: "main",
                model: "opus",
                permission: "accept-edits",
              },
            ],
          },
        },
        "v1"
      )
    );
    expect(await screen.findByText("Changes saved.")).toBeTruthy();

    /* AC-WBA-001: the values survive a reload of the agent config. */
    const saved = vi.mocked(updateAgent).mock.calls[0]?.[1]?.workbench;
    expect(saved).toBeTruthy();
    first.unmount();
    mockLoad(saved, "v2");
    await renderTab();

    expect(
      (
        screen.getByRole("switch", {
          name: "Run coding agents",
        }) as HTMLInputElement
      ).checked
    ).toBe(true);
    expect(screen.getByText("1 on")).toBeTruthy();
    expect(
      screen.getByRole("combobox", { name: "Claude Code account" }).textContent
    ).toContain("Main");
    expect(
      screen.getByRole("combobox", { name: "Claude Code model" }).textContent
    ).toContain("Opus");
    expect(
      screen.getByRole("combobox", { name: "Claude Code permission" })
        .textContent
    ).toContain("Accept edits");
    expect(
      within(screen.getByRole("group", { name: "Most at once" })).getByText("5")
    ).toBeTruthy();
    expect(await screen.findByText("~/coding/project/apikit")).toBeTruthy();
  });

  it("offers never-ask modes only with Full auto and resets them when switching back", async () => {
    await renderTab();

    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code permission" })
    );
    await screen.findByRole("listbox");
    expect(screen.queryByRole("option", { name: "Never ask" })).toBeNull();
    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code permission" })
    );

    fireEvent.click(screen.getByRole("radio", { name: "Full auto" }));
    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code permission" })
    );
    fireEvent.click(await screen.findByRole("option", { name: "Never ask" }));
    expect(
      screen.getByRole("combobox", { name: "Claude Code permission" })
        .textContent
    ).toContain("Never ask");

    fireEvent.click(screen.getByRole("radio", { name: "Light requests only" }));
    expect(
      screen.getByRole("combobox", { name: "Claude Code permission" })
        .textContent
    ).toContain("Ask");
  });

  it("saves a never-ask mode together with Full auto", async () => {
    await renderTab();

    fireEvent.click(screen.getByRole("radio", { name: "Full auto" }));
    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code permission" })
    );
    fireEvent.click(await screen.findByRole("option", { name: "Never ask" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(vi.mocked(updateAgent).mock.calls[0]?.[1]?.workbench).toEqual({
        enabled: true,
        max_agents: 3,
        answers: "full_auto",
        folders: ["~/coding/project/apikit"],
        agents: [
          {
            id: "claude-code",
            account: "main",
            model: "opus",
            permission: "bypass",
          },
          { id: "codex", account: "main", model: "", permission: "workspace" },
          {
            id: "omp",
            account: "",
            model: "",
            permission: "ask-to-run",
          },
        ],
      })
    );
  });

  it("validates an added folder and removes one", async () => {
    vi.mocked(listWorkbenchFolders).mockImplementation(async (path: string) => ({
      ...FOLDER_LIST,
      display: path,
    }));
    await renderTab();

    fireEvent.click(screen.getByRole("button", { name: "Add folder" }));
    const input = screen.getByLabelText("New folder path");
    fireEvent.change(input, { target: { value: "relative/path" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(
      screen.getByText("A folder must be absolute or start with ~/.")
    ).toBeTruthy();

    fireEvent.change(input, { target: { value: "~/" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(
      screen.getByText("Choose a folder inside your home folder.")
    ).toBeTruthy();

    fireEvent.change(input, {
      target: { value: "~/coding/project/apikit" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(screen.getByText("This folder is already listed.")).toBeTruthy();

    fireEvent.change(input, { target: { value: "~/coding/other" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("~/coding/other")).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", {
        name: "Remove folder ~/coding/project/apikit",
      })
    );
    expect(screen.queryByText("~/coding/project/apikit")).toBeNull();
    expect(
      (
        screen.getByRole("button", { name: "Save changes" }) as HTMLButtonElement
      ).disabled
    ).toBe(false);
  });

  it("steps most at once between 1 and 10", async () => {
    await renderTab();
    const stepper = screen.getByRole("group", { name: "Most at once" });
    const fewer = screen.getByRole("button", { name: "Decrease most at once" });
    const more = screen.getByRole("button", { name: "Increase most at once" });

    fireEvent.click(fewer);
    fireEvent.click(fewer);
    expect(within(stepper).getByText("1")).toBeTruthy();
    expect((fewer as HTMLButtonElement).disabled).toBe(true);
    expect((more as HTMLButtonElement).disabled).toBe(false);

    for (let index = 0; index < 9; index += 1) {
      fireEvent.click(more);
    }
    expect(within(stepper).getByText("10")).toBeTruthy();
    expect((more as HTMLButtonElement).disabled).toBe(true);
    expect((fewer as HTMLButtonElement).disabled).toBe(false);
  });

  it("discards changes back to the saved values", async () => {
    await renderTab();
    const disc = screen.getByRole("button", {
      name: "Discard",
    }) as HTMLButtonElement;
    expect(disc.disabled).toBe(true);

    fireEvent.click(screen.getByRole("switch", { name: "Run coding agents" }));
    expect(
      (
        screen.getByRole("switch", {
          name: "Run coding agents",
        }) as HTMLInputElement
      ).checked
    ).toBe(false);
    expect(screen.queryByText("Coding agents")).toBeNull();

    expect(disc.disabled).toBe(false);
    fireEvent.click(disc);
    expect(
      (
        screen.getByRole("switch", {
          name: "Run coding agents",
        }) as HTMLInputElement
      ).checked
    ).toBe(true);
    expect(screen.getByText("3 on")).toBeTruthy();
    expect(disc.disabled).toBe(true);
  });

  it("shows a stale version error with a reload and validation details", async () => {
    await renderTab();
    vi.mocked(updateAgent).mockRejectedValueOnce(
      new ApiError(409, "stale_version", "stale version", [])
    );
    fireEvent.click(screen.getByRole("switch", { name: "Run coding agents" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(
      await screen.findByText(/This agent changed since you opened it/)
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reload settings" })).toBeTruthy();
  });

  it("shows invalid config details from the server", async () => {
    await renderTab();
    vi.mocked(updateAgent).mockRejectedValueOnce(
      new ApiError(400, "invalid_config", "The config is invalid.", [
        {
          key: "agents.postman-creater.workbench.folders",
          message: "folder does not exist",
        },
      ])
    );
    fireEvent.click(screen.getByRole("switch", { name: "Run coding agents" }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("The config is invalid.");
    expect(alert.textContent).toContain(
      "agents.postman-creater.workbench.folders: folder does not exist"
    );
  });

  it("shows a load error with a retry", async () => {
    vi.mocked(getWorkbenchOptions).mockRejectedValueOnce(new Error("offline"));
    render(<WorkbenchTab name="postman-creater" />);

    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText(/Could not reach the daemon/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await screen.findByRole("switch", { name: "Run coding agents" });
    expect(screen.getByText("3 on")).toBeTruthy();
  });
});

describe("Workbench tab on a phone (screen 9)", () => {
  it("shows the phone header, summaries and the agent drill-down", async () => {
    mockPhone(true);
    const view = await renderTab();
    expect(view.container.querySelector(".wrk-page.is-phone")).toBeTruthy();

    const back = screen.getByRole("link", { name: "Back to agent settings" });
    expect(back.getAttribute("href")).toBe("#/agents/postman-creater");
    expect(screen.getByText("postman-creater")).toBeTruthy();
    expect(screen.getByText("Workbench")).toBeTruthy();
    const save = screen.getByRole("button", { name: "Save" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);

    expect(
      screen.getByText("Start and steer them in the Workbench.")
    ).toBeTruthy();
    expect(screen.getByText("Main · Opus · Accept edits")).toBeTruthy();
    expect(screen.getByText("Main · Default · Workspace, ask")).toBeTruthy();
    expect(screen.getByText("Default · Default · Ask to run")).toBeTruthy();
    expect(screen.getByText("Heavy ones come to you as a card.")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Answers" })).toBeTruthy();
    expect(screen.queryByText("Answers by itself")).toBeNull();
    expect(screen.queryByText("Limits and answers")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Edit Claude Code" }));
    const detail = screen.getByRole("group", {
      name: "Claude Code settings",
    });
    expect(within(detail).getByText("Account")).toBeTruthy();
    expect(within(detail).getByText("Model")).toBeTruthy();
    expect(within(detail).getByText("Permission mode")).toBeTruthy();
    expect(
      within(detail).getByRole("combobox", { name: "Claude Code account" })
        .textContent
    ).toContain("Main");
    expect(
      screen.queryByRole("switch", { name: "Allow Codex" })
    ).toBeNull();

    fireEvent.click(
      screen.getByRole("button", { name: "Back to coding agents" })
    );
    expect(
      screen.getByRole("switch", { name: "Allow Codex" })
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Edit Claude Code" }));
    fireEvent.click(
      screen.getByRole("combobox", { name: "Claude Code model" })
    );
    fireEvent.click(await screen.findByRole("option", { name: "Sonnet" }));
    const saveAfter = screen.getByRole("button", {
      name: "Save",
    }) as HTMLButtonElement;
    expect(saveAfter.disabled).toBe(false);
    fireEvent.click(saveAfter);

    await waitFor(() =>
      expect(vi.mocked(updateAgent).mock.calls[0]?.[1]?.workbench).toEqual({
        enabled: true,
        max_agents: 3,
        answers: "light",
        folders: ["~/coding/project/apikit"],
        agents: [
          {
            id: "claude-code",
            account: "main",
            model: "sonnet",
            permission: "accept-edits",
          },
          { id: "codex", account: "main", model: "", permission: "workspace" },
          {
            id: "omp",
            account: "",
            model: "",
            permission: "ask-to-run",
          },
        ],
      })
    );
  });
});
