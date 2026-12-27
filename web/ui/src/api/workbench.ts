import { ApiError, request } from "./client";
import { devicePath } from "./devices";
import { isSharedEventBusEnabled, subscribeEventTopic } from "./event-bus";

/* Spec 55: the Workbench API. Sessions live in the workbench core process;
   the daemon proxies them under /v1/workbench (REQ-WB-040, REQ-WB-041). */

export type SessionState = "working" | "idle" | "exited";

export interface WorkbenchSession {
  id: string;
  title: string;
  command: string[];
  dir: string;
  labels?: Record<string, string>;
  pid: number;
  created: string;
  cols: number;
  rows: number;
  program: string;
  cwd?: string;
  state: SessionState;
  exit_code: number;
  needs_you: boolean;
  last_output: string;
  attached: number;
  /* The coding agent running in the session (herdr labels: claude, codex,
     cursor, omp, opencode, …) and its screen-derived state. */
  agent?: string;
  agent_state?: "idle" | "working" | "blocked" | "unknown" | "";
  /* Spec 60: set when the core brought the session back after a restart,
     until its program exits or it is restarted; resumed_agent names the
     agent whose resume command was typed into it. */
  restored?: string;
  resumed_agent?: string;
  /* Spec 89 REQ-WLR-005: the agent comes back when the pane is first opened
     (restore mode "open"); until then the pane runs only its shell. */
  resume_pending?: boolean;
  /* The name the agent gave its conversation (Codex thread name, Antigravity
     conversation title), for agents that write no task title to the
     terminal. Set only while the agent runs. */
  agent_title?: string;
  /* Spec 69: the worktree the agent in this pane reported with
     `lana workbench use`, and when. The daemon adds them; the core never
     sends them. */
  work_dir?: string;
  work_dir_at?: string;
  /* Spec 82: whether the pane's Claude Code conversation can be switched to
     another account in place ("ready"), or why not; the conversation id it
     would resume and the claude config dir it runs under ("" or absent for
     the built-in account). An older core sends none of them. */
  account_switch?: "ready" | "no_conversation" | "not_switchable";
  /* Spec 83, spec 88: the agent of that conversation; agent_config_dir is
     then an Antigravity pane's account HOME or a Codex pane's CODEX_HOME. */
  conversation_agent?: "claude" | "agy" | "codex";
  conversation_id?: string;
  agent_config_dir?: string;
  /* Client only, never sent by the core: the agent finished while its pane
     was not in view (herdr's "done"). */
  done?: boolean;
  /* Client only: the agent this pane is about to run while it is still a shell
     (workbench-chat-boot.ts), so its name and logo do not flash "zsh". */
  starting_agent?: string;
}

export interface CreateSessionInput {
  command?: string[];
  dir?: string;
  cols?: number;
  rows?: number;
  title?: string;
  labels?: Record<string, string>;
  /* One line typed into the new shell once it has printed (no line breaks,
     at most 4 KiB); the pane stays the shell. */
  input?: string;
  /* The Claude Code account the typed line launches (spec 81 REQ-SMC-005):
     for a named account the daemon first mirrors the built-in account's MCP
     servers into it. */
  claude_account?: string;
  /* The Antigravity account the typed line launches (spec 83 REQ-WAG-004):
     for a named account the daemon first relinks its mcp_config.json. */
  agy_account?: string;
}

export type AttachMode = "control" | "view";

export function listWorkbenchSessions(device?: string): Promise<{ sessions: WorkbenchSession[] }> {
  return request("GET", devicePath(device, "/v1/workbench/sessions"));
}

export function createWorkbenchSession(input: CreateSessionInput, device?: string): Promise<WorkbenchSession> {
  return request("POST", devicePath(device, "/v1/workbench/sessions"), input);
}

export function killWorkbenchSession(id: string, device?: string): Promise<unknown> {
  return request("DELETE", devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id)));
}

export function restartWorkbenchSession(id: string, device?: string): Promise<WorkbenchSession> {
  return request("POST", devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id) + "/restart"));
}

