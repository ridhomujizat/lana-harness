import { createContext, memo, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Ic } from "../ui/icons";
import { Markdown, type PathLinker } from "../lib/markdown";
import { matchLinksInLine, type LinkMatch } from "./workbench-links";
import { errorMessage } from "../api/client";
import { previewWorkbenchFile, type WorkbenchSession } from "../api/workbench";
import {
  chatImageURL,
  chatKeys,
  chatOption,
  getChat,
  mergeItems,
  subscribeChat,
  type ChatItem,
  type ChatLive,
  type ChatMeta,
  type ChatUpdate,
} from "../api/workbench-chat";
import { Composer, modelLabel } from "./workbench-chat-composer";
import { AgentLogo, hasAgentLogo } from "./agent-logo";
import { createDragHover } from "./drag-hover";
import { FallbackCard, PermissionCard, PlanCard, QuestionCard, ScreenQuestionCard, type CardActions } from "./workbench-chat-cards";
import { BackgroundTray, SubagentRow, TasksContext } from "./workbench-chat-tasks";
import { CLAUDE_TESTED_VERSION, ackVersion, ackedVersion, isUntestedClaude } from "./workbench-chat-version";
import { ChatAgentContext, agyModelLabel, chatAgentInfo, codexModelLabel, useChatAgent } from "./workbench-chat-agent";
import { takeNativeDragPaths, type NativeDrag } from "./workbench-model";
import { ToolResultCard, workbenchToolMeta } from "./tool-cards";
import { useWbDevice, wbKey } from "./workbench-device";
import type { Starting } from "./workbench-chat-boot";
import { readChatCache, writeChatCache, type ChatConn } from "./workbench-chat-cache";
import { chatSupport } from "./workbench-chat-view";
import { SessionTaskCard } from "./workbench-tasks";
import type { CodingAgentLogEntry } from "../api/workbench-agents";
import { CodingAgentLogo } from "./coding-agent-parts";
import { answerClassText, answerWho, inlineAnswerLabel, parseTime } from "./coding-agent-model";

/* Spec 71: the Claude Code chat view of a Workbench pane. It reads the
   daemon's chat stream (the transcript plus a mirror of the screen) and is
   built from plain elements (owner decision 3). */

export interface ChatPaneProps {
  sessionId: string;
  session?: WorkbenchSession;
  /* The view is showing; the stream only runs while it is. */
  active: boolean;
  readOnly: boolean;
  compact: boolean;
  /* The agent this pane is about to run, while the pane is still a shell. */
  starting?: Starting | null;
  /* The pane has the keyboard. */
  focused?: boolean;
  /* The chat has something to show. */
  onReady?: () => void;
  onOpenTerminal: () => void;
  onOpenFiles?: () => void;
  /* Opens a path in the Files panel, as ⌘+click does in the terminal. */
  onOpenFile?: (link: string, fallback?: string) => void;
  /* Spec 101: set when hosted inside CodingAgentPanel. */
  controlledBy?: string;
  assignment?: string;
  answerLog?: CodingAgentLogEntry[];
}

export interface Pending {
  key: string;
  text: string;
  images: string[];
  queued: boolean;
  /* User/command item ids already present when sent, so repeated, short, or
     image-only queued messages never vanish against older transcript items. */
  baseUserIds?: string[];
}

export function filterPending(pending: Pending[], items: ChatItem[]): Pending[] {
  if (!pending.length) return pending;
  const users = items.filter((i) => i.kind === "user" || i.kind === "command");
  const consumed = new Set<string>();
  return pending.filter((p) => {
    const base = new Set(p.baseUserIds ?? []);
    const want = p.text.trim();
    const imageOnly = !want && p.images.length > 0;
    for (const u of users) {
      if (base.has(u.id) || consumed.has(u.id)) continue;
      if (imageOnly) {
        const hasImg = (u.images?.length ?? 0) > 0 || splitImagePaths(u.text || "").images.length > 0;
        if (hasImg) {
          consumed.add(u.id);
          return false;
        }
        continue;
      }
      const t = (u.kind === "command" ? (u.name || "") + (u.args ? " " + u.args : "") : plainUserText(u.text || "")).trim();
      const matched = !!t && !!want && (t === want || (want.length >= 40 && t.startsWith(want.slice(0, 60))));
      if (matched) {
        consumed.add(u.id);
        return false;
      }
    }
    return true;
  });
}

export type Block =
  | { type: "user"; item: ChatItem }
  | { type: "command"; item: ChatItem }
  | { type: "output"; item: ChatItem }
  | { type: "head"; key: string; model: string; at: string }
  | { type: "text"; item: ChatItem }
  | { type: "thinking"; item: ChatItem }
  | { type: "tools"; key: string; items: ChatItem[] }
  | { type: "question"; item: ChatItem }
  | { type: "plan"; item: ChatItem }
  | { type: "divider"; item: ChatItem }
  | { type: "turn_end"; item: ChatItem; text: string };

/* AskUserQuestion results read `…"Question?"="Answer"…`; show the answers. */
export function answerText(raw: string): string {
  const picks = [...raw.matchAll(/"[^"]*"="([^"]*)"/g)].map((m) => m[1]);
  if (picks.length) return picks.join(" · ");
  return raw.replace(/^User has answered[^:]*:\s*/i, "").slice(0, 160);
}

/* One row per question: the question and its answer. */
export function answerPairs(item: ChatItem): [string, string][] {
  const raw = item.answer || "";
  const pairs = [...raw.matchAll(/"([^"]*)"="([^"]*)"/g)].map((m) => [m[1]!, m[2]!] as [string, string]);
  if (pairs.length) return pairs;
  const q = item.questions?.[0]?.question || "Question";
  return [[q, raw ? answerText(raw) : ""]];
}

function hhmm(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  if (Number.isNaN(d.getTime()) || d.getUTCFullYear() < 1970) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}

function duration(ms: number): string {
  const s = Math.round(ms / 1000);
  if (s < 60) return s + "s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + "m " + (s % 60) + "s";
  return Math.floor(m / 60) + "h " + (m % 60) + "m";
}

function tokens(n: number): string {
  return n >= 1000 ? (n / 1000).toFixed(1) + "k tokens" : n + " tokens";
}

/* Claude Code can write the same tool_use twice (the second time with an
   empty input). Keep one item per tool_use_id: the first position, the
   richest input and the latest status and result. */
export function dedupeTools(items: ChatItem[]): ChatItem[] {
  const at = new Map<string, number>();
  const out: ChatItem[] = [];
  for (const item of items) {
    const key = item.tool_use_id;
    if (!key || (item.kind !== "tool" && item.kind !== "plan" && item.kind !== "question")) {
      out.push(item);
      continue;
    }
    const i = at.get(key);
    if (i === undefined) {
      at.set(key, out.length);
      out.push(item);
      continue;
    }
    const prev = out[i]!;
    const richer = (x: ChatItem) => JSON.stringify(x.input ?? {}).length + (x.plan?.length ?? 0) + (x.questions?.length ?? 0);
    const base = richer(item) > richer(prev) ? item : prev;
    out[i] = {
      ...base,
      id: prev.id,
      status: item.status && item.status !== "running" ? item.status : prev.status,
      result: item.result ?? prev.result,
      state: item.state && item.state !== "pending" ? item.state : prev.state,
      answered: item.answered || prev.answered,
      answer: item.answer || prev.answer,
      agent: item.agent ?? prev.agent,
    };
  }
  return out;
}

/* ExitPlanMode's input can lag behind the plan file Claude just wrote (Claude
   Code shows the file). Use the content of the last Write to a plans/ file
   before the plan item, when there is one. */
export function planTextFor(items: ChatItem[], plan: ChatItem): string {
  const at = items.findIndex((i) => i.id === plan.id);
  for (let i = at - 1; i >= 0; i--) {
    const it = items[i]!;
    if (it.kind === "plan") break;
    const path = typeof it.input?.file_path === "string" ? (it.input.file_path as string) : "";
    if (it.kind === "tool" && it.name === "Write" && /\/plans\/[^/]+\.md$/.test(path)) {
      const content = typeof it.input?.content === "string" ? (it.input.content as string) : it.diff?.new || "";
      if (content.trim()) return content;
    }
  }
  return "";
}

/* The plan of an approval prompt on screen that the transcript does not
   have yet: Claude Code 2.1.339 writes ExitPlanMode only once it is
   answered, so take the last Write to a plans/ file of the current turn. */
export function screenPlanText(items: ChatItem[]): string {
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]!;
    if (it.kind === "user" || it.kind === "command" || it.kind === "plan") return "";
    const path = typeof it.input?.file_path === "string" ? (it.input.file_path as string) : "";
    if (it.kind === "tool" && it.name === "Write" && /\/plans\/[^/]+\.md$/.test(path)) {
      const content = typeof it.input?.content === "string" ? (it.input.content as string) : it.diff?.new || "";
      if (content.trim()) return content;
    }
  }
  return "";
}

