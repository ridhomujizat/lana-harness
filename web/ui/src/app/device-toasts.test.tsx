import { render, screen, act } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { DeviceToasts } from "./device-toasts";
import { fixtureOfflinePeer } from "../preview/devices-fixtures";

let offlineHandler: ((d: typeof fixtureOfflinePeer) => void) | null = null;

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    subscribeDeviceOffline: (fn: (d: typeof fixtureOfflinePeer) => void) => {
      offlineHandler = fn;
      return () => {
        offlineHandler = null;
      };
    },
  };
});

describe("DeviceToasts", () => {
  it("renders nothing when no laptop went offline", () => {
    const { container } = render(<DeviceToasts />);
    expect(container.firstChild).toBeNull();
  });

  it("shows one offline toast when a laptop transitions online -> offline", () => {
    render(<DeviceToasts />);
    act(() => {
      offlineHandler?.(fixtureOfflinePeer);
    });
    expect(screen.getByText("NixOS laptop is offline")).toBeTruthy();
    expect(
      screen.getByText("Its agents, terminals and pages are hidden until it is back.")
    ).toBeTruthy();
  });
});
