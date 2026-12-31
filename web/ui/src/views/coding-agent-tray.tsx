import { useEffect, useId, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { errorMessage, isErrorCode } from "../api/client";
import { restartWorkbenchCore } from "../api/workbench";
import { resumeCodingAgent, type CodingAgentItem } from "../api/workbench-agents";
import { Ic } from "../ui/icons";
import {
  CodingAgentBadge,
  CodingAgentBanner,
  CodingAgentBranch,
  CodingAgentLogo,
  useIsPhoneView,
} from "./coding-agent-parts";
import {
  codingAgentName,
  shortFolder,
  sortCodingAgents,
  stateMeta,
  summarizeCodingAgents,
  summaryParts,
} from "./coding-agent-model";
import {
  openCodingAgent,
  refreshCodingAgents,
  replaceCodingAgent,
  setCodingAgentTrayOpen,
  useCodingAgents,
} from "./coding-agent-store";
import { CodingAgentPanel } from "./coding-agent-panel";

/* Spec 101 REQ-WBA-060/061: the coding agents of this chat, above the message
   box. It folds to one line; a phone with more than three at work starts
   folded. Needs you comes first, and a new Needs you is announced once. */

export interface CodingAgentsTrayProps {
  chatId: string;
  lanaAgent?: string;
  agentSlot?: HTMLElement | null;
  offline?: boolean;
}

function resumeErrorText(failure: unknown, folder: string): string {
  if (isErrorCode(failure, "limit_reached")) {
    return "All coding agent places are at work.";
  }
  if (isErrorCode(failure, "not_resumable")) {
    return "This coding agent cannot be resumed.";
  }
  if (isErrorCode(failure, "folder_missing")) {
    return "The folder is gone. Put it back to resume.";
  }
  if (isErrorCode(failure, "control_locked")) {
    return "Control is locked on this device.";
  }
  if (isErrorCode(failure, "workbench_unavailable")) {
    return "The Workbench is not running.";
  }
  if (isErrorCode(failure, "folder_not_allowed")) {
    return (shortFolder(folder) || "This folder") + " is not an allowed folder";
  }
  return errorMessage(failure);
}

export function CodingAgentsTray({ chatId, lanaAgent, agentSlot, offline = false }: CodingAgentsTrayProps) {
  const snap = useCodingAgents(chatId);
  const phone = useIsPhoneView();
  const listId = useId();
  const trayRef = useRef<HTMLDivElement>(null);
  const liveRef = useRef<HTMLSpanElement>(null);
  const prevNeeds = useRef<Map<string, string> | null>(null);
  const [resuming, setResuming] = useState("");
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [coreBusy, setCoreBusy] = useState(false);
  const [coreError, setCoreError] = useState("");

  const list = snap.list;
  const items = list ? sortCodingAgents(list.items) : [];
  const summary = summarizeCodingAgents(items);

  /* Announce each new Needs you once (REQ-WBA-061, Accessibility). The first
     list is the baseline, so a reload does not announce old requests. */
  useEffect(() => {
    if (!list) {
      return;
    }
    const current = new Map<string, string>();
    for (const item of list.items) {
      if (item.state === "needs_owner") {
        current.set(item.id + ":" + (item.ask ? item.ask.ask_id : ""), item.name);
      }
    }
    const previous = prevNeeds.current;
    prevNeeds.current = current;
    if (!previous) {
      return;
    }
    const fresh: string[] = [];
    for (const [key, name] of current) {
      if (!previous.has(key)) {
        fresh.push(name);
      }
    }
    if (fresh.length && liveRef.current) {
      liveRef.current.textContent = fresh.map((name) => name + " needs you").join(". ");
    }
  }, [list]);

  if (offline || !chatId || !list) {
    return null;
  }

  const parts = summaryParts(summary);
  const expanded = snap.trayOpen !== null ? snap.trayOpen : !(phone && summary.active > 3);
  const canResume = (item: CodingAgentItem) => item.state === "failed";
  const limitHit = list.max_agents > 0 && list.active >= list.max_agents;
  const folder = items.find((item) => item.error === "folder_not_allowed");

  function handleListKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && event.key !== "Home" && event.key !== "End") {
      return;
    }
    const rows = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>(".cga-row-open"));
    if (rows.length === 0) {
      return;
    }
    const index = rows.indexOf(document.activeElement as HTMLButtonElement);
    if (index < 0) {
      return;
    }
    event.preventDefault();
    let next = index;
    if (event.key === "ArrowDown") {
      next = Math.min(rows.length - 1, index + 1);
    } else if (event.key === "ArrowUp") {
      next = Math.max(0, index - 1);
    } else if (event.key === "Home") {
      next = 0;
    } else {
      next = rows.length - 1;
    }
    rows[next]?.focus();
  }

  async function resume(item: CodingAgentItem) {
    if (resuming || !list || !list.can_control) {
      return;
    }
    setResuming(item.id);
    setRowErrors((current) => {
      const next = { ...current };
      delete next[item.id];
      return next;
    });
    try {
      const updated = await resumeCodingAgent(chatId, item.id);
      replaceCodingAgent(chatId, updated);
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      setRowErrors((current) => ({ ...current, [item.id]: resumeErrorText(failure, item.folder) }));
    } finally {
      setResuming("");
    }
  }

  async function startCore() {
    if (coreBusy) {
      return;
    }
    setCoreBusy(true);
    setCoreError("");
    try {
      await restartWorkbenchCore();
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      setCoreError(errorMessage(failure));
    } finally {
      setCoreBusy(false);
    }
  }

  const topBanners =
    !list.can_control || list.core === "stopped" || folder ? (
      <div className="cga-tray-banners">
        {!list.can_control ? (
          <CodingAgentBanner
            icon="smartphone"
            tone="amber"
            title="Control is locked on this device"
            text="You can watch. Unlock to start, message, answer or stop a coding agent."
            action={
              <button
                type="button"
                className="cga-link-btn"
                onClick={() => {
                  window.location.hash = "#/workbench";
                }}
              >
                Unlock
              </button>
            }
          />
        ) : null}
        {list.core === "stopped" ? (
          <CodingAgentBanner
            icon="unplug"
            title="The Workbench is not running"
            text="The list shows the last known state."
            action={
              <button type="button" className="cga-link-btn" disabled={coreBusy} onClick={() => void startCore()}>
                {coreBusy ? "Starting…" : "Start"}
              </button>
            }
          />
        ) : null}
        {coreError ? (
          <p className="cga-tray-error" role="alert">
            {coreError}
          </p>
        ) : null}
        {folder ? (
          <CodingAgentBanner
            icon="folder-x"
            tone="red"
            title={(shortFolder(folder.folder) || "This folder") + " is not an allowed folder"}
            text="Add it in the Workbench tab of this agent."
            action={
              <a className="cga-link-btn" href={"#/agents/" + encodeURIComponent(lanaAgent || "") + "/workbench"}>
                Open settings
              </a>
            }
          />
        ) : null}
      </div>
    ) : null;

  const tray =
    items.length > 0 ? (
      <div ref={trayRef} className={"cga-tray" + (expanded ? " is-open" : "")}>
        <button
          type="button"
          className="cga-tray-head"
          aria-expanded={expanded}
          aria-controls={expanded ? listId : undefined}
          aria-label={expanded ? "Fold coding agents" : "Show coding agents"}
          onClick={() => setCodingAgentTrayOpen(chatId, !expanded)}
        >
          <Ic name="square-terminal" size={15} className="cga-tray-ico" />
          <span className="cga-tray-title">Coding agents</span>
          {parts.length ? <span className="cga-tray-sum">{parts.join(" · ")}</span> : null}
          {summary.needs ? (
            <span className="cga-tray-needs">
              <i aria-hidden="true" />
              {summary.needs} needs you
            </span>
          ) : null}
          <Ic name={expanded ? "chevron-down" : "chevron-up"} size={15} className="cga-tray-chev" />
        </button>
        {expanded ? (
          <div className="cga-tray-body" id={listId}>
            {topBanners}
            <div
              className="cga-tray-list"
              role="list"
              aria-label="Coding agents"
              onKeyDown={handleListKeyDown}
            >
              {items.map((item) => {
                const meta = stateMeta(item.state);
                const canResumeHere = canResume(item);
                return (
                  <div key={item.id} className="cga-tray-item" role="listitem">
                    <div className="cga-row">
                      <button
                        type="button"
                        className="cga-row-open"
                        aria-label={
                          "Open " + item.name + ", " + codingAgentName(item.agent) + ", " + meta.label
                        }
                        onClick={() => openCodingAgent(chatId, item.id)}
                      >
                        <CodingAgentLogo agent={item.agent} size={26} />
                        <span className="cga-row-main">
                          <span className="cga-row-top">
                            <span className="cga-row-name">{item.name}</span>
                            <span className="cga-row-meta">
                              <span className="cga-row-agent">{codingAgentName(item.agent)}</span>
                              <span className="cga-row-sep" aria-hidden="true">·</span>
                              <CodingAgentBranch item={item} />
                            </span>
                          </span>
                          <span className="cga-row-now">{item.now || meta.label}</span>
                        </span>
                        <CodingAgentBadge state={item.state} />
                        {!canResumeHere ? <Ic name="chevron-right" size={15} className="cga-row-chev" /> : null}
                      </button>
                      {canResumeHere ? (
                        <button
                          type="button"
                          className="cga-row-resume"
                          disabled={resuming === item.id || !list.can_control}
                          onClick={() => void resume(item)}
                        >
                          {resuming === item.id ? "Resuming…" : "Resume"}
                        </button>
                      ) : null}
                    </div>
                    {item.error && item.state === "working" ? (
                      <p className="cga-row-error" role="alert">
                        {item.error}
                      </p>
                    ) : null}
                    {rowErrors[item.id] ? (
                      <p className="cga-row-error" role="alert">
                        {rowErrors[item.id]}
                      </p>
                    ) : null}
                  </div>
                );
              })}
            </div>
            {limitHit && expanded ? (
              <div className="cga-tray-banners is-bottom">
                <CodingAgentBanner
                  icon="gauge"
                  title={list.active + " of " + list.max_agents + " coding agents are at work"}
                  text={(lanaAgent || "Your Lana agent") + " waits until one is done, or you stop one."}
                />
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
    ) : null;

  const headline =
    agentSlot && items.length > 0
      ? createPortal(
          <button
            type="button"
            className="cga-head-btn"
            aria-label={items.length + (items.length === 1 ? " coding agent" : " coding agents")}
            onClick={() => {
              setCodingAgentTrayOpen(chatId, true);
              window.requestAnimationFrame(() => {
                trayRef.current?.scrollIntoView?.({ block: "nearest" });
              });
            }}
          >
            <Ic name="square-terminal" size={14} />
            <span>
              {items.length} coding {items.length === 1 ? "agent" : "agents"}
            </span>
            {summary.needs ? <i className="cga-head-dot" aria-hidden="true" /> : null}
          </button>,
          agentSlot
        )
      : null;

  const panel = snap.openId ? (
    <CodingAgentPanel chatId={chatId} lanaAgent={lanaAgent} phone={phone} />
  ) : null;

  return (
    <>
      {headline}
      <span ref={liveRef} className="sr" role="status" aria-live="polite" />
      {tray}
      {panel}
    </>
  );
}
