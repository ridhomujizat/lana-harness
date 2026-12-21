import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PairingDialog } from "./pairing-dialog";

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    getPairing: vi.fn().mockResolvedValue({
      requests: [
        {
          id: "pr_1",
          from_name: "MacBook Pro",
          from_host: "ridhos-macbook-pro.tail3f2a1.ts.net",
          from_login: "nadia@github",
          code: "482913",
          expires_at: new Date(Date.now() + 240_000).toISOString(),
        },
      ],
    }),
    openDevicesStream: vi.fn(() => ({ close: vi.fn() })),
    declinePairing: vi.fn().mockResolvedValue(undefined),
  };
});

describe("PairingDialog", () => {
  it("shows incoming pairing request with formatted 6-digit code", async () => {
    render(<PairingDialog />);
    await waitFor(() => {
      expect(screen.getByText("MacBook Pro wants to link")).toBeTruthy();
    });
    expect(screen.getByTestId("pairing-code").textContent).toBe("482 913");
    expect(screen.getByRole("button", { name: "Don't link" })).toBeTruthy();
  });
});
