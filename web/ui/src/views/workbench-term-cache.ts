import { Terminal, type ITheme } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { ImageAddon } from "@xterm/addon-image";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import type { MutableRefObject } from "react";

import { LAYOUT_SETTLED, layoutAnimating } from "../app/layout-motion";
import { wbKey } from "./workbench-device";
import { attachURL, uploadWorkbenchDrops, type AttachMode } from "../api/workbench";
import { copyText, isCopyKey, osc52Text, pastedFiles } from "./workbench-clipboard";
import { dropText, openTerminalLink, takeNativeDragPaths, terminalKey, type NativeDrag } from "./workbench-model";
import { splitReplay, startsWithSizeMarker } from "./workbench-replay";
import { createIIPSizer } from "./workbench-iip";
import { createDragHover } from "./drag-hover";
import { activationAllowed, matchLinksInLine, wrappedLink, type TermLine } from "./workbench-links";

/* The Workbench terminal cache (owner report 2026-11-19: switching tabs or
   spaces remounted the pane and Claude Code's whole history scrolled past while
   it replayed).

   The Workbench keeps one live terminal per session for as long as the session
   is in the layout. The xterm.js Terminal, its addons, its attach WebSocket and
   its host <div> live here, not in a React effect; TermPane only re-parents the
   host into the pane box while it is mounted. A remount re-uses the entry, so
   the core does not attach again and no replay happens; the scrollback is kept.

   An entry that is not shown (detached from any container, hidden or zero-size)
   still receives output from the socket, but it never sends a resize message and
   never claims the pty size, and its WebGL renderer is disposed (browsers cap
   WebGL contexts at about 16) until it is shown again, falling back to the DOM
   renderer meanwhile.

   Eviction: an entry is dropped when its session leaves the layout
   (workbench.tsx prunes the cache against its live session ids), on page unload,
   and when the cache grows past MAX_CACHED_TERMS (the least recently shown entry
   goes first). A dropped session replays on its next mount, as before.

   Replay is unchanged: it runs on the first attach and on a real reconnect after
   a dropped socket (the size markers and hidden-until-drawn logic below are the
   same as the effect used to be). */

export type SendInput = (data: string) => void;

const encoder = new TextEncoder();

const TERM_FONT = "'Geist Mono', ui-monospace, SFMono-Regular, Menlo, monospace";
/* The same font list, spelled differently: setting it makes xterm measure the
   cell again and redraw its glyph atlas (it ignores an unchanged value). */
const TERM_FONT_ALT = "\"Geist Mono\", ui-monospace, SFMono-Regular, Menlo, monospace";

/* How many sessions keep a live terminal. Beyond this the least recently shown
   entry is dropped (WebGL contexts are the scarce resource). */
export const MAX_CACHED_TERMS = 16;

/* Agent TUIs (Claude Code, Codex, agy) often draw with dark-theme truecolor,
   e.g. Claude Code's lavender inline code, which is unreadable on the light
   terminal. On a light background xterm darkens any colour below WCAG AA;
   the dark terminal keeps colours as they are. */
export function minimumContrastFor(theme: ITheme): number {
  const hex = /^#([0-9a-f]{6})$/i.exec(theme.background ?? "")?.[1];
  if (!hex) return 1;
  const n = parseInt(hex, 16);
  const luma = (0.299 * (n >> 16) + 0.587 * ((n >> 8) & 255) + 0.114 * (n & 255)) / 255;
  return luma > 0.5 ? 4.5 : 1;
}

function dragHasFiles(dt: DataTransfer | null): boolean {
  return !!dt && Array.from(dt.types).includes("Files");
}

export interface TermCacheInit {
  sessionId: string;
  mode: AttachMode;
  device?: string;
  /* The session's pty process id. A restart keeps the id but changes the pid;
     that is a fresh run, so the entry is rebuilt and the core replays it (as a
     remount used to do). */
  pid: number;
  fontSize: number;
  theme: ITheme;
}

export interface TermCacheProps {
  fontSize: number;
  theme: ITheme;
  focused?: boolean;
  scrollable?: boolean;
  sessionSize?: { cols: number; rows: number };
  onFocus?: () => void;
  onOwnerChange?: (owner: boolean) => void;
  onControlLost?: () => void;
  onOpenFile?: (sessionId: string, link: string, fallback?: string) => void;
  sendRef?: MutableRefObject<SendInput | null>;
  transformRef?: MutableRefObject<((data: string) => string) | null>;
  claimRef?: MutableRefObject<(() => void) | null>;
  keyboardRef?: MutableRefObject<{ focus: () => void; blur: () => void } | null>;
}

