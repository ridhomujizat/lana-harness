import { useEffect, useState } from "react";
import { errorMessage, isErrorCode } from "../api/client";
import type { JobNoticePayload } from "../api/sessions";
import {
  answerCodingAgent,
  getCodingAgent,
  type CodingAgentAsk,
  type CodingAgentDetail,
  type CodingAgentItem,
  type CodingAgentLogEntry,
  type CodingAgentOption,
} from "../api/workbench-agents";
import { Badge } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { CodingAgentLogo } from "./coding-agent-parts";
import {
  answerClassText,
  clockTime,
  codingAgentName,
  optionNumber,
  optionWantsText,
  settledAskText,
  timeAgo,
} from "./coding-agent-model";
import {
  openCodingAgent,
  refreshCodingAgents,
  replaceCodingAgent,
  useCodingAgents,
} from "./coding-agent-store";
import { setPaneView } from "./workbench-chat-view";

/* Spec 101 API-WBA-009: the card in the chat for a coding agent's ask. The
   live list (API-WBA-004) draws it; once the ask is gone, the answer log
   (API-WBA-005) says who answered and what. */

export interface CodingAgentJobNoticeProps {
  job: JobNoticePayload;
  chatId: string;
  /* The Lana agent that runs this coding agent, for "postman-creater allowed". */
  lanaAgent?: string;
}

function reasonSentence(reason: string): string {
  const trimmed = reason.trim();
  if (!trimmed) {
    return "";
  }
  if (/^(it|they|the|a|an|you|this|that|not|of)\b/i.test(trimmed)) {
    return trimmed;
  }
  if (
    /^(is|are|was|were|has|have|had|does|do|did|can|could|will|would|should|must|cannot|needs?|wants?|publish(?:es)?|reads?|writes?|deletes?|changes?|runs?|installs?|reaches?|asks?|tries?|uses?|fails?|waits?|requires?|keeps?|makes?|sends?|opens?|creates?|posts?|copies?|moves?|removes?)\b/i.test(
      trimmed
    )
  ) {
    return "it " + trimmed;
  }
  return "of " + trimmed;
}

function noticeTitle(event: string): string {
  switch (event) {
    case "finished":
      return "Coding agent finished";
    case "failed":
      return "Coding agent failed";
    case "wake_limit":
      return "Coding agent still needs you";
    default:
      return "Coding agent";
  }
}

function SimpleNotice({ job, event }: { job: JobNoticePayload; event: string }) {
  const tone = event === "finished" ? "ok" : event === "failed" ? "err" : "wait";
  const icon = event === "finished" ? "circle-check" : event === "failed" ? "circle-x" : "bell";
  return (
    <div className={"job-notice tone-" + tone}>
      <div className="job-notice-row">
        <span className="job-notice-ico" aria-hidden="true">
          <Ic name={icon} size={14} />
        </span>
        <span className="job-notice-label">{job.label || noticeTitle(event)}</span>
        {job.command ? <span className="job-notice-title">{job.command}</span> : null}
      </div>
    </div>
  );
}

