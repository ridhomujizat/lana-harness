import { describe, expect, it } from "vitest";
import { measuredRoom } from "./task-graph";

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