export interface TermCacheEntry {
  readonly sessionId: string;
  readonly device?: string;
  readonly host: HTMLDivElement;
  /* Bumped every time the entry is shown; the LRU eviction key. */
  lastShown: number;
  /* True when the entry can serve this init: the same session and mode, and the
     same pty process (a restart is a new attachment). */
  matches(init: TermCacheInit): boolean;
  /* Re-parent the host into container and behave as shown. */
  attach(container: HTMLElement): void;
  /* Remove the host from its container but keep the terminal and socket alive. */
  detach(): void;
  /* Apply the latest props to the cached terminal. */
  update(props: TermCacheProps): void;
  dispose(): void;
}

function createEntry(init: TermCacheInit): TermCacheEntry {
  const { sessionId, mode, device } = init;
  const pid = init.pid;

  const host = document.createElement("div");
  host.className = "wb-xterm";

  let disposed = false;
  let attached = false;
  let opened = false;
  let shown = false;
  let socket: WebSocket | null = null;
  let retry = 0;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let resizeTimer: ReturnType<typeof setTimeout> | undefined;
  let replayTimer: ReturnType<typeof setTimeout> | undefined;
  let owner = false;
  let claimedAt = 0;
  /* Attach replay (workbench-replay.ts): while replaying, the pane takes each
     size the core marked in the replay, and its own fitting, size reports and
     following wait until the replay-end marker. */
  let replaying = false;
  let parsing = false;
  let expectFirst = false;
  let carry: Uint8Array = new Uint8Array(0);
  let gen = 0;
  let pending = 0;
  let chain: Promise<void> = Promise.resolve();
  let wasAtBottom = true;
  let dropping = false;

  /* Latest props, updated by TermPane on every render. */
  let fontSize = init.fontSize;
  let theme = init.theme;
  let sessionSize: { cols: number; rows: number } | undefined;
  let focused = false;
  let scrollable = false;
  let onFocus: (() => void) | undefined;
  let onOwnerChange: ((owner: boolean) => void) | undefined;
  let onControlLost: (() => void) | undefined;
  let onOpenFile: ((sessionId: string, link: string, fallback?: string) => void) | undefined;
  let sendRef: MutableRefObject<SendInput | null> | undefined;
  let transformRef: MutableRefObject<((data: string) => string) | null> | undefined;
  let claimRef: MutableRefObject<(() => void) | null> | undefined;
  let keyboardRef: MutableRefObject<{ focus: () => void; blur: () => void } | null> | undefined;

  let webgl: WebglAddon | null = null;
  let lastShown = ++clock;

  const term = new Terminal({
    fontFamily: TERM_FONT,
    fontSize,
    lineHeight: 1.15,
    allowTransparency: true,
    theme,
    minimumContrastRatio: minimumContrastFor(theme),
    cursorBlink: mode === "control",
    disableStdin: mode !== "control",
    scrollback: 5000,
    allowProposedApi: true,
    macOptionIsMeta: true,
    /* Option+drag selects text while a program (Claude Code, vim) has the
       mouse, as in iTerm2; Shift+drag does it on Linux. */
    macOptionClickForcesSelection: true,
    linkHandler: {
      /* A file:// OSC 8 link goes to the preview on ⌘/Ctrl+click (a tap on
         touch); everything else keeps opening in a new tab (REQ-WP-010). */
      allowNonHttpProtocols: true,
      activate: (event, uri) => {
        if (uri.startsWith("file://")) {
          if (activationAllowed(event)) onOpenFile?.(sessionId, uri);
          return;
        }
        openTerminalLink(uri);
      },
    },
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.loadAddon(new Unicode11Addon());
  term.unicode.activeVersion = "11";
  term.loadAddon(new WebLinksAddon((_e, uri) => openTerminalLink(uri)));
  /* Inline images: SIXEL (Codex) and iTerm's inline image protocol (omp, with
     PI_FORCE_IMAGE_PROTOCOL=iterm2 from the core). The addon also answers the
     DA1 and CSI 14/16 t pixel-size queries the programs send to pick a size.
     The cache can hold many terminals, so each keeps at most 32 MB of image
     data; older images give way to a placeholder. */
  term.loadAddon(new ImageAddon({ storageLimit: 32 }));
  /* term.open() runs on the first attach, when the host is in the pane box, so
     xterm measures the web font against a real layout (as the effect used to). */
  /* Spec 61 REQ-WP-010: offer the file paths on a line to the preview. The
     buffer range is 1-based and inclusive on both ends. */
  const linkProvider = term.registerLinkProvider({
    provideLinks: (lineNumber, callback) => {
      const line = term.buffer.active.getLine(lineNumber - 1);
      if (!line) {
        callback(undefined);
        return;
      }
      const matches = matchLinksInLine(line.translateToString(true));
      if (!matches.length) {
        callback(undefined);
        return;
      }
      /* A long path broken over lines opens as one path; the piece on this
         line stays the fallback when the joined path does not exist. */
      const getLine = (row: number): TermLine | undefined => {
        const l = term.buffer.active.getLine(row);
        return l ? { text: l.translateToString(true), wrapped: l.isWrapped } : undefined;
      };
      callback(
        matches.map((match) => {
          const joined = wrappedLink(getLine, lineNumber - 1, match, term.cols);
          if (joined) {
            return {
              range: {
                start: { x: joined.startCol + 1, y: joined.startRow + 1 },
                end: { x: joined.endCol, y: joined.endRow + 1 },
              },
              text: joined.text,
              activate: (event: MouseEvent) => {
                if (!activationAllowed(event)) return;
                onOpenFile?.(sessionId, joined.text, match.text);
              },
            };
          }
          return {
            range: {
              start: { x: match.start + 1, y: lineNumber },
              end: { x: match.end, y: lineNumber },
            },
            text: match.text,
            activate: (event: MouseEvent) => {
              if (!activationAllowed(event)) return;
              onOpenFile?.(sessionId, match.text, match.short);
            },
          };
        })
      );
    },
  });

  /* WebGL is created only while the pane is shown: browsers cap WebGL contexts
     at about 16, and the cache can hold that many terminals. */
  const createWebgl = () => {
    if (webgl || disposed) return;
    try {
      const gl = new WebglAddon();
      gl.onContextLoss(() => {
        gl.dispose();
        if (webgl === gl) webgl = null;
      });
      term.loadAddon(gl);
      webgl = gl;
    } catch {
      /* No WebGL: xterm keeps its DOM renderer. */
      webgl = null;
    }
  };
  const disposeWebgl = () => {
    const gl = webgl;
    webgl = null;
    if (!gl) return;
    try {
      gl.dispose();
    } catch {
      /* Already gone. */
    }
  };

  const kbd = { focus: () => term.focus(), blur: () => term.blur() };
  const open = () => socket !== null && socket.readyState === WebSocket.OPEN;

  /* Redraw every glyph. The WebGL renderer keeps glyphs in a texture atlas that
     WebKit can lose or corrupt (sleep, a hidden tab, GPU pressure); the screen
     then shows rows with missing characters until the atlas is rebuilt. */
  const repaint = () => {
    if (disposed || !shown || document.hidden) return;
    try {
      term.clearTextureAtlas();
    } catch {
      /* Not open yet. */
    }
    term.refresh(0, Math.max(0, term.rows - 1));
  };

  /* WebKit can send both visibilitychange and focus before the next frame.
     Rebuild the atlas once, and only for panes that are still on screen. */
  let repaintFrame: number | undefined;
  const scheduleRepaint = () => {
    if (!shown || document.hidden || repaintFrame !== undefined) return;
    repaintFrame = window.requestAnimationFrame(() => {
      repaintFrame = undefined;
      repaint();
    });
  };
  const cancelRepaint = () => {
    if (repaintFrame !== undefined) window.cancelAnimationFrame(repaintFrame);
    repaintFrame = undefined;
  };

  const updateHostClass = () => {
    host.className =
      "wb-xterm" +
      (scrollable || (mode === "control" && !owner) ? " wb-xterm-fixed" : "") +
      (dropping ? " is-drop" : "");
  };

  const applyRefs = () => {
    if (sendRef) sendRef.current = send;
    if (claimRef) claimRef.current = claim;
    if (keyboardRef) keyboardRef.current = kbd;
  };
  const clearRefs = () => {
    if (sendRef && sendRef.current === send) sendRef.current = null;
    if (claimRef && claimRef.current === claim) claimRef.current = null;
    if (keyboardRef && keyboardRef.current === kbd) keyboardRef.current = null;
  };

  const fitBox = () => {
    if (replaying || !shown) return;
    if (host.clientWidth > 0 && host.clientHeight > 0) {
      try {
        fit.fit();
        /* The first fit after the web font loads can still use the fallback
           font's cell height; the resize measures the real one, so fit again
           (a no-op when the size is already right). */
        fit.fit();
      } catch {
        /* The pane is hidden or detached. */
      }
    }
  };

  /* The terminal's size in CSS pixels, which the core sets as the pty's pixel
     size: Codex reads it (TIOCGWINSZ) to size its sixel images. xterm keeps
     the cell size private; null until the renderer has measured it. */
  const pixelSize = (): { width: number; height: number } | null => {
    const core = (term as unknown as { _core?: { _renderService?: { dimensions?: { css?: { cell?: { width: number; height: number } } } } } })._core;
    const cell = core?._renderService?.dimensions?.css?.cell;
    if (!cell || !(cell.width > 0) || !(cell.height > 0)) return null;
    return { width: Math.round(cell.width * term.cols), height: Math.round(cell.height * term.rows) };
  };

  const sendResize = () => {
    if (!shown || !owner || mode !== "control" || !open()) return;
    socket!.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows, ...pixelSize() }));
  };

  const setOwner = (value: boolean) => {
    if (owner === value) return;
    owner = value;
    updateHostClass();
    onOwnerChange?.(value);
  };

  /* Take the pty size: fit this box and tell the core. */
  const claim = () => {
    if (mode !== "control" || disposed || !shown) return;
    setOwner(true);
    claimedAt = Date.now();
    fitBox();
    sendResize();
  };

  /* Show the session at its own size. Another client's resize while this one
     owned the size means that client was used last. */
  const follow = (cols: number, rows: number) => {
    if (disposed || replaying || !shown || cols <= 0 || rows <= 0) return;
    if (owner) {
      if (Date.now() - claimedAt < 1500 || (cols === term.cols && rows === term.rows)) return;
      setOwner(false);
    }
    if (term.cols !== cols || term.rows !== rows) term.resize(cols, rows);
  };

  /* Geist Mono is a web font. When xterm opens before it has loaded, the cell is
     measured and the glyphs are drawn with the fallback font, and later text is
     drawn with Geist Mono into those cells: characters overlap or vanish. Once
     the font is in, measure and draw again. */
  const fonts = typeof document !== "undefined" ? document.fonts : undefined;
  if (fonts && !fonts.check(`${fontSize}px 'Geist Mono'`)) {
    Promise.all([
      fonts.load(`400 ${fontSize}px 'Geist Mono'`),
      fonts.load(`500 ${fontSize}px 'Geist Mono'`),
    ])
      .catch(() => undefined)
      .then(() => {
        if (disposed) return;
        term.options.fontFamily = term.options.fontFamily === TERM_FONT ? TERM_FONT_ALT : TERM_FONT;
        if (owner) fitBox();
        repaint();
      });
  }

  const send: SendInput = (data) => {
    if (mode !== "control" || !open()) return;
    if (!owner) claim();
    socket!.send(encoder.encode(data));
  };

  /* macOS terminal keys (Shift+Enter newline, Cmd/Option editing). The browser
     default is cancelled too: Cmd+Left would go back in history. */
  term.attachCustomKeyEventHandler((e) => {
    if (isCopyKey(e) && (term.hasSelection() || e.ctrlKey)) {
      e.preventDefault();
      if (e.type === "keydown" && term.hasSelection()) void copyText(term.getSelection());
      return false;
    }
    const seq = terminalKey(e);
    if (seq === null) return true;
    e.preventDefault();
    if (e.type === "keydown") send(seq);
    return false;
  });

  /* A program that copies (OSC 52) reaches the clipboard here, also from a
     linked laptop. The replayed history must not copy again, nor a pane that
     the owner does not see. */
  const copySub = term.parser.registerOscHandler(52, (data) => {
    const text = osc52Text(data);
    if (text !== null && !replaying && shown && document.hasFocus()) void copyText(text);
    return true;
  });

  const dataSub = term.onData((data) => {
    const transform = transformRef?.current;
    send(transform ? transform(data) : data);
  });
  const binarySub = term.onBinary((data) => {
    if (mode !== "control" || !open()) return;
    if (!owner) claim();
    const bytes = new Uint8Array(data.length);
    for (let i = 0; i < data.length; i++) bytes[i] = data.charCodeAt(i) & 0xff;
    socket!.send(bytes);
  });
  const resizeSub = term.onResize(() => {
    if (!owner || replaying || !shown) return;
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(sendResize, 60);
  });

  /* Runs fn after everything queued before it; dropped when the socket it was
     queued for is gone. */
  const enqueue = (fn: () => Promise<void> | void) => {
    const mine = gen;
    pending++;
    chain = chain
      .then(() => (disposed || mine !== gen ? undefined : fn()))
      .catch(() => undefined)
      .finally(() => {
        pending--;
      });
  };
  const writeAsync = (bytes: Uint8Array) => new Promise<void>((resolve) => term.write(bytes, resolve));
  /* The replay is over: back to this pane's own size (owner) or the session's
     size (follower). */
  const finishReplay = () => {
    clearTimeout(replayTimer);
    if (!replaying || disposed) return;
    replaying = false;
    if (owner) {
      fitBox();
      sendResize();
    } else {
      const size = sessionSize;
      if (size && (term.cols !== size.cols || term.rows !== size.rows)) term.resize(size.cols, size.rows);
    }
    /* Show the pane again once xterm has drawn the last replayed bytes. */
    term.write(new Uint8Array(0), () => {
      if (disposed) return;
      term.scrollToBottom();
      host.style.visibility = "";
    });
  };
  const iip = createIIPSizer();
  const receive = (bytes: Uint8Array) => {
    if (expectFirst) {
      expectFirst = false;
      /* A core without markers: plain replay, as before. */
      parsing = startsWithSizeMarker(bytes);
      if (!parsing) finishReplay();
    }
    if (!parsing) {
      if (pending === 0) term.write(bytes);
      else enqueue(() => writeAsync(bytes));
      return;
    }
    const out = splitReplay(carry, bytes);
    carry = out.carry;
    for (const part of out.parts) {
      if (part.kind === "data") {
        const data = part.bytes;
        enqueue(() => writeAsync(data));
      } else if (part.kind === "size") {
        /* Only the width matters for where a redraw lands (a wrapped prompt).
           Height-only changes (the attach redraw nudge records two per attach)
           would make xterm scroll and reflow for nothing. */
        const { cols } = part;
        enqueue(() => {
          if (replaying && term.cols !== cols) term.resize(cols, term.rows);
        });
      } else {
        parsing = false;
        enqueue(finishReplay);
      }
    }
    if (!parsing && carry.length > 0) {
      const rest = carry;
      carry = new Uint8Array(0);
      enqueue(() => writeAsync(rest));
    }
  };

  const connect = () => {
    if (disposed) return;
    const ws = new WebSocket(attachURL(sessionId, mode, device));
    ws.binaryType = "arraybuffer";
    socket = ws;
    ws.onopen = () => {
      retry = 0;
      /* A replay cut short by a dropped socket is over. */
      replaying = false;
      clearTimeout(replayTimer);
      /* The core replays its buffer on every attach (REQ-WB-020), so the screen
         starts clean to avoid printing the history twice. */
      term.reset();
      if (mode === "control" && typeof document !== "undefined" && document.hasFocus()) {
        claim();
      } else {
        setOwner(false);
        const size = sessionSize;
        if (size) follow(size.cols, size.rows);
      }
      gen++;
      carry = new Uint8Array(0);
      iip.reset();
      expectFirst = true;
      parsing = false;
      replaying = true;
      host.style.visibility = "hidden";
      clearTimeout(replayTimer);
      /* A replay that never ends (a dropped marker) must not freeze the pane's
         size. */
      replayTimer = setTimeout(() => {
        parsing = false;
        enqueue(finishReplay);
      }, 8000);
    };
    ws.onmessage = (event) => {
      if (!(event.data instanceof ArrayBuffer)) return;
      /* omp's inline images need a size= the image addon insists on. */
      const bytes = iip.feed(new Uint8Array(event.data));
      if (bytes.length > 0) receive(bytes);
    };
    ws.onclose = (event) => {
      if (disposed || socket !== ws) return;
      socket = null;
      /* 1000: the session's program ended (the stream finished); 4404: the
         session is gone; 1008: the server refused (auth/origin). A restart
         remounts the pane, so none of these reconnect. */
      if (event.code === 1000 || event.code === 4404 || event.code === 1008) return;
      /* 4403: remote control locked (spec 57). The page switches the pane to view
         mode, which remounts it. */
      if (event.code === 4403) {
        onControlLost?.();
        return;
      }
      retry = Math.min(retry + 1, 5);
      retryTimer = setTimeout(connect, retry * 1000);
    };
  };

  /* A cached terminal that is not shown keeps buffering, but its WebGL renderer
     goes away and its size is left alone. */
  const computeShown = () => attached && !disposed && host.clientWidth > 0 && host.clientHeight > 0;

  const hide = () => {
    const active = term.buffer.active;
    wasAtBottom = active.viewportY >= active.baseY;
    cancelRepaint();
    disposeWebgl();
  };
  const show = () => {
    createWebgl();
    if (mode === "control" && owner) {
      fitBox();
      sendResize();
    } else {
      const size = sessionSize;
      if (size) follow(size.cols, size.rows);
    }
    /* The new renderer already has fresh GPU textures. Keep the glyph
       atlas shared with other panes instead of clearing it on every mount. */
    term.refresh(0, Math.max(0, term.rows - 1));
    if (wasAtBottom) term.scrollToBottom();
  };
  const refreshShown = () => {
    const next = computeShown();
    if (next === shown) return;
    shown = next;
    if (shown) show();
    else hide();
  };

  /* A pane in a hidden tab has no size; when it shows again its canvas may hold
     an old frame, so it is redrawn. */
  const observer =
    typeof ResizeObserver === "undefined"
      ? null
      : new ResizeObserver(() => {
          /* A sidebar slide resizes the box every frame: fit once it ends. */
          if (layoutAnimating()) return;
          refreshShown();
          if (owner) fitBox();
        });
  observer?.observe(host);
  const layoutSettled = () => {
    refreshShown();
    if (owner) fitBox();
  };
  window.addEventListener(LAYOUT_SETTLED, layoutSettled);

  /* Touch scrolling (phones): xterm.js does not turn a finger drag into
     scrolling. A drag scrolls the scrollback of the normal screen; on the
     alternate screen (full-screen programs such as Claude Code) it becomes
     mouse-wheel reports when the program tracks the mouse, else arrow keys, which
     is what native terminals do. */
  let touchY: number | null = null;
  let touchAcc = 0;
  let touchMoved = false;
  const scrollOne = (down: boolean) => {
    if (term.buffer.active.type === "alternate") {
      if (term.modes.mouseTrackingMode !== "none") {
        const col = Math.max(1, Math.floor(term.cols / 2));
        const row = Math.max(1, Math.floor(term.rows / 2));
        send("\x1b[<" + (down ? 65 : 64) + ";" + col + ";" + row + "M");
      } else {
        send(down ? "\x1b[B" : "\x1b[A");
      }
    } else {
      term.scrollLines(down ? 1 : -1);
    }
  };
  const touchStart = (e: TouchEvent) => {
    if (e.touches.length !== 1) return;
    touchY = e.touches[0]!.clientY;
    touchAcc = 0;
    touchMoved = false;
  };
  const touchMove = (e: TouchEvent) => {
    if (touchY === null || e.touches.length !== 1) return;
    const y = e.touches[0]!.clientY;
    touchAcc += touchY - y;
    touchY = y;
    const lineHeight = Math.max(8, host.clientHeight / Math.max(1, term.rows));
    if (!touchMoved && Math.abs(touchAcc) < 6) return;
    touchMoved = true;
    e.preventDefault();
    while (Math.abs(touchAcc) >= lineHeight) {
      const down = touchAcc > 0;
      touchAcc += down ? -lineHeight : lineHeight;
      scrollOne(down);
    }
  };
  const touchEnd = () => {
    touchY = null;
  };
  host.addEventListener("touchstart", touchStart, { passive: true });
  host.addEventListener("touchmove", touchMove, { passive: false });
  host.addEventListener("touchend", touchEnd, { passive: true });
  host.addEventListener("touchcancel", touchEnd, { passive: true });

  const focusHandler = () => {
    onFocus?.();
    if (!owner) claim();
  };
  const windowFocus = () => {
    if (!owner && shown) claim();
    scheduleRepaint();
  };
  const visibility = () => {
    if (document.visibilityState === "visible") scheduleRepaint();
  };
  document.addEventListener("visibilitychange", visibility);
  /* ⌘K (Workbench shortcuts): clear this terminal's screen and scrollback. */
  const clearHandler = (e: Event) => {
    if ((e as CustomEvent<string>).detail === sessionId) term.clear();
  };
  window.addEventListener("lana:wb-clear", clearHandler);

  const setDropping = (value: boolean) => {
    if (dropping === value) return;
    dropping = value;
    updateHostClass();
  };

  /* Drag and drop, as in Ghostty or Terminal: a dropped file is typed as its
     path. The macOS app gives the real paths; a browser uploads the files to the
     daemon, which returns where it saved them. Text is typed as is. The paste
     goes through xterm, so a program that asked for bracketed paste (Claude Code)
     sees one paste and can attach an image path. */
  const dragHover = createDragHover(setDropping);
  const acceptsDrop = (dt: DataTransfer | null) =>
    mode === "control" && !!dt && (dragHasFiles(dt) || Array.from(dt.types).includes("text/plain"));
  const dragEnter = (e: DragEvent) => {
    if (!acceptsDrop(e.dataTransfer)) return;
    e.preventDefault();
    dragHover.over();
  };
  const dragOver = (e: DragEvent) => {
    if (!acceptsDrop(e.dataTransfer)) return;
    e.preventDefault();
    e.dataTransfer!.dropEffect = "copy";
    dragHover.over();
  };
  const dragLeave = (e: DragEvent) => dragHover.leave(e.currentTarget, e.relatedTarget);
  const typeDrop = (text: string) => {
    if (disposed || text === "") return;
    onFocus?.();
    if (!owner) claim();
    term.focus();
    term.paste(text);
  };
  /* Files go to the laptop the program runs on; it reads them there. fallback
     is typed when the upload fails (too large, control locked). */
  const typeFiles = (files: File[], fallback: string) => {
    uploadWorkbenchDrops(files, device)
      .then((paths) => typeDrop(dropText(paths)))
      .catch(() => typeDrop(fallback));
  };
  /* xterm pastes text only. A pasted screenshot or file works like a drop. */
  const paste = (e: ClipboardEvent) => {
    const files = mode === "control" ? pastedFiles(e.clipboardData) : [];
    if (files.length === 0) return;
    e.preventDefault();
    e.stopPropagation();
    typeFiles(files, e.clipboardData!.getData("text/plain"));
  };
  const drop = (e: DragEvent) => {
    const dt = e.dataTransfer;
    dragHover.end();
    if (!acceptsDrop(dt)) return;
    e.preventDefault();
    e.stopPropagation();
    const holder = window as unknown as { lanaNativeDrag?: NativeDrag | null };
    if (dragHasFiles(dt)) {
      const native = takeNativeDragPaths(holder, Date.now());
      /* The app's paths are on this laptop: a linked one gets the files. */
      if (native && !device) {
        typeDrop(dropText(native));
        return;
      }
      const files = Array.from(dt!.files);
      if (files.length > 0) typeFiles(files, "");
      return;
    }
    holder.lanaNativeDrag = null;
    typeDrop(dt!.getData("text/plain"));
  };
  host.addEventListener("dragenter", dragEnter);
  host.addEventListener("dragover", dragOver);
  host.addEventListener("dragleave", dragLeave);
  host.addEventListener("drop", drop);
  host.addEventListener("paste", paste, true);
  host.addEventListener("mousedown", focusHandler);
  host.addEventListener("touchstart", focusHandler, { passive: true });
  window.addEventListener("focus", windowFocus);

  const initial = sessionSize;
  if (mode === "control") fitBox();
  else if (initial) follow(initial.cols, initial.rows);
  connect();

  /* ---- cache entry ---- */

  const attach = (container: HTMLElement) => {
    if (disposed) return;
    attached = true;
    if (host.parentElement !== container) container.appendChild(host);
    if (!opened) {
      opened = true;
      term.open(host);
    }
    lastShown = ++clock;
    applyRefs();
    refreshShown();
    if (focused && mode === "control") term.focus();
  };

  const detach = () => {
    if (disposed) return;
    attached = false;
    if (host.parentElement) host.parentElement.removeChild(host);
    if (shown) {
      shown = false;
      hide();
    }
    clearRefs();
  };

  const update = (props: TermCacheProps) => {
    if (disposed) return;
    onFocus = props.onFocus;
    onOwnerChange = props.onOwnerChange;
    onControlLost = props.onControlLost;
    onOpenFile = props.onOpenFile;
    sendRef = props.sendRef;
    transformRef = props.transformRef;
    claimRef = props.claimRef;
    keyboardRef = props.keyboardRef;
    scrollable = !!props.scrollable;
    if (props.fontSize !== fontSize) {
      fontSize = props.fontSize;
      if (term.options.fontSize !== props.fontSize) {
        term.options.fontSize = props.fontSize;
        if (owner) fitBox();
      }
    }
    if (props.theme !== theme) {
      theme = props.theme;
      term.options.theme = props.theme;
      term.options.minimumContrastRatio = minimumContrastFor(props.theme);
    }
    if (!!props.focused !== focused) {
      focused = !!props.focused;
      if (focused && mode === "control" && opened) term.focus();
    }
    if (props.sessionSize?.cols !== sessionSize?.cols || props.sessionSize?.rows !== sessionSize?.rows) {
      sessionSize = props.sessionSize;
      if (sessionSize) follow(sessionSize.cols, sessionSize.rows);
    }
    updateHostClass();
    applyRefs();
  };

  const dispose = () => {
    if (disposed) return;
    disposed = true;
    cancelRepaint();
    dragHover.end();
    clearTimeout(retryTimer);
    clearTimeout(resizeTimer);
    clearTimeout(replayTimer);
    observer?.disconnect();
    window.removeEventListener(LAYOUT_SETTLED, layoutSettled);
    host.removeEventListener("mousedown", focusHandler);
    host.removeEventListener("touchstart", focusHandler);
    window.removeEventListener("focus", windowFocus);
    document.removeEventListener("visibilitychange", visibility);
    window.removeEventListener("lana:wb-clear", clearHandler);
    host.removeEventListener("dragenter", dragEnter);
    host.removeEventListener("dragover", dragOver);
    host.removeEventListener("dragleave", dragLeave);
    host.removeEventListener("drop", drop);
    host.removeEventListener("paste", paste, true);
    host.removeEventListener("touchstart", touchStart);
    host.removeEventListener("touchmove", touchMove);
    host.removeEventListener("touchend", touchEnd);
    host.removeEventListener("touchcancel", touchEnd);
    dataSub.dispose();
    copySub.dispose();
    binarySub.dispose();
    resizeSub.dispose();
    linkProvider.dispose();
    clearRefs();
    socket?.close();
    socket = null;
    disposeWebgl();
    term.dispose();
    if (host.parentElement) host.parentElement.removeChild(host);
    attached = false;
    shown = false;
  };

  return {
    sessionId,
    device,
    host,
    get lastShown() {
      return lastShown;
    },
    set lastShown(value: number) {
      lastShown = value;
    },
    matches: (i: TermCacheInit) => i.mode === mode && i.pid === pid && i.device === device,
    attach,
    detach,
    update,
    dispose,
  };
}

