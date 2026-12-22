import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import {
  __setDevicesForTest,
  resetDevicesStore,
  startDevicesStore,
  type Device,
} from "../api/devices";
import type { WorkbenchSession } from "../api/workbench";
import type { RoomRow } from "../api/rooms";
import { WorkbenchPanel, type RemoteWorkbenchDevice } from "./workbench-panel";
import { NewTerminalLauncher, resetLauncherCache } from "./workbench-launcher";
import { ChatList, ChatRoom } from "./floating-agent-panel";
import type { WbLayout } from "./workbench-model";

vi.mock("../api/router", async (orig) => {
  const actual = await orig<typeof import("../api/router")>();
  return {
    ...actual,
    getClaudeAgent: vi.fn().mockResolvedValue({ accounts: [] }),
    getAntigravity: vi.fn().mockResolvedValue({ installed: false, accounts: [] }),
  };
});

vi.mock("../api/workbench", async (orig) => {
  const actual = await orig<typeof import("../api/workbench")>();
  return {
    ...actual,
    getCodex: vi.fn().mockResolvedValue({ installed: false, accounts: [] }),
    getNewSpaceSettings: vi.fn().mockResolvedValue({
      start: "agent",
      agent: "last",
      account: "auto",
      last_program: "claude",
      last_accounts: {},
    }),
    setNewSpaceSettings: vi.fn().mockResolvedValue({}),
    getRecentFolders: vi.fn().mockResolvedValue({ folders: [] }),
    listWorkbenchFolders: vi.fn().mockResolvedValue({
      path: "/home/dev",
      display: "~",
      parent: "",
      entries: [],
    }),
  };
});

function makeSession(overrides: Partial<WorkbenchSession> = {}): WorkbenchSession {
  return {
    id: "s1",
    title: "Claude Code",
    command: ["claude"],
    dir: "/code/lana-harness",
    pid: 100,
    created: "2026-12-22T01:00:00Z",
    cols: 120,
    rows: 40,
    program: "claude",
    cwd: "/code/lana-harness",
    state: "working",
    exit_code: 0,
    needs_you: false,
    last_output: "2026-12-22T01:05:00Z",
    attached: 1,
    agent: "claude",
    agent_state: "working",
    ...overrides,
  };
}

function makeLayout(spaces: Array<{ id: string; name: string; dir: string; sessionIds: string[] }>): WbLayout {
  return {
    version: 1,
    activeSpace: spaces[0]?.id,
    spaces: spaces.map((sp, i) => ({
      id: sp.id,
      name: sp.name,
      auto: false,
      dir: sp.dir,
      color: ["#3E9C8F", "#5B7BE0", "#D9824B"][i % 3]!,
      tabs: sp.sessionIds.map((sid) => ({
        id: "t_" + sid,
        root: { type: "pane" as const, session: sid },
        focus: sid,
      })),
      activeTab: sp.sessionIds[0] ? "t_" + sp.sessionIds[0] : undefined,
    })),
  };
}

function makeOnlinePeer(overrides: Partial<Device> = {}): Device {
  return {
    id: "d_nixos001",
    name: "NixOS",
    host: "nixos.tail.ts.net",
    linked_at: "2026-12-21T10:00:00Z",
    connected: true,
    status: "online",
    features: ["workbench", "chats", "tools", "knowledge", "router_copy"],
    missing: [],
    connection: "tailscale",
    ...overrides,
  };
}

function makeRoom(overrides: Partial<RoomRow> = {}): RoomRow {
  return {
    name: "dana",
    kind: "agent",
    title: "Assistant",
    color: "success",
    members: [],
    lead: "",
    presence: { state: "online", label: "Online", since: 0, session_id: "" },
    last_message: null,
    unread: 0,
    turns_7d: 0,
    last_active_at: 1000,
    ...overrides,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  resetLauncherCache();
  __setDevicesForTest([]);
});

afterEach(() => {
  resetDevicesStore();
  __setDevicesForTest([]);
});

