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
  review_round?: number;
  review_limit?: number;
}

export function doneItems(value: unknown): DoneItem[] | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.filter(item => typeof item?.text === "string" && item.check?.kind) as DoneItem[];
}

export function reviewFields(raw: Record<string, unknown>): ReviewFields {
  const result: ReviewFields = {};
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
