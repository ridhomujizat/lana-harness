import { memo, useEffect, useRef, useState, type PointerEvent, type ReactNode, type RefObject, type UIEventHandler } from "react";

interface ScrollProps {
  ref: RefObject<HTMLDivElement | null>;
  stick: RefObject<boolean>;
  className: string;
  onScroll: UIEventHandler<HTMLDivElement>;
  children: ReactNode;
}

export function PromptScroll({ ref, stick, className, onScroll, children }: ScrollProps) {
  return (
    <div className="prompt-frame">
      <div ref={ref} className={className} onScroll={onScroll}>{children}</div>
      <PromptRail scrollRef={ref} stick={stick} />
    </div>
  );
}

const inset = 16;

// Read only the few rows needed to locate the reading position. The last
// prompt owns the bottom, even when its answer is shorter than the viewport.
function currentPrompt(box: HTMLElement, rows: HTMLElement[]) {
  if (box.scrollHeight - box.scrollTop - box.clientHeight <= 2) return rows.length - 1;
  const top = box.getBoundingClientRect().top + inset + 1;
  let low = 0;
  let high = rows.length;
  while (low < high) {
    const mid = (low + high) >>> 1;
    if (rows[mid]!.getBoundingClientRect().top <= top) low = mid + 1;
    else high = mid;
  }
  return Math.max(0, low - 1);
}

const PromptRail = memo(function PromptRail({ scrollRef, stick: stickRef }: {
  scrollRef: ScrollProps["ref"];
  stick: ScrollProps["stick"];
}) {
  const [prompts, setPrompts] = useState<HTMLElement[]>([]);
  useEffect(() => {
    const box = scrollRef.current;
    if (!box) return;
    let rows: HTMLElement[] = [];
    // A resize only affects whether the control is needed. It does not
    // require looking up the reader's position in the transcript.
    let shown: HTMLElement[] | null = null;
    const checkOverflow = () => {
      const next = rows.length > 1 && box.clientHeight > 0 && box.scrollHeight > box.clientHeight + 2
        ? rows : null;
      if (next !== shown) {
        shown = next;
        setPrompts(next ?? []);
      }
    };
    // Watch row insertions, never text mutations within a streamed answer.
    const resize = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(checkOverflow);
    const refresh = () => {
      const column = box.firstElementChild;
      mutations.disconnect();
      mutations.observe(box, { childList: true });
      if (column) mutations.observe(column, { childList: true });
      resize?.disconnect();
      rows = Array.from(box.querySelectorAll<HTMLElement>("[data-chat-prompt]"));
      if (rows.length > 1) {
        resize?.observe(box);
        if (column) resize?.observe(column);
      }
      checkOverflow();
    };
    const mutations = new MutationObserver((records) => {
      for (const record of records) {
        if (record.target === box || [...record.addedNodes, ...record.removedNodes].some((node) =>
          node instanceof Element && (node.hasAttribute("data-chat-prompt") || node.querySelector("[data-chat-prompt]"))
        )) {
          refresh();
          break;
        }
      }
    });
    const initial = window.setTimeout(refresh, 0);
    return () => {
      window.clearTimeout(initial);
      mutations.disconnect();
      resize?.disconnect();
    };
  }, [scrollRef]);

  return prompts.length > 1 ? <PromptSlider scrollRef={scrollRef} stickRef={stickRef} prompts={prompts} /> : null;
});

function markPosition(mark: number, marks: number) {
  return ((mark + 0.5) * 100 / marks) + "%";
}

