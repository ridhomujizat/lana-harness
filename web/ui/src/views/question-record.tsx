import { normalizeQuestions } from "./question";

/* One answered or unavailable ask_user call, rendered in the chat timeline.
   The input and output may each be a JSON string or an object. */

export interface QuestionStepSource {
  name: string;
  status: string;
  input: unknown;
  output: unknown;
}

export interface QuestionRecordEntry {
  text: string;
  answer: string;
  skipped: boolean;
  unavailable: string;
}

export interface QuestionRecordLine {
  label: string;
  value: string;
}

export interface QuestionRecordBlock {
  title: string;
  body: string;
  answer: string;
  lines: QuestionRecordLine[];
  unavailable: string;
}

export interface QuestionRecordData {
  questions: QuestionRecordEntry[];
  block: QuestionRecordBlock | null;
}

interface ParsedBlock {
  kind: "confirm" | "quick_replies" | "form";
  title: string;
  body: string;
  actions: Array<{ id: string; label: string }>;
  quickReplies: Array<{ id: string; label: string }>;
  fields: Array<{ id: string; label: string; type: string }>;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (typeof value === "string") {
    const text = value.trim();
    if (!text) {
      return null;
    }
    try {
      const parsed: unknown = JSON.parse(text);
      return parsed && typeof parsed === "object" && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : null;
    } catch {
      return null;
    }
  }
  if (value && typeof value === "object" && !Array.isArray(value)) {
    return value as Record<string, unknown>;
  }
  return null;
}

function textOf(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function recordList(value: unknown): Array<Record<string, unknown>> {
  if (!Array.isArray(value)) {
    return [];
  }
  const list: Array<Record<string, unknown>> = [];
  for (const item of value) {
    if (item && typeof item === "object" && !Array.isArray(item)) {
      list.push(item as Record<string, unknown>);
    }
  }
  return list;
}

function parseBlock(raw: unknown): ParsedBlock | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const value = raw as Record<string, unknown>;
  const kind = textOf(value.kind);
  if (kind !== "confirm" && kind !== "quick_replies" && kind !== "form") {
    return null;
  }
  return {
    kind,
    title: textOf(value.title),
    body: textOf(value.body),
    actions: recordList(value.actions).map((item) => ({
      id: textOf(item.id),
      label: textOf(item.label),
    })),
    quickReplies: recordList(value.quick_replies).map((item) => ({
      id: textOf(item.id),
      label: textOf(item.label),
    })),
    fields: recordList(value.fields).map((item) => ({
      id: textOf(item.id),
      label: textOf(item.label),
      type: textOf(item.type),
    })),
  };
}

function unavailableLabel(reason: unknown): string {
  const text = textOf(reason);
  if (text === "timeout") {
    return "No answer (expired)";
  }
  if (text === "chat_reply") {
    return "Answered in chat";
  }
  if (text === "cancelled" || text === "interrupted") {
    return "Cancelled";
  }
  return "No answer";
}

function formValue(field: { type: string }, raw: unknown): string {
  const text = String(raw);
  if (field.type === "checkbox") {
    if (text === "true") {
      return "Yes";
    }
    if (text === "false") {
      return "No";
    }
  }
  return text;
}

