import { describe, expect, it } from "vitest";
import type { ChatItem } from "../api/workbench-chat";
import { screenPlanText } from "./workbench-chat";

const write = (id: string, path: string, content: string): ChatItem => ({ id, kind: "tool", name: "Write", status: "done", input: { file_path: path, content } });

describe("screenPlanText", () => {
  it("takes the last plan file written in the current turn", () => {
    const items: ChatItem[] = [
      { id: "u1", kind: "user", text: "make a plan" },
      write("w1", "/Users/x/.claude/plans/a.md", "# Old"),
      write("w2", "/Users/x/.claude/plans/a.md", "# New"),
      { id: "t1", kind: "tool", name: "ToolSearch", status: "done" },
    ];
    expect(screenPlanText(items)).toBe("# New");
  });

  it("ignores plans of earlier turns and other files", () => {
    expect(screenPlanText([write("w1", "/p/.claude/plans/a.md", "# Old"), { id: "u2", kind: "user", text: "next" }])).toBe("");
    expect(screenPlanText([{ id: "u1", kind: "user", text: "go" }, write("w1", "/repo/notes.md", "# Notes")])).toBe("");
  });
});