function PromptSlider({ scrollRef, stickRef, prompts }: {
  scrollRef: ScrollProps["ref"];
  stickRef: ScrollProps["stick"];
  prompts: HTMLElement[];
}) {
  const [active, setActive] = useState(0);
  // Several short prompts can share the same clamped scroll position at the
  // bottom. Keep the chosen one until the reader actually moves.
  const chosen = useRef<{ row: HTMLElement; top: number; index: number } | null>(null);
  const [preview, setPreview] = useState<number | null>(null);

  const [over, setOver] = useState(false);
  const [focused, setFocused] = useState(false);
  const engaged = over || focused;
  const count = prompts.length;
  // Bound visual density even for long transcripts. Pointer and keyboard
  // navigation still address every loaded prompt.
  const marks = Math.min(count, 16);
  const pitch = 100 / marks + "%";
  const position = (i: number) => markPosition(Math.floor((i + 0.5) * marks / count), marks);

  const railRef = useRef<HTMLDivElement>(null);

  // Streaming also scrolls the pane. Only show the rail after a user gesture
  // followed by actual movement. Keep ordinary scrolling outside React.
  useEffect(() => {
    const box = scrollRef.current;
    const rail = railRef.current;
    if (!box || !rail) return;
    let until = 0;
    let lastMark = -1;
    let timer: number | undefined;
    const intent = () => { until = performance.now() + 400; };
    const key = (event: KeyboardEvent) => {
      if (["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(event.key)) intent();
    };
    const reveal = () => {
      const now = performance.now();
      if (now >= until) return;
      // Include momentum, but don't let automatic bottom pinning extend it.
      if (!stickRef.current) until = now + 400;
      const range = box.scrollHeight - box.clientHeight;
      if (range <= 0) return;
      const progress = Math.max(0, Math.min(1, box.scrollTop / range));
      const mark = Math.min(marks - 1, Math.floor(progress * marks));
      if (mark !== lastMark) {
        lastMark = mark;
        rail.style.setProperty("--reading", markPosition(mark, marks));
      }
      if (timer === undefined) rail.dataset.scrolling = "";
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        delete rail.dataset.scrolling;
      }, 1100);
    };
    box.addEventListener("wheel", intent, { passive: true });
    box.addEventListener("touchmove", intent, { passive: true });
    box.addEventListener("pointerdown", intent);
    box.addEventListener("keydown", key);
    box.addEventListener("scroll", reveal, { passive: true });
    return () => {
      window.clearTimeout(timer);
      box.removeEventListener("wheel", intent);
      box.removeEventListener("touchmove", intent);
      box.removeEventListener("pointerdown", intent);
      box.removeEventListener("keydown", key);
      box.removeEventListener("scroll", reveal);
    };
  }, [scrollRef, stickRef, marks]);

  // Only locate individual prompts while the navigator is in use.
  useEffect(() => {
    const box = scrollRef.current;
    if (!engaged || !box) return;
    let timer: number | undefined;
    const sync = () => {
      const selected = chosen.current;
      if (selected && prompts[selected.index] === selected.row && Math.abs(selected.top - box.scrollTop) < 1) return;
      chosen.current = null;
      setActive(currentPrompt(box, prompts));
    };
    const schedule = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(sync, 100);
    };
    sync();
    box.addEventListener("scroll", schedule, { passive: true });
    return () => {
      box.removeEventListener("scroll", schedule);
      window.clearTimeout(timer);
    };
  }, [engaged, prompts, scrollRef]);

  const index = Math.min(active, count - 1);
  const hovered = Math.min(preview ?? index, count - 1);
  const previewTop = position(hovered);
  const label = (i: number) => prompts[i]?.dataset.chatPrompt || "Attachment";
  function jump(i: number) {
    const box = scrollRef.current;
    const row = prompts[i];
    if (!box || !row) return;
    const target = box.scrollTop + row.getBoundingClientRect().top - box.getBoundingClientRect().top - inset;
    const limit = box.scrollHeight - box.clientHeight;
    stickRef.current = target >= limit - 1;
    // Zero would trigger history pagination in the room timeline.
    const top = Math.min(limit, Math.max(1, target));
    chosen.current = { row, top, index: i };
    setActive(i);
    box.scrollTop = top;
  }
  function point(e: PointerEvent<HTMLDivElement>) {
    const rect = e.currentTarget.getBoundingClientRect();
    const i = Math.max(0, Math.min(count - 1, Math.floor((e.clientY - rect.top) * count / Math.max(1, rect.height))));
    setPreview(i);
    return i;
  }
  return (
    <div
      ref={railRef}
      className="prompt-rail"
      data-engaged={engaged || undefined}
      role="slider"
      aria-label="Jump to prompt"
      aria-orientation="vertical"
      aria-valuemin={1}
      aria-valuemax={count}
      aria-valuenow={index + 1}
      aria-valuetext={`${index + 1} of ${count}: ${label(index)}`}
      tabIndex={0}
      style={{ height: marks * 14 }}
      onFocus={() => setFocused(true)}
      onBlur={() => setFocused(false)}
      onWheel={(event) => {
        const box = scrollRef.current;
        if (box && !event.ctrlKey) box.scrollTop += event.deltaY;
      }}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        // Pointer navigation must not leave the slider keyboard-focused.
        e.preventDefault();
        setOver(true);
        e.currentTarget.setPointerCapture(e.pointerId);
        jump(point(e));
      }}
      onPointerMove={(e) => {
        // Revealing the rail under a stationary cursor can fire pointerenter.
        // Only intentional movement should keep it visible past the timeout.
        if (!over) setOver(true);
        const i = point(e);
        if (e.currentTarget.hasPointerCapture(e.pointerId) && i !== preview) jump(i);
      }}
      onPointerLeave={() => { setOver(false); setPreview(null); }}
      onPointerCancel={() => { setOver(false); setPreview(null); }}
      onPointerUp={(e) => { if (e.pointerType !== "mouse") { setOver(false); setPreview(null); } }}
      onKeyDown={(e) => {
        const keys: Record<string, number> = {
          ArrowUp: index - 1, ArrowDown: index + 1, Home: 0, End: count - 1,
          PageUp: index - 5, PageDown: index + 5,
        };
        const next = Object.hasOwn(keys, e.key) ? keys[e.key] : undefined;
        if (next === undefined) return;
        e.preventDefault();
        e.stopPropagation();
        setPreview(null);
        jump(Math.max(0, Math.min(next, count - 1)));
      }}
    >
      <span
        className="prompt-track"
        style={{ backgroundSize: `100% ${pitch}, 100% ${pitch}, calc(100% - 2px) ${pitch}` }}
      />
      {engaged && <span className="prompt-active" style={{ top: position(index) }} />}
      {(preview !== null || focused) && (
        <span key={previewTop} className="prompt-peek" aria-hidden="true" style={{ top: previewTop }}>
          <span className="prompt-excerpt" dir="auto">{label(hovered)}</span>
          <span className="prompt-count">{hovered + 1} / {count}</span>
        </span>
      )}
    </div>
  );
}
