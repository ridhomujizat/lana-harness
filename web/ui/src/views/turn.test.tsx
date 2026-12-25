import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

/* view=chat: StepRow reads the full event back with getEvent. */
vi.mock("../api/sessions", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/sessions")>();
  return { ...actual, getEvent: vi.fn() };
});

import {
  buildTurns,
  friendlyTurnError,
  ReplyChip,
  segmentProcess,
  TurnBlock,
  UserBubble,
  thoughtTail,
  turnEndCard,
  turnSummary,
} from "./turn";
import { getEvent } from "../api/sessions";
import { resetAvatarStore, setAgentAvatar } from "../lib/avatar-store";
import { sampleAvatar } from "../test/pixel-sample";
import type { ReplyTarget, TurnGroup, TurnStep } from "./turn";
import type { SessionEvent, EventPayload } from "../api/sessions";

function event(
  seq: number,
  kind: string,
  turnId: string,
  payload: EventPayload,
  createdAt = seq
): SessionEvent {
  return {
    seq,
    kind,
    turn_id: turnId,
    created_at: createdAt,
    payload,
  };
}

describe("buildTurns", () => {
  it("builds user bubbles and one turn with an activity group", () => {
    const items = buildTurns(
      [
        event(1, "user/message", "t1", {
          content: [{ type: "text", text: "hello" }],
        }),
        event(2, "assistant/message", "t1", {
          content: [{ type: "text", text: "working" }],
        }),
        event(3, "tool/call", "t1", {
          call_id: "c1",
          name: "read_file",
          input: { path: "a.txt" },
        }),
        event(4, "tool/result", "t1", {
          call_id: "c1",
          status: "ok",
          output: "done",
        }),
        event(5, "turn/end", "t1", { reason: "end_turn" }),
      ],
      {}
    );

    expect(items).toHaveLength(2);
    expect(items[0]).toEqual({
      kind: "user",
      key: "user-1",
      text: "hello",
      continue: false,
      at: 1,
    });
    const turnItem = items[1];
    expect(turnItem?.kind).toBe("turn");
    if (!turnItem || turnItem.kind !== "turn") {
      return;
    }
    expect(turnItem.turn.groups.map((group) => group.kind)).toEqual([
      "text",
      "activity",
    ]);
    expect(turnItem.turn.steps[0]?.status).toBe("ok");
    expect(turnItem.turn.running).toBe(false);
  });

  it("marks the live turn running and appends it when it has no event yet", () => {
    const items = buildTurns([], { running: true, turnId: "live", startedAt: 5 });
    expect(items).toHaveLength(1);
    const turnItem = items[0];
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    expect(turnItem.turn.id).toBe("live");
    expect(turnItem.turn.running).toBe(true);
  });

  /* REQ-LTC-001: the dashboard hides the injected <context> block. */
  it("hides the injected context block using context_blocks", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        context_blocks: 1,
        content: [
          { type: "text", text: "<context>\ndate: now\n</context>" },
          { type: "text", text: "Cihuyy" },
        ],
      }),
    ]);
    const user = items[0];
    if (!user || user.kind !== "user") {
      throw new Error("expected a user item");
    }
    expect(user.text).toBe("Cihuyy");
    expect(user.text).not.toContain("<context>");
  });

  it("hides the injected context block without context_blocks", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        content: [
          { type: "text", text: "<context>\ndate: now\n</context>" },
          { type: "text", text: "Cihuyy" },
        ],
      }),
    ]);
    const user = items[0];
    if (!user || user.kind !== "user") {
      throw new Error("expected a user item");
    }
    expect(user.text).toBe("Cihuyy");
    expect(user.text).not.toContain("<context>");
  });

  /* REQ-MEM-021: a runtime note makes no owner bubble. */
  it("hides a runtime user message", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        runtime: true,
        content: [{ type: "text", text: "runtime nudge" }],
      }),
      event(2, "user/message", "t1", {
        content: [{ type: "text", text: "hello" }],
      }),
    ]);
    const users = items.filter((item) => item.kind === "user");
    expect(users).toHaveLength(1);
    expect(users[0]).toMatchObject({ kind: "user", text: "hello" });
  });

  /* REQ-MEM-030: memory/captured becomes one muted note per operation. */
  it("adds a memory note per captured operation", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        content: [{ type: "text", text: "call me boss" }],
      }),
      event(2, "assistant/message", "t1", {
        content: [{ type: "text", text: "ok" }],
      }),
      event(3, "memory/captured", "t1", {
        ops: [
          { target: "user", action: "add", content: 'Called "boss"' },
          { target: "user", action: "replace", content: "New", old_text: "Old" },
          { target: "memory", action: "remove", old_text: "stale note" },
        ],
      }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    expect(turnItem.turn.notes).toEqual([
      'Saved to memory: Called "boss"',
      "Saved to memory: New",
      "Removed from memory: stale note",
    ]);
  });

  /* REQ-KNW-060: a knowledge compile pass becomes one muted note. */
  it("adds a knowledge note for a compile pass", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        content: [{ type: "text", text: "compile this" }],
      }),
      event(2, "assistant/message", "t1", {
        content: [{ type: "text", text: "ok" }],
      }),
      event(3, "knowledge/compiled", "t1", {
        v: 1,
        source: "sources/2026-11-01 Rapat Q4.pdf",
        ops: [
          { op: "create", title: "Rapat Q4" },
          { op: "append", title: "Proyek X" },
        ],
        error: "",
      }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    expect(turnItem.turn.notes).toEqual([
      'Knowledge updated from "2026-11-01 Rapat Q4.pdf": created 1, updated 1',
    ]);
  });

  it("adds a failed knowledge note when the compile errored", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        content: [{ type: "text", text: "compile this" }],
      }),
      event(2, "knowledge/compiled", "t1", {
        v: 1,
        source: "sources/2026-11-01 Rapat Q4.pdf",
        ops: [{ op: "create", title: "Rapat Q4" }],
        error: "invalid JSON",
      }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    expect(turnItem.turn.notes).toEqual([
      'Knowledge compile failed for "2026-11-01 Rapat Q4.pdf": invalid JSON',
    ]);
  });
});

