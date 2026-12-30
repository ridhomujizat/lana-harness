import { useId, useState } from "react";
import type { ReactNode } from "react";
import { artifactURL } from "../api/orchestration";
import type { Task, TaskArtifact, TaskAttempt, TaskNode, TaskScope } from "../api/orchestration";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { attemptsOf, dateTimeOf, nodeLook, plainReason, stepOrder, summaryText } from "./task-model";
import { DecisionText, ERROR_FOLD } from "./decision-text";
import { InlineError, StatusGlyph } from "./task-parts";
import { canPreview, earlierVersions, errorText, failureText, progressWords, shortDigest, versionName } from "./task-plan-model";
import { Section } from "./task-section";
import "../styles/pages/task-plan.css";

/* Spec 99, the Project task graph: what a step worked from, what it made and
   what its agent says about it. */

function Digest({ value }: { value?: string }) {
  if (!value) return null;
  return (
    <span className="tk-mono tk-digest" data-tip={value}>
      {shortDigest(value)}
    </span>
  );
}

/* The steps around a step, as a way to get there. */
export function StepLinks({ title, nodes, onSelect }: { title: string; nodes: TaskNode[]; onSelect: (id: string) => void }) {
  if (!nodes.length) return null;
  const id = "step.links." + title.toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_|_$/g, "");
  const summary = nodes.length === 1 ? nodes[0]!.title : nodes.length + " steps";
  return (
    <Section id={id} title={title} summary={summary} defaultOpen={false}>
      <ul className="tk-rows tk-steplinks">
        {nodes.map((node) => (
          <li key={node.id}>
            <button type="button" className="tk-link-row" onClick={() => onSelect(node.id)}>
              <StatusGlyph glyph={nodeLook(node.state).glyph} size={14} />
              <span className="tk-row-text">
                <b>{node.title}</b>
              </span>
              <span className="tk-muted tk-steplink-state">{nodeLook(node.state).label}</span>
            </button>
          </li>
        ))}
      </ul>
    </Section>
  );
}

function FileLinks({ scope, task, item }: { scope: TaskScope | null; task: Task; item: TaskArtifact }) {
  const url = scope ? artifactURL(scope, task.id, item) : "";
  if (!scope || !url) return null;
  const name = item.name || item.title;
  return (
    <span className="tk-file-links">
      {canPreview(item) ? (
        <a className="btn btn-ghost btn-sm" href={url} target="_blank" rel="noreferrer" aria-label={"Preview " + name}>
          <Ic name="eye" size={13} />
          <span className="tk-link-label">Preview</span>
        </a>
      ) : null}
      <a className="btn btn-ghost btn-sm" href={artifactURL(scope, task.id, item, true)} download aria-label={"Download " + name}>
        <Ic name="download" size={13} />
        <span className="tk-link-label">Download</span>
      </a>
    </span>
  );
}

interface ArtifactProps {
  scope: TaskScope | null;
  task: Task;
  /* Asks to make an earlier version the current one again. */
  onRestore: (item: TaskArtifact) => void;
}

function artifactDetail(item: TaskArtifact): string {
  return item.detail && item.detail !== item.path ? summaryText(item.detail) : "";
}

function artifactMeta(item: TaskArtifact): string {
  const version = item.version ? "v" + item.version : "";
  const validation =
    item.validation === "verified"
      ? "Checked by Lana"
      : item.validation === "reported"
        ? "Reported by the agent, not checked"
        : "";
  return [version, validation].filter(Boolean).join(" · ");
}

