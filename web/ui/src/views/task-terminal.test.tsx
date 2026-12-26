import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { readAttemptOutput, type Task, type TaskAttempt } from "../api/orchestration";
import { StepTerminal } from "./task-terminal";

vi.mock("../api/orchestration", async (original) => ({
  ...(await original<typeof import("../api/orchestration")>()),
  readAttemptOutput: vi.fn(),
}));

const read = vi.mocked(readAttemptOutput);
const scope = { kind: "project", id: "p" } as never;
const task = { id: "t" } as Task;
const attempt = { id: "a", sequence: 2, state: "running" } as TaskAttempt;
const tick = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

beforeEach(() => {
  vi.useFakeTimers();
  read.mockReset();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it("adds only what is new and stops when the worker ends", async () => {
  read
    .mockResolvedValueOnce({ available: true, text: "$ ls\n", next: 5, running: true })
    .mockResolvedValueOnce({ available: true, text: "  a.txt\n", next: 13, running: true })
    .mockResolvedValue({ available: true, text: "", next: 13, running: false });
  render(<StepTerminal scope={scope} task={task} attempt={attempt} />);
  await tick(0);
  expect(screen.getByText("Live")).toBeTruthy();
  await tick(1500);
  expect(read).toHaveBeenLastCalledWith(scope, "t", "a", 5);
  expect(screen.getByLabelText("Output of attempt 2").textContent).toBe("$ ls\n  a.txt\n\n");
  await tick(1500);
  expect(screen.queryByText("Live")).toBeNull();
  const calls = read.mock.calls.length;
  await tick(10_000);
  expect(read).toHaveBeenCalledTimes(calls);
});

it("stays away when the attempt has no recorded output", async () => {
  read.mockResolvedValue({ available: false, text: "", next: 0, running: false });
  const { container } = render(<StepTerminal scope={scope} task={task} attempt={attempt} />);
  await tick(0);
  expect(container.innerHTML).toBe("");
  cleanup();
  render(<StepTerminal asked scope={scope} task={task} attempt={attempt} />);
  await tick(0);
  expect(screen.getByText("No terminal output was recorded for this attempt.")).toBeTruthy();
});
