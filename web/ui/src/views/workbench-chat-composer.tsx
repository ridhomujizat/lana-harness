import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Ic } from "../ui/icons";
import { errorMessage } from "../api/client";
import { uploadWorkbenchDrops } from "../api/workbench";
import { resolveGitDirs, isGitInfo, searchGitFiles } from "../api/workbench-git";
import {
  chatCommands,
  chatFiles,
  chatKeys,
  chatMode,
  chatModel,
  chatModels,
  chatSay,
  type ChatCommand,
  type ChatPickerModel,
  type ChatContext,
  type ChatMode,
} from "../api/workbench-chat";
import { CLAUDE_AGENT, pickerModelLabel, sameEffort, samePickerModel, useChatAgent, type ChatModeInfo } from "./workbench-chat-agent";
import { useWbDevice } from "./workbench-device";

/* Spec 71 REQ-WC-055 … 057: the chat composer. An outer shell with 6 px of
   padding around the field, the round send button inside the field, and the
   toolbar in the bottom padding (decision 4). Every action becomes terminal
   input on the daemon side. */

export const MODES: ChatModeInfo[] = CLAUDE_AGENT.modes;

/* The models of the Claude 5 family by full id, so /model sets exactly
   that version (owner feedback 2026-11-23). */
const MODELS = [
  { id: "claude-opus-5-5", label: "Opus 5.5", desc: "Most capable, for hard work" },
  { id: "claude-opus-5-5[1m]", label: "Opus 5.5", tag: "1M", desc: "Opus with a 1M token context" },
  { id: "claude-sonnet-5-5", label: "Sonnet 5.5", desc: "Fast, for everyday work" },
  { id: "claude-sonnet-5-5[1m]", label: "Sonnet 5.5", tag: "1M", desc: "Sonnet with a 1M token context" },
  { id: "claude-haiku-5-5", label: "Haiku 5.5", desc: "Fastest and cheapest" },
  { id: "claude-fable-5-2", label: "Fable 5.2", desc: "Creative and long-form writing" },
];
const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

function sameModel(current: string, id: string): boolean {
  const base = (x: string) => x.replace(/-\d{8}$/, "");
  return !!current && base(current) === base(id);
}

export function modelLabel(model: string): string {
  const m = /claude-(opus|sonnet|haiku|fable)-(\d+)-(\d+)/i.exec(model || "");
  if (m) return m[1]!.charAt(0).toUpperCase() + m[1]!.slice(1) + " " + m[2] + "." + m[3] + (/\[1m\]/i.test(model) ? " 1M" : "");
  return model ? model.replace(/^claude-/, "") : "Model";
}

function fmtK(n: number): string {
  if (n >= 1000000) return (n / 1000000).toFixed(n >= 10000000 ? 0 : 1) + "M";
  if (n >= 1000) return (n / 1000).toFixed(1) + "k";
  return String(n);
}

function Donut({ pct, size = 18 }: { pct: number; size?: number }) {
  const r = (size - 4) / 2;
  const c = 2 * Math.PI * r;
  const p = Math.max(0, Math.min(100, pct));
  return (
    <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className={"wbc-donut" + (p >= 70 ? " is-high" : "")} aria-hidden="true">
      <circle cx={size / 2} cy={size / 2} r={r} className="wbc-donut-track" />
      <circle
        cx={size / 2}
        cy={size / 2}
        r={r}
        className="wbc-donut-fill"
        strokeDasharray={`${(c * p) / 100} ${c}`}
        transform={`rotate(-90 ${size / 2} ${size / 2})`}
      />
    </svg>
  );
}

type MenuName = "attach" | "mode" | "model" | "ctx" | null;

/* Mirrors IMAGE_PATH in workbench-chat.tsx: a native drag path with an image
   extension gets the dropped File's thumbnail and shows as an image chip. */
const IMAGE_PATH = /\.(png|jpe?g|gif|webp|heic|bmp|svg)$/i;

/* A folder pill is a token in the textarea: invisible separator, en space
   (the icon slot), the folder name and "/", invisible separator. */
const TOK = "\u2063";
/* Icon slot (em space + thin space) before the name, thin space after the "/". */
const TOK_ICON = "\u2003\u2009";
const TOK_END = "\u2009";

interface FolderToken {
  id: string;
  name: string;
  path: string;
}

interface TokenSpan {
  start: number;
  end: number;
  token: FolderToken;
}

function folderTokenText(name: string): string {
  return TOK + TOK_ICON + name + "/" + TOK_END + TOK;
}

/* Mirrors shellQuote in internal/workbench/claudechat/input.go. */
export function shellQuote(p: string): string {
  if (!/[ \t\n\r"'`$&|;<>()*?\[\]{}!#~\\]/.test(p)) return p;
  return "'" + p.replace(/'/g, "'\\''") + "'";
}

function resolveTokens(text: string, tokens: FolderToken[]): TokenSpan[] {
  const used = new Set<string>();
  const spans: TokenSpan[] = [];
  const re = /\u2063\u2003\u2009([^\u2063]*\/)\u2009\u2063/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text))) {
    const name = m[1]!.slice(0, -1);
    const token = tokens.find((t) => !used.has(t.id) && t.name === name);
    if (!token) continue;
    used.add(token.id);
    spans.push({ start: m.index, end: m.index + m[0].length, token });
  }
  return spans;
}

function pruneTokens(text: string, tokens: FolderToken[]): FolderToken[] {
  const spans = resolveTokens(text, tokens);
  if (spans.length === tokens.length) return tokens;
  const ids = new Set(spans.map((s) => s.token.id));
  return tokens.filter((t) => ids.has(t.id));
}