/* Spec 82 REQ-WAS-002, spec 83 REQ-WAG-003, spec 88 REQ-WCX-004: stops the
   pane's agent and resumes its conversation on another account: a Claude
   Code account ("claude-code" for the built-in one), an Antigravity account
   ("antigravity") or a Codex account ("codex"). A refusal is a 409 ApiError
   with code no_conversation, not_switchable, still_running or core_outdated. */
export function switchWorkbenchAccount(
  id: string,
  account: string,
  agent: "claude" | "agy" | "codex" = "claude",
  device?: string,
): Promise<WorkbenchSession> {
  return request(
    "POST",
    devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id) + "/switch-account"),
    agent === "agy" ? { agy_account: account } : agent === "codex" ? { codex_account: account } : { claude_account: account },
  );
}

/* Run here: types an account's launch line into a pane that sits at its
   shell prompt, after the same account prep as a New tab (claude_account
   mirrors MCP servers, agy_account relinks mcp_config.json). A pane that is
   not at its prompt is a 409 ApiError with code pane_busy. */
export function runInWorkbenchSession(
  id: string,
  input: string,
  accounts: { claude_account?: string; agy_account?: string } = {},
  device?: string,
): Promise<WorkbenchSession> {
  return request("POST", devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id) + "/run"), { input, ...accounts });
}

/* Spec 84 REQ-WBR-002: the Workbench core process and whether it is older
   than the daemon (a core keeps running across updates). */
export interface WorkbenchCore {
  running: boolean;
  version: string;
  commit: string;
  daemon_version: string;
  daemon_commit: string;
  outdated: boolean;
  sessions: number;
}

export function getWorkbenchCore(): Promise<WorkbenchCore> {
  return request("GET", "/v1/workbench/core");
}

/* Spec 84 REQ-WBR-003: stops the core and starts a new one from the daemon's
   build; the panes come back through the spec 60 restore. 409
   restart_running while another restart runs, 503 when the new core does not
   come up. */
export function restartWorkbenchCore(): Promise<WorkbenchCore> {
  return request("POST", "/v1/workbench/core/restart");
}

/* Spec 89 REQ-WLR-001: how the core brings agent conversations back after a
   restart. "open" resumes an agent when its pane is first opened, "startup"
   resumes every agent at once, "off" restores the shells only. */
export type WorkbenchRestoreMode = "open" | "startup" | "off";

export interface WorkbenchRestore {
  agents: WorkbenchRestoreMode;
}

/* Spec 89 REQ-WLR-010. */
export function getWorkbenchRestore(): Promise<WorkbenchRestore> {
  return request("GET", "/v1/workbench/restore");
}

export function setWorkbenchRestore(agents: WorkbenchRestoreMode): Promise<WorkbenchRestore> {
  return request("PUT", "/v1/workbench/restore", { agents });
}

/* Spec 71 REQ-WC-057a: how long browser drops are kept before the daily
   sweep. keep_days is 7, 30, 90, or 0 (forever). */
export type WorkbenchDropsKeepDays = 7 | 30 | 90 | 0;

export interface WorkbenchDropsRetention {
  keep_days: WorkbenchDropsKeepDays;
}

export function getWorkbenchDropsRetention(): Promise<WorkbenchDropsRetention> {
  return request("GET", "/v1/workbench/drops/retention");
}

export function setWorkbenchDropsRetention(
  keepDays: WorkbenchDropsKeepDays,
): Promise<WorkbenchDropsRetention> {
  return request("PUT", "/v1/workbench/drops/retention", { keep_days: keepDays });
}

/* Spec 91 REQ-WNS-010: the folders inside a folder of the home tree. */
export interface WorkbenchFolderEntry {
  name: string;
  path: string;
  git: boolean;
  branch?: string;
}
export interface WorkbenchFolderList {
  path: string;
  display: string;
  parent: string; // "" at the home folder
  branch?: string;
  entries: WorkbenchFolderEntry[];
  truncated?: boolean;
}

export function listWorkbenchFolders(path: string, device?: string): Promise<WorkbenchFolderList> {
  return request("GET", devicePath(device, "/v1/workbench/folders?path=" + encodeURIComponent(path || "~")));
}

