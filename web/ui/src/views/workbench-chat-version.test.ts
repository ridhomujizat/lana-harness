import { describe, expect, it } from "vitest";
import { isUntestedClaude } from "./workbench-chat-version";

describe("isUntestedClaude", () => {
  it("flags only versions newer than the tested one", () => {
    expect(isUntestedClaude("2.1.340", "2.1.339")).toBe(true);
    expect(isUntestedClaude("2.2.0", "2.1.339")).toBe(true);
    expect(isUntestedClaude("3.0.0", "2.1.339")).toBe(true);
    expect(isUntestedClaude("2.1.339", "2.1.339")).toBe(false);
    expect(isUntestedClaude("2.1.330", "2.1.339")).toBe(false);
    expect(isUntestedClaude("", "2.1.339")).toBe(false);
    expect(isUntestedClaude("dev", "2.1.339")).toBe(false);
  });
});
