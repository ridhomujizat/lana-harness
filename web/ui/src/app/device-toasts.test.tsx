import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { __setDevicesForTest, connectDevice } from "../api/devices";
import { DeviceToasts } from "./device-toasts";
import { fixtureOfflinePeer, fixtureOnlinePeer } from "../preview/devices-fixtures";

let offlineHandler: ((d: typeof fixtureOfflinePeer) => void) | null = null;

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    connectDevice: vi.fn(),
    subscribeDeviceOffline: (fn: (d: typeof fixtureOfflinePeer) => void) => {
      offlineHandler = fn;
      return () => {
        offlineHandler = null;
      };
    },
  };
});

describe("DeviceToasts", () => {
  beforeEach(() => {
    __setDevicesForTest([]);
    vi.mocked(connectDevice).mockReset();
  });

  it("renders nothing when no laptop went offline", () => {
    render(<DeviceToasts />);
    expect(screen.queryByTestId("device-offline-toast")).toBeNull();
  });

  it("shows one offline toast when a laptop transitions online -> offline", () => {
    render(<DeviceToasts />);
    act(() => {
      offlineHandler?.(fixtureOfflinePeer);
    });
    expect(screen.getByText("NixOS laptop is offline")).toBeTruthy();
    expect(
      screen.getByText("Its agents, terminals and pages are hidden until you reconnect.")
    ).toBeTruthy();
  });

  it("stays until the owner closes it", () => {
    vi.useFakeTimers();
    try {
      render(<DeviceToasts />);
      act(() => offlineHandler?.(fixtureOfflinePeer));
      act(() => {
        vi.advanceTimersByTime(3_600_000);
      });
      fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
      expect(screen.queryByTestId("device-offline-toast")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("reconnects, shows a failure, and says when the laptop is back", async () => {
    vi.mocked(connectDevice).mockRejectedValueOnce(new ApiError(502, "peer_unreachable", "Could not connect to NixOS laptop.", []));
    render(<DeviceToasts />);
    act(() => offlineHandler?.(fixtureOfflinePeer));
    fireEvent.click(screen.getByRole("button", { name: "Reconnect" }));
    expect(await screen.findByText("Could not connect to NixOS laptop.")).toBeTruthy();

    vi.mocked(connectDevice).mockResolvedValueOnce(fixtureOnlinePeer);
    await waitFor(() => expect((screen.getByRole("button", { name: "Reconnect" }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(screen.getByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connectDevice).toHaveBeenCalledTimes(2));
    expect(connectDevice).toHaveBeenLastCalledWith(fixtureOfflinePeer.id);
    act(() => __setDevicesForTest([fixtureOnlinePeer]));
    expect(await screen.findByText("NixOS laptop is back online")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Reconnect" })).toBeNull();
    expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
  });
});
