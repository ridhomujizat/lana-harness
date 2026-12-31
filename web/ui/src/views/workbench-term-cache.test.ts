import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

/* The cache keeps one xterm.js Terminal and one attach WebSocket per session for
   as long as the session is in the layout, so a remount re-uses them and no
   replay happens. xterm, its addons and the socket are faked here. */

const fake = vi.hoisted(() => {
  const terminals: FakeTerminal[] = [];
  const sockets: FakeWebSocket[] = [];

  class FakeTerminal {
    cols = 80;
    rows = 24;
    options: Record<string, unknown> = {};
    unicode = { activeVersion: "" };
    modes = { mouseTrackingMode: "none" };
    buffer = {
      active: {
        type: "normal",
        viewportY: 0,
        baseY: 0,
        getLine: () => null,
        translateToString: () => "",
      },
    };
    disposed = false;
    resets = 0;
    constructor(_options?: unknown) {
      terminals.push(this);
    }
    loadAddon() {}
    open() {}
    registerLinkProvider() {
      return { dispose() {} };
    }
    onKey: (e: KeyboardEvent) => boolean = () => true;
    attachCustomKeyEventHandler(fn: (e: KeyboardEvent) => boolean) {
      this.onKey = fn;
    }
    osc: Record<number, (data: string) => boolean> = {};
    parser = {
      registerOscHandler: (id: number, fn: (data: string) => boolean) => {
        this.osc[id] = fn;
        return { dispose() {} };
      },
    };
    selection = "";
    hasSelection() {
      return this.selection !== "";
    }
    getSelection() {
      return this.selection;
    }
    pasted: string[] = [];
    onData() {
      return { dispose() {} };
    }
    onBinary() {
      return { dispose() {} };
    }
    onResize() {
      return { dispose() {} };
    }
    write(_data: unknown, cb?: () => void) {
      cb?.();
    }
    resize() {}
    dispose() {
      this.disposed = true;
    }
    focus() {}
    blur() {}
    paste(text: string) {
      this.pasted.push(text);
    }
    clear() {}
    scrollToBottom() {}
    scrollLines() {}
    refresh = vi.fn();
    clearTextureAtlas = vi.fn();
    reset() {
      this.resets++;
    }
  }

  class FakeFitAddon {
    fit() {}
    dispose() {}
  }
  class FakeAddon {
    dispose() {}
  }
  class FakeWebglAddon extends FakeAddon {
    onContextLoss() {}
  }

  class FakeWebSocket {
    static readonly OPEN = 1;
    static readonly CLOSED = 3;
    readyState = 0;
    binaryType = "";
    onopen: (() => void) | null = null;
    onmessage: ((event: { data: unknown }) => void) | null = null;
    onclose: ((event: { code: number }) => void) | null = null;
    sent: unknown[] = [];
    closed = false;
    constructor(public url: string) {
      sockets.push(this);
    }
    send(data: unknown) {
      this.sent.push(data);
    }
    close() {
      this.closed = true;
      this.readyState = FakeWebSocket.CLOSED;
    }
  }

  return { terminals, sockets, FakeTerminal, FakeFitAddon, FakeAddon, FakeWebglAddon, FakeWebSocket };
});

vi.mock("@xterm/xterm", () => ({ Terminal: fake.FakeTerminal }));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: fake.FakeFitAddon }));
vi.mock("@xterm/addon-image", () => ({ ImageAddon: fake.FakeAddon }));
vi.mock("@xterm/addon-unicode11", () => ({ Unicode11Addon: fake.FakeAddon }));
vi.mock("@xterm/addon-web-links", () => ({ WebLinksAddon: fake.FakeAddon }));
vi.mock("@xterm/addon-webgl", () => ({ WebglAddon: fake.FakeWebglAddon }));
vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

vi.stubGlobal("WebSocket", fake.FakeWebSocket);

vi.mock("../api/workbench", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/workbench")>()),
  uploadWorkbenchDrops: vi.fn(),
  copyOnDesktop: vi.fn(),
}));

import type { ITheme } from "@xterm/xterm";

import { copyOnDesktop, uploadWorkbenchDrops } from "../api/workbench";

