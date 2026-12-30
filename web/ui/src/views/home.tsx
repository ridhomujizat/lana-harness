import { useCallback, useEffect, useMemo, useState } from "react";
import type { RoomRow } from "../api/rooms";
import { getUsage } from "../api/usage";
import { listWorkflows, openWorkflowStream } from "../api/workflows";
import type { Attention, WorkflowList } from "../api/workflows";
import { agentCssColor } from "../lib/pixel-avatar";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import { displayLabel } from "./agent-label";
import {
  attentionDecisionLabel,
  presenceDecisionLabel,
  workflowDecisions,
} from "./decisions";
import { roomKey, roomNeedsYou, useRooms } from "./presence";
import { projectChatLink } from "./project-chat-link";
import { LaptopChip } from "../components/laptop-chip";
import { money } from "./usage-page";

/* Home (plan step 4): the owner's decision feed. It waits on the rooms whose
   presence is waiting and on workflow decisions waiting for the owner, lists
   the rooms that are working, shows the latest agent replies and files from
   the rooms list, and ends with the month's API cost estimate. An owner with
   nothing to decide or run only sees the greeting and "You're all caught up." */

type DecisionKind = "chat" | "task";

interface DecisionItem {
  id: string;
  kind: DecisionKind;
  avatar: string;
  color?: string;
  who: string;
  where: "Chats" | "Workflows";
  label: string;
  timing: string;
  href: string;
  device?: string;
  deviceName?: string;
}

interface WorkingItem {
  id: string;
  who: string;
  what: string;
  elapsed: string;
  device?: string;
  deviceName?: string;
}

interface RecentItem {
  id: string;
  kind: "file" | "reply";
  preview: string;
  who: string;
  time: string;
  href: string;
  device?: string;
  deviceName?: string;
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

function clockText(ms: number): string {
  const date = new Date(Number(ms));
  if (!Number.isFinite(date.getTime())) {
    return "";
  }
  return pad2(date.getHours()) + ":" + pad2(date.getMinutes());
}

function waitingSince(ms: number): string {
  const clock = Number(ms) > 0 ? clockText(Number(ms)) : "";
  return clock ? "Waiting since " + clock : "Waiting for you";
}

function remainingText(ms: number): string {
  if (ms <= 0) {
    return "0 min";
  }
  const seconds = Math.ceil(ms / 1000);
  if (seconds < 60) {
    return "<1 min";
  }
  const minutes = Math.ceil(seconds / 60);
  if (minutes < 60) {
    return minutes + " min";
  }
  const hours = Math.floor(minutes / 60);
  const restMinutes = minutes % 60;
  if (hours < 24) {
    return restMinutes ? hours + " h " + restMinutes + " min" : hours + " h";
  }
  const days = Math.floor(hours / 24);
  const restHours = hours % 24;
  return restHours ? days + " d " + restHours + " h" : days + " d";
}

function elapsedText(since: number, now: number): string {
  if (!(Number(since) > 0)) {
    return "";
  }
  const ms = Math.max(0, now - Number(since));
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) {
    return "<1 min";
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return minutes + " min";
  }
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest ? hours + " h " + rest + " min" : hours + " h";
}

function shortTime(ms: number, now: number): string {
  if (!(Number(ms) > 0)) {
    return "";
  }
  const minutes = Math.floor(Math.max(0, now - Number(ms)) / 60000);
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
  const days = Math.floor(hours / 24);
  if (days === 1) {
    return "Yesterday";
  }
  if (days < 7) {
    return days + " d";
  }
  return new Date(Number(ms)).toLocaleDateString(undefined, {
    day: "numeric",
    month: "short",
  });
}

export function greeting(date = new Date()): string {
  const hour = date.getHours();
  if (hour < 12) {
    return "Good morning";
  }
  if (hour < 18) {
    return "Good afternoon";
  }
  return "Good evening";
}

export function summaryLine(decisions: number, working: number): string {
  if (decisions === 0 && working === 0) {
    return "You're all caught up.";
  }
  const parts: string[] = [];
  if (decisions > 0) {
    parts.push(
      decisions === 1
        ? "1 thing needs your decision."
        : decisions + " things need your decision."
    );
  }
  if (working > 0) {
    parts.push(working === 1 ? "1 is running." : working + " are running.");
  }
  return parts.join(" ");
}

/* A user message that carried files ends with "· N files" (server preview);
   a message that carried only files reads "N files". */
const FILE_TAIL = /(?:^|·\s*)\d+\s+files?$/;

function isFilePreview(preview: string): boolean {
  return FILE_TAIL.test(preview.trim());
}

function monthRange(date: Date): { from: string; to: string } {
  const year = date.getFullYear();
  const month = pad2(date.getMonth() + 1);
  const day = pad2(date.getDate());
  return { from: year + "-" + month + "-01", to: year + "-" + month + "-" + day };
}

