import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ApiError } from "../api/client";
import { authState, claim } from "../api/auth";
import { WelcomePage } from "./welcome";

/* The welcome view shares PasswordField with the login view, so the mock also
   carries the login export that module reads. */
vi.mock("../api/auth", () => ({
  authState: vi.fn(),
  claim: vi.fn(),
  login: vi.fn(),
}));

const mockedAuthState = vi.mocked(authState);
const mockedClaim = vi.mocked(claim);

afterEach(() => {
  vi.clearAllMocks();
});

describe("welcome page", () => {
  it("claims the code with the chosen password and signs in", async () => {
    mockedAuthState.mockResolvedValue({
      password_set: false,
      telegram_reset: false,
      locked_until: null,
    });
    mockedClaim.mockResolvedValue({ csrf: "csrf-value" });
    const onLoggedIn = vi.fn();
    render(<WelcomePage code="sign-in-code" onLoggedIn={onLoggedIn} />);

    fireEvent.change(await screen.findByLabelText("Password"), {
      target: { value: "correcthorse" },
    });
    fireEvent.change(screen.getByLabelText("Type it again"), {
      target: { value: "correcthorse" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create password" }));

    await waitFor(() => {
      expect(mockedClaim).toHaveBeenCalledWith("sign-in-code", "correcthorse");
    });
    expect(onLoggedIn).toHaveBeenCalledWith("csrf-value");
  });

  it("shows the password variant when the link has expired and a password exists", async () => {
    mockedAuthState.mockResolvedValue({
      password_set: true,
      telegram_reset: false,
      locked_until: null,
    });
    render(<WelcomePage onLoggedIn={vi.fn()} />);

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "This link has expired",
      })
    ).toBeTruthy();
    await waitFor(() => {
      expect(mockedAuthState).toHaveBeenCalled();
    });
    expect(
      screen.getByText("You already have a password. Sign in with it.")
    ).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "Sign in with password" })
        .getAttribute("href")
    ).toBe("#/login");
    expect(
      screen.getByRole("link", { name: "Forgot password?" }).getAttribute("href")
    ).toBe("#/forgot");
    const text = document.body.textContent || "";
    expect(text).not.toContain("lana web reset-login");
    expect(text).not.toContain("GET A NEW SETUP LINK");
    expect(text).not.toContain("GET A NEW LINK");
    expect(screen.queryByRole("button", { name: "Create password" })).toBeNull();
    expect(screen.queryByRole("button", { name: /restart/i })).toBeNull();
  });

  it("shows the setup-link variant when the link has expired before a password exists", async () => {
    mockedAuthState.mockResolvedValue({
      password_set: false,
      telegram_reset: false,
      locked_until: null,
    });
    render(<WelcomePage onLoggedIn={vi.fn()} />);

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "This setup link has expired",
      })
    ).toBeTruthy();
    expect(
      screen.getByText(
        "Setup links work once and expire after a short time. Nothing in Lana changed."
      )
    ).toBeTruthy();
    expect(screen.getByText("GET A NEW SETUP LINK")).toBeTruthy();
    expect(screen.getByText("Lana app on this Mac")).toBeTruthy();
    expect(
      screen.getByText(
        "Quit Lana from the menu bar and open it again. It opens a new setup link."
      )
    ).toBeTruthy();
    expect(screen.getByText("Started from Terminal")).toBeTruthy();
    expect(screen.getByText("lana web reset-login").tagName).toBe("CODE");
    expect(screen.queryByText("Sign in with password")).toBeNull();
    expect(screen.queryByRole("button", { name: "Create password" })).toBeNull();
    expect(screen.queryByText(/restart/i)).toBeNull();
  });

  it("falls back to the password variant when auth state cannot be loaded", async () => {
    mockedAuthState.mockRejectedValueOnce(
      new ApiError(500, "internal_error", "Something went wrong.")
    );
    render(<WelcomePage onLoggedIn={vi.fn()} />);

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "This link has expired",
      })
    ).toBeTruthy();
    await waitFor(() => {
      expect(mockedAuthState).toHaveBeenCalled();
    });
    expect(
      screen.getByText("You already have a password. Sign in with it.")
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Sign in with password" }).getAttribute("href")
    ).toBe("#/login");
    expect(document.body.textContent || "").not.toContain("lana web reset-login");
  });

  it("shows the expired screen when the link was already used", async () => {
    mockedAuthState.mockResolvedValue({
      password_set: false,
      telegram_reset: false,
      locked_until: null,
    });
    mockedClaim.mockRejectedValue(
      new ApiError(400, "link_expired", "This link has expired.")
    );
    render(<WelcomePage code="old-code" onLoggedIn={vi.fn()} />);

    fireEvent.change(await screen.findByLabelText("Password"), {
      target: { value: "correcthorse" },
    });
    fireEvent.change(screen.getByLabelText("Type it again"), {
      target: { value: "correcthorse" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create password" }));

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "This setup link has expired",
      })
    ).toBeTruthy();
    expect(screen.getByText("lana web reset-login").tagName).toBe("CODE");
    expect(screen.queryByRole("button", { name: /restart/i })).toBeNull();
  });

  it("shows the unreachable card when Lana does not answer and tries again", async () => {
    mockedAuthState
      .mockRejectedValueOnce(
        new ApiError(0, "network_error", "Could not reach the daemon.")
      )
      .mockResolvedValueOnce({
        password_set: false,
        telegram_reset: false,
        locked_until: null,
      });
    render(<WelcomePage code="sign-in-code" onLoggedIn={vi.fn()} />);

    expect(
      await screen.findByRole("heading", { level: 1, name: "Lana isn't answering" })
    ).toBeTruthy();
    expect(
      screen.getByText(
        "This page can't reach Lana on this computer. If you typed a message, copy it before you reload the page."
      )
    ).toBeTruthy();
    expect(screen.getByText("lana daemon").tagName).toBe("CODE");
    expect(screen.getByText("Checking again in 10 s…")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Create your password" })
    ).toBeTruthy();
    expect(mockedAuthState).toHaveBeenCalledTimes(2);
  });
});
