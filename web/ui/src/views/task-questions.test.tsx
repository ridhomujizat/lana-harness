import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("./presence", () => ({ useRooms: () => ({ rows: [], byName: {}, connected: true, loading: false }) }));

import { normalizeTask } from "../api/orchestration";
import type { Task } from "../api/orchestration";
import { DecisionCard } from "./task-parts";
import { TaskSettings } from "./task-settings";
import { nodeLine, pendingDecision } from "./task-model";
import type { TaskFeed } from "./task-feed";

const raw = (question: Record<string, unknown>) => ({
  id: "t1",
  title: "Store",
  state: "running",
  revision: 3,
  plan: {
    nodes: [
      { id: "db", title: "Database", kind: "work", state: "pending", reason: "The lead answers a question of this step" },
      { id: "answer_dec_1", title: "Answer a question of Database", kind: "answer", state: "running" },
    ],
  },
  progress: { completed: 0, total: 1 },
  decisions: [{ id: "dec_1", node_id: "db", kind: "worker_question", action: "worker_question", reason: "Which database?\n\nIt decides the driver", status: "pending", choices: ["wait", "Postgres"], ...question }],
});

function feedOf(t: Task): TaskFeed {
  return { scope: { kind: "project", id: "p" }, status: "ready", error: "", stale: false, tasks: [t], events: [], refresh: vi.fn(), create: vi.fn(), act: vi.fn(), decide: vi.fn(async () => t) };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("a question of a worker", () => {
  it("takes a proposed answer as it is written", async () => {
    const t = normalizeTask(raw({}));
    const feed = feedOf(t);
    render(<DecisionCard feed={feed} task={t} decision={t.decisions[0]!} />);
    expect(screen.getByText("A step has a question")).toBeTruthy();
    expect(screen.getByText("Database")).toBeTruthy();
    /* "wait" is an answer here, not the code of a button. */
    await act(async () => void fireEvent.click(screen.getByRole("button", { name: "wait" })));
    expect(feed.decide).toHaveBeenCalledWith(t, t.decisions[0], "wait");
  });

  it("takes an answer in the owner's own words, but not an empty one", async () => {
    const t = normalizeTask(raw({ choices: [] }));
    const feed = feedOf(t);
    render(<DecisionCard feed={feed} task={t} decision={t.decisions[0]!} />);
    const send = screen.getByRole("button", { name: "Send answer" });
    const field = screen.getByLabelText("Your answer");
    fireEvent.change(field, { target: { value: "   " } });
    expect(send).toHaveProperty("disabled", true);
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
    fireEvent.change(field, { target: { value: " MySQL " } });
    await act(async () => void fireEvent.click(send));
    expect(feed.decide).toHaveBeenCalledWith(t, t.decisions[0], "MySQL");
  });

  it("asks the owner nothing while the lead answers", () => {
    const t = normalizeTask(raw({ status: "with_lead" }));
    expect(pendingDecision(t)).toBeNull();
    expect(t.plan.nodes.map((n) => n.id)).toEqual(["db"]);
    expect(nodeLine(t, t.plan.nodes[0]!)).toBe("The lead answers a question of this step");
  });

  it("names the lead as the one who answered", () => {
    const t = normalizeTask(raw({ status: "resolved", resolution: "Postgres", actor: "lead:lana" }));
    expect(t.decisions[0]).toMatchObject({ actor: "The lead", response: "Postgres", pending: false });
  });
});

it("saves who answers the workers", async () => {
  const sent: Record<string, unknown>[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
    if (init?.method === "PATCH") sent.push(JSON.parse(String(init.body)) as Record<string, unknown>);
    const body = { revision: 2, autonomy: "auto", questions: sent.length ? "owner" : undefined, limits: {}, git: {}, profiles: [], effective_sources: { questions: "chat" }, choices: [], triggers: [] };
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  }));
  render(<TaskSettings scope={{ kind: "project", id: "p" }} onBack={() => {}} />);
  const me = await screen.findByRole("radio", { name: /^Me/ });
  expect(screen.getByRole("radio", { name: /^Same as approval/ })).toHaveProperty("checked", true);
  fireEvent.click(me);
  fireEvent.click(screen.getByRole("button", { name: "Save settings" }));
  await waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0]).toMatchObject({ questions: "owner" });
  expect(sent[0]).not.toHaveProperty("autonomy");
});
