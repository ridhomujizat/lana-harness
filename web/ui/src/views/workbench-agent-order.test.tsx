import { describe, expect, it } from "vitest";
import type { WorkbenchSession } from "../api/workbench";
import { agentTime } from "./workbench";

/* The Workbench Agents list shows the newest agent first: by its last output,
   else by when it was created. */
describe("agentTime", () => {
  const session = (created: string, lastOutput: string) =>
    ({ id: created + lastOutput, created, last_output: lastOutput }) as unknown as WorkbenchSession;

  it("uses the last output, else the creation time", () => {
    expect(agentTime(session("2026-11-27T01:00:00Z", "2026-11-27T03:00:00Z"))).toBe(Date.parse("2026-11-27T03:00:00Z"));
    expect(agentTime(session("2026-11-27T01:00:00Z", ""))).toBe(Date.parse("2026-11-27T01:00:00Z"));
    expect(agentTime(session("", ""))).toBe(0);
  });

  it("sorts the newest first", () => {
    const old = session("2026-11-27T01:00:00Z", "2026-11-27T02:00:00Z");
    const fresh = session("2026-11-27T01:30:00Z", "2026-11-27T05:00:00Z");
    const idle = session("2026-11-27T04:00:00Z", "");
    const order = [old, fresh, idle].sort((a, b) => agentTime(b) - agentTime(a));
    expect(order).toEqual([fresh, idle, old]);
  });
});