describe("turnSummary", () => {
  it("uses the -ing verb while a step is unfinished", () => {
    const summary = turnSummary([
      {
        key: "c1",
        callId: "c1",
        name: "read_file",
        input: null,
        status: "ok",
        output: "x",
        approval: null,
      },
      {
        key: "c2",
        callId: "c2",
        name: "bash",
        input: null,
        status: "running",
        output: "",
        approval: null,
      },
    ]);
    expect(summary).toBe("Read 1 file · Running 1 command");
  });
});

function step(name: string, stepNumber: number): TurnStep {
  return {
    key: "c-" + name,
    callId: "c-" + name,
    name,
    input: null,
    status: "error",
    output: "boom",
    approval: null,
    step: stepNumber,
  };
}

describe("turnEndCard", () => {
  /* REQ-TFB-004: the plain reason line for each abnormal end. */
  it("renders the plain reason for cancelled and interrupted", () => {
    expect(turnEndCard({ stopReason: "cancelled" })?.text).toBe(
      "Stopped by you."
    );
    expect(turnEndCard({ stopReason: "interrupted" })?.text).toBe(
      "lana restarted while working."
    );
  });

  it("returns no card for an error end", () => {
    expect(
      turnEndCard({ stopReason: "error", error: { message: "provider down" } })
    ).toBeNull();
  });

  it("renders the step limit for a max_steps end", () => {
    expect(
      turnEndCard({ stopReason: "max_steps", stepCount: 25 })?.text
    ).toBe("Stopped after the step limit (25 steps).");
  });

  /* REQ-TFB-008 item 5: a reply cut off by the output-token cap gets a card. */
  it("renders the reason for a max_tokens end", () => {
    expect(turnEndCard({ stopReason: "max_tokens" })?.text).toBe(
      "Reply cut off by the model's output limit."
    );
  });

  /* REQ-LPG-010: a loop end gets its own reason line. */
  it("renders the reason for a loop end", () => {
    expect(turnEndCard({ stopReason: "loop" })?.text).toBe(
      "Stopped: lana kept repeating a step without progress."
    );
  });

  it("adds the last step and its number when the turn ran a tool", () => {
    const card = turnEndCard({
      stopReason: "interrupted",
      steps: [step("dbx_list_tables", 4)],
    });
    expect(card?.text).toBe("lana restarted while working.");
    expect(card?.lastStep).toBe("Last step: dbx_list_tables (step 4)");
  });

  /* AC-TFB-009: a tool failure inside a normal end is the agent's story. */
  it("returns no card for a normal end even with a failed tool", () => {
    const card = turnEndCard({
      stopReason: "end_turn",
      steps: [step("dbx_list_tables", 1)],
    });
    expect(card).toBeNull();
  });
});

