import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import type {
  BlockAction,
  FormField,
  QuestionAnswerRequest,
  QuestionBlock,
  QuestionBlockState,
  QuestionEvent,
} from "../api/questions";
import { Markdown } from "../lib/markdown";

const HOLD_MS = 1200;

/* Quiet actions go last, after the ones a reader should look at first. */
function orderedActions(actions: BlockAction[]): BlockAction[] {
  return [...actions].sort((a, b) => Number(a.style === "quiet") - Number(b.style === "quiet"));
}

function isDestructiveBlock(block: QuestionBlock): boolean {
  if (block.destructive) {
    return true;
  }
  const risk = (block.risk || "").toLowerCase();
  if (["bash", "write", "workflow", "owner", "exec", "admin"].includes(risk)) {
    return true;
  }
  return Boolean(block.actions?.some((a) => a.hold_to_confirm || a.style === "danger"));
}

function HoldButton({
  action,
  disabled,
  onTrigger,
}: {
  action: BlockAction;
  disabled: boolean;
  onTrigger: () => void;
}) {
  const [progress, setProgress] = useState(0);
  const timerRef = useRef<number | null>(null);
  const startRef = useRef(0);

  function stopHold() {
    if (timerRef.current !== null) {
      window.clearInterval(timerRef.current);
      timerRef.current = null;
    }
    setProgress(0);
  }

  useEffect(() => stopHold, []);

  function startHold() {
    if (disabled) {
      return;
    }
    stopHold();
    startRef.current = Date.now();
    timerRef.current = window.setInterval(() => {
      const pct = Math.min(1, (Date.now() - startRef.current) / HOLD_MS);
      setProgress(pct);
      if (pct >= 1) {
        stopHold();
        onTrigger();
      }
    }, 30);
  }

  return (
    <button
      type="button"
      className={`btn ${action.style === "danger" ? "btn-danger" : "btn-primary"} qb-hold-btn`}
      disabled={disabled}
      aria-label={`${action.label} (hold to confirm)`}
      onPointerDown={startHold}
      onPointerUp={stopHold}
      onPointerLeave={stopHold}
      onPointerCancel={stopHold}
      onKeyDown={(e) => {
        if ((e.key === " " || e.key === "Enter") && !e.repeat) {
          startHold();
        }
      }}
      onKeyUp={(e) => {
        if (e.key === " " || e.key === "Enter") {
          stopHold();
        }
      }}
    >
      <span
        className="qb-hold-fill"
        style={{ width: `${Math.round(progress * 100)}%` }}
        aria-hidden="true"
      />
      <span className="qb-hold-label">
        {progress > 0 ? "Hold…" : `${action.label} (hold)`}
      </span>
    </button>
  );
}

export interface QuestionBlockCardProps {
  question: QuestionEvent;
  block: QuestionBlock;
  state?: QuestionBlockState;
  chosenAction?: string;
  chosenValues?: Record<string, string>;
  readOnly?: boolean;
  busy?: boolean;
  onSubmit?: (question: QuestionEvent, body: QuestionAnswerRequest) => Promise<unknown>;
}