import {
  MAX_CACHED_TERMS,
  cacheSize,
  cachedSessions,
  clearCache,
  evict,
  getOrCreate,
  minimumContrastFor,
  type TermCacheEntry,
  type TermCacheInit,
} from "./workbench-term-cache";

const THEME = {} as ITheme;

function init(sessionId: string): TermCacheInit {
  return { sessionId, mode: "control", pid: 0, fontSize: 13, theme: THEME };
}

/* A mount: create (or re-use) the entry and re-parent its host into a container. */
function mount(sessionId: string): TermCacheEntry {
  const entry = getOrCreate(init(sessionId));
  entry.attach(document.createElement("div"));
  return entry;
}

beforeEach(() => {
  fake.terminals.length = 0;
  fake.sockets.length = 0;
});

afterEach(() => {
  clearCache();
  fake.terminals.length = 0;
  fake.sockets.length = 0;
});

describe("terminal cache lifetime", () => {
  it("rebuilds visible glyphs once on return and skips detached terminals", () => {
    vi.useFakeTimers();
    try {
      const entry = getOrCreate(init("visible"));
      Object.defineProperties(entry.host, { clientWidth: { value: 800 }, clientHeight: { value: 600 } });
      entry.attach(document.createElement("div"));
      const term = fake.terminals[0]!;
      expect(term.refresh).toHaveBeenCalledWith(0, 23);
      expect(term.clearTextureAtlas).not.toHaveBeenCalled();
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("focus"));
      vi.advanceTimersByTime(32);
      expect(term.clearTextureAtlas).toHaveBeenCalledOnce();
      window.dispatchEvent(new Event("focus"));
      entry.detach();
      window.dispatchEvent(new Event("focus"));
      vi.advanceTimersByTime(32);
      expect(term.clearTextureAtlas).toHaveBeenCalledOnce();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps one terminal and one socket across a remount", () => {
    const first = mount("s1");
    expect(fake.terminals).toHaveLength(1);
    expect(fake.sockets).toHaveLength(1);

    first.detach();
    const second = mount("s1");

    expect(second).toBe(first);
    expect(fake.terminals).toHaveLength(1);
    expect(fake.sockets).toHaveLength(1);
  });
});

describe("terminal cache eviction", () => {
  it("closes the socket when a session is evicted", () => {
    mount("s2");
    const socket = fake.sockets[0]!;
    expect(socket.closed).toBe(false);

    evict("s2");

    expect(socket.closed).toBe(true);
    expect(cacheSize()).toBe(0);
  });

  it("drops the least recently shown entry past the limit", () => {
    for (let i = 0; i <= MAX_CACHED_TERMS; i++) mount("lru-" + i);

    expect(cacheSize()).toBe(MAX_CACHED_TERMS);
    expect(cachedSessions()).not.toContain("lru-0");
    expect(cachedSessions()).toContain("lru-" + MAX_CACHED_TERMS);
  });
});

describe("minimumContrastFor", () => {
  it("raises low-contrast colours on a light terminal only", () => {
    expect(minimumContrastFor({ background: "#FDFCFA" })).toBe(4.5);
    expect(minimumContrastFor({ background: "#151413" })).toBe(1);
    expect(minimumContrastFor({})).toBe(1);
  });
});