function attentionTiming(item: Attention, now: number): string {
  if (Number(item.expires_at) > 0) {
    return "closes in " + remainingText(Number(item.expires_at) - now);
  }
  return waitingSince(item.created_at);
}

function isArchivedRow(row: RoomRow): boolean {
  return Number(row.archived_at) > 0;
}

function roomColor(row: RoomRow): string {
  return agentCssColor(row.color, "var(--violet)");
}

export function HomePage() {
  const { rows, byName } = useRooms();
  const [workflows, setWorkflows] = useState<WorkflowList | null>(null);
  const [monthCost, setMonthCost] = useState<number | null>(null);
  const [now] = useState(() => Date.now());

  useEffect(() => {
    let alive = true;
    const load = () => {
      listWorkflows()
        .then((data) => {
          if (alive) {
            setWorkflows(data);
          }
        })
        .catch(() => {
          if (alive) {
            setWorkflows(null);
          }
        });
    };
    load();
    window.addEventListener("focus", load);
    const stream = openWorkflowStream(load);
    return () => {
      alive = false;
      window.removeEventListener("focus", load);
      stream.close();
    };
  }, []);

  useEffect(() => {
    let alive = true;
    const days = monthRange(new Date());
    /* Lana agents only: Home is about Lana, not every coding tool on the Mac. */
    getUsage("custom", "all", "lana", days)
      .then((data) => {
        if (alive) {
          setMonthCost(data.totals.cost_usd);
        }
      })
      .catch(() => {
        if (alive) {
          setMonthCost(null);
        }
      });
    return () => {
      alive = false;
    };
  }, []);

  const activeRows = useMemo(() => rows.filter((row) => !isArchivedRow(row)), [rows]);

  const labelOf = useCallback(
    (name: string): string => {
      const row = byName[name];
      return row ? displayLabel(row) : name;
    },
    [byName]
  );

  const decisions = useMemo<DecisionItem[]>(() => {
    const items = new Map<string, DecisionItem>();
    for (const row of activeRows) {
      /* The same rule as the Chats pill and the sidebar badge, so the counts
         agree: waiting on the owner, or a problem the owner should look at. */
      if (!row.presence || !roomNeedsYou(row)) {
        continue;
      }
      const rk = roomKey(row);
      const id = "chat:" + rk;
      if (items.has(id)) {
        continue;
      }
      items.set(id, {
        id,
        kind: "chat",
        avatar: row.name,
        color: roomColor(row),
        who: displayLabel(row),
        where: "Chats",
        label: presenceDecisionLabel(row.presence.label, row.presence.state),
        timing: waitingSince(row.presence.since),
        href: projectChatLink(row) || "#/chats/" + encodeURIComponent(rk),
        ...(row.device ? { device: row.device } : {}),
        ...(row.deviceName ? { deviceName: row.deviceName } : {}),
      });
    }

    /* The shared rule also feeds the sidebar's Workflows badge, so both
       counts list the same decisions. */
    for (const decision of workflowDecisions(workflows)) {
      if (items.has(decision.id)) {
        continue;
      }
      const attention = decision.attention;
      const workflow = decision.workflow;
      const run = workflow ? workflow.last_run : null;
      const agentId = attention
        ? workflow?.guardian || attention.workflow_name || ""
        : workflow?.guardian || workflow?.name || "";
      const roomRow = byName[agentId];
      items.set(decision.id, {
        id: decision.id,
        kind: "task",
        avatar: agentId,
        color: roomRow ? roomColor(roomRow) : undefined,
        who: labelOf(agentId),
        where: "Workflows",
        label: attention
          ? attentionDecisionLabel(attention)
          : "Needs your OK to continue",
        timing: attention
          ? attentionTiming(attention, now)
          : waitingSince(run ? run.started_at : workflow ? workflow.updated_at : 0),
        href: "#/workflows/" + encodeURIComponent(decision.workflowId),
      });
    }

    return Array.from(items.values());
  }, [activeRows, byName, workflows, now, labelOf]);

  const working = useMemo<WorkingItem[]>(
    () =>
      activeRows
        .filter((row) => row.presence && row.presence.state === "working")
        .map((row) => ({
          id: roomKey(row),
          who: displayLabel(row),
          what: row.presence.label || "Working",
          elapsed: elapsedText(row.presence.since, now),
          ...(row.device ? { device: row.device } : {}),
          ...(row.deviceName ? { deviceName: row.deviceName } : {}),
        })),
    [activeRows, now]
  );

  const recentShown = useMemo<RecentItem[]>(() => {
    const entries: Array<{
      at: number;
      row: RoomRow;
      message: NonNullable<RoomRow["last_message"]>;
      file: boolean;
    }> = [];
    for (const row of activeRows) {
      const message = row.last_message;
      if (!message || !message.preview || !message.preview.trim()) {
        continue;
      }
      const file = isFilePreview(message.preview);
      if (message.role !== "assistant" && !file) {
        continue;
      }
      entries.push({ at: Number(message.at) || 0, row, message, file });
    }
    entries.sort((a, b) => b.at - a.at);
    return entries.slice(0, 3).map((entry) => {
      const rk = roomKey(entry.row);
      const agentId = entry.message.agent || entry.row.name;
      return {
        id: rk + ":" + entry.message.at,
        kind: entry.file ? "file" : "reply",
        preview: entry.message.preview.trim(),
        who: entry.row.device ? (entry.message.agent || displayLabel(entry.row)) : labelOf(agentId),
        time: shortTime(entry.message.at, now),
        href: "#/chats/" + encodeURIComponent(rk),
        ...(entry.row.device ? { device: entry.row.device } : {}),
        ...(entry.row.deviceName ? { deviceName: entry.row.deviceName } : {}),
      };
    });
  }, [activeRows, labelOf, now]);

  const greetingText = greeting(new Date(now));
  const summary = summaryLine(decisions.length, working.length);
  const empty = decisions.length === 0 && working.length === 0;

  return (
    <main id="main" className="page hm-page">
      <header className="hm-head">
        <h1 className="hm-title">{greetingText}</h1>
        <p className="hm-summary">{summary}</p>
      </header>

      {empty ? null : (
        <>
          {decisions.length > 0 ? (
            <section className="hm-section" aria-labelledby="hm-decisions-title">
              <div className="hm-section-head">
                <h2 id="hm-decisions-title">Needs your decision</h2>
                <Badge tone="amber" className="hm-count">
                  {decisions.length}
                </Badge>
              </div>
              <ul className="hm-decisions">
                {decisions.map((item) => (
                  <li key={item.id} className="hm-decision">
                    <div className="hm-decision-row">
                      <AgentAvatar
                        name={item.avatar}
                        color={item.color}
                        size="md"
                        device={item.device}
                        className="hm-decision-avatar"
                      />
                      <div className="hm-decision-text">
                        <div className="hm-decision-who">
                          <span className="hm-decision-name">{item.who}</span>
                          <span className="hm-decision-where">· {item.where}</span>
                          {item.deviceName ? <LaptopChip name={item.deviceName} /> : null}
                        </div>
                        <div className="hm-decision-label">{item.label}</div>
                        <div className="hm-decision-time">{item.timing}</div>
                      </div>
                      <Button
                        as="a"
                        href={item.href}
                        variant="secondary"
                        size="sm"
                        className="hm-review"
                        aria-label="Review →"
                      >
                        <span className="hm-review-text">Review</span>
                        <Ic name="arrow-right" size={14} className="hm-review-text" />
                        <Ic name="chevron-right" size={16} className="hm-review-chev" />
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          {working.length > 0 ? (
            <section className="hm-section" aria-labelledby="hm-working-title">
              <div className="hm-section-head">
                <h2 id="hm-working-title">Working now</h2>
                <Badge tone="gray" className="hm-count">
                  {working.length}
                </Badge>
              </div>
              <ul className="hm-working">
                {working.map((item) => (
                  <li key={item.id} className="hm-working-row">
                    <Badge tone="violet" dot className="hm-working-pill">
                      Working
                    </Badge>
                    <span className="hm-working-who">{item.who}</span>
                    {item.deviceName ? <LaptopChip name={item.deviceName} /> : null}
                    <span className="hm-working-what">{item.what}</span>
                    <span className="hm-working-elapsed">{item.elapsed}</span>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          {recentShown.length > 0 ? (
            <section className="hm-section" aria-labelledby="hm-results-title">
              <div className="hm-section-head">
                <h2 id="hm-results-title">Recent results</h2>
                <Badge tone="gray" className="hm-count">
                  {recentShown.length}
                </Badge>
                <a className="hm-all-results" href="#/chats">
                  All results
                  <Ic name="arrow-right" size={14} />
                </a>
              </div>
              <ul className="hm-results">
                {recentShown.map((item) => (
                  <li key={item.id} className="hm-result">
                    <a className="hm-result-card" href={item.href}>
                      <span className={"hm-result-icon " + item.kind}>
                        <Ic
                          name={item.kind === "file" ? "file-text" : "messages-square"}
                          size={16}
                        />
                      </span>
                      <span className="hm-result-body">
                        <span className="hm-result-preview">{item.preview}</span>
                        <span className="hm-result-meta">
                          <span className="hm-result-who">{item.who}</span>
                          {item.deviceName ? <LaptopChip name={item.deviceName} /> : null}
                          <span className="hm-result-time">{item.time}</span>
                        </span>
                      </span>
                    </a>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          {monthCost !== null ? (
            <div className="hm-usage">
              <Ic name="chart-column" size={16} />
              <span className="hm-usage-text">This month: about {money(monthCost)} in API use (estimate).</span>
              <a className="hm-usage-link" href="#/usage">
                Usage &amp; cost
                <Ic name="arrow-right" size={14} />
              </a>
            </div>
          ) : null}
        </>
      )}
    </main>
  );
}
