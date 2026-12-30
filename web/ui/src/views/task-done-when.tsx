import { useState, type KeyboardEvent } from "react";
import type { DoneItem, Finding } from "../api/done-when";
import { checkLabel } from "../api/done-when";
import type { Task } from "../api/orchestration";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { EditDone } from "./task-done-editor";
import type { TaskFeed } from "./task-feed";
import { assigneesOf, isPlanApproval, pendingDecision, planSentence, repairing, reviewReason } from "./task-model";
import { AgentMarks, DecisionCard } from "./task-parts";
import { isReviewDecision } from "./task-review-decision";
import { TaskProof } from "./task-proof";
import { Section } from "./task-section";
import "../styles/pages/task-done-when.css";

const states = {
  not_met: ["Not met", "circle-x", 0],
  needs_owner: ["Needs you", "circle-alert", 1],
  open: ["Open", "circle-dashed", 2],
  accepted: ["Accepted by you", "circle-user", 3],
  met: ["Met", "circle-check", 4],
} as const;

type Props = { task: Task; feed: TaskFeed; labelOf: (name: string) => string };

export function switchTaskView(event: KeyboardEvent<HTMLDivElement>) {
  const tabs = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]:enabled'));
  const index = tabs.findIndex(tab => tab === event.target);
  if (index < 0) return;
  const target = {
    ArrowRight: (index + 1) % tabs.length,
    ArrowLeft: (index + tabs.length - 1) % tabs.length,
    Home: 0,
    End: tabs.length - 1,
  }[event.key];
  if (target === undefined) return;
  event.preventDefault();
  tabs[target]?.focus();
  tabs[target]?.click();
}

export function roundText(task: Task) {
  return task.review_round ? "Review " + task.review_round + (task.review_limit ? " of " + task.review_limit : "") : "";
}

function author(item: DoneItem, lead: string) {
  if (item.source === "owner") return "From you";
  if (item.source === "default") return "Default";
  return lead ? "Drafted by " + lead : "Drafted by the lead";
}

function FindingRow({ finding }: { finding: Finding }) {
  return (
    <div className="dw-finding">
      <Ic name={finding.kind === "bug" ? "bug" : "message-square"} size={15} />
      <div>
        {reviewReason(finding.title)}
        {finding.trigger && <small>To see it, {reviewReason(finding.trigger)}</small>}
        {finding.reason && <small>{reviewReason(finding.reason)}</small>}
        {finding.file && <code>{finding.file}{finding.line ? ":" + finding.line : ""}</code>}
      </div>
      {finding.kind === "bug" && <Badge tone="red">Open</Badge>}
    </div>
  );
}

function Findings({ task }: { task: Task }) {
  const [expanded, setExpanded] = useState(false);
  const bugs = task.findings?.filter(f => f.kind === "bug" && f.status === "open") ?? [];
  const notes = task.findings?.filter(f => f.kind === "note" && f.status !== "dismissed") ?? [];
  return <>
    {!!bugs.length && <div className="dw-bugs">
      <b>Also sent back</b>
      {bugs.map(f => <FindingRow finding={f} key={f.id} />)}
    </div>}
    {!!notes.length && <div className="dw-notes">
      <Button variant="ghost" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        <Ic name="message-square" size={15} />
        {notes.length} {notes.length === 1 ? "note" : "notes"}
        <small>Suggestions only. They do not hold the task back.</small>
        <Ic name="chevron-right" size={14} />
      </Button>
      {expanded && notes.map(f => <FindingRow finding={f} key={f.id} />)}
    </div>}
  </>;
}

function resultCounts(items: DoneItem[]) {
  const count = (status: DoneItem["status"]) => items.filter(item => (item.status || "open") === status).length;
  const failed = count("not_met");
  const owner = count("needs_owner");
  const pending = count("open");
  const accepted = count("accepted");
  return [
    failed && failed + (failed === 1 ? " needs work" : " need work"),
    owner && owner + " awaiting your input",
    pending && pending + " pending",
    accepted && accepted + " accepted by you",
  ].filter(Boolean).join(" · ");
}

function ResultDetails({ task, item, feed, lead }: { task: Task; item: DoneItem; feed: TaskFeed; lead: string }) {
  const ids = new Set(item.reason?.match(/\bev[dr]_\w+/gi));
  if (item.check.request_id) ids.add(item.check.request_id);
  const evidence = task.evidence?.filter(e => ids.has(e.id) || (e.request_id && ids.has(e.request_id)));
  const requests = task.evidence_requests?.filter(r => r.id && ids.has(r.id));
  const findings = task.findings?.filter(f => f.done_when_id === item.id && f.status === "open");
  const step = task.plan.nodes.find(n => n.id === item.node_id);
  return (
    <div className="dw-details">
      {item.reason && <div className="dw-reason tk-pre">{reviewReason(item.reason)}</div>}
      {findings?.map(f => <FindingRow key={f.id} finding={f} />)}
      <small>{author(item, lead)}{step && " · " + step.title}</small>
      <small>Check: {checkLabel(item.check, task.evidence_requests)}</small>
      {(!!evidence?.length || !!requests?.length) && (
        <TaskProof mode="decision" feed={feed} task={{ ...task, evidence, evidence_requests: requests }} />
      )}
    </div>
  );
}

