import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, renderHook, screen } from "@testing-library/react";

import type { WorkbenchSession } from "../api/workbench";
import * as chatApi from "../api/workbench-chat";
import type { ChatUpdate } from "../api/workbench-chat";
import { ChatPane, type ChatPaneProps } from "./workbench-chat";
import { BOOT_MS, REVEAL_MS, markAgentStarting, noteSession, resetStarting, startingAgent, usePaneChat, withStarting } from "./workbench-chat-boot";
import { dropChatCache } from "./workbench-chat-cache";
import { agentFinished, programName, sessionTitle, statusOf } from "./workbench-model";

let push: (u: Partial<ChatUpdate>) => void = () => {};

vi.mock("../api/workbench-chat", async (orig) => ({
  ...(await orig<typeof import("../api/workbench-chat")>()),
  chatSay: vi.fn(() => Promise.resolve()),
  subscribeChat: vi.fn((_id: string, on: (u: unknown) => void) => {
    push = (u) => act(() => on({ reset: false, agent: "claude", available: true, ...u }));
    return () => {};
  }),
}));

function session(over: Partial<WorkbenchSession> = {}): WorkbenchSession {
  return {
    id: "s1", title: "", command: ["zsh"], dir: "/w", pid: 1, created: "2026-12-22T00:00:00Z", cols: 80, rows: 24,
    program: "zsh", state: "idle", exit_code: 0, needs_you: false, last_output: "", attached: 1, ...over,
  };
}
const pending = session({ resume_pending: true, resumed_agent: "claude", restored: "2026-12-22T00:00:00Z" });
const running = session({ agent: "claude", program: "claude" });
const say = { id: "u1", kind: "user", text: "old question" } as chatApi.ChatItem;
const live = { state: "idle", input_empty: true, dialog: null } as chatApi.ChatLive;

beforeEach(() => {
  vi.useFakeTimers({ now: new Date("2026-12-22T08:00:00Z") });
  resetStarting();
  dropChatCache("s1");
  window.localStorage.clear();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.mocked(chatApi.chatSay).mockClear();
});

describe("done marks", () => {
  it("counts only an agent that worked and then stopped", () => {
    const working = { ...running, state: "working" as const };
    expect(agentFinished(working, running)).toBe(true);
    expect(agentFinished({ ...pending, state: "working" }, pending)).toBe(false);
    expect(agentFinished(session({ state: "working", resumed_agent: "claude" }), running)).toBe(false);
    expect(agentFinished(session({ state: "working" }), session())).toBe(false);
    const lana = { labels: { "lana.agent": "coder" } };
    expect(agentFinished(session({ ...lana, state: "working" }), session(lana))).toBe(true);
  });

  it("hides a saved mark on a pane that waits for its resume", () => {
    expect(statusOf({ ...pending, done: true })).toBe("idle");
    expect(statusOf({ ...running, done: true })).toBe("done");
  });
});

describe("startingAgent", () => {
  const typed = { ...pending, resume_pending: false };

  it("covers a lazy resume from waiting to running, and gives up in time", () => {
    noteSession(pending, "s1");
    expect(startingAgent(pending, "s1")).toEqual({ agent: "claude", resume: true });
    vi.advanceTimersByTime(BOOT_MS - 1);
    expect(startingAgent(typed, "s1")).toEqual({ agent: "claude", resume: true });
    vi.advanceTimersByTime(1);
    expect(startingAgent(typed, "s1")).toBeNull();
  });

  it("shows the terminal at once when the agent is quit", () => {
    noteSession(pending, "s1");
    noteSession(running, "s1");
    expect(startingAgent(typed, "s1")).toBeNull();
    /* Also right after a restore. */
    expect(startingAgent({ ...typed, restored: new Date().toISOString() }, "s1")).toBeNull();
  });

  it("knows a resume that was typed before the page loaded", () => {
    expect(startingAgent({ ...typed, restored: new Date().toISOString() }, "s1")?.agent).toBe("claude");
  });

  it("keeps an account switch marked until the next agent runs", () => {
    noteSession(running, "s1");
    markAgentStarting("s1", "claude", true);
    noteSession(running, "s1");
    expect(startingAgent(session(), "s1")).toEqual({ agent: "claude", resume: true });
    noteSession(session(), "s1");
    noteSession(running, "s1");
    expect(startingAgent(session(), "s1")).toBeNull();
  });

  it("ignores programs without a chat", () => {
    markAgentStarting("s1", "zsh");
    markAgentStarting("s1", "omp");
    expect(startingAgent(session(), "s1")).toBeNull();
  });
});

