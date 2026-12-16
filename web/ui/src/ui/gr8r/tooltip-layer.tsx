import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, ReactElement } from "react";
import { createPortal } from "react-dom";

export interface TipRect {
  left: number;
  top: number;
  right: number;
  bottom: number;
  width: number;
  height: number;
}

export interface TipViewport {
  width: number;
  height: number;
}

export const TOOLTIP_Z_INDEX = 1000;

const GAP = 6;
const SIDE_GAP = 8;
const MARGIN = 8;
const SHOW_DELAY = 350;

/* Place the tooltip around the trigger rect, flip when the preferred side
   has no room, and clamp it inside the viewport with an 8px margin. */
export function placeTooltip(
  trigger: TipRect,
  tip: Pick<TipRect, "width" | "height">,
  pos: string | null,
  viewport: TipViewport
): { left: number; top: number } {
  const vw = viewport.width;
  const vh = viewport.height;
  const { width: tipW, height: tipH } = tip;

  let left: number;
  let top: number;

  if (pos === "right") {
    left = trigger.right + SIDE_GAP;
    top = trigger.top + trigger.height / 2 - tipH / 2;
    if (left + tipW > vw - MARGIN && trigger.left - SIDE_GAP - tipW >= MARGIN) {
      left = trigger.left - SIDE_GAP - tipW;
    }
  } else if (pos === "top") {
    top = trigger.top - GAP - tipH;
    left = trigger.left + trigger.width / 2 - tipW / 2;
    if (top < MARGIN && trigger.bottom + GAP + tipH <= vh - MARGIN) {
      top = trigger.bottom + GAP;
    }
  } else {
    top = trigger.bottom + GAP;
    left = trigger.left + trigger.width / 2 - tipW / 2;
    if (top + tipH > vh - MARGIN && trigger.top - GAP - tipH >= MARGIN) {
      top = trigger.top - GAP - tipH;
    }
  }

  left = Math.min(Math.max(left, MARGIN), vw - MARGIN - tipW);
  top = Math.min(Math.max(top, MARGIN), vh - MARGIN - tipH);
  return { left, top };
}

interface TooltipState {
  trigger: HTMLElement;
  rect: TipRect;
  text: string;
  pos: string | null;
}

function isTouch(event: Event): boolean {
  return (event as PointerEvent).pointerType === "touch";
}

function showsNoText(el: Element): boolean {
  if (
    typeof getComputedStyle === "function" &&
    parseFloat(getComputedStyle(el).fontSize) === 0
  ) {
    return true;
  }
  const inner = (el as HTMLElement).innerText;
  const text = typeof inner === "string" ? inner : el.textContent ?? "";
  if (text.trim() === "") {
    return true;
  }
  if (!(el instanceof HTMLElement)) {
    return false;
  }
  const scroll = typeof el.scrollWidth === "number" ? el.scrollWidth : 0;
  const client = typeof el.clientWidth === "number" ? el.clientWidth : 0;
  return scroll > client;
}

function resolveTip(el: Element): string | null {
  const tip = el.getAttribute("data-tip");
  if (tip && tip.trim()) {
    return tip;
  }
  const compact = el.getAttribute("data-tip-compact");
  if (compact && compact.trim() && showsNoText(el)) {
    return compact;
  }
  return null;
}

function tipOf(target: EventTarget | null): HTMLElement | null {
  if (!(target instanceof Element)) {
    return null;
  }
  for (let el: Element | null = target; el; el = el.parentElement) {
    if (el instanceof HTMLElement && resolveTip(el)) {
      return el;
    }
  }
  return null;
}

function focusedByKeyboard(el: HTMLElement): boolean {
  try {
    return el.matches(":focus-visible");
  } catch {
    return true;
  }
}

function showPopover(el: HTMLElement): void {
  if (typeof el.showPopover !== "function") {
    return;
  }
  try {
    el.showPopover();
  } catch {
    // jsdom or an engine that rejects popover calls: keep fixed positioning.
  }
}

function hidePopover(el: HTMLElement): void {
  if (typeof el.hidePopover !== "function") {
    return;
  }
  try {
    el.hidePopover();
  } catch {
    // Ignore when the popover is not showing or the engine lacks support.
  }
}

function isDialogOpenMutation(mutation: MutationRecord): boolean {
  return (
    mutation.type === "attributes" &&
    mutation.attributeName === "open" &&
    mutation.target instanceof Element &&
    mutation.target.tagName.toLowerCase() === "dialog" &&
    mutation.target.hasAttribute("open")
  );
}

