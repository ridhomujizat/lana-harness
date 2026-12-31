import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { KeyboardEvent as ReactKeyboardEvent, ReactNode } from "react";
import { answerApproval } from "../api/approvals";
import type { ApprovalEvent, ApprovalProof } from "../api/approvals";
import { uploadAttachments } from "../api/attachments";
import { parseAttachmentBlock } from "../lib/attachment-blocks";
import { ApiError, errorMessage, openStream } from "../api/client";
import type { StreamState } from "../api/client";
import { answerQuestion, skipAllQuestions } from "../api/questions";
import type { QuestionAnswerRequest, QuestionEvent } from "../api/questions";
import {
  getAgentOverview,
  markRoomRead,
  roomSegments,
  sendToRoom,
  uploadRoomAttachments,
} from "../api/rooms";
import type { AgentOverview } from "../api/rooms";
import { listProjects } from "../api/projects";
import type { Project } from "../api/projects";
import { ProjectIcon } from "./project-icon";
import { ProjectPanel } from "./project-panel";
import "../styles/pages/project-panel.css";
import { stopDiscussion } from "../api/discussion";
import { discussionStatus } from "../lib/discussion";
import { DiscussionBar, TeamAvatar } from "./discussion";
import { RoomSettings } from "./room-settings";
import type { RoomSettingsTab } from "./room-settings";
import type { RoomRow, Segment, SendRoomRequest } from "../api/rooms";
import { listEvents } from "../api/sessions";
import { startCompaction, useCompaction } from "./session-compaction";
import { cancelTurn } from "../api/turns";
import { groupMentions } from "./group-mentions";
import { NewSessionBanner, SlashMenu, useSlashMenu } from "./slash-menu";
import { ContextMeter } from "./context-meter";
import type { SlashCommand } from "./slash-menu";
import type { SessionEvent, JobNoticePayload } from "../api/sessions";
import { knowledgeCompiledLine, jobNoticeOf, memoryOpLine, userMessageText } from "../lib/format";
import { useSessionPresence } from "../lib/session-presence";
import { ErrorDetails } from "../ui/ui";
import { Ic } from "../ui/icons";
import { pinToBottom, useStickToBottom } from "./scroll-pin";
import { Badge, Button, IconButton, Menu, MenuItem, MenuSeparator, Modal, Popover, Skeleton } from "../ui/gr8r";
import { LaptopChip } from "../components/laptop-chip";
import { useLiveDeviceName } from "../api/devices";
import { AgentAvatar } from "./agent-avatar";
import { JobNoticeLine } from "./job-notice";
import { ComposerTray } from "./composer-tray";
import { ApprovalCard } from "./approval";
import type { ApprovalItem } from "./approval";
import {
  AttachButton,
  AttachmentChips,
  AttachmentDropOverlay,
  draftFileMeta,
  pasteImageFiles,
  useAttachmentDraft,
  useFileDrop,
} from "./attachments";
import type { DraftAttachment } from "./attachments";
import type { UserAttachment } from "./message-files";
import { gr8rColor, PresenceLabel, TypingDots, useRooms } from "./presence";
import type { FaceRef } from "./presence";
import { agentLabel, displayLabel } from "./agent-label";
import { openQuestionFromEvents, QuestionCard } from "./question";
import { SecretRequestCard, useSecretRequest, useSecretStream } from "./secret-request";
import type { OpenQuestion } from "./question";
import {
  RoomGroup,
} from "./room-group";
import {
  currentTurnEvents,
  GroupHeaderBadge,
  GroupRoster,
  GroupTurn,
  groupHeaderChip,
  groupStates,
  mentionedMembers,
  ProjectFileActions,
} from "./group-status";
import type { GroupLive } from "./group-status";
import { ChatWithMenu } from "./chat-with-menu";
import { NewGroupDialog } from "./project-groups";
import { buildContextBlock, InviteDialog, type ContextMessage } from "./project-invite";
import { SendToAgentDialog } from "./project-send";
import { ContinueElsewhereDialog } from "./project-continue";
import { storedAttachments } from "./session";
import { SessionDeviceContext } from "./session-device";
import { useNarrow } from "../app/Sidebar";
import { activityPhrase, buildTurns, ReplyChip, TurnBlock, turnMood, UserBubble } from "./turn";
import type { ChatTurn, LiveTurnState, ReplyTarget, ThreadItem } from "./turn";

/* The room timeline of REQ-ROOM-002 to REQ-ROOM-005. It joins the room's
   segments into one bottom-anchored thread, streams the newest segment like
   the session view, and sends messages through API-ROOM-003. */

type ChatTarget = { kind: "agent" | "group"; name: string };

/* 1B: what the draft upload needs to know about its target session. */
interface DraftUploadContext {
  /* True when the room endpoint must supply the session (no web session or a
     new topic); otherwise the files go to sessionId. */
  roomUpload: boolean;
  sessionId: string;
  newTopic: boolean;
  project: string | undefined;
}

function uploadFailureReason(error: unknown): string {
  const message = errorMessage(error).split("\n")[0]?.trim() || "";
  return message || "The request failed.";
}

function uploadedFilesMessage(count: number): string {
  if (count === 1) {
    return "The file uploaded. Press Send to send your message.";
  }
  if (count === 2) {
    return "Both files uploaded. Press Send to send your message.";
  }
  return "Files uploaded. Press Send to send your message.";
}

const CANCELLED_UPLOAD_NOTICE =
  "Upload cancelled. Your message was not sent. Press Send to send it without that file.";

const LIMIT = 5;
const STICK_THRESHOLD = 96;

const CHANNEL_NAMES: Record<string, string> = {
  web: "Web",
  telegram: "Telegram",
  cli: "CLI",
  library: "Library",
};

const MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];

/* REQ-ROOM-002: the segment channel of the divider. */
export function channelName(value: string): string {
  return CHANNEL_NAMES[value] || (value ? value : "Unknown");
}

export function shortDate(ms: number): string {
  const date = new Date(ms);
  if (!ms || Number.isNaN(date.getTime())) {
    return "";
  }
  return date.getDate() + " " + MONTHS[date.getMonth()];
}

/* REQ-ROOM-001: the relative time of a room row (now, 2 min, 1 h, Yesterday). */
export function relativeShort(ms: number): string {
  const value = Number(ms);
  if (!Number.isFinite(value) || value <= 0) {
    return "";
  }
  const minutes = Math.floor(Math.max(0, Date.now() - value) / 60000);
  if (minutes < 1) {
    return "now";
  }
  if (minutes < 60) {
    return minutes + " min";
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return hours + " h";
  }
  const then = new Date(value);
  const now = new Date();
  const startToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate()
  ).getTime();
  const startThen = new Date(
    then.getFullYear(),
    then.getMonth(),
    then.getDate()
  ).getTime();
  const days = Math.round((startToday - startThen) / 86400000);
  if (days <= 1) {
    return "Yesterday";
  }
  return then.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

function dayKey(ms: number): string {
  const date = new Date(ms);
  if (!ms || Number.isNaN(date.getTime())) {
    return "";
  }
  return date.getFullYear() + "-" + date.getMonth() + "-" + date.getDate();
}

function dayLabel(ms: number): string {
  const date = new Date(ms);
  if (!ms || Number.isNaN(date.getTime())) {
    return "";
  }
  const now = new Date();
  const startToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate()
  ).getTime();
  const startThen = new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate()
  ).getTime();
  const days = Math.round((startToday - startThen) / 86400000);
  if (days <= 0) {
    return "Today";
  }
  if (days === 1) {
    return "Yesterday";
  }
  return date.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

function stringOf(value: unknown): string {
  return typeof value === "string" ? value : "";
}

const EMPTY_EVENTS: SessionEvent[] = [];

function uniqueNames(names: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const name of names) {
    if (!name || seen.has(name)) {
      continue;
    }
    seen.add(name);
    out.push(name);
  }
  return out;
}

function emptyProject(id: string): Project {
  return {
    id,
    name: id,
    icon: "folder",
    color: "gray",
    folder: "",
    linked: false,
    lead: "",
    members: [],
    groups: [],
    instructions: { source: "folder" },
    attachments_in_folder: false,
    pinned: false,
    created_at: 0,
    updated_at: 0,
    folder_info: {
      exists: true,
      git: false,
      agents_md: false,
      project_md: false,
      claude_md: false,
    },
    attach_root: "",
    stats: { chats: 0, needs_you: 0, working: 0, last_active: 0 },
  };
}

/* The "@query" token being typed, anywhere in the draft. */
function mentionTokenIn(
  value: string,
  cursor?: number | null
): { start: number; end: number; query: string } | null {
  if (!value) {
    return null;
  }
  const pos = cursor ?? value.length;
  const before = value.slice(0, pos);
  const match = /(^|[^A-Za-z0-9_-])@([A-Za-z0-9_-]*)$/.exec(before);
  if (!match) {
    return null;
  }
  const query = match[2] || "";
  return { start: pos - query.length - 1, end: pos, query };
}

interface MentionOption {
  name: string;
  label: string;
  sub?: string;
  kind: "in" | "invite" | "add";
  index?: number;
}

interface MentionSection {
  key: string;
  title: string;
  items: MentionOption[];
}

/* API-ROOM-002 orders segments by last activity: the list stays ascending by
   updated_at everywhere, so the last segment is the one with the most recent
   activity. */
function byUpdatedAt(left: Segment, right: Segment): number {
  return left.updated_at - right.updated_at;
}

/* The sessions of a page whose messages are shown: the picked project chat
   only, or every one when no chat is picked. */
function shownSessionIds(list: Segment[], focus?: string): string[] {
  const ids = list.map((segment) => segment.session_id);
  return focus ? ids.filter((id) => id === focus) : ids;
}

/* Merge a freshly loaded page into the loaded segments by session id, keeping
   the ascending updated_at order. */
function mergeSegments(current: Segment[], incoming: Segment[]): Segment[] {
  const byId = new Map(current.map((segment) => [segment.session_id, segment]));
  for (const segment of incoming) {
    byId.set(segment.session_id, segment);
  }
  return Array.from(byId.values()).sort(byUpdatedAt);
}

/* Append a streamed event to a loaded list. The list stays ascending by seq,
   so a newer seq appends in place without a sort; an out-of-order or duplicate
   seq falls back to the dedupe and sort. This keeps a stream replay O(n)
   instead of O(n^2). */
function mergeEvent(list: SessionEvent[], event: SessionEvent): SessionEvent[] {
  const last = list.length > 0 ? list[list.length - 1] : null;
  if (!last || event.seq > last.seq) {
    return list.concat([event]);
  }
  if (list.some((entry) => entry.seq === event.seq)) {
    return list;
  }
  return list.concat([event]).sort((left, right) => left.seq - right.seq);
}

function mergeEvents(
  existing: SessionEvent[] | undefined,
  incoming: SessionEvent[]
): SessionEvent[] {
  if (!existing || existing.length === 0) {
    return incoming;
  }
  if (incoming.length === 0) {
    return existing;
  }
  const bySeq = new Map<number, SessionEvent>();
  for (const event of existing) {
    bySeq.set(event.seq, event);
  }
  let added = false;
  for (const event of incoming) {
    if (!bySeq.has(event.seq)) {
      bySeq.set(event.seq, event);
      added = true;
    }
  }
  if (!added) {
    return existing;
  }
  return Array.from(bySeq.values()).sort((left, right) => left.seq - right.seq);
}

/* The visible items of one segment: its turns (built from the event log plus
   the live inputs of the newest segment) and its summary and learned notices.
   The room memo caches this per segment (perf: chat load). */
function segmentEntries(
  segment: Segment,
  rawEvents: SessionEvent[],
  live: LiveTurnState,
  /* Spec 85 REQ-ARC-005/011: events at or before the room's clear are hidden. */
  clearedAt: number
): TimelineNode[] {
  const segEvents =
    clearedAt > 0
      ? rawEvents.filter((event) => Number(event.created_at) > clearedAt)
      : rawEvents;
  const threadEvents = segEvents.filter(
    (event) =>
      event.kind !== "knowledge/compiled" && event.kind !== "memory/captured"
  );
  const thread = buildTurns(threadEvents, live);
  /* One seq index per segment: a user item looks its event up by seq. */
  const bySeq = new Map<number, SessionEvent>();
  for (const event of segEvents) {
    bySeq.set(event.seq, event);
  }
  const entries: TimelineNode[] = [];
  for (const item of thread) {
    if (item.kind === "user") {
      /* REQ-JBN-020: a job notice is a system line, placed at its event time. */
      if (item.job) {
        const event = bySeq.get(Number(item.seq) || 0);
        entries.push({
          key: item.key,
          at: event ? event.created_at : segment.created_at,
          kind: "job",
          sessionId: segment.session_id,
          job: item.job,
        });
        continue;
      }
      const seq = Number(String(item.key).replace("user-", ""));
      const event = bySeq.get(seq);
      entries.push({
        key: item.key,
        at: event ? event.created_at : segment.created_at,
        kind: "user",
        sessionId: segment.session_id,
        item,
      });
    } else {
      entries.push({
        key: item.key,
        at: item.turn.lastAt || item.turn.startedAt || segment.created_at,
        kind: "turn",
        sessionId: segment.session_id,
        turn: item.turn,
      });
    }
  }
  for (const event of segEvents) {
    if (event.kind === "compaction/summary") {
      entries.push({
        key: "sum-" + event.seq,
        at: event.created_at,
        kind: "summary",
        sessionId: segment.session_id,
      });
    } else if (
      event.kind === "knowledge/compiled" ||
      event.kind === "memory/captured"
    ) {
      const text = learnedLine(event);
      if (text) {
        entries.push({
          key: "learn-" + event.seq,
          at: event.created_at,
          kind: "learned",
          learnedText: text,
        });
      }
    }
  }
  entries.sort((left, right) => left.at - right.at);
  return entries;
}

/* A segment still expects a live turn while it is running or waiting on the
   owner; anything else is settled, so the working state clears. */
function isActiveStatus(status: string): boolean {
  return (
    status === "running" ||
    status === "waiting_approval" ||
    status === "waiting_input"
  );
}

/* The muted "Learned" line of a memory/captured or knowledge/compiled event
   (Q-004). The payload title or summary wins; otherwise the event is named. */
function learnedLine(event: SessionEvent): string {
  const payload =
    event.payload && typeof event.payload === "object"
      ? (event.payload as Record<string, unknown>)
      : {};
  const title = stringOf(payload.title) || stringOf(payload.summary);
  if (title) {
    return title;
  }
  if (event.kind === "knowledge/compiled") {
    return knowledgeCompiledLine(payload);
  }
  const ops = Array.isArray(payload.ops) ? payload.ops : [];
  return ops
    .map((op) => memoryOpLine(op))
    .filter(Boolean)
    .join(" ");
}

/* One muted line per learned note: clipped to a single line so a long
   memory does not take over the chat; a click shows the whole note. */
