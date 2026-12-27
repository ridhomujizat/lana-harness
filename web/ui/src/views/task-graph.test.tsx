import { describe, expect, it } from "vitest";
import { fitScale, measuredRoom } from "./task-graph";

describe("measuredRoom", () => {
  it("keeps the previous room when the measured width is zero", () => {
    expect(measuredRoom(640, 0)).toBe(640);
    expect(measuredRoom(0, 0)).toBe(0);
  });

  it("uses a positive measured width", () => {
    expect(measuredRoom(640, 720)).toBe(720);
    expect(measuredRoom(0, 480)).toBe(480);
  });
});

describe("fitScale", () => {
  it("keeps every branch of a wide plan inside the panel", () => {
    expect(1400 * fitScale(525, 1400)).toBeLessThanOrEqual(525);
    expect(fitScale(900, 400)).toBe(1);
    expect(fitScale(0, 400)).toBe(1);
  });
});
