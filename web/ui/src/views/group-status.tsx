import { useMemo } from "react";
import type { ReactNode } from "react";
import type { RoomRow } from "../api/rooms";
import type { SessionEvent } from "../api/sessions";
import { Markdown, type PathLinker } from "../lib/markdown";
import { Badge, Button } from "../ui/gr8r";
import type { BadgeTone } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import { agentFaceColors, AgentFace, gr8rColor, TypingDots } from "./presence";
import type { FaceRef } from "./presence";
import { AgentFiles } from "./message-files";
import { groupItems } from "./room-group";
import type { GroupItem } from "./room-group";
import { buildTurns, formatClock, TurnBlock } from "./turn";
import type { ChatTurn, SentFileRef, ThreadItem } from "./turn";
import "../styles/pages/group-chat.css";

/* Spec 94 wave 2 (REQ-PJ-051): the per-agent states of a group room, its
   roster and header chip, the handoff dividers, the failed-part retry box and
   the running part with Stop. The pure derivation is exported for unit tests. */

export type GroupMemberState =
  | "working"
  | "waiting"
  | "needs"
  | "done"
  | "failed"
  | "stopped"
  | "no-reply"
  | "idle";

export interface GroupLive {
  /* The agent whose part is running now (live `speaker` frame). */
  speaker?: string;
  /* Agents queued to speak next (live `queue` frame). */
  queue?: string[];
  /* The room turn is still running. */
  running?: boolean;
  /* The turn was cancelled before the member's part. */
  cancelled?: boolean;
  /* Agents blocked on the owner (question/approval). */
  needsYou?: string[];
  /* Explicitly stopped members. */
  stopped?: string[];
}

export const GROUP_STATE_LABELS: Record<GroupMemberState, string> = {
  working: "Working",
  waiting: "Waiting",
  needs: "Needs you",
  done: "Done",
  failed: "Failed",
  stopped: "Stopped",
  "no-reply": "No reply",
  idle: "Idle",
};

const MENTION_RE = /@([A-Za-z][A-Za-z0-9_-]*)/g;

function payloadOf(event: SessionEvent): Record<string, unknown> {
  return event.payload && typeof event.payload === "object"
    ? (event.payload as Record<string, unknown>)
    : {};
}

function stringOf(value: unknown): string {
  return typeof value === "string" ? value : "";
}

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

/* The members a text @mentions, in the order they appear. Matches the agent ID
   and the display label (without spaces), case-insensitively. */
export function mentionedMembers(
  text: string,
  members: string[],
  labelOf?: (name: string) => string
): string[] {
  const out: string[] = [];
  const source = String(text || "");
  for (const match of source.matchAll(MENTION_RE)) {
    const token = (match[1] || "").toLowerCase();
    if (!token) {
      continue;
    }
    for (const member of members) {
      if (!member || out.includes(member)) {
        continue;
      }
      const id = member.toLowerCase();
      const label = labelOf
        ? String(labelOf(member) || "")
            .toLowerCase()
            .replace(/\s+/g, "")
        : "";
      const flatLabel = label.replace(/[-_]/g, "");
      const flatToken = token.replace(/[-_]/g, "");
      if (
        token === id ||
        (label && token === label) ||
        (flatLabel && flatToken === flatLabel) ||
        id.startsWith(token + "-")
      ) {
        out.push(member);
      }
    }
  }
  return out;
}

/* The events of the newest owner message's turn, when the list carries
   several turns. Events without a turn id are kept. */
export function currentTurnEvents(events: SessionEvent[]): SessionEvent[] {
  if (!events || events.length === 0) {
    return [];
  }
  let turnId = "";
  for (let index = events.length - 1; index >= 0; index -= 1) {
    const event = events[index];
    if (event && event.kind === "user/message" && event.turn_id) {
      turnId = event.turn_id;
      break;
    }
  }
  if (!turnId) {
    for (let index = events.length - 1; index >= 0; index -= 1) {
      const event = events[index];
      if (event && event.kind === "turn/start" && event.turn_id) {
        turnId = event.turn_id;
        break;
      }
    }
  }
  if (!turnId) {
    return events;
  }
  return events.filter((event) => !event.turn_id || event.turn_id === turnId);
}