/* ---- module-level cache ---- */

const cache = new Map<string, TermCacheEntry>();
/* A monotonic stamp for recency; Date.now() would tie entries made in the same
   millisecond and make the LRU order depend on Map iteration. */
let clock = 0;

function trim(): void {
  while (cache.size > MAX_CACHED_TERMS) {
    let oldestId: string | undefined;
    let oldestAt = Infinity;
    for (const [id, entry] of cache) {
      if (entry.lastShown < oldestAt) {
        oldestAt = entry.lastShown;
        oldestId = id;
      }
    }
    if (oldestId === undefined) break;
    cache.get(oldestId)?.dispose();
    cache.delete(oldestId);
  }
}

/* The live entry for a session, or a new one. A changed mode or pty process is a
   different attachment, so the old entry is dropped and a fresh one replays. */
export function getOrCreate(init: TermCacheInit): TermCacheEntry {
  const key = wbKey(init.sessionId, init.device);
  const existing = cache.get(key);
  if (existing && existing.matches(init)) return existing;
  if (existing) {
    existing.dispose();
    cache.delete(key);
  }
  const entry = createEntry(init);
  cache.set(key, entry);
  trim();
  return entry;
}

/* Drop one session's terminal (close its socket, dispose the emulator). */
export function evict(sessionId: string, device?: string): void {
  const key = wbKey(sessionId, device);
  const entry = cache.get(key);
  if (!entry) return;
  entry.dispose();
  cache.delete(key);
}

/* Drop every cached session of one laptop that is not in its live set (a
   session left the layout or was killed); other laptops' stay. */
export function prune(liveIds: ReadonlySet<string>, device?: string): void {
  for (const entry of [...cache.values()]) {
    if (entry.device === device && !liveIds.has(entry.sessionId)) evict(entry.sessionId, device);
  }
}

/* Drop everything (page unload, tests). */
export function clearCache(): void {
  for (const entry of cache.values()) entry.dispose();
  cache.clear();
}

export function cacheSize(): number {
  return cache.size;
}

export function cachedSessions(): string[] {
  return [...cache.keys()];
}

if (typeof window !== "undefined") {
  window.addEventListener("pagehide", clearCache);
  window.addEventListener("beforeunload", clearCache);
}
