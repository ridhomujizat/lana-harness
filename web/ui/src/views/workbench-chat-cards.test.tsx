import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ChatDialog } from "../api/workbench-chat";
import { ScreenQuestionCard } from "./workbench-chat-cards";
import { AGY_AGENT, ChatAgentContext } from "./workbench-chat-agent";

/* Dialogs as the daemon parses Claude Code 2.1.339 screens
   (internal/workbench/claudechat/testdata/screens/v339-*.txt). */
const tabs = (active: number, done: number[] = []) =>
  ["Color", "Toppings", "Size", "Submit"].map((label, i) => ({ label, done: done.includes(i), active: i === active }));

const multi: ChatDialog = {
  kind: "question",
  title: "Which toppings do you want? Select all that apply.",
  lines: [],
  tabs: tabs(1),
  multi: true,
  options: [
    { key: "1", label: "Cheese (Recommended)", selected: true, description: "Classic, mild." , checked: true },
    { key: "2", label: "Mushroom", selected: false, description: "Earthy." },
    { key: "3", label: "Olive", selected: false },
    { key: "4", label: "Pepper", selected: false },
    { key: "5", label: "Type something else", selected: false },
    { key: "", label: "Next", selected: false },
  ],
};

describe("ScreenQuestionCard", () => {
  it("shows multi-select options as checkboxes with their ticks", () => {
    const keys = vi.fn();
    const { container } = render(<ScreenQuestionCard dialog={multi} actions={{ keys, openTerminal: () => {} }} />);
    const options = container.querySelectorAll(".wbc-q-option:not(.is-other)");
    expect(options).toHaveLength(4);
    expect(container.querySelectorAll(".wbc-q-option .wbc-check")).toHaveLength(5);
    expect(options[0]!.classList.contains("is-on")).toBe(true);
    expect(options[1]!.classList.contains("is-on")).toBe(false);
    expect(screen.getByText("Recommended")).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Toppings" }).getAttribute("aria-selected")).toBe("true");
  });

  it("toggles an option by moving the cursor to it and pressing Enter", () => {
    const keys = vi.fn();
    render(<ScreenQuestionCard dialog={multi} actions={{ keys, openTerminal: () => {} }} />);
    fireEvent.click(screen.getByText("Olive"));
    expect(keys).toHaveBeenLastCalledWith(["down", "down", "enter"]);
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(keys).toHaveBeenLastCalledWith(["down", "down", "down", "down", "down", "enter"]);
    fireEvent.click(screen.getByRole("tab", { name: "Size" }));
    expect(keys).toHaveBeenLastCalledWith(["right"]);
  });

  it("types a free answer on the Type something else row", () => {
    const keys = vi.fn();
    const { container } = render(<ScreenQuestionCard dialog={multi} actions={{ keys, openTerminal: () => {} }} />);
    const input = container.querySelector(".wbc-q-option.is-other input")!;
    fireEvent.change(input, { target: { value: "anchovy" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(keys).toHaveBeenLastCalledWith(["down", "down", "down", "down", "enter", "text:anchovy", "enter"]);
  });

  it("moves the cursor on a single-select click and answers on Next", () => {
    const keys = vi.fn();
    const single: ChatDialog = {
      kind: "question",
      title: "Which color do you want?",
      lines: [],
      tabs: tabs(0, []),
      options: [
        { key: "1", label: "Red", selected: true },
        { key: "2", label: "Green", selected: false },
        { key: "3", label: "Blue", selected: false },
        { key: "4", label: "Type something else", selected: false },
      ],
    };
    render(<ScreenQuestionCard dialog={single} actions={{ keys, openTerminal: () => {} }} />);
    fireEvent.click(screen.getByText("Green"));
    expect(keys).toHaveBeenLastCalledWith(["down"]);
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(keys).toHaveBeenLastCalledWith(["enter"]);
  });

  it("answers a single-select question with typed text on Next", () => {
    const keys = vi.fn();
    const single: ChatDialog = {
      kind: "question",
      title: "Which color do you want?",
      lines: [],
      tabs: tabs(0, []),
      options: [
        { key: "1", label: "Red", selected: true },
        { key: "2", label: "Green", selected: false },
        { key: "3", label: "Type something else", selected: false },
      ],
    };
    const { container } = render(<ScreenQuestionCard dialog={single} actions={{ keys, openTerminal: () => {} }} />);
    const input = container.querySelector(".wbc-q-option.is-other input")!;
    fireEvent.change(input, { target: { value: "Purple" } });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(keys).toHaveBeenLastCalledWith(["down", "down", "text:Purple", "enter"]);
  });

  it("answers an agy question with Write-in: Enter, the text, Enter", () => {
    const keys = vi.fn();
    const agy: ChatDialog = {
      kind: "question",
      title: "Pick a color",
      lines: [],
      tabs: [
        { label: "Q1", active: true, done: false },
        { label: "Q2", active: false, done: false },
      ],
      options: [
        { key: "1", label: "Red", selected: true },
        { key: "2", label: "Green", selected: false },
        { key: "3", label: "Write-in...", selected: false },
      ],
    };
    const { container } = render(
      <ChatAgentContext.Provider value={AGY_AGENT}>
        <ScreenQuestionCard dialog={agy} actions={{ keys, openTerminal: () => {} }} />
      </ChatAgentContext.Provider>,
    );
    expect(screen.getByText("Antigravity asks")).toBeTruthy();
    fireEvent.click(screen.getByText("Green"));
    expect(keys).toHaveBeenLastCalledWith(["down"]);
    const input = container.querySelector(".wbc-q-option.is-other input")!;
    fireEvent.change(input, { target: { value: "Purple" } });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(keys).toHaveBeenLastCalledWith(["down", "down", "enter", "text:Purple", "enter"]);
  });

  it("submits on the review step", () => {
    const keys = vi.fn();
    const review: ChatDialog = {
      kind: "question",
      title: "Review your answers",
      lines: [],
      tabs: tabs(3, [0, 1, 2]),
      options: [
        { key: "1", label: "Submit answers", selected: true },
        { key: "2", label: "Cancel", selected: false },
      ],
    };
    render(<ScreenQuestionCard dialog={review} actions={{ keys, openTerminal: () => {} }} />);
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    expect(keys).toHaveBeenLastCalledWith(["enter"]);
  });

  it("lists the review answers of the Submit step", () => {
    const review: ChatDialog = {
      kind: "question",
      title: "Review your answers",
      lines: [],
      tabs: tabs(3, [1, 2]),
      body: ["Color:     Not answered", "Toppings:  Cheese (Recommended), anchovy", "Size:      medium"],
      options: [
        { key: "1", label: "Submit answers", selected: true },
        { key: "2", label: "Cancel", selected: false },
      ],
    };
    const { container } = render(<ScreenQuestionCard dialog={review} actions={{ keys: vi.fn(), openTerminal: () => {} }} />);
    const pairs = container.querySelectorAll(".wbc-q-review-pair");
    expect(pairs).toHaveLength(3);
    expect(pairs[0]!.querySelector(".wbc-q-review-none")!.textContent).toBe("Not answered");
    expect(pairs[1]!.textContent).toBe("Toppings→ Cheese (Recommended), anchovy");
    expect(screen.getByText("Submit answers")).toBeTruthy();
  });
});
