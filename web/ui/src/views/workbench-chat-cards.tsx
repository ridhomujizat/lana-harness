import { useState } from "react";
import { Ic } from "../ui/icons";
import { Markdown } from "../lib/markdown";
import type { ChatDialog, ChatItem } from "../api/workbench-chat";
import { useChatAgent } from "./workbench-chat-agent";

/* Spec 71 REQ-WC-054: the cards that answer Claude Code from the chat. The
   options come from the pane's screen (the daemon's mirror); clicking one
   sends its key to the terminal. Plain elements, not the agent chat
   components (owner decision 3). */

export interface CardActions {
  keys: (keys: string[]) => void;
  option?: (index: number) => void;
  openTerminal: () => void;
  disabled?: boolean;
}

/* Claude Code dialogs are lists with a ❯ cursor: picking option i moves the
   cursor with the arrow keys from the selected one and presses Enter. */
export function pickKeys(dialog: ChatDialog | null | undefined, index: number, after: string[] = ["enter"]): string[] {
  const from = Math.max(0, dialog?.options.findIndex((o) => o.selected) ?? 0);
  const delta = index - from;
  const moves = Array.from({ length: Math.abs(delta) }, () => (delta > 0 ? "down" : "up"));
  return [...moves, ...after];
}

function OpenTerminal({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className="wbc-link" onClick={onClick}>
      Open terminal <Ic name="external-link" size={13} />
    </button>
  );
}

function OptionList({ dialog, actions, tone }: { dialog: ChatDialog; actions: CardActions; tone: "amber" | "blue" }) {
  const agent = useChatAgent();
  return (
    <div className="wbc-options">
      {dialog.options.map((o, i) => (
        <button
          key={o.key + ":" + i}
          type="button"
          className={"wbc-option wbc-option-" + tone + (o.selected ? " is-selected" : "")}
          disabled={actions.disabled}
          onClick={() => (agent.id === "codex" && actions.option ? actions.option(i) : actions.keys(pickKeys(dialog, i)))}
        >
          <kbd>{o.key}</kbd>
          <span>{o.label}</span>
        </button>
      ))}
    </div>
  );
}

/* A permission prompt ("Do you want to proceed?"): the pending tool's command
   from the transcript when there is one, else the dialog's own lines. */
export function PermissionCard({ dialog, pending, actions }: { dialog: ChatDialog; pending?: ChatItem; actions: CardActions }) {
  const agent = useChatAgent();
  const command = pending?.summary?.target || "";
  /* The text under the title says what the answer is about (the folder to
     trust); with a tool call, the card already names it. */
  const lines = command ? [] : [...dialog.lines, ...(pending ? [] : dialog.body ?? [])].filter((l) => l.trim());
  const verb = pending?.name || dialog.lines[0] || "";
  return (
    <div className="wbc-card wbc-card-amber" role="group" aria-label={agent.name + " needs permission"}>
      <div className="wbc-card-head">
        <Ic name="triangle-alert" size={15} />
        <div>
          <div className="wbc-card-title">{pending ? agent.name + " wants to use " + (pending.name || "a tool") : dialog.title || agent.name + " needs you"}</div>
          {pending ? <div className="wbc-card-sub">{verb}</div> : null}
        </div>
      </div>
      {command ? <pre className="wbc-command">{command}</pre> : null}
      {lines.length ? (
        <pre className="wbc-command">{lines.join("\n")}</pre>
      ) : null}
      {pending ? <div className="wbc-card-q">{dialog.title}</div> : null}
      {dialog.options.length ? (
        <OptionList dialog={dialog} actions={actions} tone="amber" />
      ) : null}
      <div className="wbc-card-foot">
        <span>{dialog.options.length ? "Options read from the terminal screen · click to answer" : "These options could not be read from the screen."}</span>
        <OpenTerminal onClick={actions.openTerminal} />
      </div>
    </div>
  );
}

/* Claude is blocked but nothing could be parsed (REQ-WC-058). */
export function FallbackCard({ actions }: { actions: CardActions }) {
  const agent = useChatAgent();
  return (
    <div className="wbc-card wbc-card-amber">
      <div className="wbc-card-head">
        <Ic name="triangle-alert" size={15} />
        <div>
          <div className="wbc-card-title">{agent.name} is waiting for an answer in the terminal</div>
          <div className="wbc-card-text">This dialog can't be read from the screen. Answer it in the terminal.</div>
        </div>
      </div>
      <div className="wbc-card-actions">
        <button type="button" className="wbc-btn wbc-btn-primary" onClick={actions.openTerminal}>
          <Ic name="square-terminal" size={14} /> Open terminal
        </button>
      </div>
    </div>
  );
}

