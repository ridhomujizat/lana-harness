export type CheckKind = "command" | "evidence" | "review" | "owner";
export type ProofKind = "text" | "image" | "video" | "file" | "link";

export interface DoneInput {
  id?: string;
  text: string;
  source: "owner" | "agent" | "default";
  check: { kind: CheckKind; command?: string; request_id?: string; evidence_kind?: ProofKind };
  node_id?: string;
}

export const PROOF_KIND_OPTIONS: { value: ProofKind; label: string }[] = [
  { value: "image", label: "Picture" },
  { value: "video", label: "Video" },
  { value: "text", label: "Text" },
  { value: "file", label: "File" },
  { value: "link", label: "Link" },
];

export const CHECK_LABELS: Record<CheckKind, string> = {
  command: "Test",
  evidence: "Proof",
  review: "Review",
  owner: "You",
};

export function proofKindLabel(kind?: string): string {
  return PROOF_KIND_OPTIONS.find(option => option.value === kind)?.label ?? "Picture";
}

/* The words the owner sees for a check, never a request ID. */
export function checkLabel(check: DoneInput["check"], requests?: { id?: string; kind: string }[]): string {
  if (check.kind === "evidence") {
    const request = check.request_id ? requests?.find(item => item.id === check.request_id) : undefined;
    return "Proof: " + proofKindLabel(request?.kind ?? check.evidence_kind);
  }
  if (check.kind === "command" && check.command?.trim()) return check.command;
  return CHECK_LABELS[check.kind] ?? check.kind;
}

export function checkTip(check: DoneInput["check"], requests?: { id?: string; kind: string }[]): string | undefined {
  if (check.kind === "evidence") return checkLabel(check, requests);
  if (check.kind === "command") return check.command || undefined;
  return undefined;
}

export interface DoneItem extends DoneInput {
  id: string;
  status: "open" | "met" | "not_met" | "needs_owner" | "accepted";
  reason?: string;
  candidate_ref?: string;
}

export interface Finding {
  done_when_id?: string;
  id: string;
  kind: "bug" | "missing" | "unrequested" | "note";
  status: "open" | "fixed" | "dismissed";
  title: string;
  file?: string;
  line?: number;
  trigger?: string;
  reason?: string;
}

export interface ReviewFields {
  done_when?: DoneItem[];
  findings?: Finding[];
  repair_pending?: boolean;
  review_round?: number;
  review_limit?: number;
}

export function doneItems(value: unknown): DoneItem[] | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.filter(item => typeof item?.text === "string" && item.check?.kind) as DoneItem[];
}

export function reviewFields(raw: Record<string, unknown>): ReviewFields {
  const result: ReviewFields = {};
  if (raw.repair_pending === true) result.repair_pending = true;
  const done = doneItems(raw.done_when);
  if (done) result.done_when = done;
  if (Array.isArray(raw.findings)) {
    result.findings = raw.findings.filter(item => typeof item?.title === "string");
  }
  for (const key of ["review_round", "review_limit"] as const) {
    const value = raw[key];
    if (typeof value === "number" && Number.isInteger(value) && value > 0) result[key] = value;
  }
  return result;
}

export function sameCheck(before: DoneItem["check"], after: DoneItem["check"]) {
  return before.kind === after.kind &&
    (before.command ?? "") === (after.command ?? "") &&
    (before.request_id ?? "") === (after.request_id ?? "") &&
    proofKindLabel(before.evidence_kind) === proofKindLabel(after.evidence_kind);
}

export function doneChange(current: DoneItem[] = [], proposed: DoneItem[] = []) {
  const known = new Set(current.map(item => item.id));
  const next = new Set(proposed.map(item => item.id));
  const changed: { before: DoneItem; after: DoneItem }[] = [];
  for (const item of proposed) {
    const old = current.find(entry => entry.id === item.id);
    if (old && (old.text !== item.text || !sameCheck(old.check, item.check))) changed.push({ before: old, after: item });
  }
  const added = proposed.filter(item => !item.id || !known.has(item.id));
  const removed = current.filter(item => !next.has(item.id));
  return { added, removed, changed, onlyAdds: added.length > 0 && !removed.length && !changed.length };
}

/* Says what the question is about, so the board does not look stuck. */
export function doneChangeTitle(current?: DoneItem[], proposed?: DoneItem[]): string {
  const { added, onlyAdds } = doneChange(current, proposed);
  if (!onlyAdds) return "Change the Done when list?";
  return added.length === 1 ? "Add 1 item to Done when?" : "Add " + added.length + " items to Done when?";
}