function ownerTextOf(events: SessionEvent[]): string {
  let text = "";
  for (const event of events) {
    if (event.kind !== "user/message") {
      continue;
    }
    const payload = payloadOf(event);
    const blocks = Array.isArray(payload.content) ? payload.content : [];
    const skip = Number(payload.context_blocks) || 0;
    const parts: string[] = [];
    blocks.forEach((block, index) => {
      if (index < skip) {
        return;
      }
      if (block && typeof block === "object") {
        const value = stringOf((block as Record<string, unknown>).text);
        if (value) {
          parts.push(value);
        }
      }
    });
    const direct = stringOf(payload.text);
    text = parts.join("\n") || direct || text;
  }
  return text;
}

/* Derive each member's state for the current owner message. Precedence:
   Needs you, Stopped (cancelled before its part), Working (live speaker),
   Waiting (live queue), Failed, No reply (passed), Done (replied), Idle. */
export function groupStates(
  members: string[],
  turnEvents: SessionEvent[],
  live: GroupLive = {}
): Record<string, GroupMemberState> {
  const names = uniqueNames(members || []);
  const events = currentTurnEvents(turnEvents || []);
  const ownerText = ownerTextOf(events);
  const named = mentionedMembers(ownerText, names);
  const expected = named.length > 0 ? new Set(named) : new Set(names);

  const replies = new Map<string, "done" | "failed" | "no-reply">();
  const openRequests = new Map<string, string>();
  let cancelled = Boolean(live.cancelled);

  for (const event of events) {
    const payload = payloadOf(event);
    if (event.kind === "assistant/message") {
      if (stringOf(payload.source) !== "agent") {
        continue;
      }
      const agent = stringOf(payload.source_name) || stringOf(event.agent);
      if (!agent) {
        continue;
      }
      if (payload.failed === true) {
        replies.set(agent, "failed");
      } else if (payload.passed === true) {
        replies.set(agent, "no-reply");
      } else {
        replies.set(agent, "done");
      }
      continue;
    }
    if (event.kind === "turn/end") {
      if (stringOf(payload.reason) === "cancelled") {
        cancelled = true;
      }
      continue;
    }
    if (event.kind === "question/asked" || event.kind === "approval/asked") {
      const agent =
        stringOf(event.agent) ||
        stringOf(payload.agent) ||
        stringOf(payload.source_name);
      const requestId = stringOf(payload.request_id) || "seq-" + event.seq;
      if (agent) {
        openRequests.set(requestId, agent);
      }
      continue;
    }
    if (event.kind === "question/answered" || event.kind === "approval/decided") {
      const requestId = stringOf(payload.request_id);
      if (requestId) {
        openRequests.delete(requestId);
      }
    }
  }

  const needs = new Set<string>(live.needsYou || []);
  for (const agent of openRequests.values()) {
    needs.add(agent);
  }

  const queue = new Set<string>(live.queue || []);
  const stoppedList = new Set<string>(live.stopped || []);
  const out: Record<string, GroupMemberState> = {};

  for (const member of names) {
    const reply = replies.get(member);
    let state: GroupMemberState = "idle";
    if (needs.has(member)) {
      state = "needs";
    } else if (cancelled && !reply && expected.has(member)) {
      state = "stopped";
    } else if (live.speaker && live.speaker === member) {
      state = "working";
    } else if (queue.has(member)) {
      state = "waiting";
    } else if (reply === "failed") {
      state = "failed";
    } else if (reply === "no-reply") {
      state = "no-reply";
    } else if (reply === "done") {
      state = "done";
    } else if (stoppedList.has(member)) {
      state = "stopped";
    }
    out[member] = state;
  }
  return out;
}

