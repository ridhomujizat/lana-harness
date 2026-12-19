import { describe, expect, it } from "vitest";
import type { SessionEvent } from "../api/sessions";
import {
  currentTurnEvents,
  groupHeaderChip,
  groupStates,
  mentionedMembers,
} from "./group-status";

function ev(
  seq: number,
  kind: string,
  turnId: string,
  payload: Record<string, unknown> = {},
  extra: Partial<SessionEvent> = {}
): SessionEvent {
  return {
    seq,
    kind,
    turn_id: turnId,
    created_at: seq * 1000,
    payload,
    ...extra,
  };
}

function userMessage(seq: number, turnId: string, text: string): SessionEvent {
  return ev(seq, "user/message", turnId, {
    content: [{ type: "text", text }],
  });
}

function agentReply(
  seq: number,
  turnId: string,
  agent: string,
  payload: Record<string, unknown> = {}
): SessionEvent {
  return ev(seq, "assistant/message", turnId, {
    source: "agent",
    source_name: agent,
    content: [{ type: "text", text: "reply" }],
    ...payload,
  });
}

const MEMBERS = ["lana", "karin", "dana"];

describe("groupStates (Spec 94 wave 2)", () => {
  it("marks the live speaker working and queued members waiting", () => {
    const events = [ev(1, "turn/start", "t1"), userMessage(2, "t1", "hello")];
    const states = groupStates(MEMBERS, events, {
      speaker: "dana",
      queue: ["karin"],
      running: true,
    });
    expect(states).toEqual({
      lana: "idle",
      karin: "waiting",
      dana: "working",
    });
  });

  it("marks a normal reply done", () => {
    const states = groupStates(
      MEMBERS,
      [userMessage(1, "t1", "hello"), agentReply(2, "t1", "dana")],
      {}
    );
    expect(states.dana).toBe("done");
    expect(states.karin).toBe("idle");
    expect(states.lana).toBe("idle");
  });

  it("marks a failed reply failed and a passed reply No reply", () => {
    const events = [
      userMessage(1, "t1", "hello"),
      agentReply(2, "t1", "dana", { failed: true }),
      agentReply(3, "t1", "karin", { passed: true }),
    ];
    const states = groupStates(MEMBERS, events, {});
    expect(states.dana).toBe("failed");
    expect(states.karin).toBe("no-reply");
    expect(states.lana).toBe("idle");
  });

  it("marks members with an unanswered question Needs you", () => {
    const events = [
      userMessage(1, "t1", "hello"),
      ev(2, "question/asked", "t1", { request_id: "q1" }, { agent: "karin" }),
    ];
    const states = groupStates(MEMBERS, events, {});
    expect(states.karin).toBe("needs");
    expect(states.dana).toBe("idle");

    const answered = [
      ...events,
      ev(3, "question/answered", "t1", { request_id: "q1" }, { agent: "karin" }),
    ];
    expect(groupStates(MEMBERS, answered, {}).karin).toBe("idle");
  });

  it("honours the explicit live needs list", () => {
    const states = groupStates(MEMBERS, [], { needsYou: ["dana"] });
    expect(states.dana).toBe("needs");
  });

  it("marks members stopped when the turn is cancelled before their part", () => {
    const events = [
      ev(1, "turn/start", "t1"),
      userMessage(2, "t1", "hello"),
      agentReply(3, "t1", "karin", { content: [{ type: "text", text: "done" }] }),
      ev(4, "turn/end", "t1", { reason: "cancelled" }),
    ];
    const states = groupStates(MEMBERS, events, {});
    expect(states.karin).toBe("done");
    expect(states.lana).toBe("stopped");
    expect(states.dana).toBe("stopped");
  });

  it("marks cancelled members outside the owner's @mentions idle", () => {
    const events = [
      ev(1, "turn/start", "t1"),
      userMessage(2, "t1", "only @dana please"),
      ev(3, "turn/end", "t1", { reason: "cancelled" }),
    ];
    const states = groupStates(MEMBERS, events, { cancelled: true });
    expect(states.dana).toBe("stopped");
    expect(states.karin).toBe("idle");
    expect(states.lana).toBe("idle");
  });

  it("uses only the newest owner message turn", () => {
    const events = [
      ev(1, "turn/start", "t1"),
      userMessage(2, "t1", "first"),
      agentReply(3, "t1", "dana"),
      ev(4, "turn/end", "t1", { reason: "end_turn" }),
      ev(5, "turn/start", "t2"),
      userMessage(6, "t2", "second"),
      agentReply(7, "t2", "karin"),
    ];
    expect(currentTurnEvents(events).map((event) => event.seq)).toEqual([
      5, 6, 7,
    ]);
    const states = groupStates(MEMBERS, events, {});
    expect(states.karin).toBe("done");
    expect(states.dana).toBe("idle");
  });

  it("marks everyone idle when nothing ran", () => {
    expect(groupStates(MEMBERS, [], {})).toEqual({
      lana: "idle",
      karin: "idle",
      dana: "idle",
    });
  });
});

describe("groupHeaderChip (Spec 94 wave 2)", () => {
  const label = (name: string) => name.toUpperCase();

  it("shows Working · <agent> while a member works", () => {
    const info = groupHeaderChip(
      MEMBERS,
      { lana: "idle", karin: "working", dana: "waiting" },
      label
    );
    expect(info).toEqual({ tone: "violet", label: "Working · KARIN" });
  });

  it("shows the failed count after working", () => {
    expect(
      groupHeaderChip(
        MEMBERS,
        { lana: "failed", karin: "failed", dana: "done" },
        label
      )
    ).toEqual({ tone: "red", label: "2 failed" });
    expect(
      groupHeaderChip(
        MEMBERS,
        { lana: "idle", karin: "idle", dana: "failed" },
        label
      )
    ).toEqual({ tone: "red", label: "1 failed" });
  });

  it("shows Done when a member replied and none are working or failed", () => {
    expect(groupHeaderChip(MEMBERS, { lana: "needs", karin: "done", dana: "idle" }, label))
      .toEqual({ tone: "violet", label: "Needs you" });
    expect(groupHeaderChip(MEMBERS, { lana: "waiting", karin: "done", dana: "idle" }, label))
      .toBeNull();
    expect(
      groupHeaderChip(
        MEMBERS,
        { lana: "idle", karin: "idle", dana: "done" },
        label
      )
    ).toEqual({ tone: "green", label: "Done" });
    expect(
      groupHeaderChip(
        MEMBERS,
        { lana: "idle", karin: "idle", dana: "idle" },
        label
      )
    ).toBeNull();
  });
});

describe("mentionedMembers", () => {
  it("matches IDs, display labels and prefix slugs in order", () => {
    const text = "@Dana and @karin-policy then @dana";
    const labels = (name: string) =>
      name === "karin" ? "Karin Policy" : name;
    expect(mentionedMembers(text, MEMBERS, labels)).toEqual(["dana", "karin"]);
  });
});