/* AskUserQuestion (decision 7): tabs per question, radio or checkbox options
   from the transcript, an Other row. A choice sends the option's number;
   Next / Submit sends Enter, Skip sends Esc. */
export function QuestionCard({ item, dialog, actions }: { item: ChatItem; dialog?: ChatDialog | null; actions: CardActions }) {
  const agent = useChatAgent();
  const questions = item.questions ?? [];
  const [tab, setTab] = useState(0);
  const [picked, setPicked] = useState<Record<number, number[]>>({});
  const [other, setOther] = useState("");
  const q = questions[Math.min(tab, questions.length - 1)];
  if (!q) return null;
  const chosen = picked[tab] ?? [];
  /* The screen's option for a transcript option: same label, else the same
     position. */
  const screenIndex = (label: string, i: number) => {
    const at = dialog?.options.findIndex((o) => o.label.trim().toLowerCase() === label.trim().toLowerCase()) ?? -1;
    return at >= 0 ? at : i;
  };
  const choose = (i: number) => {
    const next = q.multi_select ? (chosen.includes(i) ? chosen.filter((x) => x !== i) : [...chosen, i]) : [i];
    setPicked({ ...picked, [tab]: next });
    actions.keys(pickKeys(dialog, screenIndex(q.options[i]!.label, i)));
    if (!q.multi_select && tab < questions.length - 1) setTab(tab + 1);
  };
  const sendOther = () => {
    const text = other.trim();
    if (!text) return;
    const typeAt = dialog?.options.findIndex((o) => /^type something/i.test(o.label)) ?? -1;
    actions.keys(pickKeys(dialog, typeAt >= 0 ? typeAt : q.options.length, ["text:" + text.slice(0, 200), "enter"]));
    setOther("");
  };
  return (
    <div className="wbc-card wbc-card-ask" role="group" aria-label={agent.name + " asks"}>
      <div className="wbc-card-head">
        <Ic name="message-square" size={15} />
        <div className="wbc-card-title">{agent.name} asks</div>
        <span className="wb-spacer" />
        {questions.length > 1 ? (
          <div className="wbc-tabs" role="tablist">
            {questions.map((qq, i) => (
              <button
                key={i}
                type="button"
                role="tab"
                aria-selected={i === tab}
                className={i === tab ? "is-active" : ""}
                disabled={actions.disabled}
                onClick={() => {
                  if (i === tab) return;
                  actions.keys(tabKeys(tab, i));
                  setTab(i);
                }}
              >
                {qq.header || "Question " + (i + 1)}
                {picked[i]?.length ? <Ic name="check" size={12} /> : null}
              </button>
            ))}
          </div>
        ) : null}
      </div>
      <div className="wbc-q-title">{q.question}</div>
      <div className="wbc-q-hint">{q.multi_select ? "Pick any" : "Pick one"}</div>
      <div className="wbc-q-options">
        {q.options.map((o, i) => {
          const on = chosen.includes(i);
          return (
            <button key={i} type="button" className={"wbc-q-option" + (on ? " is-on" : "")} disabled={actions.disabled} onClick={() => choose(i)}>
              <span className={q.multi_select ? "wbc-check" : "wbc-radio"} aria-hidden="true">
                {on ? (q.multi_select ? <Ic name="check" size={11} /> : <i />) : null}
              </span>
              <span className="wbc-q-body">
                <span className="wbc-q-label">
                  {o.label.replace(/\s*\(Recommended\)\s*$/i, "")}
                  {/\(Recommended\)\s*$/i.test(o.label) ? <em className="wbc-tag">Recommended</em> : null}
                </span>
                {o.description ? <span className="wbc-q-desc">{o.description}</span> : null}
              </span>
            </button>
          );
        })}
        <div className="wbc-q-option is-other">
          <span className="wbc-radio" aria-hidden="true" />
          <span className="wbc-q-label">Other:</span>
          <input
            value={other}
            placeholder="type your own answer…"
            disabled={actions.disabled}
            onChange={(e) => setOther(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                sendOther();
              }
            }}
          />
        </div>
      </div>
      <div className="wbc-card-foot">
        <span>
          {questions.length > 1 ? tab + 1 + "/" + questions.length + " · " : ""}
          {dialog?.options.length ? "Answers go to the terminal as keys" : "Read from the transcript"} · Skip = Esc
        </span>
        <span className="wbc-card-btns">
          <button type="button" className="wbc-btn" disabled={actions.disabled} onClick={() => actions.keys(["esc"])}>
            Skip
          </button>
          <button
            type="button"
            className="wbc-btn wbc-btn-primary"
            disabled={actions.disabled}
            onClick={() => {
              /* Enter on a checkbox list ticks the option under the cursor,
                 so a multi-select question moves on with → instead. */
              if (q.multi_select) {
                actions.keys(["right"]);
                if (tab < questions.length - 1) setTab(tab + 1);
              } else actions.keys(["enter"]);
            }}
          >
            {tab >= questions.length - 1 && !q.multi_select ? "Submit" : "Next"}
          </button>
        </span>
      </div>
    </div>
  );
}

