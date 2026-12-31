import { useEffect, useId, useMemo, useState } from "react";
import { useVisibleActivity } from "../lib/use-visible-activity";
import { createPortal } from "react-dom";
import type { SessionEvent } from "../api/sessions";
import { Ic } from "../ui/icons";
import { Fold, TrayButton, TrayCounts, useFold } from "./composer-tray";

/* The subagents of the newest turn of an agent chat. They have their own
   button and list beside the background jobs (owner, 2026-12-30). */
export interface RoomSubagent {
  id: string;
  title: string;
  agent: string;
  status: "running" | "done" | "failed" | "stopped";
  startedAt: number;
  endedAt: number;
}

const SUBAGENT_TOOLS = new Set(["task", "task_continue", "agent"]);
const text = (value: unknown) => (typeof value === "string" ? value : "");

export function roomSubagents(events: SessionEvent[] | undefined, running: boolean): RoomSubagent[] {
  let turn = "";
  let ended = false;
  let list: RoomSubagent[] = [];
  for (const event of events || []) {
    const payload = (event.payload && typeof event.payload === "object" ? event.payload : {}) as Record<string, unknown>;
    if (event.turn_id && event.turn_id !== turn) {
      turn = event.turn_id;
      ended = false;
      list = [];
    }
    if (event.kind === "turn/end") ended = true;
    if (event.kind === "tool/call" && SUBAGENT_TOOLS.has(text(payload.name).toLowerCase())) {
      const input = (payload.input && typeof payload.input === "object" ? payload.input : {}) as Record<string, unknown>;
      list.push({
        id: text(payload.call_id) || String(event.seq),
        title: text(input.title) || text(input.description) || text(input.prompt).split("\n")[0] || "Subagent",
        agent: text(input.agent) || text(input.subagent_type),
        status: "running",
        startedAt: event.created_at,
        endedAt: 0,
      });
    }
    if (event.kind === "tool/result") {
      const item = list.find((entry) => entry.id === payload.call_id);
      if (item) {
        item.status = /^(error|failed|denied|cancelled)$/.test(text(payload.status)) ? "failed" : "done";
        item.endedAt = event.created_at;
      }
    }
  }
  /* A turn that is over leaves nothing running. */
  return ended || !running ? list.map((item) => (item.status === "running" ? { ...item, status: "stopped" } : item)) : list;
}

function age(from: number, to: number): string {
  const seconds = Math.max(0, Math.round((to - from) / 1000));
  if (seconds < 60) return seconds + "s";
  const minutes = Math.floor(seconds / 60);
  return minutes < 60 ? minutes + "m" : Math.floor(minutes / 60) + "h";
}

const LOOK = {
  running: { icon: "loader-circle", tone: "running", label: "Running" },
  done: { icon: "circle-check", tone: "ok", label: "Completed" },
  failed: { icon: "circle-x", tone: "err", label: "Failed" },
  stopped: { icon: "square", tone: "stopped", label: "Stopped" },
} as const;

export function SubagentTray({ events, running, slot }: { events?: SessionEvent[]; running: boolean; slot: HTMLElement | null }) {
  const list = useMemo(() => roomSubagents(events, running), [events, running]);
  const [open, setOpen] = useState(false);
  const mounted = useFold(open);
  const listId = useId();
  const live = list.filter((item) => item.status === "running").length;
  const [now, setNow] = useState(() => Date.now());
  const clockActive = useVisibleActivity(!!live && open && !!slot);
  useEffect(() => {
    if (!clockActive) return undefined;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [clockActive]);
  if (!list.length || !slot) return null;
  const summary = live ? live + " running" : list.length + " finished";
  return (
    <>
      {createPortal(
        <TrayButton
          icon="bot"
          count={live || list.length}
          tone={live ? "is-running" : ""}
          label="Subagents"
          summary={summary}
          open={open}
          listId={listId}
          onClick={() => { setNow(Date.now()); setOpen(!open); }}
        />,
        slot
      )}
      {mounted ? (
        <Fold open={open}>
          <div className="cx-tray is-open">
            <div className="cx-tray-headrow">
              <button type="button" className="cx-tray-head" aria-expanded aria-controls={listId} aria-label="Close subagents" onClick={() => setOpen(false)}>
                <Ic name="bot" size={16} />
                <span className="cx-tray-title">Subagents</span>
                <TrayCounts parts={[live && live + " running", list.length - live && list.length - live + " finished"].filter((part): part is string => Boolean(part))} />
                <Ic name="chevron-down" size={16} className="cx-tray-chevron" />
              </button>
            </div>
            <div className="cx-tray-list" id={listId} role="list" aria-label="Subagents">
              {list.map((item) => {
                const look = LOOK[item.status];
                return (
                  <div key={item.id} role="listitem" className={"cx-job" + (item.status === "running" ? "" : " is-done")}>
                    <div className="cx-job-head">
                      <Ic name={look.icon} size={14} className={"cx-job-ico tone-" + look.tone + (item.status === "running" ? " cx-spin" : "")} />
                      <div className="cx-job-detail">
                        <span className="cx-job-name">{item.title}</span>
                        <span className={"cx-job-meta tone-" + look.tone}>
                          {[item.agent, look.label, item.status === "stopped" ? "" : age(item.startedAt, item.endedAt || now)].filter(Boolean).join(" · ")}
                        </span>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </Fold>
      ) : null}
    </>
  );
}
