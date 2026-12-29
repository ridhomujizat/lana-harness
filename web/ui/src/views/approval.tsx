import { useEffect, useId, useRef, useState } from "react";
import type { ApprovalEvent, ApprovalProof } from "../api/approvals";
import { sendApprovalCode } from "../api/approvals";
import { ApiError, errorMessage } from "../api/client";
import { cut } from "../lib/format";
import { Badge, Button } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import { DecisionText } from "./decision-text";
import { lanaTaskChange } from "./lana-task-change";
import { useSessionDevice } from "./session-device";

/* Inline approval card of REQ-WEB-039. It lives in its own slot above the
   composer so spec #11 can add a question card next to it later.

   Spec 63 REQ-HLF-007: a hardline request shows the rule and reason in a danger
   strip, never offers "allow for session", and, at the block tier, runs only
   after the owner types the Lana password or a Telegram code.

   Step 2A of the non-technical UX plan: the card explains the action, affected
   paths, and permission in plain words made only from the data it receives
   (tool, argument, risk, hardline). When the effect cannot be described from
   that data, the card says so and asks Lana to explain before allowing. */

const OUTCOME_WORDS: Record<string, string> = {
  allowed_once: "Approved once",
  allowed_verified: "Approved with confirmation",
  allowed_session: "Approved for this session",
  rejected: "Denied",
  unavailable: "Approval expired",
  cancelled: "Approval cancelled",
  approval_closed: "Approval closed",
};

export function approvalResultWords(outcome: string): string {
  return OUTCOME_WORDS[outcome] || (outcome ? String(outcome) : "");
}

function outcomeTone(outcome: string): string {
  if (
    outcome === "allowed_once" ||
    outcome === "allowed_session" ||
    outcome === "allowed_verified"
  ) {
    return " is-allowed";
  }
  if (
    outcome === "rejected" ||
    outcome === "unavailable" ||
    outcome === "cancelled"
  ) {
    return " is-denied";
  }
  return "";
}

const EXPLAIN_REASON =
  "The owner wants an explanation first. Explain in plain words what this command will change, then ask for approval again.";
const UNKNOWN_EFFECT_TEXT = "Lana can't tell what this command changes.";

type ToolArgs = Record<string, unknown>;

function asRecord(value: unknown): ToolArgs | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as ToolArgs)
    : null;
}

/* The event carries either a plain primary argument (a command or a path) or
   the tool input as JSON, depending on the tool. Parse JSON safely and keep
   the plain text as the fallback. */
function parseArgument(raw: string): { object: ToolArgs | null; text: string } {
  const text = String(raw || "").trim();
  if (!text) {
    return { object: null, text: "" };
  }
  try {
    const parsed: unknown = JSON.parse(text);
    const object = asRecord(parsed);
    if (object) {
      return { object, text };
    }
    if (typeof parsed === "string") {
      return { object: null, text: parsed.trim() };
    }
  } catch {
    /* Not JSON: a plain command, path, or argument. */
  }
  return { object: null, text };
}

function fieldText(object: ToolArgs | null, keys: readonly string[]): string {
  if (!object) {
    return "";
  }
  for (const key of keys) {
    const value = object[key];
    if (typeof value === "string" && value.trim()) {
      return value.trim();
    }
  }
  return "";
}

function fieldList(object: ToolArgs | null, keys: readonly string[]): string[] {
  if (!object) {
    return [];
  }
  const out: string[] = [];
  for (const key of keys) {
    const value = object[key];
    if (Array.isArray(value)) {
      for (const item of value) {
        if (typeof item === "string" && item.trim()) {
          out.push(item.trim());
        }
      }
    } else if (typeof value === "string" && value.trim()) {
      out.push(value.trim());
    }
  }
  return out;
}

const PATH_KEYS = [
  "path",
  "Path",
  "file_path",
  "filePath",
  "FilePath",
  "TargetFile",
  "target_file",
  "targetFile",
  "AbsolutePath",
  "absolutePath",
  "file",
  "filename",
  "file_name",
  "fileName",
  "from",
  "From",
  "from_path",
  "fromPath",
  "from_file",
  "fromFile",
  "source",
  "Source",
  "source_path",
  "sourcePath",
  "src",
  "old_path",
  "oldPath",
  "old_file",
  "oldFile",
  "old_name",
  "oldName",
  "to",
  "To",
  "to_path",
  "toPath",
  "to_file",
  "toFile",
  "destination",
  "Destination",
  "destination_path",
  "destinationPath",
  "dest_path",
  "destPath",
  "dest",
  "dst",
  "new_path",
  "newPath",
  "new_file",
  "newFile",
  "new_name",
  "newName",
  "target",
  "target_path",
  "targetPath",
] as const;