/* Spec 91 REQ-WNS-020: the folders new spaces were made in, newest first. */
export interface WorkbenchRecentFolder {
  path: string;
  display: string;
  used_at: string;
  git: boolean;
  branch?: string;
}
export interface WorkbenchRecentFolders {
  folders: WorkbenchRecentFolder[];
}

export function getRecentFolders(device?: string): Promise<WorkbenchRecentFolders> {
  return request("GET", devicePath(device, "/v1/workbench/folders/recent"));
}

export function addRecentFolder(path: string, device?: string): Promise<WorkbenchRecentFolders> {
  return request("POST", devicePath(device, "/v1/workbench/folders/recent"), { path });
}

export function clearRecentFolders(): Promise<WorkbenchRecentFolders> {
  return request("DELETE", "/v1/workbench/folders/recent");
}

/* Spec 91 REQ-WNS-030: what New space and ⌘T select first, and the last pick. */
export type NewSpaceStart = "agent" | "agent_shell" | "shell";
export type NewSpaceProgram = "shell" | "claude" | "agy" | "codex";
export type NewSpaceAgent = "last" | NewSpaceProgram;
export type NewSpaceAccount = "auto" | "last";
export interface NewSpaceSettings {
  start: NewSpaceStart;
  agent: NewSpaceAgent;
  account: NewSpaceAccount;
  last_program: "" | NewSpaceProgram;
  last_accounts: Partial<Record<"claude" | "agy" | "codex", string>>;
}
export const NEW_SPACE_DEFAULTS: NewSpaceSettings = {
  start: "agent",
  agent: "last",
  account: "auto",
  last_program: "",
  last_accounts: {},
};

export function getNewSpaceSettings(device?: string): Promise<NewSpaceSettings> {
  return request("GET", devicePath(device, "/v1/workbench/newspace"));
}

export function setNewSpaceSettings(patch: Partial<NewSpaceSettings>, device?: string): Promise<NewSpaceSettings> {
  return request("PUT", devicePath(device, "/v1/workbench/newspace"), patch);
}

export function resizeWorkbenchSession(id: string, cols: number, rows: number): Promise<unknown> {
  return request("POST", "/v1/workbench/sessions/" + encodeURIComponent(id) + "/resize", { cols, rows });
}

export function getWorkbenchLayout(device?: string): Promise<unknown> {
  return request("GET", devicePath(device, "/v1/workbench/layout"));
}

/* Spec 100: sent after this laptop's layout was saved here, so the sidebar
   pins follow at once. */
export const WORKBENCH_LAYOUT_EVENT = "lana:workbench-layout";

export function putWorkbenchLayout(layout: unknown, device?: string): Promise<unknown> {
  return request("PUT", devicePath(device, "/v1/workbench/layout"), layout).then((result) => {
    if (!device) window.dispatchEvent(new Event(WORKBENCH_LAYOUT_EVENT));
    return result;
  });
}

/* Spec 61 REQ-WP-001, REQ-WP-002: the daemon reads a file a terminal pointed
   at (a path with an optional :line[:col]) and reports how to show it. */
/* "dir": the link named a folder; url and raw_url are empty and root is its
   git root, when it has one. */
export type WorkbenchPreviewKind = "html" | "markdown" | "image" | "pdf" | "text" | "binary" | "dir";

export interface WorkbenchPreview {
  path: string;
  name: string;
  dir: string;
  kind: WorkbenchPreviewKind;
  size: number;
  line: number;
  col: number;
  url: string;
  raw_url: string;
  /* The git root of a folder link (kind "dir"), absent outside a repo. */
  root?: string;
}

/* The links in a preview are paths on the laptop that answered; through a
   linked laptop they go by its proxy. */
export function onDevice<T extends object>(data: T, device?: string): T {
  if (!device || !data) return data;
  const next = { ...data } as T & { url?: string; raw_url?: string };
  if (next.url?.startsWith("/v1/workbench/")) next.url = devicePath(device, next.url);
  if (next.raw_url?.startsWith("/v1/workbench/")) next.raw_url = devicePath(device, next.raw_url);
  return next;
}

export function previewWorkbenchFile(session: string, link: string, dir?: string, device?: string): Promise<WorkbenchPreview> {
  return request<WorkbenchPreview>("POST", devicePath(device, "/v1/workbench/preview"), { session, link, dir: dir || undefined }).then((data) =>
    onDevice(data, device)
  );
}