function LearnedLine({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  return (
    <button
      type="button"
      className={"room-learned" + (open ? " is-open" : "")}
      aria-expanded={open}
      title={open ? undefined : text}
      onClick={() => setOpen((v) => !v)}
    >
      <BookIcon />
      <span className="room-learned-text">
        <span className="room-learned-label">Learned</span> {text}
      </span>
    </button>
  );
}

function BookIcon() {
  return (
    <svg
      className="room-book-icon"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      aria-hidden="true"
      focusable="false"
    >
      <path
        d="M8 3.6C7 2.8 5.5 2.5 3.5 2.5v9.4c2 0 3.5.3 4.5 1.1 1-.8 2.5-1.1 4.5-1.1V2.5c-2 0-3.5.3-4.5 1.1Zm0 0v9.4"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.2"
        strokeLinejoin="round"
      />
    </svg>
  );
}

type UserThreadItem = Extract<ThreadItem, { kind: "user" }>;

type TimelineNode =
  | {
      key: string;
      at: number;
      kind: "divider";
      sessionId: string;
      channel: string;
      date: string;
      /* REQ-ROOM-002: a lighter divider when the channel and day did not change. */
      topic: boolean;
      /* Spec 94 REQ-PJ-036: the project of this topic when it changed. */
      project?: string;
    }
  | { key: string; at: number; kind: "day"; dayLabel: string }
  | { key: string; at: number; kind: "summary"; sessionId: string }
  | { key: string; at: number; kind: "learned"; learnedText: string }
  | { key: string; at: number; kind: "user"; sessionId: string; item: UserThreadItem }
  | { key: string; at: number; kind: "job"; sessionId: string; job: JobNoticePayload }
  | { key: string; at: number; kind: "turn"; sessionId: string; turn: ChatTurn }
  | { key: string; at: number; kind: "footer"; sessionId: string };

/* Phone tidy (owner, 2026-12-18): several compactions with no message in
   between leave back-to-back summary pills; keep only the newest one. */
export function collapseSummaries(nodes: TimelineNode[]): TimelineNode[] {
  const result: TimelineNode[] = [];
  for (const node of nodes) {
    const previous = result[result.length - 1];
    if (node.kind === "summary" && previous && previous.kind === "summary") {
      result[result.length - 1] = node;
      continue;
    }
    result.push(node);
  }
  return result;
}

export interface QueuedMessage {
  key: string;
  sessionId: string;
  text: string;
  hasAttachments: boolean;
  attachments: UserAttachment[];
  replyTo: ReplyTarget | null;
  at: number;
  /* Highest event seq present in sessionId when this message was sent, so an
     older identical message never hides a newly queued entry. */
  afterSeq: number;
  /* True while waiting behind a running turn. */
  queued: boolean;
}

function eventHasUserAttachment(payload: Record<string, unknown>): boolean {
  const content = payload.content;
  if (!Array.isArray(content)) {
    return false;
  }
  return content.some((block) => {
    if (!block || typeof block !== "object") {
      return false;
    }
    const value = block as { type?: unknown; path?: unknown; text?: unknown };
    if (value.type === "image" && typeof value.path === "string" && value.path) {
      return true;
    }
    return value.type === "text" && typeof value.text === "string" && parseAttachmentBlock(value.text) !== null;
  });
}

function previewAttachments(files: DraftAttachment[]): UserAttachment[] {
  return files.map((file) => ({
    key: file.id,
    name: file.file.name,
    src: file.url,
    alt: file.file.name,
    isImage: file.isImage,
    meta: draftFileMeta(file.file),
  }));
}

function maxEventSeq(list: SessionEvent[] | undefined): number {
  let max = 0;
  for (const event of list || []) {
    if (event.seq > max) {
      max = event.seq;
    }
  }
  return max;
}

/* Drops queued messages that have been written to the event log after afterSeq.
   Events are consumed FIFO so repeated identical messages stay queued until
   each matching user/message arrives. */
export function reconcileQueuedMessages(
  queued: QueuedMessage[],
  eventsBySession: Record<string, SessionEvent[]>
): QueuedMessage[] {
  if (queued.length === 0) {
    return queued;
  }
  const consumed = new Set<string>();
  return queued.filter((item) => {
    if (!item.sessionId) {
      return true;
    }
    const list = eventsBySession[item.sessionId] || [];
    const wantText = item.text.trim();
    const filesOnly =
      item.hasAttachments && (!wantText || wantText === "(attachments)");
    for (const event of list) {
      if (event.kind !== "user/message" || event.seq <= item.afterSeq) {
        continue;
      }
      const eventKey = item.sessionId + ":" + event.seq;
      if (consumed.has(eventKey)) {
        continue;
      }
      const payload =
        event.payload && typeof event.payload === "object"
          ? (event.payload as Record<string, unknown>)
          : {};
      if (jobNoticeOf(payload) !== null || payload.runtime === true) {
        continue;
      }
      const matched = filesOnly
        ? eventHasUserAttachment(payload)
        : Boolean(wantText) && userMessageText(payload).trim() === wantText;
      if (matched) {
        consumed.add(eventKey);
        return false;
      }
    }
    return true;
  });
}

export interface RoomViewProps {
  room: RoomRow;
  /* Spec 48: composer text prefilled from the route (?draft=). */
  initialDraft?: string;
  /* "dock": the compact chat dock window, which draws its own header. */
  variant?: "page" | "dock";
  /* Spec 85 REQ-ARC-009: the room header's ⋯ menu actions. */
  onArchive?: (archived: boolean) => void;
  onClear?: () => void;
  /* Spec 94 REQ-PJ-026: load only this project's topics, send every message
     with it, and lock the composer chip to it. */
  project?: string;
  /* Spec 94 REQ-PJ-026: the project chat to show. Only its messages are
     listed: each chat has its own memory, so a merged list would read as one
     conversation that the agent does not remember. */
  focusSession?: string;
  readOnlyReason?: string;
  /* Spec 95 REQ-MDV-041 / MD·8: keep an open remote chat readable when its
     linked laptop goes offline, with its composer disabled. */
  offline?: boolean;
  /* Spec 99: optional content rendered after the last message of a session. */
  sessionFooter?: (sessionId: string) => ReactNode;
}

export function RoomView({
  room,
  initialDraft,
  variant = "page",
  onArchive,
  onClear,
  project,
  focusSession,
  readOnlyReason,
  offline = false,
  sessionFooter,
}: RoomViewProps) {
  const narrow = useNarrow();
  /* API-WF-021: the reply of a workflow chat command shown above the composer. */
  const [commandReply, setCommandReply] = useState("");
  const [compact, setCompact] = useState<{
    session: string;
    phase: "done" | "error";
    message: string;
  } | null>(null);
  const [segments, setSegments] = useState<Segment[]>([]);
  const [events, setEvents] = useState<Record<string, SessionEvent[]>>({});
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [olderError, setOlderError] = useState("");
  const [autoPageStopped, setAutoPageStopped] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [actionDetails, setActionDetails] = useState<unknown[]>([]);
  const [turnRunning, setTurnRunning] = useState(false);
  const [liveTurnId, setLiveTurnId] = useState("");
  const [liveStartedAt, setLiveStartedAt] = useState(0);
  const [liveText, setLiveText] = useState("");
  const [liveThinking, setLiveThinking] = useState(false);
  const [liveTool, setLiveTool] = useState("");
  /* Group rooms: the agent whose turn it is, its session, and the events of
     every agent session behind the room's replies. */
  const [liveSpeaker, setLiveSpeaker] = useState("");
  const [liveQueue, setLiveQueue] = useState<string[]>([]);
  const [liveCancelled, setLiveCancelled] = useState(false);
  const [liveChild, setLiveChild] = useState("");
  const [childEvents, setChildEvents] = useState<Record<string, SessionEvent[]>>({});
  const [streamState, setStreamState] = useState<StreamState>("connected");
  const [approvals, setApprovals] = useState<ApprovalItem[]>([]);
  const [question, setQuestion] = useState<OpenQuestion | null>(null);
  const [questionBusy, setQuestionBusy] = useState(false);
  const [closedQuestionIds, setClosedQuestionIds] = useState<string[]>([]);
  /* Spec 53: secret_request stream events, read by useSecretRequest below. */
  const secretStream = useSecretStream();
  const receiveSecret = secretStream.receive;
  const [draft, setDraft] = useState(initialDraft || "");
  /* API reply: the automation message the next send replies to. */
  const [replyTarget, setReplyTarget] = useState<ReplyTarget | null>(null);
  const [newTopic, setNewTopic] = useState(false);
  /* Spec 47 REQ-RDS-020: Discuss on for the next message. */
  const [discuss, setDiscuss] = useState(false);
  const [settingsTab, setSettingsTab] = useState<RoomSettingsTab | null>(null);
  const [remoteProfileOpen, setRemoteProfileOpen] = useState(false);
  const [stoppingId, setStoppingId] = useState("");
  const [sending, setSending] = useState(false);
  const [uploading, setUploading] = useState(false);
  /* Set when a file chosen for the send was cancelled during the upload. */
  const [cancelledUploadNotice, setCancelledUploadNotice] = useState("");
  const [queuedMessages, setQueuedMessages] = useState<QueuedMessage[]>([]);
  const queuedSeqRef = useRef(0);
  const eventsRef = useRef<Record<string, SessionEvent[]>>({});
  eventsRef.current = events;
  /* REQ-JBN-022: bumped on a tool/result or job notice so the tray re-reads. */
  const [jobRefresh, setJobRefresh] = useState(0);
  /* The composer tray's background task panel; /tasks opens it. */
  const [tasksOpen, setTasksOpen] = useState(false);
  const [taskSlot, setTaskSlot] = useState<HTMLSpanElement | null>(null);
  /* Spec 101: the "N coding agents" button in the chat header. */
  const [agentSlot, setAgentSlot] = useState<HTMLSpanElement | null>(null);
  const [cancelling, setCancelling] = useState(false);
  /* Spec 85 REQ-ARC-009: the header ⋯ menu. */
  const [menuOpen, setMenuOpen] = useState(false);
  const roomMenuRef = useRef<HTMLButtonElement>(null);
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectPickerOpen, setProjectPickerOpen] = useState(false);
  /* null = follow the current topic; a string ("" is the Desk) arms the next
     message as a new topic in that project. */
  const [armedProject, setArmedProject] = useState<string | null>(null);
  const [panelOpen, setPanelOpen] = useState(false);
  const [mentionChips, setMentionChips] = useState<string[]>([]);
  /* Spec 94 wave 2: the chat picker, the invite/send/continue
     dialogs, and the portal mention popover. */
  const [chatWithOpen, setChatWithOpen] = useState(false);
  const [newGroupOpen, setNewGroupOpen] = useState(false);
  const [continueOpen, setContinueOpen] = useState(false);
  const [invite, setInvite] = useState<{
    invitee: string;
    inProject: boolean;
    outgoing: string;
    context: string;
    source: string;
  } | null>(null);
  const [sendFile, setSendFile] = useState<{
    file: { path: string; name: string };
    fromAgent: string;
  } | null>(null);
  const [mentionToken, setMentionToken] = useState<{
    start: number;
    end: number;
    query: string;
  } | null>(null);
  const [mentionIndex, setMentionIndex] = useState(0);
  const mentionListId = useId();
  const [mentionDismissed, setMentionDismissed] = useState(false);
  const clearedAt = Number(room.cleared_at) || 0;
  const archived = Number(room.archived_at) > 0;
  const lana = room.name === "lana";
  /* Spec 94: the segment filter needs only the pinned prop, so it is known
     before the first load effect runs. */
  const hasProjectProp = project !== undefined;
  const projectQuery =
    project !== undefined ? (project === "" ? "none" : project) : undefined;

  const scrollRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const draftMirror = useRef<HTMLDivElement>(null);
  const shellRef = useRef<HTMLDivElement>(null);
  const stickRef = useRef(true);
  const prependRef = useRef<number | null>(null);
  const startedRef = useRef(false);
  /* REQ-ROOM-004: the last session the hub named. Seeded with the room's
     current last message so the reload effect does not fire on mount (the
     mount effect below already loads the newest page). */
  const handledSessionRef = useRef(
    room.last_message ? room.last_message.session_id : ""
  );
  /* The last event seq loaded per session, so the live stream opens from what
     was already read instead of replaying the whole log (perf: chat load). */
  const loadedSeqRef = useRef<Record<string, number>>({});
  /* Perf: the visible items of each segment, cached by its events array (and,
     for the newest segment, by the live-turn inputs it uses), so an unrelated
     event or live-state change does not rebuild every loaded segment. */
  const segmentCacheRef = useRef<
    Map<string, { events: SessionEvent[]; liveKey: string; items: TimelineNode[] }>
  >(new Map());
  /* Perf: the node keys already on screen when the chat opened (or when older
     messages were prepended). Only a row that arrives later animates in. */
  const heldKeysRef = useRef<Set<string>>(new Set());
  const firstLoadRef = useRef(false);
  const prependHoldRef = useRef(false);
  const attachmentDraft = useAttachmentDraft();
  /* Locks Send synchronously so a double click sends once. */
  const sendingRef = useRef(false);
  /* One abort controller per in-flight file upload, keyed by draft item id. */
  const uploadControllersRef = useRef<Map<string, AbortController>>(new Map());
  /* The web session established by uploadRoomAttachments for this draft. */
  const uploadSessionRef = useRef("");
  /* The target chosen when Send starts; Retry reuses it. */
  const uploadContextRef = useRef<DraftUploadContext | null>(null);
  /* Set when the view unmounts so an upload loop stops starting new files. */
  const uploadClosedRef = useRef(false);
  const offlineRef = useRef(offline);
  offlineRef.current = offline;
  const { byName, rows: roomRows } = useRooms();
  const liveRemoteName = useLiveDeviceName(room.device, room.deviceName);

  useEffect(() => {
    const controllers = uploadControllersRef.current;
    return () => {
      uploadClosedRef.current = true;
      for (const controller of controllers.values()) {
        controller.abort();
      }
      controllers.clear();
    };
  }, []);

  /* REQ-ROOM-008: the faces of the room, its lead and its members, with each
     agent's configured color for the group chat. */
  const faces = useMemo(() => {
    const map: Record<string, FaceRef> = {};
    for (const name of [room.name, room.lead, ...(room.members || [])]) {
      if (!name || map[name]) {
        continue;
      }
      const row = byName[name];
      map[name] = {
        name,
        label: agentLabel(name, byName),
        color: row ? row.color : undefined,
        presence: row ? row.presence : undefined,
      };
    }
    return map;
  }, [byName, room.name, room.lead, room.members]);

  /* The mention roster: the lead first, then the members, without repeats. */
  const mentionNames = useMemo(() => {
    const names = [room.lead, ...(room.members || [])].filter(Boolean);
    return Array.from(new Set(names));
  }, [room.lead, room.members]);

  /* One project list per room for the header, dividers and project panel. */
  useEffect(() => {
    if (offline) {
      return undefined;
    }
    let alive = true;
    setProjects([]);
    void (room.device ? listProjects(undefined, room.device) : listProjects())
      .then((all) => {
        if (alive) {
          setProjects(Array.isArray(all) ? all : []);
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [room.device, offline]);

  const team = room.kind === "team";
  const mentions = useMemo(
    () => team ? groupMentions(mentionNames, faces) : undefined,
    [team, mentionNames, faces]
  );
  const highlightedDraft = useMemo(() => mentions?.format(draft, true), [draft, mentions]);
  useLayoutEffect(() => {
    if (draftMirror.current && inputRef.current) {
      draftMirror.current.scrollTop = inputRef.current.scrollTop;
    }
  }, [draft]);

  const loadEvents = useCallback(async (ids: string[]) => {
    if (ids.length === 0) {
      return;
    }
    const fetched = await Promise.all(
      ids.map(async (id) => {
        try {
          const page = await (room.device
            ? listEvents(id, 0, { view: "chat" }, room.device)
            : listEvents(id, 0, { view: "chat" }));
          const list = Array.isArray(page?.events) ? page.events : [];
          /* Never move the stream resume cursor backwards when a slower GET
             finishes after newer SSE events already arrived. */
          const pageSeq = Number(page?.last_seq) || 0;
          loadedSeqRef.current[id] = Math.max(loadedSeqRef.current[id] || 0, pageSeq);
          return { id, ok: true as const, events: list };
        } catch {
          return { id, ok: false as const, events: [] as SessionEvent[] };
        }
      })
    );
    setEvents((current) => {
      let next: Record<string, SessionEvent[]> | null = null;
      for (const entry of fetched) {
        const prev = current[entry.id];
        if (!entry.ok) {
          /* Preserve any already-loaded transcript when a reconnect GET fails. */
          if (prev === undefined) {
            if (!next) next = { ...current };
            next[entry.id] = [];
          }
          continue;
        }
        const merged = mergeEvents(prev, entry.events);
        if (merged !== prev) {
          if (!next) next = { ...current };
          next[entry.id] = merged;
        }
      }
      return next || current;
    });
  }, [room.device]);

  /* REQ-ROOM-002: the newest page of segments loads first, ascending by
     updated_at so the last segment is the most recently active. Spec 85
     REQ-ARC-011: the page also reloads when the room's cleared_at changes, so
     the server's now-filtered segments replace the cleared ones at once. */
  useEffect(() => {
    if (offline) {
      return undefined;
    }
    let alive = true;
    (room.device
      ? roomSegments(room.name, {
          limit: LIMIT,
          ...(projectQuery !== undefined ? { project: projectQuery } : {}),
        }, room.device)
      : roomSegments(room.name, {
          limit: LIMIT,
          ...(projectQuery !== undefined ? { project: projectQuery } : {}),
        }))
      .then((page) => {
        if (!alive) {
          return undefined;
        }
        setLoadError("");
        setOlderError("");
        setAutoPageStopped(false);
        const list = (page.segments || []).slice().sort(byUpdatedAt);
        setSegments((current) =>
          current.length > 0 && project && focusSession
            ? mergeSegments(current, list)
            : list
        );
        setHasMore(Boolean(page.has_more));
        return loadEvents(shownSessionIds(list, project ? focusSession : ""));
      })
      .then(() => {
        if (alive) {
          setLoading(false);
        }
      })
      .catch((failure: unknown) => {
        if (alive) {
          setLoadError(errorMessage(failure));
          setLoading(false);
        }
      });
    return () => {
      alive = false;
    };
  }, [room.name, room.device, offline, loadEvents, clearedAt, projectQuery, project, focusSession]);

  const lastSegment =
    segments.length > 0 ? segments[segments.length - 1] : null;
  const newestId = lastSegment ? lastSegment.session_id : "";
  const focusedSegment =
    project && focusSession
      ? segments.find((item) => item.session_id === focusSession) || null
      : null;
  /* One active session id drives SSE, live status, Stop, ContextMeter,
     background tasks, and session presence. When a project chat is opened on
     an older topic, it targets that topic rather than the newest segment. */
  const activeSessionId =
    project && focusSession
      ? focusedSegment
        ? focusedSegment.session_id
        : ""
      : newestId;
  const activeSessionIdRef = useRef(activeSessionId);
  activeSessionIdRef.current = activeSessionId;
  /* Wait for a pinned focusSession to page in before allowing sends/uploads
     so attachments cannot accidentally land on the newest segment. */
  const focusResolving = Boolean(
    project &&
      focusSession &&
      !focusedSegment &&
      !olderError &&
      !autoPageStopped &&
      (loading || loadingOlder || hasMore)
  );
  /* When paging completes (or stops on error) without finding the requested
     focusSession, block uploads/sends to that target instead of guessing. */
  const focusUnavailable = Boolean(
    project &&
      focusSession &&
      !focusedSegment &&
      !focusResolving
  );
  /* The active session's events are loaded (an empty page also counts, so the
     stream is not held back by a session with no events). */
  const activeLoaded = activeSessionId
    ? events[activeSessionId] !== undefined
    : false;
  /* Spec #42: report tab presence only for local sessions. */
  useSessionPresence(room.device || offline ? "" : activeSessionId);

  /* Spec 94 REQ-PJ-035: the room follows the newest topic's project unless the
     caller pins one; picking another project arms the next send. */
  const currentSegmentProject = lastSegment ? lastSegment.project || "" : "";
  const fixedProject = hasProjectProp ? project || "" : currentSegmentProject;
  const displayProject = armedProject !== null ? armedProject : fixedProject;

  /* The slash command menu (owner 2026-11-11). */
  const slashCommands: SlashCommand[] = [
    {
      name: "new",
      title: "New session",
      description: "Start a fresh session",
      icon: "square-pen",
      group: "Session",
      run: () => setNewTopic(true),
    },
    {
      name: "compact",
      title: "Compact",
      description: "Summarize and continue",
      icon: "minimize-2",
      group: "Session",
      run: () => void compactNow(),
    },
  ];
  if (team) {
    if (mentionNames.length) {
      slashCommands.push({
        name: "mention",
        title: "Mention an agent",
        description: "Choose a teammate",
        icon: "at-sign",
        run: openMentions,
      });
    }
    slashCommands.push({
      name: "discuss",
      title: "Discuss",
      description: "Discuss the next message",
      icon: "messages-square",
      group: "Work",
      run: () => setDiscuss(true),
    });
  } else {
    if (displayProject) {
      /* The owner writes the work after it and sends it; the agent starts the
         Lana task. */
      slashCommands.push({
        name: "task",
        title: "Lana task",
        description: "Start a Lana task on the board",
        icon: "list-checks",
        group: "Work",
        run: (retained) => setDraft("/task " + retained),
      });
    }
    /* Composer redesign: /tasks opens the background task panel. */
    slashCommands.push({
      name: "tasks",
      title: "Background tasks",
      description: "View background tasks",
      icon: "square-terminal",
      group: "Work",
      run: () => setTasksOpen(true),
    });
  }
  const slash = useSlashMenu(draft, setDraft, slashCommands);
  useLayoutEffect(() => {
    if (slash.open) {
      document.getElementById(slash.id + "-" + slash.index)?.scrollIntoView?.({ block: "nearest" });
    }
  }, [slash.id, slash.index, slash.open]);

  const projectsById = useMemo(() => {
    const map: Record<string, Project> = {};
    for (const entry of projects) {
      map[entry.id] = entry;
    }
    return map;
  }, [projects]);
  const projectLabel = useCallback(
    (id: string) => (id ? projectsById[id]?.name || id : ""),
    [projectsById]
  );
  const showProjectName = !project && !armedProject && Boolean(displayProject);
  const projectTip = "Project · " + projectLabel(displayProject);
  // The project name opens its panel wherever it is already visible.
  const projectTrigger = {
    "aria-label": projectTip,
    "aria-haspopup": "dialog" as const,
    "aria-expanded": panelOpen,
    onClick: () => setPanelOpen(true),
  };
  /* Spec 94 wave 2: local project dialogs only; remote projects are read-only
     until the peer proxy allows project mutations. */
  const activeProjectForDialogs =
    !room.device && displayProject
      ? projectsById[displayProject] || emptyProject(displayProject)
      : undefined;

  const newestEvents = activeSessionId
    ? events[activeSessionId] || EMPTY_EVENTS
    : EMPTY_EVENTS;
  const currentEvents = useMemo(
    () => currentTurnEvents(newestEvents),
    [newestEvents]
  );
  const needsYou = useMemo(() => {
    const open = new Map<string, string>();
    for (const list of Object.values(childEvents)) {
      for (const event of list) {
        const payload =
          event.payload && typeof event.payload === "object"
            ? (event.payload as Record<string, unknown>)
            : {};
        if (
          event.kind === "question/asked" ||
          event.kind === "approval/asked"
        ) {
          const agent = stringOf(event.agent) || stringOf(payload.agent);
          const requestId = stringOf(payload.request_id) || "seq-" + event.seq;
          if (agent) {
            open.set(requestId, agent);
          }
        } else if (
          event.kind === "question/answered" ||
          event.kind === "approval/decided"
        ) {
          const requestId = stringOf(payload.request_id);
          if (requestId) {
            open.delete(requestId);
          }
        }
      }
    }
    return Array.from(new Set(open.values()));
  }, [childEvents]);
  const rosterLive = useMemo<GroupLive>(
    () => ({
      speaker: liveSpeaker,
      queue: liveQueue,
      running: turnRunning,
      cancelled: liveCancelled,
      needsYou,
    }),
    [liveSpeaker, liveQueue, turnRunning, liveCancelled, needsYou]
  );
  const rosterStates = useMemo(
    () => groupStates(mentionNames, currentEvents, rosterLive),
    [mentionNames, currentEvents, rosterLive]
  );
  const headerInfo = groupHeaderChip(mentionNames, rosterStates, (name) =>
    agentLabel(name, byName)
  );

  const activeMembers = mentionNames.filter((name) =>
    ["working", "waiting", "needs", "failed"].includes(rosterStates[name] ?? "idle")
  );

  const inThisChat = useMemo(
    () => (team ? mentionNames : [room.name]),
    [team, mentionNames, room.name]
  );
  const projectForMentions = displayProject
    ? projectsById[displayProject]
    : undefined;
  const projectAgentsForMentions = useMemo(
    () =>
      projectForMentions
        ? uniqueNames([
            projectForMentions.lead,
            ...(projectForMentions.members || []),
          ])
        : [],
    [projectForMentions]
  );
  const configuredAgents = useMemo(
    () =>
      uniqueNames([
        ...roomRows
          .filter((row) => row.kind !== "team")
          .map((row) => row.name),
        ...projectAgentsForMentions,
        ...inThisChat,
      ]),
    [roomRows, projectAgentsForMentions, inThisChat]
  );
  const mentionSections = useMemo(() => {
    const query = (mentionToken ? mentionToken.query : "").toLowerCase();
    const matches = (name: string) => {
      if (!query) {
        return true;
      }
      const label = agentLabel(name, byName).toLowerCase();
      return (
        name.toLowerCase().startsWith(query) || label.startsWith(query)
      );
    };
    const sections: MentionSection[] = [];
    const inChat = inThisChat.filter(matches);
    if (inChat.length > 0) {
      sections.push({
        key: "in",
        title: "IN THIS CHAT",
        items: inChat.map((name) => ({
          name,
          label: agentLabel(name, byName),
          kind: "in",
        })),
      });
    }
    // Only a local one-to-one project chat supports inviting an outside agent.
    if (!room.device && projectForMentions && !team && project) {
      const notInChat = projectAgentsForMentions.filter(
        (name) => !inThisChat.includes(name) && matches(name)
      );
      if (notInChat.length > 0) {
        sections.push({
          key: "invite",
          title: "NOT IN THIS CHAT",
          items: notInChat.map((name) => ({
            name,
            label: agentLabel(name, byName),
            sub: "Invite to this chat",
            kind: "invite",
          })),
        });
      }
      const notInProject = configuredAgents.filter(
        (name) =>
          !projectAgentsForMentions.includes(name) &&
          !inThisChat.includes(name) &&
          matches(name)
      );
      if (notInProject.length > 0) {
        sections.push({
          key: "add",
          title: "NOT IN THIS PROJECT",
          items: notInProject.map((name) => ({
            name,
            label: agentLabel(name, byName),
            sub: "Add to " + projectForMentions.name + " & invite",
            kind: "add",
          })),
        });
      }
    }
    let index = 0;
    return sections.map((section) => ({
      ...section,
      items: section.items.map((item) => ({
        ...item,
        index: index++,
      })),
    }));
  }, [
    mentionToken,
    room.device,
    team,
    project,
    inThisChat,
    projectForMentions,
    projectAgentsForMentions,
    configuredAgents,
    byName,
  ]);
  const flatMentionOptions = useMemo(
    () => mentionSections.flatMap((section) => section.items),
    [mentionSections]
  );
  const mentionActive =
    flatMentionOptions.length > 0
      ? Math.min(mentionIndex, flatMentionOptions.length - 1)
      : 0;
  const mentionOpen =
    Boolean(mentionToken) &&
    !mentionDismissed &&
    flatMentionOptions.length > 0;
  useLayoutEffect(() => {
    if (mentionOpen) {
      document.getElementById(mentionListId + "-" + mentionActive)?.scrollIntoView?.({ block: "nearest" });
    }
  }, [mentionActive, mentionListId, mentionOpen]);

  const finishLive = useCallback(() => {
    startedRef.current = false;
    setTurnRunning(false);
    setLiveText("");
    setLiveThinking(false);
    setLiveTool("");
    setLiveSpeaker("");
    setLiveQueue([]);
    setLiveCancelled(false);
    setLiveChild("");
    setLiveTurnId("");
    setLiveStartedAt(0);
    /* A turn that ended waits for no approval. The stored decision carries an
       id of its own, so it does not close the card. */
    setApprovals((current) => current.filter((item) => item.decided));
  }, []);

  /* REQ-ROOM-004: a turn started elsewhere shows up in the timeline. When the
     hub names a new last session, reload the newest page, merge it in ascending
     updated_at order (so the active segment moves to the end) and clear the
     working state when that segment is already settled. */
  const lastSession = room.last_message ? room.last_message.session_id : "";
  useEffect(() => {
    if (offline || !lastSession || handledSessionRef.current === lastSession) {
      return;
    }
    handledSessionRef.current = lastSession;
    let alive = true;
    (room.device
      ? roomSegments(room.name, {
          limit: LIMIT,
          ...(projectQuery !== undefined ? { project: projectQuery } : {}),
        }, room.device)
      : roomSegments(room.name, {
          limit: LIMIT,
          ...(projectQuery !== undefined ? { project: projectQuery } : {}),
        }))
      .then((page) => {
        if (!alive) {
          return undefined;
        }
        const list = page.segments || [];
        setSegments((current) => mergeSegments(current, list));
        const target = list.find(
          (segment) => segment.session_id === lastSession
        );
        if (
          target &&
          !isActiveStatus(target.status) &&
          target.session_id === activeSessionIdRef.current
        ) {
          finishLive();
        }
        return loadEvents(shownSessionIds(list, project ? focusSession : ""));
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [lastSession, room.name, room.device, offline, loadEvents, finishLive, projectQuery, project, focusSession]);

  /* The live tail streams the newest segment exactly like the session view. It
     opens only once that segment's events have loaded and resumes from the
     loaded last seq, so the server replays just what is new. A turn started
     here replays its own log over the stream. The connect frames (status,
     approval, question, secret_request) are sent regardless of from_seq, so
     the running state and the open cards still arrive (see web/sse.go). */
  useEffect(() => {
    if (!activeSessionId || !activeLoaded || offline) {
      return undefined;
    }
    const id = activeSessionId;
    const stream = openStream(id, {
      fromSeq: loadedSeqRef.current[id] || 0,
      view: "chat",
      ...(room.device ? { device: room.device } : {}),
      onState: (state) => setStreamState(state),
      onEvent: (event) => {
        /* Child sessions (a member's own session in a team room) stream their
           events too; the room shows only its own conversation. */
        const childId = (event as { child_session_id?: unknown }).child_session_id;
        if (typeof childId === "string" && childId) {
          setChildEvents((current) => {
            const list = current[childId] || [];
            const next = mergeEvent(list, event);
            if (next === list) {
              return current;
            }
            return { ...current, [childId]: next };
          });
          if (event.kind === "turn/start") {
            setLiveChild(childId);
          }
          return;
        }
        setEvents((current) => {
          const list = current[id] || [];
          const next = mergeEvent(list, event);
          if (next === list) {
            return current;
          }
          return { ...current, [id]: next };
        });
        const payload =
          event.payload && typeof event.payload === "object"
            ? (event.payload as Record<string, unknown>)
            : {};
        if (event.kind === "assistant/message" || event.kind === "tool/call") {
          setLiveText("");
          setLiveThinking(false);
        }
        /* REQ-JBN-022: refresh the background pill on a tool result or a job
           notice, so a job started mid-visit appears without a reload. */
        if (
          event.kind === "tool/result" ||
          (event.kind === "user/message" && jobNoticeOf(payload) !== null)
        ) {
          setJobRefresh((value) => value + 1);
        }
        if (event.kind === "turn/end") {
          finishLive();
        }
        if (event.kind === "question/answered") {
          const requestId = stringOf(payload.request_id);
          if (requestId) {
            setClosedQuestionIds((current) =>
              current.includes(requestId) ? current : current.concat([requestId])
            );
          }
        }
        if (event.kind === "approval/decided") {
          const requestId = stringOf(payload.request_id);
          const outcome = stringOf(payload.outcome) || "unavailable";
          setApprovals((current) =>
            current.map((item) =>
              item.request_id === requestId
                ? { ...item, decided: outcome, deciding: false }
                : item
            )
          );
        }
      },
      onFrame: (frame) => {
        /* Spec 94 wave 2: the group room publishes its queue and speaker end
           alongside the speaker frame. */
        if (frame.kind === "queue") {
          const raw = Array.isArray(frame.queue) ? frame.queue : [];
          setLiveQueue(
            raw.filter(
              (value): value is string =>
                typeof value === "string" && value.length > 0
            )
          );
          return;
        }
        if (frame.kind === "speaker_end") {
          const ended = stringOf(frame.name);
          setLiveSpeaker((current) => (current === ended || !ended ? "" : current));
          setLiveTool("");
          setLiveText("");
          return;
        }
        /* A team handoff streams child frames tagged with their session id and
           agent (API-TEAM-011). The group room builds the member row from the
           delegation, so a child frame leaves the lead's live state alone. */
        if (stringOf(frame.child_session_id)) {
          /* Group rooms: a teammate's tool calls show who works on what. */
          if (frame.kind === "tool_call") {
            const agent = stringOf(frame.agent);
            if (agent) {
              setLiveSpeaker(agent);
            }
            setLiveTool(stringOf(frame.name));
          }
          if (frame.kind === "tool_result") setLiveTool("");
          return;
        }
        if (frame.kind === "speaker") {
          const name = stringOf(frame.name);
          setLiveSpeaker(name);
          if (name) {
            setLiveQueue((current) => current.filter((item) => item !== name));
          }
          setLiveCancelled(false);
          setLiveTool("");
          setLiveText("");
          return;
        }
        const turnId = stringOf(frame.turn_id);
        if (turnId) {
          setLiveTurnId(turnId);
        }
        if (!startedRef.current) {
          startedRef.current = true;
          setLiveStartedAt(Date.now());
        }
        if (frame.kind === "text_delta" && frame.text) {
          setLiveThinking(false);
          setLiveText((current) => current + String(frame.text));
          return;
        }
        if (frame.kind === "thinking_delta") {
          setLiveThinking(true);
          return;
        }
        if (frame.kind === "tool_call") {
          setLiveThinking(false);
          setLiveText("");
          setLiveTool(stringOf(frame.name));
          return;
        }
        if (frame.kind === "tool_result" || frame.kind === "step_retry") {
          setLiveTool("");
          setLiveThinking(false);
          setLiveText("");
        }
      },
      onStatus: (status) => {
        setTurnRunning(Boolean(status.turn_running));
      },
      onTurn: () => {
        finishLive();
      },
      onApproval: (approval: ApprovalEvent) => {
        if (!approval.request_id) {
          return;
        }
        setApprovals((current) =>
          current.some((item) => item.request_id === approval.request_id)
            ? current
            : current.concat([
                { ...approval, decided: "", deciding: false, error: "" },
              ])
        );
        setTurnRunning(true);
      },
      onQuestion: (incoming: QuestionEvent) => {
        if (!incoming.request_id) {
          return;
        }
        setQuestion((current) =>
          current && current.request_id === incoming.request_id
            ? current
            : {
                request_id: incoming.request_id,
                call_id: incoming.call_id || "",
                expires_at: Number(incoming.expires_at) || 0,
                turn_id: incoming.turn_id || "",
                questions: Array.isArray(incoming.questions)
                  ? incoming.questions
                  : [],
              }
        );
      },
      onSecretRequest: (incoming) => {
        receiveSecret(incoming);
      },
      onShutdown: () => {
        setStreamState("reconnecting");
      },
    });
    return () => {
      stream.close();
      finishLive();
    };
  }, [activeSessionId, activeLoaded, room.device, offline, finishLive, receiveSecret]);

  /* REQ-ROOM-005: debounce visible reads. A question can increase unread
     without changing last_message. A background tab should never clear it. */
  const lastMessageAt = room.last_message?.at;
  const lastMessageSession = room.last_message?.session_id;
  useEffect(() => {
    if (offline) {
      return undefined;
    }
    let timer: number | undefined;
    const schedule = () => {
      window.clearTimeout(timer);
      if (document.hidden) return;
      timer = window.setTimeout(() => {
        void (room.device ? markRoomRead(room.name, room.device) : markRoomRead(room.name)).catch(() => undefined);
      }, 1000);
    };
    schedule();
    document.addEventListener("visibilitychange", schedule);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [room.name, room.device, offline, lastMessageAt, lastMessageSession, room.unread]);

  const hasSessionFooter = Boolean(sessionFooter);

  const nodes = useMemo<TimelineNode[]>(() => {
    /* REQ-ROOM-002: build the visible items of each segment first, so a segment
       with no visible turn or notice is left out along with its divider. Each
       segment's items are cached by its events array (and, for the newest
       segment, by the live inputs it uses), so an unrelated event or live-state
       change does not rebuild every loaded segment (perf: chat load). */
    const cache = segmentCacheRef.current;
    const liveNow: LiveTurnState = {
      running: turnRunning,
      turnId: liveTurnId,
      startedAt: liveStartedAt,
    };
    const liveKey = turnRunning + "|" + liveTurnId + "|" + liveStartedAt;
    const blocks: { segment: Segment; items: TimelineNode[] }[] = [];
    const liveIds = new Set<string>();
    /* Spec 85 REQ-ARC-005: a segment last updated at or before the clear is
       gone from the timeline. */
    const shownSegments = segments.filter(
      (segment) =>
        (clearedAt <= 0 || Number(segment.updated_at) > clearedAt) &&
        (!project || !focusSession || segment.session_id === focusSession)
    );
    for (let index = 0; index < shownSegments.length; index += 1) {
      const segment = shownSegments[index];
      if (!segment) {
        continue;
      }
      const id = segment.session_id;
      const segEvents = events[id] || [];
      const isNewest = id === activeSessionId;
      const key = clearedAt + (isNewest ? "|" + liveKey : "");
      liveIds.add(id);
      let cached = cache.get(id);
      if (!cached || cached.events !== segEvents || cached.liveKey !== key) {
        cached = {
          events: segEvents,
          liveKey: key,
          items: segmentEntries(segment, segEvents, isNewest ? liveNow : {}, clearedAt),
        };
        cache.set(id, cached);
      }
      if (cached.items.length === 0) {
        continue;
      }
      blocks.push({ segment, items: cached.items });
    }
    for (const id of Array.from(cache.keys())) {
      if (!liveIds.has(id)) {
        cache.delete(id);
      }
    }

    /* A divider opens each visible segment: the full channel and date, or a
       lighter "New topic" when the channel and day did not change. The first
       visible segment always takes the full divider. */
    const list: TimelineNode[] = [];
    let first = true;
    let previousChannel = "";
    let previousDay = "";
    let previousProject = "";
    for (const block of blocks) {
      const channel = block.segment.channel;
      const day = dayKey(block.segment.created_at);
      const topic = !first && channel === previousChannel && day === previousDay;
      const segmentProject = block.segment.project || "";
      /* Spec 94 REQ-PJ-036: name the project when the topic changed, and on the
         first visible segment when it runs in a project. */
      const projectChanged = first
        ? Boolean(segmentProject)
        : segmentProject !== previousProject;
      list.push({
        key: "div-" + block.segment.session_id,
        at: block.segment.created_at,
        kind: "divider",
        sessionId: block.segment.session_id,
        channel,
        date: shortDate(block.segment.created_at),
        topic,
        project: projectChanged ? segmentProject : undefined,
      });
      for (const item of block.items) {
        list.push(item);
      }
      if (hasSessionFooter) {
        list.push({
          key: "footer-" + block.segment.session_id,
          at: 0,
          kind: "footer",
          sessionId: block.segment.session_id,
        });
      }
      first = false;
      previousChannel = channel;
      previousDay = day;
      previousProject = segmentProject;
    }

    /* REQ-ROOM-002: one day divider per day. A full segment divider already
       names its day, so the first message under it does not repeat it. */
    const withDays: TimelineNode[] = [];
    let lastDay = "";
    for (const node of list) {
      if (node.kind === "divider") {
        if (!node.topic) {
          lastDay = dayKey(node.at);
        }
        withDays.push(node);
        continue;
      }
      const key = dayKey(node.at);
      if (key && key !== lastDay) {
        withDays.push({
          key: "day-" + key + "-" + node.key,
          at: node.at,
          kind: "day",
          dayLabel: dayLabel(node.at),
        });
        lastDay = key;
      }
      withDays.push(node);
    }

    const finalNodes = collapseSummaries(withDays);

    /* Perf: the rows present at the first load (and at each loadOlder prepend)
       mount without the entrance animation; only a row that arrives later (a
       streamed message) gets .msg-enter. */
    if (prependHoldRef.current) {
      prependHoldRef.current = false;
      for (const node of finalNodes) {
        heldKeysRef.current.add(node.key);
      }
    } else if (!firstLoadRef.current && finalNodes.length > 0) {
      firstLoadRef.current = true;
      for (const node of finalNodes) {
        heldKeysRef.current.add(node.key);
      }
    }
    return finalNodes;
  }, [segments, events, activeSessionId, turnRunning, liveTurnId, liveStartedAt, clearedAt, hasSessionFooter, project, focusSession]);

  useStickToBottom(scrollRef, stickRef);

  /* API reply: clicking Reply sets a target and focuses the composer input. */
  useEffect(() => {
    if (replyTarget) {
      inputRef.current?.focus();
    }
  }, [replyTarget]);

  /* The timeline is bottom anchored: new content scrolls into view unless the
     owner has scrolled up (AC-ROOM-002, AC-ROOM-003). */
  useEffect(() => {
    setQueuedMessages([]);
  }, [room.name, projectQuery]);

  const visibleQueued = useMemo(
    () => reconcileQueuedMessages(queuedMessages, events),
    [queuedMessages, events]
  );

  useEffect(() => {
    if (visibleQueued.length !== queuedMessages.length) {
      setQueuedMessages(visibleQueued);
    }
  }, [visibleQueued, queuedMessages]);

  useLayoutEffect(() => {
    const node = scrollRef.current;
    if (!node) {
      return;
    }
    if (prependRef.current !== null) {
      node.scrollTop = node.scrollHeight - prependRef.current;
      prependRef.current = null;
      return;
    }
    if (stickRef.current) {
      node.scrollTop = node.scrollHeight;
    }
  }, [nodes, liveText, visibleQueued, sessionFooter]);

  /* Spec 94 REQ-PJ-026: a project chat opened at one topic scrolls to its
     divider once the first page is in. */
  const scrolledSession = useRef("");
  useEffect(() => {
    if (!focusSession) {
      scrolledSession.current = "";
      return;
    }
    if (scrolledSession.current === focusSession) return;
    if (project) {
      /* A project shows only the picked chat, so it opens at its newest message. */
      scrolledSession.current = focusSession;
      pinToBottom(scrollRef, stickRef);
      return;
    }
    const node = scrollRef.current;
    const target = Array.from(node?.querySelectorAll<HTMLElement>("[data-session]") ?? [])
      .find((item) => item.dataset.session === focusSession);
    if (target) {
      scrolledSession.current = focusSession;
      stickRef.current = false;
      target.scrollIntoView?.({ block: "center" });
    }
  }, [focusSession, nodes, project]);

  /* AC-ROOM-003: scrolling to the top loads the previous page of segments and
     holds the visible position. */
  const loadOlder = useCallback(async () => {
    if (offline || loadingOlder || !hasMore || segments.length === 0) {
      return;
    }
    setLoadingOlder(true);
    setOlderError("");
    /* The prepended rows are part of history, so they mount without animating. */
    prependHoldRef.current = true;
    const node = scrollRef.current;
    prependRef.current = node ? node.scrollHeight : 0;
    const oldest = segments[0];
    const cursor = oldest ? oldest.updated_at : 0;
    const knownIds = new Set(segments.map((segment) => segment.session_id));
    try {
      const page = await (room.device
        ? roomSegments(room.name, {
            before: cursor,
            limit: LIMIT,
            ...(projectQuery !== undefined ? { project: projectQuery } : {}),
          }, room.device)
        : roomSegments(room.name, {
            before: cursor,
            limit: LIMIT,
            ...(projectQuery !== undefined ? { project: projectQuery } : {}),
          }));
      const older = page.segments || [];
      const merged = mergeSegments(segments, older);
      const nextOldest = merged[0];
      const addedAny = older.some((segment) => !knownIds.has(segment.session_id));
      const cursorMoved = Boolean(nextOldest && nextOldest.updated_at < cursor);
      if (Boolean(page.has_more) && (!addedAny || !cursorMoved)) {
        setAutoPageStopped(true);
      }
      setSegments((current) => mergeSegments(current, older));
      setHasMore(Boolean(page.has_more));
      await loadEvents(shownSessionIds(older, project ? focusSession : ""));
    } catch (failure: unknown) {
      /* Stop auto-paging on error; the user can retry manually or scroll again. */
      setOlderError(errorMessage(failure));
      setAutoPageStopped(true);
    } finally {
      setLoadingOlder(false);
    }
  }, [
    offline,
    loadingOlder,
    hasMore,
    segments,
    room.name,
    room.device,
    projectQuery,
    project,
    focusSession,
    loadEvents,
  ]);

  /* Automatically page older segments until a requested focusSession is loaded
     so scrolling, SSE, Stop, and uploads target the requested topic. Stops on
     error or stalled cursor so failed requests never spin in a retry loop. */
  useEffect(() => {
    if (
      offline ||
      !project ||
      !focusSession ||
      focusedSegment ||
      loading ||
      loadingOlder ||
      !hasMore ||
      autoPageStopped ||
      Boolean(olderError)
    ) {
      return;
    }
    void loadOlder();
  }, [
    offline,
    project,
    focusSession,
    focusedSegment,
    loading,
    loadingOlder,
    loadOlder,
    hasMore,
    autoPageStopped,
    olderError,
  ]);

  const currentWebSessionId = useMemo(() => {
    if (project && focusSession) {
      return segments.find((item) => item.session_id === focusSession && item.channel === "web")?.session_id || "";
    }
    for (let index = segments.length - 1; index >= 0; index -= 1) {
      const current = segments[index];
      if (current && current.channel === "web") {
        return current.session_id;
      }
    }
    return "";
  }, [segments, project, focusSession]);

  const compacting = useCompaction(
    currentWebSessionId,
    (outcome) => {
      const session = currentWebSessionId;
      if ("error" in outcome) {
        setCompact({ session, phase: "error", message: errorMessage(outcome.error) });
        return;
      }
      const { result } = outcome;
      setCompact({
        session, phase: "done",
        message: "Context compacted · " + result.tokens_before.toLocaleString() + " → " + result.tokens_after.toLocaleString() + " tokens",
      });
    },
    room.device
  );
  /* Spec 95 MD·8: close remote side panels, menus, and abort any in-flight
     uploads immediately when the linked laptop goes offline, keeping only the
     readable transcript open. */
  useEffect(() => {
    if (!offline) {
      return;
    }
    setPanelOpen(false);
    setProjectPickerOpen(false);
    setRemoteProfileOpen(false);
    setMenuOpen(false);
    setTasksOpen(false);
    for (const controller of uploadControllersRef.current.values()) {
      controller.abort();
    }
    uploadControllersRef.current.clear();
  }, [offline]);
  const compactStatus = compacting
    ? { phase: "pending", message: "Compacting context…" }
    : compact?.session === currentWebSessionId ? compact : null;

  useEffect(() => {
    if (compact?.phase !== "done") return;
    const timer = window.setTimeout(() => setCompact(null), 6000);
    return () => window.clearTimeout(timer);
  }, [compact]);

  /* REQ-CHF-009 and 1B: files dropped anywhere on the room become draft files,
     like the paperclip. Nothing uploads until Send. */
  const fileDrop = useFileDrop(offline ? () => undefined : attachmentDraft.addFiles);

  const allEvents = useMemo(() => {
    const out: SessionEvent[] = [];
    for (const segment of segments) {
      const list = events[segment.session_id] || [];
      for (const event of list) {
        out.push(event);
      }
    }
    return out;
  }, [segments, events]);

  const activeQuestion = useMemo(() => {
    const found = openQuestionFromEvents(allEvents);
    if (found && !closedQuestionIds.includes(found.request_id)) {
      return found;
    }
    if (question && !closedQuestionIds.includes(question.request_id)) {
      return question;
    }
    return null;
  }, [allEvents, question, closedQuestionIds]);

  const activeApproval = approvals.find((item) => !item.decided) || null;
  const secrets = useSecretRequest(allEvents, childEvents, secretStream, room.device);

  function onScroll() {
    const node = scrollRef.current;
    if (!node) {
      return;
    }
    stickRef.current =
      node.scrollHeight - node.scrollTop - node.clientHeight < STICK_THRESHOLD;
    if (node.scrollTop <= 0 && hasMore && !loadingOlder && !focusedSegment) {
      void loadOlder();
    }
  }

  const submitQuestion = useCallback(
    async (
      request: QuestionEvent,
      send: (requestId: string) => Promise<unknown>
    ) => {
      const requestId = request && request.request_id;
      if (!requestId) {
        return { ok: false, message: "Could not send. Try again." };
      }
      setQuestionBusy(true);
      try {
        await send(requestId);
        setClosedQuestionIds((current) =>
          current.includes(requestId) ? current : current.concat([requestId])
        );
        setQuestion((current) =>
          current && current.request_id === requestId ? null : current
        );
        return { ok: true };
      } catch (failure) {
        if (
          failure instanceof ApiError &&
          failure.status === 409 &&
          failure.code === "question_closed"
        ) {
          setClosedQuestionIds((current) =>
            current.includes(requestId) ? current : current.concat([requestId])
          );
          return { ok: true };
        }
        if (
          failure instanceof ApiError &&
          failure.status === 409 &&
          failure.code === "laptop_offline"
        ) {
          return {
            ok: false,
            message:
              (liveRemoteName || "Remote device") +
              " is offline. Try again when it reconnects.",
          };
        }
        return { ok: false, message: "Could not send. Try again." };
      } finally {
        setQuestionBusy(false);
      }
    },
    [liveRemoteName]
  );

  const handleQuestionSubmit = useCallback(
    (request: QuestionEvent, body: QuestionAnswerRequest) =>
      submitQuestion(request, (requestId) =>
        room.device ? answerQuestion(requestId, body, room.device) : answerQuestion(requestId, body)
      ),
    [submitQuestion, room.device]
  );

  const handleQuestionSkipAll = useCallback(
    (request: QuestionEvent) =>
      submitQuestion(request, (requestId) =>
        room.device ? skipAllQuestions(requestId, room.device) : skipAllQuestions(requestId)
      ),
    [submitQuestion, room.device]
  );

  const handleQuestionExpire = useCallback((request: QuestionEvent) => {
    const requestId = request && request.request_id;
    if (requestId) {
      setClosedQuestionIds((current) =>
        current.includes(requestId) ? current : current.concat([requestId])
      );
    }
  }, []);

  const handleApprovalAnswer = useCallback(
    async (
      approval: ApprovalEvent,
      outcome: string,
      proof?: ApprovalProof,
      reason?: string
    ) => {
      setApprovals((current) =>
        current.map((item) =>
          item.request_id === approval.request_id
            ? { ...item, deciding: true, error: "" }
            : item
        )
      );
      try {
        await (room.device
          ? answerApproval(approval.request_id, outcome, reason, proof, room.device)
          : answerApproval(approval.request_id, outcome, reason, proof));
        setApprovals((current) =>
          current.map((item) =>
            item.request_id === approval.request_id
              ? { ...item, decided: outcome, deciding: false }
              : item
          )
        );
      } catch (failure) {
        setApprovals((current) =>
          current.map((item) =>
            item.request_id === approval.request_id
              ? { ...item, deciding: false, error: errorMessage(failure) }
              : item
          )
        );
      }
    },
    [room.device]
  );

  const handleApprovalExpire = useCallback((approval: ApprovalEvent) => {
    setApprovals((current) =>
      current.map((item) =>
        item.request_id === approval.request_id
          ? { ...item, decided: item.decided || "unavailable", deciding: false }
          : item
      )
    );
  }, []);

  const handleApprovalDismiss = useCallback(() => {
    setApprovals((current) => current.filter((item) => !item.decided));
  }, []);

  const handleApprovalSendMessage = useCallback(
    async (text: string) => {
      const body: SendRoomRequest = { text };
      if (project !== undefined) {
        body.project = project;
      }
      if (project && focusSession) {
        body.session_id = focusSession;
      }
      try {
        setActionError("");
        await (room.device ? sendToRoom(room.name, body, room.device) : sendToRoom(room.name, body));
        setTurnRunning(true);
      } catch (failure) {
        setActionError(errorMessage(failure));
      }
    },
    [room.name, project, focusSession, room.device]
  );

  /* REQ-ROOM-003: send to the room's current web session; a new topic asks
     the server to create a new one first (AC-ROOM-004, AC-ROOM-005). A new
     session starts only from the /new command, like Hermes and Telegram
     (owner 2026-11-11): "/new" alone arms it for the next message, and
     "/new <message>" sends that message in a fresh session. */
  function detectInvitee(text: string): { invitee: string; inProject: boolean } | null {
    if (team || !hasProjectProp || !project) {
      return null;
    }
    const projectObj = projectsById[project];
    const projectAgents = projectObj
      ? uniqueNames([projectObj.lead, ...(projectObj.members || [])])
      : [];
    const candidates = uniqueNames([
      ...roomRows
        .filter((row) => row.kind !== "team")
        .map((row) => row.name),
      ...projectAgents,
    ]).filter((name) => name !== room.name);
    const mentioned = mentionedMembers(text, candidates, (name) =>
      agentLabel(name, byName)
    );
    if (mentioned.length === 0) {
      return null;
    }
    const invitee = mentioned[0] as string;
    return { invitee, inProject: projectAgents.includes(invitee) };
  }

  /* 1B: each file uploads in its own request. A room without a web session or
     a new topic takes its session from the room endpoint on the first file;
     the rest go straight to that session. */
  async function uploadDraftItems(
    items: DraftAttachment[],
    context: DraftUploadContext
  ): Promise<void> {
    for (const item of items) {
      if (uploadClosedRef.current || offlineRef.current) {
        return;
      }
      const current = attachmentDraft
        .getItems()
        .find((entry) => entry.id === item.id);
      if (!current || current.status === "uploaded") {
        continue;
      }
      const controller = new AbortController();
      uploadControllersRef.current.set(item.id, controller);
      attachmentDraft.markUploading(item.id);
      try {
        if (context.roomUpload && !uploadSessionRef.current) {
          const response = await (room.device
            ? uploadRoomAttachments(
                room.name,
                [item.file],
                {
                  ...(context.newTopic ? { newTopic: true } : {}),
                  ...(context.project !== undefined
                    ? { project: context.project }
                    : {}),
                  signal: controller.signal,
                },
                room.device
              )
            : uploadRoomAttachments(
                room.name,
                [item.file],
                {
                  ...(context.newTopic ? { newTopic: true } : {}),
                  ...(context.project !== undefined
                    ? { project: context.project }
                    : {}),
                  signal: controller.signal,
                }
              ));
          if (!response.session_id) {
            throw new ApiError(
              0,
              "invalid_response",
              "The daemon did not return a session id.",
              []
            );
          }
          uploadSessionRef.current = response.session_id;
          const path = response.attachments[0]?.path || "";
          if (!path) {
            throw new ApiError(
              0,
              "invalid_response",
              "The daemon did not return the file path.",
              []
            );
          }
          attachmentDraft.markUploaded(item.id, path);
        } else {
          const target = context.roomUpload
            ? uploadSessionRef.current
            : context.sessionId;
          if (!target) {
            throw new ApiError(
              0,
              "invalid_response",
              "No session is available for the upload.",
              []
            );
          }
          const uploaded = await (room.device
            ? uploadAttachments(target, [item.file], { signal: controller.signal }, room.device)
            : uploadAttachments(target, [item.file], { signal: controller.signal }));
          const path = uploaded[0]?.path || "";
          if (!path) {
            throw new ApiError(
              0,
              "invalid_response",
              "The daemon did not return the file path.",
              []
            );
          }
          attachmentDraft.markUploaded(item.id, path);
        }
      } catch (failure) {
        /* Cancelling a chip removes it from the draft; its abort is not an
           upload failure. */
        const stillPresent = attachmentDraft
          .getItems()
          .some((entry) => entry.id === item.id);
        if (!controller.signal.aborted && stillPresent) {
          attachmentDraft.markFailed(item.id, uploadFailureReason(failure));
        }
      } finally {
        uploadControllersRef.current.delete(item.id);
      }
    }
  }

  function abortDraftUpload(id: string): void {
    const controller = uploadControllersRef.current.get(id);
    if (controller) {
      controller.abort();
      uploadControllersRef.current.delete(id);
    }
  }

  function removeDraftAttachment(id: string): void {
    abortDraftUpload(id);
    attachmentDraft.remove(id);
  }

  /* Retry uploads only; it never sends. A failed file that already has a
     session (from an earlier file or the room) goes to that session. */
  async function retryDraftUpload(id: string): Promise<void> {
    if (
      offline ||
      focusResolving ||
      focusUnavailable ||
      sendingRef.current ||
      uploading
    ) {
      return;
    }
    const item = attachmentDraft.getItems().find((entry) => entry.id === id);
    if (!item || item.status === "uploaded" || item.status === "uploading") {
      return;
    }
    let context = uploadContextRef.current;
    if (!context) {
      const startNew = newTopic || armedProject !== null;
      const projectId = hasProjectProp
        ? project
        : armedProject !== null
          ? armedProject
          : undefined;
      context = {
        roomUpload: !currentWebSessionId || startNew,
        sessionId: currentWebSessionId,
        newTopic: startNew,
        project: projectId,
      };
      uploadContextRef.current = context;
    }
    setUploading(true);
    try {
      await uploadDraftItems([item], context);
    } finally {
      setUploading(false);
    }
  }

  async function sendMessage() {
    if (offline || readOnlyReason || compacting) return;
    if (sendingRef.current || uploading) return;
    if (slash.open) {
      const selected = slash.matches[slash.index];
      if (selected) slash.pick(selected);
      inputRef.current?.focus();
      return;
    }
    let text = draft.trim();
    if (/^\/compact$/i.test(text)) {
      setDraft("");
      void compactNow();
      return;
    }
    const files = attachmentDraft.getItems();
    if ((!text && files.length === 0) || sendingRef.current) {
      return;
    }
    const discussCommand = team && /^\/discuss(?:\s|$)/i.test(text);
    if (discussCommand) {
      text = text.slice("/discuss".length).trim();
      if (!text && !files.length) {
        setDiscuss(true);
        setDraft("");
        return;
      }
    }
    let startNew = newTopic;
    const command = /^\/new(?:\s+([\s\S]*))?$/i.exec(text);
    if (command) {
      text = (command[1] || "").trim();
      startNew = true;
      if (!text && files.length === 0) {
        setNewTopic(true);
        setDraft("");
        return;
      }
    }
    /* Spec 94 REQ-PJ-035: a picked project starts a new topic there, and the
       chip's project rides on the send so the server targets that project's
       session. A plain send leaves the server to continue the newest topic,
       and a project-pinned room always targets its own project. */
    const armedId =
      !hasProjectProp && armedProject !== null ? armedProject : null;
    if (armedId !== null) {
      startNew = true;
    }
    const topic = startNew;
    const sendProject = hasProjectProp
      ? project
      : armedId !== null
        ? armedId
        : undefined;
    /* Spec 94 REQ-PJ-034: the panel's mentions ride before the text. */
    const outgoing =
      mentionChips.map((path) => "@" + path + " ").join("") + text;
    /* Spec 94 wave 2: a local 1:1 project chat that @mentions another agent
       asks to invite it first; remote projects keep mutations disabled. */
    const inviteHit = room.device ? null : detectInvitee(text);
    if (inviteHit) {
      // Freeze the visible topic when the dialog opens, excluding tools and reasoning.
      const source = currentWebSessionId;
      const messages: ContextMessage[] = [];
      if (!topic) {
        for (const node of nodes) {
          if (node.kind === "user" && node.sessionId === source) {
            messages.push({ role: "owner", text: node.item.text });
          } else if (node.kind === "turn" && node.sessionId === source) {
            for (const part of node.turn.segments) {
              if (part.kind === "text") messages.push({ role: "agent", text: part.text });
            }
          }
        }
      }
      const context = messages.length ? buildContextBlock(room.name, messages) : "";
      setInvite({ ...inviteHit, outgoing, context, source });
      return;
    }
    if ((focusResolving || focusUnavailable) && !topic) {
      return;
    }
    if (offlineRef.current) {
      return;
    }
    sendingRef.current = true;
    setSending(true);
    setCancelledUploadNotice("");
    setActionError("");
    setActionDetails([]);
    setCommandReply("");
    setCompact(null);
    let uploadedPaths: string[] = [];
    let roomSessionId = "";
    try {
      if (files.length > 0) {
        setUploading(true);
        /* 1B: upload each file in its own request. A room without a web
           session or a new topic gets its session from the room endpoint on
           the first file; the rest go straight to that session. When a project
           chat pins focusSession, require a verified session in segments; never
           fall back to an unverified URL id or the newest segment. */
        if (!topic && project && focusSession && !currentWebSessionId) {
          return;
        }
        const uploadRoom = topic || !currentWebSessionId;
        const uploadContext: DraftUploadContext = {
          roomUpload: uploadRoom,
          sessionId: currentWebSessionId,
          newTopic: topic,
          project: sendProject,
        };
        uploadContextRef.current = uploadContext;
        await uploadDraftItems(files, uploadContext);
        if (offlineRef.current || uploadClosedRef.current) {
          return;
        }
        const remaining = attachmentDraft.getItems();
        const remainingIds = new Set(remaining.map((item) => item.id));
        const cancelled = files.some((item) => !remainingIds.has(item.id));
        if (remaining.some((item) => item.status === "failed")) {
          /* Do not send: keep the text and every file. The failed chip offers
             Retry and Remove, and the note under the composer says it was not
             sent. */
          return;
        }
        if (cancelled || remaining.some((item) => item.status !== "uploaded")) {
          /* A cancelled file must stop the automatic send: never send the text
             without a file the owner picked until they press Send again. A
             file added during the upload waits for the same next Send. */
          if (cancelled) {
            setCancelledUploadNotice(CANCELLED_UPLOAD_NOTICE);
          }
          return;
        }
        uploadedPaths = remaining
          .filter((item) => item.status === "uploaded")
          .map((item) => item.path || "")
          .filter(Boolean);
        if (uploadRoom) {
          roomSessionId = uploadSessionRef.current;
        }
      }
      const sentFiles =
        files.length > 0 ? attachmentDraft.getItems() : files;
      setDraft("");
      pinToBottom(scrollRef, stickRef);
      const targetSession =
        roomSessionId ||
        (!topic && project && focusSession ? focusSession : currentWebSessionId);
      const afterSeq = targetSession
        ? maxEventSeq(eventsRef.current[targetSession])
        : 0;
      const sendReply = replyTarget;
      const messageText = outgoing || "(attachments)";
      const localPreviews = previewAttachments(sentFiles);
      const optimisticallyQueued = turnRunning;
      queuedSeqRef.current += 1;
      const queuedKey = "queued-" + Date.now() + "-" + queuedSeqRef.current;
      if (optimisticallyQueued) {
        setQueuedMessages((current) =>
          current.concat([
            {
              key: queuedKey,
              sessionId: targetSession,
              text: messageText,
              hasAttachments: sentFiles.length > 0,
              attachments: localPreviews,
              replyTo: sendReply,
              at: Date.now(),
              afterSeq,
              queued: true,
            },
          ])
        );
      }
      try {
        const body: SendRoomRequest = { text: messageText };
        if (uploadedPaths.length > 0) {
          body.attachments = uploadedPaths;
        }
        if (roomSessionId) {
          /* The room upload already opened the session (or its new topic). */
          body.session_id = roomSessionId;
        } else if (topic) {
          body.new_topic = true;
        } else if (project && focusSession) {
          body.session_id = focusSession;
        }
        if (sendProject !== undefined) {
          body.project = sendProject;
        }
        if (team && (discuss || discussCommand)) {
          body.discuss = true;
        }
        if (sendReply) {
          body.reply_to = sendReply.seq;
        }
        const result = await (room.device ? sendToRoom(room.name, body, room.device) : sendToRoom(room.name, body));
        /* API reply: a successful send clears the target; the stored message now
           carries its own reply_to. */
        setReplyTarget(null);
        setNewTopic(false);
        setDiscuss(false);
        setArmedProject(null);
        setMentionChips([]);
        attachmentDraft.clear();
        uploadSessionRef.current = "";
        uploadContextRef.current = null;
        if (result.command) {
          /* API-WF-021: a workflow chat command started a run, not a turn. */
          if (optimisticallyQueued) {
            setQueuedMessages((current) =>
              current.filter((item) => item.key !== queuedKey)
            );
          }
          setCommandReply(result.command.reply);
          return;
        }
        const resolvedSession = result.session_id || targetSession;
        const resolvedAfterSeq =
          resolvedSession && resolvedSession !== targetSession ? 0 : afterSeq;
        if (result.turn === "queued") {
          setQueuedMessages((current) => {
            const exists = current.some((item) => item.key === queuedKey);
            if (exists) {
              return current.map((item) =>
                item.key === queuedKey
                  ? {
                      ...item,
                      sessionId: resolvedSession,
                      afterSeq: resolvedAfterSeq,
                      queued: true,
                    }
                  : item
              );
            }
            return current.concat([
              {
                key: queuedKey,
                sessionId: resolvedSession,
                text: messageText,
                hasAttachments: sentFiles.length > 0,
                attachments: localPreviews,
                replyTo: sendReply,
                at: Date.now(),
                afterSeq: resolvedAfterSeq,
                queued: true,
              },
            ]);
          });
        } else if (optimisticallyQueued) {
          setQueuedMessages((current) =>
            current.map((item) =>
              item.key === queuedKey
                ? {
                    ...item,
                    sessionId: resolvedSession,
                    afterSeq: resolvedAfterSeq,
                    queued: false,
                  }
                : item
            )
          );
        }
        /* The sent session now has the most recent activity: move it to the end
           and bump its updated_at so the live stream follows the session that
           just received the message (API-ROOM-002, API-ROOM-003). */
        if (result.session_id) {
          if (project && topic) {
            window.location.hash = chatRouteHash(room.name, project, result.session_id);
          }
          const now = Date.now();
          setSegments((current) => {
            const exists = current.some(
              (segment) => segment.session_id === result.session_id
            );
            const next = exists
              ? current.map((segment) =>
                  segment.session_id === result.session_id
                    ? {
                        ...segment,
                        updated_at: now,
                        status: "running",
                        ...(sendProject !== undefined
                          ? { project: sendProject }
                          : {}),
                      }
                    : segment
                )
              : current.concat([
                  {
                    session_id: result.session_id,
                    channel: "web",
                    address: "owner",
                    created_at: now,
                    updated_at: now,
                    turn_count: 0,
                    status: "running",
                    project: sendProject !== undefined ? sendProject : "",
                  },
                ]);
            return next.slice().sort(byUpdatedAt);
          });
          await loadEvents([result.session_id]);
        }
        setTurnRunning(true);
        if (result.turn === "queued") {
          return;
        }
        setLiveTool("");
        setLiveText("");
        setLiveThinking(false);
        setLiveSpeaker("");
        setLiveQueue([]);
        setLiveCancelled(false);
        if (result.turn_id) {
          startedRef.current = true;
          setLiveTurnId(result.turn_id);
          setLiveStartedAt(Date.now());
        }
      } catch (failure) {
        if (optimisticallyQueued) {
          setQueuedMessages((current) =>
            current.filter((item) => item.key !== queuedKey)
          );
        }
        setDraft((current) => current || (discussCommand ? draft : text));
        setActionError(errorMessage(failure));
        setActionDetails(failure instanceof ApiError ? failure.details : []);
      }
    } finally {
      setUploading(false);
      setSending(false);
      sendingRef.current = false;
    }
  }

  const placeholder = team
    ? discuss ? "What should the team discuss?" : "Message the team or @mention…"
    : "Message " + displayLabel(room) + "…";
  const attachDisabled =
    sending || uploading || offline || focusResolving || focusUnavailable;
  const draftItems = attachmentDraft.items;
  const uploadFailed = draftItems.some((item) => item.status === "failed");
  const allUploaded =
    draftItems.length > 0 &&
    draftItems.every((item) => item.status === "uploaded");
  const uploadHint = cancelledUploadNotice
    ? cancelledUploadNotice
    : uploadFailed
      ? "Not sent yet. Retry or remove the failed file, then press Send. Your text is kept."
      : allUploaded && !sending && !uploading
        ? uploadedFilesMessage(draftItems.length)
        : "";
  const activity = liveTool ? activityPhrase(liveTool) : "thinking";

  const teamFaces = team
    ? [room.lead, ...(room.members || [])]
        .filter(Boolean)
        .map((name) => faces[name] || { name })
    : [];
  const agentCount = mentionNames.length === 1 ? "1 agent" : mentionNames.length + " agents";
  const teamSubtitle = [
    room.lead ? "Lead: " + agentLabel(room.lead, byName) : "",
    narrow && showProjectName && room.lead ? "" : agentCount,
  ].filter(Boolean).join(" · ");

  /* Group rooms: load the agent sessions behind replies in loaded history. */
  const childIds = useMemo(() => {
    const ids = new Set<string>();
    for (const list of Object.values(events)) {
      for (const event of list) {
        if (event.kind !== "assistant/message") {
          continue;
        }
        const payload = (event.payload || {}) as Record<string, unknown>;
        if (payload.source === "agent" && typeof payload.child_session_id === "string" && payload.child_session_id) {
          ids.add(payload.child_session_id);
        }
      }
    }
    return Array.from(ids);
  }, [events]);
  useEffect(() => {
    if (offline) {
      return undefined;
    }
    const missing = childIds.filter((id) => !childEvents[id]);
    if (missing.length === 0) {
      return undefined;
    }
    let live = true;
    void Promise.all(
      missing.map((id) =>
        (room.device
          ? listEvents(id, 0, { view: "chat" }, room.device)
          : listEvents(id, 0, { view: "chat" }))
          .then((page) => [id, page && Array.isArray(page.events) ? page.events : []] as const)
          .catch(() => [id, [] as SessionEvent[]] as const)
      )
    ).then((pairs) => {
      if (!live) {
        return;
      }
      setChildEvents((current) => {
        const next = { ...current };
        for (const [id, list] of pairs) {
          if (!next[id] || next[id].length < list.length) {
            next[id] = list;
          }
        }
        return next;
      });
    });
    return () => {
      live = false;
    };
  }, [childIds, childEvents, room.device, offline]);

  /* Spec 47 team work: what each agent can do, for the handoff rows. */
  const canByName = useMemo(() => {
    const out: Record<string, string[]> = {};
    for (const row of roomRows) {
      if (row.can && row.can.length > 0) {
        out[row.name] = row.can;
      }
    }
    return out;
  }, [roomRows]);

  /* REQ-RDS-051: the newest running turn with an open discussion. */
  const openDiscussion = useMemo(() => {
    if (!team) {
      return null;
    }
    for (let index = nodes.length - 1; index >= 0; index -= 1) {
      const node = nodes[index];
      if (node && node.kind === "turn" && node.turn.discussion) {
        const log = node.turn.discussion;
        return node.turn.running && discussionStatus(log).open ? { log, sessionId: node.sessionId } : null;
      }
    }
    return null;
  }, [nodes, team]);

  async function stopRoomDiscussion(sessionId: string, mode: "stop" | "direct") {
    if (offline) {
      return;
    }
    if (openDiscussion) {
      setStoppingId(openDiscussion.log.id);
    }
    try {
      await (room.device
        ? stopDiscussion(sessionId, mode, room.device)
        : stopDiscussion(sessionId, mode));
    } catch (error) {
      setActionError(errorMessage(error));
    }
  }

  function compactNow() {
    if (offline || compacting) return;
    const session = currentWebSessionId;
    setActionError("");
    setCommandReply("");
    inputRef.current?.focus();
    if (!session || turnRunning || sending) {
      setCompact({
        session, phase: "error",
        message: !session ? "Nothing to compact yet." : "Wait for the current reply to finish before compacting.",
      });
      return;
    }
    setCompact(null);
    void (room.device ? startCompaction(session, room.device) : startCompaction(session));
  }

  function chatRouteHash(
    targetAgent: string,
    nextProject?: string,
    nextSession?: string
  ): string {
    if (room.device) {
      const q = new URLSearchParams();
      if (nextProject) q.set("project", nextProject);
      if (nextSession) q.set("session", nextSession);
      const qs = q.toString();
      return (
        "#/chats/" +
        encodeURIComponent(room.device + "~" + targetAgent) +
        (qs ? "?" + qs : "")
      );
    }
    if (nextProject) {
      return (
        "#/projects/" +
        encodeURIComponent(nextProject) +
        "/chats/" +
        encodeURIComponent(targetAgent) +
        (nextSession ? "?session=" + encodeURIComponent(nextSession) : "")
      );
    }
    return "#/chats/" + encodeURIComponent(targetAgent);
  }

  /* Spec 94 REQ-PJ-035: arm the next message for another project ("" = the
     Desk). A pinned project chat has nothing to arm: open that project. */
  function pickProject(entry: Project) {
    const { id } = entry;
    const current = hasProjectProp ? project || "" : currentSegmentProject;
    if (hasProjectProp) {
      if (id !== current) {
        window.location.hash = chatRouteHash(room.name, id);
      }
      return;
    }
    if (id === current) {
      setArmedProject(null);
      return;
    }
    setProjects((items) => [entry, ...items.filter((item) => item.id !== id)]);
    setArmedProject(id);
    // Wait for the picker to restore focus to its trigger on close.
    requestAnimationFrame(() => inputRef.current?.focus());
  }

  /* Spec 94 REQ-PJ-034: a file mentioned in the panel becomes a chip that is
     prepended to the next message. */
  const addMention = useCallback((path: string) => {
    const clean = String(path || "").replace(/^\/+/, "");
    if (!clean) {
      return;
    }
    setMentionChips((current) =>
      current.includes(clean) ? current : current.concat([clean])
    );
  }, []);

  function openMentions(retainedDraft: string) {
    const input = inputRef.current;
    if (!input) return;
    input.focus();
    if (retainedDraft) {
      const start = input.selectionStart;
      setMentionToken(mentionTokenIn(retainedDraft, start) || { start, end: start, query: "" });
    } else {
      // Let the next keystrokes filter the roster, just like typing @.
      setDraft("@");
      setMentionToken({ start: 0, end: 1, query: "" });
    }
    setMentionDismissed(false);
    setMentionIndex(0);
    slash.reset();
  }

  function insertMention(name: string) {
    if (!name || !mentionToken) return;
    const { start, end } = mentionToken;
    const before = draft.slice(0, start);
    const after = draft.slice(end);
    const prefix = start === end && before && !/\s$/.test(before) ? " " : "";
    const next = before + prefix + "@" + name + " ";
    setDraft(next + after);
    setMentionToken(null);
    setMentionDismissed(true);
    setMentionIndex(0);
    inputRef.current?.focus();
    requestAnimationFrame(() => inputRef.current?.setSelectionRange(next.length, next.length));
  }

  /* Switching chats is navigation. Mentions keep the current chat. */
  function pickChat(pick: ChatTarget) {
    setChatWithOpen(false);
    const pid = hasProjectProp ? project || "" : displayProject;
    window.location.hash = chatRouteHash(pick.name, pid || undefined);
  }

  async function handleInvited(roomName: string) {
    if (room.device || !invite || !project || !roomName) return;
    const body: SendRoomRequest = {
      project,
      new_topic: true,
      text: [invite.context, invite.outgoing].filter(Boolean).join("\n\n"),
    };
    if (attachmentDraft.items.length) {
      const uploaded = await uploadAttachments(
        invite.source,
        attachmentDraft.items.map((item) => item.file)
      );
      body.attachments = uploaded.map((item) => item.path);
    }
    const result = await (room.device ? sendToRoom(roomName, body, room.device) : sendToRoom(roomName, body));
    setDraft("");
    setMentionChips([]);
    attachmentDraft.clear();
    window.location.hash =
      "#/projects/" + encodeURIComponent(project) + "/chats/" +
      encodeURIComponent(roomName) + "?session=" + encodeURIComponent(result.session_id);
  }

  /* Spec 94 wave 2: retry only the failed agent's last step. */
  async function retryMember(agent: string, sessionId: string) {
    if (!agent) {
      return;
    }
    const body: SendRoomRequest = {
      text: "@" + agent + " Retry your last step.",
      ...(project ? { session_id: sessionId } : {}),
    };
    const sendProject = hasProjectProp
      ? project
      : armedProject !== null
        ? armedProject
        : undefined;
    if (sendProject !== undefined) {
      body.project = sendProject;
    }
    try {
      setActionError("");
      await (room.device ? sendToRoom(room.name, body, room.device) : sendToRoom(room.name, body));
      setTurnRunning(true);
      setLiveSpeaker("");
      setLiveQueue([]);
      setLiveCancelled(false);
      setLiveTool("");
      setLiveText("");
      setLiveThinking(false);
    } catch (failure) {
      setActionError(errorMessage(failure));
    }
  }

  function composerKeyDown(event: ReactKeyboardEvent<HTMLTextAreaElement>) {
    if (event.nativeEvent.isComposing) return;
    if (mentionOpen) {
      if (event.key === "ArrowDown") {
        event.preventDefault();
        setMentionIndex((current) => (current + 1) % flatMentionOptions.length);
        return;
      }
      if (event.key === "ArrowUp") {
        event.preventDefault();
        setMentionIndex(
          (current) =>
            (current - 1 + flatMentionOptions.length) %
            flatMentionOptions.length
        );
        return;
      }
      if (event.key === "Enter" || (team && event.key === "Tab" && !event.shiftKey)) {
        event.preventDefault();
        const pick = flatMentionOptions[mentionActive];
        if (pick) {
          insertMention(pick.name);
        }
        return;
      }
      if (event.key === "Escape") {
        event.preventDefault();
        if (team && draft === "@") setDraft("");
        setMentionDismissed(true);
        setMentionToken(null);
        return;
      }
    }
    if (slash.onKeyDown(event)) {
      return;
    }
    if (event.key === "Escape" && tasksOpen) {
      event.preventDefault();
      setTasksOpen(false);
      return;
    }
    if (event.key === "Escape" && replyTarget) {
      event.preventDefault();
      setReplyTarget(null);
      return;
    }
    /* Composer redesign: esc stops the running turn, like the Stop button. */
    if (event.key === "Escape" && canStop) {
      event.preventDefault();
      void stopTurn();
      return;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      void sendMessage();
    }
  }

  /* A one-agent room can stop its running turn from the composer. */
  const canStop = !offline && !team && turnRunning && Boolean(currentWebSessionId);
  async function stopTurn() {
    if (offline || !currentWebSessionId || cancelling) {
      return;
    }
    setCancelling(true);
    try {
      await (room.device
        ? cancelTurn(currentWebSessionId, room.device)
        : cancelTurn(currentWebSessionId));
      setLiveCancelled(true);
      setLiveQueue([]);
      setLiveSpeaker("");
    } catch (failure: unknown) {
      setActionError(errorMessage(failure));
    } finally {
      setCancelling(false);
    }
  }

  /* The live row's clock starts with the running turn, even when the page
     opened mid-turn. */
  const liveSince = nodes.reduce(
    (at, node) => (node.kind === "turn" && node.turn.running ? Number(node.turn.startedAt) || at : at),
    0
  );

  /* Perf: an older segment's rows skip rendering and layout while off screen
     (`is-old`), and only a row that arrived after the initial load animates in
     (`msg-enter`). */
  function rowClass(key: string, sessionId: string): string {
    const enter = heldKeysRef.current.has(key) ? "" : "msg-enter";
    const old = sessionId !== activeSessionId ? "is-old" : "";
    return [enter, old].filter(Boolean).join(" ");
  }

  function groupStatesFor(sessionId: string, turn: ChatTurn) {
    const list = events[sessionId] || EMPTY_EVENTS;
    const turnEvents = turn.id
      ? list.filter((event) => !event.turn_id || event.turn_id === turn.id)
      : list;
    const live: GroupLive =
      sessionId === activeSessionId && turn.running
        ? {
            speaker: liveSpeaker,
            queue: liveQueue,
            running: turnRunning,
            cancelled: liveCancelled,
            needsYou,
          }
        : {};
    return groupStates(mentionNames, turnEvents, live);
  }

  function renderNode(node: TimelineNode) {
    switch (node.kind) {
      case "divider":
        return (
          <div
            className={"room-divider" + (node.topic ? " room-divider-light" : "")}
            key={node.key}
            data-session={node.sessionId}
          >
            <span className="room-divider-line" aria-hidden="true" />
            <span className="room-divider-text">
              {node.topic ? (
                node.project ? (
                  <span className="room-divider-topic">
                    <span className="room-divider-newtopic">New topic in</span>
                    <span className="room-divider-project">
                      <ProjectIcon
                        icon={projectsById[node.project]?.icon}
                        color={projectsById[node.project]?.color}
                        size={16}
                      />
                      {projectLabel(node.project)}
                    </span>
                  </span>
                ) : (
                  "New topic"
                )
              ) : (
                <>
                  {"via " +
                    channelName(node.channel) +
                    (node.date ? " · " + node.date : "")}
                  {node.project && !project ? (
                    <span className="room-divider-project">
                      <ProjectIcon
                        icon={projectsById[node.project]?.icon}
                        color={projectsById[node.project]?.color}
                        size={16}
                      />
                      {projectLabel(node.project)}
                    </span>
                  ) : null}
                </>
              )}
            </span>
            <span className="room-divider-line" aria-hidden="true" />
          </div>
        );
      case "day":
        return (
          <div className="room-day" key={node.key}>
            <span className="room-day-text">{node.dayLabel}</span>
          </div>
        );
      case "summary":
        return (
          <div
            className={"room-summary" + (node.sessionId !== activeSessionId ? " is-old" : "")}
            key={node.key}
          >
            <BookIcon />
            <span className="room-summary-text">
              {displayLabel(room) + " summarized earlier messages · full log in "}
            </span>
            <a
              className="room-summary-link"
              href={"#/sessions/" + encodeURIComponent(node.sessionId)}
            >
              History
            </a>
          </div>
        );
      case "learned":
        return (
          <LearnedLine key={node.key} text={node.learnedText} />
        );
      case "user":
        return (
          <div className={rowClass(node.key, node.sessionId)} key={node.key}>
            <UserBubble
              text={node.item.text}
              renderText={mentions?.format}
              continue={node.item.continue === true}
              attachments={
                room.device
                  ? storedAttachments(node.sessionId, node.item.attachments, room.device)
                  : storedAttachments(node.sessionId, node.item.attachments)
              }
              replyTo={node.item.replyTo || null}
              at={node.at}
            />
          </div>
        );
      case "job":
        return (
          <div className={rowClass(node.key, node.sessionId)} key={node.key}>
            <JobNoticeLine job={node.job} chatId={node.sessionId} lanaAgent={displayLabel(room)} />
          </div>
        );
      case "turn":
        return (
          <div className={rowClass(node.key, node.sessionId)} key={node.key}>
            {team ? (
              room.mode === "lead" || node.turn.discussion ? (
                <RoomGroup
                  turn={node.turn}
                  room={room}
                  faces={faces}
                  sessionId={node.sessionId}
                  onDirect={() => void stopRoomDiscussion(node.sessionId, "direct")}
                  onMemory={() => setSettingsTab("memory")}
                  can={canByName}
                  childEvents={childEvents}
                  liveChild={node.sessionId === activeSessionId && node.turn.running ? liveChild : ""}
                />
              ) : (
                <GroupTurn
                  turn={node.turn}
                  room={room}
                  faces={faces}
                  members={mentionNames}
                  mentions={mentions}
                  states={groupStatesFor(node.sessionId, node.turn)}
                  sessionId={node.sessionId}
                  childEvents={childEvents}
                  liveChild={
                    node.sessionId === activeSessionId && node.turn.running
                      ? liveChild
                      : ""
                  }
                  liveSpeaker={
                    node.sessionId === activeSessionId && node.turn.running
                      ? liveSpeaker
                      : ""
                  }
                  liveActivity={activity}
                  running={Boolean(
                    node.sessionId === activeSessionId && node.turn.running
                  )}
                  stopping={cancelling}
                  onStop={() => void stopTurn()}
                  onRetry={readOnlyReason ? undefined : (agent) => void retryMember(agent, node.sessionId)}
                  onSendFile={
                    !room.device && displayProject
                      ? (file, fromAgent) =>
                          setSendFile({ file, fromAgent })
                      : undefined
                  }
                />
              )
            ) : (
              <>
                <TurnBlock
                  turn={node.turn}
                  agent={room.name}
                  agentLabel={displayLabel(room)}
                  agentColor={room.color}
                  sessionId={node.sessionId}
                  onReply={setReplyTarget}
                  roomAgent
                  liveActivity={node.sessionId === activeSessionId && node.turn.running ? activity : ""}
                  liveTool={node.sessionId === activeSessionId && node.turn.running ? liveTool : ""}
                  waitingForInput={Boolean(activeQuestion)}
                  streamingText={
                    node.sessionId === activeSessionId && node.turn.running ? liveText : ""
                  }
                  thinking={
                    node.sessionId === activeSessionId && node.turn.running && liveThinking
                  }
                />
                {!room.device && displayProject && node.turn.sentFiles.length > 0 ? (
                  <ProjectFileActions
                    files={node.turn.sentFiles}
                    fromAgent={room.name}
                    onSend={(file, fromAgent) => setSendFile({ file, fromAgent })}
                  />
                ) : null}
              </>
            )}
          </div>
        );
      case "footer": {
        const content = sessionFooter?.(node.sessionId);
        if (!content) {
          return null;
        }
        return (
          <div
            className={rowClass(node.key, node.sessionId)}
            key={node.key}
            data-session-footer={node.sessionId}
          >
            {content}
          </div>
        );
      }
      default:
        return null;
    }
  }

  return (
    <SessionDeviceContext.Provider value={room.device}>
    <div className={variant === "dock" ? "room-view is-dock" : "room-view"} {...fileDrop.handlers}>
      <AttachmentDropOverlay active={fileDrop.active} />
      {variant === "dock" ? null : (
      <header className={"room-head" + (team ? " is-team" : "")}>
        <a className="ibtn ibtn-sm room-back" href="#/chats" aria-label="All chats">
          <Ic name="chevron-left" size={18} />
        </a>
        {team ? (
          <TeamAvatar
            className="room-head-avatar"
            size={narrow ? 32 : 36}
            items={teamFaces.map((face) => ({
              name: face.name,
              color: gr8rColor(face.color),
            }))}
          />
        ) : (
          <AgentAvatar
            className="room-head-avatar"
            name={room.name}
            color={gr8rColor(room.color)}
            size="lg"
            presence={Boolean(room.presence)}
          />
        )}
        <div className="room-head-main">
          <div className="room-head-title">
            <span className="room-head-name">{displayLabel(room)}</span>
            {room.device && liveRemoteName ? <LaptopChip name={liveRemoteName} /> : null}
            {team ? (
              <GroupHeaderBadge info={headerInfo} />
            ) : room.title ? (
              <Badge>{room.title}</Badge>
            ) : null}
          </div>
          <div className="room-head-sub">
            {team ? (
              <span className="room-head-facts">{teamSubtitle}</span>
            ) : (
              <PresenceLabel presence={room.presence} />
            )}
            {showProjectName ? (
              <button
                type="button"
                className="room-head-project"
                title={projectTip}
                {...projectTrigger}
              >
                <Ic name="folder" size={14} />
                <span>Project</span>
                <span className="room-head-project-name">{projectLabel(displayProject)}</span>
              </button>
            ) : null}
          </div>
          {team && activeMembers.length > 0 ? (
            <GroupRoster
              members={activeMembers}
              states={rosterStates}
              faces={faces}
              labelOf={(name) => agentLabel(name, byName)}
            />
          ) : null}
        </div>
        <div className="room-head-actions">
          <span className="cx-tasks-slot cga-head-slot" ref={setAgentSlot} />
          {project ? (
            <IconButton
              icon="panel-right"
              className="room-head-project-btn"
              label={projectTip}
              tip={projectTip}
              disabled={Boolean(room.device && offline)}
              on={!offline && panelOpen}
              onClick={() => {
                if (!offline) setPanelOpen(true);
              }}
            />
          ) : null}
          <IconButton
            ref={roomMenuRef}
            icon="ellipsis"
            label="Chat actions"
            aria-haspopup="menu"
            aria-expanded={menuOpen || chatWithOpen}
            onClick={() => setMenuOpen((value) => !value)}
          />
          {/* Spec 85 REQ-ARC-009: View profile (agents) or Members (teams),
              then Clear and Archive/Unarchive (lana disabled). */}
          <Menu
            anchorRef={roomMenuRef}
            open={menuOpen}
            onClose={() => setMenuOpen(false)}
            className="room-head-menu"
          >
            {room.device ? (
              team ? (
                <MenuItem
                  icon="users"
                  disabled
                  onClick={() => undefined}
                >
                  {"Team on " + (liveRemoteName || "remote device") + " (read-only)"}
                </MenuItem>
              ) : (
                <MenuItem
                  icon="user-round"
                  disabled={offline}
                  onClick={() => {
                    if (offline) return;
                    setMenuOpen(false);
                    setRemoteProfileOpen(true);
                  }}
                >
                  View profile
                </MenuItem>
              )
            ) : team ? (
              <MenuItem
                icon="users"
                onClick={() => {
                  setMenuOpen(false);
                  setSettingsTab("members");
                }}
              >
                Members
              </MenuItem>
            ) : (
              <MenuItem
                icon="user-round"
                onClick={() => {
                  setMenuOpen(false);
                  window.location.hash = "#/agents/" + encodeURIComponent(room.name);
                }}
              >
                View profile
              </MenuItem>
            )}
            {room.device ? (
              <MenuItem
                icon="folder"
                aria-haspopup="dialog"
                disabled={offline}
                onClick={() => {
                  if (offline) return;
                  setMenuOpen(false);
                  setPanelOpen(true);
                }}
              >
                Choose a project…
              </MenuItem>
            ) : activeProjectForDialogs ? (
              <>
                <MenuItem icon="messages-square" onClick={() => {
                  setMenuOpen(false);
                  setChatWithOpen(true);
                }}>
                  Switch chat…
                </MenuItem>
                <MenuSeparator />
                <MenuItem icon="folder" onClick={() => {
                  setMenuOpen(false);
                  window.location.hash = "#/projects/" + encodeURIComponent(activeProjectForDialogs.id);
                }}>
                  Open project
                </MenuItem>
                {!team ? (
                  <>
                    <MenuItem icon="plus" onClick={() => {
                      setMenuOpen(false);
                      setProjectPickerOpen(true);
                    }}>
                      New chat in another project…
                    </MenuItem>
                    <MenuItem icon="arrow-right-left" onClick={() => {
                      setMenuOpen(false);
                      setContinueOpen(true);
                    }}>
                      Continue in another project…
                    </MenuItem>
                  </>
                ) : null}
              </>
            ) : (
              <MenuItem
                icon="folder"
                aria-haspopup="dialog"
                onClick={() => {
                  setMenuOpen(false);
                  setPanelOpen(true);
                }}
              >
                Choose a project…
              </MenuItem>
            )}
            {onClear || onArchive ? <MenuSeparator /> : null}
            {onClear ? (
              <MenuItem
                icon="eraser"
                onClick={() => {
                  setMenuOpen(false);
                  onClear();
                }}
              >
                <span className="menu-2l">
                  <span className="menu-2l-title">Clear chat…</span>
                  <span className="menu-2l-sub">Remove every message in this chat</span>
                </span>
              </MenuItem>
            ) : null}
            {onArchive ? (
              <MenuItem
                icon={archived ? "archive-restore" : "archive"}
                disabled={lana}
                onClick={() => {
                  if (lana) {
                    return;
                  }
                  setMenuOpen(false);
                  onArchive(!archived);
                }}
              >
                <span className="menu-2l">
                  <span className="menu-2l-title">
                    {archived ? "Unarchive chat" : "Archive chat"}
                  </span>
                  {lana ? (
                    <span className="menu-2l-sub">Main agent, always in Chats</span>
                  ) : null}
                </span>
              </MenuItem>
            ) : null}
          </Menu>
          {chatWithOpen && activeProjectForDialogs ? (
            <ChatWithMenu
              project={activeProjectForDialogs}
              current={room.name}
              open
              align="end"
              onClose={() => setChatWithOpen(false)}
              anchorRef={roomMenuRef}
              onPick={pickChat}
              onNewGroup={() => setNewGroupOpen(true)}
              onAddAgent={() => {
                window.location.hash = "#/projects/" +
                  encodeURIComponent(activeProjectForDialogs.id) + "/agents?add=1";
              }}
            />
          ) : null}
        </div>
      </header>
      )}
      {settingsTab && team && !room.device ? (
        <RoomSettings
          room={room}
          rows={roomRows.filter((row) => !row.device)}
          initialTab={settingsTab}
          onClose={() => setSettingsTab(null)}
        />
      ) : null}
      {!offline && remoteProfileOpen && room.device && !team ? (
        <RemoteAgentProfileModal
          key={`${room.name}\0${room.device}`}
          room={room}
          onClose={() => setRemoteProfileOpen(false)}
        />
      ) : null}
      {openDiscussion ? (
        <DiscussionBar
          log={openDiscussion.log}
          faces={faces}
          stopping={stoppingId === openDiscussion.log.id}
          onStop={() => void stopRoomDiscussion(openDiscussion.sessionId, "stop")}
        />
      ) : null}

      {/* Spec 85 REQ-ARC-008: an archived room keeps its banner over the
          timeline with a one-tap way back into Chats. */}
      {archived ? (
        <div className="room-archived" role="status">
          <Ic name="archive" size={16} />
          <span className="room-archived-text">
            Archived — hidden from Chats. Messages here keep it archived.
          </span>
          {onArchive ? (
            <Button size="sm" variant="secondary" icon="archive-restore" onClick={() => onArchive(false)}>
              Unarchive
            </Button>
          ) : null}
        </div>
      ) : null}

      {loadError ? (
        <div className="alert danger room-notices" role="alert">
          <Ic name="triangle-alert" size={15} />
          <div>{loadError}</div>
        </div>
      ) : null}
      {streamState === "reconnecting" ? (
        <div className="alert warn room-notices" role="status">
          <Ic name="wifi-off" size={15} />
          <div>The live stream is reconnecting.</div>
        </div>
      ) : null}

      <div className="room-timeline-scroll" ref={scrollRef} onScroll={onScroll}>
        {!loading && !focusResolving && nodes.length === 0 && visibleQueued.length === 0 ? (
          clearedAt > 0 ? (
            <RoomCleared room={room} team={team} teamFaces={teamFaces} />
          ) : (
            <RoomEmpty room={room} team={team} teamFaces={teamFaces} />
          )
        ) : (
          <div className="room-timeline">
            {loading && segments.length === 0 ? <SkeletonHint /> : null}
            {nodes.map(renderNode)}
            {loadingOlder ? (
              <p className="room-older muted">Loading earlier messages…</p>
            ) : null}
            {/* An agent room shows its working state in the turn's foot; this
                row is for group rooms, and for an agent room only until the
                running turn appears. */}
            {turnRunning &&
            !(team && (liveChild || (room.mode !== "lead" && liveSpeaker))) &&
            (team || !liveSince) ? (
              <div className={"room-live" + (team ? "" : " room-live-agent")} role="status">
                {team ? null : (
                  <AgentAvatar
                    name={room.name}
                    color={gr8rColor(room.color)}
                    size="md"
                    aria-hidden="true"
                    mood={turnMood(
                      { running: true },
                      {
                        waitingForInput: Boolean(activeQuestion),
                        thinking: liveThinking,
                        streaming: Boolean(liveText),
                        tool: Boolean(liveTool),
                      }
                    )}
                  />
                )}
                <TypingDots />
                <span className="room-live-text">
                  {(liveSpeaker ? agentLabel(liveSpeaker, byName) : displayLabel(room)) + " is " + activity + "…"}
                </span>
              </div>
            ) : null}
            {visibleQueued.length > 0 ? (
              <div className="room-queue-list" aria-label="Queued messages">
                {visibleQueued.map((item) => {
                  const queuedOnly = visibleQueued.filter((entry) => entry.queued);
                  const pos = queuedOnly.indexOf(item) + 1;
                  const queuedLabel = item.queued
                    ? (queuedOnly.length > 1
                        ? "Queued " + pos + "/" + queuedOnly.length
                        : "Queued") +
                      (activeApproval
                        ? " · answer the permission card first"
                        : " · waiting for " + displayLabel(room))
                    : "";
                  return (
                    <UserBubble
                      key={item.key}
                      text={item.text}
                      renderText={mentions?.format}
                      attachments={item.attachments}
                      replyTo={item.replyTo}
                      queued={item.queued}
                      queuedLabel={queuedLabel}
                    />
                  );
                })}
              </div>
            ) : null}
          </div>
        )}
      </div>

      {compactStatus ? (
        <div
          className={"room-compact is-" + compactStatus.phase}
          role={compactStatus.phase === "error" ? "alert" : "status"}
        >
          <Ic name={compacting ? "minimize-2" : compactStatus.phase === "done" ? "check" : "triangle-alert"} size={15} />
          <span>{compactStatus.message}</span>
          {!compacting ? (
            <IconButton label="Dismiss compact status" onClick={() => setCompact(null)}>
              <Ic name="x" size={13} />
            </IconButton>
          ) : null}
        </div>
      ) : null}
      <div className="room-composer">
        {commandReply ? (
          <div className="alert info" role="status">
            <Ic name="workflow" size={15} />
            <div>{commandReply}</div>
          </div>
        ) : null}
        {actionError ? (
          <div className="alert danger" role="alert">
            <Ic name="triangle-alert" size={15} />
            <div>
              {actionError}
              <ErrorDetails details={actionDetails} />
            </div>
          </div>
        ) : null}
        <div className="room-slot">
          {activeApproval ? (
            <ApprovalCard
              key={activeApproval.request_id}
              approval={activeApproval}
              busy={Boolean(activeApproval.deciding)}
              onAnswer={handleApprovalAnswer}
              onExpire={handleApprovalExpire}
              onDismiss={handleApprovalDismiss}
              onSendMessage={handleApprovalSendMessage}
            />
          ) : null}
          {activeQuestion ? (
            <QuestionCard
              key={"question-" + activeQuestion.request_id}
              question={activeQuestion}
              responder="web"
              readOnly={false}
              busy={questionBusy}
              onSubmit={handleQuestionSubmit}
              onSkipAll={handleQuestionSkipAll}
              onExpire={handleQuestionExpire}
            />
          ) : null}
          {secrets.request ? (
            <SecretRequestCard
              key={"secret-" + secrets.request.request_id}
              request={secrets.request}
              agentLabel={displayLabel(room)}
              remoteDeviceName={room.device ? (room.deviceName || "the other laptop") : undefined}
              onSave={secrets.save}
              onCancel={secrets.cancel}
              onExpire={secrets.expire}
              onDismiss={secrets.dismiss}
            />
          ) : null}
        </div>

        {offline ? (
          <p className="alert warn room-offline-notice" role="status">
            {(liveRemoteName || "Remote device") + " is offline"}
          </p>
        ) : null}
        {!offline && focusUnavailable ? (
          <div className="alert warn room-focus-unavailable" role="status">
            <Ic name="triangle-alert" size={15} />
            <div>
              {olderError
                ? "Could not load this topic: " + olderError
                : "This topic is no longer available in this project."}
            </div>
            {olderError ? (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  setOlderError("");
                  setAutoPageStopped(false);
                  void loadOlder();
                }}
              >
                Retry
              </Button>
            ) : null}
          </div>
        ) : null}
        {readOnlyReason ? (
          <p className="alert info" role="status">{readOnlyReason}</p>
        ) : (
        <div className={"cx is-compact" + (turnRunning ? " is-live" : "") + (variant === "dock" ? " is-dock" : "") + (offline ? " is-disabled" : "")}>
        {!team ? (
          <ComposerTray
            sessionId={currentWebSessionId || ""}
            refreshKey={jobRefresh}
            open={tasksOpen}
            onOpenChange={setTasksOpen}
            taskSlot={taskSlot}
            agentSlot={agentSlot}
            agentName={displayLabel(room)}
            offline={offline}
          />
        ) : null}
        <div
          className="cx-shell"
          ref={shellRef}
          onClick={(event) => {
            if (event.target instanceof Element && event.target.matches(".cx-shell, .cx-field")) {
              inputRef.current?.focus();
            }
          }}
        >
          <SlashMenu state={slash} compact />
        <div className="cbox cx-field">
          {armedProject || (team && discuss) ? (
            <div className="cx-context">
              {armedProject ? (
                <span className="pj-chip-wrap">
                  <span
                    className="pj-chip is-armed"
                    title={projectLabel(armedProject)}
                  >
                    <button type="button" className="pj-chip-open" {...projectTrigger}>
                      <ProjectIcon
                        icon={projectsById[armedProject]?.icon}
                        color={projectsById[armedProject]?.color}
                        size={16}
                      />
                      <span className="pj-chip-name">{projectLabel(armedProject)}</span>
                    </button>
                    <button
                      type="button"
                      className="pj-chip-x"
                      aria-label="Cancel project"
                      title="Cancel project"
                      onClick={() => setArmedProject(null)}
                    >
                      <Ic name="x" size={11} />
                    </button>
                  </span>
                </span>
              ) : null}
              {team && discuss ? (
                <button
                  type="button"
                  className="gc-discussion-mode"
                  aria-label="Cancel discussion mode"
                  disabled={sending}
                  onClick={() => {
                    setDiscuss(false);
                    inputRef.current?.focus();
                  }}
                >
                  /discuss <Ic name="x" size={12} />
                </button>
              ) : null}
            </div>
          ) : null}
          {replyTarget ? (
            <ReplyChip target={replyTarget} onCancel={() => setReplyTarget(null)} />
          ) : null}
          <AttachmentChips
            items={attachmentDraft.items}
            onRemove={removeDraftAttachment}
            onCancel={removeDraftAttachment}
            onRetry={(id) => void retryDraftUpload(id)}
          />
          {attachmentDraft.notice ? (
            <p className="room-composer-status" role="status">
              {attachmentDraft.notice}
            </p>
          ) : null}
          {newTopic ? (
            <NewSessionBanner name={team ? "The team" : displayLabel(room)} onCancel={() => setNewTopic(false)} />
          ) : null}
          {/* Spec 94 wave 2: the "@" mention popover, portalled on body. */}
          <Popover
            anchorRef={team ? shellRef : inputRef}
            width={team ? "min(390px, calc(100vw - 32px))" : undefined}
            keepAnchorFocus
            open={mentionOpen}
            onClose={() => {
              setMentionDismissed(true);
              setMentionToken(null);
            }}
            align="start"
            role="presentation"
            className="gc-mention-pop"
          >
            <div
              className="gc-mention-list"
              id={mentionListId}
              role="listbox"
              aria-label="Mention an agent"
            >
              {mentionSections.map((section) => (
                <div className="gc-mention-section" key={section.key}>
                  {!team ? <div className="gc-mention-head">{section.title}</div> : null}
                  {section.items.map((item) => (
                    <button
                      key={section.key + "-" + item.name}
                      id={mentionListId + "-" + item.index}
                      type="button"
                      role="option"
                      aria-selected={item.index === mentionActive}
                      aria-label={"@" + item.name}
                      tabIndex={-1}
                      className={
                        "gc-mention-item" +
                        (item.index === mentionActive ? " is-active" : "")
                      }
                      onMouseDown={(event) => event.preventDefault()}
                      onClick={() => insertMention(item.name)}
                    >
                      <AgentAvatar name={item.name} size="sm" aria-hidden="true" />
                      <span className="gc-mention-main">
                        <span className="gc-mention-name">
                          {"@" + item.label}
                        </span>
                        {item.sub ? (
                          <span className="gc-mention-sub">{item.sub}</span>
                        ) : null}
                      </span>
                    </button>
                  ))}
                </div>
              ))}
            </div>
          </Popover>
          {mentionChips.length > 0 ? (
            <div className="pj-mention-chips">
              {mentionChips.map((path) => (
                <span className="pj-mention-chip" key={path}>
                  <Ic name="at-sign" size={12} />
                  <span className="pj-mention-chip-path">{path}</span>
                  <button
                    type="button"
                    className="pj-mention-chip-x"
                    aria-label={"Remove " + path}
                    onClick={() =>
                      setMentionChips((current) =>
                        current.filter((entry) => entry !== path)
                      )
                    }
                  >
                    <Ic name="x" size={11} />
                  </button>
                </span>
              ))}
            </div>
          ) : null}
          <div className={team ? "cx-field-row gc-input" : "cx-field-row"}>
            {highlightedDraft && typeof highlightedDraft !== "string" ? (
              <div aria-hidden="true" className="gc-draft" ref={draftMirror}>{highlightedDraft}{"\u200b"}</div>
            ) : null}
            <textarea
              ref={inputRef}
              rows={1}
              aria-label={"Message " + (team ? "the team" : displayLabel(room))}
              aria-autocomplete="list"
              aria-controls={mentionOpen ? mentionListId : slash.open ? slash.id : undefined}
              aria-activedescendant={mentionOpen ? mentionListId + "-" + mentionActive
                : slash.open ? slash.id + "-" + slash.index : undefined}
              onScroll={(event) => {
                if (draftMirror.current) draftMirror.current.scrollTop = event.currentTarget.scrollTop;
              }}
              onBlur={() => {
                if (slash.open) slash.dismiss();
                if (team && mentionOpen) setMentionToken(null);
              }}
              placeholder={placeholder}
              value={draft}
              disabled={sending || offline}
              onChange={(event) => {
                const value = event.target.value;
                setDraft(value);
                const token = mentionTokenIn(
                  value,
                  event.target.selectionStart
                );
                setMentionToken(token);
                setMentionDismissed(false);
                setMentionIndex(0);
                slash.reset();
              }}
              onKeyDown={composerKeyDown}
              onPaste={(event) => pasteImageFiles(event, attachmentDraft.addFiles)}
            ></textarea>
          </div>
        </div>
          <div className="room-composer-bar cx-bar">
            <span className="room-attach">
              <AttachButton
                disabled={attachDisabled}
                onFiles={attachmentDraft.addFiles}
              />
            </span>
            <IconButton
              className="gc-commands"
              label="Commands"
              aria-haspopup="listbox"
              aria-expanded={slash.open}
              disabled={sending || offline}
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => {
                setMentionToken(null);
                inputRef.current?.focus();
                if (slash.open) slash.dismiss();
                else slash.show();
              }}
            >
              <kbd aria-hidden="true">/</kbd>
              <span>Commands</span>
            </IconButton>
            {!team && <span className="cx-tasks-slot" ref={setTaskSlot} />}
            <span className="room-composer-spacer"></span>
            <ContextMeter
              sessionId={currentWebSessionId || ""}
              refreshKey={(turnRunning ? "run-" : "idle-") + (liveTurnId || "")}
              busy={turnRunning || sending || compacting}
              showPercent
              offline={offline}
              onCompact={compactNow}
            />
            <span className="cx-send">
              {canStop && !slash.open && !draft.trim() && attachmentDraft.items.length === 0 ? (
                <button
                  type="button"
                  className="cx-send-btn is-stop"
                  aria-label="Stop the running turn"
                  title="Stop · Esc"
                  disabled={cancelling}
                  onClick={() => void stopTurn()}
                >
                  <i />
                </button>
              ) : (
                <button
                  type="button"
                  className="cx-send-btn"
                  aria-label={slash.open ? "Run command" : "Send message"}
                  title={compacting ? "Wait for compaction to finish" : slash.open ? "Run command" : "Send message"}
                  onMouseDown={(event) => { if (slash.open) event.preventDefault(); }}
                  disabled={offline || focusResolving || focusUnavailable || sending || uploading || compacting || (!draft.trim() && attachmentDraft.items.length === 0 && !slash.open)}
                  onClick={() => void sendMessage()}
                >
                  <Ic name={slash.open ? "corner-down-left" : "arrow-up"} size={19} />
                </button>
              )}
            </span>
          </div>
        </div>
        {uploadHint ? (
          <p className="cx-upload-hint" role="status">
            {uploadHint}
          </p>
        ) : null}
        {variant !== "dock" && canStop ? (
          <p className="cx-hint">Esc stops the turn · Enter queues your message</p>
        ) : null}
        </div>
        )}
      </div>
      {/* Spec 94 REQ-PJ-033: the Project slide-over, on document.body. */}
      <ProjectPanel
        open={!offline && (panelOpen || projectPickerOpen)}
        chooseAnother={projectPickerOpen}
        pinned={hasProjectProp}
        team={team}
        device={room.device}
        deviceName={room.deviceName}
        onClose={() => {
          setPanelOpen(false);
          setProjectPickerOpen(false);
        }}
        projectId={displayProject}
        sessionId={activeSessionId}
        agent={room.name}
        onMention={(path) => {
          addMention(path);
          setPanelOpen(false);
          inputRef.current?.focus();
        }}
        onPick={pickProject}
      />
      {/* Spec 94 wave 2: invite, send-to-agent and continue-elsewhere dialogs. */}
      {newGroupOpen && activeProjectForDialogs ? (
        <NewGroupDialog
          project={activeProjectForDialogs}
          open
          onClose={() => setNewGroupOpen(false)}
          onCreated={(group) => {
            setNewGroupOpen(false);
            window.location.hash = "#/projects/" + encodeURIComponent(activeProjectForDialogs.id) +
              "/chats/" + encodeURIComponent(group.name);
          }}
        />
      ) : null}
      {invite && activeProjectForDialogs ? (
        <InviteDialog
          project={activeProjectForDialogs}
          fromAgent={room.name}
          invitee={invite.invitee}
          inProject={invite.inProject}
          open
          onClose={() => setInvite(null)}
          context={invite.context}
          onInvited={handleInvited}
        />
      ) : null}
      {sendFile && activeProjectForDialogs ? (
        <SendToAgentDialog
          project={activeProjectForDialogs}
          file={sendFile.file}
          fromAgent={sendFile.fromAgent}
          open
          onClose={() => setSendFile(null)}
        />
      ) : null}
      {continueOpen && activeProjectForDialogs ? (
        <ContinueElsewhereDialog
          fromProject={activeProjectForDialogs}
          agent={room.name}
          sessionId={activeSessionId}
          open
          onClose={() => setContinueOpen(false)}
        />
      ) : null}
    </div>
    </SessionDeviceContext.Provider>
  );
}

/* REQ-ROOM-002: a fresh room with no segments yet shows the room face and an
   invitation instead of a blank timeline. */
function RoomEmpty({
  room,
  team,
  teamFaces,
}: {
  room: RoomRow;
  team: boolean;
  teamFaces: FaceRef[];
}) {
  const leadFace = teamFaces.find((face) => face.name === room.lead);
  const leadLabel = room.lead
    ? leadFace && leadFace.label
      ? leadFace.label
      : room.lead
    : "the lead";
  return (
    <div className="room-empty">
      {team && teamFaces.length > 0 ? (
        <TeamAvatar
          size={64}
          items={teamFaces.map((face) => ({
            name: face.name,
            color: gr8rColor(face.color),
          }))}
        />
      ) : (
        <AgentAvatar
          name={room.name}
          color={gr8rColor(room.color)}
          size="xl"
          presence={Boolean(room.presence)}
        />
      )}
      <h2 className="room-empty-title">
        {team ? displayLabel(room) + " is ready" : "Start a conversation with " + displayLabel(room)}
      </h2>
      {team ? (
        <>
          <p className="room-empty-text muted">
            {room.mode === "group"
              ? "Send a message to everyone, or use @ to ask a specific agent."
              : "Ask anything here. " + leadLabel +
                " answers, brings in a member when needed, and opens a discussion when a question needs more than one view."}
          </p>
          <div className="room-empty-members">
            {teamFaces.map((face) => (
              <span key={face.name} className="room-empty-member">
                <AgentAvatar name={face.name} color={gr8rColor(face.color)} size="sm" />
                <span>{face.label || face.name}</span>
                {face.name === room.lead ? <span className="muted">lead</span> : null}
              </span>
            ))}
          </div>
          {room.title ? <p className="room-empty-text muted">{room.title}</p> : null}
        </>
      ) : room.title ? (
        <p className="room-empty-text muted">{room.title}</p>
      ) : null}
    </div>
  );
}

/* Spec 85 REQ-ARC-011: an empty timeline of a cleared room shows the clear
   divider, the room face, and a way into the older sessions in History. */
function RoomCleared({
  room,
  team,
  teamFaces,
}: {
  room: RoomRow;
  team: boolean;
  teamFaces: FaceRef[];
}) {
  return (
    <div className="room-empty room-cleared">
      <div className="room-cleared-divider">
        <span className="room-divider-line" aria-hidden="true" />
        <span className="room-cleared-text">
          {"Chat cleared · " + relativeShort(Number(room.cleared_at) || 0)}
        </span>
        <span className="room-divider-line" aria-hidden="true" />
      </div>
      {team && teamFaces.length > 0 ? (
        <TeamAvatar
          size={64}
          items={teamFaces.map((face) => ({
            name: face.name,
            color: gr8rColor(face.color),
          }))}
        />
      ) : (
        <AgentAvatar
          name={room.name}
          color={gr8rColor(room.color)}
          size="xl"
          presence={Boolean(room.presence)}
        />
      )}
      <h2 className="room-empty-title">{"Fresh start with " + displayLabel(room)}</h2>
      <p className="room-empty-text muted">Earlier messages are in History.</p>
      <Button as="a" href="#/history" variant="secondary" icon="history">
        Open in History
      </Button>
    </div>
  );
}

/* The loading placeholders of REQ-ROOM-013, matching the room list. */
function SkeletonHint() {
  return (
    <div className="room-skeleton" aria-hidden="true">
      <Skeleton width="100%" height={32} />
      <Skeleton width="100%" height={56} />
      <Skeleton width="100%" height={32} />
    </div>
  );
}

/* Spec 95 REQ-MDV-043: read-only profile modal for an agent on a linked laptop.
   Never navigates to the local agent editor and never mutates remote config. */
function RemoteAgentProfileModal({
  room,
  onClose,
}: {
  room: RoomRow;
  onClose: () => void;
}) {
  const [overview, setOverview] = useState<AgentOverview | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const laptopName = useLiveDeviceName(room.device, room.deviceName) || "remote device";

  useEffect(() => {
    if (!room.device) {
      return undefined;
    }
    let alive = true;
    getAgentOverview(room.name, room.device)
      .then((data) => {
        if (alive) {
          setOverview(data);
        }
      })
      .catch((failure: unknown) => {
        if (alive) {
          setError(errorMessage(failure));
        }
      })
      .finally(() => {
        if (alive) {
          setLoading(false);
        }
      });
    return () => {
      alive = false;
    };
  }, [room.name, room.device]);

  return (
    <Modal
      title={
        <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
          <span>{displayLabel(room)}</span>
          <LaptopChip name={laptopName} />
        </span>
      }
      subtitle={overview?.title || room.title || "Remote agent"}
      onClose={onClose}
    >
      <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
        <div className="alert info" role="note">
          <Ic name="info" size={15} />
          <div>Edit on {laptopName}.</div>
        </div>
        {loading ? (
          <p className="muted">Loading profile…</p>
        ) : error ? (
          <p className="alert danger" role="alert">{error}</p>
        ) : overview ? (
          <>
            {overview.persona_line ? <p style={{ margin: 0 }}>{overview.persona_line}</p> : null}
            {overview.job ? (
              <div>
                <div className="muted" style={{ fontSize: 12 }}>Role</div>
                <div>{overview.job}</div>
              </div>
            ) : null}
            <div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
              {overview.presence?.label ? <Badge>{overview.presence.label}</Badge> : null}
              {overview.week ? <Badge tone="gray">{overview.week.turns} turns this week</Badge> : null}
              {overview.memory ? <Badge tone="gray">{overview.memory.total} memories</Badge> : null}
              {overview.knowledge?.available ? (
                <Badge tone="gray">{overview.knowledge.pages} knowledge pages</Badge>
              ) : null}
            </div>
            {overview.looks_after?.teams?.length ? (
              <div>
                <div className="muted" style={{ fontSize: 12 }}>Teams</div>
                <div>{overview.looks_after.teams.join(", ")}</div>
              </div>
            ) : null}
          </>
        ) : null}
      </div>
    </Modal>
  );
}