function collectPaths(object: ToolArgs | null, fallback: string): string[] {
  const out: string[] = [];
  const add = (value: unknown) => {
    if (typeof value !== "string") {
      return;
    }
    const text = value.trim();
    if (text && !out.includes(text)) {
      out.push(text);
    }
  };
  if (object) {
    for (const key of ["paths", "files", "file_paths", "filePaths"]) {
      const value = object[key];
      if (Array.isArray(value)) {
        for (const item of value) {
          add(item);
        }
      } else {
        add(value);
      }
    }
    for (const key of PATH_KEYS) {
      add(object[key]);
    }
    for (const key of ["edits", "changes"]) {
      const value = object[key];
      if (Array.isArray(value)) {
        for (const entry of value) {
          const record = asRecord(entry);
          if (record) {
            for (const pathKey of PATH_KEYS) {
              add(record[pathKey]);
            }
          }
        }
      }
    }
    return out;
  }
  add(fallback);
  return out;
}

export interface ApprovalEffect {
  /* Lowercase plain action, e.g. "edit a file". */
  action: string;
  /* Verb phrase that completes "did not", e.g. "edit it". */
  doIt: string;
  unknown: boolean;
  /* Present for bash: the real command, shown in a code block. */
  command: string | null;
  paths: string[];
  target: string;
  /* What becomes different, when the action alone does not say it. */
  change?: string;
}

function clearEffect(
  action: string,
  doIt: string,
  extra: { paths?: string[]; target?: string } = {}
): ApprovalEffect {
  return {
    action,
    doIt,
    unknown: false,
    command: null,
    paths: extra.paths || [],
    target: extra.target || "",
  };
}

function unknownEffect(
  action: string,
  doIt: string,
  command: string | null = null
): ApprovalEffect {
  return { action, doIt, unknown: true, command, paths: [], target: "" };
}

const READ_TOOLS = new Set([
  "read_file",
  "readfile",
  "read",
  "view_file",
  "viewfile",
  "notebookread",
]);
const WRITE_TOOLS = new Set([
  "write_file",
  "writefile",
  "write",
  "write_to_file",
  "create_file",
  "createfile",
]);
const EDIT_TOOLS = new Set([
  "edit_file",
  "editfile",
  "edit",
  "multiedit",
  "multi_edit",
  "notebookedit",
  "replace_file_content",
  "multi_replace_file_content",
]);
const MOVE_TOOLS = new Set([
  "move_file",
  "movefile",
  "move",
  "rename_file",
  "renamefile",
  "rename",
  "file_move",
]);
const DELETE_TOOLS = new Set([
  "delete_file",
  "deletefile",
  "delete",
  "file_delete",
  "remove_file",
  "removefile",
]);
const BASH_TOOLS = new Set(["bash", "terminal", "shell", "exec"]);
const WEB_FETCH_TOOLS = new Set(["web_fetch", "webfetch", "fetch"]);
const WEB_SEARCH_TOOLS = new Set(["web_search", "websearch"]);

function fileEffect(
  action: string,
  doIt: string,
  argument: string
): ApprovalEffect {
  const parsed = parseArgument(argument);
  const paths = collectPaths(parsed.object, parsed.object ? "" : parsed.text);
  if (paths.length === 0) {
    return unknownEffect(action, doIt);
  }
  return clearEffect(action, doIt, { paths });
}

function calendarAction(op: string): [string, string] | null {
  switch (op) {
    case "list":
    case "get":
      return ["read the calendar", "read it"];
    case "create":
      return ["add a calendar item", "add it"];
    case "update":
      return ["change a calendar item", "change it"];
    case "delete":
      return ["delete a calendar item", "delete it"];
    case "move":
      return ["move a calendar item", "move it"];
    case "skip":
      return ["skip a calendar item", "skip it"];
    case "complete":
      return ["complete a calendar item", "complete it"];
    case "run_missed":
      return ["run a missed calendar action", "run it"];
    default:
      return null;
  }
}

