import { useState } from "react";
import { PROOF_KINDS, type Evidence, type EvidenceKind, type EvidenceRequest, type Task } from "../api/orchestration";
import { Badge, Button, Input, Select, Toggle } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText, type TaskFeed } from "./task-feed";
import { AgentMark, useTaskAgentLabel } from "./task-parts";
import { TaskScopeProvider } from "./task-profiles";
import { credit, EarlierVersions, isChanges, ProofMedia, ProofViewer, sortProof } from "./task-proof-media";
import { Section } from "./task-section";
import "../styles/pages/task-proof.css";

const kinds = {
  text: ["Text", "square-terminal", "Test output, logs or written findings"],
  image: ["Screenshot", "image", "What the screen looks like after the change"],
  video: ["Video", "video", "A recording of the flow"],
  file: ["File", "file-text", "PDF, CSV, report or any other file"],
  link: ["Link", "link", "A published page or pull request"],
} as const;

const requestNouns: Record<EvidenceKind, [string, string]> = {
  image: ["a screenshot", "screenshots"],
  video: ["a video", "videos"],
  text: ["text", "text items"],
  file: ["a file", "files"],
  link: ["a link", "links"],
};

function requestSummary(requests: EvidenceRequest[]): string {
  const counts = new Map<EvidenceKind, number>();
  for (const r of requests) counts.set(r.kind, (counts.get(r.kind) ?? 0) + 1);
  const parts = [...counts.entries()].map(([kind, n]) =>
    n === 1 ? requestNouns[kind][0] : `${n} ${requestNouns[kind][1]}`);
  const list = parts.length <= 1 ? parts[0] ?? ""
    : parts.slice(0, -1).join(", ") + " and " + parts[parts.length - 1];
  const byOwner = requests.some((r) => r.source !== "default");
  return (byOwner ? "You asked for " : "Requested proof: ") + list + ".";
}

function Kind({ kind }: { kind: EvidenceKind }) {
  return <span className="proof-kind"><Ic name={kinds[kind][1]} size={13} />{kinds[kind][0]}</span>;
}

interface FieldProps {
  value?: EvidenceRequest[];
  onChange: (items: EvidenceRequest[]) => void;
  defaults?: "Stage" | "Board" | "Task";
  task?: Task;
}

export function ProofField({ value = [], onChange, defaults, task }: FieldProps) {
  const [open, setOpen] = useState(Boolean(task));
  const label = defaults ? defaults + " proof" : "Proof";
  const selected = PROOF_KINDS.filter((kind) => value.some((item) => item.kind === kind));
  const update = (item: EvidenceRequest, patch: Partial<EvidenceRequest>) =>
    onChange(value.map((row) => row === item ? { ...row, ...patch } : row));
  const add = (kind: EvidenceKind) => onChange([...value, {
    kind, description: "", required: true, source: defaults ? "default" : "owner",
  }]);
  return (
    <div className="proof-field">
      <div className="proof-select">
        <span>{label}</span>
        <button type="button" aria-label={label} aria-expanded={open} onClick={() => setOpen(!open)}>
          {selected.length ? selected.map((kind) => <Kind key={kind} kind={kind} />) : "Optional"}
          <Ic name={open ? "chevron-up" : "chevron-down"} size={13} />
        </button>
      </div>
      {open && <div className="proof-options" role="group" aria-label="Proof you want">
        {defaults && <small>A request in the task always comes first.</small>}
        {PROOF_KINDS.map((kind) => {
          const [name, icon, hint] = kinds[kind];
          const rows = value.filter((item) => item.kind === kind);
          return <div className="proof-option" key={kind}>
            <label>
              <Ic name={icon} size={16} />
              <span><b>{kind === "image" ? "Screenshot or picture" : name}</b><small>{hint}</small></span>
              <Toggle checked={!!rows.length} onChange={(on) => on ? add(kind) : onChange(value.filter((item) => item.kind !== kind))} />
            </label>
            {rows.map((item, index) => (
              <div className="proof-input" key={index}>
                <Input aria-label={name + " description"} placeholder="What should it show?"
                  value={item.description} onChange={(event) => update(item, { description: event.target.value })} />
                {!!task?.plan.nodes.length && <Select aria-label={name + " step"} value={item.node_id ?? ""}
                  options={[{ value: "", label: "Any step" }, ...task.plan.nodes.map((n) => ({ value: n.id, label: n.title }))]}
                  onChange={(id) => update(item, { node_id: id || undefined })} />}
                {rows.length > 1 && <Button size="sm" variant="ghost" onClick={() => onChange(value.filter((row) => row !== item))}>Remove</Button>}
              </div>
            ))}
            {!!rows.length && <Button size="sm" variant="ghost" icon="plus" onClick={() => add(kind)}>Add another</Button>}
          </div>;
        })}
      </div>}
    </div>
  );
}

