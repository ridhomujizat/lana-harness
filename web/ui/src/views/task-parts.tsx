import { isReviewDecision, ReviewDecision } from "./task-review-decision";
import { OpenResult } from "./task-result";
import { QuotaDecision } from "./task-quota";
import { TaskProof } from "./task-proof";
import { PlanChangeDecision, StageAssignmentDecision } from "./task-plan-decisions";
import { changesNothing, impactSections } from "./task-plan-model";
import { useCallback, useEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import { isStale, previewTaskAction, scopeKey, unclearQuestion } from "../api/orchestration";
import type { ActionInput, Impact, PlanImpact, Task, TaskDecision, TaskNode, TaskScope } from "../api/orchestration";
import { useOnlineDevices } from "../api/devices";
import { Button, Field, Modal, Skeleton, Textarea, cn } from "../ui/gr8r";
import { Ic, LanaMark } from "../ui/icons";
import { AgentAvatar } from "./agent-avatar";
import { useAgentLabel } from "./agent-label";
import { AgentLogo, hasAgentLogo } from "./agent-logo";
import { ProviderLogo } from "./router/provider-logo";
import { PROGRAM_TILES } from "./workbench-tiles";
import { taskErrorText } from "./task-feed";
import type { TaskFeed } from "./task-feed";
import {
  cleanAgentId,
  displayAgentName,
  isPlanApproval,
  plainReason,
  planApprovalDetails,
  planSentence,
  stageGlyph,
  stageKind,
} from "./task-model";
import type { Glyph } from "./task-model";
import { scopeProfile, useProfilesVersion, useTaskProfile, useTaskScopeKey } from "./task-profiles";

/* Spec 99: small pieces the task card, the panel and the board share. */

/* Display name resolver for tasks: prefers a saved profile's name, then a Lana
   agent's configured display name, then maps tool IDs to readable labels. */
export function useTaskAgentLabel(scope?: TaskScope | null): (name: string) => string {
  const roomLabel = useAgentLabel();
  const contextKey = useTaskScopeKey();
  const version = useProfilesVersion();
  const key = scope ? scopeKey(scope) : contextKey;
  return useCallback(
    (name: string) => {
      void version;
      const profile = scopeProfile(key, name);
      if (profile) return profile.name;
      return displayAgentName(name, roomLabel);
    },
    [key, roomLabel, version]
  );
}

/* ------------------------------------------------------------------ */
/* Circular status glyphs (FigCraft 99C)                               */
/* ------------------------------------------------------------------ */

const GLYPH_TONE: Record<Glyph, string> = {
  empty: "st-todo",
  dashed: "gray",
  half: "st-progress",
  pie: "st-review",
  alert: "red",
  check: "st-done",
  cross: "red",
  stop: "gray",
  clock: "gray",
  help: "gray",
};

export function StatusGlyph({ glyph, size = 15, className }: { glyph: Glyph; size?: number; className?: string }) {
  const tone = GLYPH_TONE[glyph];
  return (
    <svg
      className={cn("tk-glyph", "glyph-" + tone, className)}
      width={size}
      height={size}
      viewBox="0 0 16 16"
      aria-hidden="true"
      focusable="false"
    >
      {glyph === "empty" ? (
        <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.6" />
      ) : glyph === "dashed" ? (
        <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.7 2.3" />
      ) : glyph === "half" ? (
        <>
          <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.6" />
          <path d="M8 2.2 A5.8 5.8 0 0 1 8 13.8 Z" fill="currentColor" />
        </>
      ) : glyph === "pie" ? (
        <>
          <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.6" />
          <path d="M8 8 L8 2.2 A5.8 5.8 0 1 1 2.2 8 Z" fill="currentColor" />
        </>
      ) : glyph === "alert" ? (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="1.6" />
          <line x1="8" y1="4.7" x2="8" y2="8.7" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" />
          <circle cx="8" cy="11.2" r="0.95" fill="currentColor" />
        </>
      ) : glyph === "check" ? (
        <>
          <circle cx="8" cy="8" r="6.6" fill="currentColor" />
          <path
            d="M5.1 8.2 L7.1 10.2 L11.1 5.9"
            fill="none"
            stroke="var(--surface)"
            strokeWidth="1.8"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </>
      ) : glyph === "cross" ? (
        <>
          <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="1.6" />
          <path d="M5.7 5.7 L10.3 10.3 M10.3 5.7 L5.7 10.3" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        </>
      ) : glyph === "stop" ? (
        <>
          <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.5 2.2" />
          <rect x="5.8" y="5.8" width="4.4" height="4.4" rx="0.8" fill="currentColor" />
        </>
      ) : glyph === "clock" ? (
        <>
          <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.5" />
          <path d="M8 4.8 V8.2 L10.3 9.6" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </>
      ) : (
        <>
          <circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" strokeWidth="1.5" />
          <path d="M6.4 6.5 A1.6 1.6 0 1 1 8.7 8 C8.2 8.3 8 8.7 8 9.2" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
          <circle cx="8" cy="11.2" r="0.85" fill="currentColor" />
        </>
      )}
    </svg>
  );
}

export function StageGlyph({
  stage,
  size = 15,
  className,
}: {
  stage: { id: string; extra?: Record<string, unknown> };
  size?: number;
  className?: string;
}) {
  return <StatusGlyph glyph={stageGlyph(stageKind(stage))} size={size} className={className} />;
}

/* ------------------------------------------------------------------ */
/* Agent logos and avatars                                             */
/* ------------------------------------------------------------------ */

const TOOL_LOGO: [RegExp, string][] = [
  [/^claude/, "claude"],
  [/^codex/, "codex"],
  [/^(agy|antigravity)/, "agy"],
  [/^gemini/, "gemini"],
  [/^cursor/, "cursor"],
  [/^opencode/, "opencode"],
  [/^copilot/, "copilot"],
];

function toolOf(name: string): string {
  const id = cleanAgentId(name).toLowerCase();
  const known = TOOL_LOGO.find(([rule]) => rule.test(id))?.[1] ?? id;
  return hasAgentLogo(known) ? known : "";
}

/* Tools whose logo comes from the provider set rather than the agent set. */
const PROVIDER_TOOL: Record<string, string> = {
  "command-code": "commandcode",
  commandcode: "commandcode",
  cmd: "commandcode",
  dsh: "deepseek",
};

function providerToolOf(name: string): string {
  return PROVIDER_TOOL[cleanAgentId(name).toLowerCase()] ?? "";
}

/* The omp mark from the Workbench program tile table: the pi glyph on a dark
   tile with the violet dot. */
function OmpTile({ size }: { size: number }) {
  const spec = PROGRAM_TILES["omp"];
  if (!spec) return null;
  const dot = Math.max(2, Math.round(size * 0.18));
  return (
    <span
      style={{
        position: "relative",
        display: "inline-grid",
        placeItems: "center",
        width: size,
        height: size,
        borderRadius: Math.round(size * 0.28),
        background: spec.bg,
        color: spec.fg,
        fontSize: Math.round(size * 0.5),
        fontWeight: 600,
        lineHeight: 1,
      }}
    >
      {spec.text}
      {spec.accent ? (
        <i
          style={{
            position: "absolute",
            right: Math.max(1, Math.round(size * 0.12)),
            bottom: Math.max(1, Math.round(size * 0.12)),
            width: dot,
            height: dot,
            borderRadius: 999,
            background: spec.accent,
          }}
        />
      ) : null}
    </span>
  );
}

/* A coding tool shows its logo, Lana its mark, a person their initials, and a
   Lana agent its pixel avatar. */
export function AgentMark({ name, device, size = 20 }: { name: string; device?: string; size?: number }) {
  const profile = useTaskProfile(name);
  const clean = cleanAgentId(name);
  const box = { width: size, height: size, "--tk-av-sz": size + "px" } as CSSProperties;
  if (!clean) {
    return (
      <span className="tk-agent is-empty" style={box} aria-hidden="true">
        <Ic name="user" size={Math.max(11, Math.round(size * 0.56))} />
      </span>
    );
  }
  if (clean === "You") {
    return (
      <span className="tk-agent is-user" style={box} aria-hidden="true">
        <span
          className="av"
          style={{ "--sz": size + "px", background: "var(--surface-3)", color: "var(--text-2)" } as CSSProperties}
        >
          OW
        </span>
      </span>
    );
  }
  if (clean === "Lana") {
    return (
      <span className="tk-agent is-lana" style={box} aria-hidden="true">
        <LanaMark size={Math.max(12, Math.round(size * 0.62))} />
      </span>
    );
  }
  if (clean === "Schedule" || clean === "Linked laptop") {
    return (
      <span className="tk-agent is-system" style={box} aria-hidden="true">
        <Ic name={clean === "Schedule" ? "clock" : "laptop"} size={Math.max(12, Math.round(size * 0.58))} />
      </span>
    );
  }
  if (profile && profile.executor.toLowerCase() === "lana" && profile.agent_name) {
    return (
      <span className="tk-agent is-avatar" style={box} aria-hidden="true">
        <AgentAvatar name={profile.agent_name} size="auto" device={device} />
      </span>
    );
  }
  const source = profile && profile.executor ? profile.executor : clean;
  const tool = toolOf(source);
  if (tool) {
    return (
      <span className="tk-agent is-tool" style={box} aria-hidden="true">
        <AgentLogo agent={tool} size={Math.max(13, Math.round(size * 0.78))} />
      </span>
    );
  }
  const provider = providerToolOf(source);
  if (provider) {
    return (
      <span className="tk-agent is-tool" style={box} aria-hidden="true">
        <ProviderLogo logo={provider} name={provider} size={Math.max(13, Math.round(size * 0.78))} />
      </span>
    );
  }
  if (cleanAgentId(source).toLowerCase() === "omp") {
    return (
      <span className="tk-agent is-tool" style={box} aria-hidden="true">
        <OmpTile size={Math.max(13, Math.round(size * 0.78))} />
      </span>
    );
  }
  return (
    <span className="tk-agent is-avatar" style={box} aria-hidden="true">
      <AgentAvatar name={clean} size="auto" device={device} />
    </span>
  );
}

/* Who does a step. A linked laptop is named, this laptop is not. */
export function useStepAgent(labelOf: (name: string) => string): (node: TaskNode) => string {
  const laptops = useOnlineDevices();
  return (node) => {
    if (!node.assignee) return "Not assigned";
    const laptop = node.device ? laptops.find((d) => d.id === node.device)?.name : "";
    return labelOf(node.assignee) + (laptop ? " on " + laptop : "");
  };
}

/* names are agent IDs: the avatar comes from the ID, the words from labelOf. */
export function AgentMarks({
  names,
  labelOf,
  device,
  max = 4,
  size = 20,
}: {
  names: string[];
  labelOf?: (name: string) => string;
  device?: string;
  max?: number;
  size?: number;
}) {
  const fallbackLabelOf = useTaskAgentLabel();
  const label = labelOf ?? fallbackLabelOf;
  if (!names.length) return null;
  return (
    <span className="tk-agents" role="img" aria-label={"Agents: " + names.map(label).join(", ")}>
      {names.slice(0, max).map((name) => (
        <AgentMark key={name} name={name} device={device} size={size} />
      ))}
      {names.length > max ? <span className="tk-agents-more">+{names.length - max}</span> : null}
    </span>
  );
}

export function InlineError({ children }: { children: ReactNode }) {
  return (
    <p className="tk-error" role="alert">
      <Ic name="circle-alert" size={14} />
      <span>{children}</span>
    </p>
  );
}

/* Single-line value that cuts in the middle when narrow and shows the full
   value in the global tooltip layer only when clipped. */
export function MidCut({ value, className }: { value: string; className?: string }) {
  if (value.length <= 18) {
    return (
      <span className={cn("tk-mid-single", className)} data-tip-compact={value}>
        {value}
      </span>
    );
  }
  const split = Math.max(1, value.length - 12);
  return (
    <span className={cn("tk-mid", className)}>
      <span className="tk-mid-head" data-tip-compact={value}>
        {value.slice(0, split)}
      </span>
      <span className="tk-mid-tail">{value.slice(split)}</span>
    </span>
  );
}

/* The words of a question, complete and with their lines. A long text starts
   folded and says so, because an approval counts for all of it. */
export function DecisionText({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 900 || text.split("\n").length > 12;
  if (!text) return null;
  return (
    <div className="tk-decision-text">
      <p className={cn("tk-pre", long && !open && "is-folded")}>{text}</p>
      {long ? (
        <Button size="sm" variant="ghost" icon={open ? "chevron-up" : "chevron-down"} aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? "Show less" : "Show all " + text.length.toLocaleString("en-US") + " characters"}
        </Button>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* A decision only the owner can make                                  */
/* ------------------------------------------------------------------ */

const APPROVAL: TaskDecision["choices"] = [
  { id: "approve", label: "Approve", detail: "" },
  { id: "reject", label: "Request changes", detail: "" },
];

export function DecisionCard({
  feed,
  task,
  decision,
  labelOf,
  onFiles,
  plain = false,
}: {
  feed: TaskFeed;
  task: Task;
  decision: TaskDecision;
  labelOf?: (name: string) => string;
  /* Shows the files of the task. */
  onFiles?: () => void;
  /* Plain under the graph (W7): no tinted box around the question. */
  plain?: boolean;
}) {
  const fallbackLabelOf = useTaskAgentLabel(feed.scope);
  const label = labelOf ?? fallbackLabelOf;
  const [text, setText] = useState("");
  const [sending, setSending] = useState("");
  const [error, setError] = useState("");
  const asksText = decision.choices.length === 0 && /input|question|text/.test(decision.kind);
  const choices = decision.kind === "evidence_missing" ? [
    { id: "retry", label: "Try again", detail: "" },
    { id: "waive", label: "Continue without it", detail: "" },
    { id: "cancel", label: "Cancel task", detail: "" },
  ] : decision.choices.length ? decision.choices : asksText ? [] : APPROVAL;
  const planApproval = isPlanApproval(decision);
  const heading = planApproval ? "Approve the plan?" : decision.title;
  /* The words that allow an action outside the project stay as they are. */
  const exact = planApproval ? planApprovalDetails(decision.reason) : /^(publish_approval|reconcile_uncertain)$/.test(decision.kind) ? decision.reason : "";
  const reason = planApproval ? planSentence(task, label) : exact || !decision.reason ? "" : plainReason(decision.reason);
  const uncommitted = planApproval ? decision.uncommitted_files : 0;

  const result = decision.kind === "result_approval" || decision.kind === "git_integration" || decision.kind === "push_approval";
  /* Asking for changes is useless without the changes, so it asks for them. */
  const changes = planApproval ? "revise_plan" : ["result_approval", "gate_approval", "step_stopped"].includes(decision.kind) ? "reject" : "";
  const [asking, setAsking] = useState(false);

  const answer = async (response: string, comment?: string) => {
    if (sending) return;
    if (response === changes && !comment) {
      setAsking(true);
      return;
    }
    setSending(response);
    setError("");
    try {
      await feed.decide(task, decision, response, comment);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSending("");
    }
  };

  if (decision.kind === "quota") return <QuotaDecision task={task} feed={feed} decision={decision} />;
  if (decision.kind === "worker_question") return <QuestionCard task={task} feed={feed} decision={decision} plain={plain} />;
  if (decision.kind === "stage_assignment") return <StageAssignmentDecision task={task} feed={feed} decision={decision} plain={plain} />;
  if (decision.kind === "plan_change") return <PlanChangeDecision task={task} feed={feed} decision={decision} plain={plain} />;
  if (isReviewDecision(decision)) return <ReviewDecision task={task} feed={feed} decision={decision} />;

  /* A question about one step shows the proof of that step, not what later
     steps still have to bring. */
  const proofStep = (task.evidence ?? []).some((item) => item.node_id === decision.node_id) ? decision.node_id : undefined;
  return (
    <section className={cn("tk-decision", plain && "is-plain")} aria-label={"Decision: " + decision.title}>
      <h3>{heading}</h3>
      {reason ? <p className="tk-decision-body">{reason}</p> : null}
      <DecisionText text={exact} />
      {uncommitted > 0 ? (
        <p className="tk-decision-quiet">
          {uncommitted === 1
            ? "1 file with uncommitted changes is not included."
            : uncommitted + " files with uncommitted changes are not included."}
        </p>
      ) : null}
      {decision.affects ? <p className="tk-muted">This affects {decision.affects}.</p> : null}
      {asksText ? (
        <Field label="Your answer">
          <Textarea rows={3} value={text} onChange={(event) => setText(event.target.value)} />
        </Field>
      ) : asking ? (
        <Field label="What should change?">
          <Textarea rows={3} autoFocus value={text} onChange={(event) => setText(event.target.value)} />
        </Field>
      ) : null}
      <TaskProof mode="decision" feed={feed} task={task} node={proofStep} />
      {/* While the owner writes the change, only that answer can be sent. */}
      {asking ? (
        <div className="tk-choices">
          <Button size="sm" variant="primary" loading={Boolean(sending)} disabled={!text.trim()} onClick={() => void answer(changes, text.trim())}>
            Send changes
          </Button>
          <Button size="sm" variant="ghost" disabled={Boolean(sending)} onClick={() => setAsking(false)}>
            Back
          </Button>
          {result ? <OpenResult feed={feed} task={task} onFiles={onFiles} /> : null}
        </div>
      ) : (
        <div className="tk-choices">
          {choices.map((choice, index) => (
            <Button
              key={choice.id}
              size="sm"
              variant={index === 0 ? "primary" : "secondary"}
              icon={index === 0 && !asksText ? "check" : undefined}
              className="tk-choice"
              loading={sending === choice.id}
              disabled={Boolean(sending)}
              onClick={() => void answer(choice.id, "")}
            >
              <span>
                {choice.label}
                {choice.detail ? <small>{choice.detail}</small> : null}
              </span>
            </Button>
          ))}
          {result ? <OpenResult feed={feed} task={task} onFiles={onFiles} /> : null}
          {asksText ? (
            <Button
              size="sm"
              variant="primary"
              loading={Boolean(sending)}
              disabled={!text.trim()}
              onClick={() => void answer(text.trim())}
            >
              Send answer
            </Button>
          ) : null}
        </div>
      )}
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}

/* A worker asks for a decision. A proposed answer goes out with one click, and
   the owner can always write another one. */
function QuestionCard({ feed, task, decision, plain }: { feed: TaskFeed; task: Task; decision: TaskDecision; plain: boolean }) {
  const [text, setText] = useState("");
  const [sending, setSending] = useState("");
  const [error, setError] = useState("");
  const step = task.plan.nodes.find((node) => node.id === decision.node_id);
  const answer = async (key: string, response: string) => {
    if (sending || !response) return;
    setSending(key);
    setError("");
    try {
      await feed.decide(task, decision, response);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSending("");
    }
  };
  const own = decision.choices.length > 0;
  return (
    <section className={cn("tk-decision", plain && "is-plain")} aria-label={"Decision: " + decision.title}>
      <h3>{decision.title}</h3>
      {step ? <p className="tk-decision-quiet">{step.title}</p> : null}
      <p className="tk-question">{decision.reason}</p>
      {own ? (
        <div className="tk-choices">
          {decision.choices.map((choice, index) => (
            <Button key={choice.id} size="sm" className="tk-choice" loading={sending === "choice" + index} disabled={Boolean(sending)} onClick={() => void answer("choice" + index, choice.id)}>
              <span>{choice.id}</span>
            </Button>
          ))}
        </div>
      ) : null}
      <form
        className="tk-guide"
        onSubmit={(event) => {
          event.preventDefault();
          void answer("text", text.trim());
        }}
      >
        <Textarea rows={2} aria-label="Your answer" placeholder={own ? "Or write your own answer" : "Write your answer"} value={text} onChange={(event) => setText(event.target.value)} />
        <Button type="submit" size="sm" variant="primary" loading={sending === "text"} disabled={!text.trim() || Boolean(sending)}>
          Send answer
        </Button>
      </form>
      {error ? <InlineError>{error}</InlineError> : null}
    </section>
  );
}

/* ------------------------------------------------------------------ */
/* Preview, then apply                                                 */
/* ------------------------------------------------------------------ */

function isClean(impact: Impact, taskId: string): boolean {
  return (
    !impact.consequences.length &&
    !impact.blockers.length &&
    !impact.permissions.length &&
    !impact.removed_stages.length &&
    !impact.plan &&
    impact.tasks.every((t) => t.id === taskId)
  );
}

/* A preview names tasks by ID; the list on screen knows their title and stage. */
export function withTitles(impact: Impact, tasks: Task[]): Impact {
  return {
    ...impact,
    tasks: impact.tasks.map((t) => {
      const known = tasks.find((k) => k.id === t.id);
      return known ? { id: t.id, title: known.title, stage_id: known.stage_id } : t;
    }),
  };
}

/* What a plan change does, in plain words. The long list of work that stays is
   a count until the owner asks for it. */
export function PlanImpactView({ impact }: { impact: PlanImpact }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="tk-impact">
      {changesNothing(impact) && !impact.needs_owner.length ? <p>No step changes.</p> : null}
      {impactSections(impact).map((part) =>
        part.quiet ? (
          <div key={part.key} className="tk-impact-part">
            <button type="button" className="tk-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
              {part.items.length === 1 ? "1 step stays as it is" : part.items.length + " steps stay as they are"}
              <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
            </button>
            {open ? <ul>{part.items.map((item, index) => <li key={index}>{item}</li>)}</ul> : null}
          </div>
        ) : (
          <div key={part.key} className={"tk-impact-part" + (part.tone ? " is-" + part.tone : "")}>
            <h4>{part.title}</h4>
            <ul>{part.items.map((item, index) => <li key={index}>{item}</li>)}</ul>
          </div>
        )
      )}
    </div>
  );
}

export function ImpactList({ impact, taskId = "" }: { impact: Impact; taskId?: string }) {
  const others = impact.tasks.filter((t) => t.id !== taskId);
  const section = (title: string, items: string[], tone = "") =>
    items.length ? (
      <div className={"tk-impact-part" + (tone ? " is-" + tone : "")}>
        <h4>{title}</h4>
        <ul>
          {items.map((item, index) => (
            <li key={index}>{item}</li>
          ))}
        </ul>
      </div>
    ) : null;
  return (
    <div className="tk-impact">
      {impact.summary ? <p>{impact.summary}</p> : null}
      {section("Must be solved first", impact.blockers, "blocked")}
      {impact.plan ? <PlanImpactView impact={impact.plan} /> : null}
      {section(impact.plan ? "Also" : "What changes", impact.consequences)}
      {section("Affected tasks", others.map((t) => t.title))}
      {section("Removed stages", impact.removed_stages.map((s) => s.name))}
      {section("New permissions", impact.permissions, "warn")}
      {isClean(impact, taskId) && !impact.summary ? <p>Nothing else is affected.</p> : null}
    </div>
  );
}

export interface ImpactDialogProps {
  feed: TaskFeed;
  task: Task;
  input: ActionInput;
  title: string;
  confirmLabel: string;
  danger?: boolean;
  /* Ask why; the reason goes into the task history. */
  askReason?: string;
  /* Apply without a question when nothing else is affected. */
  auto?: boolean;
  /* What the action does, for one whose preview does not say it. */
  note?: string;
  /* Back to the form that made this change. */
  onBack?: () => void;
  onClose: () => void;
  onDone?: (task: Task) => void;
}

/* Every action with side effects shows its preview first. The preview belongs
   to one revision: when the task changes meanwhile, it is read again. */
export function ImpactDialog({
  feed,
  task,
  input,
  title,
  confirmLabel,
  danger,
  askReason,
  auto,
  note,
  onBack,
  onClose,
  onDone,
}: ImpactDialogProps) {
  const [reason, setReason] = useState("");
  const [shown, setShown] = useState<{ revision: number; reason: string; impact: Impact } | null>(null);
  const [failed, setFailed] = useState<{ revision: number; text: string; unclear?: boolean } | null>(null);
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const applyingRef = useRef(false);
  const latest = useRef({ feed, task, input, auto, onClose, onDone, reason });
  useEffect(() => {
    latest.current = { feed, task, input, auto, onClose, onDone, reason };
  });

  const apply = useCallback(async (impact: Impact, why: string) => {
    const now = latest.current;
    applyingRef.current = true;
    setApplying(true);
    setError("");
    try {
      const next = await now.feed.act(now.task, {
        ...now.input,
        ...(why ? { reason: why } : {}),
        preview_id: impact.preview_id || undefined,
      });
      now.onDone?.(next);
      now.onClose();
    } catch (err) {
      applyingRef.current = false;
      setError(taskErrorText(err));
      setApplying(false);
      /* Only a stale preview is read again. After a lost reply the same
         request must go out unchanged, so it keeps its command ID. */
      if (isStale(err)) {
        setShown(null);
        setAttempt((n) => n + 1);
      }
    }
  }, []);

  useEffect(() => {
    const now = latest.current;
    const scope = now.feed.scope;
    /* The applied action itself changes the revision just before this closes. */
    if (!scope || applyingRef.current) return undefined;
    let alive = true;
    const why = now.reason.trim();
    previewTaskAction(scope, now.task, { ...now.input, ...(why ? { reason: why } : {}) })
      .then((impact) => {
        if (!alive) return;
        setShown({ revision: now.task.revision, reason: why, impact });
        if (now.auto && isClean(impact, now.task.id)) void apply(impact, why);
      })
      .catch((err) => {
        if (!alive) return;
        const question = unclearQuestion(err);
        setFailed({ revision: now.task.revision, text: question || taskErrorText(err), unclear: Boolean(question) });
        /* The newer task on screen starts the preview again. */
        if (isStale(err)) now.feed.refresh();
      });
    return () => {
      alive = false;
    };
  }, [task.id, task.revision, attempt, apply]);

  const current = shown && shown.revision === task.revision ? shown : null;
  const failure = !current && failed && failed.revision === task.revision ? failed.text : "";
  const unclear = Boolean(failure && failed?.unclear);
  /* A skipped step always records why, so the server needs a reason. */
  const blocked = Boolean(current?.impact.blockers.length) || (input.action === "skip" && !reason.trim());

  const confirm = async () => {
    if (!current || !feed.scope) return;
    const why = reason.trim();
    if (why === current.reason) {
      await apply(current.impact, why);
      return;
    }
    /* The preview is bound to the whole request, so a reason typed after it
       needs a new one. A different impact is shown before anything happens. */
    setApplying(true);
    setError("");
    try {
      const next = await previewTaskAction(feed.scope, task, { ...input, ...(why ? { reason: why } : {}) });
      setShown({ revision: task.revision, reason: why, impact: next });
      const same = JSON.stringify({ ...next, preview_id: "" }) === JSON.stringify({ ...current.impact, preview_id: "" });
      if (same) await apply(next, why);
      else setApplying(false);
    } catch (err) {
      setError(taskErrorText(err));
      setApplying(false);
    }
  };

  return (
    <Modal
      title={title}
      subtitle={task.title}
      onClose={onClose}
      className="tk-dialog"
      footer={
        <>
          {onBack ? (
            <Button variant="ghost" icon="chevron-left" disabled={applying} onClick={onBack}>
              Back
            </Button>
          ) : null}
          <Button variant="ghost" onClick={onClose}>
            {input.action === "cancel" ? "Keep working" : current?.impact.plan ? "Cancel" : "Close"}
          </Button>
          <Button
            variant={danger ? "danger" : "primary"}
            loading={applying}
            disabled={!current || blocked || applying}
            onClick={() => void confirm()}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      {current ? (
        <ImpactList impact={withTitles({ ...current.impact, summary: current.impact.summary || (note ?? "") }, feed.tasks)} taskId={task.id} />
      ) : unclear ? (
        <div className="tk-impact" role="alert">
          <b>Lana needs to know one thing first</b>
          <p>{failure}</p>
          <p className="tk-muted">Nothing changed. Close this and write the change again with the answer.</p>
        </div>
      ) : failure ? (
        <div className="tk-impact">
          <InlineError>{failure}</InlineError>
          <Button
            size="sm"
            onClick={() => {
              setFailed(null);
              setAttempt((n) => n + 1);
            }}
          >
            Try again
          </Button>
        </div>
      ) : (
        <div className="tk-impact" role="status">
          <span className="sr">Checking what this affects…</span>
          <Skeleton width="80%" height={12} />
          <Skeleton width="60%" height={12} />
        </div>
      )}
      {askReason ? (
        <Field label={askReason}>
          <Textarea rows={2} value={reason} onChange={(event) => setReason(event.target.value)} />
        </Field>
      ) : null}
      {error ? <InlineError>{error}</InlineError> : null}
    </Modal>
  );
}
