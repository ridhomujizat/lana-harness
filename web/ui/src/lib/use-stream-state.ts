import { useCallback, useEffect, useRef, useState } from "react";

// Show the first chunk immediately, then publish at most once per 64 ms.
// Every delta is applied in order, even when multiple chunks share a paint.
// A replacement (reset, retry, new session) supersedes any pending paint.
export function useStreamState<T extends string | unknown[]>(initial: T) {
  const [value, publish] = useState(initial);
  const latest = useRef(initial);
  const timer = useRef<number | undefined>(undefined);
  const nextPaint = useRef(0);

  const update = useCallback((change: T | ((current: T) => T), batch = true) => {
    const delta = typeof change === "function";
    latest.current = delta ? change(latest.current) : change;
    const paint = () => {
      timer.current = undefined;
      nextPaint.current = delta && batch ? performance.now() + 64 : 0;
      publish(latest.current);
    };
    if (delta && batch) {
      if (timer.current !== undefined) return;
      const wait = nextPaint.current - performance.now();
      if (wait > 0) {
        timer.current = window.setTimeout(paint, wait);
        return;
      }
    }
    window.clearTimeout(timer.current);
    paint();
  }, []);

  useEffect(() => () => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    nextPaint.current = 0;
  }, []);
  return [value, update] as const;
}