/* What the agent does with a Lana task, in plain words. */
function lanaTaskAction(object: ToolArgs | null): [string, string] {
  switch (fieldText(object, ["operation"])) {
    case "create":
      return ["make a Lana task", "make it"];
    case "status":
      return ["look at a Lana task", "look at it"];
    case "settings":
      return ["change the Lana task settings", "change them"];
    case "report_evidence":
      return ["add proof to a Lana task", "add it"];
    case "decide":
      return ["pass on your answer to a Lana task", "pass it on"];
  }
  switch (fieldText(object, ["action"])) {
    case "start":
      return ["start a Lana task", "start it"];
    case "cancel":
      return ["cancel a Lana task", "cancel it"];
    case "retry":
      return ["try a step of a Lana task again", "try it"];
    case "stop_attempt":
      return ["stop a step of a Lana task", "stop it"];
    default:
      return ["change a Lana task", "change it"];
  }
}

function memoryTarget(object: ToolArgs | null, plain: string): string {
  const target = fieldText(object, ["target"]).toLowerCase();
  if (target === "user") {
    return "Your shared memory";
  }
  if (target === "memory") {
    return "This agent's memory";
  }
  if (target) {
    return "Memory";
  }
  const tokens = plain
    .split(/\s+/)
    .filter(Boolean)
    .map((token) => token.toLowerCase());
  if (tokens.includes("user")) {
    return "Your shared memory";
  }
  if (tokens.includes("memory")) {
    return "This agent's memory";
  }
  return "Memory";
}

/* Build the plain-words description from the tool name and its argument only.
   Anything not understood from that data is an unknown effect. Home reuses
   this mapping for the one-line summary of a decision. */