/* A block that shows nothing once the turn moves on: thinking, or an
   assistant line with no text. */
function isQuiet(b: Block): boolean {
  return b.type === "thinking" || (b.type === "text" && !(b.item.text || "").trim());
}

/* Groups the transcript items into what the chat shows (REQ-WC-052). */
export function toBlocks(items: ChatItem[]): Block[] {
  const out: Block[] = [];
  let needHead = true;
  let texts: string[] = [];
  for (const item of items) {
    switch (item.kind) {
      case "user":
        /* Claude Code records an Esc as a user line; show it as a marker. */
        if (/^\[Request interrupted/.test(item.text || "") && !item.images?.length) {
          out.push({ type: "divider", item: { ...item, kind: "divider", text: "Interrupted" } });
        } else {
          out.push({ type: "user", item });
        }
        needHead = true;
        break;
      case "command":
      case "output":
        out.push({ type: item.kind, item } as Block);
        needHead = true;
        break;
      case "divider":
        out.push({ type: "divider", item });
        needHead = true;
        break;
      case "turn_start":
        /* Codex writes task_started before the user message; it is not a
           visible block and must not emit an empty assistant header. */
        break;
      case "turn_end": {
        const parts = [];
        if (item.duration_ms) parts.push(duration(item.duration_ms));
        if (item.output_tokens) parts.push(tokens(item.output_tokens));
        out.push({ type: "turn_end", item, text: texts.join("\n\n") || parts.join(" · ") });
        (out[out.length - 1] as { text: string }).text = parts.join(" · ");
        texts = [];
        needHead = true;
        break;
      }
      default: {
        if (
          item.kind !== "assistant" &&
          item.kind !== "commentary" &&
          item.kind !== "thinking" &&
          item.kind !== "question" &&
          item.kind !== "plan" &&
          item.kind !== "tool"
        ) {
          break;
        }
        if (needHead) {
          out.push({ type: "head", key: "h:" + item.id, model: item.model || "", at: item.at || "" });
          needHead = false;
        }
        if (item.kind === "assistant" || item.kind === "commentary") {
          texts.push(item.text || "");
          out.push({ type: "text", item });
        } else if (item.kind === "thinking") {
          out.push({ type: "thinking", item });
        } else if (item.kind === "question") {
          out.push({ type: "question", item });
        } else if (item.kind === "plan") {
          out.push({ type: "plan", item });
        } else if (item.kind === "tool") {
          /* Thinking right before a tool goes into the step list, so it does
             not split the group and stays readable there (owner, 2026-11-23).
             Empty assistant lines in between are dropped. */
          let back = out.length - 1;
          while (back >= 0 && isQuiet(out[back]!)) back--;
          const moved = out.splice(back + 1).flatMap((b) => (b.type === "thinking" && (b.item.text || "").trim() ? [b.item] : []));
          const last = out[out.length - 1];
          if (last && last.type === "tools") last.items.push(...moved, item);
          else out.push({ type: "tools", key: "g:" + (moved[0] ?? item).id, items: [...moved, item] });
        }
      }
    }
  }
  /* The head shows the first model of its turn. */
  for (let i = 0; i < out.length; i++) {
    const b = out[i]!;
    if (b.type === "head" && !b.model) {
      for (let j = i + 1; j < out.length; j++) {
        const n = out[j]!;
        if (n.type === "head" || n.type === "user" || n.type === "command" || n.type === "divider" || n.type === "turn_end") break;
        if (n.type === "text" && n.item.model) {
          b.model = n.item.model;
          break;
        }
      }
    }
  }
  return out;
}

const VERB_TONE: Record<string, string> = { Write: "green", Edit: "amber", MultiEdit: "amber", Bash: "blue", Exec: "blue", Read: "", Grep: "", Glob: "" };

function groupSummary(items: ChatItem[]): string {
  let created = 0;
  let edited = 0;
  let commands = 0;
  let agents = 0;
  let running = 0;
  for (const t of items) {
    const verb = t.summary?.verb;
    if (isAgentTool(t)) agents++;
    else if (t.name === "Write" || verb === "Write") created++;
    else if (t.name === "Edit" || t.name === "MultiEdit" || t.name === "NotebookEdit" || verb === "Edit") edited++;
    else if (t.name === "Bash" || verb === "Bash" || verb === "Exec") commands++;
    if (t.status === "running") running++;
  }
  if (running) return "running…";
  const parts = [];
  if (created) parts.push(created + " written");
  if (edited) parts.push(edited + " edited");
  if (commands) parts.push(commands + (commands === 1 ? " command" : " commands"));
  if (agents) parts.push(agents + (agents === 1 ? " subagent" : " subagents"));
  return parts.join(" · ");
}

function DiffView({ diff }: { diff: { old: string; new: string } }) {
  const old = diff.old ? diff.old.split("\n") : [];
  const next = diff.new ? diff.new.split("\n") : [];
  return (
    <pre className="wbc-out wbc-diff">
      {old.map((l, i) => (
        <span key={"o" + i} className="del">
          {"- " + l + "\n"}
        </span>
      ))}
      {next.map((l, i) => (
        <span key={"n" + i} className="add">
          {"+ " + l + "\n"}
        </span>
      ))}
    </pre>
  );
}

function isAgentTool(item: ChatItem): boolean {
  return !!item.agent || item.name === "Agent" || item.name === "Task";
}

/* File paths in chat text open the Files panel (owner, 2026-11-23: "like
   in the terminal"). Plain text only links paths with a slash, so version
   numbers and "e.g" stay text; an inline code span may also be a bare file
   name with a letter extension. */
export function chatPathMatches(text: string): LinkMatch[] {
  return matchLinksInLine(text).filter((m) => m.text.replace(/:\d+(?::\d+)?$/, "").includes("/"));
}

export function chatCodePath(text: string): string | null {
  const s = text.trim();
  if (!s || s.includes("\n")) return null;
  /* A code span that is one absolute or ~/ path may hold spaces. */
  if (/\s/.test(s)) return /^(\/|~\/)/.test(s) && !s.includes("  ") ? s : null;
  const m = matchLinksInLine(s);
  if (m.length !== 1 || m[0]!.start !== 0 || m[0]!.end !== s.length) return null;
  const base = m[0]!.text.replace(/:\d+(?::\d+)?$/, "");
  if (!base.includes("/") && !/\.[A-Za-z][A-Za-z0-9]{0,7}$/.test(base)) return null;
  return m[0]!.text;
}

const OpenFileContext = createContext<((link: string, fallback?: string) => void) | null>(null);

const FILE_SCHEME = /^file:\/\//i;

/* A file:// link's readable path for the title: the scheme is stripped and
   percent escapes are decoded when they are valid, otherwise the raw text
   after the scheme is kept. */
export function pathLinkLabel(path: string): string {
  const scheme = FILE_SCHEME.exec(path);
  if (!scheme) return path;
  const raw = path.slice(scheme[0].length);
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

function PathLink({ path, short, children }: { path: string; short?: string; children: ReactNode }) {
  const open = useContext(OpenFileContext);
  if (!open) return <>{children}</>;
  return (
    <span
      role="link"
      tabIndex={0}
      className="wbc-path"
      title={"Open " + pathLinkLabel(path) + " in Files"}
      onClick={(e) => {
        e.stopPropagation();
        open(path, short);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter") open(path, short);
      }}
    >
      {children}
    </span>
  );
}

export const PATH_LINKER: PathLinker = {
  match: chatPathMatches,
  code: chatCodePath,
  url: (href) => (FILE_SCHEME.test(href) ? href : null),
  render: (path, node, key, short) => (
    <PathLink key={key} path={path} short={short}>
      {node}
    </PathLink>
  ),
};

/* Plain text with its paths linked. */
function LinkedText({ text }: { text: string }) {
  const out: ReactNode[] = [];
  let at = 0;
  for (const m of chatPathMatches(text)) {
    if (m.start > at) out.push(text.slice(at, m.start));
    out.push(
      <PathLink key={m.start} path={m.text} short={m.short}>
        {text.slice(m.start, m.end)}
      </PathLink>,
    );
    at = m.end;
  }
  if (at < text.length) out.push(text.slice(at));
  return <>{out}</>;
}

function ToolRow({ item }: { item: ChatItem }) {
  if (isAgentTool(item)) return <SubagentRow item={item} />;
  return <PlainToolRow item={item} />;
}

function PlainToolRow({ item: raw }: { item: ChatItem }) {
  const [open, setOpen] = useState(false);
  const [showRaw, setShowRaw] = useState(false);
  /* A background shell's row follows its task, not the launch result. */
  const { tasks } = useContext(TasksContext);
  /* Claude marks it in the input; agy only learns it from the result, so a
     shell task linked to this row by tool_use_id counts too. */
  const bg = raw.tool_use_id
    ? tasks.find((t) => t.tool_use_id === raw.tool_use_id && (raw.input?.run_in_background === true || t.kind === "shell"))
    : undefined;
  const item: ChatItem = bg
    ? {
        ...raw,
        status: bg.status === "running" ? "running" : bg.status === "completed" ? "done" : "error",
        summary: { verb: raw.summary?.verb || "Bash", target: raw.summary?.target || "", meta: bg.status === "running" ? "background" : "background · " + bg.status },
      }
    : raw;
  const s = item.summary;
  const verb = s?.verb || item.name || "Tool";
  const has = !!(item.diff || item.result?.text || item.result?.meta);
  const toolCard = useMemo(
    () => (open && !item.diff ? workbenchToolMeta(item.name || "", item.result) : null),
    [open, item.diff, item.name, item.result]
  );
  const renderedCard = toolCard ? <ToolResultCard name={toolCard.name} meta={toolCard.meta} /> : null;
  const openFile = useContext(OpenFileContext);
  const fileInput = item.input?.file_path ?? item.input?.notebook_path;
  const filePath = typeof fileInput === "string" && fileInput ? fileInput : "";
  return (
    <div className={"wbc-tool-row" + (open ? " is-open" : "")}>
      <div className="wbc-tool-head">
      <button type="button" className="wbc-tool-line" onClick={() => has && setOpen(!open)} aria-expanded={has ? open : undefined}>
        <span className={"wbc-tool-st st-" + (item.status || "running")}>
          {item.status === "done" ? <Ic name="check" size={13} /> : item.status === "error" ? <Ic name="x" size={13} /> : <Ic name="loader" size={13} />}
        </span>
        <span className={"wbc-verb tone-" + (VERB_TONE[verb] ?? "violet")}>{verb}</span>
        <span className="wbc-target">{s?.target || ""}</span>
        <span className="wb-spacer" />
        {s?.meta ? <span className={"wbc-meta" + (verb === "Write" ? " tone-green" : verb === "Edit" ? " tone-amber" : "")}>{s.meta}</span> : null}
        {has ? <Ic name={open ? "chevron-up" : "chevron-down"} size={12} /> : null}
      </button>
      {filePath && openFile ? (
        <button type="button" className="wbc-tool-open" aria-label={"Open " + filePath + " in Files"} data-tip="Open in Files" onClick={() => openFile(filePath)}>
          <Ic name="file-search" size={13} />
        </button>
      ) : null}
      </div>
      {open ? (
        item.diff ? (
          <DiffView diff={item.diff} />
        ) : renderedCard && !showRaw ? (
          <div className="wbc-out-card">
            {renderedCard}
            {item.result?.text ? (
              <button
                type="button"
                className="btn btn-ghost btn-sm tc-raw-toggle"
                onClick={() => setShowRaw(true)}
              >
                Show raw output
              </button>
            ) : null}
          </div>
        ) : (
          <>
            {renderedCard ? (
              <button
                type="button"
                className="btn btn-ghost btn-sm tc-raw-toggle"
                onClick={() => setShowRaw(false)}
              >
                Show card
              </button>
            ) : null}
            <pre className={"wbc-out" + (item.result?.is_error ? " is-error" : "")}>
              {item.result?.text}
              {item.result?.truncated ? "\n… " + item.result.lines + " lines" : ""}
            </pre>
          </>
        )
      ) : null}
    </div>
  );
}

export function ToolGroup({ items }: { items: ChatItem[] }) {
  /* Open while a step runs, folded once all are done (owner, 2026-11-23);
     a click overrides either way. */
  const tools = items.filter((i) => i.kind === "tool");
  const running = tools.some((i) => i.status === "running");
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  const open = userOpen ?? running;
  const setOpen = (v: boolean) => setUserOpen(v);
  return (
    <div className="wbc-group">
      <button type="button" className="wbc-group-head" onClick={() => setOpen(!open)} aria-expanded={open}>
        <Ic name={open ? "chevron-down" : "chevron-right"} size={13} />
        <span className="wbc-group-title">
          {tools.length} {tools.length === 1 ? "step" : "steps"}
        </span>
        <span className="wbc-group-sub">{groupSummary(tools)}</span>
      </button>
      {open ? (
        <div className="wbc-group-rows">
          {items.map((t) => (t.kind === "thinking" ? <ThinkingRow key={t.id} item={t} /> : <ToolRow key={t.id} item={t} />))}
        </div>
      ) : null}
    </div>
  );
}

/* A thinking step inside a tool group: its first line, the rest on click. */
function ThinkingRow({ item }: { item: ChatItem }) {
  const [open, setOpen] = useState(false);
  const text = (item.text || "").trim();
  const first = text.split("\n").find((l) => l.trim()) || "";
  return (
    <div className={"wbc-tool-row wbc-think-row" + (open ? " is-open" : "")}>
      <div className="wbc-tool-head">
        <button type="button" className="wbc-tool-line" onClick={() => setOpen(!open)} aria-expanded={open}>
          <span className="wbc-tool-st">
            <Ic name="brain" size={13} />
          </span>
          <span className="wbc-verb">Thinking</span>
          <span className="wbc-target">{open ? "" : first}</span>
          <span className="wb-spacer" />
          <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
        </button>
      </div>
      {open ? <div className="wbc-think-text">{text}</div> : null}
    </div>
  );
}

function Thinking({ item }: { item: ChatItem }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="wbc-thinking">
      <button type="button" onClick={() => item.text && setOpen(!open)}>
        <Ic name={open ? "chevron-down" : "chevron-right"} size={12} />
        Thinking
      </button>
      {open ? <div className="wbc-thinking-text">{item.text}</div> : null}
    </div>
  );
}

/* Pasted text arrives in the transcript wrapped as
   <pasted_content id="…">…</pasted_content id="…">. */
const PASTED = /<pasted_content id="([^"]*)">\n?([\s\S]*?)\n?<[/\\]pasted_content id="[^"]*["”]>/g;

