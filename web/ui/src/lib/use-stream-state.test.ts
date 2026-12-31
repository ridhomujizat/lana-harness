import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useStreamState } from "./use-stream-state";

describe("stream updates", () => {
  beforeEach(() => { vi.useFakeTimers(); });
  afterEach(() => { vi.useRealTimers(); });

  it("shows the first delta immediately and publishes the whole burst in order", () => {
    const { result } = renderHook(() => useStreamState<string>(""));
    const update = result.current[1];
    act(() => {
      update((s) => s + "a");
      update((s) => s + "b");
      update((s) => s + "c");
    });
    expect(result.current[0]).toBe("a");
    act(() => { vi.advanceTimersByTime(64); });
    expect(result.current[0]).toBe("abc");
  });

  it("never resurrects old text on reset and cancels timers on unmount", () => {
    const { result, unmount } = renderHook(() => useStreamState<string>(""));
    const update = result.current[1];
    act(() => {
      update(() => "old");
      update((s) => s + " tail");
      update("");
      update(() => "new");
    });
    expect(result.current[0]).toBe("new");
    act(() => { vi.advanceTimersByTime(100); });
    expect(result.current[0]).toBe("new");
    act(() => {
      update(() => "next");
      update(() => "pending");
    });
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("includes pending items when an urgent event arrives", () => {
    const { result } = renderHook(() => useStreamState<string[]>([]));
    const update = result.current[1];
    act(() => {
      update(() => ["a"]);
      update((items) => [...items, "b"]);
      update((items) => [...items, "tool"], false);
    });
    expect(result.current[0]).toEqual(["a", "b", "tool"]);
    expect(vi.getTimerCount()).toBe(0);
  });
});
