import { describe, expect, it } from "vitest";
import { dayRangeLabel, parseDay, validDayRange } from "./usage-range";

describe("range picker dates (REQ-USG-017)", () => {
  it("parses only real days", () => {
    expect(parseDay("2026-12-09")?.getDate()).toBe(9);
    expect(parseDay("2026-02-30")).toBeNull();
    expect(parseDay("2026-1-1")).toBeNull();
  });

  it("accepts ordered ranges of at most 400 days", () => {
    expect(validDayRange("2026-12-01", "2026-12-09")).toBe(true);
    expect(validDayRange("2026-12-09", "2026-12-09")).toBe(true);
    expect(validDayRange("2026-12-09", "2026-12-01")).toBe(false);
    expect(validDayRange("2026-01-01", "2027-02-04")).toBe(true);
    expect(validDayRange("2026-01-01", "2027-02-05")).toBe(false);
  });

  it("labels a range compactly", () => {
    expect(dayRangeLabel({ from: "2026-12-09", to: "2026-12-09" })).toBe("9 Dec 2026");
    expect(dayRangeLabel({ from: "2026-12-01", to: "2026-12-09" })).toBe("1 – 9 Dec 2026");
    expect(dayRangeLabel({ from: "2026-11-28", to: "2026-12-09" })).toBe("28 Nov – 9 Dec 2026");
    expect(dayRangeLabel({ from: "2025-12-28", to: "2026-01-03" })).toBe("28 Dec 2025 – 3 Jan 2026");
  });
});