export function questionRecordOf(
  step: QuestionStepSource
): QuestionRecordData | null {
  if (!step || step.name !== "ask_user" || step.status !== "success") {
    return null;
  }
  const output = asRecord(step.output);
  if (!output) {
    return null;
  }
  const status = textOf(output.status);
  if (status !== "answered" && status !== "unavailable") {
    return null;
  }
  const input = asRecord(step.input) || {};
  const questions = normalizeQuestions(input.questions);
  const block = parseBlock(input.block);
  if (questions.length === 0 && !block) {
    return null;
  }

  const unavailable =
    status === "unavailable" ? unavailableLabel(output.reason) : "";
  const answers = Array.isArray(output.answers) ? output.answers : [];
  const entries: QuestionRecordEntry[] = questions.map((question, index) => {
    if (unavailable) {
      return {
        text: question.text,
        answer: "",
        skipped: false,
        unavailable,
      };
    }
    const rawAnswer = answers[index];
    const answer =
      rawAnswer && typeof rawAnswer === "object"
        ? (rawAnswer as Record<string, unknown>)
        : null;
    if (!answer || answer.skipped === true) {
      return {
        text: question.text,
        answer: "",
        skipped: true,
        unavailable: "",
      };
    }
    const selected: string[] = [];
    if (Array.isArray(answer.selected)) {
      for (const item of answer.selected) {
        if (typeof item === "string" && item) {
          selected.push(item);
        } else if (typeof item === "number") {
          const label = question.options[item]?.label;
          if (label) {
            selected.push(label);
          }
        }
      }
    }
    const other = textOf(answer.other).trim();
    const parts = other ? [...selected, other] : selected;
    if (parts.length === 0) {
      return {
        text: question.text,
        answer: "",
        skipped: true,
        unavailable: "",
      };
    }
    return {
      text: question.text,
      answer: parts.join(", "),
      skipped: false,
      unavailable: "",
    };
  });

  let blockRecord: QuestionRecordBlock | null = null;
  if (block) {
    const base = { title: block.title, body: block.body };
    if (unavailable) {
      blockRecord = {
        ...base,
        answer: "",
        lines: [],
        unavailable,
      };
    } else if (block.kind === "form") {
      const values =
        output.values &&
        typeof output.values === "object" &&
        !Array.isArray(output.values)
          ? (output.values as Record<string, unknown>)
          : {};
      const lines: QuestionRecordLine[] = [];
      for (const field of block.fields) {
        const raw = values[field.id];
        if (raw === undefined || raw === null || String(raw) === "") {
          continue;
        }
        lines.push({
          label: field.label || field.id,
          value: formValue(field, raw),
        });
      }
      blockRecord = {
        ...base,
        answer: "",
        lines,
        unavailable: "",
      };
    } else {
      const actionId = textOf(output.action_id);
      const match =
        block.actions.find((item) => item.id === actionId) ||
        block.quickReplies.find((item) => item.id === actionId);
      blockRecord = {
        ...base,
        answer: actionId ? match?.label || actionId : "",
        lines: [],
        unavailable: "",
      };
    }
  }

  return { questions: entries, block: blockRecord };
}

export function QuestionRecord({ step }: { step: QuestionStepSource }) {
  const record = questionRecordOf(step);
  if (!record) {
    return null;
  }
  return (
    <div className="turn-question">
      {record.questions.map((entry, index) => (
        <div className="turn-question-item" key={"question-" + index}>
          <p className="turn-question-text">{entry.text}</p>
          {entry.unavailable ? (
            <p className="turn-question-muted">{entry.unavailable}</p>
          ) : entry.skipped ? (
            <p className="turn-question-muted">Skipped</p>
          ) : (
            <p className="turn-question-answer">
              <span className="sr-only">Your answer: </span>
              {entry.answer}
            </p>
          )}
        </div>
      ))}
      {record.block ? (
        <div className="turn-question-item">
          {record.block.title ? (
            <p className="turn-question-title">{record.block.title}</p>
          ) : null}
          {record.block.body ? (
            <p className="turn-question-body">{record.block.body}</p>
          ) : null}
          {record.block.unavailable ? (
            <p className="turn-question-muted">{record.block.unavailable}</p>
          ) : record.block.lines.length > 0 ? (
            <div className="turn-question-answer">
              <span className="sr-only">Your answer: </span>
              <span className="turn-question-lines">
                {record.block.lines.map((line, index) => (
                  <span
                    className="turn-question-line"
                    key={line.label + "-" + index}
                  >
                    {line.label}: {line.value}
                  </span>
                ))}
              </span>
            </div>
          ) : record.block.answer ? (
            <p className="turn-question-answer">
              <span className="sr-only">Your answer: </span>
              {record.block.answer}
            </p>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
