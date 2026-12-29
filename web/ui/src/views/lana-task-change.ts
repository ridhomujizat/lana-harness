/* What an agent asks to change in a Lana task, in plain lines. The owner answers
   for all of it, so a field without its own words is still named. */

type Fields = Record<string, unknown>;

const isFields = (value: unknown): value is Fields => Boolean(value) && typeof value === "object" && !Array.isArray(value);
const list = (value: unknown): Fields[] => (Array.isArray(value) ? value.filter(isFields) : []);

function plain(value: unknown): string {
  if (Array.isArray(value)) return value.map(plain).filter(Boolean).join(", ") || "none";
  if (isFields(value)) return Object.entries(value).map(([key, part]) => key.replaceAll("_", " ") + " " + plain(part)).join(", ");
  return String(value ?? "").trim();
}

function lines(fields: Fields, leaveOut: readonly string[]): string[] {
  return Object.entries(fields)
    .filter(([key, value]) => !leaveOut.includes(key) && plain(value) !== "")
    .map(([key, value]) => key.charAt(0).toUpperCase() + key.slice(1).replaceAll("_", " ") + ": " + plain(value));
}

function editLines(edit: Fields): string[] {
  const step = '"' + plain(edit.node_id) + '"';
  const heads: Record<string, string> = {
    add_before: "Add a step before " + step,
    add_after: edit.node_id ? "Add a step after " + step : "Add a step at the end",
    add_parallel: "Add a step next to " + step,
    edit: "Change the step " + step,
    reassign: "Give the step " + step + " to " + plain(edit.choice_id),
    set_dependencies: "Start the step " + step + " after: " + plain(edit.depends_on),
    remove: "Remove the step " + step,
    skip: "Skip the step " + step,
    contract: "Write a contract",
  };
  const op = plain(edit.op);
  if (!heads[op]) return [plain(edit)];
  const said = op === "reassign" ? "choice_id" : op === "set_dependencies" ? "depends_on" : "";
  return [
    heads[op],
    ...(isFields(edit.step) ? lines(edit.step, []) : []),
    ...(isFields(edit.contract) ? lines(edit.contract, []) : []),
    ...lines(edit, ["op", "node_id", "step", "contract", said]),
  ];
}

export function lanaTaskChange(input: Fields | null): string {
  if (!input) return "";
  return [
    ...(input.title && input.operation === "action" ? ["New name: " + plain(input.title)] : []),
    ...list(input.edits).flatMap(editLines),
    ...list(input.steps).flatMap((step) => ['Step "' + plain(step.id) + '"', ...lines(step, ["id"])]),
    ...list(input.done_when).flatMap((item) => ["Done when: " + plain(item.text), ...(isFields(item.check) ? ["Checked by: " + plain(Object.values(item.check))] : [])]),
    ...lines(input, ["operation", "action", "task_id", "decision_id", "command_id", "expected_revision", "owner_words", "title", "edits", "steps", "done_when"]),
  ].join("\n");
}
