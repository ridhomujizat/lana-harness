import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";

/* Spec 87 (REQ-CDX-006..009): the ChatGPT page, its device sign-in dialog,
   the account order, and the model picker group. The API module is mocked
   with the contract shapes. */
vi.mock("../../api/router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/router")>();
  return {
    ...actual,
    getCodex: vi.fn(),
    createCodexAccount: vi.fn(),
    startCodexSignIn: vi.fn(),
    getCodexSignIn: vi.fn(),
    cancelCodexSignIn: vi.fn(),
    setCodexAccountLabel: vi.fn(),
    refreshCodexUsage: vi.fn(),
    deleteProvider: vi.fn(),
    saveProvider: vi.fn(),
    savePoolOrder: vi.fn(),
    listProviders: vi.fn(),
  };
});

import * as api from "../../api/router";
import type { CodexAccount, CodexStatus, RouterChoice } from "../../api/router";
import { choiceOptions } from "../agent-runtime";
import { accountOptions, mergeAccountChoices, modelAccounts } from "../model-accounts";
import { ProviderDetail } from "./provider-detail";
import { CODEX_BUILTIN_NOTE, CODEX_SIGN_IN_POLL_MS } from "./codex-page";

function codexAccount(overrides: Partial<CodexAccount> & { name: string }): CodexAccount {
  return {
    label: "",
    home: "/Users/x/.lana/codex/" + overrides.name,
    builtin: false,
    signed_in: true,
    email: "",
    plan: "",
    priority: 100,
    disabled: false,
    pool: true,
    windows: [],
    error: "",
    ...overrides,
  };
}

function codexState(overrides: Partial<CodexStatus> = {}): CodexStatus {
  return {
    installed: true,
    accounts: [codexAccount({ name: "codex", builtin: true, home: "/Users/x/.codex", priority: 0 })],
    ...overrides,
  };
}

/* AC-CDX-007: two accounts, each with a plan and its two usage windows. */
const TWO: CodexStatus = codexState({
  accounts: [
    codexAccount({
      name: "codex",
      builtin: true,
      home: "/Users/x/.codex",
      email: "me@example.com",
      plan: "plus",
      priority: 0,
      windows: [
        { label: "5h", used_percent: 42, resets_at: "2099-12-14T10:00:00Z" },
        { label: "Weekly", used_percent: 80, resets_at: "2099-12-20T10:00:00Z" },
      ],
    }),
    codexAccount({
      name: "codex-2",
      label: "Work",
      email: "work@example.com",
      plan: "pro",
      windows: [{ label: "5h", used_percent: 20, resets_at: "2099-12-14T11:00:00Z" }],
    }),
  ],
});

const AUTH_URL = "https://auth.openai.com/codex/device?user_code=ABCD-1234";

function renderPage(): ReturnType<typeof render> {
  const page: ReactElement = <ProviderDetail id="codex" />;
  return render(page);
}

beforeEach(() => {
  vi.mocked(api.listProviders).mockResolvedValue({ version: "v1", restart_required: false, providers: [] });
  vi.mocked(api.savePoolOrder).mockResolvedValue({ version: "v2", restart_required: false, pool: [] });
  vi.mocked(api.saveProvider).mockResolvedValue({ name: "codex-2", version: "v2", restart_required: false });
});

afterEach(() => {
  vi.clearAllMocks();
});

function openRow(row: HTMLElement) {
  const name = (row.getAttribute("aria-label") || "").replace(/^Account /, "");
  const button = within(row).getByRole("button", { name: "Details of " + name });
  if (button.getAttribute("aria-expanded") !== "true") {
    fireEvent.click(button);
  }
}

