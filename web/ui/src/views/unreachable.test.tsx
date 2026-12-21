import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { ApiError } from "../api/client";
import { authState } from "../api/auth";
import { LoginPage } from "./login";
import {
  UNREACHABLE_RETRY_MS,
  UnreachableCard,
  isDaemonUnreachable,
} from "./unreachable";

vi.mock("../api/auth", () => ({
  authState: vi.fn(),
  login: vi.fn(),
}));

const mockedAuthState = vi.mocked(authState);

afterEach(() => {
  vi.clearAllMocks();
});

describe("UnreachableCard", () => {
  it("shows the contract copy and the two ways to start Lana", () => {
    render(<UnreachableCard onRetry={vi.fn()} />);

    expect(
      screen.getByRole("heading", { level: 1, name: "Lana isn't answering" })
    ).toBeTruthy();
    expect(
      screen.getByText(
        "This page can't reach Lana on this computer. If you typed a message, copy it before you reload the page."
      )
    ).toBeTruthy();
    expect(screen.getByText("Lana app")).toBeTruthy();
    expect(screen.getByText("Open the Lana app. It starts Lana for you.")).toBeTruthy();
    expect(screen.getByText("Terminal")).toBeTruthy();
    expect(screen.getByText("lana daemon").tagName).toBe("CODE");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.getByText("Checking again in 10 s…")).toBeTruthy();
  });

  it("calls onRetry when Try again is pressed", () => {
    const onRetry = vi.fn();
    render(<UnreachableCard onRetry={onRetry} />);

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("retries automatically every 10 seconds", () => {
    vi.useFakeTimers();
    try {
      const onRetry = vi.fn();
      render(<UnreachableCard onRetry={onRetry} />);

      act(() => {
        vi.advanceTimersByTime(UNREACHABLE_RETRY_MS - 1);
      });
      expect(onRetry).not.toHaveBeenCalled();

      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(onRetry).toHaveBeenCalledTimes(1);

      act(() => {
        vi.advanceTimersByTime(UNREACHABLE_RETRY_MS);
      });
      expect(onRetry).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("isDaemonUnreachable", () => {
  it("recognises network errors only", () => {
    expect(
      isDaemonUnreachable(
        new ApiError(0, "network_error", "Could not reach the daemon.")
      )
    ).toBe(true);
    expect(
      isDaemonUnreachable(new ApiError(401, "invalid_password", "nope"))
    ).toBe(false);
    expect(isDaemonUnreachable(new Error("offline"))).toBe(false);
  });
});

describe("auth shell", () => {
  it("shows the unreachable card on the login page and tries again", async () => {
    mockedAuthState
      .mockRejectedValueOnce(
        new ApiError(0, "network_error", "Could not reach the daemon.")
      )
      .mockResolvedValueOnce({
        password_set: true,
        telegram_reset: false,
        locked_until: null,
      });
    render(<LoginPage onLoggedIn={vi.fn()} />);

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "Lana isn't answering",
      })
    ).toBeTruthy();
    expect(screen.getByText("Checking again in 10 s…")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Log in" })
    ).toBeTruthy();
    expect(mockedAuthState).toHaveBeenCalledTimes(2);
  });
});
