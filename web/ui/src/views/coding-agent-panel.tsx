import { useEffect, useId, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { errorMessage, isErrorCode } from "../api/client";
import { restartWorkbenchCore } from "../api/workbench";
import type { WorkbenchSession } from "../api/workbench";
import {
  getCodingAgent,
  resumeCodingAgent,
  stopCodingAgent,
  type CodingAgentDetail,
  type CodingAgentItem,
  type CodingAgentsList,
} from "../api/workbench-agents";
import { Menu, MenuItem, MenuSeparator, Seg } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { ChatPane } from "./workbench-chat";
import { TermPane } from "./workbench-term";
import { TermKeyBar, useTermKeys } from "./workbench-keybar";
import { setPaneView, usePaneView, type PaneView } from "./workbench-chat-view";
import {
  CodingAgentBadge,
  CodingAgentBanner,
  CodingAgentBranch,
  CodingAgentLogo,
  useIsPhoneView,
} from "./coding-agent-parts";
import {
  answerClassText,
  answerTextOf,
  answerWho,
  clockTime,
  codingAgentName,
  isActiveState,
  shortFolder,
  sortCodingAgents,
  stateMeta,
  workbenchAgentLabel,
} from "./coding-agent-model";
import {
  closeCodingAgent,
  openCodingAgent,
  refreshCodingAgents,
  replaceCodingAgent,
  useCodingAgents,
} from "./coding-agent-store";

/* Spec 101 REQ-WBA-062/063: the panel for one coding agent, docked on the
   right on a desktop and full screen on a phone. Chat and Terminal show the
   same Workbench session through the existing ChatPane and TermPane. */

function workbenchSessionFor(item: CodingAgentItem): WorkbenchSession {
  return {
    id: item.workbench_session,
    title: item.name,
    command: [],
    dir: item.folder,
    cwd: item.folder,
    labels: {},
    pid: 0,
    created: item.started_at,
    cols: 0,
    rows: 0,
    program: codingAgentName(item.agent),
    state: item.state === "failed" || item.state === "stopped" ? "exited" : "working",
    exit_code: 0,
    needs_you: item.state === "needs_owner",
    last_output: "",
    attached: 0,
    agent: workbenchAgentLabel(item.agent),
  };
}

function errorText(failure: unknown, folder: string): string {
  if (isErrorCode(failure, "limit_reached")) {
    return "All coding agent places are at work. Wait for one to finish, or stop one.";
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
  if (isErrorCode(failure, "not_found")) {
    return "This coding agent is no longer here.";
  }
  return errorMessage(failure);
}

function AnswersView({
  item,
  detail,
  error,
  lanaAgent,
  onClose,
}: {
  item: CodingAgentItem;
  detail: CodingAgentDetail | null;
  error: string;
  lanaAgent?: string;
  onClose: () => void;
}) {
  const log = detail ? detail.log : [];
  return (
    <div className="cga-answers">
      <div className="cga-answers-head">
        <button type="button" className="cga-icon-btn" aria-label="Back to the agent" onClick={onClose}>
          <Ic name="chevron-left" size={16} />
        </button>
        <div className="cga-answers-headtext">
          <div className="cga-answers-title">Answers</div>
          <div className="cga-answers-sub">{item.name}</div>
        </div>
      </div>
      {error ? (
        <p className="cga-card-error" role="alert">
          {error}
        </p>
      ) : null}
      {!detail && !error ? <p className="cga-answers-empty">Loading answers…</p> : null}
      {detail && log.length === 0 ? <p className="cga-answers-empty">No answers yet.</p> : null}
      {log.length > 0 ? (
        <div className="cga-answers-card" role="table" aria-label={"Answers for " + item.name}>
          {log.map((entry, index) => {
            const who = answerWho(entry, lanaAgent);
            const asked = entry.asked || "";
            return (
              <div className="cga-answer-row" role="row" key={entry.ask_id + ":" + index}>
                <span className="cga-answer-time" role="cell">
                  {clockTime(entry.at)}
                </span>
                <span className={"cga-answer-who is-" + who.kind} role="cell">
                  <Ic
                    name={who.kind === "owner" ? "user" : who.kind === "terminal" ? "square-terminal" : "shield-check"}
                    size={13}
                  />
                  <span>{who.label}</span>
                </span>
                <span className="cga-answer-asked" role="cell" data-tip={asked}>
                  <code>{asked}</code>
                </span>
                <span className="cga-answer-what" role="cell">
                  <span>{answerTextOf(entry)}</span>
                  <em>{answerClassText(entry)}</em>
                </span>
              </div>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}

function limitReached(list: CodingAgentsList): boolean {
  return list.max_agents > 0 && list.active >= list.max_agents;
}

export function CodingAgentPanel({
  chatId,
  lanaAgent,
  phone: phoneProp,
}: {
  chatId: string;
  lanaAgent?: string;
  phone?: boolean;
}) {
  const snap = useCodingAgents(chatId);
  const phone = useIsPhoneView(phoneProp);
  const menuRef = useRef<HTMLButtonElement>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");
  const [coreBusy, setCoreBusy] = useState(false);
  const [answersId, setAnswersId] = useState("");
  const [detailState, setDetailState] = useState<{
    key: string;
    detail: CodingAgentDetail | null;
    error: string;
  }>({ key: "", detail: null, error: "" });
  const titleId = useId();

  const list = snap.list;
  const item = list && snap.openId ? list.items.find((entry) => entry.id === snap.openId) : undefined;
  const ws = item && item.workbench_session ? item.workbench_session : "";
  const view = usePaneView(ws, phone);
  const terminalActive = !!item && view === "terminal" && answersId !== (item ? item.id : "");
  const keys = useTermKeys(terminalActive && phone && Boolean(list && list.can_control));

  const answersOpen = Boolean(item && answersId === item.id);
  const detailKey = item ? chatId + "\0" + item.id : "";
  const itemId = item ? item.id : "";
  const itemAnswers = item ? item.answers : 0;

  useEffect(() => {
    if (!chatId || !itemId) {
      return undefined;
    }
    const key = chatId + "\0" + itemId;
    let alive = true;
    Promise.resolve(getCodingAgent(chatId, itemId)).then(
      (next) => {
        if (alive && next) {
          setDetailState({ key, detail: next, error: "" });
        }
      },
      (failure: unknown) => {
        if (alive) {
          setDetailState((prev) => ({
            key,
            detail: prev.key === key ? prev.detail : null,
            error: errorMessage(failure),
          }));
        }
      }
    );
    return () => {
      alive = false;
    };
  }, [chatId, itemId, itemAnswers, answersOpen]);

  const activeDetail = detailState.key === detailKey ? detailState.detail : null;
  const detailError = detailState.key === detailKey ? detailState.error : "";

  useEffect(() => {
    if (!item && snap.loaded && snap.openId) {
      closeCodingAgent(chatId);
    }
  }, [item, snap.loaded, snap.openId, chatId]);

  if (!list || !item) {
    return null;
  }

  const canControl = list.can_control;
  const active = isActiveState(item.state);
  const canStop = active || item.state === "done";
  const canResume = item.state === "failed" || item.state === "stopped" || item.can_resume;
  const readOnly = !canControl || item.state === "failed" || item.state === "stopped";
  const agentName = codingAgentName(item.agent);
  const isDsh = workbenchAgentLabel(item.agent) === "dsh";
  const answersCount = item.answers;
  const sortedItems = sortCodingAgents(list.items);

  async function stop() {
    if (busy || !canControl) {
      return;
    }
    setBusy(true);
    setActionError("");
    try {
      const updated = await stopCodingAgent(chatId, item!.id);
      replaceCodingAgent(chatId, updated);
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      setActionError(errorText(failure, item!.folder));
    } finally {
      setBusy(false);
    }
  }

  async function resume() {
    if (busy || !canControl) {
      return;
    }
    setBusy(true);
    setActionError("");
    try {
      const updated = await resumeCodingAgent(chatId, item!.id);
      replaceCodingAgent(chatId, updated);
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      setActionError(errorText(failure, item!.folder));
    } finally {
      setBusy(false);
    }
  }

  async function startCore() {
    if (coreBusy) {
      return;
    }
    setCoreBusy(true);
    setActionError("");
    try {
      await restartWorkbenchCore();
      refreshCodingAgents(chatId);
    } catch (failure: unknown) {
      setActionError(errorText(failure, item!.folder));
    } finally {
      setCoreBusy(false);
    }
  }

  function openWorkbench() {
    window.location.hash = "#/workbench?session=" + encodeURIComponent(item!.workbench_session);
  }

  function switchAgent(nextId: string) {
    if (nextId !== item!.id) {
      setAnswersId("");
      setActionError("");
      openCodingAgent(chatId, nextId);
    }
  }

  function toggleAnswers() {
    setAnswersId(answersOpen ? "" : item!.id);
  }

  function handleAgentTabsKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight" && event.key !== "Home" && event.key !== "End") {
      return;
    }
    if (sortedItems.length < 2) {
      return;
    }
    event.preventDefault();
    const index = sortedItems.findIndex((other) => other.id === item!.id);
    let next = index < 0 ? 0 : index;
    if (event.key === "ArrowRight") {
      next = (next + 1) % sortedItems.length;
    } else if (event.key === "ArrowLeft") {
      next = (next - 1 + sortedItems.length) % sortedItems.length;
    } else if (event.key === "Home") {
      next = 0;
    } else {
      next = sortedItems.length - 1;
    }
    const picked = sortedItems[next];
    if (picked) {
      switchAgent(picked.id);
      const buttons = event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]');
      buttons[next]?.focus();
    }
  }

  function handleViewSegKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight" && event.key !== "Home" && event.key !== "End") {
      return;
    }
    event.preventDefault();
    const views: PaneView[] = ["chat", "terminal"];
    const index = views.indexOf(view);
    let next = index < 0 ? 0 : index;
    if (event.key === "ArrowRight") {
      next = (next + 1) % views.length;
    } else if (event.key === "ArrowLeft") {
      next = (next - 1 + views.length) % views.length;
    } else if (event.key === "Home") {
      next = 0;
    } else {
      next = views.length - 1;
    }
    const picked = views[next]!;
    setPaneView(ws, picked);
    if (answersOpen) {
      setAnswersId("");
    }
    const buttons = event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]');
    buttons[next]?.focus();
  }

  const lockedBanner = !canControl ? (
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
  ) : null;

  const coreBanner = list.core === "stopped" ? (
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
  ) : null;

  const folderError = item.error === "folder_not_allowed" || actionError.includes("not an allowed folder");
  const folderBanner = folderError ? (
    <CodingAgentBanner
      icon="folder-x"
      tone="red"
      title={(shortFolder(item.folder) || "This folder") + " is not an allowed folder"}
      text="Add it in the Workbench tab of this agent."
      action={
        <a className="cga-link-btn" href={"#/agents/" + encodeURIComponent(lanaAgent || "") + "/workbench"}>
          Open settings
        </a>
      }
    />
  ) : null;

  const overlapError = Boolean(item.error) && !folderError && item.state === "working";
  const overlapBanner = overlapError ? (
    <CodingAgentBanner
      icon="triangle-alert"
      tone="amber"
      title="Another coding agent is working in this folder"
      text={item.error}
    />
  ) : null;

  const limitBanner = limitReached(list) ? (
    <CodingAgentBanner
      icon="gauge"
      title={list.active + " of " + list.max_agents + " coding agents are at work"}
      text={(lanaAgent || "Your Lana agent") + " waits until one is done, or you stop one."}
    />
  ) : null;

  const errorBanner = actionError && !folderError ? (
    <CodingAgentBanner icon="triangle-alert" title="That did not work" text={actionError} tone="red" />
  ) : null;

  const banners = (
    <>
      {lockedBanner}
      {coreBanner}
      {folderBanner}
      {overlapBanner}
      {errorBanner}
      {!phone ? limitBanner : null}
    </>
  );
  const hasBanners = !canControl || list.core === "stopped" || folderError || Boolean(overlapError) || Boolean(actionError) || (!phone && limitReached(list));

  const seg = (
    <Seg
      className="cga-view-seg"
      aria-label="Coding agent view"
      value={view}
      onKeyDown={handleViewSegKeyDown}
      onChange={(value) => {
        setPaneView(ws, value as PaneView);
        if (answersOpen) {
          setAnswersId("");
        }
      }}
      options={[
        { value: "chat", label: "Chat", icon: "message-square" },
        { value: "terminal", label: "Terminal", icon: "square-terminal" },
      ]}
    />
  );

  const content = (
    <aside
      className={"cga-panel" + (phone ? " is-phone" : "")}
      role="dialog"
      aria-modal={phone ? true : undefined}
      aria-labelledby={titleId}
    >
      <header className={"cga-panel-head" + (phone ? " is-phone" : "")}>
        {phone ? (
          <button type="button" className="cga-icon-btn cga-back" aria-label="Back" onClick={() => closeCodingAgent(chatId)}>
            <Ic name="chevron-left" size={19} />
          </button>
        ) : null}
        <CodingAgentLogo agent={item.agent} size={phone ? 26 : 34} />
        <div className="cga-panel-titlewrap">
          <div className="cga-panel-title" id={titleId}>
            {item.name}
          </div>
          <div className="cga-panel-sub">
            {phone ? (
              <>
                <CodingAgentBadge state={item.state} />
                <span className="cga-panel-agent">{agentName}</span>
              </>
            ) : (
              <>
                <span className="cga-panel-agent">{agentName}</span>
                <CodingAgentBranch item={item} />
              </>
            )}
          </div>
        </div>
        <div className="cga-panel-actions">
          {phone ? (
            <>
              {canStop ? (
                <button
                  type="button"
                  className="cga-icon-btn cga-stop-ico"
                  aria-label="Stop"
                  data-tip="Stop"
                  disabled={!canControl || busy}
                  onClick={() => void stop()}
                >
                  <Ic name="square" size={14} />
                </button>
              ) : null}
              {canResume ? (
                <button
                  type="button"
                  className="cga-icon-btn cga-resume-ico"
                  aria-label="Resume"
                  data-tip="Resume"
                  disabled={!canControl || busy}
                  onClick={() => void resume()}
                >
                  <Ic name="play" size={14} />
                </button>
              ) : null}
              <button
                ref={menuRef}
                type="button"
                className="cga-icon-btn"
                aria-label="More actions"
                aria-haspopup="menu"
                aria-expanded={menuOpen}
                onClick={() => setMenuOpen((value) => !value)}
              >
                <Ic name="ellipsis" size={17} />
              </button>
              <Menu
                anchorRef={menuRef}
                open={menuOpen}
                onClose={() => setMenuOpen(false)}
                align="end"
                className="cga-menu"
              >
                <MenuItem
                  icon="arrow-up-right"
                  onClick={() => {
                    setMenuOpen(false);
                    openWorkbench();
                  }}
                >
                  Open in Workbench
                </MenuItem>
                {canStop ? (
                  <MenuItem
                    icon="square"
                    disabled={!canControl || busy}
                    onClick={() => {
                      setMenuOpen(false);
                      void stop();
                    }}
                  >
                    Stop
                  </MenuItem>
                ) : null}
                {canResume ? (
                  <MenuItem
                    icon="play"
                    disabled={!canControl || busy}
                    onClick={() => {
                      setMenuOpen(false);
                      void resume();
                    }}
                  >
                    Resume
                  </MenuItem>
                ) : null}
                <MenuSeparator />
                <MenuItem
                  icon="shield-check"
                  onClick={() => {
                    setMenuOpen(false);
                    toggleAnswers();
                  }}
                >
                  Answers {answersCount}
                </MenuItem>
                {sortedItems.length > 1 ? (
                  <>
                    <MenuSeparator />
                    {sortedItems.map((other) => (
                      <MenuItem
                        key={other.id}
                        checked={other.id === item.id}
                        onClick={() => {
                          setMenuOpen(false);
                          switchAgent(other.id);
                        }}
                      >
                        {other.name} · {stateMeta(other.state).label}
                      </MenuItem>
                    ))}
                  </>
                ) : null}
              </Menu>
            </>
          ) : (
            <>
              {canStop ? (
                <button
                  type="button"
                  className="cga-stop-btn"
                  disabled={!canControl || busy}
                  onClick={() => void stop()}
                >
                  <Ic name="square" size={11} />
                  {busy ? "Stopping…" : "Stop"}
                </button>
              ) : null}
              {canResume ? (
                <button
                  type="button"
                  className="cga-resume-btn"
                  disabled={!canControl || busy}
                  onClick={() => void resume()}
                >
                  <Ic name="play" size={12} />
                  {busy ? "Resuming…" : "Resume"}
                </button>
              ) : null}
              <a
                className="cga-btn"
                href={"#/workbench?session=" + encodeURIComponent(item.workbench_session)}
                onClick={(event) => {
                  event.preventDefault();
                  openWorkbench();
                }}
              >
                <Ic name="arrow-up-right" size={13} />
                Open in Workbench
              </a>
              <button
                type="button"
                className="cga-icon-btn"
                aria-label="Close"
                data-tip="Close"
                onClick={() => closeCodingAgent(chatId)}
              >
                <Ic name="x" size={15} />
              </button>
            </>
          )}
        </div>
      </header>

      {!phone && sortedItems.length > 1 ? (
        <div
          className="cga-tabs"
          role="tablist"
          aria-label="Coding agents in this chat"
          onKeyDown={handleAgentTabsKeyDown}
        >
          {sortedItems.map((other) => (
            <button
              key={other.id}
              type="button"
              role="tab"
              tabIndex={other.id === item.id ? 0 : -1}
              aria-selected={other.id === item.id}
              className={"cga-tab" + (other.id === item.id ? " is-active" : "")}
              data-tip={other.name}
              onClick={() => switchAgent(other.id)}
            >
              <CodingAgentLogo agent={other.agent} size={16} />
              <span className="cga-tab-name">{other.name}</span>
              <i className="cga-tab-dot" style={{ background: stateMeta(other.state).dot }} aria-hidden="true" />
            </button>
          ))}
        </div>
      ) : null}

      <div className="cga-toolbar">
        {seg}
        {!phone ? <CodingAgentBadge state={item.state} /> : null}
        <button
          type="button"
          className={"cga-answers-btn" + (answersOpen ? " is-open" : "")}
          aria-expanded={answersOpen}
          onClick={toggleAnswers}
        >
          <Ic name="shield-check" size={14} />
          <span>Answers</span>{" "}
          <span className="cga-answers-count">{answersCount}</span>
        </button>
      </div>

      {hasBanners ? <div className="cga-banners">{banners}</div> : null}

      <div className="cga-panel-body">
        {answersOpen ? (
          <AnswersView
            item={item}
            detail={activeDetail}
            error={detailError}
            lanaAgent={lanaAgent}
            onClose={() => setAnswersId("")}
          />
        ) : view === "chat" ? (
          <div className="cga-chat-host">
            <ChatPane
              key={ws}
              sessionId={ws}
              session={workbenchSessionFor(item)}
              active={!answersOpen && !!ws}
              readOnly={readOnly}
              compact={phone}
              focused={!phone}
              controlledBy={lanaAgent || "Lana"}
              assignment={activeDetail?.assignment}
              answerLog={activeDetail?.log}
              onOpenTerminal={() => setPaneView(ws, "terminal")}
            />
          </div>
        ) : (
          <>
            <div className="cga-term-host">
              <TermPane
                key={ws + ":" + (canControl ? "control" : "view") + ":" + item.state}
                sessionId={ws}
                mode={readOnly ? "view" : "control"}
                pid={0}
                focused={!phone}
                sendRef={keys.sendRef}
                transformRef={keys.transformRef}
                keyboardRef={keys.keyboardRef}
                onControlLost={() => refreshCodingAgents(chatId)}
              />
            </div>
            {!phone || isDsh ? (
              <div className="cga-term-note">
                <Ic name="info" size={13} />
                <span>
                  {isDsh
                    ? phone
                      ? "Simple terminal view by Lana (dsh has no terminal UI of its own)."
                      : "Simple terminal view by Lana — same session as Chat. Type here, or switch back at any time."
                    : "Same session as Chat. Type here, or switch back at any time."}
                </span>
              </div>
            ) : null}
          </>
        )}
      </div>

      {phone && view === "terminal" && !answersOpen && canControl && item.state !== "failed" && item.state !== "stopped" ? (
        <TermKeyBar
          className="cga-keybar"
          ctrl={keys.ctrl}
          onKey={keys.key}
          keyboard={false}
          onToggleKeyboard={() => keys.keyboardRef.current?.focus()}
        />
      ) : null}
    </aside>
  );

  if (typeof document === "undefined") {
    return content;
  }
  return createPortal(content, document.body);
}