describe("ChatGPT page", () => {
  it("shows each account with its plan, sign-in state, and the two usage bars", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(TWO);
    renderPage();
    const home = await screen.findByRole("listitem", { name: "Account codex" });
    const work = screen.getByRole("listitem", { name: "Account codex-2" });
    expect(within(home).getByText("Built in")).toBeTruthy();
    expect(within(home).getByText("Plus")).toBeTruthy();
    expect(within(home).getByText("Signed in")).toBeTruthy();
    expect(within(home).getByText("5h")).toBeTruthy();
    expect(within(home).getByText("Weekly")).toBeTruthy();
    expect(within(home).getByText("42%")).toBeTruthy();
    expect(within(home).getByText("80%")).toBeTruthy();
    expect(within(home).getByText(CODEX_BUILTIN_NOTE)).toBeTruthy();
    expect(within(work).getByText("Work")).toBeTruthy();
    expect(within(work).getByText("Pro")).toBeTruthy();
    expect(within(work).getByText("20%")).toBeTruthy();
    const list = screen.getByRole("list", { name: "ChatGPT accounts" });
    expect(within(list).getAllByRole("listitem").map((item) => item.getAttribute("aria-label"))).toEqual([
      "Account codex",
      "Account codex-2",
    ]);
  });

  it("asks to install the Codex CLI when the built-in is not signed in", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(
      codexState({
        installed: false,
        accounts: [codexAccount({ name: "codex", builtin: true, home: "/Users/x/.codex", signed_in: false })],
      })
    );
    renderPage();
    const note = await screen.findByRole("note", { name: "Install the Codex CLI to sign in" });
    expect(note.textContent).toContain("Install the Codex CLI to sign in");
    const row = screen.getByRole("listitem", { name: "Account codex" });
    expect(within(row).getByText("Not signed in")).toBeTruthy();
    expect(within(row).getByText(CODEX_BUILTIN_NOTE)).toBeTruthy();
    expect((within(row).getByRole("button", { name: "Sign in" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("adds an account", async () => {
    vi.mocked(api.getCodex)
      .mockResolvedValueOnce(codexState())
      .mockResolvedValue(
        codexState({
          accounts: [
            codexAccount({ name: "codex", builtin: true, home: "/Users/x/.codex" }),
            codexAccount({ name: "codex-2" }),
          ],
        })
      );
    vi.mocked(api.createCodexAccount).mockResolvedValue(codexAccount({ name: "codex-2" }));
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Add account" }));
    await waitFor(() => expect(vi.mocked(api.createCodexAccount)).toHaveBeenCalled());
    expect(await screen.findByRole("listitem", { name: "Account codex-2" })).toBeTruthy();
    expect(screen.getByText(/Account codex-2 added/)).toBeTruthy();
  });

  it("follows the device sign-in and stops polling once done", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      vi.mocked(api.getCodex).mockResolvedValue(
        codexState({
          accounts: [
            codexAccount({ name: "codex", builtin: true, home: "/Users/x/.codex" }),
            codexAccount({ name: "codex-2", label: "Work", signed_in: false }),
          ],
        })
      );
      vi.mocked(api.startCodexSignIn).mockResolvedValue({
        state: "running",
        url: AUTH_URL,
        code: "ABCD-1234",
        error: "",
      });
      vi.mocked(api.getCodexSignIn).mockResolvedValue({ state: "done", url: "", code: "", error: "" });
      renderPage();
      const row = await screen.findByRole("listitem", { name: "Account codex-2" });
      fireEvent.click(within(row).getByRole("button", { name: "Sign in" }));
      await waitFor(() => expect(vi.mocked(api.startCodexSignIn)).toHaveBeenCalledWith("codex-2"));
      const dialog = await screen.findByRole("dialog");
      const link = within(dialog).getByRole("link", { name: "Open this link" });
      expect(link.getAttribute("href")).toBe(AUTH_URL);
      expect(link.getAttribute("target")).toBe("_blank");
      expect(link.getAttribute("rel")).toBe("noopener noreferrer");
      expect(within(dialog).getByText("ABCD-1234")).toBeTruthy();
      expect(within(dialog).getByRole("button", { name: "Copy code" })).toBeTruthy();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(CODEX_SIGN_IN_POLL_MS);
      });
      expect(vi.mocked(api.getCodexSignIn)).toHaveBeenCalledWith("codex-2");
      await waitFor(() => expect(within(dialog).getByText(/Signed in/)).toBeTruthy());

      const polls = vi.mocked(api.getCodexSignIn).mock.calls.length;
      await act(async () => {
        await vi.advanceTimersByTimeAsync(CODEX_SIGN_IN_POLL_MS * 3);
      });
      expect(vi.mocked(api.getCodexSignIn).mock.calls.length).toBe(polls);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps Remove off the built-in account and offers it on the others", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(TWO);
    renderPage();
    const home = await screen.findByRole("listitem", { name: "Account codex" });
    openRow(home);
    expect(within(home).queryByRole("button", { name: "Remove codex" })).toBeNull();
    const work = screen.getByRole("listitem", { name: "Account codex-2" });
    openRow(work);
    expect(within(work).getByRole("button", { name: "Remove codex-2" })).toBeTruthy();
  });

  it("removes an account with its folder after a confirm", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(TWO);
    vi.mocked(api.deleteProvider).mockResolvedValue({
      name: "codex-2",
      version: "v2",
      restart_required: false,
      folder_removed: true,
    });
    renderPage();
    const work = await screen.findByRole("listitem", { name: "Account codex-2" });
    openRow(work);
    fireEvent.click(within(work).getByRole("button", { name: "Remove codex-2" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() =>
      expect(vi.mocked(api.deleteProvider)).toHaveBeenCalledWith("codex-2", "v1", { removeFolder: true })
    );
    expect(await screen.findByText(/Its folder was deleted/)).toBeTruthy();
  });

  it("renames an account label", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(TWO);
    vi.mocked(api.setCodexAccountLabel).mockResolvedValue({
      name: "codex-2",
      label: "Side",
      version: "v2",
      restart_required: false,
    });
    renderPage();
    const work = await screen.findByRole("listitem", { name: "Account codex-2" });
    fireEvent.click(within(work).getByRole("button", { name: "Rename codex-2" }));
    const input = within(work).getByRole("textbox", { name: "Label of codex-2" });
    fireEvent.change(input, { target: { value: "Side" } });
    fireEvent.click(within(work).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(vi.mocked(api.setCodexAccountLabel)).toHaveBeenCalledWith("codex-2", "Side"));
  });

  it("disables an account through the provider endpoint", async () => {
    vi.mocked(api.getCodex).mockResolvedValue(TWO);
    renderPage();
    const work = await screen.findByRole("listitem", { name: "Account codex-2" });
    openRow(work);
    fireEvent.click(within(work).getByRole("button", { name: "Disable" }));
    await waitFor(() =>
      expect(vi.mocked(api.saveProvider)).toHaveBeenCalledWith("codex-2", {
        kind: "codex",
        disabled: true,
        expected_version: "v1",
      })
    );
  });
});

describe("ChatGPT elsewhere", () => {
  it("groups Codex models under ChatGPT with the OpenAI mark and offers the account select", () => {
    const choices: RouterChoice[] = [
      { value: "coding", label: "coding", group: "Combos" },
      {
        value: "codex/gpt-6.2-sol",
        label: "ChatGPT · GPT-6.2 Sol",
        group: "ChatGPT · codex",
        efforts: ["low", "high", "ultra"],
        default_effort: "high",
      },
      {
        value: "codex-2/gpt-6.2-sol",
        label: "ChatGPT · GPT-6.2 Sol",
        group: "ChatGPT · codex-2",
        efforts: ["low", "high", "ultra"],
      },
      { value: "deepseek/deepseek-flash", label: "DeepSeek Flash", group: "deepseek" },
    ];
    const accounts = [
      codexAccount({ name: "codex", builtin: true, email: "me@example.com" }),
      codexAccount({ name: "codex-2", label: "Work", email: "work@example.com" }),
    ];

    const merged = mergeAccountChoices(choices, "", null, [], accounts);
    expect(merged.map((choice) => [choice.value, choice.group])).toEqual([
      ["coding", "Combos"],
      ["codex/gpt-6.2-sol", "ChatGPT"],
      ["deepseek/deepseek-flash", "deepseek"],
    ]);

    const options = choiceOptions(merged, undefined, undefined, true);
    const option = options.find((entry) => entry.value === "codex/gpt-6.2-sol");
    expect(option?.group).toBe("ChatGPT");
    expect(option?.hint).toBe("3 levels");
    const { container } = render(<>{option?.icon}</>);
    expect(container.querySelector("[data-agent='codex']")).toBeTruthy();

    const family = modelAccounts("codex-2/gpt-6.2-sol", choices, null, [], accounts);
    expect(family).toEqual({ family: "codex", model: "gpt-6.2-sol", accounts: ["codex", "codex-2"] });
    expect(accountOptions(family!, [], [], accounts)).toEqual([
      { value: "codex", label: "me@example.com — codex" },
      { value: "codex-2", label: "Work — work@example.com · codex-2" },
    ]);
    expect(merged.find((choice) => choice.value === "codex/gpt-6.2-sol")?.efforts).toEqual([
      "low",
      "high",
      "ultra",
    ]);
  });
});