export function describeEffect(tool: string, argument: string): ApprovalEffect {
  const rawTool = String(tool || "").trim();
  const name = rawTool.toLowerCase();
  const parsed = parseArgument(argument);
  const object = parsed.object;
  const plain = object ? "" : parsed.text;

  if (READ_TOOLS.has(name)) {
    return fileEffect("read a file", "read it", argument);
  }
  if (WRITE_TOOLS.has(name)) {
    return fileEffect("write a file", "write it", argument);
  }
  if (EDIT_TOOLS.has(name)) {
    return fileEffect("edit a file", "edit it", argument);
  }
  if (MOVE_TOOLS.has(name)) {
    return fileEffect("move a file", "move it", argument);
  }
  if (DELETE_TOOLS.has(name)) {
    return fileEffect("delete a file", "delete it", argument);
  }

  if (BASH_TOOLS.has(name)) {
    const command = fieldText(object, ["command", "cmd"]) || plain;
    return unknownEffect("run a command", "run it", command);
  }

  if (WEB_FETCH_TOOLS.has(name)) {
    const url = fieldText(object, ["url"]) || plain;
    if (!url) {
      return unknownEffect("open a web page", "open it");
    }
    return clearEffect("open a web page", "open it", { target: url });
  }

  if (WEB_SEARCH_TOOLS.has(name)) {
    const query = fieldText(object, ["query"]) || plain;
    if (!query) {
      return unknownEffect("search the web", "search the web");
    }
    return clearEffect("search the web", "search the web", {
      target: query,
    });
  }

  if (name === "glob") {
    const pattern = fieldText(object, ["pattern"]) || plain;
    const path = fieldText(object, ["path"]);
    const targets = [pattern, path].filter(Boolean);
    if (targets.length === 0) {
      return unknownEffect("find files", "find them");
    }
    return clearEffect("find files", "find them", { paths: targets });
  }

  if (name === "grep") {
    const pattern = fieldText(object, ["pattern"]) || plain;
    const path = fieldText(object, ["path", "glob"]);
    if (!pattern) {
      return unknownEffect("search files", "search them");
    }
    const targets = [pattern, path].filter(Boolean);
    return clearEffect("search files", "search them", { paths: targets });
  }

  if (name === "ls" || name === "list_directory" || name === "list_files") {
    const path = fieldText(object, ["path"]) || plain;
    if (!path) {
      return unknownEffect("list files", "list them");
    }
    return clearEffect("list files", "list them", { paths: [path] });
  }

  if (name === "send_file" || name === "sendfile") {
    const paths = collectPaths(object, plain);
    if (paths.length === 0) {
      return unknownEffect("send a file", "send it");
    }
    return clearEffect("send a file", "send it", { paths });
  }

  if (name === "calendar") {
    if (!object) {
      return unknownEffect("use the calendar", "use it");
    }
    const op = fieldText(object, ["op"]).toLowerCase();
    const action = calendarAction(op);
    if (!action) {
      return unknownEffect("use the calendar", "use it");
    }
    const [actionText, doIt] = action;
    const item = asRecord(object.item);
    const target =
      fieldText(item, ["title"]) ||
      fieldText(object, ["title", "name", "id", "ref"]) ||
      "Your calendar";
    return clearEffect(actionText, doIt, { target });
  }

  if (name === "memory_read" || name === "memoryread") {
    const targetWord =
      fieldText(object, ["target"]).toLowerCase() || plain.toLowerCase();
    if (!targetWord) {
      return unknownEffect("read memory", "read it");
    }
    return clearEffect("read memory", "read it", {
      target: memoryTarget(object, plain),
    });
  }

  if (name === "memory_write" || name === "memorywrite") {
    const tokens = plain
      .split(/\s+/)
      .filter(Boolean)
      .map((token) => token.toLowerCase());
    if (!object && tokens.length === 0) {
      return unknownEffect("update memory", "change it");
    }
    const actionWord =
      fieldText(object, ["action"]).toLowerCase() || tokens[0] || "";
    const target = memoryTarget(object, plain);
    if (actionWord === "add") {
      return clearEffect("save a memory", "save it", { target });
    }
    if (actionWord === "remove") {
      return clearEffect("remove a memory", "remove it", { target });
    }
    if (actionWord === "replace") {
      return clearEffect("update a memory", "change it", { target });
    }
    return clearEffect("update memory", "change it", { target });
  }

  if (name === "task") {
    const target = [
      fieldText(object, ["agent"]),
      fieldText(object, ["title"]),
    ]
      .filter(Boolean)
      .join(" · ") || plain;
    if (!target) {
      return unknownEffect("hand off a task", "hand it off");
    }
    return clearEffect("hand off a task", "hand it off", { target });
  }

  if (name === "task_continue" || name === "taskcontinue") {
    const target = fieldText(object, ["session_id", "sessionId"]) || plain;
    if (!target) {
      return unknownEffect("continue a task", "continue it");
    }
    return clearEffect("continue a task", "continue it", { target });
  }

  if (name === "job_list" || name === "joblist") {
    return clearEffect("check background tasks", "check them", {
      target: "Background tasks",
    });
  }

  if (name === "job_output" || name === "joboutput") {
    const job = fieldText(object, ["job_id", "jobId"]) || plain;
    if (!job) {
      return unknownEffect("check task progress", "check it");
    }
    return clearEffect("check task progress", "check it", { paths: [job] });
  }

  if (name === "job_kill" || name === "jobkill") {
    const job = fieldText(object, ["job_id", "jobId"]) || plain;
    if (!job) {
      return unknownEffect("stop a background task", "stop it");
    }
    return clearEffect("stop a background task", "stop it", { paths: [job] });
  }

  if (name === "skill_load" || name === "skillload") {
    const skill = fieldText(object, ["name"]) || plain;
    if (!skill) {
      return unknownEffect("load a skill", "load it");
    }
    return clearEffect("load a skill", "load it", { target: skill });
  }

  if (name === "skill_write" || name === "skillwrite") {
    const skill = fieldText(object, ["name"]) || plain;
    if (!skill) {
      return unknownEffect("write a skill", "write it");
    }
    return clearEffect("write a skill", "write it", { target: skill });
  }

  if (name === "secret_request" || name === "secretrequest") {
    const secret = fieldText(object, ["name"]) || plain;
    if (!secret) {
      return unknownEffect("ask you for a secret", "ask for it");
    }
    return clearEffect("ask you for a secret", "ask for it", {
      target: secret,
    });
  }

  if (name === "tool_search" || name === "toolsearch") {
    const query = fieldText(object, ["query"]) || plain;
    const queries = fieldList(object, ["queries"]);
    const target = query || queries.join(" · ");
    return clearEffect("find the right tool", "find it", {
      target: target || "Tools",
    });
  }

  if (name === "orchestration_task") {
    const [actionText, doIt] = lanaTaskAction(object);
    const target = fieldText(object, ["owner_words", "title", "chat_instruction", "reason", "task_id"]) || "A Lana task";
    return { ...clearEffect(actionText, doIt, { target }), change: lanaTaskChange(object) };
  }

  if (name === "ask_user" || name === "askuser") {
    return clearEffect("ask you a question", "ask it", {
      target: plain || "A question",
    });
  }

  return unknownEffect("use " + (rawTool || "a tool"), "use it");
}