export interface GroupHeaderInfo {
  tone: "violet" | "red" | "green";
  label: string;
}

/* The header chip: Working · <agent> (violet), N failed (red), Done (green). */
export function groupHeaderChip(
  members: string[],
  states: Record<string, GroupMemberState>,
  labelOf: (name: string) => string
): GroupHeaderInfo | null {
  if (members.some((member) => states[member] === "needs")) {
    return { tone: "violet", label: "Needs you" };
  }
  const working = members.find((member) => states[member] === "working");
  if (working) {
    return {
      tone: "violet",
      label: "Working · " + (labelOf(working) || working),
    };
  }
  const failed = members.filter((member) => states[member] === "failed");
  if (failed.length > 0) {
    return {
      tone: "red",
      label: failed.length === 1 ? "1 failed" : failed.length + " failed",
    };
  }
  if (members.some((member) => states[member] === "waiting" || states[member] === "stopped")) {
    return null;
  }
  if (members.some((member) => states[member] === "done")) {
    return { tone: "green", label: "Done" };
  }
  return null;
}

/* ------------------------------------------------------------------ */
/* Chips, roster, header badge, handoff divider                        */
/* ------------------------------------------------------------------ */

function StateIcon({ state }: { state: GroupMemberState }) {
  if (state === "waiting") {
    return <Ic name="clock" size={11} />;
  }
  if (state === "done") {
    return <Ic name="check" size={12} />;
  }
  if (state === "failed") {
    return <Ic name="x" size={12} />;
  }
  if (state === "stopped") {
    return <span className="gc-square" aria-hidden="true" />;
  }
  if (state === "working" || state === "needs" || state === "idle") {
    return <span className="gc-dot" aria-hidden="true" />;
  }
  return null;
}

export function GroupStateChip({
  state,
  label,
}: {
  state: GroupMemberState;
  label?: ReactNode;
}) {
  return (
    <span className={"gc-chip gc-chip-" + state} data-state={state}>
      <StateIcon state={state} />
      <span className="gc-chip-text">{label || GROUP_STATE_LABELS[state]}</span>
    </span>
  );
}

export function GroupHeaderBadge({ info }: { info: GroupHeaderInfo | null }) {
  if (!info) {
    return null;
  }
  return (
    <Badge
      tone={info.tone as BadgeTone}
      className="gc-header-chip"
      data-tone={info.tone}
    >
      {info.label}
    </Badge>
  );
}

export interface GroupRosterProps {
  members: string[];
  states: Record<string, GroupMemberState>;
  faces?: Record<string, FaceRef>;
  labelOf?: (name: string) => string;
}

export function GroupRoster({
  members,
  states,
  faces = {},
  labelOf,
}: GroupRosterProps) {
  return (
    <ul className="gc-roster" aria-label="Group members">
      {members.map((name) => {
        const face = faces[name];
        const label =
          (labelOf && labelOf(name)) || (face && face.label) || name;
        const state = states[name] || "idle";
        return (
          <li
            key={name}
            className="gc-roster-item"
            data-member={name}
            data-state={state}
          >
            <AgentFace name={name} color={face ? face.color : undefined} size={18} />
            <span className="gc-roster-name">{label}</span>
            <GroupStateChip state={state} />
          </li>
        );
      })}
    </ul>
  );
}