function ResultRow({ task, item, feed, lead, draft, plain }: {
  task: Task;
  item: DoneItem;
  feed: TaskFeed;
  lead: string;
  draft: boolean;
  plain: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const [status, icon] = states[item.status] ?? states.open;
  const attention = item.status === "not_met" || item.status === "needs_owner";
  const reason = item.reason && (!plain || attention) ? reviewReason(item.reason) : "";
  const preview = reason.replace(/^Insufficient proof \(\d+ proof items?\)\.\s+(?=\S)/, "");
  return (
    <div className={"dw-item dw-" + (item.status || "open")}>
      <button className="dw-toggle" type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        <Ic name={icon} size={16} />
        <span className="dw-content">
          <span className={draft || expanded ? "" : "tk-clamp-2"}>
            {item.text}<span className="sr-only">{status}</span>
          </span>
          {draft && !expanded && <small><span>{author(item, lead)}</span> · {checkLabel(item.check, task.evidence_requests)}</small>}
          {!expanded && preview && <span className="dw-preview">{preview.slice(0, 240)}</span>}
        </span>
        <Ic name={expanded ? "chevron-down" : "chevron-right"} size={14} />
      </button>
      {expanded && <ResultDetails task={task} item={item} feed={feed} lead={lead} />}
    </div>
  );
}

export function DoneList({ task, feed, labelOf, panel = false, edit = true }: Props & { panel?: boolean; edit?: boolean }) {
  const decision = pendingDecision(task);
  const items = task.done_when ?? [];
  const draft = task.state === "todo" || !!(decision && isPlanApproval(decision));
  const plain = !panel && !draft;
  const lead = task.coordinator ? labelOf(task.coordinator) : "";
  const results = items.some(item => item.status && item.status !== "open");
  const rank = (item: DoneItem) => (states[item.status] ?? states.open)[2];
  const ordered = !draft ? [...items].sort((a, b) => rank(a) - rank(b)) : items;
  const notes = task.findings?.filter(f => f.kind === "note" && f.status !== "dismissed").length;
  const met = items.filter(i => i.status === "met").length;
  const summary = results ? met + " of " + items.length + " met" : items.length + (items.length === 1 ? " item" : " items");
  const attention = repairing(task) || items.some(i => i.status === "not_met" || i.status === "needs_owner") || isReviewDecision(decision);
  const list = (
    <div className="dw-list">
      {!panel && <div className="dw-summary">
        <b>Done when</b>
        {results && <span>{met} of {items.length} met</span>}
      </div>}
      {results && met < items.length && <small className="dw-counts">{resultCounts(items)}</small>}
      {ordered.map(item => (
        <ResultRow key={item.id} task={task} item={item} feed={feed} lead={lead} draft={draft} plain={plain} />
      ))}
      {!panel && draft && task.plan.nodes.length > 0 && <div className="dw-plan">
        <AgentMarks names={assigneesOf(task)} labelOf={labelOf} device={feed.scope?.device} size={20} />
        {planSentence(task, labelOf)}
      </div>}
      {!panel && task.state === "done" && !!notes && <small>{notes} {notes === 1 ? "note" : "notes"} from the review</small>}
      {(panel || isReviewDecision(decision)) && <Findings task={task} />}
    </div>
  );
  if (!panel) return list;
  return (
    <Section id="overview.done_when" title="Done when" summary={summary} defaultOpen={draft || attention} attention={attention}>
      {list}
      {edit && <div className="dw-actions"><EditList task={task} feed={feed} panel /></div>}
    </Section>
  );
}

export function EditList({ task, feed, panel = false }: Pick<Props, "task" | "feed"> & { panel?: boolean }) {
  const [mode, setMode] = useState<"edit" | "add" | null>(null);
  if (!task.allowed_actions.includes("set_done_when") && !mode) return null;
  return <>
    <Button size="sm" icon="pencil" onClick={() => setMode("edit")}>Edit list</Button>
    {panel && (task.done_when?.length ?? 0) < 20 && <Button size="sm" icon="plus" onClick={() => setMode("add")}>Add a result</Button>}
    {mode && <EditDone task={task} feed={feed} add={mode === "add"} close={() => setMode(null)} />}
  </>;
}

export function DonePanel(props: Props) {
  const { task, feed, labelOf } = props;
  const decision = pendingDecision(task);
  return (
    <div className="tk-scroll dw-panel">
      <DoneList {...props} panel edit={!isReviewDecision(decision)} />
      {decision && <DecisionCard key={decision.id} feed={feed} task={task} decision={decision} labelOf={labelOf} plain />}
    </div>
  );
}
