import { describe, expect, it } from "vitest";
import { detailText } from "./ui";

describe("detailText", () => {
  it("formats a pid as a process ID", () => {
    expect(detailText({ pid: 899 })).toBe("Process ID: 899.");
  });

  it("keeps the file and message format", () => {
    expect(detailText({ file: "a.go", message: "bad" })).toBe("a.go: bad");
  });
});