describe("withStarting", () => {
  it("keeps the agent and conversation name from waiting to running", () => {
    noteSession({ ...pending, agent_title: "Fix login" }, "s1");
    const typed = withStarting({ ...pending, resume_pending: false }, "s1");
    expect([programName(typed), sessionTitle(typed)]).toEqual(["Claude Code", "Fix login"]);
    noteSession(running, "s1");
    expect(sessionTitle(withStarting(running, "s1"))).toBe("Fix login");
    /* The agent's own title wins, and a quit agent leaves a shell. */
    expect(sessionTitle(withStarting({ ...running, title: "✳ New task" }, "s1"))).toBe("New task");
    expect(programName(withStarting(session(), "s1"))).toBe("zsh");
  });
});

describe("usePaneChat", () => {
  const hook = (s: WorkbenchSession) => renderHook(({ s }) => usePaneChat("s1", s, false), { initialProps: { s } });

  it("shows the chat from the first frame of a restore, through to the running agent", () => {
    const h = hook(pending);
    expect(h.result.current).toMatchObject({ view: "chat", waiting: false });
    h.rerender({ s: { ...pending, resume_pending: false } });
    expect(h.result.current).toMatchObject({ view: "chat", waiting: false });
    h.rerender({ s: running });
    expect(h.result.current).toMatchObject({ view: "chat", waiting: false, revealed: false });
  });

  it("falls back to the terminal when the agent never starts", () => {
    markAgentStarting("s1", "codex");
    const h = hook(session());
    expect(h.result.current.view).toBe("chat");
    act(() => vi.advanceTimersByTime(BOOT_MS + 1000));
    expect(h.result.current.view).toBe("terminal");
  });

  it("keeps a terminal in front until the chat that replaces it is ready", () => {
    const h = hook(session());
    expect(h.result.current.view).toBe("terminal");
    h.rerender({ s: running });
    expect(h.result.current).toMatchObject({ view: "chat", waiting: true });
    act(() => h.result.current.onReady());
    expect(h.result.current).toMatchObject({ waiting: false, revealed: true });
  });

  it("does not wait for a slow chat forever", () => {
    const h = hook(session());
    h.rerender({ s: running });
    act(() => vi.advanceTimersByTime(REVEAL_MS));
    expect(h.result.current.waiting).toBe(false);
  });
});