function AskProof({ task, feed, onOpenTask }: { task: Task; feed: TaskFeed; onOpenTask?: (id: string) => void }) {
  const [open, setOpen] = useState(false);
  const [items, setItems] = useState<EvidenceRequest[]>([]);
  const project = feed.scope?.kind === "project";
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  async function submit() {
    setSaving(true);
    setError("");
    try {
      const next = await feed.act(task, { action: "request_evidence", evidence_requests: items });
      setOpen(false);
      setItems([]);
      /* A Done Project task stays as it is: the proof comes from a new one. */
      if (project && next?.id && next.id !== task.id) onOpenTask?.(next.id);
    } catch (err) {
      setError(taskErrorText(err));
    } finally {
      setSaving(false);
    }
  }
  if (!open) return <Button size="sm" icon="plus" onClick={() => setOpen(true)}>Ask for more proof</Button>;
  return <div className="proof-ask">
    {task.state === "done" && <small>{project
      ? "This makes a follow-up task that collects the proof. The finished task stays as it is."
      : "This reopens the task and adds a step. The first result stays in its history."}</small>}
    <ProofField value={items} onChange={setItems} task={task} />
    {error && <p role="alert">{error}</p>}
    <Button size="sm" variant="primary" loading={saving} disabled={saving || !items.length} onClick={submit}>Request proof</Button>
    <Button size="sm" variant="ghost" disabled={saving} onClick={() => { setOpen(false); setError(""); }}>Cancel</Button>
  </div>;
}

function matches(request: EvidenceRequest, item: Evidence) {
  if (item.status !== "valid" && item.status !== "waived") return false;
  if (item.request_id && request.id) return item.request_id === request.id;
  return item.kind === request.kind && (!request.node_id || item.node_id === request.node_id);
}

export function proofTab(task: Task) {
  const count = task.evidence?.filter((item) => item.status !== "waived" && item.status !== "outdated").length;
  return task.evidence?.length || task.evidence_requests?.length || task.allowed_actions.includes("request_evidence")
    ? [{ value: "proof", label: "Proof", icon: "image", count: count || undefined }] : [];
}

interface ProofProps {
  task: Task;
  feed: TaskFeed;
  mode: "panel" | "overview" | "step" | "chat" | "decision";
  node?: string;
  onView?: () => void;
  onHide?: () => void;
  onOpenTask?: (id: string) => void;
}

export function TaskProof(props: ProofProps) {
  return (
    <TaskScopeProvider scope={props.feed.scope}>
      <TaskProofContent {...props} />
    </TaskScopeProvider>
  );
}