/* One result with its version, and the versions before it on demand. */
function ArtifactRow({
  scope,
  task,
  item,
  onRestore,
  sharedDetail,
}: ArtifactProps & { item: TaskArtifact; sharedDetail?: string }) {
  const [open, setOpen] = useState(false);
  const earlier = earlierVersions(task, item);
  const canRestore = task.allowed_actions.includes("restore_artifact");
  const detail = artifactDetail(item);
  const meta = artifactMeta(item);
  const name = item.name || item.title;
  return (
    <li className="tk-artifact">
      <span className="tk-artifact-main">
        <Ic name={item.kind === "contract" ? "handshake" : item.kind === "code" ? "git-commit-horizontal" : "file-text"} size={15} />
        <span className="tk-artifact-name" data-tip-compact={name}>
          {item.title}
        </span>
        {meta ? (
          <span className="tk-artifact-meta" data-tip={item.digest || undefined}>
            {meta}
          </span>
        ) : null}
        <FileLinks scope={scope} task={task} item={item} />
      </span>
      {detail && detail !== sharedDetail ? <span className="tk-artifact-detail tk-clamp-2">{detail}</span> : null}
      {earlier.length ? (
        <button type="button" className="tk-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
          {(open ? "Hide " : "Show ") + earlier.length + (earlier.length === 1 ? " earlier version" : " earlier versions")}
          <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
        </button>
      ) : null}
      {open ? (
        <ul className="tk-rows tk-versions">
          {earlier.map((old) => (
            <li key={old.id}>
              <span className="tk-row-text">
                <span>
                  {[old.kind === "original" ? "Your file from before" : "Version " + (old.version || "unknown"), dateTimeOf(old.at ?? "")].filter(Boolean).join(" · ")}
                  {old.digest ? " · " : null}
                  <Digest value={old.digest} />
                </span>
              </span>
              <FileLinks scope={scope} task={task} item={old} />
              {canRestore && (old.stored || old.kind === "contract") ? (
                <Button size="sm" variant="ghost" icon="undo-2" aria-label={"Restore " + versionName(old)} onClick={() => onRestore(old)}>
                  Restore
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
    </li>
  );
}

interface ArtifactGroup {
  key: string;
  title: string;
  items: TaskArtifact[];
}

/* Results belong to the step that made them, in plan order. Files without a
   step stay together at the end. */
function artifactGroups(task: Task, items: TaskArtifact[]): ArtifactGroup[] {
  const nodes = stepOrder(task.plan);
  const known = new Set(nodes.map((node) => node.id));
  const groups: ArtifactGroup[] = [];
  for (const node of nodes) {
    const mine = items.filter((item) => item.node_id === node.id);
    if (mine.length) groups.push({ key: node.id, title: node.title || node.id, items: mine });
  }
  const rest = items.filter((item) => !item.node_id || !known.has(item.node_id));
  if (rest.length) groups.push({ key: "other", title: "Other", items: rest });
  return groups;
}

function ArtifactGroupView({
  title,
  items,
  startOpen,
  ...row
}: ArtifactProps & { title: string; items: TaskArtifact[]; startOpen: boolean }) {
  const [open, setOpen] = useState(startOpen);
  const bodyId = useId();
  const details = items.map(artifactDetail);
  const shared = details[0] && details.every((detail) => detail === details[0]) ? details[0] : "";
  const count = items.length === 1 ? "1 file" : items.length + " files";
  return (
    <div className="tk-result-group">
      <button type="button" className="tk-sec-toggle" aria-expanded={open} aria-controls={bodyId} onClick={() => setOpen(!open)}>
        <Ic name="chevron-right" size={14} className="tk-sec-chev" />
        <span className="tk-sec-title">{title}</span>
        <span className="tk-sec-sum">{count}</span>
      </button>
      {shared ? <p className="tk-result-shared tk-clamp-2">{shared}</p> : null}
      {open ? (
        <ul id={bodyId} className="tk-rows tk-result-list">
          {items.map((item) => (
            <ArtifactRow key={item.id || item.title} item={item} sharedDetail={shared} {...row} />
          ))}
        </ul>
      ) : null}
    </div>
  );
}

export function ArtifactList({
  title,
  items,
  sectionId,
  defaultOpen = true,
  summary,
  ...row
}: ArtifactProps & { title: string; items: TaskArtifact[]; sectionId?: string; defaultOpen?: boolean; summary?: string }) {
  if (!items.length) return null;
  const id = sectionId ?? "section." + title.toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_|_$/g, "");
  const groups = artifactGroups(row.task, items);
  const single = groups.length === 1;
  return (
    <Section id={id} title={title} summary={summary ?? items.length + (items.length === 1 ? " file" : " files")} defaultOpen={defaultOpen}>
      <div className="tk-result-groups">
        {groups.map((group) => (
          <ArtifactGroupView key={group.key} title={group.title} items={group.items} startOpen={single} {...row} />
        ))}
      </div>
    </Section>
  );
}

/* Why the step runs again, and what it did not have to do again. */
export function Recovery({ text }: { text?: string }) {
  if (!text) return null;
  return (
    <div className="tk-recovery">
      <Ic name="history" size={14} />
      <DecisionText text={plainReason(summaryText(text))} {...ERROR_FOLD} />
    </div>
  );
}

const CLAIM: Record<string, { label: string; tone: "gray" | "red" }> = {
  passed: { label: "Says it passed", tone: "gray" },
  failed: { label: "Says it failed", tone: "red" },
  not_run: { label: "Not run", tone: "gray" },
};

function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="tk-attempt-part">
      <h4>{title}</h4>
      {children}
    </div>
  );
}

const AUTO: Record<string, string> = { model: "the model", effort: "the effort", account: "the account", device: "the laptop" };

/* What Lana chose by itself for this run, and what that costs. */
function assignmentLines(attempt: TaskAttempt): string[] {
  const auto = (attempt.auto ?? []).map((key) => AUTO[key] ?? key);
  const last = auto.pop();
  return [
    last ? "Lana chose " + (auto.length ? auto.join(", ") + " and " : "") + last + "." : "",
    attempt.paid ? "Paid by use: each call costs money." : "",
    attempt.quota_back ? "The quota " + (attempt.account ? "of " + attempt.account + " " : "") + "ran out. It is back " + dateTimeOf(attempt.quota_back) + "." : "",
  ].filter(Boolean);
}

/* Each text after its first label, so two wordings of the same error meet. */
function errorCore(text: string): string {
  const at = text.indexOf(": ");
  return (at >= 0 ? text.slice(at + 2) : text).trim().toLowerCase();
}

/* Only a text above that holds the whole error may hide it below. */
function sameError(above: string, error: string): boolean {
  const core = errorCore(error);
  return Boolean(core) && errorCore(above).includes(core);
}

/* True when the decision or reason above the attempts already says the same. */
function shownAbove(task: Task, attempt: TaskAttempt, text: string): boolean {
  if (!text.trim()) return false;
  const node = task.plan.nodes.find((n) => n.id === attempt.node_id);
  const decision = task.decisions.find((d) => d.pending && d.node_id === attempt.node_id);
  const lines = [node?.reason ?? ""];
  if (node?.reason) lines.push(plainReason(summaryText(node.reason)));
  if (decision) lines.push(decision.reason, plainReason(summaryText(decision.reason)));
  return lines.some((line) => line && sameError(line, text));
}

/* The short sentence of a failure: its code, or the start of its own words. */
function shortFailure(attempt: TaskAttempt, failure: string): string {
  if (attempt.error_code) return errorText(attempt.error_code);
  const dot = failure.indexOf(". ");
  const colon = failure.indexOf(": ");
  const ends = [dot, colon].filter((at) => at > 0);
  return ends.length ? failure.slice(0, Math.min(...ends)) : failure;
}

/* The parts of one run that an older daemon does not send. */
export function AttemptFacts({ task, attempt }: { task: Task; attempt: TaskAttempt }) {
  const { result, inputs = [], progress } = attempt;
  const newest = attemptsOf(task, attempt.node_id)[0];
  const old = Boolean(newest && newest.id !== attempt.id);
  const failure = failureText(attempt);
  const same = failure ? shownAbove(task, attempt, failure) : false;
  const short = failure ? shortFailure(attempt, failure) : "";
  const summary = result?.summary || summaryText(attempt.summary ?? "");
  const source = (id: string) => task.plan.nodes.find((n) => n.id === id)?.title ?? "";
  return (
    <div className="tk-attempt-facts">
      {failure && old ? (
        <InlineError quiet>{failure}</InlineError>
      ) : failure && same ? (
        <InlineError quiet>{short}</InlineError>
      ) : failure ? (
        <InlineError>{failure}</InlineError>
      ) : null}
      <Recovery text={attempt.recovery} />
      {assignmentLines(attempt).map((line) => (
        <p key={line} className="tk-attempt-line tk-muted">{line}</p>
      ))}
      {progress ? <p className="tk-attempt-line">Progress: {progressWords(progress)}</p> : null}
      {summary && result ? (
        <Part title="What the agent reported">
          <p className="tk-pre tk-attempt-line">{summary}</p>
        </Part>
      ) : null}
      {result?.input_problem ? (
        <Part title="Input it could not use">
          <p className="tk-attempt-line">
            <b>{result.input_problem.name || "An input"}</b>
            {result.input_problem.version ? " (version " + result.input_problem.version + ")" : ""}: {result.input_problem.reason}
          </p>
          {result.input_problem.evidence ? <p className="tk-attempt-line tk-muted">{result.input_problem.evidence}</p> : null}
        </Part>
      ) : null}
      {result?.checks.length ? (
        <Part title="Checks the agent says it ran">
          <ul className="tk-claims">
            {result.checks.map((check, index) => {
              const claim = CLAIM[check.status] ?? { label: check.status || "Unknown", tone: "gray" as const };
              return (
                <li key={index}>
                  <span className="tk-row-text">
                    <b>{check.name}</b>
                    {check.detail ? <span>{check.detail}</span> : null}
                  </span>
                  <Badge tone={claim.tone} className="tk-badge">{claim.label}</Badge>
                </li>
              );
            })}
          </ul>
          <p className="tk-attempt-line tk-muted">Its own words. Only the checks of Lana count.</p>
        </Part>
      ) : null}
      {inputs.length ? (
        <Part title="Worked from">
          <ul className="tk-claims">
            {inputs.map((input, index) => (
              <li key={index}>
                <span className="tk-row-text">
                  <b>{input.name || source(input.producer_node) || "An input"}</b>
                  <span>
                    {[input.version ? "Version " + input.version : "Version unknown", input.name && source(input.producer_node) ? "from " + source(input.producer_node) : ""]
                      .filter(Boolean)
                      .join(" · ")}
                    {input.digest ? " · " : null}
                    <Digest value={input.digest} />
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </Part>
      ) : null}
    </div>
  );
}
