import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PairingDialog } from "./pairing-dialog";

vi.mock("../api/devices", async (orig) => {
  const actual = await orig<typeof import("../api/devices")>();
  return {
    ...actual,
    getPairing: vi.fn(),
    declinePairing: vi.fn().mockResolvedValue(undefined),
  };
});

import { getPairing } from "../api/devices";

describe("PairingDialog", () => {
  it("shows incoming Tailscale pairing request with formatted 6-digit code", async () => {
    vi.mocked(getPairing).mockResolvedValueOnce({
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
    });
    render(<PairingDialog />);
    await waitFor(() => {
      expect(screen.getByText("MacBook Pro wants to link")).toBeTruthy();
    });
    expect(screen.getByText("Tailscale")).toBeTruthy();
    expect(screen.getByTestId("pairing-code").textContent).toBe("482 913");
    expect(screen.queryByTestId("pairing-target-fingerprint")).toBeNull();
    expect(screen.getByRole("button", { name: "Don't link" })).toBeTruthy();
  });

  it("shows certificate fingerprint verification for incoming LAN pairing requests", async () => {
    vi.mocked(getPairing).mockResolvedValueOnce({
      requests: [
        {
          id: "pr_2",
          from_name: "Home PC",
          from_host: "",
          from_login: "",
          from_lan: true,
          target_cert_sha256: "aabbccdd11223344aabbccdd11223344",
          code: "123456",
          expires_at: new Date(Date.now() + 240_000).toISOString(),
        },
      ],
    });
    render(<PairingDialog />);
    await waitFor(() => {
      expect(screen.getByText("Home PC wants to link")).toBeTruthy();
    });
    expect(screen.getByText("Local network (LAN)")).toBeTruthy();
    expect(screen.getByTestId("pairing-code").textContent).toBe("123 456");
    expect(screen.getByTestId("pairing-target-fingerprint").textContent).toContain(
      "AABB CCDD 1122 3344"
    );
  });
});
