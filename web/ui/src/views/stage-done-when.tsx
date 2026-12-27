import { useEffect, useRef } from "react";
import type { CSSProperties } from "react";
import { PROOF_KIND_OPTIONS, type ProofKind } from "../api/done-when";
import type { DoneWhenItem, DoneWhenKind } from "../api/orchestration";
import { Button, Field, IconButton, Input, Select } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { moveItem } from "./task-model";

/* Spec 99 REQ-OR-40, REQ-OR-41: the default Done when items of a board stage
   or a Workbench space. Each new task there starts with them. */

export const DONE_WHEN_MAX = 20;
export const DONE_WHEN_TEXT_MAX = 500;

const CHECKS: { value: DoneWhenKind; label: string; icon: string }[] = [
  { value: "command", label: "Test", icon: "terminal" },
  { value: "evidence", label: "Proof", icon: "image" },
  { value: "review", label: "Review", icon: "eye" },
  { value: "owner", label: "You", icon: "user-check" },
];

const CHECK_OPTIONS = CHECKS.map((c) => ({ value: c.value, label: c.label, icon: <Ic name={c.icon} size={14} /> }));

export function newDoneWhenItem(items: DoneWhenItem[]): DoneWhenItem {
  let n = items.length + 1;
  while (items.some((item) => item.id === "dw_" + n)) n++;
  return { id: "dw_" + n, text: "", kind: "review", command: "", extra: {} };
}

function requestIdOf(item: DoneWhenItem): string {
  const check = item.extra.check;
  if (typeof check !== "object" || check === null) return "";
  const id = (check as { request_id?: unknown }).request_id;
  return typeof id === "string" ? id : "";
}

const ROW: CSSProperties = {
  display: "flex",
  flexWrap: "wrap",
  alignItems: "center",
  gap: 6,
  padding: "4px 6px 4px 12px",
  border: "1px solid var(--border)",
  borderRadius: "var(--r-sm)",
  background: "var(--surface)",
};

export interface StageDoneWhenProps {
  items: DoneWhenItem[];
  onChange: (items: DoneWhenItem[]) => void;
  label?: string;
  hint?: string;
}