describe("friendlyTurnError", () => {
  const GENERIC =
    "Something went wrong on the AI service, so I couldn't finish my reply. Try again, or pick another model.";

  it("maps network errors to a connection hint", () => {
    expect(friendlyTurnError({ class: "network", message: "timeout" })).toBe(
      "I couldn't reach the AI service. Check the internet connection, then try again."
    );
  });

  it("maps auth errors to an account hint", () => {
    expect(friendlyTurnError({ class: "auth", message: "bad key" })).toBe(
      "The AI service didn't accept the sign-in or API key for this model. Check the account in Router, or pick another model."
    );
  });

  it("maps missing_secret errors to the account hint", () => {
    expect(
      friendlyTurnError({ class: "missing_secret", message: "no secret" })
    ).toBe(
      "The AI service didn't accept the sign-in or API key for this model. Check the account in Router, or pick another model."
    );
  });

  it("maps rate_limit errors to a busy hint", () => {
    expect(friendlyTurnError({ class: "rate_limit", message: "429" })).toBe(
      "The AI service is busy or the usage limit is reached. Wait a minute and try again, or pick another model."
    );
  });

  it("maps quota errors to the busy hint", () => {
    expect(friendlyTurnError({ class: "quota", message: "used up" })).toBe(
      "The AI service is busy or the usage limit is reached. Wait a minute and try again, or pick another model."
    );
  });

  it("maps context_length errors to a chat-length hint", () => {
    expect(
      friendlyTurnError({ class: "context_length", message: "too long" })
    ).toBe(
      "This chat got too long for the model. Start a new chat, or try again so I can shorten it."
    );
  });

  it("maps server errors to the generic sentence", () => {
    expect(friendlyTurnError({ class: "server", message: "500" })).toBe(
      GENERIC
    );
  });

  it("maps client errors to the generic sentence", () => {
    expect(friendlyTurnError({ class: "client", message: "400" })).toBe(
      GENERIC
    );
  });

  it("maps not_found errors to the generic sentence", () => {
    expect(friendlyTurnError({ class: "not_found", message: "404" })).toBe(
      GENERIC
    );
  });

  it("maps an unknown class to the generic sentence", () => {
    expect(friendlyTurnError({ class: "other", message: "odd" })).toBe(
      GENERIC
    );
  });

  it("maps a string error to the generic sentence", () => {
    expect(friendlyTurnError("provider down")).toBe(GENERIC);
  });

  it("maps null to the generic sentence", () => {
    expect(friendlyTurnError(null)).toBe(GENERIC);
  });

  it("maps undefined to the generic sentence", () => {
    expect(friendlyTurnError(undefined)).toBe(GENERIC);
  });
});

describe("failed turn reply", () => {
  it("renders a failed turn as a normal reply with Details and Try again", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "working" }],
      }),
      event(2, "turn/end", "t1", {
        reason: "error",
        error: {
          class: "server",
          message:
            "provider error (server): Tool result is missing for tool call call_1.",
        },
      }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const onContinue = vi.fn();
    const { container } = render(
      <TurnBlock
        turn={turnItem.turn}
        agent="lana"
        showStatusCard
        onContinue={onContinue}
      />
    );
    const answers = Array.from(container.querySelectorAll(".turn-answer"));
    expect(
      answers.some((node) =>
        node.textContent?.includes(
          "Something went wrong on the AI service, so I couldn't finish my reply. Try again, or pick another model."
        )
      )
    ).toBe(true);
    const details = container.querySelector("details");
    expect(details?.textContent).toContain(
      "provider error (server): Tool result is missing for tool call call_1."
    );
    const retry = screen.getByRole("button", { name: "Try again" });
    fireEvent.click(retry);
    expect(onContinue).toHaveBeenCalledTimes(1);
    expect(container.textContent).not.toContain("Stopped by an error:");
    expect(container.querySelector(".card")).toBeNull();
  });

  it("keeps the status card and Dismiss for a cancelled turn", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "working" }],
      }),
      event(2, "turn/end", "t1", { reason: "cancelled" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const { container } = render(
      <TurnBlock turn={turnItem.turn} agent="lana" showStatusCard />
    );
    expect(container.querySelector(".card")?.textContent).toContain(
      "Stopped by you."
    );
    expect(screen.getByRole("button", { name: "Dismiss" })).toBeTruthy();
  });
});

/* REQ-MDL-006: an assistant thinking block is a collapsed section above the
   answer, and it never becomes the answer text. */
