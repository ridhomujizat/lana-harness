import { useState } from "react";
import { PROOF_KIND_OPTIONS, checkLabel, type CheckKind, type DoneInput, type ProofKind } from "../api/done-when";
import { isStale, newCommandId, type Task } from "../api/orchestration";
import { Button, IconButton, Input, Modal, Select } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { taskErrorText, type TaskFeed } from "./task-feed";
import { InlineError } from "./task-parts";
import "../styles/pages/task-done-when.css";

export const checks = [
  { value: "command", label: "Test", icon: <Ic name="square-terminal" size={14} /> },
  { value: "evidence", label: "Proof", icon: <Ic name="image" size={14} /> },
  { value: "review", label: "Review", icon: <Ic name="eye" size={14} /> },
  { value: "owner", label: "You", icon: <Ic name="user" size={14} /> },
];

export interface Draft extends DoneInput { key: string }

function blank(): Draft {
  return { key: newCommandId(), source: "owner", text: "", check: { kind: "review" } };
}

export function validList(rows: Draft[]) {
  return rows.length <= 20 && rows.every(row => row.text.trim() && Array.from(row.text).length <= 500);
}

export function doneInputs(rows: Draft[]): DoneInput[] {
  return rows.map(({ id, text, check, source, node_id }) => ({
    ...(id && { id }),
    text,
    source,
    check: check.kind === "evidence" && !check.request_id?.trim()
      ? { ...check, evidence_kind: check.evidence_kind ?? "image" }
      : check,
    ...(node_id && { node_id }),
  }));
}

export function DoneFields({ rows, change, optional = false, task }: {
  rows: Draft[];
  change: (rows: Draft[]) => void;
  optional?: boolean;
  task?: Task;
}) {
  function move(from: number, to: number) {
    if (to < 0 || to >= rows.length) return;
    const copy = rows.slice();
    copy.splice(to, 0, ...copy.splice(from, 1));
    change(copy);
  }

  return (
    <div className="dw-fields">
      <div><b>Done when</b> {optional && <small>Optional. Leave this empty and Lana drafts it for you.</small>}</div>
      {rows.map((row, i) => {
        const update = (patch: Partial<DoneInput>) =>
          change(rows.map(item => item === row ? { ...item, ...patch, source: "owner" } : item));
        const n = i + 1;
        const requestId = row.check.request_id?.trim() ?? "";
        const request = requestId ? task?.evidence_requests?.find(item => item.id === requestId) : undefined;
        return (
          <div key={row.key} className="dw-field" onKeyDown={event => {
            if (!event.altKey || !["ArrowUp", "ArrowDown"].includes(event.key)) return;
            event.preventDefault();
            move(i, i + (event.key === "ArrowUp" ? -1 : 1));
          }}>
            <div className="dw-row">
              <Ic name="circle-dashed" size={14} />
              <Input aria-label={"Result " + n} placeholder="Expected result" value={row.text}
                data-autofocus={!row.id && !row.text || undefined} autoFocus={!row.id && !row.text} onChange={e => update({ text: e.target.value })} />
              <Select aria-label={"Check " + n} size="sm" options={checks} value={row.check.kind}
                onChange={kind => update({ check: kind === "evidence" ? { kind: "evidence", evidence_kind: "image" } : { kind: kind as CheckKind } })} />
              {rows.length > 1 && <>
                <IconButton size="xs" icon="arrow-up" tip={"Move result " + n + " up"} disabled={!i} onClick={() => move(i, i - 1)} />
                <IconButton size="xs" icon="arrow-down" tip={"Move result " + n + " down"} disabled={n === rows.length} onClick={() => move(i, i + 1)} />
              </>}
              <IconButton size="xs" icon="x" tip={"Remove result " + n} onClick={() => change(rows.filter(item => item !== row))} />
            </div>
            {Array.from(row.text).length > 500 && <InlineError>Use at most 500 characters.</InlineError>}
            {row.check.kind === "command" && <>
              <Input aria-label={"Test command " + n} placeholder="Optional command. Without one, the reviewer checks it."
                value={row.check.command ?? ""} onChange={e => update({ check: { kind: "command", command: e.target.value || undefined } })} />
              <small className="dw-hint">Optional command. Without one, the reviewer checks it.</small>
            </>}
            {row.check.kind === "evidence" && (!requestId || request) && (
              <Select aria-label={"Proof kind for result " + n} size="sm" options={PROOF_KIND_OPTIONS}
                value={request?.kind ?? row.check.evidence_kind ?? "image"} disabled={!!requestId}
                onChange={kind => update({ check: { kind: "evidence", evidence_kind: kind as ProofKind } })} />
            )}
          </div>
        );
      })}
      {rows.length < 20 && (
        <Button className="dw-add" icon="plus" onClick={() => change([...rows, blank()])}>
          {rows.length ? "Add another result you expect" : "Add a result"}
        </Button>
      )}
    </div>
  );
}

export function EditDone({ task, feed, add = false, close }: {
  task: Task;
  feed: TaskFeed;
  add?: boolean;
  close: () => void;
}) {
  const [base, setBase] = useState(task);
  const [rows, change] = useState<Draft[]>(() => [
    ...(task.done_when ?? []).map(item => ({ ...item, key: item.id })),
    ...(add ? [blank()] : []),
  ]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  async function save() {
    setSaving(true);
    setError("");
    try {
      await feed.act(base, { action: "set_done_when", done_when: doneInputs(rows) });
      close();
    } catch (err) {
      if (isStale(err)) {
        feed.refresh();
        setError("The task changed. Your edits are still here.");
      } else setError(taskErrorText(err));
      setSaving(false);
    }
  }
  const changed = base.revision !== task.revision;
  return (
    <Modal title="Edit list" className="tk-dialog dw-dialog" onClose={close} footer={<>
      <Button onClick={close}>Cancel</Button>
      <Button variant="primary" disabled={!rows.length || !validList(rows) || saving || changed}
        loading={saving} onClick={() => void save()}>Save list</Button>
    </>}>
      <DoneFields rows={rows} change={change} task={task} />
      {!rows.length && <small>Keep at least one result.</small>}
      {error && <InlineError>{error}</InlineError>}
      {changed && <div>
        <b>The task changed. Compare your edits with the latest list before replacing it.</b>
        <ul>{task.done_when?.map(item => <li key={item.id}>{item.text} · {checkLabel(item.check, task.evidence_requests)}</li>)}</ul>
        <Button onClick={() => { setBase(task); setError(""); }}>Keep my edits</Button>
      </div>}
    </Modal>
  );
}
