import { useVisibleActivity } from "../lib/use-visible-activity";
import { applyDiscussionEvent } from "../lib/discussion";
import { DiscussionCard } from "./discussion";
import type { DiscussionLog } from "../lib/discussion";
import { parseAttachmentBlock, type MessageFile } from "../lib/attachment-blocks";
import { AgentFiles, FoldText, MessageFiles, type UserAttachment } from "./message-files";
import { memo, useEffect, useRef, useState } from "react";
import type { AvatarMood } from "../lib/pixel-avatar";
import { getEvent } from "../api/sessions";
import type { SessionContentBlock, SessionEvent, UserMessagePayload, JobNoticePayload } from "../api/sessions";
import { backgroundTool, contentText, cut, jobNoticeOf, knowledgeCompiledLine, memoryOpLine, primaryArg, toolStatusWord, userMessageText } from "../lib/format";
import { Markdown } from "../lib/markdown";
import { Ic } from "../ui/icons";
import { Button } from "../ui/gr8r";
import { AgentFace, gr8rColor, TypingDots } from "./presence";
import { useAgentAvatar } from "../lib/avatar-store";
import { AgentAvatar } from "./agent-avatar";
import { useSessionDevice } from "./session-device";
import { TeamBlock } from "./team";
import type { TeamChildRequest } from "./team";
import { ToolResultCard } from "./tool-cards";
import { QuestionRecord, questionRecordOf } from "./question-record";

/* One assistant turn of the chat view (REQ-WEB-038). The turn block is kept
   separate from the session view so a team block (spec #10) can wrap or
   replace it later without rewriting the chat view. */


const READ_TOOLS = new Set(["read_file", "skill_load", "memory_read"]);
const SEARCH_TOOLS = new Set(["glob", "grep"]);
const WRITE_TOOLS = new Set(["write_file", "edit_file", "memory_write"]);
const COMMAND_TOOLS = new Set(["bash", "terminal"]);
const FETCH_TOOLS = new Set(["web_fetch", "web_search"]);
const DELEGATE_TOOLS = new Set(["task", "task_continue"]);
/* REQ-AGF-006: send_file counts as its own category ("Sent 2 files"). */
const SEND_TOOLS = new Set(["send_file"]);

const CATEGORY_ORDER = [
  "read",
  "search",
  "write",
  "send",
  "command",
  "fetch",
  "delegate",
  "other",
];

export interface TurnApproval {
  request_id: string;
  call_id: string;
  tool: string;
  risk: string;
  label: string;
  decided: string;
}

export interface TurnStep {
  key: string;
  callId: string;
  name: string;
  input: unknown;
  status: string;
  output: unknown;
  meta?: Record<string, unknown>;
  approval: TurnApproval | null;
  /* The model step the call ran in, from the turn's step/start events. */
  step?: number;
  /* view=chat: the server cut the input or the output; the seqs of the events
     and their session let StepRow fetch the full text on demand. */
  inputTruncated?: boolean;
  outputTruncated?: boolean;
  outputLength?: number;
  callSeq?: number;
  resultSeq?: number;
  sessionId?: string;
}

export interface TurnUserText {
  key: string;
  text: string;
  /* API-TFB-004: a continue message renders as a chip, not an owner bubble. */
  continue?: boolean;
  /* API-ATT-004: the image attachments of an owner message, in order. */
  attachments?: UserAttachmentRef[];
  /* API reply: set when the owner message replies to an automation message. */
  replyTo?: ReplyTarget;
  /* When the owner sent it (ms), for the bubble's time line. */
  at?: number;
}

/* ReplyTarget is a reply the owner is writing or that an owner message already
   carries: the seq of the automation message, its source and name, and the
   quoted text. */
export interface ReplyTarget {
  seq: number;
  source: string;
  sourceName: string;
  text: string;
}

/* The label of a reply target, e.g. "Replying to workflow Daily brief". */
export function replyTargetLabel(source: string, sourceName: string): string {
  const name = sourceName ? source + " " + sourceName : source;
  return "Replying to " + (name || "message");
}

/* The first non-empty line of a quoted message, trimmed and cut short. */
export function quoteLine(text: string, max = 90): string {
  const first = String(text || "")
    .split("\n")
    .find((line) => line.trim().length > 0);
  return cut((first || "").trim(), max);
}

/* UserAttachmentRef is a stored attachment of an owner message: an image block,
   or (REQ-CHF-001) the text block of another file. The reader turns it into a
   URL (API-ATT-003). */
export interface UserAttachmentRef {
  path: string;
  mediaType: string;
  file?: MessageFile;
}

export type { UserAttachment };

export type TurnSegment =
  | {
      kind: "text";
      key: string;
      text: string;
      /* API reply: the seq of the assistant/message event, so a sourced message
         can be replied to. */
      seq?: number;
      /* API-WF-005: a message the runtime delivered out of band carries its
         source ("workflow") and the source's name. */
      source?: string;
      sourceName?: string;
      /* Group rooms: an agent's reply and what it used. */
      agentMeta?: AgentReplyMeta;
    }
  | { kind: "thinking"; key: string; text: string }
  | { kind: "step"; key: string; step: TurnStep };

/* Group rooms: a reply's pass/fail state and the tools, notes and files the
   agent used (assistant/message with source "agent"). */
export interface AgentReplyMeta {
  /* The agent's own turn behind the reply, to show its steps like a chat. */
  childSessionId: string;
  childTurnId: string;
  passed: boolean;
  failed: boolean;
  tools: Record<string, number>;
  notes: string[];
  files: string[];
}

export interface TurnGroup {
  agentMeta?: AgentReplyMeta;
  kind: "text" | "thinking" | "activity";
  key: string;
  text?: string;
  steps?: TurnStep[];
  seq?: number;
  source?: string;
  sourceName?: string;
}

/* The public turn shape keeps the stub's optional fields and index signature so
   the team panel can accept a live child turn; buildTurns returns the fuller
   ChatTurn below. */
export interface Turn {
  id?: string;
  key?: string;
  startedAt?: number;
  lastAt?: number;
  endedAt?: number;
  running?: boolean;
  quiet?: boolean;
  hidden?: boolean;
  stopReason?: string;
  error?: unknown;
  userTexts?: TurnUserText[];
  /* REQ-JBN-020: ended-job notices attached to this turn's start. */
  jobNotices?: TurnJobNotice[];
  segments?: TurnSegment[];
  steps?: TurnStep[];
  approvals?: Map<string, TurnApproval>;
  groups?: TurnGroup[];
  stepCount?: number;
  currentStep?: number;
  /* REQ-MEM-030: muted memory-capture lines, one per applied operation. */
  notes?: string[];
  sentFiles?: SentFileRef[];
  [key: string]: unknown;
}

export interface ChatTurn extends Turn {
  id: string;
  key: string;
  startedAt: number;
  lastAt: number;
  endedAt: number;
  running: boolean;
  stopReason: string;
  error: unknown;
  userTexts: TurnUserText[];
  jobNotices: TurnJobNotice[];
  segments: TurnSegment[];
  steps: TurnStep[];
  approvals: Map<string, TurnApproval>;
  groups: TurnGroup[];
  stepCount: number;
  currentStep: number;
  notes: string[];
  /* REQ-AGF-005: the files the agent sent in this turn (file/sent events). */
  sentFiles: SentFileRef[];
  /* Spec 47: the room discussion of this turn, if the lead opened one. */
  discussion: DiscussionLog | null;
}

/* SentFileRef is one file/sent event (API-AGF-001). */
export interface SentFileRef {
  key: string;
  path: string;
  name: string;
  mediaType: string;
  size: number;
  caption: string;
  at: number;
}

export type ThreadItem =
  | {
      kind: "user";
      key: string;
      text: string;
      continue?: boolean;
      attachments?: UserAttachmentRef[];
      replyTo?: ReplyTarget;
      /* REQ-JBN-020: a job notice rides on a user item but renders as a system
         line, not an owner bubble. seq places it in time in the room timeline. */
      job?: JobNoticePayload;
      seq?: number;
      at?: number;
    }
  | { kind: "turn"; key: string; turn: ChatTurn };

/* One ended-job notice of a turn (REQ-JBN-004). */
export interface TurnJobNotice {
  key: string;
  seq: number;
  job: JobNoticePayload;
}

