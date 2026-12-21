import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { SettingsDevicesPage } from "./settings-devices";
import {
  fixtureDevicesState,
  fixtureOlderPeer,
} from "../preview/devices-fixtures";

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    getDevices: vi.fn(),
    openDevicesStream: vi.fn(() => ({ close: vi.fn() })),
  };
});

import { getDevices } from "../api/devices";

describe("SettingsDevicesPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders this laptop and an online linked laptop with Connection select", async () => {
    vi.mocked(getDevices).mockResolvedValue(fixtureDevicesState);
    render(<SettingsDevicesPage />);

    await waitFor(() => {
      expect(screen.getByText("NixOS laptop")).toBeTruthy();
    });
    expect(screen.getByText("This laptop")).toBeTruthy();
    expect(screen.getByText("Online")).toBeTruthy();
    expect(screen.getByText(/4 agents · 2 spaces/)).toBeTruthy();
    // REQ-MDV-096: never show latency or transport path.
    expect(screen.queryByText(/ms\b/)).toBeNull();
    expect(screen.getByLabelText("Connection for NixOS laptop")).toBeTruthy();
  });

  it("shows Older Lana update banner with NixOS command when missing features", async () => {
    vi.mocked(getDevices).mockResolvedValue({
      ...fixtureDevicesState,
      peers: [fixtureOlderPeer],
    });
    render(<SettingsDevicesPage />);

    await waitFor(() => {
      expect(screen.getByText(/Update Lana on NixOS laptop/)).toBeTruthy();
    });
    expect(
      screen.getByText(/nix flake update lana && sudo nixos-rebuild switch/)
    ).toBeTruthy();
  });
});
