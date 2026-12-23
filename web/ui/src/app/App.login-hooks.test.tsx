import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach } from "vitest";

vi.mock("../api/auth", async (orig) => {
  const actual = await orig<typeof import("../api/auth")>();
  return {
    ...actual,
    authSession: vi.fn().mockRejectedValue(new Error("unauth")),
    login: vi.fn().mockResolvedValue({ csrf: "csrf-123" }),
  };
});

vi.mock("../api/daemon", async (orig) => {
  const actual = await orig<typeof import("../api/daemon")>();
  return {
    ...actual,
    daemonInfo: vi.fn().mockResolvedValue({ version: "0.6.0-beta.39", os: "darwin" }),
  };
});

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    startDevicesStore: vi.fn(() => () => {}),
    getPairing: vi.fn().mockResolvedValue({ requests: [] }),
    openDevicesStream: vi.fn(() => ({ close: vi.fn() })),
  };
});

vi.mock("../api/setup", async (orig) => {
  const actual = await orig<typeof import("../api/setup")>();
  return {
    ...actual,
    getSetupState: vi.fn().mockResolvedValue({ completed: true }),
  };
});

vi.mock("./shell", () => ({
  dragRegion: () => ({}),
  isMacAppShell: () => false,
  topbarToggle: () => false,
}));

vi.mock("../views/login", () => ({
  LoginLoading: () => <div>Loading…</div>,
  LoginPage: ({ onLoggedIn }: { onLoggedIn: (csrf: string) => void }) => (
    <button onClick={() => onLoggedIn("csrf-123")}>Mock Sign In</button>
  ),
}));

vi.mock("../views/home", () => ({
  HomePage: () => <div data-testid="signed-in-home">Home</div>,
}));

vi.mock("./Sidebar", () => ({
  Sidebar: () => <aside>Sidebar</aside>,
  autoRail: () => false,
  isBarePage: () => false,
  effectiveCollapsed: () => false,
  readCollapsed: () => false,
  saveCollapsed: () => {},
  useNarrow: () => false,
}));

vi.mock("../views/floating-agent", () => ({ FloatingAgent: () => null }));
vi.mock("../views/update-card", () => ({ UpdateCard: () => null }));

import { App } from "./App";

describe("App login hooks regression", () => {
  beforeEach(() => {
    window.location.hash = "#/home";
  });

  it("transitions from loggedOut to loggedIn without React hooks mismatch", async () => {
    render(<App />);
    const btn = await screen.findByRole("button", { name: "Mock Sign In" });
    fireEvent.click(btn);
    await waitFor(() => {
      expect(screen.getByTestId("signed-in-home")).toBeTruthy();
    });
  });
});
