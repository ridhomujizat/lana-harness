import { useVisibleActivity } from "../lib/use-visible-activity";
import { createContext, useContext, useEffect, useId, useState, type ReactNode } from "react";
import { Ic } from "../ui/icons";
import { Markdown } from "../lib/markdown";
import { errorMessage } from "../api/client";
import { getChatAgent, type ChatAgentDetail, type ChatItem, type ChatTask } from "../api/workbench-chat";
import { Fold, TrayButton, TrayCounts, useFold } from "./composer-tray";
import { useWbDevice } from "./workbench-device";

/* Spec 71 REQ-WC-061, 062: subagents and background tasks of the pane's
   Claude Code (owner decision 10). */

export interface ChatTaskContext {
  sessionId: string;
  tasks: ChatTask[];
}

export const TasksContext = createContext<ChatTaskContext>({ sessionId: "", tasks: [] });

function elapsed(from?: string, to?: string): string {
  if (!from) return "";
  const start = new Date(from).getTime();
  const end = to ? new Date(to).getTime() : Date.now();
  if (Number.isNaN(start) || Number.isNaN(end)) return "";
  const s = Math.max(0, Math.round((end - start) / 1000));
  if (s < 60) return s + "s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + "m " + (s % 60) + "s";
  return Math.floor(m / 60) + "h " + (m % 60) + "m";
}

function StatusIcon({ status }: { status: string }) {
  if (status === "running") return <Ic name="loader-circle" size={14} className="wbc-spin wbc-st-running" />;
  if (status === "completed") return <Ic name="check" size={14} className="wbc-st-done" />;
  if (status === "killed") return <Ic name="square" size={12} className="wbc-st-killed" />;
  return <Ic name="x" size={14} className="wbc-st-failed" />;
}

/* The steps of a subagent, from its own transcript. */
function AgentSteps({ detail }: { detail: ChatAgentDetail }) {
  /* SubagentHandback carries the subagent's report; it is not a step. */
  const handback = [...detail.items].reverse().find((i) => i.kind === "tool" && i.name === "SubagentHandback");
  const tools = detail.items.filter((i) => i.kind === "tool" && i.name !== "SubagentHandback");
  const texts = detail.items.filter((i) => i.kind === "assistant" && i.text);
  const handbackText = typeof handback?.input?.message === "string" ? (handback.input.message as string) : "";
  const report = handbackText || (detail.finished ? texts[texts.length - 1]?.text : "");
  return (
    <div className="wbc-agent-body">
      {tools.length ? (
        <div className="wbc-agent-steps">
          {tools.slice(-40).map((t) => (
            <div key={t.id} className="wbc-agent-step">
              <span className={"wbc-tool-st st-" + (t.status || "running")}>
                {t.status === "done" ? <Ic name="check" size={12} /> : t.status === "error" ? <Ic name="x" size={12} /> : <Ic name="loader-circle" size={12} />}
              </span>
              <span className="wbc-verb">{t.summary?.verb || t.name}</span>
              <span className="wbc-target">{t.summary?.target || ""}</span>
            </div>
          ))}
          {tools.length > 40 ? <div className="wbc-more">{tools.length - 40} earlier steps</div> : null}
        </div>
      ) : (
        <div className="wbc-more">No steps yet</div>
      )}
      {report ? (
        <div className="wbc-agent-report">
          <div className="wbc-agent-report-head">Final report</div>
          <Markdown text={report} />
        </div>
      ) : null}
    </div>
  );
}

/* An Agent / Task tool call (REQ-WC-061). */
export function SubagentRow({ item }: { item: ChatItem }) {
  const device = useWbDevice();
  const { sessionId, tasks } = useContext(TasksContext);
  const [open, setOpen] = useState(false);
  const [detail, setDetail] = useState<ChatAgentDetail | null>(null);
  const [error, setError] = useState("");
  const agentId = item.agent?.agent_id || "";
  const task = tasks.find((t) => t.id === agentId || (t.tool_use_id && t.tool_use_id === item.tool_use_id));
  const input = (item.input || {}) as Record<string, unknown>;
  const type = item.agent?.agent_type || (typeof input.subagent_type === "string" ? input.subagent_type : "") || "agent";
  const title = (typeof input.description === "string" && input.description) || item.summary?.target || "Subagent";
  const status = task?.status || (item.status === "done" ? "completed" : item.status === "error" ? "failed" : "running");
  const running = status === "running";

  const poll = useVisibleActivity(open && !!agentId);
  useEffect(() => {
    if (!poll) return;
    let stop = false;
    let timer = 0;
    const load = () => {
      getChatAgent(sessionId, agentId, device)
        .then((d) => {
          if (stop) return;
          setDetail(d);
          setError("");
          if (!d.finished) timer = window.setTimeout(load, 2000);
        })
        .catch((err) => {
          if (!stop) setError(errorMessage(err));
        });
    };
    load();
    return () => {
      stop = true;
      window.clearTimeout(timer);
    };
  }, [poll, agentId, sessionId, device]);

  return (
    <div className={"wbc-tool-row wbc-agent" + (open ? " is-open" : "")}>
      <button type="button" className="wbc-tool-line" onClick={() => setOpen(!open)} aria-expanded={open}>
        <span className="wbc-tool-st">
          <StatusIcon status={status} />
        </span>
        <Ic name="bot" size={14} className="wbc-agent-ic" />
        <span className="wbc-agent-type">{type}</span>
        <span className="wbc-target wbc-agent-title">{title}</span>
        <span className="wb-spacer" />
        <span className="wbc-meta">
          {item.agent?.background || task ? "background · " : ""}
          {running ? elapsed(task?.started || item.at) : status}
          {detail ? " · " + detail.steps + (detail.steps === 1 ? " step" : " steps") : ""}
        </span>
        <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
      </button>
      {open ? (
        agentId ? (
          detail ? (
            <AgentSteps detail={detail} />
          ) : (
            <div className="wbc-agent-body wbc-more">{error || "Loading the subagent…"}</div>
          )
        ) : (
          <pre className="wbc-out">{item.result?.text || String(input.prompt || "").slice(0, 2000)}</pre>
        )
      ) : null}
      {!open && task?.summary && !running ? <div className="wbc-agent-summary">{task.summary}</div> : null}
    </div>
  );
}