export type UserPart = { kind: "text"; text: string } | { kind: "pasted"; text: string };

export function userParts(text: string): UserPart[] {
  const parts: UserPart[] = [];
  let last = 0;
  for (const m of text.matchAll(PASTED)) {
    const before = text.slice(last, m.index).trim();
    if (before) parts.push({ kind: "text", text: before });
    parts.push({ kind: "pasted", text: m[2] ?? "" });
    last = (m.index ?? 0) + m[0].length;
  }
  const rest = text.slice(last).trim();
  if (rest) parts.push({ kind: "text", text: rest });
  /* A message that is one paste (multi-line text from the chat composer
     arrives this way too) reads as plain text. */
  if (parts.length === 1 && parts[0]!.kind === "pasted") return [{ kind: "text", text: parts[0]!.text }];
  return parts.length ? parts : [{ kind: "text", text }];
}

export function plainUserText(text: string): string {
  return userParts(text)
    .map((p) => p.text)
    .join("\n\n");
}

function PastedBlock({ text }: { text: string }) {
  const lines = text.split("\n").length;
  const long = lines > 6 || text.length > 600;
  const [open, setOpen] = useState(!long);
  return (
    <div className={"wbc-pasted" + (open ? " is-open" : "")}>
      <button type="button" className="wbc-pasted-head" onClick={() => long && setOpen(!open)} aria-expanded={open}>
        <Ic name="clipboard" size={12} />
        <span>Pasted text · {lines} {lines === 1 ? "line" : "lines"}</span>
        {long ? <Ic name={open ? "chevron-up" : "chevron-down"} size={12} /> : null}
      </button>
      <div className={"wbc-pasted-text" + (open ? "" : " is-clipped")}>
        <LinkedText text={text} />
      </div>
    </div>
  );
}