describe("ChatPane while its agent starts", () => {
  const props = (over: Partial<ChatPaneProps>): ChatPaneProps => ({
    sessionId: "s1", session: running, active: true, readOnly: false, compact: false, onOpenTerminal: vi.fn(), ...over,
  });
  const field = () => screen.getByRole("textbox") as HTMLTextAreaElement;
  const resume = { agent: "claude", resume: true };

  it("lets the owner type at once, and sends only when the agent reads", async () => {
    const starting = { agent: "claude", resume: false };
    const r = render(<ChatPane {...props({ session: session(), starting })} />);
    expect(screen.getByText("Starting Claude Code…")).toBeTruthy();
    fireEvent.change(field(), { target: { value: "hello" } });
    fireEvent.keyDown(field(), { key: "Enter" });
    r.rerender(<ChatPane {...props({})} />);
    push({ reset: true, available: false, reason: "waiting", live: { ...live, input_empty: false } });
    fireEvent.keyDown(field(), { key: "Enter" });
    expect(chatApi.chatSay).not.toHaveBeenCalled();
    push({ live });
    expect(field().value).toBe("hello");
    await act(async () => void fireEvent.keyDown(field(), { key: "Enter" }));
    expect(chatApi.chatSay).toHaveBeenCalledTimes(1);
  });

  it("shows a trust question that came while the agent was still starting", () => {
    const r = render(<ChatPane {...props({ session: session(), starting: { agent: "claude", resume: false } })} />);
    const options = [{ key: "1", label: "No, exit", selected: true }, { key: "2", label: "Yes, I trust this repository", selected: false }];
    const dialog = { kind: "other" as const, title: "Trust this repository?", lines: [], options };
    push({ reset: true, available: false, reason: "waiting", live: { ...live, state: "blocked", input_empty: false, dialog } });
    expect(screen.queryByText("Trust this repository?")).toBeNull();
    r.rerender(<ChatPane {...props({ session: { ...running, agent_state: "blocked" } })} />);
    expect(screen.getByText("Trust this repository?")).toBeTruthy();
    expect(screen.getByText(/Yes, I trust this repository/)).toBeTruthy();
  });

  it("keeps the resumed conversation while the daemon looks for the agent", () => {
    const r = render(<ChatPane {...props({ session: pending, starting: resume })} />);
    push({ reset: true, items: [say], live: null });
    push({ reset: true, available: false, reason: "no_agent" });
    expect(screen.getByText("old question")).toBeTruthy();
    r.rerender(<ChatPane {...props({})} />);
    push({ reset: true, available: false, reason: "waiting" });
    expect(screen.getByText("old question")).toBeTruthy();
    expect(screen.queryByText(/is not running/)).toBeNull();
    /* Much later "waiting" is a new conversation (/clear). */
    vi.advanceTimersByTime(16_000);
    push({ reset: true, available: false, reason: "waiting" });
    expect(screen.queryByText("old question")).toBeNull();
  });

  it("paints a pane that comes back before the stream answers", () => {
    const r = render(<ChatPane {...props({})} />);
    expect(screen.getByRole("status", { name: "Loading the conversation" })).toBeTruthy();
    push({ reset: true, items: [say], live });
    r.unmount();
    const again = render(<ChatPane {...props({})} />);
    expect(screen.getByText("old question")).toBeTruthy();
    again.unmount();
    /* A new agent in the pane does not show it. */
    render(<ChatPane {...props({ session: session(), starting: { agent: "claude", resume: false } })} />);
    expect(screen.queryByText("old question")).toBeNull();
  });

  describe("sent messages", () => {
    const send = async (text: string) => {
      fireEvent.change(field(), { target: { value: text } });
      await act(async () => void fireEvent.keyDown(field(), { key: "Enter" }));
    };

    it("shows a message once when the transcript has it before the send is over", async () => {
      render(<ChatPane {...props({})} />);
      push({ reset: true, items: [say], live });
      vi.mocked(chatApi.chatSay).mockImplementationOnce(async () => {
        push({ items: [{ id: "u2", kind: "user", text: "next one" } as chatApi.ChatItem] });
      });
      await send("next one");
      expect(screen.getAllByText("next one")).toHaveLength(1);
      /* A transcript read again from a later point does not bring it back. */
      push({ reset: true, items: [say], live });
      expect(screen.queryByText("next one")).toBeNull();
    });

    it("ends Queued when the agent is idle and never got the message", async () => {
      render(<ChatPane {...props({})} />);
      push({ reset: true, items: [say], live: { ...live, state: "working" } });
      await send("later");
      expect(screen.getByText(/Queued · sent when/)).toBeTruthy();
      act(() => void vi.advanceTimersByTime(60_000));
      expect(screen.getByText(/Queued · sent when/)).toBeTruthy();
      push({ live });
      act(() => void vi.advanceTimersByTime(16_000));
      expect(screen.queryByText(/Queued/)).toBeNull();
      expect(screen.getByText(/Not in the conversation/)).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Hide" }));
      expect(screen.queryByText("later")).toBeNull();
    });
  });
});

describe("ChatPane scroll position", () => {
  /* jsdom has no layout: the heights are set by hand. */
  function open() {
    const { container } = render(
      <ChatPane sessionId="s1" session={running} active readOnly={false} compact={false} onOpenTerminal={vi.fn()} />,
    );
    const el = container.querySelector<HTMLElement>(".wbc-scroll")!;
    const size = { content: 2000, view: 500 };
    Object.defineProperty(el, "scrollHeight", { get: () => size.content });
    Object.defineProperty(el, "clientHeight", { get: () => size.view });
    push({ reset: true, items: [say], live });
    return { el, size };
  }

  it("stays at the bottom when a diagram drawn later moves the view", () => {
    const { el, size } = open();
    expect(el.scrollTop).toBe(2000);
    size.content = 5000;
    el.scrollTop = 1200;
    fireEvent.scroll(el);
    expect(el.scrollTop).toBe(5000);
  });

  it("stays where the owner scrolled to when more content comes", () => {
    const { el, size } = open();
    el.scrollTop = 700;
    fireEvent.scroll(el);
    size.content = 5000;
    fireEvent.scroll(el);
    push({ items: [{ ...say, id: "later" }] });
    expect(el.scrollTop).toBe(700);
  });
});
