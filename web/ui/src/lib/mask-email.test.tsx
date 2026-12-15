import { act, render, renderHook, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { EmailText } from "../views/mask-emails-toggle";
import { maskEmails, setMaskEmails, useEmailText, useMaskEmails } from "./mask-email";

afterEach(() => setMaskEmails(true));

describe("maskEmails", () => {
  it("masks each email and keeps the rest of the text", () => {
    expect(maskEmails("ridho@gmail.com")).toBe("ri•••@g•••.com");
    expect(maskEmails("work · a@x.co.id · plan")).toBe("work · a•••@x•••.id · plan");
    expect(maskEmails("default")).toBe("default");
    expect(maskEmails("")).toBe("");
  });
});

describe("useEmailText", () => {
  it("masks by default and follows the switch in every hook at once", () => {
    localStorage.removeItem("lana.maskEmails");
    const text = renderHook(() => useEmailText());
    const flag = renderHook(() => useMaskEmails());
    expect(flag.result.current).toBe(true);
    expect(text.result.current("me@site.dev")).toBe("me•••@s•••.dev");
    act(() => setMaskEmails(false));
    expect(flag.result.current).toBe(false);
    expect(localStorage.getItem("lana.maskEmails")).toBe("0");
    expect(text.result.current("me@site.dev")).toBe("me@site.dev");
    act(() => setMaskEmails(true));
    expect(localStorage.getItem("lana.maskEmails")).toBeNull();
    expect(text.result.current("me@site.dev")).toBe("me•••@s•••.dev");
  });
});

describe("EmailText", () => {
  it("shows the masked text with the email kept for hover", () => {
    const { container } = render(<EmailText text="me@site.dev" />);
    expect(container.querySelector(".email-mask-hid")?.textContent).toBe("me•••@s•••.dev");
    expect(container.querySelector(".email-mask-real")?.textContent).toBe("me@site.dev");
  });

  it("renders plain text when there is no email or masking is off", () => {
    render(<EmailText text="default" />);
    expect(screen.getByText("default").tagName).not.toBe("SPAN");
    act(() => setMaskEmails(false));
    const { container } = render(<EmailText text="me@site.dev" />);
    expect(container.querySelector(".email-mask")).toBeNull();
    expect(container.textContent).toBe("me@site.dev");
  });
});
