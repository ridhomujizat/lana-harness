import { useCallback, useEffect, useRef, useState } from "react";

import { Ic } from "../ui/icons";
import { KEY_SEQUENCES, ctrlKey } from "./workbench-model";
import type { SendInput } from "./workbench-term";

/* The key bar under a terminal: the phone's bottom bar and, on touch devices
   only, the desktop pane's bar. One list and one label map for both. */
const KEY_BAR_KEYS = ["esc", "tab", "ctrl", "^C", "up", "down", "left", "right", "/"];

const KEY_LABELS: Record<string, string> = {
  up: "↑",
  down: "↓",
  left: "←",
  right: "→",
  "^C": "⌃C",
};

const KEY_ARIA: Record<string, string> = {
  "^C": "Control-C",
  up: "Arrow up",
  down: "Arrow down",
  left: "Arrow left",
  right: "Arrow right",
  "/": "Slash",
};

const COARSE_POINTER_QUERY = "(pointer: coarse)";

export interface TermKeyBarProps {
  ctrl: boolean;
  onKey: (key: string) => void;
  keyboard: boolean;
  onToggleKeyboard: () => void;
  /* The pane adds "is-pane" to scope its layout overrides. */
  className?: string;
}

export function TermKeyBar({ ctrl, onKey, keyboard, onToggleKeyboard, className }: TermKeyBarProps) {
  return (
    <div className={"wb-keybar" + (className ? " " + className : "")}>
      <div className="wb-keybar-keys">
        {KEY_BAR_KEYS.map((k) => (
          <button
            key={k}
            type="button"
            className={k === "ctrl" && ctrl ? "is-on" : ""}
            aria-label={KEY_ARIA[k]}
            /* Keep the terminal focused so the on-screen keyboard stays up. */
            onMouseDown={(e) => e.preventDefault()}
            onPointerDown={(e) => e.preventDefault()}
            onClick={() => onKey(k)}
          >
            {KEY_LABELS[k] ?? k}
          </button>
        ))}
      </div>
      <button
        type="button"
        className="wb-keybar-done"
        aria-label={keyboard ? "Hide keyboard" : "Show keyboard"}
        onMouseDown={(e) => e.preventDefault()}
        onPointerDown={(e) => e.preventDefault()}
        onClick={onToggleKeyboard}
      >
        <Ic name={keyboard ? "keyboard-off" : "keyboard"} size={16} />
      </button>
    </div>
  );
}

/* The sticky ctrl state and the refs the terminal fills (send, input
   transform, keyboard focus). `active` is false while the bar is not shown. */
export function useTermKeys(active = true) {
  const [ctrl, setCtrl] = useState(false);
  const sendRef = useRef<SendInput | null>(null);
  const transformRef = useRef<((data: string) => string) | null>(null);
  const keyboardRef = useRef<{ focus: () => void; blur: () => void } | null>(null);

  useEffect(() => {
    transformRef.current =
      active && ctrl
        ? (data) => {
            setCtrl(false);
            return ctrlKey(data);
          }
        : null;
  }, [active, ctrl]);

  /* Sticky ctrl resets when the bar goes away, so it never leaks into a later
     keystroke. */
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- the bar going away resets the sticky modifier
    if (!active) setCtrl(false);
  }, [active]);

  useEffect(
    () => () => {
      transformRef.current = null;
    },
    []
  );

  const key = useCallback((k: string) => {
    if (k === "ctrl") {
      setCtrl((v) => !v);
      return;
    }
    sendRef.current?.(KEY_SEQUENCES[k] ?? k);
  }, []);

  return { ctrl, key, sendRef, transformRef, keyboardRef };
}

/* True on a coarse pointer (touch): an iPad gets the key bar, a mouse does
   not. A missing matchMedia (jsdom) counts as fine. */
export function useCoarsePointer(): boolean {
  const read = () =>
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia(COARSE_POINTER_QUERY).matches;
  const [coarse, setCoarse] = useState(read);
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const query = window.matchMedia(COARSE_POINTER_QUERY);
    const update = () => setCoarse(query.matches);
    if (typeof query.addEventListener === "function") {
      query.addEventListener("change", update);
      return () => query.removeEventListener("change", update);
    }
    query.addListener?.(update);
    return () => query.removeListener?.(update);
  }, []);
  return coarse;
}

export interface PaneKeyBarState {
  coarse: boolean;
  focused: boolean;
  chat: boolean;
  hasSession: boolean;
  exited: boolean;
  mode: "control" | "view";
}

/* The pane shows the key bar only for the focused terminal of a live session
   we control, on a touch device. */
export function paneKeyBarVisible({ coarse, focused, chat, hasSession, exited, mode }: PaneKeyBarState): boolean {
  return coarse && focused && !chat && hasSession && !exited && mode === "control";
}