/* ExitPlanMode (decision 7): the plan from the transcript as markdown, the
   approval options from the screen, and a feedback field. */
export function PlanCard({ item, dialog, actions }: { item: ChatItem; dialog?: ChatDialog | null; actions: CardActions }) {
  const [open, setOpen] = useState(false);
  const [feedback, setFeedback] = useState("");
  const pending = item.state === "pending";
  const lines = (item.plan || "").split("\n");
  const long = lines.length > 14;
  const shown = open || !long ? item.plan || "" : lines.slice(0, 14).join("\n");
  /* "Tell Claude what to change" (or the last option) takes the feedback. */
  const changeAt = dialog ? Math.max(0, dialog.options.findIndex((o) => /change|keep planning|^no\b/i.test(o.label))) : -1;
  const last = dialog?.options[changeAt >= 0 ? changeAt : dialog.options.length - 1];
  return (
    <div className={"wbc-card wbc-card-blue" + (pending ? "" : " is-done")}>
      <div className="wbc-card-head">
        <Ic name="pause" size={14} />
        <div className="wbc-card-title">{pending ? "Plan ready" : item.state === "approved" ? "Plan approved" : "Plan sent back"}</div>
        <span className="wb-spacer" />
        {long ? (
          <button type="button" className="wbc-link" onClick={() => setOpen(!open)}>
            {open ? "Collapse" : "Open full"} <Ic name={open ? "chevron-up" : "chevron-down"} size={13} />
          </button>
        ) : null}
      </div>
      <div className="wbc-plan-body">
        <Markdown text={shown} />
        {long && !open ? <div className="wbc-more">… {lines.length - 14} more lines</div> : null}
      </div>
      {pending && dialog?.options.length ? (
        <>
          <div className="wbc-card-q">{dialog.title || "Proceed with this plan?"}</div>
          <OptionList dialog={dialog} actions={actions} tone="blue" />
          {last ? (
            <input
              className="wbc-feedback"
              value={feedback}
              disabled={actions.disabled}
              placeholder="Or tell Claude what to change…"
              onChange={(e) => setFeedback(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && feedback.trim()) {
                  e.preventDefault();
                  actions.keys(pickKeys(dialog, changeAt, ["text:" + feedback.trim().slice(0, 200), "enter"]));
                  setFeedback("");
                }
              }}
            />
          ) : null}
        </>
      ) : pending ? (
        <div className="wbc-card-foot">
          <span>Waiting for the approval prompt…</span>
          <OpenTerminal onClick={actions.openTerminal} />
        </div>
      ) : null}
    </div>
  );
}

/* The keys that move a question dialog from tab `from` to tab `to`. */
export function tabKeys(from: number, to: number): string[] {
  if (from < 0 || to === from) return [];
  return Array.from({ length: Math.abs(to - from) }, () => (to > from ? "right" : "left"));
}

/* AskUserQuestion while it is open: Claude Code writes the question to the
   transcript only once it is answered, so the card is built from the
   screen (tabs, options with descriptions, checkboxes). Choosing moves the
   cursor and presses Enter; "Other" picks "Type something." and types. */
const otherDrafts = new Map<string, string>();