export function StageDoneWhen({
  items,
  onChange,
  label = "Done when",
  hint = "Each new task here starts with these results. Its owner can still change them.",
}: StageDoneWhenProps) {
  const box = useRef<HTMLDivElement>(null);
  /* Where the keyboard goes after a row was added, moved or removed. */
  const focus = useRef("");
  const setFocus = (target: string) => {
    focus.current = target;
  };
  useEffect(() => {
    if (!focus.current) return;
    const target = box.current?.querySelector<HTMLElement>('[data-dw-focus="' + focus.current + '"]:not(:disabled)');
    (target ?? box.current?.querySelector<HTMLElement>('[data-dw-focus="add"]'))?.focus();
    focus.current = "";
  }, [items]);

  const full = items.length >= DONE_WHEN_MAX;
  const edit = (id: string, next: Partial<DoneWhenItem>) =>
    onChange(items.map((item) => (item.id === id ? { ...item, ...next } : item)));
  const move = (index: number, to: number, id: string, dir: "up" | "down") => {
    onChange(moveItem(items, index, to));
    const edge = to === 0 || to === items.length - 1;
    setFocus(id + (edge ? (dir === "up" ? "-down" : "-up") : "-" + dir));
  };
  const remove = (index: number) => {
    const next = items[index + 1] ?? items[index - 1];
    onChange(items.filter((_, i) => i !== index));
    setFocus(next ? next.id + "-text" : "add");
  };
  const add = () => {
    if (full) return;
    const item = newDoneWhenItem(items);
    onChange([...items, item]);
    setFocus(item.id + "-text");
  };

  return (
    <div ref={box} className="tk-section" role="group" aria-label={label}>
      <h3>{label}</h3>
      {hint ? <p>{hint}</p> : null}
      {items.length ? (
        <ol className="tk-choices-list" style={{ border: 0, gap: 6 }}>
          {items.map((item, index) => {
            const n = index + 1;
            const check = CHECKS.find((c) => c.value === item.kind) ?? CHECKS[2]!;
            const tooLong = item.text.length > DONE_WHEN_TEXT_MAX;
            return (
              <li key={item.id} style={{ display: "flex", flexDirection: "column", gap: 6 }}>
                <div style={ROW}>
                  <Ic name="circle-dashed" size={15} className="tk-muted" />
                  <Input
                    aria-label={"Result " + n}
                    aria-invalid={tooLong || undefined}
                    data-dw-focus={item.id + "-text"}
                    placeholder="A result you expect"
                    maxLength={tooLong ? undefined : DONE_WHEN_TEXT_MAX}
                    value={item.text}
                    onChange={(event) => edit(item.id, { text: event.target.value.slice(0, Math.max(DONE_WHEN_TEXT_MAX, item.text.length)) })}
                    style={{ flex: "1 1 200px", minWidth: 0, border: 0, background: "transparent", boxShadow: "none" }}
                  />
                  <span style={{ display: "inline-flex", alignItems: "center", gap: 2, marginLeft: "auto" }}>
                    <Select
                      size="sm"
                      aria-label={"Check for result " + n}
                      value={check.value}
                      onChange={(value) => edit(item.id, value === "evidence"
                        ? { kind: "evidence", evidence_kind: item.evidence_kind ?? "image" }
                        : { kind: value as DoneWhenKind })}
                      options={CHECK_OPTIONS}
                    />
                    <IconButton
                      size="sm"
                      icon="arrow-up"
                      tip="Move up"
                      label={"Move result " + n + " up"}
                      data-dw-focus={item.id + "-up"}
                      disabled={index === 0}
                      onClick={() => move(index, index - 1, item.id, "up")}
                    />
                    <IconButton
                      size="sm"
                      icon="arrow-down"
                      tip="Move down"
                      label={"Move result " + n + " down"}
                      data-dw-focus={item.id + "-down"}
                      disabled={index === items.length - 1}
                      onClick={() => move(index, index + 1, item.id, "down")}
                    />
                    <IconButton size="sm" icon="x" tip="Remove" label={"Remove result " + n} onClick={() => remove(index)} />
                  </span>
                </div>
                {tooLong ? (
                  <p className="tk-muted" role="alert">
                    Shorten this result to {DONE_WHEN_TEXT_MAX} characters.
                  </p>
                ) : null}
                {item.kind === "command" ? (
                  <Field label={"Test command for result " + n} hint="Optional command. Without one, the reviewer checks it.">
                    <Input
                      className="tk-mono"
                      placeholder="npm test -- export"
                      maxLength={DONE_WHEN_TEXT_MAX}
                      value={item.command}
                      onChange={(event) => edit(item.id, { command: event.target.value })}
                    />
                  </Field>
                ) : null}
                {item.kind === "evidence" && !requestIdOf(item) ? (
                  <Field label={"Proof kind for result " + n}>
                    <Select
                      size="sm"
                      aria-label={"Proof kind for result " + n}
                      value={item.evidence_kind ?? "image"}
                      onChange={(value) => edit(item.id, { evidence_kind: value as ProofKind })}
                      options={PROOF_KIND_OPTIONS}
                    />
                  </Field>
                ) : null}
              </li>
            );
          })}
        </ol>
      ) : null}
      <Button
        size="sm"
        variant="ghost"
        icon="plus"
        data-dw-focus="add"
        disabled={full}
        onClick={add}
        style={{ alignSelf: "flex-start" }}
      >
        {items.length ? "Add another result you expect" : "Add a result you expect"}
      </Button>
      {full ? <p className="tk-muted">A list holds up to {DONE_WHEN_MAX} results.</p> : null}
    </div>
  );
}