/* The WebSocket URL of one attachment (REQ-WB-041). Same origin, so the
   session cookie goes with it. */
export function attachURL(id: string, mode: AttachMode, device?: string): string {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  return (
    scheme + "//" + window.location.host +
    devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id) + "/attach?mode=" + mode)
  );
}

export type WorkbenchEvent =
  | { type: "session.created" | "session.updated"; session: WorkbenchSession }
  | { type: "session.removed"; session: WorkbenchSession }
  | { type: "layout.changed"; layout: unknown }
  /* Spec 70 REQ-WM-083: a subscribed root's summary changed. */
  | { type: "git.root"; root: string; etag: string; repos: Record<string, string> };

const EVENT_TYPES = ["session.created", "session.updated", "session.removed", "layout.changed", "git.root"] as const;

/* Subscribes to the core events over SSE (REQ-WB-030, REQ-WB-040). The
   browser's EventSource reconnects by itself; onOpen fires on every
   (re)connect so the caller can reload the full list. */
export function subscribeWorkbench(
  onEvent: (event: WorkbenchEvent) => void,
  onOpen?: () => void,
  device?: string
): () => void {
  if (isSharedEventBusEnabled()) {
    const topic = device ? `remote_workbench:${device}` : "workbench";
    return subscribeEventTopic(topic, {
      onReady() {
        onOpen?.();
      },
      onEvent(type, payload) {
        if (!payload || typeof payload !== "object") return;
        const data = payload as Record<string, unknown>;
        if (type === "layout.changed") {
          onEvent({ type, layout: data.layout ?? data });
        } else if (type === "git.root") {
          onEvent({
            type,
            root: String(data.root ?? ""),
            etag: String(data.etag ?? ""),
            repos: (data.repos ?? {}) as Record<string, string>,
          });
        } else if (
          type === "session.created" ||
          type === "session.updated" ||
          type === "session.removed"
        ) {
          const session = (data.session ?? data) as WorkbenchSession;
          onEvent({ type, session } as WorkbenchEvent);
        }
      },
    });
  }

  if (typeof EventSource === "undefined") {
    return () => {};
  }
  const source = new EventSource(devicePath(device, "/v1/workbench/events"), { withCredentials: true });
  const handlers = EVENT_TYPES.map((type) => {
    const handler = (message: MessageEvent) => {
      try {
        const data = JSON.parse(String(message.data)) as Record<string, unknown>;
        if (type === "layout.changed") {
          onEvent({ type, layout: data.layout ?? data });
        } else if (type === "git.root") {
          onEvent({ type, root: String(data.root ?? ""), etag: String(data.etag ?? ""), repos: (data.repos ?? {}) as Record<string, string> });
        } else {
          const session = (data.session ?? data) as WorkbenchSession;
          onEvent({ type, session } as WorkbenchEvent);
        }
      } catch {
        /* A malformed event is skipped. */
      }
    };
    source.addEventListener(type, handler as EventListener);
    return [type, handler] as const;
  });
  if (onOpen) {
    source.addEventListener("open", onOpen);
  }
  return () => {
    for (const [type, handler] of handlers) {
      source.removeEventListener(type, handler as EventListener);
    }
    if (onOpen) {
      source.removeEventListener("open", onOpen);
    }
    source.close();
  };
}

/* Files dropped on a terminal in a browser: the daemon saves them and returns
   their absolute paths, which the page types into the session. The macOS app
   sends real paths instead (LanaWebView). */
export function uploadWorkbenchDrops(files: File[], device?: string): Promise<string[]> {
  const form = new FormData();
  for (const file of files) form.append("files", file, file.name);
  return request<{ paths?: string[] }>("POST", devicePath(device, "/v1/workbench/drops"), form).then(
    (response) => (response && response.paths) || [],
  );
}

/* Spec 69 REQ-WA-021: drop the worktree an agent reported for a session, so
   the pane follows its process directory again. */
export function clearWorktreeReport(id: string, device?: string): Promise<void> {
  return request("DELETE", devicePath(device, "/v1/workbench/sessions/" + encodeURIComponent(id) + "/worktree"));
}