function AskCard({
  chatId,
  item,
  ask,
  label,
  lanaAgent,
  canControl,
}: {
  chatId: string;
  item: CodingAgentItem;
  ask: CodingAgentAsk;
  label: string;
  lanaAgent?: string;
  canControl: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [chosen, setChosen] = useState<CodingAgentOption | null>(null);
  const [freeText, setFreeText] = useState(false);
  const [reply, setReply] = useState("");

  async function send(input: { option?: string; text?: string }) {
    if (busy || !canControl) {
      return;
    }
    setBusy(true);
    setError("");
    try {
      const updated = await answerCodingAgent(chatId, item.id, { ask_id: ask.ask_id, ...input });
      replaceCodingAgent(chatId, updated);
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      if (isErrorCode(failure, "ask_gone")) {
        setError("That request was already answered or changed. The list is up to date.");
        refreshCodingAgents(chatId);
      } else if (isErrorCode(failure, "control_locked")) {
        setError("Control is locked on this device. Unlock to answer a coding agent.");
      } else if (isErrorCode(failure, "workbench_unavailable")) {
        setError("The Workbench is not running.");
      } else {
        setError(errorMessage(failure));
      }
    } finally {
      setBusy(false);
    }
  }

  function choose(option: CodingAgentOption) {
    if (busy) {
      return;
    }
    if (optionWantsText(option)) {
      setChosen(option);
      return;
    }
    void send({ option: option.key });
  }

  const agentName = codingAgentName(item.agent);
  const reason = ask.class === "heavy"
    ? "Passed to you because " + reasonSentence(ask.reason || "it needs your decision") + ". " +
      (lanaAgent || "Your Lana agent") + " may only answer light requests."
    : "Needs your answer: " + (ask.reason || "it is not a light request") + ".";
  const noOptions = ask.options.length === 0;
  const showReply = freeText || noOptions;
  const chosenNumber = chosen ? optionNumber(chosen, ask.options.findIndex((o) => o.key === chosen.key)) : "";

  return (
    <div
      className={"cga-card" + (ask.class === "heavy" ? " is-heavy" : "")}
      role="group"
      aria-label={ask.title || label || "Request from a coding agent"}
    >
      <div className="cga-card-head">
        <CodingAgentLogo agent={item.agent} size={26} />
        <div className="cga-card-headtext">
          <div className="cga-card-title">{ask.title || label || "Needs your answer"}</div>
          <div className="cga-card-sub">
            {item.name}
            {ask.asked_at ? " · " + timeAgo(ask.asked_at) : ""}
          </div>
        </div>
        <Badge tone="amber" dot>Needs you</Badge>
      </div>
      {ask.body ? <pre className="cga-card-cmd">{ask.body}</pre> : null}
      {ask.reason ? (
        <div className="cga-card-reason">
          <Ic name="shield-alert" size={13} />
          <span>{reason}</span>
        </div>
      ) : null}
      {ask.options.length ? (
        <div className="cga-card-opts">
          {ask.options.map((option, index) => (
            <button
              key={option.key + ":" + index}
              type="button"
              className={"cga-card-opt" + (index === 0 ? " is-first" : "") + (chosen?.key === option.key ? " is-chosen" : "")}
              disabled={busy || !canControl}
              aria-label={optionNumber(option, index) + ". " + option.label}
              onClick={() => choose(option)}
            >
              <kbd>{optionNumber(option, index)}</kbd>
              <span className="cga-card-opttext">
                <span>{option.label}</span>
                {option.description ? <small>{option.description}</small> : null}
              </span>
            </button>
          ))}
        </div>
      ) : null}
      {chosen ? (
        <div className="cga-card-reply">
          <label className="sr" htmlFor={"cga-reply-" + ask.ask_id}>
            {chosen.label}
          </label>
          <textarea
            id={"cga-reply-" + ask.ask_id}
            className="cga-card-input"
            rows={2}
            autoFocus
            disabled={busy || !canControl}
            placeholder={"Tell " + agentName + " what to do…"}
            value={reply}
            onChange={(event) => setReply(event.target.value)}
          />
          <div className="cga-card-replybar">
            <button
              type="button"
              className="cga-card-send"
              disabled={busy || !canControl || !reply.trim()}
              onClick={() => void send({ option: chosen.key, text: reply.trim() })}
            >
              {busy ? "Sending…" : "Send " + chosenNumber}
            </button>
            <button
              type="button"
              className="cga-card-cancel"
              disabled={busy}
              onClick={() => {
                setChosen(null);
                setReply("");
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      ) : null}
      {ask.kind === "question" && ask.options.length && !chosen ? (
        <button
          type="button"
          className="cga-card-write"
          disabled={busy || !canControl}
          onClick={() => setFreeText(true)}
        >
          Write your own answer
        </button>
      ) : null}
      {showReply && !chosen ? (
        <div className="cga-card-reply">
          <label className="sr" htmlFor={"cga-reply-" + ask.ask_id}>
            Your answer
          </label>
          <textarea
            id={"cga-reply-" + ask.ask_id}
            className="cga-card-input"
            rows={2}
            disabled={busy || !canControl}
            placeholder={ask.kind === "question" ? "Write your answer…" : "Your answer to " + agentName + "…"}
            value={reply}
            onChange={(event) => setReply(event.target.value)}
          />
          <div className="cga-card-replybar">
            <button
              type="button"
              className="cga-card-send"
              disabled={busy || !canControl || !reply.trim()}
              onClick={() => void send({ text: reply.trim() })}
            >
              {busy ? "Sending…" : "Send answer"}
            </button>
            {noOptions && ask.kind !== "question" ? (
              <button
                type="button"
                className="cga-link-btn"
                onClick={() => {
                  if (item.workbench_session) {
                    setPaneView(item.workbench_session, "terminal");
                  }
                  openCodingAgent(chatId, item.id);
                }}
              >
                <Ic name="square-terminal" size={13} />
                <span>Open terminal</span>
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
      {error ? (
        <p className="cga-card-error" role="alert">
          {error}
        </p>
      ) : null}
      {!canControl ? <p className="cga-card-error">Control is locked on this device.</p> : null}
      <div className="cga-card-foot">
        <span>{item.name} waits. The other agents go on.</span>
        <button
          type="button"
          className="cga-card-open"
          onClick={() => openCodingAgent(chatId, item.id)}
        >
          <Ic name="arrow-up-right" size={12} />
          Open {agentName}
        </button>
      </div>
    </div>
  );
}

function SettledCard({
  chatId,
  item,
  label,
  entry,
  lanaAgent,
}: {
  chatId: string;
  item?: CodingAgentItem;
  label: string;
  entry: CodingAgentLogEntry | null;
  lanaAgent?: string;
}) {
  const agentName = item ? codingAgentName(item.agent) : "";
  return (
    <div className="cga-card is-answered" role="group" aria-label={label || "Request settled"}>
      <div className="cga-card-head">
        {item ? (
          <CodingAgentLogo agent={item.agent} size={24} />
        ) : (
          <span className="cga-card-ico" aria-hidden="true">
            <Ic name="circle-check" size={15} />
          </span>
        )}
        <div className="cga-card-headtext">
          <div className="cga-card-title">{label || "Request settled"}</div>
          <div className="cga-card-sub">
            {item?.name || ""}
            {entry?.at ? (item?.name ? " · " : "") + clockTime(entry.at) : ""}
          </div>
        </div>
        {item ? (
          <button
            type="button"
            className="cga-card-open"
            onClick={() => openCodingAgent(chatId, item.id)}
          >
            <Ic name="arrow-up-right" size={12} />
            Open {agentName}
          </button>
        ) : null}
      </div>
      <div className="cga-card-settled">
        <Ic name={entry?.by === "owner" ? "user" : "shield-check"} size={14} />
        <span>{settledAskText(entry, lanaAgent)}</span>
        {entry ? <em>{answerClassText(entry)}</em> : null}
      </div>
    </div>
  );
}

function AskNoticeEntry({
  job,
  chatId,
  lanaAgent,
  agentId,
  askId,
}: {
  job: JobNoticePayload;
  chatId: string;
  lanaAgent?: string;
  agentId: string;
  askId: string;
}) {
  const snap = useCodingAgents(chatId);
  const item = snap.list?.items.find((entry) => entry.id === agentId);
  const askOpen = Boolean(item && item.ask && askId && item.ask.ask_id === askId) ? item!.ask! : null;

  const [detail, setDetail] = useState<CodingAgentDetail | null>(null);
  const [detailKey, setDetailKey] = useState("");
  const key = chatId + "\0" + agentId + "\0" + askId;

  useEffect(() => {
    if (!chatId || !agentId || !askId || askOpen || !snap.loaded || detailKey === key) {
      return undefined;
    }
    let alive = true;
    Promise.resolve(getCodingAgent(chatId, agentId)).then(
      (next) => {
        if (alive) {
          setDetail(next ?? null);
          setDetailKey(key);
        }
      },
      () => {
        if (alive) {
          setDetail(null);
          setDetailKey(key);
        }
      }
    );
    return () => {
      alive = false;
    };
  }, [chatId, agentId, askId, askOpen, snap.loaded, detailKey, key]);

  if (askOpen && item) {
    return (
      <AskCard
        key={askOpen.ask_id}
        chatId={chatId}
        item={item}
        ask={askOpen}
        label={job.label || ""}
        lanaAgent={lanaAgent}
        canControl={snap.list?.can_control === true}
      />
    );
  }
  if (!snap.loaded || !snap.list || detailKey !== key || !detail) {
    return <SimpleNotice job={job} event="ask" />;
  }
  const entry = detail && detail.log
    ? detail.log.find((row) => row.ask_id === askId) || null
    : null;
  return (
    <SettledCard
      chatId={chatId}
      item={item}
      label={job.label || ""}
      entry={entry}
      lanaAgent={lanaAgent}
    />
  );
}

export function CodingAgentJobNotice({ job, chatId, lanaAgent }: CodingAgentJobNoticeProps) {
  const agents = job.agents && job.agents.length ? job.agents : undefined;
  const asks = agents ? agents.filter((entry) => entry.event === "ask" && Boolean(entry.ask_id)) : [];
  if (!asks.length) {
    const primary = agents?.[0];
    return <SimpleNotice job={job} event={primary?.event || ""} />;
  }
  const others = agents ? agents.filter((entry) => !(entry.event === "ask" && Boolean(entry.ask_id))) : [];
  return (
    <div className="cga-notice-stack">
      {others.length ? <SimpleNotice job={job} event={others[0]?.event || ""} /> : null}
      {asks.map((entry) => (
        <AskNoticeEntry
          key={(entry.id || job.id || "") + ":" + entry.ask_id}
          job={job}
          chatId={chatId}
          lanaAgent={lanaAgent}
          agentId={entry.id || job.id || ""}
          askId={entry.ask_id || ""}
        />
      ))}
    </div>
  );
}
