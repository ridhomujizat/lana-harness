import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createDragHover } from "./drag-hover";

describe("createDragHover", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("stays on while dragover repeats and moving between children", () => {
    const set = vi.fn();
    const hover = createDragHover(set, 100);
    const parent = document.createElement("div");
    const child = document.createElement("span");
    parent.appendChild(child);

    hover.over();
    hover.leave(parent, child);
    vi.advanceTimersByTime(80);
    hover.over();
    vi.advanceTimersByTime(80);
    expect(set.mock.calls).toEqual([[true]]);
  });

  it("goes off when the pointer leaves the target", () => {
    const set = vi.fn();
    const hover = createDragHover(set, 100);
    const parent = document.createElement("div");
    hover.over();
    hover.leave(parent, document.body);
    expect(set.mock.calls).toEqual([[true], [false]]);
  });

  it("goes off when dragleave has no related target (left the window)", () => {
    const set = vi.fn();
    const hover = createDragHover(set, 100);
    hover.over();
    hover.leave(document.createElement("div"), null);
    expect(set).toHaveBeenLastCalledWith(false);
  });

  it("goes off by itself when the drag ends without dragleave or drop", () => {
    const set = vi.fn();
    const hover = createDragHover(set, 100);
    hover.over();
    vi.advanceTimersByTime(99);
    expect(set).toHaveBeenLastCalledWith(true);
    vi.advanceTimersByTime(1);
    expect(set).toHaveBeenLastCalledWith(false);
  });

  it("drop ends it once", () => {
    const set = vi.fn();
    const hover = createDragHover(set, 100);
    hover.over();
    hover.end();
    hover.end();
    vi.advanceTimersByTime(200);
    expect(set.mock.calls).toEqual([[true], [false]]);
  });
});
