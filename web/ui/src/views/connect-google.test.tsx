import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../api/google", () => ({
  listGoogleAccounts: vi.fn(),
  addGoogleAccount: vi.fn(),
  startGoogleSignIn: vi.fn(),
  setGoogleApproval: vi.fn(),
  removeGoogleAccount: vi.fn(),
}));
vi.mock("../api/calendar", () => ({
  getGoogle: vi.fn(),
  connectGoogle: vi.fn(),
  disconnectGoogle: vi.fn(),
  putGoogle: vi.fn(),
  syncGoogle: vi.fn(),
}));
vi.mock("../api/auth", async (orig) => ({
  ...(await orig<typeof import("../api/auth")>()),
  getAuthSession: vi.fn(),
}));

import { getAuthSession } from "../api/auth";
import * as calendar from "../api/calendar";
import type { GoogleLink } from "../api/calendar";
import * as api from "../api/google";
import type { GoogleAccount } from "../api/google";
import { GoogleAccounts } from "./connect-google";

const product = (id: string, label: string, extra = {}) => ({
  id, label, server: id + "_personal", granted: true, state: "running", tools: 3, ...extra,
});

const account = (extra: Partial<GoogleAccount> = {}): GoogleAccount => ({
  alias: "personal",
  email: "someone@example.com",
  state: "linked",
  approval: "ask",
  signing_in: false,
  products: [product("gmail", "Gmail"), product("drive", "Drive")],
  calendar: true,
  ...extra,
});

const sync = (extra: Partial<GoogleLink> = {}): GoogleLink => ({
  state: "linked",
  alias: "personal",
  account: "someone@example.com",
  calendars: [
    { id: "main", name: "Main", color: "#4285f4", selected: true, writable: true },
    { id: "work", name: "Work", color: "#0b8043", selected: false, writable: true },
    { id: "holidays", name: "Holidays", color: "#0b8043", selected: false, writable: false },
  ],
  target: "main",
  last_sync: Date.now(),
  error: "",
  ...extra,
});
const off = () => sync({ state: "off", alias: "", account: "", calendars: [], target: "", last_sync: 0 });

const show = (...accounts: GoogleAccount[]) =>
  vi.mocked(api.listGoogleAccounts).mockResolvedValue({ accounts });

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  vi.mocked(getAuthSession).mockResolvedValue({ csrf: "c", expires_at: 0 });
  vi.mocked(calendar.getGoogle).mockResolvedValue(off());
});
afterEach(() => vi.useRealTimers());

