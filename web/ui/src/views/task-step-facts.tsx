import { useState } from "react";
import type { ReactNode } from "react";
import { artifactURL } from "../api/orchestration";
import type { Task, TaskArtifact, TaskAttempt, TaskNode, TaskScope } from "../api/orchestration";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { dateTimeOf, nodeLook, plainReason, summaryText } from "./task-model";
import { DecisionText, ERROR_FOLD } from "./decision-text";
import { InlineError, StatusGlyph } from "./task-parts";
import { canPreview, earlierVersions, failureText, progressWords, shortDigest, versionName } from "./task-plan-model";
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
  return (
    <section className="tk-section" aria-label={title}>
      <h3>{title}</h3>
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
    </section>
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
          Preview
        </a>
      ) : null}
      <a className="btn btn-ghost btn-sm" href={artifactURL(scope, task.id, item, true)} download aria-label={"Download " + name}>
        <Ic name="download" size={13} />
        Download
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

/* One result with its version, and the versions before it on demand. */
function ArtifactRow({ scope, task, item, onRestore }: ArtifactProps & { item: TaskArtifact }) {
  const [open, setOpen] = useState(false);
  const earlier = earlierVersions(task, item);
  const facts = [
    item.version ? "Version " + item.version : "",
    item.validation === "verified" ? "Checked by Lana" : item.validation === "reported" ? "Reported by the agent, not checked" : "",
  ].filter(Boolean);
  const canRestore = task.allowed_actions.includes("restore_artifact");
  const detail = item.detail && item.detail !== item.path ? summaryText(item.detail) : "";
  return (
    <li className="tk-artifact">
      <Ic name={item.kind === "contract" ? "handshake" : item.kind === "code" ? "git-commit-horizontal" : "file-text"} size={15} />
      <span className="tk-row-text">
        <b>{item.title}</b>
        {detail ? <span>{detail}</span> : null}
        {facts.length || item.digest ? (
          <span>
            {facts.join(" · ")}
            {facts.length && item.digest ? " · " : null}
            <Digest value={item.digest} />
          </span>
        ) : null}
        {earlier.length ? (
          <button type="button" className="tk-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
            {(open ? "Hide " : "Show ") + earlier.length + (earlier.length === 1 ? " earlier version" : " earlier versions")}
            <Ic name={open ? "chevron-up" : "chevron-down"} size={12} />
          </button>
        ) : null}
      </span>
      <FileLinks scope={scope} task={task} item={item} />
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

export function ArtifactList({ title, items, ...row }: ArtifactProps & { title: string; items: TaskArtifact[] }) {
  if (!items.length) return null;
  return (
    <section className="tk-section" aria-label={title}>
      <h3>{title}</h3>
      <ul className="tk-rows">
        {items.map((item) => (
          <ArtifactRow key={item.id || item.title} item={item} {...row} />
        ))}
      </ul>
    </section>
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

/* The parts of one run that an older daemon does not send. */
export function AttemptFacts({ task, attempt }: { task: Task; attempt: TaskAttempt }) {
  const { result, inputs = [], progress } = attempt;
  const failure = failureText(attempt);
  const summary = result?.summary || summaryText(attempt.summary ?? "");
  const source = (id: string) => task.plan.nodes.find((n) => n.id === id)?.title ?? "";
  return (
    <div className="tk-attempt-facts">
      {failure ? <InlineError>{failure}</InlineError> : null}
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
