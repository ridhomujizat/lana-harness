import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, request } from "../api/client";
import type { MemorySyncDevice, MemorySyncProject, MemorySyncStatus } from "../api/memory-sync";
import { noteHref } from "./knowledge-shared";
import { MemorySyncPanel } from "./settings-memory-sync";

vi.mock("../api/client", async (orig) => ({
  ...await orig<typeof import("../api/client")>(),
  request: vi.fn(),
}));

const device = (change: Partial<MemorySyncDevice> = {}): MemorySyncDevice => ({
  id: "d_91be04aa", name: "NixOS laptop", state: "synced", pending: 0,
  last_sync: new Date(Date.now() - 120_000).toISOString(), message: "", ...change,
});

const project = (id: string, change: Partial<MemorySyncProject> = {}): MemorySyncProject => ({
  id, sync: true, held: [], conflicts: [], devices: [device()], ...change,
});

let status: MemorySyncStatus;
let failing: Record<string, Error>;

const calls = (method: string, path = "/v1/memory/sync") =>
  vi.mocked(request).mock.calls.filter((call) => call[0] === method && call[1] === path);

function show(...projects: MemorySyncProject[]) {
  status = {
    enabled: true,
    self: { id: "d_7f3a9c2e", name: "MacBook Pro" },
    devices: [{ id: "d_91be04aa", name: "NixOS laptop", online: true }],
    projects,
  };
  return render(<MemorySyncPanel />);
}

const row = async (id: string) => within(await screen.findByRole("listitem", { name: id }));

function setHidden(hidden: boolean) {
  Object.defineProperty(document, "hidden", { configurable: true, get: () => hidden });
}

beforeEach(() => {
  failing = {};
  vi.mocked(request).mockReset().mockImplementation((async (method: string, path: string, body?: unknown) => {
    const error = failing[method + " " + path];
    if (error) throw error;
    if (method === "PUT") {
      const change = body as { enabled?: boolean; project?: string; sync?: boolean };
      if (change.enabled !== undefined) status = { ...status, enabled: change.enabled };
      status = {
        ...status,
        projects: status.projects.map((item) =>
          item.id === change.project ? { ...item, sync: Boolean(change.sync) } : item),
      };
    }
    return path.endsWith("/now") ? {} : structuredClone(status);
  }) as typeof request);
});

afterEach(() => {
  vi.useRealTimers();
  Reflect.deleteProperty(document, "hidden");
});

describe("shared memory sync status (REQ-MSY-022)", () => {
  it.each([
    ["synced", "Synced", "", "2 min ago"],
    ["pending", "Pending", "2 changes wait to be sent.", "Last sync 2 min ago"],
    ["offline", "Offline", "NixOS laptop cannot be reached.", "Last sync 2 min ago"],
    ["conflict", "Conflict", "Both laptops changed a note.", "Last sync 2 min ago"],
  ] as const)("shows %s as %s", async (state, label, message, last) => {
    show(project("demo", { devices: [device({ state, message })] }));
    const demo = await row("demo");
    expect(demo.getByText(label)).toBeTruthy();
    expect(demo.getByText("NixOS laptop")).toBeTruthy();
    expect(demo.getByText(last)).toBeTruthy();
    if (message) expect(demo.getByText(message)).toBeTruthy();
  });

  it("shows each linked laptop and one that never synced", async () => {
    show(project("demo", {
      devices: [device(), device({ id: "d_2", name: "Home PC", state: "offline", last_sync: undefined })],
    }));
    const demo = await row("demo");
    expect(demo.getByText("Synced")).toBeTruthy();
    expect(demo.getByText("Offline")).toBeTruthy();
    expect(demo.getByText("Never synced")).toBeTruthy();
  });

  it("links conflicts to the note and says why notes are held back", async () => {
    show(project("demo", {
      conflicts: [{ id: "branch-policy", description: "Branch policy" }],
      held: [{ id: "deploy", reason: "credential" }, { id: "a", reason: "invalid" }, { id: "b", reason: "invalid" }],
    }));
    const demo = await row("demo");
    expect(demo.getByRole("link", { name: "Branch policy" }).getAttribute("href")).toBe(noteHref("demo", "branch-policy"));
    expect(demo.getByText("1 note stays on this laptop because it looks like it holds a password or key: deploy")).toBeTruthy();
    expect(demo.getByText("2 notes stay on this laptop because they have no valid header: a, b")).toBeTruthy();
  });

  it("says when there is no shared project", async () => {
    show();
    expect(await screen.findByText(/No shared projects on this laptop yet/)).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>("button", { name: "Sync now" }).disabled).toBe(true);
  });

  it("reports a failure to load", async () => {
    failing["GET /v1/memory/sync"] = new ApiError(500, "internal", "disk full");
    show(project("demo"));
    expect((await screen.findByRole("alert")).textContent).toContain("disk full");
  });
});