function maskTokens(text: string, spans: TokenSpan[]): string {
  if (!spans.length) return text;
  let out = "";
  let pos = 0;
  for (const s of spans) {
    out += text.slice(pos, s.start) + " ".repeat(s.end - s.start);
    pos = s.end;
  }
  return out + text.slice(pos);
}

function snapToTokens(pos: number, spans: TokenSpan[]): number {
  for (const s of spans) {
    if (pos > s.start && pos < s.end) {
      return pos - s.start <= s.end - pos ? s.start : s.end;
    }
  }
  return pos;
}

function composerBody(text: string, tokens: FolderToken[]): string {
  const spans = resolveTokens(text, tokens);
  let out = "";
  let pos = 0;
  for (const s of spans) {
    out += text.slice(pos, s.start) + shellQuote(s.token.path);
    pos = s.end;
  }
  out += text.slice(pos);
  return out.replace(/\u2063|\u2003\u2009|\u2009(?=\u2063)/g, "").trim();
}

interface Attachment {
  key: string;
  name: string;
  image: boolean;
  url?: string;
  size: number;
  /* False for a native path with no File to read its size from. */
  sizeKnown?: boolean;
  path?: string;
  error?: string;
}

function attachmentMeta(a: Attachment): string {
  if (a.error) return "upload failed";
  if (a.sizeKnown === false) {
    const m = /\.([A-Za-z0-9]+)$/.exec(a.name);
    return m ? m[1]!.toUpperCase() : "";
  }
  return fmtK(a.size) + "B";
}

export interface ComposerProps {
  sessionId: string;
  cwd: string;
  locked: string; // non-empty: why the field is locked
  /* Non-empty while the agent starts ("Starting Claude…"): the owner can type
     already, but nothing is sent. */
  starting?: string;
  /* The pane has the keyboard: the field takes it, as a terminal does. */
  focused?: boolean;
  working: boolean;
  readOnly: boolean;
  compact: boolean;
  mode: string;
  model: string;
  effort: string;
  context?: ChatContext;
  onSent: (text: string, images: string[]) => void;
  onError: (message: string) => void;
  onOpenFiles?: () => void;
  dropFiles: File[] | null;
  /* Absolute paths from the macOS app's drag (window.lanaNativeDrag): attached
     as they are, without uploading. dropFiles holds the same drop's files, for
     the thumbnail and size. dropDirs holds the dropped folder names the
     browser reported through webkitGetAsEntry. */
  dropPaths?: string[] | null;
  dropDirs?: string[] | null;
  onDropsTaken: () => void;
  /* Background shells and subagents, shown inside the shell above the field. */
  tray?: ReactNode;
  /* Optional custom placeholder (Spec 101 panel: "Message Claude Code…"). */
  placeholder?: string;
}

interface MenuEntry {
  key: string;
  label: string;
  desc?: string;
  meta?: string;
  icon?: string;
  section: string;
  insert: string;
}