function sentenceCase(text: string): string {
  return text ? text.charAt(0).toUpperCase() + text.slice(1) : "";
}

function shortenWorkspace(value: unknown): string {
  const text = String(value || "");
  return cut(text || "not set", 80);
}

function agentName(approval: ApprovalItem): string {
  const raw = String(approval.agent || approval.label || "").trim();
  if (!raw || raw.toLowerCase() === "lana") {
    return "Lana";
  }
  return raw;
}

/* The countdown of API-WEB-011: "closes in m:ss". */
function countdownText(expiresAt: number, now: number): string {
  const expires = Number(expiresAt) || 0;
  if (!expires) {
    return "";
  }
  const remaining = expires - now;
  if (remaining <= 0) {
    return "expired";
  }
  const total = Math.ceil(remaining / 1000);
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return "closes in " + minutes + ":" + String(seconds).padStart(2, "0");
}

/* API-HLF-005: the step-up error the card shows under the inputs. */
function stepUpErrorText(code: string, message: string): string {
  switch (code) {
    case "invalid_password":
      return "Wrong password.";
    case "invalid_code":
      return "Wrong or expired code.";
    case "too_many_attempts":
      return "Too many tries. Wait a few minutes.";
    case "telegram_unavailable":
      return "Telegram is not connected.";
    case "step_up_required":
      return "Enter your password or a Telegram code.";
    default:
      return message || "Could not confirm. Try again.";
  }
}

/* The answer handler of a surface may return an ApprovalAnswerResult; a
   handler that returns nothing leaves the error to the parent. */
function answerFailure(
  value: unknown
): { code: string; message: string } | null {
  if (!value || typeof value !== "object") {
    return null;
  }
  const record = value as { ok?: unknown; code?: unknown; message?: unknown };
  if (record.ok !== false) {
    return null;
  }
  return {
    code: typeof record.code === "string" ? record.code : "",
    message: typeof record.message === "string" ? record.message : "",
  };
}

/* The approval row carries the view-only decision fields the session adds on
   top of the SSE payload. */
export interface ApprovalItem extends ApprovalEvent {
  decided?: string;
  deciding?: boolean;
  error?: string;
}

export interface ApprovalCardProps {
  approval: ApprovalItem;
  workspace?: string;
  busy?: boolean;
  onAnswer?: (
    approval: ApprovalEvent,
    outcome: string,
    proof?: ApprovalProof,
    reason?: string
  ) => unknown;
  onExpire?: (approval: ApprovalEvent) => void;
  onDismiss?: () => void;
  onSendMessage?: (text: string) => void;
}