function TaskProofContent({ task, feed, mode, node, onView, onHide, onOpenTask }: ProofProps) {
  const labelOf = useTaskAgentLabel(feed.scope);
  const [current, setCurrent] = useState("");
  const [expanded, setExpanded] = useState(false);
  const [earlierOpen, setEarlierOpen] = useState<Record<string, boolean>>({});
  const all = task.evidence ?? [];
  const requests = (task.evidence_requests ?? []).filter((r) => !node || r.node_id === node);
  // Reserve explicit matches first. A capture without a request ID can
  // satisfy one matching request, even when two screenshots were asked for.
  const unmatched = all.filter((item) => !item.request_id);
  const waiting = requests.filter((r) => {
    if (r.id && all.some((item) => item.request_id === r.id && matches(r, item))) return false;
    const at = unmatched.findIndex((item) => matches(r, item));
    if (at < 0) return true;
    unmatched.splice(at, 1);
    return false;
  });
  const items = all.filter((item) => !node || item.node_id === node);
  const active = items.filter((item) => item.status !== "waived" && item.status !== "outdated");
  const outdated = items.filter((item) => item.status === "outdated");
  const waived = items.filter((item) => item.status === "waived");
  const media = [...active, ...outdated];
  const canAsk = (mode === "panel" || mode === "overview") && task.allowed_actions.includes("request_evidence");
  const compact = mode === "chat" || mode === "overview";
  const scope = feed.scope;
  if (!scope || (!items.length && !requests.length && !canAsk)) return null;
  if (mode === "chat" && !active.length && !requests.length && !waived.length && !onHide) return null;
  const preview = compact && !expanded;
  const orderedPreview = sortProof(active);
  const visible = preview ? orderedPreview.slice(0, 3) : media;

  const groupIds = (() => {
    if (preview) return visible.length ? [""] : [];
    const present = new Set(media.map((item) => item.node_id ?? ""));
    const inPlan = task.plan.nodes.map((n) => n.id).filter((id) => present.has(id));
    const extra = [...present].filter((id) => !inPlan.includes(id));
    return [...inPlan, ...extra];
  })();

  const grouped = groupIds.map((id) => {
    const step = preview ? undefined : task.plan.nodes.find((n) => n.id === id);
    const groupCurrent = preview
      ? visible
      : sortProof(active.filter((item) => (item.node_id ?? "") === id));
    const groupOutdated = preview
      ? []
      : sortProof(outdated.filter((item) => (item.node_id ?? "") === id));
    return { id, step, current: groupCurrent, outdated: groupOutdated };
  });

  const viewerCurrent = preview ? orderedPreview : grouped.flatMap((g) => g.current);
  const viewerOutdated = preview ? [] : grouped.flatMap((g) => g.outdated);
  const currentIdx = viewerCurrent.findIndex((item) => item.id === current);
  const outdatedIdx = currentIdx < 0 ? viewerOutdated.findIndex((item) => item.id === current) : -1;
  const viewerMedia = currentIdx >= 0 ? viewerCurrent : viewerOutdated;
  const viewerIndex = currentIdx >= 0 ? currentIdx : outdatedIdx;

  const onlyWaiting = mode === "chat" && !active.length && !!requests.length;
  const toggleEarlier = (id: string) => setEarlierOpen((prev) => ({ ...prev, [id]: !prev[id] }));
  const toggleExpanded = onView ?? (() => setExpanded(!expanded));

  const body = <>
    {mode === "panel" && !!requests.length && <p className="proof-requested">{requestSummary(requests)}</p>}
    {!onlyWaiting && waiting.map((r, i) => <small key={i}>Waiting for: {r.description || kinds[r.kind][0]}</small>)}
    {waived.map((item) =>
      <small key={item.id}>{item.title || requests.find((r) => r.id === item.request_id)?.description || kinds[item.kind][0]} · Continued without it</small>)}
    {grouped.map(({ id, step, current: stepCurrent, outdated: stepOutdated }) => {
      const showHead = Boolean(step && !node && mode !== "decision");
      const singleText = showHead && stepCurrent.length === 1 && stepCurrent[0]!.kind === "text" && !isChanges(stepCurrent[0]!)
        ? stepCurrent[0]! : null;
      const headAgent = step?.assignee ? labelOf(step.assignee) : singleText ? credit(singleText, labelOf) : "";
      return <div className="proof-group" key={id}>
        {showHead && step && <div className="proof-head">
          {step.assignee && <AgentMark name={step.assignee} size={20} device={scope.device} />}
          <b>{step.title}</b>
          {headAgent && <span className="proof-agent">{headAgent}</span>}
          {singleText && <button type="button" className="proof-more" onClick={() => setCurrent(singleText.id)}>Show all</button>}
        </div>}
        {!!stepCurrent.length && <div className={preview ? "proof-grid is-compact" : "proof-grid"}>
          {stepCurrent.map((item) =>
            <ProofMedia key={item.id} {...{ scope, task, item, labelOf }} compact={preview}
              inlineHeader={item === singleText} stepAssignee={showHead ? step?.assignee : undefined}
              open={() => setCurrent(item.id)} />)}
          {mode === "chat" && preview && orderedPreview.length > visible.length &&
            <button type="button" className="proof-tile proof-extra" aria-label="More proof"
              onClick={onView ?? (() => setCurrent(orderedPreview[visible.length]!.id))}>+{orderedPreview.length - visible.length}</button>}
        </div>}
        {!!stepOutdated.length && <EarlierVersions scope={scope} task={task} items={stepOutdated}
          open={Boolean(earlierOpen[id])} onToggle={() => toggleEarlier(id)} onOpen={setCurrent} />}
      </div>;
    })}
    {mode === "chat" && (!!active.length || onHide) && <Button size="sm" icon={onHide ? "panel-right-close" : "image"}
      onClick={onHide ?? toggleExpanded}>
      {onHide ? "Hide proof" : expanded ? "Show less" : "View all proof"}
    </Button>}
    {canAsk && <AskProof task={task} feed={feed} onOpenTask={onOpenTask} />}
    {viewerIndex >= 0 && <ProofViewer {...{ task, scope, labelOf }} media={viewerMedia} index={viewerIndex}
      move={(at) => setCurrent(viewerMedia[at]?.id ?? "")} />}
  </>;

  if (mode === "overview") {
    const summary = active.length
      ? active.length + (active.length === 1 ? " item" : " items")
      : waiting.length ? waiting.length + " waiting" : "";
    const actions = (!!active.length || !!outdated.length) ? (
      <Button size="sm" variant="ghost" onClick={toggleExpanded}>{expanded ? "Show less" : "View all"}</Button>
    ) : null;
    return (
      <Section id="overview.proof" title="Proof" summary={summary} defaultOpen={false} attention={waiting.length > 0} actions={actions}>
        <div className="task-proof proof-overview">{body}</div>
      </Section>
    );
  }

  return <section className={"task-proof proof-" + mode} aria-label="Proof">
    {mode !== "panel" && mode !== "decision" && <div className="proof-head">
      <b>Proof</b>
      {onlyWaiting && [...new Set(requests.map((r) => r.kind))].map((kind) => <Kind key={kind} kind={kind} />)}
      {onlyWaiting && <Badge tone="gray">Waiting</Badge>}
    </div>}
    {body}
  </section>;
}