/* Images sent from the chat (a phone upload goes to the daemon's drops
   folder and reaches Claude as a path) show as images, not paths (owner,
   2026-11-23). */
const IMAGE_PATH = /\.(png|jpe?g|gif|webp|heic|bmp|svg)$/i;

export function splitImagePaths(text: string): { text: string; images: string[] } {
  const images: string[] = [];
  let out = "";
  let at = 0;
  for (const m of chatPathMatches(text)) {
    if (!m.text.startsWith("/") || !IMAGE_PATH.test(m.text)) continue;
    images.push(m.text);
    out += text.slice(at, m.start);
    at = m.end;
  }
  out += text.slice(at);
  if (!images.length) return { text, images };
  /* Drop the quotes left around a removed path and the blank runs. */
  const cleaned = out
    .replace(/(['"])[ \t]*\1/g, "")
    .replace(/[ \t]{2,}/g, " ")
    .replace(/[ \t]+$/gm, "")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  return { text: cleaned, images };
}

const previewCache = new Map<string, Promise<string>>();

function PathImage({ path }: { path: string }) {
  const device = useWbDevice();
  const { sessionId } = useContext(TasksContext);
  const open = useContext(OpenFileContext);
  const [src, setSrc] = useState("");
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let alive = true;
    const key = wbKey(sessionId, device) + "\u0000" + path;
    let p = previewCache.get(key);
    if (!p) {
      p = previewWorkbenchFile(sessionId, path, undefined, device).then((d) => d.raw_url || d.url);
      previewCache.set(key, p);
      p.catch(() => previewCache.delete(key));
    }
    p.then((u) => alive && setSrc(u)).catch(() => alive && setFailed(true));
    return () => {
      alive = false;
    };
  }, [sessionId, path, device]);
  const name = path.replace(/^.*\//, "");
  if (failed) return <span className="wbc-img-missing">{name}</span>;
  return (
    <button type="button" className="wbc-img-thumb" title={name} onClick={() => open?.(path)}>
      {src ? <img src={src} alt={name} loading="lazy" /> : <span className="wbc-img-wait" />}
    </button>
  );
}

function UserText({ text, className }: { text: string; className?: string }) {
  const split = splitImagePaths(text);
  const parts = split.text ? userParts(split.text) : [];
  return (
    <>
      {split.images.length ? (
        <div className="wbc-user-images">
          {split.images.map((p) => (
            <PathImage key={p} path={p} />
          ))}
        </div>
      ) : null}
      {parts.length ? <UserBubble parts={parts} className={className} /> : null}
    </>
  );
}

function UserBubble({ parts, className }: { parts: UserPart[]; className?: string }) {
  return (
    <div className={"wbc-bubble" + (className ? " " + className : "")}>
      {parts.map((p, i) =>
        p.kind === "pasted" ? (
          <PastedBlock key={i} text={p.text} />
        ) : (
          <span key={i} className="wbc-bubble-text">
            <LinkedText text={p.text} />
          </span>
        ),
      )}
    </div>
  );
}

function CopyButton({ text, label = "Copy reply" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  if (!text) return null;
  return (
    <button
      type="button"
      className="wbc-copy"
      aria-label={label}
      data-tip={done ? "Copied" : label}
      onClick={() => {
        void navigator.clipboard?.writeText(text).then(() => {
          setDone(true);
          window.setTimeout(() => setDone(false), 1200);
        });
      }}
    >
      <Ic name={done ? "check" : "copy"} size={13} />
    </button>
  );
}

function InlineAnswerPill({
  entry,
  lanaAgent,
  compact,
}: {
  entry: CodingAgentLogEntry;
  lanaAgent?: string;
  compact?: boolean;
}) {
  const who = answerWho(entry, lanaAgent);
  const label = inlineAnswerLabel(entry, lanaAgent);
  const why = answerClassText(entry);
  const icon = who.kind === "owner" ? "user" : who.kind === "terminal" ? "square-terminal" : "shield-check";
  return (
    <div className={"wbc-allowed is-" + who.kind}>
      <Ic name={icon} size={13} />
      <span className="wbc-allowed-who">{label}</span>
      {entry.asked ? <code className="wbc-allowed-cmd">{entry.asked}</code> : null}
      {!compact && why ? <span className="wbc-allowed-why">{why}</span> : null}
    </div>
  );
}

function blockEndTime(block: Block): number {
  if (block.type === "head") return parseTime(block.at);
  if (block.type === "tools") {
    let latest = 0;
    for (const item of block.items) {
      const t = parseTime(item.at);
      if (t > latest) latest = t;
    }
    return latest;
  }
  return parseTime(block.item.at);
}

const BlockView = memo(function BlockView({
  block,
  sessionId,
  replyText,
  fromAgent,
  tiledHead,
}: {
  block: Block;
  sessionId: string;
  replyText: string;
  fromAgent?: string;
  tiledHead?: boolean;
}) {
  const device = useWbDevice();
  const agent = useChatAgent();
  switch (block.type) {
    case "user": {
      const it = block.item;
      return (
        <div className="wbc-user">
          {fromAgent ? <div className="wbc-user-from">from {fromAgent}</div> : null}
          {it.images?.length ? (
            <div className="wbc-user-images">
              {it.images.map((img) => {
                const [line, idx] = img.ref.split(/:(?=[^:]*$)/);
                return <img key={img.ref} src={chatImageURL(sessionId, line || img.ref, Number(idx || 0), device)} alt="" loading="lazy" />;
              })}
            </div>
          ) : null}
          {it.text ? <UserText text={it.text} /> : null}
          {it.text ? (
            <div className="wbc-msg-actions">
              <CopyButton text={plainUserText(it.text)} label="Copy message" />
            </div>
          ) : null}
        </div>
      );
    }
    case "command":
      return (
        <div className="wbc-user">
          <div className="wbc-bubble is-command">
            {block.item.name}
            {block.item.args ? " " + block.item.args : ""}
          </div>
        </div>
      );
    case "output":
      return block.item.text ? <pre className="wbc-out wbc-local">{block.item.text}</pre> : null;
    case "head": {
      const useTile = tiledHead || !hasAgentLogo(agent.id);
      return (
        <div className="wbc-head">
          <span className={"wbc-head-tile" + (useTile ? " is-cga" : "")}>
            {useTile ? <CodingAgentLogo agent={agent.id} size={20} /> : <AgentLogo agent={agent.id} size={18} />}
          </span>
          <span className="wbc-head-name">{agent.name}</span>
          <span className="wbc-head-meta">
            {[
              block.model ? (agent.id === "agy" ? agyModelLabel(block.model) : agent.id === "codex" ? codexModelLabel(block.model) : modelLabel(block.model)) : "",
              hhmm(block.at),
            ]
              .filter(Boolean)
              .join(" · ")}
          </span>
        </div>
      );
    }
    case "text":
      return (
        <div className="wbc-text">
          <Markdown text={block.item.text} pathLink={PATH_LINKER} />
          <div className="wbc-msg-actions">
            <CopyButton text={block.item.text || ""} label="Copy reply" />
          </div>
        </div>
      );
    case "thinking":
      return <Thinking item={block.item} />;
    case "tools":
      return <ToolGroup items={block.items} />;
    case "divider":
      return (
        <div className="wbc-divider">
          <span>{block.item.text}</span>
        </div>
      );
    case "turn_end":
      /* A turn with one text block needs no whole-reply copy: that block
         already has its own "Copy reply" button (owner, 2026-12-17). */
      if (!block.text && !replyText) return null;
      return (
        <div className="wbc-turn-end">
          <span>{block.text}</span>
          {replyText ? <CopyButton text={replyText} label="Copy the whole reply" /> : null}
        </div>
      );
    default:
      return null;
  }
});

/* The reply text of each turn, for its copy button. */
export function replyTexts(blocks: Block[]): Map<string, string> {
  const map = new Map<string, string>();
  let texts: string[] = [];
  for (const b of blocks) {
    /* Codex commentary blocks are progress notes, not part of the reply
       (owner, 2026-12-17). */
    if (b.type === "text" && b.item.kind === "assistant") texts.push(b.item.text || "");
    else if (b.type === "turn_end") {
      /* One text block already has its own "Copy reply" button; the turn-end
         copy is only for a reply split across two or more blocks (owner,
         2026-12-17). */
      if (texts.length >= 2) map.set(b.item.id, texts.join("\n\n"));
      texts = [];
    } else if (b.type === "user" || b.type === "command") texts = [];
  }
  return map;
}

const NO_CONN: ChatConn = { available: false, reason: "", agent: "", conversation: "", started: "", truncated: false };

/* How long a resumed conversation stays on screen after its agent started,
   while the daemon still looks for the agent's transcript. */
const RESUME_HOLD_MS = 15_000;
/* How long the composer waits for the started agent's own input box. */
const SETTLE_MS = 8_000;

/* Message shapes while a conversation loads; CSS shows them only when that
   takes a moment. */
function ChatSkeleton() {
  return (
    <div className="wbc-skel" role="status" aria-label="Loading the conversation">
      <div className="is-user" />
      <div style={{ width: "92%" }} />
      <div style={{ width: "78%" }} />
      <div style={{ width: "46%" }} />
      <div className="is-user is-short" />
      <div style={{ width: "86%" }} />
      <div style={{ width: "58%" }} />
    </div>
  );
}

export function ChatPane(props: ChatPaneProps) {
  const device = useWbDevice();
  const { sessionId, session, active, readOnly, compact } = props;
  const { starting = null, focused, onReady, controlledBy, assignment, answerLog } = props;
  const cacheKey = wbKey(sessionId, device);
  /* A new agent in this pane is a new conversation: no old one is shown. */
  const [cached] = useState(() => (starting && !starting.resume ? undefined : readChatCache(cacheKey)));
  const [items, setItems] = useState<ChatItem[]>(cached?.items ?? []);
  const [meta, setMeta] = useState<ChatMeta | null>(cached?.meta ?? null);
  const [screen, setScreen] = useState<ChatLive | null>(null);
  /* What the screen said before a start belongs to the shell or to the old
     agent. What it says during the start is only held back: the stream sends
     changes, so a trust question that came early would never come again. */
  const [wasStarting, setWasStarting] = useState(false);
  if (!!starting !== wasStarting) {
    setWasStarting(!!starting);
    if (starting) setScreen(null);
  }
  const live = starting ? null : screen;
  const [state, setState] = useState<ChatConn>(cached?.state ?? NO_CONN);
  const [loaded, setLoaded] = useState(false);
  const [pending, setPending] = useState<Pending[]>([]);
  const [toast, setToast] = useState("");
  const [drops, setDrops] = useState<{ files: File[]; paths?: string[]; dirs?: string[] } | null>(null);
  const [dragging, setDragging] = useState(false);
  const [dragHover] = useState(() => createDragHover(setDragging));
  useEffect(() => dragHover.end, [dragHover]);
  const [keyBusy, setKeyBusy] = useState(false);
  const [versionAck, setVersionAck] = useState(ackedVersion);
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);

  /* A resumed conversation is kept while its agent starts: the daemon may
     lose sight of it for a moment, and the chat must not blink. */
  const keepUntil = useRef(0);
  const resuming = !!starting?.resume;
  useEffect(() => {
    if (!resuming) return;
    keepUntil.current = Infinity;
    return () => {
      keepUntil.current = Date.now() + RESUME_HOLD_MS;
    };
  }, [resuming]);

  /* The agent runs before it reads its input: a message typed into the pane
     too early would be lost, so sending waits for the input box (or a dialog,
     or a running turn), but never for long. */
  const [settling, setSettling] = useState(!!starting);
  if (starting && !settling) setSettling(true);
  const seesAgent = !!live && (live.input_empty || !!live.dialog || live.state === "working" || live.state === "blocked");
  if (!starting && settling && seesAgent) setSettling(false);
  useEffect(() => {
    if (starting || !settling) return;
    const t = window.setTimeout(() => setSettling(false), SETTLE_MS);
    return () => window.clearTimeout(t);
  }, [starting, settling]);

  const apply = useCallback((u: ChatUpdate) => {
    setLoaded(true);
    if (u.reset && !u.available && u.reason !== "unsupported_agent" && Date.now() < keepUntil.current) {
      setState((s) => ({ ...s, available: false, reason: u.reason || "", agent: u.agent || s.agent }));
      setScreen(u.live ?? null);
      return;
    }
    setState((s) => ({
      available: u.available,
      reason: u.reason || "",
      agent: u.agent || s.agent,
      conversation: u.conversation?.id ?? (u.reset ? "" : s.conversation),
      started: u.conversation?.started ?? (u.reset ? "" : s.started),
      truncated: u.reset ? !!u.truncated_before : s.truncated,
    }));
    if (u.items || u.reset) setItems((cur) => mergeItems(cur, u));
    if (u.meta) setMeta(u.meta);
    if (u.live !== undefined) setScreen(u.live ?? null);
  }, []);

  useEffect(() => {
    if (!active) return;
    let stopped = false;
    const stop = subscribeChat(sessionId, (u) => !stopped && apply(u), undefined, device);
    return () => {
      stopped = true;
      stop();
    };
  }, [sessionId, active, apply, device]);

  useEffect(() => {
    if (state.available) writeChatCache(cacheKey, { items, meta, state });
  }, [cacheKey, items, meta, state]);

  const ready = loaded || items.length > 0 || !!starting;
  useEffect(() => {
    if (ready) onReady?.();
  }, [ready, onReady]);

  /* A sent message shows until the transcript has a new matching item (REQ-WC-053). */
  const shownPending = useMemo(() => filterPending(pending, items), [pending, items]);

  useEffect(() => {
    if (!toast) return;
    const t = window.setTimeout(() => setToast(""), 5000);
    return () => window.clearTimeout(t);
  }, [toast]);

  const view = useMemo(() => dedupeTools(items), [items]);
  const blocks = useMemo(() => toBlocks(view), [view]);

  /* Keep the view pinned to the bottom unless the owner scrolled up. */
  useLayoutEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [blocks, shownPending, live?.status, live?.dialog, active]);
  /* Images and diagrams grow after they are painted: stay at the bottom. */
  const column = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const col = column.current;
    if (!col || typeof ResizeObserver === "undefined") return;
    const pin = new ResizeObserver(() => {
      const el = scroller.current;
      if (el && stick.current) el.scrollTop = el.scrollHeight;
    });
    pin.observe(col);
    if (scroller.current) pin.observe(scroller.current);
    return () => pin.disconnect();
  }, []);

  const loadOlder = async () => {
    const first = items[0];
    if (!first) return;
    try {
      const u = await getChat(sessionId, first.id, device);
      const older = u.items ?? [];
      setItems((cur) => [...older.filter((o) => !cur.some((c) => c.id === o.id)), ...cur]);
      setState((s) => ({ ...s, truncated: !!u.truncated_before }));
    } catch (err) {
      setToast(errorMessage(err));
    }
  };

  const runKey = (fn: () => Promise<void>) => {
    if (keyBusy) return;
    setKeyBusy(true);
    fn()
      .catch((err) => setToast(errorMessage(err)))
      .finally(() => setKeyBusy(false));
  };

  const actions: CardActions = {
    keys: (k) => runKey(() => chatKeys(sessionId, k, device)),
    option: (index) => runKey(() => chatOption(sessionId, index, device)),
    openTerminal: props.onOpenTerminal,
    disabled: readOnly || keyBusy,
  };

  const working = live?.state === "working" || session?.agent_state === "working";
  const blocked = live?.state === "blocked" || session?.agent_state === "blocked";
  const dialog = live?.dialog ?? null;
  /* The transcript question still waiting: the newest one, unanswered, with
     no user message after it (an Esc leaves it unanswered for good). */
  const openQuestion = useMemo(() => {
    for (let i = view.length - 1; i >= 0; i--) {
      const it = view[i]!;
      if (it.kind === "user" || it.kind === "command") return undefined;
      if (it.kind === "question") return it.answered ? undefined : it;
    }
    return undefined;
  }, [view]);
  const lastPlanId = [...view].reverse().find((i) => i.kind === "plan")?.id;
  const openPlan = [...view].reverse().find((i) => i.kind === "plan" && i.state === "pending");
  const pendingTool = [...view].reverse().find((i) => i.kind === "tool" && i.status === "running");
  const mode = live?.mode || meta?.mode || "default";

  const replyFor = useMemo(() => replyTexts(blocks), [blocks]);

  const firstUserKey = useMemo(() => {
    if (!controlledBy) return "";
    const first = blocks.find((b) => b.type === "user");
    return first && "item" in first ? first.item.id : "";
  }, [blocks, controlledBy]);

  /* Spec 101: place each answer log pill right after the matching tool block
     (or chronologically by timestamp); any leftover entries sit after the last
     block, above the live spinner (design screens 3, 8, 10). */
  const answersPlacement = useMemo(() => {
    const afterBlock = new Map<number, CodingAgentLogEntry[]>();
    const tail: CodingAgentLogEntry[] = [];
    if (!controlledBy || !answerLog || !answerLog.length) {
      return { afterBlock, tail };
    }
    const pushAt = (idx: number, entry: CodingAgentLogEntry) => {
      const cur = afterBlock.get(idx);
      if (cur) cur.push(entry);
      else afterBlock.set(idx, [entry]);
    };
    for (const entry of answerLog) {
      const asked = (entry.asked || "").trim();
      let placed = -1;
      if (asked) {
        for (let i = blocks.length - 1; i >= 0; i--) {
          const b = blocks[i]!;
          if (b.type === "tools") {
            const hit = b.items.some((it) => {
              const target = (it.summary?.target || "").trim();
              const cmd = typeof it.input?.command === "string" ? it.input.command.trim() : "";
              return (target && (target === asked || target.includes(asked) || asked.includes(target))) ||
                (cmd && (cmd === asked || cmd.includes(asked) || asked.includes(cmd)));
            });
            if (hit) {
              placed = i;
              break;
            }
          }
        }
      }
      if (placed < 0) {
        const atMs = parseTime(entry.at);
        if (atMs > 0) {
          for (let i = 0; i < blocks.length; i++) {
            const bt = blockEndTime(blocks[i]!);
            if (bt > 0 && bt <= atMs) {
              placed = i;
            }
          }
        }
      }
      if (placed >= 0) pushAt(placed, entry);
      else tail.push(entry);
    }
    return { afterBlock, tail };
  }, [blocks, controlledBy, answerLog]);

  const agent = chatAgentInfo(starting?.agent || state.agent || session?.agent);
  const startVerb = starting?.resume ? "Resuming " : "Starting ";
  const [startText, setStartText] = useState("");
  const wantText = starting ? startVerb + agent.name + "…" : settling ? startText : "";
  if (wantText !== startText) setStartText(wantText);
  let lockedReason = "";
  if (blocked && (dialog || openQuestion || openPlan)) lockedReason = "Answer " + agent.name + "'s question above first";
  else if (blocked) lockedReason = "Answer in the terminal first";

  const cardFor = () => {
    if (!blocked && !dialog) return null;
    if (openQuestion && (blocked || dialog?.kind === "question")) return null; /* shown inline */
    if (openPlan && (blocked || dialog?.kind === "plan")) return null; /* shown inline */
    if (dialog && dialog.options.length && dialog.kind === "question") return <ScreenQuestionCard dialog={dialog} actions={actions} />;
    if (dialog && dialog.options.length && dialog.kind === "plan") {
      const item: ChatItem = { id: "screen-plan", kind: "plan", state: "pending", plan: screenPlanText(view) };
      return <PlanCard dialog={dialog} item={item} actions={actions} />;
    }
    if (dialog && dialog.options.length) return <PermissionCard dialog={dialog} pending={pendingTool} actions={actions} />;
    /* Until the screen state has arrived the dialog is unknown, not
       unreadable: no fallback card on the first frames of the stream. */
    if (blocked && live) return <FallbackCard actions={actions} />;
    return null;
  };

  /* A new Claude session has no transcript yet: show an empty chat with
     the composer, so the first message can be typed here (owner feedback
     2026-11-23). */
  /* The daemon's "no agent" can be older than the session on screen. */
  const reason = state.reason === "no_agent" && chatSupport(session?.agent) === "yes" ? "waiting" : state.reason;
  const fresh = !!starting || (loaded && !state.available && reason === "waiting");
  if (loaded && !state.available && !fresh) {
    return (
      <ChatAgentContext.Provider value={agent}>
      <div className="wbc">
        <div className="wbc-empty">
          {reason === "waiting" ? <Ic name="loader" size={18} className="wbc-spin" /> : <Ic name="message-square" size={18} />}
          <div className="wbc-empty-title">
            {reason === "waiting"
              ? "Waiting for the " + agent.product + " conversation…"
              : reason === "unsupported_agent"
                ? "Chat is not available for this agent yet"
                : agent.product + " is not running in this pane"}
          </div>
          <div className="wbc-empty-text">
            {reason === "waiting"
              ? "The chat appears once the conversation id is known and the first message is in the transcript."
              : "Start " + agent.command + " in the terminal, then switch to Chat."}
          </div>
          {dialog && dialog.options.length ? (
            <div className="wbc-empty-card">
              <PermissionCard dialog={dialog} actions={actions} />
            </div>
          ) : (
            <button type="button" className="wbc-btn" onClick={props.onOpenTerminal}>
              Open terminal
            </button>
          )}
        </div>
      </div>
      </ChatAgentContext.Provider>
    );
  }

  const tasks = meta?.tasks ?? [];
  /* Foreground subagents that are still running join the tray too. */
  const trayTasks = [
    ...tasks,
    ...view
      .filter((i) => i.kind === "tool" && (i.name === "Agent" || i.name === "Task") && i.status === "running")
      .filter((i) => !tasks.some((t) => t.tool_use_id === i.tool_use_id || (i.agent && t.id === i.agent.agent_id)))
      .map((i) => ({
        id: i.id,
        kind: "agent",
        tool_use_id: i.tool_use_id,
        title: (typeof i.input?.description === "string" ? (i.input.description as string) : "") || i.summary?.target || "Subagent",
        agent_type: typeof i.input?.subagent_type === "string" ? (i.input.subagent_type as string) : "",
        status: "running",
        started: i.at,
      })),
  ];
  return (
    <ChatAgentContext.Provider value={agent}>
    <OpenFileContext.Provider value={props.onOpenFile ?? null}>
    <TasksContext.Provider value={{ sessionId, tasks }}>
    <div
      className={"wbc" + (compact ? " is-compact" : "")}
      onDragOver={(e) => {
        if (readOnly || !Array.from(e.dataTransfer.types).includes("Files")) return;
        e.preventDefault();
        dragHover.over();
      }}
      onDragLeave={(e) => dragHover.leave(e.currentTarget, e.relatedTarget)}
      onDrop={(e) => {
        if (readOnly) return;
        e.preventDefault();
        dragHover.end();
        const holder = window as unknown as { lanaNativeDrag?: NativeDrag | null };
        const list = Array.from(e.dataTransfer.files || []);
        /* Read the items synchronously: the drag lives only during the event. */
        const dirs: string[] = [];
        for (const item of Array.from(e.dataTransfer.items || [])) {
          const entry = (item as { webkitGetAsEntry?: () => { isDirectory?: boolean; name?: string } | null }).webkitGetAsEntry?.();
          if (entry?.isDirectory && entry.name) dirs.push(entry.name);
        }
        /* A folder may bring no File at all: the native paths still count. */
        const paths = Array.from(e.dataTransfer.types).includes("Files") ? takeNativeDragPaths(holder, Date.now()) : null;
        /* The app's paths are on this laptop: a linked one gets the files. */
        if (device && paths) {
          if (list.length && !dirs.length) setDrops({ files: list });
          else setToast("Only files can be dropped on a linked laptop's chat.");
          return;
        }
        if (paths || list.length) {
          setDrops({ files: list, paths: paths ?? undefined, dirs: dirs.length ? dirs : undefined });
        } else {
          holder.lanaNativeDrag = null;
        }
      }}
    >
      <div
        className="wbc-scroll"
        ref={scroller}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
        }}
      >
        <div className="wbc-col" ref={column}>
          {agent.id === "claude" && meta && isUntestedClaude(meta.version) && versionAck !== meta.version ? (
            <div className="wbc-banner" role="status">
              <Ic name="info" size={14} />
              <span>
                Claude Code {meta.version} is newer than the version this chat was tested with ({CLAUDE_TESTED_VERSION}). If a question or
                permission card looks wrong, answer it in the terminal.
              </span>
              <span className="wb-spacer" />
              <button type="button" className="wbc-link" onClick={props.onOpenTerminal}>
                Open terminal
              </button>
              <button
                type="button"
                className="wbc-link"
                onClick={() => {
                  ackVersion(meta.version);
                  setVersionAck(meta.version);
                }}
              >
                Got it
              </button>
            </div>
          ) : null}
          {meta && meta.unknown_lines > 0 ? (
            <div className="wbc-banner">
              <Ic name="triangle-alert" size={14} />
              <span>
                {agent.product} {meta.version ? meta.version + ": " : ""}{meta.unknown_lines} unknown transcript {meta.unknown_lines === 1 ? "line was" : "lines were"} skipped.
              </span>
              <span className="wb-spacer" />
              <button type="button" className="wbc-link" onClick={props.onOpenTerminal}>
                Open terminal
              </button>
            </div>
          ) : null}
          {state.truncated ? (
            <button type="button" className="wbc-older" onClick={() => void loadOlder()}>
              Show earlier messages
            </button>
          ) : null}
          {state.conversation ? (
            <div className="wbc-divider is-session">
              <span>
                Conversation {state.conversation.slice(0, 8)} · from the {agent.product} transcript
                {state.started ? " · started " + hhmm(state.started) : ""}
              </span>
            </div>
          ) : null}
          {!loaded && !items.length && (!starting || resuming) ? <ChatSkeleton /> : null}
          {fresh && !items.length && (loaded || !resuming) ? (
            controlledBy && assignment ? (
              <div className="wbc-user">
                <div className="wbc-user-from">from {controlledBy}</div>
                <UserText text={assignment} />
              </div>
            ) : (
              <div className="wbc-fresh">
                <span className="wbc-head-tile">
                  {hasAgentLogo(agent.id) ? <AgentLogo agent={agent.id} size={28} /> : <CodingAgentLogo agent={agent.id} size={28} />}
                </span>
                <div className="wbc-fresh-title">
                  {starting ? startVerb + agent.product + "…" : "New " + agent.product + " conversation"}
                </div>
                <div className="wbc-fresh-text">Ask anything below. The message is typed into this pane's {agent.command}.</div>
                {starting && compact ? (
                  <button type="button" className="wbc-link" onClick={props.onOpenTerminal}>
                    Open terminal
                  </button>
                ) : null}
              </div>
            )
          ) : null}
          {blocks.map((b, bi) => {
            const key = "item" in b ? b.item.id : b.key;
            const after = answersPlacement.afterBlock.get(bi);
            const pills = after?.length
              ? after.map((entry, ei) => (
                  <InlineAnswerPill
                    key={"ans:" + key + ":" + entry.ask_id + ":" + ei}
                    entry={entry}
                    lanaAgent={controlledBy}
                    compact={compact}
                  />
                ))
              : null;
            /* Thinking says nothing once the step is past: it shows only as
               the live tail of a running turn (owner, 2026-11-23). */
            if (b.type === "thinking" && !(working && bi === blocks.length - 1)) return pills;
            if (b.type === "question") {
              /* Moving the cursor can flip the agent state to idle for a
                 moment; an open question dialog on screen keeps the card. */
              const isOpen = !b.item.answered && b.item.id === openQuestion?.id && (blocked || dialog?.kind === "question");
              /* The screen is the truth while the dialog is open (cursor,
                 ticks, tab): Claude Code 2.1.339 writes the question to the
                 transcript before it is answered, and the transcript card
                 cannot see what the terminal holds. */
              const qNode = isOpen && dialog?.kind === "question" && dialog.options.length ? (
                <ScreenQuestionCard dialog={dialog} actions={actions} />
              ) : isOpen ? (
                <QuestionCard item={b.item} dialog={dialog} actions={actions} />
              ) : (
                <div className="wbc-answered">
                  {answerPairs(b.item).map(([q, a], n) => (
                    <div key={n} className="wbc-answered-row">
                      <Ic name="message-square" size={13} />
                      <span>{q}</span>
                      {a ? <em>{a}</em> : null}
                    </div>
                  ))}
                </div>
              );
              return pills ? (
                <div key={key} className="wbc-step-wrap">
                  {qNode}
                  {pills}
                </div>
              ) : (
                <div key={key} className="wbc-step-wrap">{qNode}</div>
              );
            }
            if (b.type === "plan") {
              const text = planTextFor(view, b.item);
              /* A pending plan followed by a newer plan was sent back. */
              const superseded = b.item.state === "pending" && b.item.id !== lastPlanId;
              const shown = { ...b.item, ...(text ? { plan: text } : {}), ...(superseded ? { state: "rejected" as const } : {}) };
              return (
                <div key={key} className="wbc-step-wrap">
                  <PlanCard item={shown} dialog={b.item.id === openPlan?.id ? dialog : null} actions={actions} />
                  {pills}
                </div>
              );
            }
            const node = (
              <BlockView
                key={key}
                block={b}
                sessionId={sessionId}
                replyText={b.type === "turn_end" ? replyFor.get(b.item.id) || "" : ""}
                fromAgent={b.type === "user" && key === firstUserKey ? controlledBy : undefined}
                tiledHead={Boolean(controlledBy)}
              />
            );
            if (!pills) return node;
            return (
              <div key={key} className="wbc-step-wrap">
                {node}
                {pills}
              </div>
            );
          })}
          {answersPlacement.tail.map((entry, ei) => (
            <InlineAnswerPill
              key={"ans:tail:" + entry.ask_id + ":" + ei}
              entry={entry}
              lanaAgent={controlledBy}
              compact={compact}
            />
          ))}
          {working && live?.status ? (
            <div className="wbc-status">
              <Ic name="loader" size={13} className="wbc-spin" />
              <span className="wbc-status-text">{live.status.replace(/^[·✢✳✶✻✽*]\s+/, "")}</span>
            </div>
          ) : working ? (
            <div className="wbc-status is-quiet">
              <Ic name="loader" size={13} className="wbc-spin" />
              <span className="wbc-status-text">Working…</span>
            </div>
          ) : null}
          {cardFor()}
          {/* Spec 99: the managed task this conversation started. */}
          <SessionTaskCard sessionId={sessionId} />
          {shownPending.map((p) => {
            const queuedOnly = shownPending.filter((x) => x.queued);
            const pos = queuedOnly.indexOf(p) + 1;
            const queuedLabel = queuedOnly.length > 1 ? `Queued ${pos}/${queuedOnly.length}` : "Queued";
            return (
            <div key={p.key} className="wbc-user">
              {p.images.length ? (
                <div className="wbc-user-images">
                  {p.images.map((src) => (
                    <img key={src} src={src} alt="" />
                  ))}
                </div>
              ) : null}
              {p.text ? <UserText text={p.text} className={p.queued ? "is-queued" : "is-sending"} /> : null}
              {p.queued ? (
                <div className="wbc-queued">
                  {queuedLabel} · sent when {agent.name} finishes ·{" "}
                  <button type="button" className="wbc-link" onClick={() => setPending((cur) => cur.filter((x) => x.key !== p.key))}>
                    Hide
                  </button>
                </div>
              ) : null}
            </div>
            );
          })}
        </div>
      </div>
      {dragging ? (
        <div className="wbc-drop">
          <Ic name="file" size={20} />
          <div className="wbc-drop-title">Drop files to attach</div>
          <div className="wbc-drop-text">Images, text, PDF, folders · its path goes into the message</div>
        </div>
      ) : null}
      {toast ? (
        <div className="wbc-toast" role="status">
          {toast}
        </div>
      ) : null}
      <div className="wbc-dock">
        <Composer
          sessionId={sessionId}
          cwd={session?.cwd || session?.dir || ""}
          locked={lockedReason}
          starting={wantText}
          focused={focused}
          working={!!working}
          readOnly={readOnly}
          compact={compact}
          mode={mode}
          model={live?.model || meta?.model || ""}
          effort={live?.effort || meta?.effort || ""}
          context={items.length ? meta?.context : undefined}
          onSent={(text, images) => {
            stick.current = true;
            const baseUserIds = items.filter((i) => i.kind === "user" || i.kind === "command").map((i) => i.id);
            setPending((cur) => [...cur, { key: Date.now() + ":" + cur.length, text, images, queued: !!working, baseUserIds }]);
          }}
          onError={setToast}
          onOpenFiles={props.onOpenFiles}
          dropFiles={drops ? drops.files : null}
          dropPaths={drops ? drops.paths ?? null : null}
          dropDirs={drops ? drops.dirs ?? null : null}
          onDropsTaken={() => setDrops(null)}
          tray={trayTasks.length ? <BackgroundTray tasks={trayTasks} /> : null}
          placeholder={controlledBy ? `Message ${agent.product}…` : undefined}
        />
        {!compact && !controlledBy ? (
          <div className="wbc-hint">
            {wantText ? (
              <>
                <Ic name="loader" size={11} className="wbc-spin" /> {wantText}{" "}
                <button type="button" className="wbc-link" onClick={props.onOpenTerminal}>
                  Open terminal
                </button>
              </>
            ) : working
              ? agent.name + " is working: new messages join its queue · ■ = Esc"
              : "Enter to send · ⇧Enter new line · Esc to stop — typed into the same " + agent.command + " terminal"}
          </div>
        ) : null}
      </div>
    </div>
    </TasksContext.Provider>
    </OpenFileContext.Provider>
    </ChatAgentContext.Provider>
  );
}