describe("turn process line", () => {
  it("folds thinking and tool calls into one line above the answer", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "thinking", text: "the model reasoned" }],
      }),
      event(2, "tool/call", "t1", { call_id: "c1", name: "bash", input: { command: "go test ./..." } }),
      event(21, "tool/result", "t1", { call_id: "c1", status: "ok", output: "ok all" }),
      event(3, "assistant/message", "t1", {
        content: [{ type: "text", text: "the answer" }],
      }),
      event(4, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const { container } = render(<TurnBlock turn={turnItem.turn} agent="lana" />);
    expect(screen.getByText("the answer")).toBeTruthy();
    const head = container.querySelector(".tp-head") as HTMLButtonElement;
    expect(head.getAttribute("aria-expanded")).toBe("false");
    expect(head.textContent).toContain("thought 1×");
    expect(container.textContent).not.toContain("the model reasoned");
    fireEvent.click(head);
    expect(container.querySelector(".tp-list")).not.toBeNull();
    expect(screen.getByText("Thought")).toBeTruthy();
    expect(screen.getByText("Run a command")).toBeTruthy();
    expect(container.querySelector(".turn-answer")?.textContent).toContain("the answer");
  });

  it("shows one live line while the model only thinks", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "the answer" }],
      }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    render(<TurnBlock turn={turnItem.turn} agent="lana" thinking />);
    expect(screen.getByText("Thinking…")).toBeTruthy();
  });

  it("shows a message between tool calls as chat and splits the process at it", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [
          { type: "thinking", text: "first look" },
          { type: "tool_use", id: "c1", name: "bash", input: { command: "ls" } },
        ],
      }),
      event(2, "tool/call", "t1", { call_id: "c1", name: "bash", input: { command: "ls" } }),
      event(3, "tool/result", "t1", { call_id: "c1", status: "ok", output: "a b" }),
      event(4, "assistant/message", "t1", {
        content: [
          { type: "text", text: "I read the code, now building the deck." },
          { type: "tool_use", id: "c2", name: "bash", input: { command: "make deck" } },
        ],
      }),
      event(5, "tool/call", "t1", { call_id: "c2", name: "bash", input: { command: "make deck" } }),
      event(6, "tool/result", "t1", { call_id: "c2", status: "ok", output: "ok" }),
      event(7, "assistant/message", "t1", { content: [{ type: "text", text: "the answer" }] }),
      event(8, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const { container } = render(<TurnBlock turn={turnItem.turn} agent="lana" />);
    const note = container.querySelector(".turn-note");
    expect(note?.textContent).toContain("I read the code, now building the deck.");
    expect(note?.closest(".turn-process")).toBeNull();
    expect(container.querySelectorAll(".turn-process")).toHaveLength(2);
    const order = Array.from(container.querySelectorAll(".turn-process, .turn-note, .turn-answer")).map(
      (node) => node.className.split(" ").find((name) => ["turn-process", "turn-note", "turn-answer"].includes(name))
    );
    expect(order).toEqual(["turn-process", "turn-note", "turn-process", "turn-answer"]);
  });

  it("shows the end of the thought under the live process line", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [
          { type: "thinking", text: "The owner wants a deck. Let me read the docs folder first." },
          { type: "tool_use", id: "c1", name: "bash", input: { command: "ls docs" } },
        ],
      }),
      event(2, "tool/call", "t1", { call_id: "c1", name: "bash", input: { command: "ls docs" } }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const running = { ...turnItem.turn, running: true };
    const { container, rerender } = render(<TurnBlock turn={running} agent="lana" />);
    expect(container.querySelector(".tp-live-thought")?.textContent).toContain(
      "Let me read the docs folder first."
    );
    rerender(<TurnBlock turn={running} agent="lana" thinking liveThought="Now check the README." />);
    expect(container.querySelector(".tp-live-thought")?.textContent).toBe("Now check the README.");
    rerender(<TurnBlock turn={{ ...running, running: false }} agent="lana" />);
    expect(container.querySelector(".tp-live-thought")).toBeNull();
  });
});

describe("thoughtTail", () => {
  it("keeps a short thought and cuts a long one at a word from the end", () => {
    expect(thoughtTail("  short\n thought ")).toBe("short thought");
    const long = "word ".repeat(60) + "Let me check the config.";
    const tail = thoughtTail(long, 40);
    expect(tail.startsWith("…")).toBe(true);
    expect(tail.endsWith("Let me check the config.")).toBe(true);
    expect(tail.length).toBeLessThanOrEqual(41);
  });
});

/* REQ-ROOM-001: the room timeline passes the resolved agent color, so the turn
   header shows the colored face; the session view keeps the legacy avatar. */
describe("turn header avatar", () => {
  it("uses the resolved color when the room timeline provides one", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "the answer" }],
      }),
      event(2, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }

    const { container, rerender } = render(
      <TurnBlock turn={turnItem.turn} agent="lana" agentColor="brand" />
    );
    expect(container.querySelector(".turn-head .agent-face")).not.toBeNull();
    expect(container.querySelector(".turn-head .agent-avatar")).toBeNull();

    rerender(<TurnBlock turn={turnItem.turn} agent="lana" />);
    expect(container.querySelector(".turn-head .agent-face")).toBeNull();
    expect(container.querySelector(".turn-head .agent-avatar")).not.toBeNull();
    /* Spec 43: no letter; the server-rendered avatar until the store knows. */
    expect(
      container.querySelector(".turn-head .agent-avatar img.av-img")?.getAttribute("src")
    ).toBe("/v1/agents/lana/avatar.svg?theme=light&view=bust");
  });

  /* Spec 43: the timeline speaker shows the generated avatar. */
  it("shows the stored sprite for the speaker", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "the answer" }],
      }),
      event(2, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    setAgentAvatar("lana", sampleAvatar(), "#9b5cff");
    try {
      const { container } = render(<TurnBlock turn={turnItem.turn} agent="lana" />);
      const face = container.querySelector(".turn-head .agent-face.has-pixel") as HTMLElement;
      expect(face.querySelector("svg.px-sprite rect")).not.toBeNull();
      expect(face.textContent).toBe("");
    } finally {
      resetAvatarStore();
    }
  });
});