export interface LiveTurnState {
  running?: boolean;
  turnId?: string;
  startedAt?: number;
}

function payloadOf(event: SessionEvent): Record<string, unknown> {
  return event.payload && typeof event.payload === "object"
    ? event.payload
    : {};
}

function stringOf(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/* API reply: reads the reply_to of a user/message payload into a ReplyTarget.
   A payload without one, or with a non-positive seq, returns null. */
function replyTargetOf(payload: Record<string, unknown>): ReplyTarget | null {
  const raw = (payload as UserMessagePayload).reply_to;
  if (!raw || typeof raw !== "object") {
    return null;
  }
  const seq = Number(raw.seq);
  if (!Number.isFinite(seq) || seq <= 0) {
    return null;
  }
  return {
    seq,
    source: stringOf(raw.source),
    sourceName: stringOf(raw.source_name),
    text: stringOf(raw.text),
  };
}

/* REQ-MDL-006: an assistant message's thinking blocks are kept separate from
   the answer text. They render in a collapsed section, not as the reply. */
function thinkingText(content: unknown): string {
  if (!Array.isArray(content)) {
    return "";
  }
  const pieces: string[] = [];
  for (const block of content) {
    if (!block || typeof block !== "object") {
      continue;
    }
    const value = block as Record<string, unknown>;
    if (
      value.type === "thinking" &&
      typeof value.text === "string" &&
      value.text !== ""
    ) {
      pieces.push(value.text);
    }
  }
  return pieces.join("\n\n");
}

export function formatDuration(milliseconds: number): string {
  const seconds = Math.max(0, Math.round(Number(milliseconds) / 1000));
  if (seconds < 60) {
    return seconds + "s";
  }
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  if (minutes < 60) {
    return rest ? minutes + "m " + rest + "s" : minutes + "m";
  }
  const hours = Math.floor(minutes / 60);
  const minuteRest = minutes % 60;
  return minuteRest ? hours + "h " + minuteRest + "m" : hours + "h";
}

export function formatClock(ms: number): string {
  const value = Number(ms);
  if (!value) {
    return "";
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return "";
  }
  return date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/* API-WF-005: the muted line above an out-of-band assistant message, e.g.
   "via workflow Daily brief" or "via workflow" when the source has no name. A
   message without a source returns "". */
export function messageSourceLabel(
  source: unknown,
  sourceName: unknown
): string {
  const from = typeof source === "string" ? source : "";
  if (!from) {
    return "";
  }
  const name = typeof sourceName === "string" ? sourceName : "";
  return name ? "via " + from + " " + name : "via " + from;
}

function errorTextOf(error: unknown): string {
  if (typeof error === "string") {
    return error;
  }
  if (error && typeof error === "object") {
    const record = error as Record<string, unknown>;
    if (typeof record.message === "string") {
      return record.message;
    }
  }
  return "";
}

/* The plain-language reply for a failed turn: one sentence that says what to
   try next. The raw provider message stays in the Details disclosure. */
const FRIENDLY_TURN_ERRORS: Record<string, string> = {
  network:
    "I couldn't reach the AI service. Check the internet connection, then try again.",
  timeout:
    "I couldn't reach the AI service. Check the internet connection, then try again.",
  auth: "The AI service didn't accept the sign-in or API key for this model. Check the account in Router, or pick another model.",
  missing_secret:
    "The AI service didn't accept the sign-in or API key for this model. Check the account in Router, or pick another model.",
  rate_limit:
    "The AI service is busy or the usage limit is reached. Wait a minute and try again, or pick another model.",
  quota:
    "The AI service is busy or the usage limit is reached. Wait a minute and try again, or pick another model.",
  context_length:
    "This chat got too long for the model. Start a new chat, or try again so I can shorten it.",
};

const GENERIC_TURN_ERROR =
  "Something went wrong on the AI service, so I couldn't finish my reply. Try again, or pick another model.";

export function friendlyTurnError(error: unknown): string {
  if (!error || typeof error !== "object") {
    return GENERIC_TURN_ERROR;
  }
  const kind = (error as Record<string, unknown>).class;
  const text =
    typeof kind === "string" ? FRIENDLY_TURN_ERRORS[kind] : undefined;
  return text || GENERIC_TURN_ERROR;
}

/* The plain reason line and the last step of an abnormally ended turn
   (REQ-TFB-004, AC-TFB-007..009). A normal end_turn returns null: a tool
   failure inside a turn is the agent's story, not a card. */
export interface TurnEndCard {
  text: string;
  lastStep: string;
}

export function turnEndCard(turn: Turn): TurnEndCard | null {
  const reason = String(turn.stopReason || "");
  /* A failed turn shows as a normal agent reply with a Try again button, not
     a status card. */
  if (reason === "error") {
    return null;
  }
  let text = "";
  if (reason === "cancelled") {
    text = "Stopped by you.";
  } else if (reason === "interrupted") {
    text = "lana restarted while working.";
  } else if (reason === "max_steps") {
    const count = Number(turn.stepCount) || 0;
    text = "Stopped after the step limit (" + count + " steps).";
  } else if (reason === "loop") {
    text = "Stopped: lana kept repeating a step without progress.";
  } else if (reason === "max_tokens") {
    /* REQ-TFB-008 item 5: the final step hit the output-token cap. */
    text = "Reply cut off by the model's output limit.";
  } else {
    return null;
  }

  const steps = Array.isArray(turn.steps) ? turn.steps : [];
  const last = steps.length > 0 ? steps[steps.length - 1] : null;
  const stepNumber = last ? Number(last.step) || 0 : 0;
  const lastStep =
    last && last.name && stepNumber > 0
      ? "Last step: " + last.name + " (step " + stepNumber + ")"
      : "";
  return { text, lastStep };
}

function toolCategory(name: string | null | undefined): string {
  const tool = String(name || "").toLowerCase();
  if (READ_TOOLS.has(tool)) {
    return "read";
  }
  if (SEARCH_TOOLS.has(tool)) {
    return "search";
  }
  if (WRITE_TOOLS.has(tool)) {
    return "write";
  }
  if (SEND_TOOLS.has(tool)) {
    return "send";
  }
  if (COMMAND_TOOLS.has(tool)) {
    return "command";
  }
  if (FETCH_TOOLS.has(tool)) {
    return "fetch";
  }
  if (DELEGATE_TOOLS.has(tool)) {
    return "delegate";
  }
  return "other";
}

function plural(count: number, word: string): string {
  return count + " " + word + (count === 1 ? "" : "s");
}

function categoryText(
  category: string,
  count: number,
  running: boolean
): string {
  switch (category) {
    case "read":
      return (running ? "Reading " : "Read ") + plural(count, "file");
    case "search":
      return (running ? "Searching " : "Searched ") + plural(count, "time");
    case "write":
      return (running ? "Writing " : "Wrote ") + plural(count, "file");
    case "send":
      return (running ? "Sending " : "Sent ") + plural(count, "file");
    case "command":
      return (running ? "Running " : "Ran ") + plural(count, "command");
    case "fetch":
      return (running ? "Fetching " : "Fetched ") + plural(count, "page");
    case "delegate":
      return (running ? "Delegating " : "Delegated ") + plural(count, "task");
    default:
      return (running ? "Using " : "Used ") + plural(count, "tool");
  }
}

function stepIsRunning(step: TurnStep): boolean {
  if (step.approval && !step.approval.decided) {
    return true;
  }
  const status = String(step.status || "running").toLowerCase();
  if (status !== "" && status !== "running") {
    return false;
  }
  return !step.output;
}

/* "Read 5 files · Running 1 command" (REQ-WEB-038, AC-WEB-041). A category
   that still has an unfinished step reads with its -ing verb. */
export function turnSummary(steps: TurnStep[] | null | undefined): string {
  if (!Array.isArray(steps) || steps.length === 0) {
    return "";
  }
  const tally = new Map<string, { count: number; running: boolean }>();
  for (const step of steps) {
    if (questionRecordOf(step)) {
      continue;
    }
    const category = toolCategory(step.name);
    const entry = tally.get(category) || { count: 0, running: false };
    entry.count += 1;
    if (stepIsRunning(step)) {
      entry.running = true;
    }
    tally.set(category, entry);
  }
  return CATEGORY_ORDER.map((category) => {
    const entry = tally.get(category);
    if (!entry) {
      return "";
    }
    return categoryText(category, entry.count, entry.running);
  })
    .filter(Boolean)
    .join(" · ");
}

export function stepIntent(name: string | null | undefined): string {
  const tool = String(name || "tool");
  switch (tool) {
    case "job_output":
      return "Check task progress";
    case "job_list":
      return "Check background tasks";
    case "job_kill":
      return "Stop a background task";
    case "tool_search":
      return "Find the right tool";
    case "read_file":
      return "Read a file";
    case "glob":
      return "Find files";
    case "grep":
      return "Search the text";
    case "write_file":
      return "Write a file";
    case "edit_file":
      return "Edit a file";
    case "send_file":
      return "Send a file";
    case "bash":
    case "terminal":
      return "Run a command";
    case "web_fetch":
      return "Fetch a page";
    case "web_search":
      return "Search the web";
    case "task":
      return "Hand off a task";
    case "task_continue":
      return "Continue a task";
    case "memory_read":
      return "Read memory";
    case "memory_write":
      return "Write memory";
    case "skill_load":
      return "Load a skill";
    default:
      return "Use a tool";
  }
}

function stepStatusText(step: TurnStep): string {
  if (step.approval && !step.approval.decided) {
    return "Waiting for your approval.";
  }
  const status = toolStatusWord(step.status);
  if (status === "ok") {
    return "Finished.";
  }
  if (status === "error") {
    return "The tool returned an error.";
  }
  if (status === "rejected") {
    return "Rejected. The tool did not run.";
  }
  if (status === "cancelled") {
    return "Cancelled.";
  }
  return "Running.";
}

const CATEGORY_ICONS: Record<string, string> = {
  read: "file-text",
  search: "search",
  write: "pencil",
  send: "send",
  command: "square-terminal",
  fetch: "globe",
  delegate: "users",
  other: "wrench",
};

function stepStatusIcon(step: TurnStep): { icon: string; tone: string; word: string } {
  if (step.approval && !step.approval.decided) {
    return { icon: "hand", tone: "warn", word: "waiting for approval" };
  }
  const status = toolStatusWord(step.status);
  if (status === "ok") {
    return { icon: "check", tone: "ok", word: "done" };
  }
  if (status === "error") {
    return { icon: "x", tone: "err", word: "error" };
  }
  if (status === "rejected" || status === "cancelled") {
    return { icon: "ban", tone: "muted", word: status };
  }
  return stepIsRunning(step)
    ? { icon: "loader-circle", tone: "run", word: "running" }
    : { icon: "check", tone: "ok", word: "done" };
}

function inputText(step: TurnStep): string {
  const input = step.input;
  if (input === undefined || input === null || input === "") {
    return "";
  }
  if (typeof input === "string") {
    return input;
  }
  if (typeof input === "object") {
    const record = input as Record<string, unknown>;
    if (typeof record.command === "string" && Object.keys(record).length <= 2) {
      return record.command;
    }
  }
  try {
    return JSON.stringify(input, null, 2);
  } catch {
    return String(input);
  }
}

/* The chat trims a tool call's input and a tool result's output to 4000 runes
   (view=chat). Opening a step fetches the full event again; this is the cap of
   what one fetched detail line renders. */
const FULL_DETAIL_LIMIT = 200000;

/* One tool call in the process timeline: icon, what it did, the main argument
   on one line, and its status. Opening it shows the full input and output; a
   value the chat view cut offers a "Show full" action that reads the event
   again without the trim. */
function StepRow({ step }: { step: TurnStep }) {
  const [open, setOpen] = useState(false);
  const [showRaw, setShowRaw] = useState(false);
  const status = stepStatusIcon(step);
  const argument = cut(primaryArg(step.name, step.input), 120);
  const detailId =
    "step-detail-" + String(step.key).replace(/[^a-zA-Z0-9_-]/g, "-");
  const full = inputText(step);
  const [fullInput, setFullInput] = useState<string | null>(null);
  const [fullOutput, setFullOutput] = useState<string | null>(null);
  const [loadingFull, setLoadingFull] = useState(false);
  const [fullError, setFullError] = useState("");

  async function showFull(target: "input" | "output") {
    const seq = target === "input" ? step.callSeq : step.resultSeq;
    if (loadingFull || !step.sessionId || !seq) {
      return;
    }
    setLoadingFull(true);
    setFullError("");
    try {
      const event = await getEvent(step.sessionId, seq);
      const payload = payloadOf(event);
      if (target === "input") {
        setFullInput(inputText({ ...step, input: payload.input }));
      } else {
        setFullOutput(stringOf(payload.output));
      }
    } catch {
      setFullError("Could not load the full text.");
    } finally {
      setLoadingFull(false);
    }
  }

  return (
    <li className={"tp-step tone-" + status.tone}>
      <button
        type="button"
        className="tp-row"
        aria-expanded={open}
        aria-controls={detailId}
        aria-label={stepIntent(step.name) + ", " + (step.name || "tool") + ", " + status.word}
        onClick={() => setOpen((value) => !value)}
      >
        <span className="tp-ico" aria-hidden="true">
          <Ic name={CATEGORY_ICONS[toolCategory(step.name)] || "wrench"} size={14} />
        </span>
        <span className="tp-label">{stepIntent(step.name)}</span>
        {backgroundTool(step.name, step.input) ? (
          <span className="tp-bg-tag">background</span>
        ) : null}
        {argument ? (
          <code className="tp-arg" title={argument}>
            {argument}
          </code>
        ) : null}
        <span className="tp-status" title={status.word}>
          <Ic name={status.icon} size={14} className={status.icon === "loader-circle" ? "spin" : ""} />
        </span>
      </button>
      {open ? (
        <div className="tp-detail" id={detailId}>
          <p className="tp-detail-status">
            <span className="tp-tool">{step.name || "tool"}</span> {stepStatusText(step)}
          </p>
          {full ? (
            <>
              <span className="tp-detail-k">Input</span>
              <pre className="tp-pre">
                {fullInput !== null ? cut(fullInput, FULL_DETAIL_LIMIT) : cut(full, 4000)}
              </pre>
              {step.inputTruncated && fullInput === null ? (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={loadingFull}
                  onClick={() => void showFull("input")}
                >
                  {loadingFull ? "Loading…" : "Show full"}
                </button>
              ) : null}
            </>
          ) : null}
          {step.output || step.meta ? (() => {
            const card = step.meta ? (
              <ToolResultCard name={step.name} meta={step.meta} />
            ) : null;
            return (
              <>
                <span className="tp-detail-k">Output</span>
                {card && !showRaw ? (
                  <>
                    {card}
                    {step.output ? (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm tc-raw-toggle"
                        onClick={() => setShowRaw(true)}
                      >
                        Show raw output
                      </button>
                    ) : null}
                  </>
                ) : (
                  <>
                    {card ? (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm tc-raw-toggle"
                        onClick={() => setShowRaw(false)}
                      >
                        Show card
                      </button>
                    ) : null}
                    {step.output ? (
                      <pre className="tp-pre">
                        {fullOutput !== null
                          ? cut(fullOutput, FULL_DETAIL_LIMIT)
                          : cut(step.output, 4000)}
                      </pre>
                    ) : null}
                    {step.outputTruncated && fullOutput === null ? (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={loadingFull}
                        onClick={() => void showFull("output")}
                      >
                        {loadingFull ? "Loading…" : "Show full"}
                      </button>
                    ) : null}
                  </>
                )}
              </>
            );
          })() : null}
          {fullError ? <p className="tp-detail-status">{fullError}</p> : null}
        </div>
      ) : null}
    </li>
  );
}

/* A thinking block in the timeline: one quiet line, the reasoning on open. */
function ThoughtRow({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const first = text.replace(/\s+/g, " ").trim();
  return (
    <li className="tp-step tp-thought">
      <button type="button" className="tp-row" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        <span className="tp-ico" aria-hidden="true">
          <Ic name="brain" size={14} />
        </span>
        <span className="tp-label">Thought</span>
        <span className="tp-arg tp-arg-text">{cut(first, 120)}</span>
      </button>
      {open ? (
        <div className="tp-detail turn-text">
          <Markdown text={text} />
        </div>
      ) : null}
    </li>
  );
}

/* Splits a turn's groups into the process (thinking, tool calls and the text
   between them) and the answer: the text after the last process group. */
export function splitTurn(groups: TurnGroup[] | undefined): { process: TurnGroup[]; answer: TurnGroup[] } {
  const list = groups || [];
  let last = -1;
  list.forEach((group, index) => {
    if (group.kind !== "text") {
      last = index;
    }
  });
  return { process: list.slice(0, last + 1), answer: list.slice(last + 1) };
}

/* A part of a turn's process: a run of thinking and tool steps, or a message
   the agent wrote between tool calls ("Let me check the config…"). */
export type ProcessSegment =
  | { kind: "steps"; key: string; groups: TurnGroup[] }
  | { kind: "note"; key: string; group: TurnGroup }
  | { kind: "question"; key: string; step: TurnStep };

/* Splits the process at the agent's messages (owner request 2026-11-24): a
   message between tool calls shows in the chat like the answer, so the owner
   sees the agent talk while it works, and each run of steps between messages
   folds into its own process line. A closed ask_user call that yields a
   question or block becomes its own segment, splitting the steps around it. */
export function segmentProcess(groups: TurnGroup[]): ProcessSegment[] {
  const segments: ProcessSegment[] = [];
  let run: TurnGroup[] = [];
  const flush = () => {
    if (run.length > 0) {
      segments.push({ kind: "steps", key: "steps-" + (run[0]?.key || segments.length), groups: run });
      run = [];
    }
  };
  const pushSteps = (group: TurnGroup, steps: TurnStep[]) => {
    if (steps.length === 0) {
      return;
    }
    const whole = steps.length === (group.steps || []).length;
    run.push(
      whole
        ? group
        : {
            ...group,
            key: group.key + "-" + (steps[0]?.key || run.length),
            steps,
          }
    );
  };
  for (const group of groups) {
    if (group.kind === "text") {
      if (!(group.text || "").trim()) {
        continue;
      }
      flush();
      segments.push({ kind: "note", key: group.key, group });
      continue;
    }
    if (group.kind !== "activity") {
      run.push(group);
      continue;
    }
    const steps = group.steps || [];
    if (steps.length === 0) {
      run.push(group);
      continue;
    }
    let pending: TurnStep[] = [];
    for (const step of steps) {
      if (questionRecordOf(step)) {
        pushSteps(group, pending);
        pending = [];
        flush();
        segments.push({ kind: "question", key: step.key, step });
        continue;
      }
      pending.push(step);
    }
    pushSteps(group, pending);
  }
  flush();
  return segments;
}

/* The end of a thought, for the live line under the process head: the last
   words are what the model is about to do. */
export function thoughtTail(text: string, max = 160): string {
  const flat = text.replace(/\s+/g, " ").trim();
  if (flat.length <= max) {
    return flat;
  }
  const tail = flat.slice(flat.length - max);
  const space = tail.indexOf(" ");
  return "…" + (space > 0 && space < 30 ? tail.slice(space + 1) : tail);
}

/* REQ-ROOM-004: the activity line maps the latest tool frame to a short verb. */
const ACTIVITY_PHRASES: Record<string, string> = {
  job_output: "checking task progress",
  job_list: "checking background tasks",
  job_kill: "stopping a background task",
  tool_search: "finding the right tool",
  bash: "running a command",
  send_file: "sending a file",
  terminal: "running a command",
  read_file: "reading files",
  glob: "searching files",
  grep: "searching files",
  write_file: "writing files",
  edit_file: "editing files",
  web_fetch: "reading a web page",
  web_search: "searching the web",
  task: "delegating a task",
  task_continue: "continuing a task",
  memory_read: "reading memory",
  memory_write: "updating memory",
  skill_load: "loading a skill",
};

export function activityPhrase(name: string): string {
  const key = String(name || "").toLowerCase();
  if (!key) return "thinking";
  return Object.hasOwn(ACTIVITY_PHRASES, key) ? ACTIVITY_PHRASES[key]! : "working";
}

/* The live line while a turn runs: what is happening right now. */
function liveText(steps: TurnStep[], thinking: boolean, waitingForInput: boolean): string {
  if (waitingForInput) {
    return "Waiting for your answer";
  }
  const running = [...steps].reverse().find(stepIsRunning);
  if (running) {
    if (running.approval && !running.approval.decided) {
      return "Waiting for your approval: " + (running.name || "tool");
    }
    if (toolCategory(running.name) === "other") {
      const phrase = activityPhrase(running.name);
      return phrase.charAt(0).toUpperCase() + phrase.slice(1);
    }
    const arg = cut(primaryArg(running.name, running.input), 80);
    return stepIntent(running.name) + (arg ? ": " + arg : "");
  }
  return thinking ? "Thinking…" : "Working…";
}

/* The whole process of a turn as one line (owner decision 2026-11-05): the
   answer stays the main thing; the steps open on demand as a timeline. */
function TurnProcess({
  groups,
  running,
  thinking,
  streaming,
  waitingForInput,
  turnKey,
  liveThought = "",
}: {
  groups: TurnGroup[];
  running: boolean;
  thinking: boolean;
  streaming: boolean;
  waitingForInput: boolean;
  turnKey: string;
  /* The streamed text of the thought in progress, when the provider streams
     thinking deltas. */
  liveThought?: string;
}) {
  const [open, setOpen] = useState(false);
  const steps = groups.flatMap((group) => (group.kind === "activity" ? group.steps || [] : []));
  const thoughts = groups.filter((group) => group.kind === "thinking").length;
  const waitingApproval = steps.some((step) => step.approval && !step.approval.decided);
  const live = (running || thinking) && !streaming;
  if (steps.length === 0 && thoughts === 0 && !live) {
    return null;
  }
  const parts: string[] = [];
  const summary = turnSummary(steps);
  if (summary) {
    parts.push(summary);
  }
  if (thoughts > 0) {
    parts.push("thought " + thoughts + "×");
  }
  const done = steps.filter((step) => !stepIsRunning(step)).length;
  const listId = "process-" + turnKey.replace(/[^a-zA-Z0-9_-]/g, "-");
  /* While the turn works, the line under the head shows what the model is
     thinking: the streamed thought, else the end of its last thought. Models
     that keep their narration in thinking (DeepSeek) talk to the owner here. */
  let thought = "";
  if (live && !waitingForInput) {
    const lastThought = [...groups].reverse().find((group) => group.kind === "thinking");
    thought = thoughtTail((thinking && liveThought) || lastThought?.text || "");
  }
  return (
    <div className={"turn-process" + (live ? " is-live" : "") + (open ? " is-open" : "") + (waitingApproval ? " is-waiting" : "")}>
      <button
        type="button"
        className="tp-head"
        aria-expanded={open}
        aria-controls={listId}
        onClick={() => setOpen((value) => !value)}
      >
        <Ic name="chevron-right" size={14} className={"tp-chev" + (open ? " is-open" : "")} />
        {live ? (
          <>
            <span className="tp-live-dot" aria-hidden="true" />
            <span className="tp-head-text tp-head-live" role="status">
              {liveText(steps, thinking, waitingForInput)}
            </span>
            {done > 0 ? <span className="tp-head-meta">{plural(done, "step")} done</span> : null}
          </>
        ) : (
          <span className="tp-head-text">{parts.join(" · ")}</span>
        )}
      </button>
      {thought ? <p className="tp-live-thought">{thought}</p> : null}
      {open ? (
        <ol className="tp-list" id={listId}>
          {groups.map((group) =>
            group.kind === "thinking" ? (
              <ThoughtRow key={group.key} text={group.text || ""} />
            ) : group.kind === "activity" ? (
              (group.steps || []).map((step) => <StepRow key={step.key} step={step} />)
            ) : null
          )}
        </ol>
      ) : null}
    </div>
  );
}

export interface TurnBlockProps {
  turn: Turn;
  /* agent is the identity: the avatar color hash and the fallback label. */
  agent: string;
  /* agentLabel is the human name to show, when it differs from the ID. */
  agentLabel?: string;
  /* The resolved agent color of the room timeline (REQ-ROOM-001): when it is
     known the header shows the colored face; otherwise the legacy hashed
     avatar of the session view stays. */
  agentColor?: string;
  streamingText?: string;
  /* REQ-MDL-006: a live "Thinking…" note while only thinking deltas arrived. */
  thinking?: boolean;
  /* The streamed text of the thought in progress (thinking deltas). */
  liveThought?: string;
  waitingForInput?: boolean;
  team?: { lead: string; members: string[] } | null;
  /* teamLabels maps an agent ID to its display name for the team block. */
  teamLabels?: Record<string, string>;
  rootEvents?: SessionEvent[];
  childEvents?: Record<string, SessionEvent[]>;
  childLive?: Record<string, Turn>;
  onLoadChildren?: ((requests: TeamChildRequest[]) => void) | null;
  /* REQ-TFB-004: the status card shows under the session's last turn only. */
  showStatusCard?: boolean;
  /* An agent room: the room header already shows the agent, so the turn has
     no head. While it works the room's live row carries the moving avatar and
     the time; when done, a foot under the answer has Copy and
     "worked for 8s - 03:34". */
  roomAgent?: boolean;
  /* The room's live activity for this turn ("running a command"), "" when none. */
  liveActivity?: string;
  /* The tool the room's live stream reports running, "" when none. */
  liveTool?: string;
  /* REQ-AGF-005: the session the turn belongs to, for sent-file URLs. */
  sessionId?: string;
  onContinue?: (() => void) | null;
  continueBusy?: boolean;
  /* API-TFB-003: the refusal text of a failed Continue, shown in the card. */
  continueError?: string;
  /* API reply: when set, a sourced automation message shows a Reply action that
     calls this with the message's target. */
  onReply?: ((target: ReplyTarget) => void) | null;
}

/* The avatar mood of a turn (lib/avatar-motion): a running turn waits for you,
   runs a tool, writes its answer, or thinks; a finished turn rests. */
export function turnMood(
  turn: Turn,
  live: { waitingForInput?: boolean; thinking?: boolean; streaming?: boolean; tool?: boolean } = {}
): AvatarMood {
  if (!turn.running) {
    return "rest";
  }
  const groups = turn.groups || [];
  const steps = groups.flatMap((group) => group.steps || []);
  if (live.waitingForInput || steps.some((step) => step.approval && !step.approval.decided)) {
    return "ask";
  }
  if (steps.some(stepIsRunning)) {
    return "tool";
  }
  /* The room's live stream names a running tool before its step arrives. */
  if (live.tool && !live.thinking && !live.streaming) {
    return "tool";
  }
  if (live.thinking) {
    return "thinking";
  }
  if (live.streaming || groups.some((group) => group.kind === "text" && group.text)) {
    return "talk";
  }
  return "thinking";
}

/* Shared empty defaults, so an unchanged turn keeps the same prop identity and
   its memoized TurnBlock is skipped (perf: chat load). */
const EMPTY_TEAM_LABELS: Record<string, string> = {};
const EMPTY_ROOT_EVENTS: SessionEvent[] = [];
const EMPTY_CHILD_EVENTS: Record<string, SessionEvent[]> = {};
const EMPTY_CHILD_LIVE: Record<string, Turn> = {};

/* Memoized: only the live turn's props change (streamingText, liveTool,
   thinking, liveActivity); an older turn keeps its stable props and does not
   re-render. */
export const TurnBlock = memo(function TurnBlock({
  turn,
  agent,
  agentLabel = "",
  agentColor = "",
  streamingText = "",
  thinking = false,
  liveThought = "",
  waitingForInput = false,
  team = null,
  teamLabels = EMPTY_TEAM_LABELS,
  rootEvents = EMPTY_ROOT_EVENTS,
  childEvents = EMPTY_CHILD_EVENTS,
  childLive = EMPTY_CHILD_LIVE,
  onLoadChildren = null,
  showStatusCard = false,
  roomAgent = false,
  liveActivity = "",
  liveTool = "",
  onContinue = null,
  continueBusy = false,
  continueError = "",
  onReply = null,
  sessionId = "",
}: TurnBlockProps) {
  /* Spec 43: an agent with a generated avatar shows it through AgentFace. */
  const device = useSessionDevice();
  const storedAvatar = useAgentAvatar(agent, device);
  const [now, setNow] = useState(() => Date.now());
  const [cardDismissed, setCardDismissed] = useState(false);

  const clockActive = useVisibleActivity(!!turn.running);
  useEffect(() => {
    if (!clockActive) {
      return undefined;
    }
    // eslint-disable-next-line react-hooks/set-state-in-effect -- the running clock starts from the current time, as in turn.js
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [clockActive]);

  if (turn.quiet && turn.hidden) {
    return null;
  }

  /* A turn of a team session renders the team block; a single-agent turn
     keeps the one-avatar header and has no work panel (REQ-TEAM-019). */
  if (team) {
    return (
      <TeamBlock
        team={team}
        turn={turn}
        rootEvents={rootEvents}
        childEvents={childEvents}
        childLive={childLive}
        onLoadChildren={onLoadChildren}
        labels={teamLabels}
      />
    );
  }

  const startedAt = Number(turn.startedAt) || Number(turn.lastAt) || 0;
  const finishedAt = Number(turn.endedAt) || 0;
  const elapsedAt = turn.running
    ? now
    : finishedAt || Number(turn.lastAt) || startedAt;
  const elapsed = startedAt > 0 && elapsedAt > 0 ? elapsedAt - startedAt : 0;
  const duration = startedAt > 0 ? formatDuration(elapsed) : "";
  /* An open question keeps the turn running, but the header names the reason
     instead of the working time (REQ-ASK-012). */
  let statusText = turn.running
    ? waitingForInput
      ? "waiting for you"
      : "working"
    : "worked";
  if (duration && !(turn.running && waitingForInput)) {
    statusText += " for " + duration;
  }
  if (!turn.running && turn.stopReason === "cancelled") {
    statusText = "stopped after " + (duration || "0s");
  }
  if (!turn.running && turn.stopReason === "error") {
    statusText = "failed after " + (duration || "0s");
  }

  const statusCard = showStatusCard ? turnEndCard(turn) : null;
  const turnFailed = !turn.running && turn.stopReason === "error";
  const rawError = turnFailed ? errorTextOf(turn.error) : "";
  const parts = splitTurn(turn.groups);
  const segments = segmentProcess(parts.process);
  /* Only the last run of steps is live; the runs before a message are done. */
  const lastIsSteps = segments[segments.length - 1]?.kind === "steps";
  const turnKey = String(turn.key || turn.id || "turn");
  const liveProcess = (groups: TurnGroup[], key: string) => (
    <TurnProcess
      key={key}
      groups={groups}
      running={Boolean(turn.running)}
      thinking={thinking}
      liveThought={liveThought}
      streaming={Boolean(streamingText) || (Boolean(turn.running) && parts.answer.length > 0)}
      waitingForInput={waitingForInput}
      turnKey={key}
    />
  );
  /* A text segment of the turn: the answer, or a message the agent wrote
     between tool calls. */
  const textBlock = (segment: TurnGroup, className: string) =>
    segment.source === "discussion" ? (
      /* Spec 47 REQ-RDS-053: a discussion summary shared into a member's
         room shows as a card. */
      <DiscussionCard
        key={segment.key}
        team={segment.sourceName || ""}
        text={segment.text || ""}
        at={Number(turn.startedAt) || 0}
      />
    ) : (
      <div className={className} key={segment.key}>
        {segment.source ? (
          <div className="turn-via muted">
            <span className="turn-via-label">
              {messageSourceLabel(segment.source, segment.sourceName)}
            </span>
            {onReply && segment.seq ? (
              <Button
                size="sm"
                variant="ghost"
                icon="reply"
                className="turn-reply"
                aria-label={"Reply to " + (segment.sourceName || segment.source)}
                onClick={() =>
                  onReply({
                    seq: Number(segment.seq),
                    source: segment.source || "",
                    sourceName: segment.sourceName || "",
                    text: segment.text || "",
                  })
                }
              >
                Reply
              </Button>
            ) : null}
          </div>
        ) : null}
        <Markdown text={segment.text || ""} />
      </div>
    );
  const shownAgent = agentLabel || agent;
  const liveMood = turnMood(turn, {
    waitingForInput,
    thinking,
    streaming: Boolean(streamingText),
    tool: Boolean(liveTool),
  });

  return (
    <article className="turn">
      {roomAgent ? null : (
        <div className="turn-head">
          {agentColor || storedAvatar ? (
            <AgentFace name={agent} color={agentColor || storedAvatar?.color} size={32} />
          ) : (
            <AgentAvatar name={agent || "agent"} size="auto" />
          )}
          <span className="turn-agent">{shownAgent}</span>
          <span className="turn-status">{statusText}</span>
          <span className="turn-spacer"></span>
          <span className="turn-time">{formatClock(startedAt)}</span>
        </div>
      )}
      {segments.map((segment, index) => {
        if (segment.kind === "note") {
          return textBlock(segment.group, "turn-text turn-note");
        }
        if (segment.kind === "question") {
          return <QuestionRecord key={segment.key} step={segment.step} />;
        }
        return index === segments.length - 1 ? (
          liveProcess(segment.groups, turnKey + "-" + index)
        ) : (
          <TurnProcess
            key={turnKey + "-" + index}
            groups={segment.groups}
            running={false}
            thinking={false}
            streaming={false}
            waitingForInput={false}
            turnKey={turnKey + "-" + index}
          />
        );
      })}
      {lastIsSteps ? null : liveProcess([], turnKey)}
      {parts.answer.map((segment) => textBlock(segment, "turn-text turn-answer"))}
      {turnFailed ? (
        <div className="turn-text turn-answer">
          <Markdown text={friendlyTurnError(turn.error)} />
          {rawError ? (
            <details className="turn-error-details">
              <summary>Details</summary>
              <p className="turn-error-raw">{rawError}</p>
            </details>
          ) : null}
          {showStatusCard && continueError ? (
            <p className="card-error">{continueError}</p>
          ) : null}
          {showStatusCard ? (
            <button
              type="button"
              className="button-ui button-ui-secondary"
              disabled={continueBusy}
              onClick={() => {
                if (onContinue) {
                  onContinue();
                }
              }}
            >
              {continueBusy ? "Continuing…" : "Try again"}
            </button>
          ) : null}
        </div>
      ) : null}
      {sessionId && (turn.sentFiles || []).length > 0 ? (
        <AgentFiles
          sessionId={sessionId}
          files={turn.sentFiles || []}
          sender={agentLabel || agent}
        />
      ) : null}
      {(turn.notes || []).length > 0 ? (
        <div>
          {(turn.notes || []).map((note, index) => (
            <p className="step-detail-status" key={"note-" + index}>
              {note}
            </p>
          ))}
        </div>
      ) : null}
      {streamingText ? (
        <div className="turn-text turn-answer turn-text-streaming">
          <Markdown text={streamingText} />
        </div>
      ) : null}
      {roomAgent ? (
        <TurnFoot
          running={Boolean(turn.running)}
          stopReason={String(turn.stopReason || "")}
          agent={agent}
          color={agentColor ? gr8rColor(agentColor) : undefined}
          mood={liveMood}
          liveText={
            shownAgent +
            " is " +
            (liveMood === "ask"
              ? "waiting for you"
              : liveMood === "talk"
                ? "writing"
                : liveMood === "tool"
                  ? liveActivity || "using a tool"
                  : "thinking") +
            (duration ? " (" + duration + ")" : "") +
            "…"
          }
          text={parts.answer.map((segment) => segment.text || "").filter(Boolean).join("\n\n")}
          at={formatClock(startedAt)}
          status={statusText}
        />
      ) : null}
      {statusCard && !cardDismissed ? (
        <div className="card" role="status" aria-live="polite">
          <p>{statusCard.text}</p>
          {statusCard.lastStep ? <p>{statusCard.lastStep}</p> : null}
          {continueError ? (
            <p className="card-error">{continueError}</p>
          ) : null}
          <div className="dialog-actions">
            <button
              type="button"
              className="button-ui button-ui-secondary"
              disabled={continueBusy}
              onClick={() => {
                if (onContinue) {
                  onContinue();
                }
              }}
            >
              {continueBusy ? "Continuing…" : "Continue"}
            </button>
            <button
              type="button"
              className="button-ui button-ui-tertiary"
              onClick={() => setCardDismissed(true)}
            >
              Dismiss
            </button>
          </div>
        </div>
      ) : null}
    </article>
  );
});

/* The foot of an agent-room turn, one row in one place: while the turn works
   it is the loading row (the moving avatar, typing dots, "Bima is thinking
   (3s)…"); when the turn ends the avatar plays done (or error) once beside
   "worked for 8s - 03:34", then Copy takes its place. */
function TurnFoot({
  running,
  stopReason,
  agent,
  color,
  mood,
  liveText,
  text,
  at,
  status,
}: {
  running: boolean;
  stopReason: string;
  agent: string;
  color?: string;
  mood: AvatarMood;
  liveText: string;
  text: string;
  at: string;
  status: string;
}) {
  const [copied, setCopied] = useState(false);
  const wasRunning = useRef(running);
  const [endMood, setEndMood] = useState<AvatarMood | null>(null);
  useEffect(() => {
    if (!copied) {
      return undefined;
    }
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  useEffect(() => {
    const was = wasRunning.current;
    wasRunning.current = running;
    if (running || !was || stopReason === "cancelled") {
      return undefined;
    }
    setEndMood(stopReason === "error" ? "error" : "done");
    const timer = setTimeout(() => setEndMood(null), 1900);
    return () => clearTimeout(timer);
  }, [running, stopReason]);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }
  const avatar = (face: AvatarMood) => (
    <AgentAvatar name={agent} color={color} size="md" mood={face} aria-hidden="true" />
  );
  if (running) {
    return (
      <div className="turn-foot turn-foot-live" role="status">
        {avatar(mood)}
        <TypingDots />
        <span className="turn-foot-live-text">{liveText}</span>
      </div>
    );
  }
  return (
    <div className="turn-foot">
      {endMood ? (
        avatar(endMood)
      ) : text ? (
        <Button
          size="sm"
          variant="ghost"
          icon={copied ? "check" : "copy"}
          className="turn-copy"
          aria-label={copied ? "Copied" : "Copy reply"}
          onClick={() => void copy()}
        />
      ) : null}
      <span className="turn-foot-meta">{status ? status + " - " + at : at}</span>
    </div>
  );
}

export interface UserBubbleProps {
  stored?: boolean;
  text: string;
  renderText?: (text: string) => React.ReactNode;
  continue?: boolean;
  /* API-ATT-004: the image thumbnails and file chips of an owner message. */
  attachments?: UserAttachment[];
  /* API reply: the automation message this owner message replies to, shown as a
     muted quote line above the text. */
  replyTo?: ReplyTarget | null;
  /* When the owner sent it (ms): shows a Copy + time line under the bubble,
     like the foot of an agent turn. */
  at?: number;
  /* True while the message waits in the running turn's queue. */
  queued?: boolean;
  /* Footer text shown under a queued (or sending) owner bubble. */
  queuedLabel?: string;
  /* Hides a message that was not delivered. */
  onDismiss?: () => void;
}

/* The quote line of an owner reply: "↪ workflow Daily brief: first line". */
export function replyQuoteLabel(reply: ReplyTarget): string {
  const name = reply.sourceName
    ? reply.source + " " + reply.sourceName
    : reply.source;
  const line = quoteLine(reply.text, 80);
  return "↪ " + (name || "message") + (line ? ": " + line : "");
}

/* The cancelable chip above a composer while a reply target is set. */
export function ReplyChip({
  target,
  onCancel,
}: {
  target: ReplyTarget;
  onCancel: () => void;
}) {
  return (
    <div className="reply-chip" role="status">
      <Ic name="reply" size={14} className="reply-chip-icon" />
      <span className="reply-chip-body">
        <span className="reply-chip-title">
          {replyTargetLabel(target.source, target.sourceName)}
        </span>
        {quoteLine(target.text, 80) ? (
          <span className="reply-chip-quote">{quoteLine(target.text, 80)}</span>
        ) : null}
      </span>
      <button
        type="button"
        className="ibtn ibtn-xs reply-chip-cancel"
        aria-label="Cancel reply"
        onClick={onCancel}
      >
        <Ic name="x" size={12} />
      </button>
    </div>
  );
}

const ATTACHMENTS_PLACEHOLDER = "(attachments)";

export function UserBubble({
  stored,
  text,
  renderText,
  continue: isContinue = false,
  attachments = [],
  replyTo = null,
  at = 0,
  queued = false,
  queuedLabel = "",
  onDismiss,
}: UserBubbleProps) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) {
      return undefined;
    }
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  if (isContinue) {
    /* API-TFB-004: a continue request is a chip, not owner text. */
    return (
      <div className="chat-user-row">
        <span className="chip">↻ Continued</span>
      </div>
    );
  }
  /* REQ-CHF-002: files sit above the bubble as cards; the bubble holds only
     the owner's text and is left out when there is none. A files-only send is
     stored with the placeholder text "(attachments)", which is not shown. */
  const shownText =
    attachments.length > 0 && text.trim() === ATTACHMENTS_PLACEHOLDER ? "" : text;
  return (
    <div className="chat-user-row" data-chat-prompt={stored ? shownText.slice(0, 180) || "Attachment" : undefined}>
      <div className="chat-user-stack">
        {attachments.length > 0 ? <MessageFiles attachments={attachments} /> : null}
        {shownText || replyTo ? (
          <div className={"chat-bubble" + (queued ? " is-queued" : "")}>
            {replyTo ? (
              <span className="chat-bubble-quote" title={replyQuoteLabel(replyTo)}>
                {replyQuoteLabel(replyTo)}
              </span>
            ) : null}
            {shownText ? <FoldText text={shownText}>{renderText?.(shownText)}</FoldText> : null}
          </div>
        ) : null}
        {queuedLabel ? (
          <div className="chat-user-foot is-queued" role="status">
            <Ic name="clock" size={12} aria-hidden="true" />
            <span>{queuedLabel}</span>
            {onDismiss ? (
              <Button size="sm" variant="ghost" onClick={onDismiss}>
                Hide
              </Button>
            ) : null}
          </div>
        ) : shownText && at ? (
          <div className="chat-user-foot">
            <Button
              size="sm"
              variant="ghost"
              icon={copied ? "check" : "copy"}
              className="turn-copy"
              aria-label={copied ? "Copied" : "Copy message"}
              onClick={() => {
                navigator.clipboard.writeText(shownText).then(
                  () => setCopied(true),
                  () => setCopied(false)
                );
              }}
            />
            <span className="turn-foot-meta">{formatClock(at)}</span>
          </div>
        ) : null}
      </div>
    </div>
  );
}

function newTurn(id: string, startedAt: unknown): ChatTurn {
  return {
    id,
    key: id,
    startedAt: Number(startedAt) || 0,
    lastAt: Number(startedAt) || 0,
    endedAt: 0,
    stopReason: "",
    error: null,
    userTexts: [],
    jobNotices: [],
    segments: [],
    steps: [],
    approvals: new Map(),
    groups: [],
    running: false,
    stepCount: 0,
    currentStep: 0,
    notes: [],
    sentFiles: [],
    discussion: null,
  };
}

function pushStep(turn: ChatTurn, step: TurnStep): void {
  turn.segments.push({ kind: "step", key: "step-" + step.key, step });
  turn.steps.push(step);
}

/* userMessageAttachments collects the image blocks and file blocks of an owner
   message in order. The web API keeps an image's path and media type and drops
   the bytes (API-ATT-004). */
function userMessageAttachments(
  payload: Record<string, unknown>
): UserAttachmentRef[] {
  const content = payload.content;
  if (!Array.isArray(content)) {
    return [];
  }
  const refs: UserAttachmentRef[] = [];
  for (const block of content) {
    if (!block || typeof block !== "object") {
      continue;
    }
    const value = block as SessionContentBlock;
    if (value.type === "image" && typeof value.path === "string" && value.path) {
      refs.push({
        path: value.path,
        mediaType:
          typeof value.media_type === "string" ? value.media_type : "",
      });
      continue;
    }
    const file =
      value.type === "text" && typeof value.text === "string"
        ? parseAttachmentBlock(value.text)
        : null;
    if (file) {
      refs.push({ path: file.path, mediaType: file.mediaType, file });
    }
  }
  return refs;
}

/* Builds the ordered chat thread from the durable event log plus the live
   frame text of the running turn. User messages become bubbles; each turn
   becomes one turn block. Events without a turn_id (rev 1 logs) are grouped
   into a synthetic turn so older sessions still render. */
export function buildTurns(
  events: SessionEvent[] | null | undefined,
  live: LiveTurnState = {}
): ThreadItem[] {
  const results = new Map<
    string,
    {
      status: string;
      output: unknown;
      meta?: Record<string, unknown>;
      truncated: boolean;
      outputLength: number;
      seq: number;
      sessionId: string;
    }
  >();
  for (const event of events || []) {
    if (event.kind !== "tool/result") {
      continue;
    }
    const payload = payloadOf(event);
    const callId = stringOf(payload.call_id);
    if (callId) {
      results.set(callId, {
        status: stringOf(payload.status),
        output: payload.output,
        meta:
          payload.meta && typeof payload.meta === "object" && !Array.isArray(payload.meta)
            ? (payload.meta as Record<string, unknown>)
            : undefined,
        truncated: payload.truncated === true,
        outputLength: Number(payload.output_length) || 0,
        seq: event.seq,
        sessionId: event.session_id || "",
      });
    }
  }

  const turns: ChatTurn[] = [];
  const turnIndex = new Map<string, ChatTurn>();
  const stepIndex = new Map<string, TurnStep>();
  let legacyTurn: ChatTurn | null = null;
  let legacyCount = 0;

  function startTurn(id: string, startedAt: unknown): ChatTurn {
    const turn = newTurn(id, startedAt);
    turns.push(turn);
    turnIndex.set(id, turn);
    return turn;
  }

  function turnFor(
    event: SessionEvent,
    payload: Record<string, unknown>
  ): ChatTurn {
    const id = event.turn_id || stringOf(payload.turn_id) || "";
    if (id) {
      return turnIndex.get(id) || startTurn(id, event.created_at);
    }
    if (event.kind === "user/message") {
      legacyCount += 1;
      legacyTurn = startTurn("legacy-" + legacyCount, event.created_at);
      return legacyTurn;
    }
    if (!legacyTurn) {
      legacyCount += 1;
      legacyTurn = startTurn("legacy-" + legacyCount, event.created_at);
    }
    return legacyTurn;
  }

  function stepFor(turn: ChatTurn, callId: string): TurnStep | null {
    if (!callId) {
      return null;
    }
    return stepIndex.get(turn.id + "|" + callId) || null;
  }

  for (const event of events || []) {
    const payload = payloadOf(event);
    const createdAt = Number(event.created_at) || 0;

    switch (event.kind) {
      case "turn/start": {
        const id =
          event.turn_id || stringOf(payload.turn_id) || "turn-" + event.seq;
        const turn = turnIndex.get(id) || startTurn(id, createdAt);
        if (payload.quiet === true) {
          turn.quiet = true;
        }
        break;
      }
      case "user/message": {
        // REQ-JBN-020: a job notice is one system line, not an owner bubble.
        const job = jobNoticeOf(payload);
        if (job) {
          const turn = turnFor(event, payload);
          turn.lastAt = Math.max(turn.lastAt, createdAt);
          turn.jobNotices.push({
            key: "job-" + event.seq,
            seq: event.seq,
            job,
          });
          break;
        }
        // REQ-MEM-021: skip a runtime note so it makes no owner bubble.
        if (payload.runtime === true) {
          break;
        }
        const text = userMessageText(payload);
        const attachments = userMessageAttachments(payload);
        if (!text && attachments.length === 0) {
          break;
        }
        const turn = turnFor(event, payload);
        const replyTo = replyTargetOf(payload);
        turn.userTexts.push({
          key: "user-" + event.seq,
          text,
          continue: payload.continue === true,
          ...(attachments.length > 0 ? { attachments } : {}),
          ...(replyTo ? { replyTo } : {}),
          ...(createdAt ? { at: createdAt } : {}),
        });
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        break;
      }
      case "step/start": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        turn.stepCount += 1;
        const step = Number(payload.step);
        if (Number.isFinite(step) && step > 0) {
          turn.currentStep = step;
        }
        break;
      }
      case "assistant/message": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const thinking = thinkingText(payload.content);
        if (thinking) {
          turn.segments.push({
            kind: "thinking",
            key: "thinking-" + event.seq,
            text: thinking,
          });
        }
        const text = contentText(payload.content);
        const source = stringOf(payload.source);
        const agentReply = source === "agent";
        if (text || (agentReply && payload.passed === true)) {
          /* API-WF-005: an out-of-band message names its source, shown as a
             muted "via …" line above the answer. */
          const sourceName = stringOf(payload.source_name);
          turn.segments.push({
            kind: "text",
            key: "text-" + event.seq,
            text,
            seq: event.seq,
            ...(source ? { source, sourceName } : {}),
            ...(agentReply ? { agentMeta: agentMetaOf(payload) } : {}),
          });
        }
        break;
      }
      case "tool/call": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const callId = stringOf(payload.call_id);
        const result = callId ? results.get(callId) : null;
        const step: TurnStep = {
          key: stringOf(payload.call_id) || String(event.seq),
          callId,
          name: stringOf(payload.name) || "tool",
          input: payload.input,
          status: result ? result.status : "running",
          output: result ? result.output : "",
          ...(result?.meta ? { meta: result.meta } : {}),
          approval: null,
          step: turn.currentStep,
          inputTruncated: payload.input_truncated === true,
          callSeq: event.seq,
          sessionId: event.session_id || "",
          ...(result
            ? {
                outputTruncated: result.truncated,
                outputLength: result.outputLength,
                resultSeq: result.seq,
              }
            : {}),
        };
        pushStep(turn, step);
        if (step.callId) {
          stepIndex.set(turn.id + "|" + step.callId, step);
          for (const record of turn.approvals.values()) {
            if (record.call_id && record.call_id === step.callId) {
              step.approval = record;
            }
          }
        }
        break;
      }
      case "tool/result": {
        const callId = stringOf(payload.call_id);
        if (!callId) {
          break;
        }
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const step = stepFor(turn, callId);
        if (step) {
          step.status = stringOf(payload.status) || step.status;
          step.output = payload.output || "";
          if (payload.meta && typeof payload.meta === "object" && !Array.isArray(payload.meta)) {
            step.meta = payload.meta as Record<string, unknown>;
          }
          /* view=chat: keep the flags of a trimmed output and the seq of the
             full result, so the detail can fetch it. */
          step.outputTruncated = payload.truncated === true;
          step.outputLength = Number(payload.output_length) || 0;
          step.resultSeq = event.seq;
          if (!step.sessionId) {
            step.sessionId = event.session_id || "";
          }
        }
        break;
      }
      case "approval/asked": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const record: TurnApproval = {
          request_id: stringOf(payload.request_id),
          call_id: stringOf(payload.call_id),
          tool: stringOf(payload.tool) || "tool",
          risk: stringOf(payload.risk),
          label: stringOf(payload.label),
          decided: "",
        };
        turn.approvals.set(record.request_id, record);
        const step = stepFor(turn, record.call_id);
        if (step) {
          step.approval = record;
          if (record.tool) {
            step.name = step.name || record.tool;
          }
        }
        break;
      }
      case "approval/decided": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const record = turn.approvals.get(stringOf(payload.request_id));
        if (record) {
          record.decided = stringOf(payload.outcome) || "unavailable";
          const step = stepFor(turn, record.call_id);
          if (step && step.approval) {
            step.approval.decided = record.decided;
          }
        }
        break;
      }
      case "file/sent": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const path = stringOf(payload.path);
        if (path) {
          turn.sentFiles.push({
            key: "sent-" + event.seq,
            path,
            name: stringOf(payload.name) || path.split("/").pop() || path,
            mediaType: stringOf(payload.media_type),
            size: Number(payload.size) || 0,
            caption: stringOf(payload.caption),
            at: createdAt,
          });
        }
        break;
      }
      case "discussion/started":
      case "discussion/message":
      case "discussion/ended": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        turn.discussion = applyDiscussionEvent(turn.discussion, event.kind, payload, event.seq, createdAt);
        break;
      }
      case "turn/end": {
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        turn.endedAt = createdAt;
        turn.stopReason = stringOf(payload.reason);
        turn.error = payload.error || null;
        if (payload.quiet === true) {
          turn.quiet = true;
        }
        if (payload.hidden === true) {
          turn.hidden = true;
        }
        break;
      }
      case "memory/captured": {
        // REQ-MEM-030: one muted note per applied operation.
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const ops = Array.isArray(payload.ops) ? payload.ops : [];
        for (const op of ops) {
          const note = memoryOpLine(op);
          if (note) {
            turn.notes.push(note);
          }
        }
        break;
      }
      case "knowledge/compiled": {
        // REQ-KNW-060: one muted note for a knowledge compile pass.
        const turn = turnFor(event, payload);
        turn.lastAt = Math.max(turn.lastAt, createdAt);
        const note = knowledgeCompiledLine(payload);
        if (note) {
          turn.notes.push(note);
        }
        break;
      }
      default:
        break;
    }
  }

  /* Consecutive tool steps become one collapsible activity group; assistant
     text between them stays a paragraph of its own. */
  for (const turn of turns) {
    const groups: TurnGroup[] = [];
    let steps: TurnStep[] = [];
    for (const segment of turn.segments) {
      if (segment.kind === "step") {
        if (segment.step) {
          steps.push(segment.step);
        }
        continue;
      }
      if (steps.length > 0) {
        groups.push({
          kind: "activity",
          key: "activity-" + turn.key + "-" + groups.length,
          steps,
        });
        steps = [];
      }
      groups.push(segment);
    }
    if (steps.length > 0) {
      groups.push({
        kind: "activity",
        key: "activity-" + turn.key + "-" + groups.length,
        steps,
      });
    }
    turn.groups = groups;
  }

  const lastTurn = turns.length > 0 ? turns[turns.length - 1] || null : null;
  for (const turn of turns) {
    const liveTurn = live.turnId && turn.id === live.turnId;
    const openApproval = Array.from(turn.approvals.values()).some(
      (approval) => !approval.decided
    );
    turn.running = Boolean(
      !turn.endedAt &&
        ((live.running && turn === lastTurn) ||
          liveTurn ||
          (openApproval && turn === lastTurn))
    );
  }

  if (live.running && live.turnId && !turnIndex.has(live.turnId)) {
    const turn = newTurn(live.turnId, live.startedAt || Date.now());
    turn.running = true;
    turns.push(turn);
    turnIndex.set(live.turnId, turn);
  }

  const items: ThreadItem[] = [];
  for (const turn of turns) {
    const empty =
      turn.userTexts.length === 0 &&
      turn.groups.length === 0 &&
      turn.jobNotices.length === 0;
    if (empty && !turn.running) {
      continue;
    }
    for (const notice of turn.jobNotices) {
      items.push({
        kind: "user",
        key: notice.key,
        text: "",
        job: notice.job,
        seq: notice.seq,
      });
    }
    for (const message of turn.userTexts) {
      items.push({
        kind: "user",
        key: message.key,
        text: message.text,
        continue: message.continue === true,
        ...(message.attachments && message.attachments.length > 0
          ? { attachments: message.attachments }
          : {}),
        ...(message.replyTo ? { replyTo: message.replyTo } : {}),
        ...(message.at ? { at: message.at } : {}),
      });
    }
    items.push({ kind: "turn", key: turn.key, turn });
  }
  return items;
}

function agentMetaOf(payload: Record<string, unknown>): AgentReplyMeta {
  const tools: Record<string, number> = {};
  if (payload.tools && typeof payload.tools === "object") {
    for (const [name, count] of Object.entries(payload.tools as Record<string, unknown>)) {
      const n = Number(count);
      if (Number.isFinite(n) && n > 0) {
        tools[name] = n;
      }
    }
  }
  const list = (value: unknown) =>
    Array.isArray(value) ? value.filter((item): item is string => typeof item === "string" && item !== "") : [];
  return {
    childSessionId: typeof payload.child_session_id === "string" ? payload.child_session_id : "",
    childTurnId: typeof payload.child_turn_id === "string" ? payload.child_turn_id : "",
    passed: payload.passed === true,
    failed: payload.failed === true,
    tools,
    notes: list(payload.notes),
    files: list(payload.files),
  };
}