export function ApprovalCard({
  approval,
  workspace = "",
  busy = false,
  onAnswer,
  onExpire,
  onDismiss,
  onSendMessage,
}: ApprovalCardProps) {
  const device = useSessionDevice();
  const [now, setNow] = useState(() => Date.now());
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [localError, setLocalError] = useState("");
  const [sendingCode, setSendingCode] = useState(false);
  const [cooldown, setCooldown] = useState(0);
  const [localOutcome, setLocalOutcome] = useState("");
  const [localReason, setLocalReason] = useState("");
  const cardRef = useRef<HTMLElement>(null);
  const passwordRef = useRef<HTMLInputElement>(null);
  const expiredRef = useRef(false);
  const cardId = useId().replace(/[^A-Za-z0-9_-]/g, "");
  const titleId = "approval-title-" + cardId;
  const passwordId = "approval-password-" + cardId;
  const codeId = "approval-code-" + cardId;

  const decided = approval.decided || localOutcome;
  const expiresAt = Number(approval.expires_at) || 0;

  const hardline = approval.hardline;
  const isHardline = Boolean(hardline);
  const isBlock = Boolean(hardline && hardline.tier === "block");
  const stepUp =
    hardline && hardline.step_up ? hardline.step_up : "password";
  const offerCode = isBlock && stepUp === "password_or_telegram";
  const allowDisabled = busy || (isBlock && !password && !code);

  const rawTool = String(approval.tool || "").trim();
  const rawArgument = String(approval.argument || "");
  const effect = describeEffect(rawTool, rawArgument);
  const agent = agentName(approval);
  const expiredNow =
    decided === "unavailable" ||
    (!decided && expiresAt > 0 && now >= expiresAt);
  const finished = Boolean(decided) || expiredNow;

  /* Move focus into the card when it appears (REQ-WEB-039); a block card opens
     on its password field once details are reviewed (REQ-HLF-007). */
  useEffect(() => {
    if (isBlock && detailsOpen) {
      passwordRef.current?.focus();
      return;
    }
    cardRef.current?.focus();
  }, [isBlock, detailsOpen]);

  useEffect(() => {
    if (decided) {
      return undefined;
    }
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [decided]);

  useEffect(() => {
    if (decided || !expiresAt) {
      return undefined;
    }
    const delay = Math.max(0, expiresAt - Date.now());
    const timer = setTimeout(() => {
      if (expiredRef.current) {
        return;
      }
      expiredRef.current = true;
      onExpire?.(approval);
    }, delay);
    return () => clearTimeout(timer);
  }, [approval, decided, expiresAt, onExpire]);

  /* A sent code disables the button for 60 seconds (REQ-HLF-007). */
  useEffect(() => {
    if (cooldown <= 0) {
      return undefined;
    }
    const timer = setInterval(
      () => setCooldown((current) => Math.max(0, current - 1)),
      1000
    );
    return () => clearInterval(timer);
  }, [cooldown]);

  function proofFor(outcome: string): ApprovalProof | undefined {
    if (outcome !== "allowed_once" || !isBlock) {
      return undefined;
    }
    if (password) {
      return { password };
    }
    if (offerCode && code) {
      return { code };
    }
    return undefined;
  }

  async function answer(outcome: string, reason?: string) {
    if (busy) {
      return;
    }
    const proof = proofFor(outcome);
    setLocalError("");
    let result: unknown;
    try {
      result =
        reason !== undefined
          ? await onAnswer?.(approval, outcome, proof, reason)
          : await onAnswer?.(approval, outcome, proof);
    } catch (failure) {
      result = {
        ok: false,
        code: failure instanceof ApiError ? failure.code : "",
        message: errorMessage(failure),
      };
    }
    const failure = answerFailure(result);
    if (failure) {
      if (isBlock) {
        setLocalError(stepUpErrorText(failure.code, failure.message));
        setPassword("");
        setCode("");
      }
      return;
    }
    if (outcome) {
      setLocalOutcome(outcome);
      setLocalReason(reason || "");
    }
  }

  async function sendCode() {
    if (busy || sendingCode || cooldown > 0) {
      return;
    }
    setSendingCode(true);
    setLocalError("");
    try {
      await (device
        ? sendApprovalCode(approval.request_id, device)
        : sendApprovalCode(approval.request_id));
      setCooldown(60);
    } catch (failure) {
      setLocalError(
        stepUpErrorText(
          failure instanceof ApiError ? failure.code : "",
          errorMessage(failure)
        )
      );
    } finally {
      setSendingCode(false);
    }
  }

  function onFieldKeyDown(event: {
    key: string;
    preventDefault: () => void;
  }): void {
    if (event.key !== "Enter") {
      return;
    }
    event.preventDefault();
    if (!allowDisabled) {
      void answer("allowed_once");
    }
  }

  if (finished) {
    const title = expiredNow
      ? "Request expired"
      : decided === "rejected"
        ? "Request denied"
        : agent + " wants to " + effect.action;
    const resultText = expiredNow
      ? "Nobody answered in time, so " + agent + " did not " + effect.action + "."
      : decided === "rejected"
        ? localReason === EXPLAIN_REASON
          ? "You asked " + agent + " to explain first."
          : "You denied: " + effect.action + ". " + agent + " did not " + effect.doIt + "."
        : approvalResultWords(decided);
    return (
      <section
        ref={cardRef}
        className="approval-card"
        tabIndex={-1}
        role="group"
        aria-labelledby={titleId}
      >
        <div className="approval-head">
          <span className="approval-icon" aria-hidden="true">
            <Ic name="shield" size={16} />
          </span>
          <div className="approval-head-main">
            <h2 className="approval-title" id={titleId}>
              {title}
            </h2>
          </div>
        </div>
        <hr className="approval-rule" />
        <p
          className={
            "approval-outcome" +
            (decided === "rejected" || expiredNow ? " is-denied" : outcomeTone(decided))
          }
          role="status"
        >
          {resultText}
        </p>
        <div className="approval-actions">
          <Button
            variant="secondary"
            onClick={() => onDismiss?.()}
          >
            Dismiss
          </Button>
          {expiredNow && onSendMessage ? (
            <Button
              variant="primary"
              onClick={() =>
                onSendMessage("Please ask again for: " + effect.action + ".")
              }
            >
              Ask again
            </Button>
          ) : null}
        </div>
      </section>
    );
  }

  const countdown = countdownText(expiresAt, now);
  const waiting =
    countdown && countdown !== "expired"
      ? "Waiting for you · " + countdown
      : "Waiting for you";

  return (
    <section
      ref={cardRef}
      className="approval-card"
      tabIndex={-1}
      role="group"
      aria-labelledby={titleId}
    >
      <div className="approval-head">
        <span className="approval-icon" aria-hidden="true">
          <Ic name="shield" size={16} />
        </span>
        <div className="approval-head-main">
          <h2 className="approval-title" id={titleId}>
            {agent + " wants to " + effect.action}
          </h2>
          <p className="approval-meta">{waiting}</p>
        </div>
        {effect.unknown ? (
          <Badge tone="amber" className="approval-pill">
            Unknown effect
          </Badge>
        ) : null}
      </div>
      {hardline ? (
        <p className="approval-hardline">
          <span className="approval-hardline-rule-group">
            <span className="approval-hardline-rule">{hardline.rule}</span>
            <span className="approval-hardline-sep" aria-hidden="true">
              ·
            </span>
          </span>
          <span className="approval-hardline-reason">{hardline.reason}</span>
        </p>
      ) : null}
      <hr className="approval-rule" />
      <div className="approval-rows">
        <div className="approval-row">
          <span className="approval-label">Action</span>
          <span className="approval-value">{sentenceCase(effect.action)}</span>
        </div>
        {effect.command !== null ? (
          <div className="approval-row">
            <span className="approval-label">Command</span>
            <div className="approval-value">
              <code className="approval-command-block">
                {effect.command ? "$ " + effect.command : "(no command)"}
              </code>
              {workspace ? (
                <p className="approval-cwd">
                  {"cwd  " + shortenWorkspace(workspace)}
                </p>
              ) : null}
            </div>
          </div>
        ) : null}
        {effect.unknown ? (
          <div className="approval-row">
            <span className="approval-label">Effect</span>
            <div className="approval-value approval-effect-warning">
              <Ic
                name="triangle-alert"
                size={15}
                className="approval-effect-ic"
              />
              <span>{UNKNOWN_EFFECT_TEXT}</span>
            </div>
          </div>
        ) : effect.paths.length > 0 ? (
          <div className="approval-row">
            <span className="approval-label">Affects</span>
            <div className="approval-value approval-paths">
              {effect.paths.map((path) => (
                <code className="approval-path" key={path}>
                  {path}
                </code>
              ))}
            </div>
          </div>
        ) : effect.target ? (
          <div className="approval-row">
            <span className="approval-label">Affects</span>
            <span className="approval-value">{effect.target}</span>
          </div>
        ) : null}
        {effect.change ? (
          <div className="approval-row">
            <span className="approval-label">Details</span>
            <div className="approval-value">
              <DecisionText text={effect.change} />
            </div>
          </div>
        ) : null}
        <div className="approval-row">
          <span className="approval-label">Permission</span>
          <span className="approval-value">
            {"Only this time. " + agent + " asks again next time."}
          </span>
        </div>
      </div>

      {isHardline ? (
        detailsOpen ? null : (
          <div className="approval-actions">
            <Button
              variant="secondary"
              disabled={busy}
              onClick={() => void answer("rejected")}
            >
              Deny
            </Button>
            <Button variant="primary" onClick={() => setDetailsOpen(true)}>
              Review details
            </Button>
          </div>
        )
      ) : effect.unknown ? (
        <div className="approval-actions">
          <Button
            variant="secondary"
            disabled={busy}
            onClick={() => void answer("rejected")}
          >
            Deny
          </Button>
          {onAnswer ? (
            <Button
              variant="primary"
              disabled={busy}
              onClick={() => void answer("rejected", EXPLAIN_REASON)}
            >
              {"Ask " + agent + " to explain"}
            </Button>
          ) : null}
          <Button
            variant="ghost"
            className="approval-show-more"
            aria-expanded={detailsOpen}
            onClick={() => setDetailsOpen((open) => !open)}
          >
            {detailsOpen ? "Hide details" : "Show details"}
          </Button>
        </div>
      ) : (
        <div className="approval-actions">
          <Button
            variant="secondary"
            disabled={busy}
            onClick={() => void answer("rejected")}
          >
            Deny
          </Button>
          <Button
            variant="primary"
            disabled={allowDisabled}
            onClick={() => void answer("allowed_once")}
          >
            Allow once
          </Button>
          <Button
            variant="ghost"
            className="approval-show-more"
            aria-expanded={detailsOpen}
            onClick={() => setDetailsOpen((open) => !open)}
          >
            {detailsOpen ? "Hide details" : "Show details"}
          </Button>
        </div>
      )}

      {detailsOpen ? (
        <div className="approval-details">
          <div className="approval-detail-row">
            <span className="approval-detail-label">Tool</span>
            <code className="approval-detail-value">
              {rawTool || "(none)"}
            </code>
          </div>
          <div className="approval-detail-row">
            <span className="approval-detail-label">Argument</span>
            <pre className="approval-detail-value">
              {rawArgument || "(none)"}
            </pre>
          </div>
          {effect.unknown && !isHardline ? (
            <div className="approval-details-allow">
              <Button
                variant="secondary"
                size="sm"
                disabled={busy}
                onClick={() => void answer("allowed_once")}
              >
                Allow once
              </Button>
            </div>
          ) : null}
          {isHardline ? (
            <>
              {isBlock ? (
                <div className="approval-stepup">
                  <p className="approval-stepup-hint">
                    {offerCode
                      ? "This command needs your Lana password or a Telegram code to run."
                      : "This command needs your Lana password to run."}
                  </p>
                  <div className="approval-stepup-field">
                    <label className="label" htmlFor={passwordId}>
                      Lana password
                    </label>
                    <input
                      ref={passwordRef}
                      id={passwordId}
                      className="input"
                      type="password"
                      autoComplete="current-password"
                      value={password}
                      disabled={busy}
                      onChange={(event) => setPassword(event.target.value)}
                      onKeyDown={onFieldKeyDown}
                    />
                  </div>
                  {offerCode ? (
                    <>
                      <div
                        className="approval-stepup-or"
                        data-testid="stepup-or"
                        aria-hidden="true"
                      >
                        <span className="approval-stepup-or-line" />
                        <span className="approval-stepup-or-text">or</span>
                        <span className="approval-stepup-or-line" />
                      </div>
                      <div className="approval-stepup-code-row">
                        <div className="approval-stepup-field">
                          <label className="label" htmlFor={codeId}>
                            Telegram code
                          </label>
                          <input
                            id={codeId}
                            className="input approval-stepup-code"
                            type="text"
                            inputMode="numeric"
                            autoComplete="one-time-code"
                            maxLength={6}
                            value={code}
                            disabled={busy}
                            onChange={(event) =>
                              setCode(
                                event.target.value.replace(/\D/g, "").slice(0, 6)
                              )
                            }
                            onKeyDown={onFieldKeyDown}
                          />
                        </div>
                        <Button
                          variant="secondary"
                          disabled={busy || sendingCode || cooldown > 0}
                          onClick={() => void sendCode()}
                        >
                          {cooldown > 0
                            ? "Send code (" + cooldown + "s)"
                            : "Send code"}
                        </Button>
                      </div>
                    </>
                  ) : null}
                  {cooldown > 0 ? (
                    <p className="approval-stepup-note" role="status">
                      {"Code sent to Telegram."}
                    </p>
                  ) : null}
                  {localError ? (
                    <p className="approval-error" role="alert">
                      {localError}
                    </p>
                  ) : null}
                </div>
              ) : null}
              <div className="approval-stepup-actions">
                <Button
                  variant="secondary"
                  disabled={busy}
                  onClick={() => void answer("rejected")}
                >
                  Deny
                </Button>
                <Button
                  variant="primary"
                  disabled={allowDisabled}
                  onClick={() => void answer("allowed_once")}
                >
                  Allow once
                </Button>
              </div>
            </>
          ) : null}
        </div>
      ) : null}

      {approval.error ? (
        <p className="approval-error" role="alert">
          {approval.error}
        </p>
      ) : null}
    </section>
  );
}