describe("Section 13: relative local/remote device identity", () => {
  it("AC1 & AC2: local device has zero device labels while remote devices appear under their own group headings without repeating LaptopChip on rows", () => {
    const localSessions = {
      s_local_1: makeSession({ id: "s_local_1", agent: "claude", agent_state: "blocked", needs_you: true }),
      s_local_2: makeSession({ id: "s_local_2", program: "codex", agent: "codex", agent_state: "working", title: "Codex" }),
      s_local_3: makeSession({ id: "s_local_3", dir: "/code/frontend", cwd: "/code/frontend" }),
    };
    const localLayout = makeLayout([
      { id: "sp_main", name: "lana-harness", dir: "/code/lana-harness", sessionIds: ["s_local_1", "s_local_2"] },
      { id: "sp_fe", name: "frontend", dir: "/code/frontend", sessionIds: ["s_local_3"] },
    ]);

    const nixosRemote: RemoteWorkbenchDevice = {
      deviceId: "d_nixos001",
      deviceName: "NixOS",
      layout: makeLayout([
        { id: "sp_infra", name: "infrastructure", dir: "/srv/infra", sessionIds: ["r1", "r2"] },
        { id: "sp_personal", name: "personal-project", dir: "/home/dev/personal", sessionIds: ["r3"] },
      ]),
      sessions: {
        r1: makeSession({ id: "r1", dir: "/srv/infra", cwd: "/srv/infra" }),
        r2: makeSession({ id: "r2", dir: "/srv/infra", cwd: "/srv/infra" }),
        r3: makeSession({ id: "r3", dir: "/home/dev/personal", cwd: "/home/dev/personal" }),
      },
    };
    const studioRemote: RemoteWorkbenchDevice = {
      deviceId: "d_studio01",
      deviceName: "Mac Studio",
      layout: makeLayout([
        { id: "sp_be", name: "backend", dir: "/code/backend", sessionIds: ["r4"] },
      ]),
      sessions: {
        r4: makeSession({ id: "r4", dir: "/code/backend", cwd: "/code/backend" }),
      },
    };

    const { container, rerender } = render(
      <WorkbenchPanel
        layout={localLayout}
        sessions={localSessions}
        focusSession="s_local_1"
        attached={1}
        remoteDevices={[nixosRemote, studioRemote]}
        onSelectSpace={vi.fn()}
        onSelectRemoteSpace={vi.fn()}
        onOpenRemoteSession={vi.fn()}
        onNewSpace={vi.fn()}
        onMenu={vi.fn()}
        onRenameSpace={vi.fn()}
        onOpenSession={vi.fn()}
        soundOn={false}
        onToggleSound={vi.fn()}
      />
    );

    // Local device must NEVER be labeled with MacBook, macOS, This Mac, This device, or Local.
    expect(screen.queryByText(/This Mac|This device|\bLocal\b|macOS|MacBook/i)).toBeNull();
    expect(screen.getByText("Other spaces")).toBeTruthy();
    expect(screen.getByText("frontend")).toBeTruthy();

    // Remote devices appear as separate group sections below Other spaces.
    // With several laptops each group starts folded to one line.
    const nixSection = screen.getByRole("region", { name: "NixOS" });
    expect(within(nixSection).queryByText("infrastructure")).toBeNull();
    fireEvent.click(within(nixSection).getByRole("button", { name: /^NixOS/ }));
    expect(within(nixSection).getByText("infrastructure")).toBeTruthy();
    expect(within(nixSection).getByText("personal-project")).toBeTruthy();
    // Avoid redundant LaptopChip on individual rows inside the remote group.
    expect(nixSection.querySelectorAll(".mdv-laptop-chip")).toHaveLength(0);

    const studioSection = screen.getByRole("region", { name: "Mac Studio" });
    fireEvent.click(within(studioSection).getByRole("button", { name: /^Mac Studio/ }));
    expect(within(studioSection).getByText("backend")).toBeTruthy();
    expect(studioSection.querySelectorAll(".mdv-laptop-chip")).toHaveLength(0);

    // No LaptopChip appears anywhere while viewing a local space.
    expect(container.querySelectorAll(".mdv-laptop-chip")).toHaveLength(0);

    // AC4: Remote disconnect restores single-device UI completely.
    rerender(
      <WorkbenchPanel
        layout={localLayout}
        sessions={localSessions}
        focusSession="s_local_1"
        attached={1}
        remoteDevices={[]}
        onSelectSpace={vi.fn()}
        onSelectRemoteSpace={vi.fn()}
        onOpenRemoteSession={vi.fn()}
        onNewSpace={vi.fn()}
        onMenu={vi.fn()}
        onRenameSpace={vi.fn()}
        onOpenSession={vi.fn()}
        soundOn={false}
        onToggleSound={vi.fn()}
      />
    );
    expect(screen.queryByRole("region", { name: "NixOS" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Mac Studio" })).toBeNull();
    expect(screen.getByText("Other spaces")).toBeTruthy();
  });

  it("AC2 symmetric perspective: when NixOS is local, NixOS is unlabeled and MacBook is labeled", () => {
    const localSessions = {
      s_nix: makeSession({ id: "s_nix", program: "codex", agent: "codex", dir: "/srv/infrastructure", cwd: "/srv/infrastructure" }),
    };
    const localLayout = makeLayout([
      { id: "sp_infra", name: "infrastructure", dir: "/srv/infrastructure", sessionIds: ["s_nix"] },
    ]);
    const macbookRemote: RemoteWorkbenchDevice = {
      deviceId: "d_mac00001",
      deviceName: "MacBook",
      layout: makeLayout([
        { id: "sp_lana", name: "lana-harness", dir: "/code/lana-harness", sessionIds: ["m1"] },
      ]),
      sessions: {
        m1: makeSession({ id: "m1", dir: "/code/lana-harness", cwd: "/code/lana-harness" }),
      },
    };

    render(
      <WorkbenchPanel
        layout={localLayout}
        sessions={localSessions}
        focusSession="s_nix"
        attached={1}
        remoteDevices={[macbookRemote]}
        onSelectSpace={vi.fn()}
        onSelectRemoteSpace={vi.fn()}
        onOpenRemoteSession={vi.fn()}
        onNewSpace={vi.fn()}
        onMenu={vi.fn()}
        onRenameSpace={vi.fn()}
        onOpenSession={vi.fn()}
        soundOn={false}
        onToggleSound={vi.fn()}
      />
    );

    expect(screen.queryByText(/NixOS|This device|This laptop|\bLocal\b/i)).toBeNull();
    const macSection = screen.getByRole("region", { name: "MacBook" });
    expect(within(macSection).getByText("lana-harness")).toBeTruthy();
  });

  it("AC5: distinguishes identical space and agent names across local and remote in All spaces and space switcher", () => {
    const localSessions = {
      s_local: makeSession({ id: "s_local", title: "API work", dir: "/code/backend", cwd: "/code/backend" }),
    };
    const localLayout = makeLayout([
      { id: "sp_be", name: "backend", dir: "/code/backend", sessionIds: ["s_local"] },
    ]);
    const remote: RemoteWorkbenchDevice = {
      deviceId: "d_remote1",
      deviceName: "NixOS",
      layout: makeLayout([
        { id: "sp_be", name: "backend", dir: "/code/backend", sessionIds: ["s_remote"] },
      ]),
      sessions: {
        s_remote: makeSession({ id: "s_remote", title: "API work", dir: "/code/backend", cwd: "/code/backend" }),
      },
    };

    window.localStorage.setItem("lana.workbench.panelScope", "all");
    window.localStorage.setItem("lana.workbench.panelGrouping", "status");

    const { container } = render(
      <WorkbenchPanel
        layout={localLayout}
        sessions={localSessions}
        focusSession="s_local"
        attached={1}
        remoteDevices={[remote]}
        onSelectSpace={vi.fn()}
        onSelectRemoteSpace={vi.fn()}
        onOpenRemoteSession={vi.fn()}
        onNewSpace={vi.fn()}
        onMenu={vi.fn()}
        onRenameSpace={vi.fn()}
        onOpenSession={vi.fn()}
        soundOn={false}
        onToggleSound={vi.fn()}
      />
    );

    // Both local and remote sessions named "API work" appear under Running;
    // ONLY the remote one carries the LaptopChip.
    expect(screen.getAllByText("API work")).toHaveLength(2);
    const chips = container.querySelectorAll(".mdv-laptop-chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]?.textContent).toContain("NixOS");
  });

  it("Launcher ⌘T: hides picker offline, shows minimal icon for local, 'on <name>' for remote, and 'This device' only inside dropdown", async () => {
    const layout = makeLayout([
      { id: "sp1", name: "lana-harness", dir: "/code/lana-harness", sessionIds: ["s1"] },
    ]);
    const sessions = { s1: makeSession({ id: "s1" }) };
    const onLaunch = vi.fn();

    // 1. No remote online -> device picker hidden completely.
    const { rerender } = render(
      <NewTerminalLauncher
        open
        onClose={vi.fn()}
        defaultDir="/code/lana-harness"
        folders={[{ path: "/code/lana-harness", label: "lana-harness" }]}
        sessions={sessions}
        layout={layout}
        onLaunch={onLaunch}
        onJump={vi.fn()}
        onNewWorktree={vi.fn()}
        onAllWorktrees={vi.fn()}
      />
    );
    expect(screen.queryByRole("button", { name: /Target device/i })).toBeNull();
    expect(screen.queryByText(/This device|This Mac/i)).toBeNull();

    // 2. Remote online -> minimal icon button when local target is selected; NO local badge text.
    act(() => {
      __setDevicesForTest([makeOnlinePeer({ id: "d_nix", name: "NixOS" })]);
    });
    rerender(
      <NewTerminalLauncher
        open
        onClose={vi.fn()}
        defaultDir="/code/lana-harness"
        folders={[{ path: "/code/lana-harness", label: "lana-harness" }]}
        sessions={sessions}
        layout={layout}
        onLaunch={onLaunch}
        onJump={vi.fn()}
        onNewWorktree={vi.fn()}
        onAllWorktrees={vi.fn()}
      />
    );

    const pickerBtn = screen.getByRole("button", { name: "Target device" });
    expect(pickerBtn.textContent?.trim()).toBe("");
    expect(screen.queryByText("This device")).toBeNull();
    expect(screen.queryByText(/on NixOS/)).toBeNull();

    // 3. Open dropdown -> "This device" allowed ONLY inside dropdown, plus remote peer.
    fireEvent.click(pickerBtn);
    expect(screen.getByRole("menuitem", { name: "This device" })).toBeTruthy();
    const nixOption = screen.getByRole("menuitem", { name: "NixOS" });
    fireEvent.click(nixOption);

    // 4. Remote target selected -> chip shows "on NixOS".
    expect(screen.getByRole("button", { name: "Target device: on NixOS" })).toBeTruthy();
    expect(screen.getByText("on NixOS")).toBeTruthy();

    // 5. Launching passes device ID (not name!).
    fireEvent.click(screen.getByText("Claude Code"));
    expect(onLaunch).toHaveBeenCalledWith(
      expect.objectContaining({ program: "claude", device: "d_nix" })
    );
  });

  it("Floating Agent shows LaptopChip for remote rooms only, never for local rooms", () => {
    const localDana = makeRoom({ name: "dana", title: "Local Ops" });
    const remoteDana = makeRoom({
      name: "dana",
      title: "Remote Ops",
      device: "d_nix",
      deviceName: "NixOS",
    });
    const colors = { dana: "success", "d_nix~dana": "success" };

    const { container } = render(
      <ChatList
        rows={[localDana, remoteDana]}
        colors={colors}
        current="dana"
        onClose={vi.fn()}
      />
    );
    const chips = container.querySelectorAll(".mdv-laptop-chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]?.textContent).toContain("NixOS");
    expect(screen.queryByText(/This Mac|This device|Local laptop/i)).toBeNull();

    const { container: roomContainer } = render(
      <ChatRoom
        row={remoteDana}
        rows={[localDana, remoteDana]}
        colors={colors}
        onClose={vi.fn()}
      />
    );
    expect(roomContainer.querySelector(".fa-head .mdv-laptop-chip")?.textContent).toContain("NixOS");
  });

  it("updates remote device name live when device/status carries a new name", async () => {
    const originalES = globalThis.EventSource;
    type Listener = (ev: MessageEvent) => void;
    const emitters: Array<(type: string, data: unknown) => void> = [];
    class MockES {
      onopen: (() => void) | null = null;
      onerror: (() => void) | null = null;
      private ls = new Map<string, Set<Listener>>();
      constructor() {
        const listeners = this.ls;
        emitters.push((type: string, data: unknown) => {
          for (const fn of listeners.get(type) ?? []) {
            fn({ data: JSON.stringify(data) } as MessageEvent);
          }
        });
      }
      addEventListener(type: string, fn: Listener) {
        if (!this.ls.has(type)) this.ls.set(type, new Set());
        this.ls.get(type)!.add(fn);
      }
      close() {}
    }
    globalThis.EventSource = MockES as unknown as typeof EventSource;
    const origFetch = globalThis.fetch;
    const payload = JSON.stringify({
      self: { id: "d_self", name: "MacBook", host: "mac.ts.net", version: "0.6.0" },
      settings: { use_linked: true, allow_inbound: true },
      tailscale: { running: true, login: "owner@example.com", serving: true },
      peers: [makeOnlinePeer({ id: "d_nix", name: "NixOS" })],
    });
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      headers: new Headers({ "content-type": "application/json" }),
      text: async () => payload,
      json: async () => JSON.parse(payload),
    }) as unknown as typeof fetch;

    const stop = startDevicesStore();
    try {
      const layout = makeLayout([
        { id: "sp1", name: "lana-harness", dir: "/code/lana-harness", sessionIds: ["s1"] },
      ]);
      render(
        <NewTerminalLauncher
          open
          onClose={vi.fn()}
          defaultDir="/code/lana-harness"
          folders={[{ path: "/code/lana-harness", label: "lana-harness" }]}
          sessions={{ s1: makeSession({ id: "s1" }) }}
          layout={layout}
          defaultDevice="d_nix"
          onLaunch={vi.fn()}
          onJump={vi.fn()}
          onNewWorktree={vi.fn()}
          onAllWorktrees={vi.fn()}
        />
      );

      await waitFor(() => {
        expect(screen.getByText("on NixOS")).toBeTruthy();
      });

      act(() => {
        for (const emit of emitters) {
          emit("device/status", {
            id: "d_nix",
            name: "Workstation",
            connected: true,
            status: "online",
            features: ["workbench", "chats"],
          });
        }
      });

      await waitFor(() => {
        expect(screen.getByText("on Workstation")).toBeTruthy();
      });
    } finally {
      stop();
      globalThis.EventSource = originalES;
      globalThis.fetch = origFetch;
    }
  });
});