export function TooltipLayer(): ReactElement | null {
  const [state, setState] = useState<TooltipState | null>(null);
  const stateRef = useRef<TooltipState | null>(null);
  const timerRef = useRef<number | null>(null);
  const pendingRef = useRef<HTMLElement | null>(null);
  const tipRef = useRef<HTMLDivElement | null>(null);
  const [position, setPosition] = useState<{ left: number; top: number } | null>(
    null
  );

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    pendingRef.current = null;
  }, []);

  const hide = useCallback(() => {
    clearTimer();
    stateRef.current = null;
    setState(null);
    setPosition(null);
  }, [clearTimer]);

  const show = useCallback((el: HTMLElement) => {
    const text = resolveTip(el);
    if (!text || !el.isConnected) {
      return;
    }
    const next: TooltipState = {
      trigger: el,
      rect: el.getBoundingClientRect(),
      text,
      pos: el.getAttribute("data-tip-pos"),
    };
    stateRef.current = next;
    setState(next);
    setPosition(null);
  }, []);

  useEffect(() => {
    const schedule = (el: HTMLElement) => {
      clearTimer();
      pendingRef.current = el;
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null;
        if (pendingRef.current !== el) {
          return;
        }
        pendingRef.current = null;
        show(el);
      }, SHOW_DELAY);
    };

    const onPointerOver = (event: PointerEvent) => {
      if (isTouch(event)) {
        return;
      }
      const el = tipOf(event.target);
      if (!el) {
        return;
      }
      if (stateRef.current?.trigger === el || pendingRef.current === el) {
        return;
      }
      schedule(el);
    };

    const onPointerOut = (event: PointerEvent) => {
      if (isTouch(event)) {
        return;
      }
      const related =
        event.relatedTarget instanceof Node ? event.relatedTarget : null;
      const target = event.target;
      const current = stateRef.current;
      if (current && target instanceof Node && current.trigger.contains(target)) {
        if (related && current.trigger.contains(related)) {
          return;
        }
        hide();
        return;
      }
      const pending = pendingRef.current;
      if (pending && target instanceof Node && pending.contains(target)) {
        if (related && pending.contains(related)) {
          return;
        }
        clearTimer();
      }
    };

    const onFocusIn = (event: FocusEvent) => {
      if (isTouch(event)) {
        return;
      }
      const el = tipOf(event.target);
      if (!el || !focusedByKeyboard(el)) {
        return;
      }
      if (stateRef.current?.trigger === el || pendingRef.current === el) {
        return;
      }
      schedule(el);
    };

    const onFocusOut = (event: FocusEvent) => {
      if (isTouch(event)) {
        return;
      }
      const related =
        event.relatedTarget instanceof Node ? event.relatedTarget : null;
      const target = event.target;
      const current = stateRef.current;
      if (current && target instanceof Node && current.trigger.contains(target)) {
        if (related && current.trigger.contains(related)) {
          return;
        }
        hide();
        return;
      }
      const pending = pendingRef.current;
      if (pending && target instanceof Node && pending.contains(target)) {
        if (related && pending.contains(related)) {
          return;
        }
        clearTimer();
      }
    };

    const onPointerDown = () => {
      hide();
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        hide();
      }
    };

    const onScroll = (event: Event) => {
      const current = stateRef.current;
      if (!current) {
        return;
      }
      const target = event.target;
      if (
        target === document ||
        target === window ||
        target instanceof Window ||
        (target instanceof Node && target.contains(current.trigger))
      ) {
        hide();
      }
    };

    const onResize = () => {
      hide();
    };

    document.addEventListener("pointerover", onPointerOver);
    document.addEventListener("pointerout", onPointerOut);
    document.addEventListener("focusin", onFocusIn);
    document.addEventListener("focusout", onFocusOut);
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", onScroll, { capture: true, passive: true });
    document.addEventListener("scroll", onScroll, { capture: true, passive: true });
    window.addEventListener("resize", onResize);

    const bodyObserver = new MutationObserver((mutations) => {
      if (mutations.some(isDialogOpenMutation)) {
        hide();
        return;
      }
      if (stateRef.current && !stateRef.current.trigger.isConnected) {
        hide();
        return;
      }
      if (pendingRef.current && !pendingRef.current.isConnected) {
        clearTimer();
      }
    });
    bodyObserver.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ["open"],
    });

    return () => {
      document.removeEventListener("pointerover", onPointerOver);
      document.removeEventListener("pointerout", onPointerOut);
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("focusout", onFocusOut);
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", onScroll, { capture: true });
      document.removeEventListener("scroll", onScroll, { capture: true });
      window.removeEventListener("resize", onResize);
      bodyObserver.disconnect();
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
    };
  }, [clearTimer, hide, show]);

  const trigger = state?.trigger;

  useEffect(() => {
    if (!trigger) {
      return undefined;
    }
    const observer = new MutationObserver(() => {
      if (!trigger.isConnected) {
        hide();
        return;
      }
      const text = resolveTip(trigger);
      if (!text) {
        hide();
        return;
      }
      const pos = trigger.getAttribute("data-tip-pos");
      const current = stateRef.current;
      if (!current || current.trigger !== trigger) {
        return;
      }
      const next: TooltipState = { ...current, text, pos };
      stateRef.current = next;
      setState(next);
    });
    observer.observe(trigger, {
      attributes: true,
      attributeFilter: ["data-tip", "data-tip-compact", "data-tip-pos"],
    });
    return () => observer.disconnect();
  }, [trigger, hide]);

  useLayoutEffect(() => {
    const tip = tipRef.current;
    if (!state || !tip) {
      return undefined;
    }
    showPopover(tip);
    const tipRect = tip.getBoundingClientRect();
    setPosition(
      placeTooltip(
        state.rect,
        { width: tipRect.width, height: tipRect.height },
        state.pos,
        { width: window.innerWidth, height: window.innerHeight }
      )
    );
    return () => {
      hidePopover(tip);
    };
  }, [state]);

  if (!state) {
    return null;
  }

  const style: CSSProperties = {
    position: "fixed",
    zIndex: TOOLTIP_Z_INDEX,
    left: position ? `${position.left}px` : "0px",
    top: position ? `${position.top}px` : "0px",
    visibility: position ? "visible" : "hidden",
  };

  return createPortal(
    <div
      ref={tipRef}
      role="tooltip"
      popover="manual"
      className="tooltip-layer"
      style={style}
    >
      {state.text}
    </div>,
    document.body
  );
}