describe("terminal copy and paste", () => {
  const shot = new File(["x"], "image.png", { type: "image/png" });
  const transfer = (files: File[], text = "") => ({
    files,
    types: files.length ? ["Files"] : ["text/plain"],
    getData: () => text,
  });
  /* jsdom has no DataTransfer: a plain event carries the fake one. */
  function fire(entry: TermCacheEntry, type: "paste" | "drop", data: ReturnType<typeof transfer>) {
    const event = new Event(type, { bubbles: true, cancelable: true });
    Object.assign(event, type === "paste" ? { clipboardData: data } : { dataTransfer: data });
    entry.host.dispatchEvent(event);
    return event;
  }
  function remote(): TermCacheEntry {
    const entry = getOrCreate({ ...init("r1"), device: "d_nixos" });
    entry.attach(document.createElement("div"));
    return entry;
  }
  const writeText = vi.fn();

  beforeEach(() => {
    vi.mocked(uploadWorkbenchDrops).mockReset().mockResolvedValue(["/home/me/drops/a b.png"]);
    vi.mocked(copyOnDesktop).mockReset().mockResolvedValue(undefined);
    writeText.mockReset().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    vi.spyOn(document, "hasFocus").mockReturnValue(true);
  });

  it("sends dropped and pasted files to the linked laptop and types their paths there", async () => {
    const entry = remote();
    (window as unknown as { lanaNativeDrag: unknown }).lanaNativeDrag = { paths: ["/Users/me/a b.png"], at: Date.now() };
    fire(entry, "drop", transfer([shot]));
    await vi.waitFor(() => expect(fake.terminals[0]!.pasted).toEqual(["/home/me/drops/a\\ b.png"]));
    expect(uploadWorkbenchDrops).toHaveBeenCalledWith([shot], "d_nixos");
    expect(fire(entry, "paste", transfer([shot])).defaultPrevented).toBe(true);
    await vi.waitFor(() => expect(fake.terminals[0]!.pasted).toHaveLength(2));
    expect(uploadWorkbenchDrops).toHaveBeenLastCalledWith([shot], "d_nixos");
  });

  it("types the path of the app without an upload on this laptop", () => {
    const entry = mount("l1");
    (window as unknown as { lanaNativeDrag: unknown }).lanaNativeDrag = { paths: ["/Users/me/a.png"], at: Date.now() };
    fire(entry, "drop", transfer([shot]));
    expect(fake.terminals[0]!.pasted).toEqual(["/Users/me/a.png"]);
    expect(uploadWorkbenchDrops).not.toHaveBeenCalled();
  });

  it("leaves text to xterm, also when a picture of it comes along", () => {
    const entry = remote();
    expect(fire(entry, "paste", transfer([], "ls")).defaultPrevented).toBe(false);
    expect(fire(entry, "paste", transfer([shot], "a\tb")).defaultPrevented).toBe(false);
    /* Finder puts the file name there as text: that is a file. */
    expect(fire(entry, "paste", transfer([shot], "image.png")).defaultPrevented).toBe(true);
  });

  it("copies what the program copies, but not a replay, a query or a pane out of sight", async () => {
    const entry = remote();
    const term = fake.terminals[0]!;
    term.osc[52]!("c;eA==");
    expect(writeText).not.toHaveBeenCalled();
    Object.defineProperties(entry.host, { clientWidth: { value: 800 }, clientHeight: { value: 600 } });
    entry.attach(document.createElement("div"));
    term.osc[52]!("c;?");
    term.osc[52]!("c;***");
    expect(writeText).not.toHaveBeenCalled();
    term.osc[52]!("c;ZGFyaSDDqQ==");
    expect(writeText).toHaveBeenCalledWith("dari é");
    /* WebKit refuses a copy without a key press: this laptop's daemon does it. */
    writeText.mockRejectedValue(new Error("NotAllowedError"));
    term.osc[52]!("c;eA==");
    await vi.waitFor(() => expect(copyOnDesktop).toHaveBeenCalledWith("x"));
    writeText.mockClear();
    fake.sockets[0]!.onopen?.();
    term.osc[52]!("c;eA==");
    expect(writeText).not.toHaveBeenCalled();
  });

  it("copies the selection with ⌘C and Ctrl+Shift+C, and leaves Ctrl+C alone", () => {
    remote();
    const term = fake.terminals[0]!;
    const press = (init: KeyboardEventInit) => term.onKey(new KeyboardEvent("keydown", { cancelable: true, ...init }));
    expect(press({ key: "c", metaKey: true })).toBe(true);
    term.selection = "hasil";
    expect(press({ key: "c", ctrlKey: true })).toBe(true);
    expect(writeText).not.toHaveBeenCalled();
    expect(press({ key: "c", metaKey: true })).toBe(false);
    expect(press({ key: "C", ctrlKey: true, shiftKey: true })).toBe(false);
    expect(writeText.mock.calls).toEqual([["hasil"], ["hasil"]]);
  });
});
