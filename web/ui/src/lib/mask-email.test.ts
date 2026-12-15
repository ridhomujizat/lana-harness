import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { maskEmails, setMaskEmails, useEmailText, useMaskEmails } from "./mask-email";

afterEach(() => setMaskEmails(false));

describe("maskEmails", () => {
  it("masks each email and keeps the rest of the text", () => {
    expect(maskEmails("ridho@gmail.com")).toBe("ri•••@g•••.com");
    expect(maskEmails("work · a@x.co.id · plan")).toBe("work · a•••@x•••.id · plan");
    expect(maskEmails("default")).toBe("default");
    expect(maskEmails("")).toBe("");
  });
});

describe("useEmailText", () => {
  it("masks only while masking is on, in every hook at once", () => {
    const text = renderHook(() => useEmailText());
    const flag = renderHook(() => useMaskEmails());
    expect(text.result.current("me@site.dev")).toBe("me@site.dev");
    act(() => setMaskEmails(true));
    expect(flag.result.current).toBe(true);
    expect(text.result.current("me@site.dev")).toBe("me•••@s•••.dev");
    expect(localStorage.getItem("lana.maskEmails")).toBe("1");
    act(() => setMaskEmails(false));
    expect(text.result.current("me@site.dev")).toBe("me@site.dev");
  });
});