export function Composer(props: ComposerProps) {
  const device = useWbDevice();
  const { sessionId, cwd, locked, working, readOnly, compact } = props;
  const agent = useChatAgent();
  const [text, setText] = useState("");
  const [menu, setMenu] = useState<MenuName>(null);
  const [attachments, setAttachments] = useState<Attachment[]>([]);
  const [commands, setCommands] = useState<ChatCommand[] | null>(null);
  const [files, setFiles] = useState<string[]>([]);
  const [worktree, setWorktree] = useState<string>("");
  const [hl, setHl] = useState(0);
  const [caret, setCaret] = useState(0);
  const [tokens, setTokens] = useState<FolderToken[]>([]);
  const [busy, setBusy] = useState(false);
  /* A mode, model or effort just picked shows at once and stays until the
     daemon reports a change. */
  const [pendingMode, setPendingMode] = useState<{ value: string; base: string } | null>(null);
  const [pendingModel, setPendingModel] = useState<{ value: string; base: string } | null>(null);
  const [pendingEffort, setPendingEffort] = useState<{ value: string; base: string } | null>(null);
  const shownMode = pendingMode && pendingMode.base === props.mode ? pendingMode.value : props.mode;
  const shownModel = pendingModel && pendingModel.base === props.model ? pendingModel.value : props.model;
  const shownEffort = pendingEffort && pendingEffort.base === props.effort ? pendingEffort.value : props.effort;
  const field = useRef<HTMLTextAreaElement>(null);
  const backdrop = useRef<HTMLDivElement>(null);
  const pendingCaret = useRef<number | null>(null);
  const fieldFocused = useRef(false);
  const tokenSeq = useRef(0);
  const fileInput = useRef<HTMLInputElement>(null);
  const shell = useRef<HTMLDivElement>(null);
  const disabled = !!locked || readOnly;
  const starting = props.starting || "";

  /* The pane under the chat has the focus, so typing goes to the field, unless
     the owner is already typing somewhere else. */
  const wantsFocus = !!props.focused && !compact && !disabled;
  useEffect(() => {
    if (!wantsFocus) return;
    const now = document.activeElement;
    const pane = shell.current?.closest(".wb-pane");
    if (now && now !== document.body && !(pane?.contains(now) && now.closest(".wb-term-host"))) return;
    field.current?.focus({ preventScroll: true });
  }, [wantsFocus]);

  /* Close the toolbar menus on an outside click. */
  useEffect(() => {
    if (!menu) return;
    const down = (e: MouseEvent) => {
      if (shell.current && !shell.current.contains(e.target as Node)) setMenu(null);
    };
    window.addEventListener("mousedown", down);
    return () => window.removeEventListener("mousedown", down);
  }, [menu]);

  /* Autosize the field. */
  useEffect(() => {
    const el = field.current;
    if (!el) return;
    el.style.height = "0px";
    /* A phone keeps the field short and scrolls inside it (owner, 2026-11-23). */
    el.style.height = Math.min(compact ? 132 : 220, Math.max(compact ? 24 : 44, el.scrollHeight)) + "px";
    if (backdrop.current) backdrop.current.scrollTop = el.scrollTop;
  }, [text, compact]);

  /* Move the caret after an inserted folder token once the value has rendered. */
  useLayoutEffect(() => {
    const pos = pendingCaret.current;
    if (pos == null) return;
    pendingCaret.current = null;
    const el = field.current;
    if (!el) return;
    fieldFocused.current = true;
    el.focus();
    el.setSelectionRange(pos, pos);
  }, [text]);

  /* Files dropped on the chat (REQ-WC-057). In the macOS app a dropped file or
     folder is attached by its own path; a browser, phone or temporary drag
     file uploads. Folders dropped by path become inline tokens in the text. */
  useEffect(() => {
    if (props.dropPaths && props.dropPaths.length) {
      addPaths(props.dropPaths, props.dropFiles ?? [], props.dropDirs ?? []);
      props.onDropsTaken();
    } else if (props.dropFiles && props.dropFiles.length) {
      void addFiles(props.dropFiles);
      props.onDropsTaken();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.dropFiles, props.dropPaths, props.dropDirs]);

  /* The `/` and `@` menus (REQ-WC-055). Text inside a folder token never
     triggers them. */
  const spans = useMemo(() => resolveTokens(text, tokens), [text, tokens]);
  const masked = useMemo(() => maskTokens(text, spans), [text, spans]);
  const before = masked.slice(0, caret);
  const slash = /^\/([^\s]*)$/.exec(before);
  const at = /(?:^|\s)@([^\s@]*)$/.exec(before);
  const trigger: "slash" | "at" | null = slash ? "slash" : at ? "at" : null;
  const query = slash ? slash[1]! : at ? at[1]! : "";

  useEffect(() => {
    if (trigger === "slash" && commands === null && !starting) {
      chatCommands(sessionId, device)
        .then((r) => setCommands(r.commands || []))
        .catch(() => setCommands([]));
    }
  }, [trigger, commands, sessionId, device, starting]);

  useEffect(() => {
    if (trigger !== "at") return;
    let cancelled = false;
    const run = async () => {
      try {
        const r = await chatFiles(sessionId, query, device);
        if (!cancelled) {
          setFiles(r.files || []);
          setWorktree(r.root || "");
        }
      } catch {
        /* An older daemon without the route: fall back to the git search. */
        try {
          const res = await resolveGitDirs([cwd], device);
          const info = res.dirs[cwd];
          const root = isGitInfo(info) ? info.worktree : "";
          const r = root ? await searchGitFiles(root, query, device) : { files: [] };
          if (!cancelled) {
            setFiles(r.files || []);
            setWorktree(root || "-");
          }
        } catch {
          if (!cancelled) setFiles([]);
        }
      }
    };
    const t = window.setTimeout(run, 80);
    return () => {
      cancelled = true;
      window.clearTimeout(t);
    };
  }, [trigger, query, cwd, sessionId, device]);

  const entries: MenuEntry[] = useMemo(() => {
    if (trigger === "slash") {
      const q = query.toLowerCase();
      const list = (commands || []).filter((c) => c.name.replace(/^\//, "").toLowerCase().includes(q));
      list.sort((a, b) => {
        const as = a.name.replace(/^\//, "").toLowerCase().startsWith(q) ? 0 : 1;
        const bs = b.name.replace(/^\//, "").toLowerCase().startsWith(q) ? 0 : 1;
        return as - bs;
      });
      return list.map((c) => ({
        key: c.name + c.source,
        label: c.name.startsWith("/") ? c.name : "/" + c.name,
        desc: c.description,
        meta: c.source,
        section: c.source === "built-in" ? "Built-in" : /skill/.test(c.source) ? "Skills" : "Commands",
        insert: (c.name.startsWith("/") ? c.name : "/" + c.name) + " ",
      }));
    }
    if (trigger === "at") {
      return files.map((f) => ({ key: f, label: f, icon: f.endsWith("/") ? "folder" : "file", section: query ? "Files" : "Files", insert: f }));
    }
    return [];
  }, [trigger, query, commands, files]);

  const sections = useMemo(() => {
    const order: string[] = [];
    const by: Record<string, MenuEntry[]> = {};
    for (const e of entries) {
      if (!by[e.section]) {
        by[e.section] = [];
        order.push(e.section);
      }
      by[e.section]!.push(e);
    }
    return order.map((s) => ({ name: s, entries: by[s]! }));
  }, [entries]);
  const flat = sections.flatMap((s) => s.entries);


  const insert = (entry: MenuEntry) => {
    const start = trigger === "slash" ? 0 : caret - query.length - 1;
    const next = text.slice(0, start) + (trigger === "at" ? "@" : "") + entry.insert + (trigger === "at" ? " " : "") + text.slice(caret);
    setText(next);
    setTokens((cur) => pruneTokens(next, cur));
    const pos = start + (trigger === "at" ? 1 : 0) + entry.insert.length + (trigger === "at" ? 1 : 0);
    window.requestAnimationFrame(() => {
      const el = field.current;
      if (el) {
        fieldFocused.current = true;
        el.focus();
        el.setSelectionRange(pos, pos);
        setCaret(pos);
      }
    });
  };

  async function addFiles(list: File[]) {
    let accepted = list;
    if (agent.allowImages === false) {
      const nonImages = list.filter((f) => !f.type.startsWith("image/") && !IMAGE_PATH.test(f.name));
      if (nonImages.length !== list.length) {
        props.onError(agent.product + " does not support images in a message.");
      }
      accepted = nonImages;
      if (!accepted.length) return;
    }
    const added: Attachment[] = accepted.map((f, i) => ({
      key: Date.now() + ":" + i + ":" + f.name,
      name: f.name,
      image: f.type.startsWith("image/"),
      url: f.type.startsWith("image/") ? URL.createObjectURL(f) : undefined,
      size: f.size,
      sizeKnown: true,
    }));
    setAttachments((cur) => [...cur, ...added]);
    try {
      const paths = await uploadWorkbenchDrops(accepted, device);
      setAttachments((cur) => cur.map((a) => {
        const i = added.findIndex((x) => x.key === a.key);
        return i >= 0 ? { ...a, path: paths[i] } : a;
      }));
    } catch (err) {
      const message = errorMessage(err);
      setAttachments((cur) => cur.map((a) => (added.some((x) => x.key === a.key) ? { ...a, error: message } : a)));
      props.onError(message);
    }
  }

  function insertFolders(paths: string[]) {
    let nextText = text;
    let nextTokens = tokens;
    let pos = fieldFocused.current ? (field.current?.selectionStart ?? caret) : nextText.length;
    pos = snapToTokens(pos, resolveTokens(nextText, nextTokens));
    for (const path of paths) {
      const clean = path.replace(/\/+$/, "");
      const name = clean.split("/").pop() || path;
      tokenSeq.current += 1;
      const token: FolderToken = {
        id: "folder:" + Date.now() + ":" + tokenSeq.current,
        name,
        path,
      };
      const inserted = folderTokenText(name) + (nextText[pos] !== " " ? " " : "");
      nextText = nextText.slice(0, pos) + inserted + nextText.slice(pos);
      nextTokens = [...nextTokens, token];
      pos += inserted.length;
    }
    setText(nextText);
    setTokens(pruneTokens(nextText, nextTokens));
    setCaret(pos);
    pendingCaret.current = pos;
  }

  function addPaths(paths: string[], files: File[], dirs: string[]) {
    const dirCounts = new Map<string, number>();
    for (const d of dirs) {
      const name = d.replace(/\/+$/, "").split("/").pop() || d;
      if (name) dirCounts.set(name, (dirCounts.get(name) ?? 0) + 1);
    }
    const folderPaths: string[] = [];
    const filePaths: string[] = [];
    for (const path of paths) {
      const clean = path.replace(/\/+$/, "");
      const name = clean.split("/").pop() || path;
      const remaining = dirCounts.get(name) ?? 0;
      if (path.endsWith("/") || remaining > 0) {
        if (remaining > 0) dirCounts.set(name, remaining - 1);
        folderPaths.push(path);
      } else {
        filePaths.push(path);
      }
    }
    if (folderPaths.length) insertFolders(folderPaths);
    if (filePaths.length) {
      const added: Attachment[] = filePaths.map((path, i) => {
        const clean = path.replace(/\/+$/, "");
        const name = clean.split("/").pop() || path;
        const image = IMAGE_PATH.test(name);
        const file = files.find((f) => f.name === name);
        return {
          key: Date.now() + ":" + i + ":" + path,
          name,
          image,
          url: image && file ? URL.createObjectURL(file) : undefined,
          size: file ? file.size : 0,
          sizeKnown: !!file,
          path,
        };
      });
      setAttachments((cur) => [...cur, ...added]);
    }
  }

  const uploading = attachments.some((a) => !a.path && !a.error);

  const send = async () => {
    const body = composerBody(text, tokens);
    const paths = attachments.filter((a) => a.path).map((a) => a.path!);
    if ((!body && !paths.length) || disabled || starting || uploading || busy) return;
    setBusy(true);
    try {
      await chatSay(sessionId, body, paths, undefined, device);
      props.onSent(body, attachments.filter((a) => a.image && a.url).map((a) => a.url!));
      setText("");
      setTokens([]);
      setAttachments([]);
    } catch (err) {
      props.onError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const keys = (k: string[]) => {
    if (starting) return;
    chatKeys(sessionId, k, device).catch((err) => props.onError(errorMessage(err)));
  };

  const pickMode = (m: ChatMode) => {
    setMenu(null);
    if (starting) return;
    setPendingMode({ value: m, base: props.mode });
    chatMode(sessionId, m, device).catch((err) => {
      setPendingMode(null);
      props.onError(errorMessage(err));
    });
  };
  /* agy: its /model picker's models, read when the model menu opens. */
  const [agyModels, setAgyModels] = useState<ChatPickerModel[] | null>(null);
  const [agyLoading, setAgyLoading] = useState(false);
  const openAgyModels = () => {
    const open = menu !== "model";
    setMenu(open ? "model" : null);
    if (!open || agyModels || agyLoading) return;
    setAgyLoading(true);
    chatModels(sessionId, device)
      .then((r) => setAgyModels(r.models))
      .catch((err) => {
        setMenu(null);
        props.onError(errorMessage(err));
      })
      .finally(() => setAgyLoading(false));
  };
  const pickAgy = (model: string, effort?: string) => {
    if (!samePickerModel(agent.id, model, props.model)) {
      setPendingModel({ value: model, base: props.model });
      setMenu(null);
    }
    if (effort) setPendingEffort({ value: effort, base: props.effort });
    chatModel(sessionId, effort ? { model, effort } : { model }, device)
      /* Keep the list: the menu can still be open (an effort pick leaves it
         open), and the list is only read when the menu opens. */
      .then(() =>
        setAgyModels((list) =>
          list
            ? list.map((m) =>
                samePickerModel(agent.id, m.label, model)
                  ? { ...m, current: true, effort: effort ?? m.effort }
                  : { ...m, current: false, effort: "" },
              )
            : list,
        ),
      )
      .catch((err) => {
        setPendingModel(null);
        setPendingEffort(null);
        props.onError(errorMessage(err));
      });
  };

  const pickModel = (input: { model?: string; effort?: string }) => {
    if (input.model) {
      setPendingModel({ value: input.model, base: props.model });
      setMenu(null);
    }
    if (input.effort) setPendingEffort({ value: input.effort, base: props.effort });
    chatModel(sessionId, input, device).catch((err) => {
      if (input.model) setPendingModel(null);
      if (input.effort) setPendingEffort(null);
      props.onError(errorMessage(err));
    });
  };

  const touchInput = compact || (typeof window !== "undefined" && !!window.matchMedia?.("(pointer: coarse)").matches);
  const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (trigger && flat.length) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        setHl((h) => (h + 1) % flat.length);
        return;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        setHl((h) => (h - 1 + flat.length) % flat.length);
        return;
      }
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && trigger === "at" && !touchInput)) {
        e.preventDefault();
        insert(flat[hl]!);
        return;
      }
      if (e.key === "Enter" && !e.shiftKey && trigger === "slash" && !touchInput) {
        e.preventDefault();
        const entry = flat[hl]!;
        if (text.trim() === entry.label || text.trim() === entry.label.trim()) {
          void send();
        } else {
          insert(entry);
        }
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        setText(text.replace(/[/@][^\s]*$/, (m) => m));
        setCaret(-1);
        return;
      }
    }
    if (e.key === "Backspace" || e.key === "Delete") {
      const el = e.currentTarget;
      const startPos = el.selectionStart ?? caret;
      const endPos = el.selectionEnd ?? caret;
      if (startPos === endPos) {
        const list = resolveTokens(text, tokens);
        const inside = (s: TokenSpan) => startPos > s.start && startPos < s.end;
        const span =
          e.key === "Backspace"
            ? list.find((s) => s.end === startPos) ?? list.find(inside)
            : list.find((s) => s.start === startPos) ?? list.find(inside);
        if (span) {
          e.preventDefault();
          const next = text.slice(0, span.start) + text.slice(span.end);
          setText(next);
          setTokens((cur) => cur.filter((t) => t.id !== span.token.id));
          setCaret(span.start);
          pendingCaret.current = span.start;
          return;
        }
      }
    }
    if (!e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey && (e.key === "ArrowLeft" || e.key === "ArrowRight")) {
      const el = e.currentTarget;
      if (el.selectionStart === el.selectionEnd) {
        const pos = el.selectionStart ?? caret;
        const list = resolveTokens(text, tokens);
        const span = e.key === "ArrowLeft" ? list.find((s) => s.end === pos) : list.find((s) => s.start === pos);
        if (span) {
          e.preventDefault();
          const to = e.key === "ArrowLeft" ? span.start : span.end;
          setCaret(to);
          el.setSelectionRange(to, to);
          return;
        }
      }
    }
    /* On a phone Return is a new line; the send button sends (owner,
       2026-11-23). */
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && !touchInput) {
      e.preventDefault();
      void send();
      return;
    }
    if (e.key === "Tab" && e.shiftKey && agent.modes.length > 0) {
      e.preventDefault();
      keys(["shift+tab"]);
      return;
    }
    if (e.key === "Escape" && !text) {
      e.preventDefault();
      keys(["esc"]);
    }
  };

  const modeInfo = agent.modes.find((m) => m.id === shownMode) ?? agent.modes[0];
  const ctx = props.context;
  const pct = ctx && ctx.window ? Math.round((ctx.used / ctx.window) * 100) : 0;
  const menuOpen = !!trigger && caret >= 0 && !disabled;
  /* The / and @ list fits the room above the composer, so it stays in view
     when a phone keyboard shrinks the screen (owner, 2026-11-23). */
  const [menuMax, setMenuMax] = useState(0);
  useLayoutEffect(() => {
    if (!menuOpen) return;
    const measure = () => {
      const el = shell.current;
      const host = el?.closest(".wbc");
      if (!el || !host) return;
      const room = el.getBoundingClientRect().top - host.getBoundingClientRect().top - 12;
      setMenuMax(Math.max(120, Math.min(460, Math.floor(room))));
    };
    measure();
    const vv = window.visualViewport;
    vv?.addEventListener("resize", measure);
    window.addEventListener("resize", measure);
    return () => {
      vv?.removeEventListener("resize", measure);
      window.removeEventListener("resize", measure);
    };
  }, [menuOpen]);

  const backdropContent = useMemo(() => {
    if (!text) return null;
    const out: ReactNode[] = [];
    let pos = 0;
    for (const s of spans) {
      if (s.start > pos) out.push(text.slice(pos, s.start));
      out.push(
        <span key={s.token.id + ":" + s.start} className="wbc-pill">
          <Ic name="folder" size={11} className="wbc-pill-ic" />
          {text.slice(s.start, s.end)}
        </span>,
      );
      pos = s.end;
    }
    if (pos < text.length) out.push(text.slice(pos));
    if (text.endsWith("\n")) out.push("\u200b");
    return <>{out}</>;
  }, [text, spans]);

  let row = -1;
  return (
    <div className={"wbc-composer" + (compact ? " is-compact" : "")} ref={shell}>
      {menuOpen ? (
        <div
          className="wbc-bigmenu"
          role="listbox"
          aria-label={trigger === "slash" ? "Commands" : "Files"}
          style={menuMax ? { maxHeight: menuMax } : undefined}
          onMouseDown={(e) => e.preventDefault()}
        >
          <div className="wbc-bigmenu-head">
            <span className="wbc-bigmenu-title">{trigger === "slash" ? "Commands" : "Files"}</span>
            <span className="wbc-bigmenu-count">{trigger === "slash" ? (commands ? flat.length : "…") : flat.length + (worktree && worktree !== "-" ? " · " + worktree.replace(/^.*\//, "") : "")}</span>
            <span className="wb-spacer" />
            <span className="wbc-bigmenu-hint">type to filter</span>
          </div>
          <div className="wbc-bigmenu-list">
            {flat.length === 0 ? (
              <div className="wbc-bigmenu-empty">
                {trigger === "slash" ? (commands ? "No command matches" : "Loading commands…") : "No file matches"}
              </div>
            ) : (
              sections.map((s) => (
                <div key={s.name}>
                  <div className="wbc-bigmenu-sec">{s.name}</div>
                  {s.entries.map((entry) => {
                    row += 1;
                    const i = row;
                    return (
                      <button
                        key={entry.key}
                        type="button"
                        role="option"
                        aria-selected={i === hl}
                        className={"wbc-bigmenu-row" + (i === hl ? " is-hl" : "")}
                        ref={i === hl ? (el) => el?.scrollIntoView({ block: "nearest" }) : undefined}
                        onMouseEnter={() => setHl(i)}
                        onClick={() => insert(entry)}
                      >
                        {entry.icon ? <Ic name={entry.icon} size={14} /> : null}
                        <span className="wbc-bigmenu-label">{entry.label}</span>
                        {entry.desc ? <span className="wbc-bigmenu-desc">{entry.desc}</span> : null}
                        {entry.meta ? <span className="wbc-bigmenu-meta">{entry.meta}</span> : null}
                      </button>
                    );
                  })}
                </div>
              ))
            )}
          </div>
          {touchInput ? null : <div className="wbc-bigmenu-foot">↑↓ choose · ⇥ or Enter insert · Esc close</div>}
        </div>
      ) : null}
      {props.tray}
      <div className={"wbc-field" + (disabled ? " is-locked" : "")}>
        {attachments.length ? (
          <div className="wbc-attachments">
            {attachments.map((a) => {
              const meta = a.path || a.error ? attachmentMeta(a) : "";
              return (
                <div key={a.key} className={"wbc-att" + (a.image ? " is-image" : "") + (a.error ? " is-error" : "")} title={a.error || a.path || a.name}>
                  {a.image && a.url ? (
                    <img src={a.url} alt={a.name} />
                  ) : (
                    <>
                      <span className="wbc-att-ic">
                        <Ic name="file" size={15} />
                      </span>
                      <span className="wbc-att-body">
                        <span className="wbc-att-name">{a.name}</span>
                        {a.path || a.error ? (
                          meta ? <span className="wbc-att-meta">{meta}</span> : null
                        ) : (
                          <span className="wbc-att-progress">
                            <i />
                          </span>
                        )}
                      </span>
                    </>
                  )}
                  <button type="button" className="wbc-att-x" aria-label={"Remove " + a.name} onClick={() => setAttachments((cur) => cur.filter((x) => x.key !== a.key))}>
                    <Ic name="x" size={11} />
                  </button>
                </div>
              );
            })}
          </div>
        ) : null}
        <div className="wbc-field-row">
          {locked ? <Ic name="lock" size={14} className="wbc-lock" /> : null}
          <div className="wbc-input">
            <div className="wbc-backdrop" ref={backdrop} aria-hidden="true">
              {backdropContent}
            </div>
            <textarea
              ref={field}
              rows={1}
              value={text}
              disabled={disabled}
              placeholder={locked || (starting && !readOnly ? starting + " you can type already" : "") || (readOnly ? "View only: control is locked" : props.placeholder || (compact ? `Ask ${agent.name} anything…` : `Ask ${agent.name} anything…  / commands · @ files`))}
              onFocus={(e) => {
                fieldFocused.current = true;
                const el = e.target as HTMLTextAreaElement;
                const pos = snapToTokens(el.selectionStart ?? 0, resolveTokens(el.value, tokens));
                setCaret(pos);
              }}
              onChange={(e) => {
                const el = e.target as HTMLTextAreaElement;
                const next = el.value;
                const pos = snapToTokens(el.selectionStart ?? next.length, resolveTokens(next, tokens));
                if (pos !== el.selectionStart) el.setSelectionRange(pos, pos);
                setText(next);
                setTokens((cur) => pruneTokens(next, cur));
                setCaret(pos);
                setHl(0);
                if (backdrop.current) backdrop.current.scrollTop = el.scrollTop;
              }}
              onSelect={(e) => {
                fieldFocused.current = true;
                const el = e.target as HTMLTextAreaElement;
                const list = resolveTokens(el.value, tokens);
                const a = snapToTokens(el.selectionStart ?? 0, list);
                const b = snapToTokens(el.selectionEnd ?? 0, list);
                if (a !== el.selectionStart || b !== el.selectionEnd) el.setSelectionRange(a, b);
                setCaret(a);
                if (backdrop.current) backdrop.current.scrollTop = el.scrollTop;
              }}
              onScroll={(e) => {
                const el = e.target as HTMLTextAreaElement;
                if (backdrop.current) backdrop.current.scrollTop = el.scrollTop;
              }}
              onKeyDown={onKeyDown}
              onPaste={(e) => {
                const pasted = Array.from(e.clipboardData.files || []);
                if (pasted.length) {
                  e.preventDefault();
                  void addFiles(pasted);
                }
              }}
            />
          </div>
          {working && !text ? (
            <button type="button" className="wbc-send is-stop" aria-label="Stop (Esc)" data-tip="Stop · Esc" disabled={readOnly} onClick={() => keys(["esc"])}>
              <i />
            </button>
          ) : (
            <button type="button" className="wbc-send" aria-label="Send" disabled={disabled || !!starting || uploading || busy || (!text.trim() && !attachments.length)} onClick={() => void send()}>
              <Ic name="arrow-up" size={16} />
            </button>
          )}
        </div>
      </div>
      <div className="wbc-toolbar">
        <Anchor open={menu === "attach"}>
          <button type="button" className={"wbc-tool" + (menu === "attach" ? " is-on" : "")} aria-label="Attach" disabled={disabled} onClick={() => setMenu(menu === "attach" ? null : "attach")}>
            <Ic name="plus" size={15} />
          </button>
          <Pop className="wbc-pop-left" width={260}>
            <PopRow
              label="Upload file…"
              right="⌘U"
              onClick={() => {
                setMenu(null);
                fileInput.current?.click();
              }}
            />
            {agent.allowImages !== false ? (
              <PopRow
                label="Paste image from clipboard"
                right="⌘V"
                onClick={async () => {
                  setMenu(null);
                  try {
                    const itemsList = await navigator.clipboard.read();
                    const out: File[] = [];
                    for (const it of itemsList) {
                      const type = it.types.find((t) => t.startsWith("image/"));
                      if (type) {
                        const blob = await it.getType(type);
                        out.push(new File([blob], "pasted." + type.split("/")[1], { type }));
                      }
                    }
                    if (out.length) void addFiles(out);
                    else props.onError("The clipboard has no image.");
                  } catch {
                    props.onError("The browser did not allow reading the clipboard. Press ⌘V in the field instead.");
                  }
                }}
              />
            ) : null}
            {props.onOpenFiles ? (
              <PopRow
                label="Pick from the Files panel"
                onClick={() => {
                  setMenu(null);
                  props.onOpenFiles?.();
                }}
              />
            ) : null}
            <div className="wbc-pop-foot">Attachments are file paths {agent.name} reads</div>
          </Pop>
        </Anchor>
        <input
          ref={fileInput}
          type="file"
          multiple
          hidden
          onChange={(e) => {
            const list = Array.from(e.target.files || []);
            e.target.value = "";
            if (list.length) void addFiles(list);
          }}
        />
        {modeInfo ? (
          <Anchor open={menu === "mode"}>
            <button type="button" className={"wbc-tool wbc-mode tone-" + (modeInfo.tone || "plain") + (menu === "mode" ? " is-on" : "")} disabled={disabled || !!starting} onClick={() => setMenu(menu === "mode" ? null : "mode")}>
              <span>{modeInfo.short}</span>
              {!compact ? <kbd>⇧⇥</kbd> : null}
              <Ic name="chevron-down" size={12} />
            </button>
            <Pop className="wbc-pop-left" width={330}>
              {agent.modes.map((m) => (
                <PopRow key={m.id} label={m.label} desc={m.desc} tone={m.tone} checked={m.id === modeInfo.id} onClick={() => pickMode(m.id)} />
              ))}
              <div className="wbc-pop-foot">
                {agent.id === "codex" ? "⇧⇥ toggles Plan mode · presets use /permissions" : "⇧⇥ to cycle · sent as Shift+Tab"}
              </div>
            </Pop>
          </Anchor>
        ) : null}
        <span className="wb-spacer" />
        {/* Model and context show on the phone too (owner, 2026-11-23); the
            phone label drops the effort to fit the row. */}
        {agent.pickModel ? (
          <Anchor open={menu === "model"}>
            <button type="button" className={"wbc-tool" + (menu === "model" ? " is-on" : "")} disabled={disabled || !!starting} onClick={() => setMenu(menu === "model" ? null : "model")}>
              <span>
                {modelLabel(shownModel)}
                {shownEffort && !compact ? " · " + shownEffort : ""}
              </span>
              <Ic name="chevron-down" size={12} />
            </button>
            <Pop className="wbc-pop-right" width={300}>
              <div className="wbc-pop-sec">Model</div>
              {MODELS.map((m) => (
                <PopRow key={m.id} label={m.label} tag={m.tag} desc={m.desc} checked={sameModel(shownModel, m.id)} onClick={() => pickModel({ model: m.id })} />
              ))}
              <div className="wbc-pop-sec">Effort</div>
              <div className="wbc-seg">
                {EFFORTS.map((e) => (
                  <button key={e} type="button" className={e === shownEffort ? "is-on" : ""} onClick={() => pickModel({ effort: e })}>
                    {e}
                  </button>
                ))}
              </div>
              <div className="wbc-pop-foot">{working ? "Applies when Claude is idle" : "Applied in the terminal with /model and /effort"}</div>
            </Pop>
          </Anchor>
        ) : agent.canPickModel === false ? (
          shownModel ? (
            <span className="wbc-tool is-static">
              <span>
                {shownModel}
                {shownEffort && !compact ? " · " + shownEffort : ""}
              </span>
            </span>
          ) : null
        ) : (
          /* agy and Codex: the models and effort levels of their /model picker,
             which the daemon drives in the pane. */
          <Anchor open={menu === "model"}>
            <button type="button" className={"wbc-tool" + (menu === "model" ? " is-on" : "")} disabled={disabled || !!starting} onClick={openAgyModels}>
              <span>
                {pickerModelLabel(agent.id, shownModel)}
                {shownEffort && !compact ? " · " + shownEffort : ""}
              </span>
              <Ic name="chevron-down" size={12} />
            </button>
            <Pop className="wbc-pop-right" width={300}>
              <div className="wbc-pop-sec">Model</div>
              {!agyModels ? (
                <div className="wbc-pop-wait">
                  <Ic name="loader" size={13} className="wbc-spin" /> Reading the models from {agent.name}…
                </div>
              ) : (
                (() => {
                  const active = agyModels.find((m) => samePickerModel(agent.id, m.label, shownModel)) ?? agyModels.find((m) => m.current);
                  return (
                    <>
                      {agyModels.map((m) => (
                        <PopRow
                          key={m.label}
                          label={m.label}
                          desc={m.efforts?.length ? m.efforts.join(" · ") : undefined}
                          checked={active ? m.label === active.label : m.current}
                          onClick={() => pickAgy(m.label)}
                        />
                      ))}
                      {active?.efforts?.length ? (
                        <>
                          <div className="wbc-pop-sec">Effort</div>
                          <div className="wbc-seg">
                            {active.efforts.map((e) => (
                              <button key={e} type="button" className={sameEffort(e, shownEffort) ? "is-on" : ""} onClick={() => pickAgy(active.label, e)}>
                                {e}
                              </button>
                            ))}
                          </div>
                        </>
                      ) : null}
                    </>
                  );
                })()
              )}
              <div className="wbc-pop-foot">
                {working
                  ? "Applies when " + agent.name + " is idle"
                  : agent.id === "codex"
                    ? "Set with /model in the pane · this session only"
                    : "Set with /model in the pane · also " + agent.name + "'s default"}
              </div>
            </Pop>
          </Anchor>
        )}
        <Anchor open={menu === "ctx"} hover={!compact}>
          <button type="button" className={"wbc-tool wbc-ctx" + (menu === "ctx" ? " is-on" : "")} aria-label="Context" onClick={() => setMenu(menu === "ctx" ? null : "ctx")}>
            {ctx && !ctx.window ? null : <Donut pct={pct} />}
            <span>{ctx ? (ctx.window ? pct + "%" : fmtK(ctx.used)) : "–"}</span>
          </button>
          <Pop className="wbc-pop-right" width={280}>
            <div className="wbc-ctx-head">
              {ctx && !ctx.window ? null : <Donut pct={pct} size={36} />}
              <div>
                <div className="wbc-ctx-big">
                  {ctx ? fmtK(ctx.used) + (ctx.window ? " / " + fmtK(ctx.window) : "") + " tokens" : "No usage yet"}
                </div>
                <div className="wbc-ctx-sub">{ctx && !ctx.window ? "in context on the last turn" : pct + "% of context used"}</div>
              </div>
            </div>
            {ctx ? (
              <dl className="wbc-ctx-rows">
                <dt>Cache read</dt>
                <dd>{fmtK(ctx.cache_read)}</dd>
                <dt>New input</dt>
                <dd>{fmtK(ctx.input)}</dd>
                <dt>Last turn output</dt>
                <dd>{fmtK(ctx.output)}</dd>
                {ctx.window ? (
                  <>
                    <dt>Left before auto-compact</dt>
                    <dd>~{fmtK(Math.max(0, Math.round(ctx.window * 0.8) - ctx.used))}</dd>
                  </>
                ) : null}
              </dl>
            ) : null}
            {/* Claude, agy and Codex all take /compact (owner, 2026-12-17). */}
            <button
              type="button"
              className="wbc-pop-action"
              disabled={disabled || !!starting || working}
              onClick={() => {
                setMenu(null);
                chatSay(sessionId, "/compact", undefined, undefined, device).catch((err) => props.onError(errorMessage(err)));
              }}
            >
              Compact now <span>/compact</span>
            </button>
          </Pop>
        </Anchor>
      </div>
    </div>
  );
}

/* A toolbar menu opens right above its own button (decision 5). */
function Anchor({ open, hover, children }: { open: boolean; hover?: boolean; children: ReactNode }) {
  return <span className={"wbc-anchor" + (open ? " is-open" : "") + (hover ? " is-hover" : "")}>{children}</span>;
}

function Pop({ children, className, width }: { children: ReactNode; className: string; width: number }) {
  return (
    <div className={"wbc-pop " + className} style={{ width }} onMouseDown={(e) => e.stopPropagation()}>
      {children}
    </div>
  );
}

function PopRow({ label, tag, desc, right, tone, checked, onClick }: { label: string; tag?: string; desc?: string; right?: string; tone?: string; checked?: boolean; onClick: () => void }) {
  return (
    <button type="button" className={"wbc-pop-row" + (checked ? " is-checked" : "")} onClick={onClick}>
      <span className="wbc-pop-text">
        <span className={"wbc-pop-label" + (tone ? " tone-" + tone : "")}>
          {label}
          {tag ? <em className="wbc-pop-tag">{tag}</em> : null}
        </span>
        {desc ? <span className="wbc-pop-desc">{desc}</span> : null}
      </span>
      {right ? <kbd>{right}</kbd> : null}
      {checked ? <Ic name="check" size={14} /> : null}
    </button>
  );
}
