import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PromptScroll } from "./prompt-scroll";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function setup(count: number) {
  const ref = createRef<HTMLDivElement>();
  const stick = { current: true };
  const prompts = (n: number) => (
    <PromptScroll ref={ref} stick={stick} className="test" onScroll={() => {}}>
      <div>
        {Array.from({ length: n }, (_, i) => <div key={i} data-chat-prompt={"Message " + (i + 1)} />)}
        <div>Answer</div>
      </div>
    </PromptScroll>
  );
  const rendered = render(prompts(count));
  const box = ref.current!;
  Object.defineProperties(box, { scrollHeight: { value: 30000 }, clientHeight: { value: 300 } });
  const rows = Array.from(box.querySelectorAll<HTMLElement>("[data-chat-prompt]"));
  const reads = vi.fn();
  rows.forEach((row, i) => {
    row.getBoundingClientRect = () => {
      reads();
      return { top: i * 300 + 24 - box.scrollTop } as DOMRect;
    };
  });
  return { ...rendered, prompts, box, rows, stick, reads };
}

async function getRail() {
  // The rail mounts from a timer. Let it fire inside act, so its listeners are attached too.
  await act(async () => { await new Promise((done) => setTimeout(done, 0)); });
  const rail = await screen.findByRole("slider");
  rail.hasPointerCapture = () => false;
  return rail;
}

describe("prompt navigation", () => {
  it("reveals on manual scroll only and fades after the last movement", async () => {
    const { box, reads } = setup(80);
    const rail = await getRail();
    vi.useFakeTimers();
    box.scrollTop = 29700;
    fireEvent.scroll(box);
    expect(rail.hasAttribute("data-scrolling")).toBe(false);
    fireEvent.wheel(box, { deltaY: -20 });
    expect(rail.hasAttribute("data-scrolling")).toBe(false);
    box.scrollTop = 14850;
    fireEvent.scroll(box);
    expect(rail.style.getPropertyValue("--reading")).toBe("53.125%");
    box.scrollTop += 10;
    fireEvent.scroll(box);
    expect(rail.style.getPropertyValue("--reading")).toBe("53.125%");
    fireEvent.pointerEnter(rail);
    expect(rail.hasAttribute("data-engaged")).toBe(false);
    act(() => { vi.advanceTimersByTime(900); });
    fireEvent.touchMove(box);
    box.scrollTop = 500;
    fireEvent.scroll(box);
    act(() => { vi.advanceTimersByTime(1000); });
    expect(rail.hasAttribute("data-scrolling")).toBe(true);
    expect(reads).not.toHaveBeenCalled();
    fireEvent.pointerMove(rail, { clientY: 0 });
    act(() => { vi.advanceTimersByTime(200); });
    expect(rail.hasAttribute("data-scrolling")).toBe(false);
    expect(rail.hasAttribute("data-engaged")).toBe(true);
    fireEvent.pointerLeave(rail);
    expect(rail.hasAttribute("data-engaged")).toBe(false);
    fireEvent.scroll(box);
    expect(rail.hasAttribute("data-scrolling")).toBe(false);
  });

  it("tracks a long thread without creating a button per message or scanning every row", async () => {
    const { box, reads, stick } = setup(100);
    const rail = await getRail();
    expect(rail.children.length).toBeLessThan(6);
    expect(rail.getAttribute("aria-valuemax")).toBe("100");
    expect(rail.querySelector(".prompt-active")).toBeNull();
    vi.useFakeTimers();
    box.scrollTop = 15010;
    for (let i = 0; i < 20; i++) fireEvent.scroll(box);
    act(() => { vi.advanceTimersByTime(250); });
    expect(reads).not.toHaveBeenCalled();
    fireEvent.focus(rail);
    expect(rail.getAttribute("aria-valuenow")).toBe("51");
    vi.useRealTimers();
    expect(reads.mock.calls.length).toBeLessThan(10);
    fireEvent.keyDown(rail, { key: "ArrowUp" });
    expect(box.scrollTop).toBe(14708);
    expect(stick.current).toBe(false);
    fireEvent.keyDown(rail, { key: "End" });
    expect(stick.current).toBe(true);
  });

  it("stops tracking on leave, cancels pending reads, and catches up on re-entry", async () => {
    const { box, reads } = setup(20);
    const rail = await getRail();
    vi.useFakeTimers();
    fireEvent.pointerMove(rail, { clientY: 0 });
    expect(rail.querySelector(".prompt-active")).toBeTruthy();
    reads.mockClear();
    box.scrollTop = 3010;
    fireEvent.scroll(box);
    fireEvent.pointerLeave(rail);
    fireEvent.scroll(box);
    act(() => { vi.advanceTimersByTime(200); });
    expect(reads).not.toHaveBeenCalled();
    expect(rail.querySelector(".prompt-active")).toBeNull();
    fireEvent.pointerMove(rail, { clientY: 0 });
    expect(rail.getAttribute("aria-valuenow")).toBe("11");
    fireEvent.pointerCancel(rail);
    expect(rail.querySelector(".prompt-active")).toBeNull();
  });

  it("keeps keyboard navigation usable when short replies share the bottom position", async () => {
    const { box, rows } = setup(4);
    const rail = await getRail();
    rows[2]!.getBoundingClientRect = rows[3]!.getBoundingClientRect = () =>
      ({ top: 29900 - box.scrollTop } as DOMRect);
    fireEvent.keyDown(rail, { key: "End" });
    fireEvent.keyDown(rail, { key: "ArrowUp" });
    expect(box.scrollTop).toBe(29700);
    expect(rail.getAttribute("aria-valuenow")).toBe("3");
    fireEvent.keyDown(rail, { key: "ArrowUp" });
    expect(box.scrollTop).toBe(308);
  });

  it("previews on hover, jumps within the pane, and handles removal", async () => {
    const { box, rerender, prompts } = setup(4);
    const rail = await getRail();
    rail.getBoundingClientRect = () => ({ top: 10, height: 80 } as DOMRect);
    rail.setPointerCapture = vi.fn();
    fireEvent.pointerMove(rail, { clientY: 58 });
    expect(rail.textContent).toContain("Message 3");
    expect(box.scrollTop).toBe(0);
    fireEvent.pointerDown(rail, { clientY: 58, button: 0 });
    expect(box.scrollTop).toBe(608);
    rerender(prompts(1));
    await waitFor(() => expect(screen.queryByRole("slider")).toBeNull());
  });

  it("ignores answer text mutations and selects the last prompt at the bottom", async () => {
    const { box, reads } = setup(3);
    const rail = await getRail();
    fireEvent.pointerMove(rail, { clientY: 0 });
    reads.mockClear();
    await act(async () => {
      box.firstElementChild!.lastElementChild!.textContent = "More streamed text";
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    expect(reads).not.toHaveBeenCalled();
    box.scrollTop = 29700;
    fireEvent.scroll(box);
    await waitFor(() => expect(screen.getByRole("slider").getAttribute("aria-valuenow")).toBe("3"));
  });
});
