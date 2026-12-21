import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { DaemonInfo, DaemonTurn } from "../api/daemon";
import * as daemonApi from "../api/daemon";
import {
  RestartDaemonDialog,
  useDaemonRestart,
} from "./restart-dialog";

vi.mock("../api/daemon", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/daemon")>();
  return {
    ...actual,
    daemonInfo: vi.fn(),
    restartDaemon: vi.fn(),
    cancelDaemonRestart: vi.fn(),
    waitForDaemonRestart: vi.fn(),
  };
});

const daemon: DaemonInfo = {
  pid: 1234,
  started_at: 1000,
  uptime_ms: 60000,
  addr: "127.0.0.1:18300",
  home: "/home/lana",
  version: "0.1.0",
  go_version: "go1.23",
  os: "linux",
  arch: "amd64",
  restart_supported: true,
  restart: { state: "idle", deadline: null },
  running_turns: [],
  browsers_signed_in: 1,
};

const turns: DaemonTurn[] = [
  { session_id: "s1", title: "Write the report", agent: "lana" },
  { session_id: "s2", title: "Fix the login page", agent: "cody" },
];

function Harness({
  onClose = vi.fn(),
  onRestarted = vi.fn(),
}: {
  onClose?: () => void;
  onRestarted?: () => void;
}) {
  const controller = useDaemonRestart({ onRestarted });
  return <RestartDaemonDialog controller={controller} onClose={onClose} />;
}

async function waitForWaitAndRestart(): Promise<HTMLButtonElement> {
  const button = await screen.findByRole("button", {
    name: "Wait and restart",
  });
  await waitFor(() => {
    expect((button as HTMLButtonElement).disabled).toBe(false);
  });
  return button as HTMLButtonElement;
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(daemonApi.daemonInfo).mockResolvedValue(daemon);
  vi.mocked(daemonApi.restartDaemon).mockResolvedValue({
    restart: "scheduled",
    running_turns: 0,
  });
  vi.mocked(daemonApi.cancelDaemonRestart).mockResolvedValue({
    restart: "cancelled",
  });
  vi.mocked(daemonApi.waitForDaemonRestart).mockResolvedValue(daemon);
});