/* The background work of the chat (REQ-WC-062): one button for subagents and
   one for background jobs, side by side in the composer's toolbar, as in an
   agent chat (owner, 2026-12-30). A click unfolds that list above the field:
   its name and counts, then running first, then newest. One list shows at a
   time. */
const TRAYS = [
  { id: "agents", icon: "bot", label: "Subagents", has: (t: ChatTask) => t.kind === "agent" },
  { id: "jobs", icon: "square-terminal", label: "Background jobs", has: (t: ChatTask) => t.kind !== "agent" },
];

/* Claude Code reports a finished command as: Background command "<title>"
   completed (exit code 0). The row says that with its title and its check. */
function repeats(t: ChatTask): boolean {
  return t.status === "completed" && t.summary === 'Background command "' + t.title + '" completed (exit code 0)';
}

export function useBackgroundTray(tasks: ChatTask[]): { buttons: ReactNode; list: ReactNode } {
  const running = tasks.some((t) => t.status === "running");
  const [open, setOpen] = useState("");
  /* The list that folds back stays the last one that was open. */
  const [last, setLast] = useState("");
  if (open && open !== last) setLast(open);
  const listId = useId();
  const [, tick] = useState(0);
  const clockActive = useVisibleActivity(running && !!open);
  useEffect(() => {
    if (!clockActive) return;
    const t = window.setInterval(() => tick((n) => n + 1), 1000);
    return () => window.clearInterval(t);
  }, [clockActive]);
  const groups = TRAYS.map((tray) => {
    const mine = tasks.filter(tray.has);
    const live = mine.filter((t) => t.status === "running").reverse();
    const over = mine.filter((t) => t.status !== "running").reverse();
    const counts = [live.length && live.length + " running", over.length && over.length + " finished"];
    return { ...tray, live, over, counts: counts.filter((part): part is string => Boolean(part)) };
  }).filter((g) => g.live.length || g.over.length);
  const shown = groups.find((g) => g.id === (open || last));
  const mounted = useFold(!!open && !!shown);
  return {
    buttons: groups.map((g) => (
      <TrayButton
        key={g.id}
        icon={g.icon}
        count={g.live.length || g.over.length}
        tone={g.live.length ? "is-running" : ""}
        label={g.label}
        summary={g.counts.join(", ")}
        open={open === g.id}
        listId={listId}
        onClick={() => setOpen(open === g.id ? "" : g.id)}
      />
    )),
    list: shown && mounted ? (
      <Fold open={!!open}>
        <div className="wbc-tray" key={shown.id}>
          <button
            type="button"
            className="wbc-tray-head"
            aria-expanded
            aria-controls={listId}
            aria-label={"Close " + shown.label.toLowerCase()}
            onClick={() => setOpen("")}
          >
            <Ic name={shown.icon} size={16} />
            <span className="wbc-tray-title">{shown.label}</span>
            <TrayCounts parts={shown.counts} />
            <Ic name="chevron-down" size={16} className="cx-tray-chevron" />
          </button>
          <div className="wbc-tray-list" id={listId} role="list" aria-label={shown.label}>
            {shown.live.concat(shown.over).map((t) => (
              <div key={t.id} role="listitem" className={"wbc-bg-row" + (t.status === "running" ? "" : " is-done")}>
                <StatusIcon status={t.status} />
                <span className="wbc-bg-text">
                  <span className="wbc-bg-title">
                    {t.agent_type ? <em>{t.agent_type}</em> : null}
                    {t.title}
                  </span>
                  {t.summary && !repeats(t) ? <span className="wbc-bg-sum">{t.summary}</span> : null}
                </span>
                <span className="wbc-bg-time">{t.status === "running" ? elapsed(t.started) : elapsed(t.started, t.ended) || t.status}</span>
              </div>
            ))}
          </div>
        </div>
      </Fold>
    ) : null,
  };
}
