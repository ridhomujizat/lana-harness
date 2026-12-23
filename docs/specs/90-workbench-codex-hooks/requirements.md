# Spec 90: Workbench hooks for Codex

Status: approved by the owner 2026-12-15 (chat request: "agent hook install
untuk codex dan agy"). Antigravity already has its hooks (spec 77
REQ-WRA-009); this spec adds Codex, behind the same switch.

## Codex hooks (Codex CLI 0.177, hooks are a stable feature, on by default)

Codex reads user hooks from `$CODEX_HOME/hooks.json`. The shape is the one of
Claude Code's settings.json `hooks` object: event name -> array of matcher
groups `{"matcher": "<regex>", "hooks": [{"type": "command", "command":
"...", "timeout": N}]}`. A command gets one JSON object on stdin (common
fields `session_id`, `cwd`, `hook_event_name`; PostToolUse adds `tool_name`,
`tool_input`, `tool_response`). File edits run as tool `apply_patch`
(matcher aliases `Edit`, `Write`); `tool_input.command` holds the patch text.
A SessionStart command may print
`{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"..."}}`.
Codex runs a new or changed non-managed hook only after the owner trusts it
once with `/hooks` in Codex.

## Requirements

- REQ-WCH-001: The switch manages a Codex folder kind `codex` (file
  `<CODEX_HOME>/hooks.json`):
  - the owner's CODEX_HOME (`$CODEX_HOME`, else `~/.codex`), only on the main
    daemon (the same gate as the owner's agy folder) and only when that
    folder exists;
  - every configured Codex account (provider kind of the codex subscription
    provider, built-in excluded), at `llmcall.CodexHomeDir`.
- REQ-WCH-002: Install merges two Lana entries into hooks.json and keeps every
  other key and entry, like the Claude Code install (backup once as
  `hooks.json.lana-bak`, 0600, folder created 0700):
  - `SessionStart`, no matcher:
    `[ -n "$LANA_WORKBENCH_SESSION" ] && exec '<lana>' workbench hook session-start --agent codex; exit 0`
  - `PostToolUse`, matcher `apply_patch|Edit|Write`:
    `[ -n "$LANA_WORKBENCH_SESSION" ] && exec '<lana>' workbench hook post-edit --agent codex; exit 0`
  Remove takes out only those two; Installed checks both.
- REQ-WCH-003: `lana workbench hook session-start --agent codex` prints the
  Claude Code answer shape (SessionStart additionalContext with the Workbench
  pane text) inside a pane, nothing outside. Exit 0 always.
- REQ-WCH-004: `lana workbench hook post-edit --agent codex` reads the edited
  file from `tool_input.command` (the apply_patch text: the first `*** Add
  File: `, `*** Update File: `, `*** Delete File: ` or `*** Move to: ` path),
  else from `tool_input.file_path` / `tool_input.path`, resolves it against
  `cwd`, and reports it like the agy post-edit (workbenchReportEdit). It
  prints nothing and exits 0 on every path, so it never blocks Codex.
- REQ-WCH-005: Settings > Hooks (spec 97 REQ-MSY-050) names Codex: title
  "Connect Claude Code, Antigravity and Codex to the Workbench", the folder
  count lists Codex, and while a Codex folder is listed the row says Codex
  asks to trust new hooks once with `/hooks`.