describe("restart dialog", () => {
  it("keeps a simple confirm when no tasks are running", async () => {
    const onRestarted = vi.fn();
    render(<Harness onRestarted={onRestarted} />);

    expect(
      await screen.findByRole("heading", { name: "Restart Lana?" })
    ).toBeTruthy();
    const restart = screen.getByRole("button", {
      name: "Restart Lana",
    }) as HTMLButtonElement;
    await waitFor(() => {
      expect(restart.disabled).toBe(false);
    });
    expect(screen.getByRole("button", { name: "Cancel" })).toBeTruthy();
    expect(screen.queryByText(/tasks are still running/)).toBeNull();

    fireEvent.click(restart);

    await waitFor(() => {
      expect(daemonApi.restartDaemon).toHaveBeenCalledWith(false);
    });
    await waitFor(() => {
      expect(daemonApi.waitForDaemonRestart).toHaveBeenCalledWith(
        daemon.started_at
      );
    });
    await waitFor(() => {
      expect(onRestarted).toHaveBeenCalledTimes(1);
    });
  });

  it("lists the running tasks and offers wait, force, and cancel", async () => {
    vi.mocked(daemonApi.daemonInfo).mockResolvedValue({
      ...daemon,
      running_turns: turns,
    });
    const onRestarted = vi.fn();
    render(<Harness onRestarted={onRestarted} />);

    expect(
      await screen.findByRole("heading", { name: "Restart Lana?" })
    ).toBeTruthy();
    expect(
      screen.getByText(
        "2 tasks are still running. Lana can wait up to 1 minute for them to finish. Tasks still running after that are stopped."
      )
    ).toBeTruthy();
    expect(screen.getAllByText("Working")).toHaveLength(2);
    expect(screen.getByText("Write the report")).toBeTruthy();
    expect(screen.getByText("Fix the login page")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Restart now" })).toBeTruthy();
    expect(screen.getByText("stops the running tasks")).toBeTruthy();
    await waitForWaitAndRestart();
  });

  it("waits for tasks to finish, marks them Done, and cancels the restart", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      vi.mocked(daemonApi.daemonInfo).mockResolvedValue({
        ...daemon,
        running_turns: turns,
      });
      vi.mocked(daemonApi.restartDaemon).mockResolvedValue({
        restart: "draining",
        running_turns: 2,
        deadline: Date.now() + 60000,
      });
      const onRestarted = vi.fn();
      render(<Harness onRestarted={onRestarted} />);

      const waitButton = await waitForWaitAndRestart();
      fireEvent.click(waitButton);

      expect(
        await screen.findByRole("heading", { name: "Waiting to restart" })
      ).toBeTruthy();
      expect(
        screen.getByText(
          "Lana restarts when these tasks finish, or in 1 minute at most. You can send new messages once Lana is back."
        )
      ).toBeTruthy();
      expect(screen.getAllByText("Working")).toHaveLength(2);
      expect(screen.getByText(/\d+ s left/)).toBeTruthy();
      expect(
        screen.getByRole("button", { name: "Cancel restart" })
      ).toBeTruthy();
      expect(screen.getByRole("button", { name: "Restart now" })).toBeTruthy();

      vi.mocked(daemonApi.daemonInfo).mockResolvedValue({
        ...daemon,
        restart: { state: "draining", deadline: Date.now() + 50000 },
        running_turns: [turns[1]!],
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1500);
      });
      expect(await screen.findByText("Done")).toBeTruthy();
      expect(screen.getAllByText("Working")).toHaveLength(1);

      fireEvent.click(screen.getByRole("button", { name: "Cancel restart" }));
      await waitFor(() => {
        expect(daemonApi.cancelDaemonRestart).toHaveBeenCalledTimes(1);
      });
      expect(
        await screen.findByRole("heading", { name: "Restart Lana?" })
      ).toBeTruthy();
      expect(onRestarted).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("forces the restart from the waiting state with a danger button", async () => {
    vi.mocked(daemonApi.daemonInfo).mockResolvedValue({
      ...daemon,
      running_turns: turns,
    });
    vi.mocked(daemonApi.restartDaemon)
      .mockResolvedValueOnce({
        restart: "draining",
        running_turns: 2,
        deadline: Date.now() + 60000,
      })
      .mockResolvedValueOnce({ restart: "scheduled", running_turns: 0 });
    const onRestarted = vi.fn();
    render(<Harness onRestarted={onRestarted} />);

    const waitButton = await waitForWaitAndRestart();
    fireEvent.click(waitButton);
    expect(
      await screen.findByRole("heading", { name: "Waiting to restart" })
    ).toBeTruthy();
    const restartNow = screen.getByRole("button", { name: "Restart now" });
    expect(restartNow.className).toContain("btn-danger");

    fireEvent.click(restartNow);

    await waitFor(() => {
      expect(daemonApi.restartDaemon).toHaveBeenLastCalledWith(true);
    });
    await waitFor(() => {
      expect(daemonApi.waitForDaemonRestart).toHaveBeenCalledWith(
        daemon.started_at
      );
    });
    await waitFor(() => {
      expect(onRestarted).toHaveBeenCalledTimes(1);
    });
  });

  it("forces the restart from the confirm danger text link", async () => {
    vi.mocked(daemonApi.daemonInfo).mockResolvedValue({
      ...daemon,
      running_turns: [turns[0]!],
    });
    const onRestarted = vi.fn();
    render(<Harness onRestarted={onRestarted} />);

    const link = await screen.findByRole("button", { name: "Restart now" });
    await waitFor(() => {
      expect(
        (screen.getByRole("button", { name: "Wait and restart" }) as HTMLButtonElement)
          .disabled
      ).toBe(false);
    });
    expect(link.className).toContain("restart-danger-link");

    fireEvent.click(link);

    await waitFor(() => {
      expect(daemonApi.restartDaemon).toHaveBeenCalledWith(true);
    });
    await waitFor(() => {
      expect(daemonApi.waitForDaemonRestart).toHaveBeenCalledWith(
        daemon.started_at
      );
    });
    await waitFor(() => {
      expect(onRestarted).toHaveBeenCalledTimes(1);
    });
  });
});