/* Open a local file in its default macOS app or reveal it in Finder. Refused
   for remote browsers by the daemon. */
export function openDesktopFile(path: string, mode: "open" | "reveal"): Promise<void> {
  return request("POST", "/v1/workbench/file/open", { path, mode });
}

/* Put text on the clipboard of this laptop, for a copy the browser refused.
   macOS only, and refused for remote browsers by the daemon. */
export function copyOnDesktop(text: string): Promise<void> {
  return request("POST", "/v1/desktop/clipboard", { text });
}

/* Spec 69 REQ-WA-014: the Claude Code hooks switch (SessionStart + PreToolUse
   pre-edit). The hooks are installed only by the owner's action: "unset" means
   never asked, so the Workbench shows the install notice while needs_install.
   Spec 77 REQ-WRA-009: the same switch manages the Antigravity (agy) hooks.json
   folders, and spec 90 REQ-WCH-001 the Codex hooks.json folders; kind tells
   them apart (missing from an older daemon = "claude"). */
export interface AgentHookFolder {
  dir: string;
  account: string;
  kind?: "claude" | "antigravity" | "codex";
  installed: boolean;
  error?: string;
}

export interface AgentHookState {
  enabled: boolean;
  state?: "unset" | "on" | "off";
  needs_install?: boolean;
  folders: AgentHookFolder[];
}

export function getAgentHook(): Promise<AgentHookState> {
  return request("GET", "/v1/workbench/agent-hook");
}

export function setAgentHook(enabled: boolean): Promise<AgentHookState> {
  return request("PUT", "/v1/workbench/agent-hook", { enabled });
}

/* Spec 77 REQ-WRA-005: the Router Claude Code account every new Workbench
   terminal runs `claude` on (its CLAUDE_CONFIG_DIR and
   CLAUDE_SECURESTORAGE_CONFIG_DIR). The built-in account "claude-code" has
   config_dir "" and sets neither. */
export interface WorkbenchClaudeAccount {
  account: string;
  config_dir: string;
  /* false when the daemon is older than spec 77 (404): the value is then
     the built-in account and cannot be changed. */
  supported: boolean;
}

const BUILTIN_CLAUDE_ACCOUNT = "claude-code";

function claudeAccountValue(data: Partial<WorkbenchClaudeAccount> | null): WorkbenchClaudeAccount {
  return {
    account: String(data?.account || BUILTIN_CLAUDE_ACCOUNT),
    config_dir: String(data?.config_dir || ""),
    supported: true,
  };
}

export async function getWorkbenchClaudeAccount(device?: string): Promise<WorkbenchClaudeAccount> {
  try {
    return claudeAccountValue(await request<Partial<WorkbenchClaudeAccount> | null>("GET", devicePath(device, "/v1/workbench/claude-account")));
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      return { account: BUILTIN_CLAUDE_ACCOUNT, config_dir: "", supported: false };
    }
    throw err;
  }
}

export async function setWorkbenchClaudeAccount(account: string): Promise<WorkbenchClaudeAccount> {
  return claudeAccountValue(
    await request<Partial<WorkbenchClaudeAccount> | null>("PUT", "/v1/workbench/claude-account", { account }),
  );
}

/* Spec 88 REQ-WCX-001, REQ-WCX-004: the Router's Codex accounts (CODEX_HOME
   folders), read by the Accounts popup and the launcher. The built-in account
   is named "codex" and has home "". A plan window is whatever the Router
   reports; the popup only shows the plan as a tag. */
export interface CodexWindow {
  label?: string;
  used_percent?: number | null;
  resets_at?: string | null;
}

export interface CodexAccount {
  name: string;
  label?: string;
  home?: string;
  builtin: boolean;
  signed_in: boolean;
  email?: string;
  plan?: string;
  priority?: number;
  disabled?: boolean;
  pool?: boolean;
  windows?: CodexWindow[];
  error?: string;
}

export interface CodexStatus {
  installed: boolean;
  accounts: CodexAccount[];
}

export function getCodex(device?: string): Promise<CodexStatus> {
  return request<CodexStatus>("GET", devicePath(device, "/v1/router/codex"));
}