export function HandoffDivider({
  agent,
  label,
}: {
  agent: string;
  label?: string;
}) {
  const shown = label || agent;
  return (
    <div
      className="gc-handoff"
      role="separator"
      aria-label={"Handed off to " + shown}
      data-agent={agent}
    >
      <span className="gc-handoff-line" aria-hidden="true" />
      <span className="gc-handoff-text">{"→ Handed off to " + shown}</span>
      <span className="gc-handoff-line" aria-hidden="true" />
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* File send action (project rooms)                                    */
/* ------------------------------------------------------------------ */

export interface ProjectFileActionsProps {
  files: SentFileRef[];
  fromAgent: string;
  onSend?: (file: { path: string; name: string }, fromAgent: string) => void;
}

export function ProjectFileActions({
  files,
  fromAgent,
  onSend,
}: ProjectFileActionsProps) {
  if (!onSend || !files || files.length === 0) {
    return null;
  }
  return (
    <div className="gc-send-file-actions">
      {files.map((file) => (
        <span className="gc-send-file" key={file.key || file.path}>
          <span className="gc-send-file-name" title={file.name}>
            {file.name}
          </span>
          <Button
            size="sm"
            variant="ghost"
            icon="send"
            title={"Send " + file.name + " to an agent"}
            onClick={() => onSend({ path: file.path, name: file.name }, fromAgent)}
          >
            Send to agent…
          </Button>
        </span>
      ))}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Group turn renderer                                                 */
/* ------------------------------------------------------------------ */

function faceLabel(faces: Record<string, FaceRef>, name: string): string {
  const face = faces[name];
  return face && face.label ? face.label : name;
}

function childLiveTurnOf(events: SessionEvent[]): { turn: ChatTurn; agent: string } | null {
  let turnId = "";
  let startedAt = 0;
  let agent = "";
  for (const event of events) {
    if (event.kind === "turn/start") {
      turnId = event.turn_id || "";
      startedAt = event.created_at;
    }
    if (event.kind === "turn/end" && event.turn_id === turnId) {
      turnId = "";
    }
    if (event.agent) {
      agent = event.agent;
    }
  }
  if (!turnId) {
    return null;
  }
  const items: ThreadItem[] = buildTurns(events, {
    running: true,
    turnId,
    startedAt,
  });
  let live: ChatTurn | null = null;
  for (const item of items) {
    if (item.kind === "turn" && item.turn.id === turnId) {
      live = item.turn;
      break;
    }
  }
  return live ? { turn: live, agent } : null;
}

function partColors(faces: Record<string, FaceRef>, name: string) {
  const face = faces[name];
  return {
    face,
    fg: agentFaceColors(face ? face.color : undefined).fg,
  };
}

export interface GroupTurnProps {
  mentions?: PathLinker;
  turn: ChatTurn;
  room: RoomRow;
  faces: Record<string, FaceRef>;
  members: string[];
  states?: Record<string, GroupMemberState>;
  sessionId?: string;
  childEvents?: Record<string, SessionEvent[]>;
  liveChild?: string;
  liveSpeaker?: string;
  liveActivity?: string;
  running?: boolean;
  stopping?: boolean;
  onStop?: () => void;
  onRetry?: (agent: string) => void;
  onSendFile?: (file: { path: string; name: string }, fromAgent: string) => void;
}

export function GroupTurn({
  turn,
  mentions,
  room,
  faces,
  members,
  states = {},
  sessionId = "",
  childEvents,
  liveChild = "",
  liveSpeaker = "",
  liveActivity = "thinking",
  running = false,
  stopping = false,
  onStop,
  onRetry,
  onSendFile,
}: GroupTurnProps) {
  const lead = room.lead || "lead";
  const items = useMemo(() => groupItems(turn), [turn]);
  const childEventsFor = liveChild && childEvents ? childEvents[liveChild] : undefined;
  const childLive = childEventsFor ? childLiveTurnOf(childEventsFor) : null;
  const liveAgent = liveSpeaker || (childLive ? childLive.agent : "");

  function stateOf(name: string): GroupMemberState {
    return states[name] || "idle";
  }

  function failedActions(agent: string, label: string): ReactNode {
    if (!onRetry) return null;
    return (
      <div className="gc-failed-actions">
        <Button
          size="sm"
          variant="primary"
          onClick={() => onRetry(agent)}
        >
          {"Retry " + label}
        </Button>
        <span className="gc-failed-note">
          {"Only " + label + " runs again. The others keep their work."}
        </span>
      </div>
    );
  }

  function renderMemberBody(item: Extract<GroupItem, { kind: "member" }>) {
    const label = faceLabel(faces, item.agent);
    const state = stateOf(item.agent);
    const { face, fg } = partColors(faces, item.agent);
    const designated = item.files || [];
    const body = (
      <>
        <div className="turn-text group-msg-text">
          <Markdown text={item.text} pathLink={mentions} />
        </div>
        {designated.length > 0 ? (
          <div className="group-files-changed">
            {designated.slice(0, 6).map((file) => (
              <span key={file} className="disc-chip">
                {file.split("/").pop()}
              </span>
            ))}
          </div>
        ) : null}
      </>
    );
    const meta = [item.direct ? "" : "replying to " + faceLabel(faces, lead), formatClock(item.at)]
      .filter(Boolean)
      .join(" · ");
    return (
      <div
        className={"group-msg group-member-msg gc-part" + (state === "failed" ? " is-failed" : "")}
        key={item.key}
        data-agent={item.agent}
        data-state={state}
      >
        <AgentAvatar
          name={item.agent}
          color={gr8rColor(face ? face.color : undefined)}
          size="md"
        />
        <div className="group-msg-main">
          <div className="group-msg-head">
            <span className="group-msg-name" style={{ color: fg }}>
              {label}
            </span>
            <span className="group-msg-meta">{meta}</span>
            {state !== "done" && state !== "idle" ? (
              <>
                <span className="gc-part-spacer" />
                <span className="gc-part-state">
                  <GroupStateChip state={state} />
                </span>
              </>
            ) : null}
          </div>
          {state === "failed" ? (
            <div className="gc-failed-box">
              {body}
              {failedActions(item.agent, label)}
            </div>
          ) : (
            body
          )}
        </div>
      </div>
    );
  }

  function renderLeadBody(item: Extract<GroupItem, { kind: "lead" }>) {
    const label = faceLabel(faces, lead);
    const state = stateOf(lead);
    const { face, fg } = partColors(faces, lead);
    const body = item.text ? (
      <div className="turn-text group-msg-text">
        <Markdown text={item.text} pathLink={mentions} />
      </div>
    ) : null;
    return (
      <div
        className={"group-msg group-lead-msg gc-part" + (state === "failed" ? " is-failed" : "")}
        key={item.key}
        data-agent={lead}
        data-state={state}
      >
        <AgentAvatar
          name={lead}
          color={gr8rColor(face ? face.color : undefined)}
          size="md"
        />
        <div className="group-msg-main">
          <div className="group-msg-head">
            <span className="group-msg-name" style={{ color: fg }}>
              {label}
            </span>
            <span className="group-lead-pill">lead</span>
            <span className="group-msg-time">{formatClock(item.at)}</span>
            {state !== "done" && state !== "idle" ? (
              <>
                <span className="gc-part-spacer" />
                <span className="gc-part-state">
                  <GroupStateChip state={state} />
                </span>
              </>
            ) : null}
          </div>
          {state === "failed" ? (
            <div className="gc-failed-box">
              {body}
              {failedActions(lead, label)}
            </div>
          ) : (
            body
          )}
        </div>
      </div>
    );
  }

  function renderRunningPart(key: string, agent: string, title?: string) {
    const label = faceLabel(faces, agent);
    const { face, fg } = partColors(faces, agent);
    const activityText = title
      ? label + " is working on " + title + "…"
      : label + " is " + liveActivity + "…";
    return (
      <div
        className="group-msg group-member-msg group-working gc-running-part"
        key={key}
        role="status"
        data-agent={agent}
        data-state="working"
      >
        <AgentAvatar
          name={agent}
          color={gr8rColor(face ? face.color : undefined)}
          size="md"
        />
        <div className="group-msg-main">
          <div className="group-msg-head">
            <span className="group-msg-name" style={{ color: fg }}>
              {label}
            </span>
            <span className="gc-part-spacer" />
            <span className="gc-part-state">
              <GroupStateChip state="working" />
            </span>
          </div>
          <div className="gc-live-box">
            {childLive ? (
              <TurnBlock
                turn={childLive.turn}
                agent={agent}
                agentLabel={label}
                agentColor={face ? face.color : undefined}
                sessionId={liveChild}
              />
            ) : (
              <span className="group-working-text">
                <TypingDots />
                <span>{activityText}</span>
              </span>
            )}
            {onStop ? (
              <div className="gc-live-actions">
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={onStop}
                  disabled={Boolean(stopping)}
                >
                  Stop
                </Button>
              </div>
            ) : null}
          </div>
        </div>
      </div>
    );
  }

  const nodes: ReactNode[] = [];
  let previousText = "";
  let previousAgent = "";

  function maybeHandoff(nextAgent: string) {
    if (!previousText || !nextAgent || previousAgent === nextAgent) {
      return;
    }
    const mentioned = mentionedMembers(previousText, members);
    if (mentioned.includes(nextAgent)) {
      nodes.push(
        <HandoffDivider
          key={"handoff-" + previousAgent + "-" + nextAgent + "-" + nodes.length}
          agent={nextAgent}
          label={faceLabel(faces, nextAgent)}
        />
      );
    }
  }

  for (const item of items) {
    if (item.kind === "discussion") {
      continue;
    }
    if (item.kind === "passed") {
      nodes.push(
        <div key={item.key} className="disc-pass group-passed">
          <span>
            {"↳ " +
              faceLabel(faces, lead) +
              " passed " +
              item.from.map((name) => faceLabel(faces, name) + "'s").join(" and ") +
              " findings to " +
              faceLabel(faces, item.to)}
          </span>
        </div>
      );
      continue;
    }
    if (item.kind === "pass") {
      const label = faceLabel(faces, item.agent);
      const state = stateOf(item.agent);
      nodes.push(
        <div key={item.key} className="gc-pass-row" data-agent={item.agent} data-state={state}>
          <span>{label + " passed"}</span>
          <span className="gc-pass-row-spacer" />
          <GroupStateChip state={state === "idle" ? "no-reply" : state} />
        </div>
      );
      previousText = "";
      previousAgent = item.agent;
      continue;
    }
    if (item.kind === "working") {
      maybeHandoff(item.agent);
      nodes.push(renderRunningPart(item.key, item.agent, item.title));
      previousText = "";
      previousAgent = item.agent;
      continue;
    }
    if (item.kind === "lead") {
      maybeHandoff(lead);
      nodes.push(renderLeadBody(item));
      previousText = item.text || "";
      previousAgent = lead;
      continue;
    }
    maybeHandoff(item.agent);
    nodes.push(renderMemberBody(item));
    previousText = item.text || "";
    previousAgent = item.agent;
  }

  if (running && liveAgent) {
    const hasWorking = items.some(
      (item) => item.kind === "working" && item.agent === liveAgent
    );
    if (!hasWorking) {
      maybeHandoff(liveAgent);
      nodes.push(renderRunningPart("live-" + liveAgent, liveAgent));
    }
  }

  return (
    <div className="room-group gc-group">
      {nodes}
      {sessionId && turn.sentFiles.length > 0 ? (
        <>
          <div className="group-files">
            <AgentFiles
              sessionId={sessionId}
              files={turn.sentFiles}
              sender={faceLabel(faces, lead)}
            />
          </div>
          {onSendFile ? (
            <ProjectFileActions
              files={turn.sentFiles}
              fromAgent={lead}
              onSend={onSendFile}
            />
          ) : null}
        </>
      ) : null}
    </div>
  );
}