export function ScreenQuestionCard({ dialog, actions }: { dialog: ChatDialog; actions: CardActions }) {
  /* The typed "Other" answer survives a remount of the card (it can unmount
     for a moment while Claude Code redraws), keyed by the question. */
  const draftKey = dialog.title;
  const [other, setOtherState] = useState(() => otherDrafts.get(draftKey) ?? "");
  const setOther = (v: string) => {
    if (v) otherDrafts.set(draftKey, v);
    else otherDrafts.delete(draftKey);
    setOtherState(v);
  };
  const agent = useChatAgent();
  /* Claude Code's "Type something else" row, agy's "Write-in…". */
  const typeAt = dialog.options.findIndex((o) => /^(type something|write-in)/i.test(o.label.trim()));
  const chatAt = dialog.options.findIndex((o) => /^chat about this/i.test(o.label));
  const multi = !!dialog.multi || dialog.options.some((o) => !!o.checked);
  /* Multi-select lists end with a keyless "Next" row; it is the Next button. */
  const nextAt = dialog.options.findIndex((o) => !o.key && /^(next|submit)$/i.test(o.label.trim()));
  const choices = dialog.options.map((o, i) => ({ o, i })).filter(({ i }) => i !== typeAt && i !== chatAt && i !== nextAt);
  /* A click on a single-select option only moves the cursor; Next / Submit
     answers it (owner, 2026-12-10). A multi-select click toggles the row,
     which Claude Code does with Enter. */
  const preview = dialog.preview || "";
  const cursorAt = Math.max(0, dialog.options.findIndex((o) => o.selected));
  const onPick = (i: number) => {
    if (!multi) setOther("");
    actions.keys(multi ? pickKeys(dialog, i) : pickKeys(dialog, i, []));
  };
  /* Question tabs: Claude Code moves between them with ←/→; the chip on
     screen is the one the daemon read as highlighted (-1 when unknown). */
  const tabs = dialog.tabs ?? [];
  const activeTab = tabs.findIndex((t) => t.active);
  /* Claude Code 2.1.341: with the cursor on "Type something else", typed
     text goes into that row and Enter answers with it. */
  const otherText = other.trim();
  const otherOn = typeAt >= 0 && (!!otherText || dialog.options[typeAt]?.selected);
  const answer = () => {
    if (otherText && typeAt >= 0) {
      const text = "text:" + otherText.slice(0, 200);
      /* agy opens a "Your answer:" box with Enter (already open when its body
         shows it); Claude Code multi-select keeps the 2.1.339 order, Enter
         first; Claude Code single-select types straight into the row. */
      const boxOpen = agent.id === "agy" && (dialog.body ?? []).some((l) => /^your answer:/i.test(l.trim()));
      const keys = boxOpen ? [text, "enter"] : agent.id === "agy" || multi ? ["enter", text, "enter"] : [text, "enter"];
      actions.keys(boxOpen ? keys : pickKeys(dialog, typeAt, keys));
      setOther("");
      return;
    }
    actions.keys(["enter"]);
  };
  /* Enter on a question moves to the next one; after the last comes the
     review page (the last tab), where it submits. */
  const onLastTab = tabs.length > 0 && activeTab === tabs.length - 1;
  const answerLabel = tabs.length > 1 && !onLastTab ? "Next" : "Submit";
  return (
    <div className="wbc-card wbc-card-ask" role="group" aria-label={agent.name + " asks"}>
      <div className="wbc-card-head">
        <Ic name="message-square" size={15} />
        <div className="wbc-card-title">{agent.name} asks</div>
        <span className="wb-spacer" />
        {tabs.length ? (
          <div className="wbc-tabs" role="tablist">
            {tabs.map((t, i) => (
              <button
                key={i}
                type="button"
                role="tab"
                aria-selected={i === activeTab}
                className={"wbc-tab" + (t.done ? " is-done" : "") + (i === activeTab ? " is-active" : "")}
                disabled={actions.disabled || activeTab < 0}
                aria-current={i === activeTab ? "step" : undefined}
                onClick={() => i !== activeTab && actions.keys(tabKeys(activeTab, i))}
              >
                {t.done ? <Ic name="check" size={12} /> : null}
                {t.label}
              </button>
            ))}
          </div>
        ) : null}
      </div>
      <div className="wbc-q-title">{dialog.title.replace(/^[|│┃▎▌]\s*/, "")}</div>
      {dialog.body?.length ? (
        <div className="wbc-q-review">
          {dialog.body.map((line, n) => {
            /* Claude Code 2.1.339+ lists "Header:  answer" on one line. */
            const pair = /^([^:→➜>●•·][^:]{0,59}):\s{2,}(\S.*)$/.exec(line);
            if (pair) {
              const none = /^not answered$/i.test(pair[2]!.trim());
              return (
                <div key={n} className="wbc-q-review-pair">
                  <span className="wbc-q-review-q">{pair[1]}</span>
                  <span className={none ? "wbc-q-review-none" : "wbc-q-review-a"}>{none ? "Not answered" : "→ " + pair[2]}</span>
                </div>
              );
            }
            const answer = /^[→➜>]\s*/.test(line);
            return (
              <div key={n} className={answer ? "wbc-q-review-a" : "wbc-q-review-q"}>
                {answer ? "→ " + line.replace(/^[→➜>]\s*/, "") : line.replace(/^[●•·]\s*/, "")}
              </div>
            );
          })}
        </div>
      ) : null}
      <div className={preview ? "wbc-q-split" : undefined}>
      <div className="wbc-q-options">
        {choices.map(({ o, i }) => {
          const on = multi ? !!o.checked : o.selected;
          const recommended = /\(Recommended\)\s*$/i.test(o.label);
          return (
            <button
              key={i}
              type="button"
              className={"wbc-q-option" + (on ? " is-on" : "") + (o.selected ? " is-cursor" : "")}
              disabled={actions.disabled}
              onClick={() => onPick(i)}
              onDoubleClick={() => !multi && actions.keys(["enter"])}
            >
              <span className={multi ? "wbc-check" : "wbc-radio"} aria-hidden="true">
                {on ? multi ? <Ic name="check" size={11} /> : <i /> : null}
              </span>
              <span className="wbc-q-body">
                <span className="wbc-q-label">
                  {o.label.replace(/\s*\(Recommended\)\s*$/i, "")}
                  {recommended ? <em className="wbc-tag">Recommended</em> : null}
                </span>
                {o.description ? <span className="wbc-q-desc">{o.description}</span> : null}
              </span>
            </button>
          );
        })}
        {typeAt >= 0 ? (
          <div className={"wbc-q-option is-other" + (otherOn ? " is-on" : "")}>
            <span className={multi ? "wbc-check" : "wbc-radio"} aria-hidden="true">
              {otherOn && !multi ? <i /> : null}
            </span>
            <span className="wbc-q-label">Other:</span>
            <input
              value={other}
              placeholder="type your own answer…"
              disabled={actions.disabled}
              onFocus={() => !dialog.options[typeAt]?.selected && actions.keys(pickKeys(dialog, typeAt, []))}
              onChange={(e) => setOther(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && otherText) {
                  e.preventDefault();
                  answer();
                }
              }}
            />
          </div>
        ) : null}
      </div>
      {preview ? <pre className="wbc-q-preview">{preview}</pre> : null}
      </div>
      <div className="wbc-card-foot">
        <span>
          {multi ? "Pick any, then Next · " : ""}Read from the terminal screen
          {chatAt >= 0 ? (
            <>
              {" · "}
              <button type="button" className="wbc-link" disabled={actions.disabled} onClick={() => actions.keys(pickKeys(dialog, chatAt))}>
                Chat about this
              </button>
            </>
          ) : null}
        </span>
        <span className="wbc-card-btns">
          <button type="button" className="wbc-btn" disabled={actions.disabled} onClick={() => actions.keys(["esc"])}>
            Skip
          </button>
          {activeTab > 0 ? (
            <button type="button" className="wbc-btn" disabled={actions.disabled} onClick={() => actions.keys(["left"])}>
              <Ic name="chevron-left" size={13} />
              Prev
            </button>
          ) : null}
          {nextAt >= 0 ? (
            <button type="button" className="wbc-btn wbc-btn-primary" disabled={actions.disabled} onClick={() => actions.keys(pickKeys(dialog, nextAt))}>
              {dialog.options[nextAt]!.label.trim()}
            </button>
          ) : !multi ? (
            <button
              type="button"
              className="wbc-btn wbc-btn-primary"
              disabled={actions.disabled}
              title={otherText ? "Answer: " + otherText : "Answer: " + (dialog.options[cursorAt]?.label || "")}
              onClick={answer}
            >
              {answerLabel}
            </button>
          ) : null}
        </span>
      </div>
    </div>
  );
}