/* API-WF-005: an out-of-band assistant message names its source above the
   answer; a normal reply shows nothing. */
describe("assistant message source", () => {
  function turnFrom(payload: EventPayload) {
    const items = buildTurns([event(1, "assistant/message", "t1", payload)]);
    const item = items.find((entry) => entry.kind === "turn");
    if (!item || item.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    return item.turn;
  }

  it("shows a via workflow label for a sourced message", () => {
    const { container } = render(
      <TurnBlock
        turn={turnFrom({
          content: [{ type: "text", text: "Your brief is ready." }],
          source: "workflow",
          source_name: "Daily brief",
        })}
        agent="lana"
      />
    );
    expect(screen.getByText("via workflow Daily brief")).toBeTruthy();
    expect(container.querySelector(".turn-answer .turn-via")).not.toBeNull();
  });

  it("shows the bare source when the name is empty", () => {
    render(
      <TurnBlock
        turn={turnFrom({
          content: [{ type: "text", text: "Hello." }],
          source: "workflow",
        })}
        agent="lana"
      />
    );
    expect(screen.getByText("via workflow")).toBeTruthy();
  });

  it("shows no label for a normal reply", () => {
    render(
      <TurnBlock
        turn={turnFrom({ content: [{ type: "text", text: "just a reply" }] })}
        agent="lana"
      />
    );
    expect(screen.queryByText(/^via /)).toBeNull();
    expect(screen.getByText("just a reply")).toBeTruthy();
  });
});

/* API reply: a sourced automation message can be replied to; the reply action
   targets the message's seq. A normal message has no Reply. */
describe("reply to an automation message", () => {
  function sourcedTurn() {
    const items = buildTurns([
      event(5, "assistant/message", "t1", {
        content: [{ type: "text", text: "Your brief is ready.\nSecond line." }],
        source: "workflow",
        source_name: "Daily brief",
      }),
      event(6, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const item = items.find((entry) => entry.kind === "turn");
    if (!item || item.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    return item.turn;
  }

  it("shows Reply on a sourced message and targets its seq", () => {
    const replies: ReplyTarget[] = [];
    render(
      <TurnBlock
        turn={sourcedTurn()}
        agent="lana"
        onReply={(target) => replies.push(target)}
      />
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Reply to Daily brief" })
    );
    expect(replies).toEqual([
      {
        seq: 5,
        source: "workflow",
        sourceName: "Daily brief",
        text: "Your brief is ready.\nSecond line.",
      },
    ]);
  });

  it("shows no Reply on a normal assistant message", () => {
    const items = buildTurns([
      event(1, "assistant/message", "t1", {
        content: [{ type: "text", text: "just a reply" }],
      }),
    ]);
    const item = items.find((entry) => entry.kind === "turn");
    if (!item || item.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    render(<TurnBlock turn={item.turn} agent="lana" onReply={() => {}} />);
    expect(screen.queryByRole("button", { name: /^Reply/ })).toBeNull();
  });

  it("reads the reply_to of an owner message", () => {
    const items = buildTurns([
      event(1, "user/message", "t1", {
        content: [{ type: "text", text: "thanks" }],
        reply_to: {
          seq: 5,
          source: "workflow",
          source_name: "Daily brief",
          text: "Your brief is ready.",
        },
      }),
    ]);
    const user = items[0];
    if (!user || user.kind !== "user") {
      throw new Error("expected a user item");
    }
    expect(user.replyTo).toEqual({
      seq: 5,
      source: "workflow",
      sourceName: "Daily brief",
      text: "Your brief is ready.",
    });
  });

  it("renders the quote line of an owner reply above the text", () => {
    render(
      <UserBubble
        text="thanks"
        replyTo={{
          seq: 5,
          source: "workflow",
          sourceName: "Daily brief",
          text: "Your brief is ready.\nMore",
        }}
      />
    );
    expect(
      screen.getByText("↪ workflow Daily brief: Your brief is ready.")
    ).toBeTruthy();
    expect(screen.getByText("thanks")).toBeTruthy();
  });

  it("clears the reply chip from its ×", () => {
    const cancelled = vi.fn();
    render(
      <ReplyChip
        target={{
          seq: 5,
          source: "workflow",
          sourceName: "Daily brief",
          text: "hello",
        }}
        onCancel={cancelled}
      />
    );
    expect(screen.getByText("Replying to workflow Daily brief")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Cancel reply" }));
    expect(cancelled).toHaveBeenCalledTimes(1);
  });
});

/* view=chat: the server cuts a long tool input/output; buildTurns carries the
   flags and seqs, and StepRow fetches the full value again on demand. */
describe("view=chat truncation (payload diet)", () => {
  it("carries the truncation flags, seqs and session into the step", () => {
    const items = buildTurns([
      {
        ...event(1, "tool/call", "t1", {
          call_id: "c1",
          name: "bash",
          input: { command: "x" },
          input_truncated: true,
        }),
        session_id: "s1",
      },
      {
        ...event(2, "tool/result", "t1", {
          call_id: "c1",
          status: "ok",
          output: "cut",
          truncated: true,
          output_length: 9000,
        }),
        session_id: "s1",
      },
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((item) => item.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const step = turnItem.turn.steps[0];
    expect(step?.inputTruncated).toBe(true);
    expect(step?.callSeq).toBe(1);
    expect(step?.outputTruncated).toBe(true);
    expect(step?.outputLength).toBe(9000);
    expect(step?.resultSeq).toBe(2);
    expect(step?.sessionId).toBe("s1");
  });

  it("shows Show full for a truncated output and renders the fetched text", async () => {
    vi.mocked(getEvent).mockReset();
    vi.mocked(getEvent).mockResolvedValue({
      seq: 2,
      kind: "tool/result",
      turn_id: "t1",
      created_at: 2,
      session_id: "s1",
      payload: { call_id: "c1", status: "ok", output: "the full output" },
    });
    const items = buildTurns([
      {
        ...event(1, "tool/call", "t1", {
          call_id: "c1",
          name: "bash",
          input: { command: "x" },
        }),
        session_id: "s1",
      },
      {
        ...event(2, "tool/result", "t1", {
          call_id: "c1",
          status: "ok",
          output: "cut",
          truncated: true,
          output_length: 9000,
        }),
        session_id: "s1",
      },
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((entry) => entry.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const { container } = render(<TurnBlock turn={turnItem.turn} agent="lana" />);
    fireEvent.click(container.querySelector(".tp-head") as Element);
    fireEvent.click(container.querySelector(".tp-row") as Element);
    fireEvent.click(screen.getByRole("button", { name: "Show full" }));
    expect(await screen.findByText("the full output")).toBeTruthy();
    expect(getEvent).toHaveBeenCalledWith("s1", 2);
  });

  it("shows no Show full when nothing was truncated", () => {
    const items = buildTurns([
      {
        ...event(1, "tool/call", "t1", {
          call_id: "c1",
          name: "bash",
          input: { command: "x" },
        }),
        session_id: "s1",
      },
      {
        ...event(2, "tool/result", "t1", {
          call_id: "c1",
          status: "ok",
          output: "short",
        }),
        session_id: "s1",
      },
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const turnItem = items.find((entry) => entry.kind === "turn");
    if (!turnItem || turnItem.kind !== "turn") {
      throw new Error("expected a turn item");
    }
    const { container } = render(<TurnBlock turn={turnItem.turn} agent="lana" />);
    fireEvent.click(container.querySelector(".tp-head") as Element);
    fireEvent.click(container.querySelector(".tp-row") as Element);
    expect(screen.queryByRole("button", { name: "Show full" })).toBeNull();
  });
});

function callEvent(
  seq: number,
  callId: string,
  name: string,
  input: unknown
): SessionEvent {
  return event(seq, "tool/call", "t1", { call_id: callId, name, input });
}

function resultEvent(
  seq: number,
  callId: string,
  status: string,
  output: unknown
): SessionEvent {
  return event(seq, "tool/result", "t1", { call_id: callId, status, output });
}

function turnOf(
  events: SessionEvent[],
  live: { running?: boolean; turnId?: string } = {}
) {
  const items = buildTurns(events, live);
  const item = items.find((entry) => entry.kind === "turn");
  if (!item || item.kind !== "turn") {
    throw new Error("expected a turn item");
  }
  return item.turn;
}

const QUESTION_INPUT = {
  questions: [
    {
      question: "Which files?",
      header: "Files",
      multi_select: false,
      options: [{ label: "one" }, { label: "two" }],
    },
  ],
};

describe("ask_user question records", () => {
  it("shows an answered question between the process lines around it", () => {
    const turn = turnOf([
      callEvent(1, "c1", "read_file", { path: "a.txt" }),
      resultEvent(2, "c1", "success", "ok"),
      callEvent(3, "c2", "ask_user", QUESTION_INPUT),
      resultEvent(
        4,
        "c2",
        "success",
        JSON.stringify({
          status: "answered",
          state: "answered",
          answers: [{ question: "Which files?", selected: ["two"] }],
        })
      ),
      callEvent(5, "c3", "bash", { command: "ls" }),
      resultEvent(6, "c3", "success", "a"),
      event(7, "assistant/message", "t1", {
        content: [{ type: "text", text: "the answer" }],
      }),
      event(8, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Which files?")).toBeTruthy();
    const answer = container.querySelector(".turn-question-answer");
    expect(answer?.textContent).toContain("two");
    expect(answer?.querySelector(".sr-only")?.textContent).toBe("Your answer: ");
    expect(container.textContent).not.toContain("one");
    const order = Array.from(
      container.querySelectorAll(".turn-process, .turn-question")
    ).map((node) =>
      node.classList.contains("turn-question") ? "turn-question" : "turn-process"
    );
    expect(order).toEqual(["turn-process", "turn-question", "turn-process"]);
    const heads = Array.from(container.querySelectorAll(".tp-head-text")).map(
      (node) => node.textContent
    );
    expect(heads).toContain("Read 1 file");
    expect(heads).toContain("Ran 1 command");
    expect(container.textContent).not.toContain("Used 1 tool");
  });

  it("shows several questions with other text and a skipped answer", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", {
        questions: [
          {
            question: "Pick one",
            header: "First",
            multi_select: false,
            options: [{ label: "alpha" }, { label: "beta" }],
          },
          {
            question: "Pick another",
            header: "Second",
            multi_select: false,
            options: [{ label: "gamma" }, { label: "delta" }],
          },
        ],
      }),
      resultEvent(2, "c1", "success", {
        status: "answered",
        state: "answered",
        answers: [
          { question: "Pick one", selected: ["alpha"], other: "custom" },
          { question: "Pick another", skipped: true },
        ],
      }),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Pick one")).toBeTruthy();
    expect(screen.getByText("Pick another")).toBeTruthy();
    const answers = Array.from(container.querySelectorAll(".turn-question-answer"));
    expect(answers).toHaveLength(1);
    expect(answers[0]?.textContent).toContain("alpha, custom");
    expect(container.querySelector(".turn-question-muted")?.textContent).toBe(
      "Skipped"
    );
  });

  it("shows No answer (expired) for an unavailable timeout", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", QUESTION_INPUT),
      resultEvent(2, "c1", "success", {
        status: "unavailable",
        state: "expired",
        reason: "timeout",
      }),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Which files?")).toBeTruthy();
    expect(
      container.querySelector(".turn-question-muted")?.textContent
    ).toBe("No answer (expired)");
    expect(container.querySelector(".turn-question-answer")).toBeNull();
  });

  it("shows the action label of a confirm block", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", {
        block: {
          kind: "confirm",
          title: "Delete the file?",
          body: "This cannot be undone.",
          actions: [
            { id: "yes", label: "Delete" },
            { id: "no", label: "Keep" },
          ],
        },
      }),
      resultEvent(2, "c1", "success", {
        status: "answered",
        state: "answered",
        action_id: "yes",
      }),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Delete the file?")).toBeTruthy();
    expect(screen.getByText("This cannot be undone.")).toBeTruthy();
    expect(
      container.querySelector(".turn-question-answer")?.textContent
    ).toContain("Delete");
    expect(container.textContent).not.toContain("Keep");
  });

  it("shows the field values of a form block", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", {
        block: {
          kind: "form",
          title: "Details",
          fields: [
            { id: "name", label: "Name", type: "text" },
            { id: "agree", label: "Agree", type: "checkbox" },
            { id: "note", label: "Note", type: "textarea" },
          ],
        },
      }),
      resultEvent(2, "c1", "success", {
        status: "answered",
        state: "answered",
        values: { name: "Bima", agree: "true" },
      }),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Details")).toBeTruthy();
    const lines = container.querySelector(".turn-question-lines");
    expect(lines?.textContent).toContain("Name: Bima");
    expect(lines?.textContent).toContain("Agree: Yes");
    expect(lines?.textContent).not.toContain("Note");
  });

  it("keeps an open ask_user call as a normal step", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", QUESTION_INPUT),
      event(2, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(container.querySelector(".turn-question")).toBeNull();
    expect(container.textContent).toContain("Using 1 tool");
  });

  it("keeps an ask_user validation error as a normal step", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", QUESTION_INPUT),
      resultEvent(2, "c1", "error", "invalid input: bad questions"),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(container.querySelector(".turn-question")).toBeNull();
    expect(container.textContent).toContain("Used 1 tool");
  });

  it("keeps an ask_user step with output status error as a normal step", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", QUESTION_INPUT),
      resultEvent(2, "c1", "success", {
        status: "error",
        message: "bad questions",
      }),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(container.querySelector(".turn-question")).toBeNull();
    expect(container.textContent).toContain("Used 1 tool");
  });

  it("reads input and output given as JSON strings", () => {
    const turn = turnOf([
      callEvent(1, "c1", "ask_user", JSON.stringify(QUESTION_INPUT)),
      resultEvent(
        2,
        "c1",
        "success",
        JSON.stringify({
          status: "answered",
          state: "answered",
          answers: [{ question: "Which files?", selected: ["one"] }],
        })
      ),
      event(3, "turn/end", "t1", { reason: "end_turn" }),
    ]);
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    expect(screen.getByText("Which files?")).toBeTruthy();
    expect(
      container.querySelector(".turn-question-answer")?.textContent
    ).toContain("one");
  });

  it("renders the live process line after a question that ends the process", () => {
    const turn = turnOf(
      [
        callEvent(1, "c1", "ask_user", QUESTION_INPUT),
        resultEvent(2, "c1", "success", {
          status: "answered",
          state: "answered",
          answers: [{ question: "Which files?", selected: ["two"] }],
        }),
      ],
      { running: true, turnId: "t1" }
    );
    const { container } = render(<TurnBlock turn={turn} agent="lana" />);
    const order = Array.from(
      container.querySelectorAll(".turn-question, .turn-process")
    ).map((node) =>
      node.classList.contains("turn-question") ? "turn-question" : "turn-process"
    );
    expect(order).toEqual(["turn-question", "turn-process"]);
    expect(container.querySelector(".turn-process.is-live")).not.toBeNull();
  });
});

describe("segmentProcess", () => {
  it("splits an activity group around a qualifying question", () => {
    const answered: TurnStep = {
      key: "c2",
      callId: "c2",
      name: "ask_user",
      input: QUESTION_INPUT,
      status: "success",
      output: {
        status: "answered",
        state: "answered",
        answers: [{ question: "Which files?", selected: ["one"] }],
      },
      approval: null,
    };
    const before: TurnStep = {
      key: "c1",
      callId: "c1",
      name: "read_file",
      input: { path: "a.txt" },
      status: "success",
      output: "ok",
      approval: null,
    };
    const after: TurnStep = {
      key: "c3",
      callId: "c3",
      name: "bash",
      input: { command: "ls" },
      status: "success",
      output: "a",
      approval: null,
    };
    const groups: TurnGroup[] = [
      { kind: "activity", key: "a1", steps: [before, answered] },
      { kind: "text", key: "t1", text: "hello" },
      { kind: "activity", key: "a2", steps: [after] },
    ];
    const segments = segmentProcess(groups);
    expect(segments.map((segment) => segment.kind)).toEqual([
      "steps",
      "question",
      "note",
      "steps",
    ]);
    expect(segments[1]).toMatchObject({ kind: "question", key: "c2" });
    const first = segments[0];
    if (first?.kind === "steps") {
      expect(first.groups[0]?.steps?.map((step) => step.key)).toEqual(["c1"]);
    }
    const second = segments[3];
    if (second?.kind === "steps") {
      expect(second.groups[0]?.steps?.map((step) => step.key)).toEqual(["c3"]);
    }
    expect(groups[0]?.steps).toHaveLength(2);
  });

  it("keeps steps in order when a question sits between them", () => {
    const step = (key: string, name: string, input: unknown, output: unknown): TurnStep => ({
      key,
      callId: key,
      name,
      input,
      status: "success",
      output,
      approval: null,
    });
    const groups: TurnGroup[] = [
      {
        kind: "activity",
        key: "a1",
        steps: [
          step("c1", "read_file", { path: "a.txt" }, "ok"),
          step(
            "c2",
            "ask_user",
            QUESTION_INPUT,
            { status: "answered", state: "answered", answers: [{ selected: ["one"] }] }
          ),
          step("c3", "bash", { command: "ls" }, "a"),
          step(
            "c4",
            "ask_user",
            { questions: [{ question: "Again?", options: [{ label: "yes" }] }] },
            { status: "unavailable", state: "expired", reason: "timeout" }
          ),
          step("c5", "glob", { pattern: "*.ts" }, "x"),
        ],
      },
    ];
    const segments = segmentProcess(groups);
    expect(segments.map((segment) => segment.kind)).toEqual([
      "steps",
      "question",
      "steps",
      "question",
      "steps",
    ]);
    expect(segments.map((segment) => segment.key).filter((key) => key.startsWith("c"))).toEqual([
      "c2",
      "c4",
    ]);
  });
});