export function QuestionBlockCard({
  question,
  block,
  state = "pending",
  chosenAction = "",
  chosenValues,
  readOnly = false,
  busy = false,
  onSubmit,
}: QuestionBlockCardProps) {
  const [values, setValues] = useState<Record<string, string>>(() => {
    const init: Record<string, string> = {};
    for (const f of block.fields || []) {
      init[f.id] = f.default ?? (f.type === "checkbox" ? "false" : "");
    }
    return init;
  });
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  const frozen = state !== "pending" || readOnly;
  const working = busy || pending;
  const destructive = isDestructiveBlock(block);

  async function submitAction(actionId: string, formValues?: Record<string, string>) {
    if (frozen || working || !onSubmit) {
      return;
    }
    setPending(true);
    setError("");
    try {
      await onSubmit(question, {
        action_id: actionId,
        ...(formValues ? { values: formValues } : {}),
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not submit response.");
    } finally {
      setPending(false);
    }
  }

  function validateForm(): string | null {
    for (const field of block.fields || []) {
      if (field.required) {
        const val = (values[field.id] || "").trim();
        if (!val || (field.type === "checkbox" && val !== "true")) {
          return `${field.label} is required.`;
        }
      }
    }
    return null;
  }

  function handleFormSubmit(event: FormEvent) {
    event.preventDefault();
    const issue = validateForm();
    if (issue) {
      setError(issue);
      return;
    }
    const primaryAction =
      block.actions?.find((a) => a.style !== "secondary")?.id ||
      block.actions?.[0]?.id ||
      "submit";
    void submitAction(primaryAction, values);
  }

  function renderField(field: FormField) {
    const val = frozen && chosenValues ? chosenValues[field.id] ?? "" : values[field.id] ?? "";
    const id = `qb-field-${question.request_id}-${field.id}`;
    switch (field.type) {
      case "textarea":
        return (
          <textarea
            id={id}
            className="qb-input"
            value={val}
            placeholder={field.placeholder}
            required={field.required}
            disabled={frozen || working}
            onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
          />
        );
      case "select":
        return (
          <select
            id={id}
            className="qb-input"
            value={val}
            required={field.required}
            disabled={frozen || working}
            onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
          >
            <option value="">{field.placeholder || "Select…"}</option>
            {(field.options || []).map((opt) => (
              <option key={opt} value={opt}>
                {opt}
              </option>
            ))}
          </select>
        );
      case "checkbox":
        return (
          <input
            id={id}
            type="checkbox"
            checked={val === "true"}
            disabled={frozen || working}
            onChange={(e) =>
              setValues((prev) => ({ ...prev, [field.id]: e.target.checked ? "true" : "false" }))
            }
          />
        );
      case "number":
        return (
          <input
            id={id}
            type="number"
            className="qb-input"
            value={val}
            placeholder={field.placeholder}
            required={field.required}
            disabled={frozen || working}
            onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
          />
        );
      default:
        return (
          <input
            id={id}
            type="text"
            className="qb-input"
            value={val}
            placeholder={field.placeholder}
            required={field.required}
            disabled={frozen || working}
            onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
          />
        );
    }
  }

  return (
    <section
      className={`question-card qb-card qb-kind-${block.kind}${frozen ? " is-frozen" : ""}`}
      data-block-kind={block.kind}
      data-block-state={state}
      aria-label={block.title || block.kind}
    >
      <div className="qb-head">
        {block.title ? <h3 className="qb-title">{block.title}</h3> : null}
        {block.source ? <span className="qb-source">{block.source}</span> : null}
        {destructive && block.risk ? (
          <span className="qb-badge qb-risk">{block.risk}</span>
        ) : null}
        {state !== "pending" ? (
          <span className={`qb-badge qb-state-${state}`}>{state}</span>
        ) : null}
      </div>

      {block.body ? (
        <div className="qb-body">
          <Markdown text={block.body} />
        </div>
      ) : null}

      {block.rows?.length || block.text ? (
        <div className="qb-paper">
          {block.rows?.length ? (
            <dl className="qb-rows">
              {block.rows.map((row, index) => (
                <div key={index}>
                  <dt>{row.label}</dt>
                  <dd>{row.value}</dd>
                </div>
              ))}
            </dl>
          ) : null}
          {block.text ? <p className="qb-text">{block.text}</p> : null}
        </div>
      ) : null}

      {block.kind === "confirm" ? (
        <div className="qb-actions">
          {orderedActions(block.actions || []).map((action) => {
            const mustHold =
              action.hold_to_confirm || (destructive && action.style === "danger");
            const chosen = chosenAction && chosenAction === action.id;
            if (mustHold && !frozen) {
              return (
                <HoldButton
                  key={action.id}
                  action={action}
                  disabled={working}
                  onTrigger={() => void submitAction(action.id)}
                />
              );
            }
            return (
              <button
                key={action.id}
                type="button"
                className={`btn ${action.style === "danger" ? "btn-danger" : action.style === "primary" ? "btn-primary" : action.style === "quiet" ? "btn-ghost btn-sm qb-quiet" : block.source ? "btn-secondary" : "btn-ghost"}${chosen ? " is-chosen" : ""}`}
                disabled={frozen || working}
                onClick={() => void submitAction(action.id)}
              >
                {action.label}
              </button>
            );
          })}
        </div>
      ) : null}

      {block.kind === "quick_replies" ? (
        <div className="qb-chips">
          {(block.quick_replies || []).map((reply) => (
            <button
              key={reply.id}
              type="button"
              className={`btn btn-ghost btn-sm qb-chip${chosenAction === reply.id ? " is-chosen" : ""}`}
              disabled={frozen || working}
              onClick={() => void submitAction(reply.id)}
            >
              {reply.label}
            </button>
          ))}
        </div>
      ) : null}

      {block.kind === "form" ? (
        <form className="qb-form" onSubmit={handleFormSubmit}>
          {(block.fields || []).map((field) => (
            <label
              key={field.id}
              className={`qb-field${field.type === "checkbox" ? " is-check" : ""}`}
              htmlFor={`qb-field-${question.request_id}-${field.id}`}
            >
              <span className="qb-label">
                {field.label}
                {field.required ? <span className="qb-req"> *</span> : null}
              </span>
              {renderField(field)}
            </label>
          ))}
          <div className="qb-actions">
            {(block.actions && block.actions.length > 0
              ? block.actions
              : [{ id: "submit", label: "Submit", style: "primary" as const }]
            ).map((action) => {
              const isSecondary = action.style === "secondary";
              return (
                <button
                  key={action.id}
                  type={isSecondary ? "button" : "submit"}
                  className={`btn ${isSecondary ? "btn-ghost" : action.style === "danger" ? "btn-danger" : "btn-primary"}`}
                  disabled={frozen || working}
                  onClick={
                    isSecondary ? () => void submitAction(action.id) : undefined
                  }
                >
                  {action.label}
                </button>
              );
            })}
          </div>
        </form>
      ) : null}

      {error ? (
        <p className="qb-error" role="alert">
          {error}
        </p>
      ) : null}
    </section>
  );
}
