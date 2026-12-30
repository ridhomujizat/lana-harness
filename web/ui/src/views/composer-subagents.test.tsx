import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { SessionEvent } from "../api/sessions";
import { roomSubagents, SubagentTray } from "./composer-subagents";
import type { ChatTask } from "../api/workbench-chat";
import { useBackgroundTray } from "./workbench-chat-tasks";

const ev = (seq: number, kind: string, turn: string, payload: Record<string, unknown>) =>
  ({ seq, kind, turn_id: turn, created_at: seq * 1000, payload }) as unknown as SessionEvent;

const turn = [
  ev(1, "tool/call", "t0", { call_id: "old", name: "task", input: { agent: "writer", prompt: "Old work" } }),
  ev(2, "turn/end", "t0", {}),
  ev(3, "tool/call", "t1", { call_id: "a", name: "task", input: { agent: "researcher", title: "Scan the logs" } }),
  ev(4, "tool/call", "t1", { call_id: "b", name: "bash", input: { command: "npm test" } }),
  ev(5, "tool/call", "t1", { call_id: "c", name: "task", input: { agent: "writer", title: "Write the fix" } }),
  ev(6, "tool/result", "t1", { call_id: "a", status: "success" }),
];

describe("subagents of an agent chat", () => {
  it("lists the newest turn's subagents and no other tool", () => {
    expect(roomSubagents(turn, true).map((s) => [s.title, s.status])).toEqual([
      ["Scan the logs", "done"],
      ["Write the fix", "running"],
    ]);
    expect(roomSubagents(turn.concat(ev(7, "turn/end", "t1", {})), true)[1]!.status).toBe("stopped");
  });

  it("opens from its own button", () => {
    const slot = document.body.appendChild(document.createElement("span"));
    render(<SubagentTray events={turn} running slot={slot} />);
    const button = screen.getByRole("button", { name: "Subagents, 1 running" });
    expect(screen.queryByRole("list", { name: "Subagents" })).toBeNull();
    fireEvent.click(button);
    expect(within(screen.getByRole("list", { name: "Subagents" })).getAllByRole("listitem")).toHaveLength(2);
    slot.remove();
  });
});

describe("background work of a Workbench chat", () => {
  function Tray({ tasks }: { tasks: ChatTask[] }) {
    const tray = useBackgroundTray(tasks);
    return (
      <>
        {tray.list}
        {tray.buttons}
      </>
    );
  }

  it("has a button for subagents and one for background jobs", () => {
    render(
      <Tray
        tasks={[
          { id: "1", kind: "agent", title: "Review the diff", status: "running" },
          { id: "2", kind: "shell", title: "npm test", status: "completed" },
          { id: "3", kind: "shell", title: "npm run dev", status: "running" },
          { id: "4", kind: "shell", title: "npm run lint", status: "completed" },
        ]}
      />
    );
    expect(screen.queryByRole("list")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Subagents, 1 running" }));
    expect(within(screen.getByRole("list", { name: "Subagents" })).getAllByRole("listitem")).toHaveLength(1);
    const jobs = screen.getByRole("button", { name: "Background jobs, 1 running, 2 finished" });
    fireEvent.click(jobs);
    expect(screen.queryByRole("list", { name: "Subagents" })).toBeNull();
    const rows = within(screen.getByRole("list", { name: "Background jobs" })).getAllByRole("listitem");
    expect(rows.map((row) => row.textContent)).toEqual(["npm run dev", "npm run lintcompleted", "npm testcompleted"]);
    fireEvent.click(jobs);
    expect(screen.queryByRole("list")).toBeNull();
  });

  it("names the open list, and folds it back from its title", () => {
    vi.useFakeTimers();
    try {
      const summary = 'Background command "npm test" completed (exit code 0)';
      const { container } = render(
        <Tray
          tasks={[
            { id: "1", kind: "shell", title: "npm test", status: "completed", summary },
            { id: "2", kind: "shell", title: "npm run dev", status: "running" },
          ]}
        />
      );
      fireEvent.click(screen.getByRole("button", { name: /^Background jobs/ }));
      const title = screen.getByRole("button", { name: "Close background jobs" });
      expect(title.textContent).toBe("Background jobs1 running1 finished");
      expect(screen.queryByText(summary)).toBeNull();
      fireEvent.click(title);
      expect(screen.queryByRole("list")).toBeNull();
      expect(container.querySelector(".cx-fold.is-closing")).toBeTruthy();
      act(() => vi.advanceTimersByTime(200));
      expect(container.querySelector(".cx-fold")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows no button without work", () => {
    render(<Tray tasks={[]} />);
    expect(screen.queryByRole("button")).toBeNull();
  });
});