describe("Connect › Google", () => {
  it("shows the state of each account and product, with the email masked", async () => {
    show(
      account({
        products: [
          product("gmail", "Gmail"),
          product("drive", "Drive", { granted: false, state: "" }),
          product("docs", "Docs", { state: "failed", reason: "connection refused" }),
        ],
      }),
      account({ alias: "second", email: "", state: "needs_reauth", error: "Google ended the sign-in.", products: [] })
    );
    render(<GoogleAccounts />);
    const row = await screen.findByRole("group", { name: "personal" });
    expect(within(row).getByText("Connected")).toBeTruthy();
    expect(within(row).getByText("so•••@e•••.com")).toBeTruthy();
    expect(within(row).getByText("Gmail")).toBeTruthy();
    expect(within(row).getByText("Drive: not allowed")).toBeTruthy();
    expect(within(row).getByText("Docs: not reachable").getAttribute("data-tip")).toBe("connection refused");
    expect(within(screen.getByRole("group", { name: "second" })).getByText("Google ended the sign-in.")).toBeTruthy();
  });

  it("adds an account and offers the Google sign-in link", async () => {
    show();
    render(<GoogleAccounts />);
    await screen.findByText(/No Google account yet/);
    fireEvent.click(screen.getByRole("button", { name: "Add account" }));
    fireEvent.change(screen.getByLabelText("Contents of the JSON file"), { target: { value: '{"installed":{}}' } });
    fireEvent.change(screen.getByLabelText("3. Name the account"), { target: { value: "1x" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByText(/starts with a letter/)).toBeTruthy();
    expect(api.addGoogleAccount).not.toHaveBeenCalled();

    const waiting = account({ state: "new", email: "", signing_in: true, products: [] });
    vi.mocked(api.addGoogleAccount).mockResolvedValue({ accounts: [waiting] });
    vi.mocked(api.startGoogleSignIn).mockResolvedValue({ auth_url: "https://accounts.google.com/o" });
    show(waiting);
    fireEvent.change(screen.getByLabelText("3. Name the account"), { target: { value: "Personal" } });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    const link = await screen.findByRole("link", { name: "Open Google sign-in" });
    expect(link.getAttribute("href")).toBe("https://accounts.google.com/o");
    expect(api.addGoogleAccount).toHaveBeenCalledWith("personal", '{"installed":{}}');
    expect(api.startGoogleSignIn).toHaveBeenCalledWith("personal");
  });

  it("follows a sign-in until it is done, then stops asking", async () => {
    vi.useFakeTimers();
    show(account({ state: "new", signing_in: true, products: [] }));
    render(<GoogleAccounts />);
    await act(() => vi.advanceTimersByTimeAsync(10));
    expect(screen.getByText("Waiting for Google")).toBeTruthy();
    show(account());
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(screen.getByText("Connected")).toBeTruthy();
    const calls = vi.mocked(api.listGoogleAccounts).mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10000));
    expect(vi.mocked(api.listGoogleAccounts).mock.calls.length).toBe(calls);
  });

  it("warns before it approves automatically, and goes back without a question", async () => {
    show(account());
    vi.mocked(api.setGoogleApproval).mockResolvedValue({ accounts: [account({ approval: "auto" })] });
    render(<GoogleAccounts />);
    const select = await screen.findByLabelText("Sending and sharing with personal");
    const choose = (name: string) => {
      fireEvent.click(select);
      fireEvent.click(screen.getByRole("option", { name }));
    };
    choose("Approve automatically");
    expect(api.setGoogleApproval).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Approve automatically" }));
    await waitFor(() => expect(select.textContent).toContain("Approve automatically"));
    choose("Ask me");
    await waitFor(() => expect(api.setGoogleApproval).toHaveBeenLastCalledWith("personal", "ask"));
  });

  it("says so when Google did not confirm the removal", async () => {
    show(account());
    vi.mocked(api.removeGoogleAccount).mockResolvedValue({ revoked: false });
    render(<GoogleAccounts />);
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    show();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove" }));
    expect(await screen.findByText(/did not confirm/)).toBeTruthy();
    expect(api.removeGoogleAccount).toHaveBeenCalledWith("personal");
  });

  it("only shows the accounts in a remote browser", async () => {
    vi.mocked(getAuthSession).mockResolvedValue({ csrf: "c", expires_at: 0, remote: true });
    show(account());
    render(<GoogleAccounts />);
    await screen.findByText(/Open Lana on the laptop/);
    for (const name of ["Add account", "Sign in again", "Remove"]) {
      expect((screen.getByRole("button", { name }) as HTMLButtonElement).disabled).toBe(true);
    }
  });

  it("syncs the calendar with the same sign-in", async () => {
    show(account());
    render(<GoogleAccounts />);
    const toggle = await screen.findByRole("checkbox", { name: "Sync personal with Lana Calendar" });
    expect((toggle as HTMLInputElement).checked).toBe(false);
    vi.mocked(calendar.connectGoogle).mockResolvedValue(sync());
    vi.mocked(calendar.getGoogle).mockResolvedValue(sync());
    fireEvent.click(toggle);
    const work = await screen.findByLabelText("Show Work");
    expect(calendar.connectGoogle).toHaveBeenCalledWith("personal");
    expect((screen.getByLabelText("Show Main") as HTMLInputElement).disabled).toBe(true); // new events go there

    fireEvent.click(work);
    await waitFor(() => expect(calendar.putGoogle).toHaveBeenCalledTimes(1));
    expect(vi.mocked(calendar.putGoogle).mock.calls[0]).toEqual([
      [
        { id: "main", selected: true },
        { id: "work", selected: true },
        { id: "holidays", selected: false },
      ],
      "main",
    ]);
    await waitFor(() => expect((toggle as HTMLInputElement).disabled).toBe(false));
    expect((screen.getByLabelText("New events go to Holidays") as HTMLInputElement).disabled).toBe(true); // read only
    // A new target is shown too.
    fireEvent.click(screen.getByLabelText("New events go to Work"));
    await waitFor(() => expect(calendar.putGoogle).toHaveBeenCalledTimes(2));
    const [chosen, target] = vi.mocked(calendar.putGoogle).mock.calls[1]!;
    expect(target).toBe("work");
    expect(chosen.find((c) => c.id === "work")?.selected).toBe(true);
    await waitFor(() => expect((toggle as HTMLInputElement).disabled).toBe(false));
    fireEvent.click(toggle);
    await waitFor(() => expect(calendar.disconnectGoogle).toHaveBeenCalled());
    expect(api.removeGoogleAccount).not.toHaveBeenCalled();
  });

  it("asks before it moves the sync to another account", async () => {
    show(account(), account({ alias: "second", email: "b@example.com" }));
    vi.mocked(calendar.getGoogle).mockResolvedValue(sync());
    render(<GoogleAccounts />);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Sync second with Lana Calendar" }));
    expect(calendar.connectGoogle).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Use second" }));
    await waitFor(() => expect(calendar.connectGoogle).toHaveBeenCalledWith("second"));
  });

  it("asks for a new sign-in when the calendar is not allowed", async () => {
    show(account({ calendar: false }));
    render(<GoogleAccounts />);
    const toggle = await screen.findByRole("checkbox", { name: "Sync personal with Lana Calendar" });
    expect((toggle as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByText(/sign in again and allow Google Calendar/)).toBeTruthy();
  });
});