describe("shared memory sync switches (REQ-MSY-020, REQ-MSY-021)", () => {
  it("turns one project off and never calls it synced", async () => {
    show(
      project("demo", {
        devices: [device({ pending: 1, message: "1 change waits." }), device({ id: "d_2", pending: 3, message: "3 changes wait." })],
      }),
      project("other"),
    );
    fireEvent.click(await screen.findByRole("checkbox", { name: "Sync demo" }));
    expect(calls("PUT")[0]?.[2]).toEqual({ project: "demo", sync: false });
    const demo = await row("demo");
    expect(await demo.findByText("Not in sync")).toBeTruthy();
    expect(demo.queryByText("Synced")).toBeNull();
    expect(demo.getByText(/3 changes wait\./)).toBeTruthy();
    expect((await row("other")).getByText("Synced")).toBeTruthy();
  });

  it("turns everything off and on again", async () => {
    show(project("demo"));
    const all = await screen.findByRole<HTMLInputElement>("checkbox", { name: "Sync shared memory" });
    fireEvent.click(all);
    expect(calls("PUT")[0]?.[2]).toEqual({ enabled: false });
    expect(await screen.findByText(/so this laptop is not in sync/)).toBeTruthy();
    expect(screen.queryByText("Synced")).toBeNull();
    expect(screen.getByRole<HTMLInputElement>("checkbox", { name: "Sync demo" }).disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>("button", { name: "Sync now" }).disabled).toBe(true);
    fireEvent.click(all);
    expect(calls("PUT")[1]?.[2]).toEqual({ enabled: true });
    expect(await screen.findByText("Synced")).toBeTruthy();
  });

  it("keeps the switch as it was when saving fails", async () => {
    show(project("demo"));
    failing["PUT /v1/memory/sync"] = new ApiError(500, "internal", "disk full");
    fireEvent.click(await screen.findByRole("checkbox", { name: "Sync demo" }));
    expect((await screen.findByRole("alert")).textContent).toContain("disk full");
    expect(screen.getByRole<HTMLInputElement>("checkbox", { name: "Sync demo" }).checked).toBe(true);
  });

  it("syncs now and reads the state again", async () => {
    show(project("demo"));
    await row("demo");
    status.projects[0]!.devices = [device({ state: "pending", message: "Sending." })];
    fireEvent.click(screen.getByRole("button", { name: "Sync now" }));
    expect(await screen.findByText("Pending")).toBeTruthy();
    expect(calls("POST", "/v1/memory/sync/now")).toHaveLength(1);
  });
});

describe("shared memory sync refresh", () => {
  it("polls while the page is visible and stops when hidden or closed", async () => {
    vi.useFakeTimers();
    const view = show(project("demo"));
    const later = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await later(0);
    expect(calls("GET")).toHaveLength(1);
    await later(5000);
    expect(calls("GET")).toHaveLength(2);
    setHidden(true);
    await later(20_000);
    expect(calls("GET")).toHaveLength(2);
    setHidden(false);
    fireEvent(document, new Event("visibilitychange"));
    await later(0);
    expect(calls("GET")).toHaveLength(3);
    view.unmount();
    await later(20_000);
    expect(calls("GET")).toHaveLength(3);
  });

  it("does not let a slow poll undo a switch", async () => {
    show(project("demo"));
    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", { name: "Sync demo" });
    const old = structuredClone(status);
    let finish = () => {};
    vi.mocked(request).mockImplementationOnce((() => new Promise<unknown>((resolve) => { finish = () => resolve(old); })) as typeof request);
    fireEvent(document, new Event("visibilitychange"));
    fireEvent.click(toggle);
    await waitFor(() => expect(toggle.checked).toBe(false));
    await act(async () => finish());
    expect(toggle.checked).toBe(false);
  });
});
