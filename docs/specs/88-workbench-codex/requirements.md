# Spec 88: Codex in the Workbench: accounts, panes, restore, switch, and chat view

- **Status**: Approved (owner 2026-12-14: "oke lanjut sampai selesai")
- **Revision**: 2 (T-001 field study 2026-12-14: detection by open files, resume needs only `sessions/`, screen fixtures); 1 (owner 2026-12-14, same interview as spec 87: Workbench Accounts + panes and the chat view are in the
  first release; Workbench runs the `codex` CLI)
- **Branch**: feature/codex (with spec 87)
- **ADR**: [0024](../../adr/0024-chatgpt-subscription-as-native-provider.md) item 6
- **Related**: spec 60 (restore), spec 69 (follow worktree), spec 71 (Claude chat view), spec 77 (Workbench
  accounts), spec 81 (shared MCP), spec 82/83 (Switch here), spec 86 (usage), agy chat view (2026-12-10)

## Context

The Workbench already knows a `codex` pane's state (the agentdetect manifest `codex.toml`). It has no Codex
accounts, does not restore a Codex conversation after a reboot, cannot switch it to another account, and has no
chat view for it. Spec 87 makes Codex accounts `CODEX_HOME` folders managed on the Router page. This spec uses the
same accounts in the Workbench and gives Codex panes what Claude Code and Antigravity panes have.

## Requirements

### REQ-WCX-001: Codex in the Accounts popup

The Accounts popup gets a **Codex** group after Antigravity, with the same row layout, search, and collapse. Each
row has **New tab**, which runs `codex` in a new tab. The built-in account runs plain `codex`. A named account
runs `env CODEX_HOME='<home>' codex`. The row also has **Switch here** (REQ-WCX-004). Sign-in links to the Router
page. Codex has no Workbench default account, like Antigravity.

### REQ-WCX-002: Shared history and settings

Named account folders link to the owner's `~/.codex` files, so `codex resume` lists every conversation under
every account, and MCP servers, skills, and instructions stay the same: `sessions/`, `session_index.jsonl`,
`history.jsonl`, `config.toml`, `AGENTS.md`, `skills/`, and `plugins/`. The SQLite files (`state_*.sqlite`,
`thread_history_*.sqlite`, and the others) are never linked. A live check on 2026-12-14 showed that
`codex resume <id>` under another `CODEX_HOME` finds the conversation from `sessions/` alone. Linking follows spec 77: an existing link is kept, a real file or
folder is renamed `<name>.before-share-<unix>` and linked, and an owner file that does not exist is skipped.
`auth.json`, its lock files, `installation_id`, and `models_cache.json` stay per account. The gate is spec 77's:
the main daemon, or `LANA_SHARE_HISTORY=1`. Links are checked again before each launch (New tab, Switch here,
restore), the way spec 83 REQ-WAG-004 relinks `mcp_config.json`. Failures are logged and the launch goes on.

### REQ-WCX-003: The Workbench learns a Codex pane's conversation

Codex hooks are not used. User hooks need a trust hash that Codex writes after the owner reviews them, so a hook
lana installs would not run (codex 0.172 `hooks/src/engine/discovery.rs`). Instead, the core reads the open files of
the pane's foreground `codex` process. A running `codex` holds `<CODEX_HOME>/thread-writer-locks/<thread id>.lock`
open for its conversation, and holds the rollout file open once the first turn is written (checked live
2026-12-14). On macOS the core uses `proc_pidinfo`/`proc_pidfdinfo` (or `lsof -p <pid> -Fn` as the fallback). The
first lock path that matches `thread-writer-locks/<uuid>.lock` gives:

- the conversation id, which is the UUID;
- the account, which is the folder above `thread-writer-locks`. It is `""` when that folder is the owner's
  `~/.codex`, else the named account whose home it is.

The core stores both in the pane record (`agent: "codex"`, id, home, time), like spec 83's agy record. It checks
each time it sees a codex process start in the pane, and again every 5 seconds until it finds an id. Following
the worktree (spec 69) is out of scope for Codex panes.

### REQ-WCX-004: Restore and Switch here

A restored Codex pane is a shell with `codex resume <id>` typed (spec 60). With no id it is `codex resume --last`.
A named account gets the `env CODEX_HOME='<home>'` prefix. **Switch here** follows spec 82: it acts on the focused
pane and is off with a tooltip when there is no Codex conversation or the pane already uses that account. It asks
first when Codex is working ("Codex is working in this pane. Stop it and switch to <account>?"). It stops `codex`
with Ctrl+C until the shell owns the terminal, types the line for the new account, and records the new home.
`POST /v1/workbench/sessions/{id}/switch-account` takes `{"codex_account": "<name>"}`. `still_running` reads "Codex
did not exit. Exit it in the pane and try again."

### REQ-WCX-005: Chat view for Codex panes

A Codex pane gets the Terminal ⇄ Chat toggle of spec 71. A new package `internal/workbench/codexchat` does two
jobs:

- **Transcript**: it reads the conversation's rollout file (`sessions/YYYY/MM/DD/rollout-*-<id>.jsonl`, found from
  the recorded id). It maps `response_item` messages, reasoning summaries, function calls with their outputs,
  `event_msg` task start, task end, and token counts to the chat timeline. The file is read incrementally.
- **Screen**: it reads the live terminal screen for what the file does not have yet: working, idle, the trust
  dialog, command approval, questions and answer lists, and the model picker. The chat answers these by sending
  the keys Codex expects. Screen fixtures come from real `codex` panes (T-001), like the agy fixtures.

The composer types the prompt into the pane and submits it. The model picker drives Codex's `/model` picker
(model, then effort), like the agy model picker. The footer shows model, effort, and the permission preset Codex
shows. Claude and agy chat behaviour stays the same.

### REQ-WCX-006: Usage dashboard

Spec 86 reads Codex rollouts: the token counts per conversation, model, project (cwd), and account (the
conversation's recorded home, else the built-in account). The Limits card shows the latest `rate_limits` of each
account from its newest rollout when spec 87 has nothing newer.

## Acceptance

- `AC-WCX-001`: the popup shows the Codex group, and New tab sends the right command for the built-in and a named
  account.
- `AC-WCX-002`: linking creates the links, renames a real file, keeps an existing link, skips missing owner files,
  and never touches `auth.json`.
- `AC-WCX-003`: a fake open-file list with a `thread-writer-locks/<uuid>.lock` path gives the id and home; a
  path without a UUID gives nothing.
- `AC-WCX-004`: restore types `codex resume <id>` with and without the `CODEX_HOME` prefix; Switch here on a fake
  shell pane with a fake `codex` that exits on Ctrl+C types the new line; a `claude_account` switch of a Codex pane
  is `no_conversation`.
- `AC-WCX-005`: the transcript parser over recorded rollout fixtures (text, tools, reasoning, token counts) and
  the screen parser over the recorded screens (idle, working, trust, approval, question, model picker).
- `AC-WCX-006`: the usage index counts a rollout fixture's tokens under the right account and project.
- Live (owner's Mac): New tab on both accounts, `/resume` lists both accounts' conversations, Switch here
  continues the conversation, a reboot restores it, and the chat view sends a prompt, answers an approval, and
  changes the model.
- `go test ./...`, `golangci-lint run`, web typecheck, tests, and eslint are green. Tests never run a real
  `codex`.

## Out of scope

Codex Cloud tasks, `codex app` (the desktop app), Codex conversations started outside the Workbench in the chat
view, and a custom `codex` binary path in typed lines.

## Tasks

- **T-001 Field study.** Done 2026-12-14. Screen fixtures are in `internal/workbench/codexchat/testdata/screens`,
  and trimmed rollouts in `testdata/rollouts`. Facts:
  - Approval dialog: "Would you like to run the following command?", the options "› 1. Yes, proceed (y)" / "2. Yes,
    and don't ask again … (p)" / "3. No, and tell Codex what to do differently (esc)", and the footer "Press enter to
    confirm or esc to cancel".
  - `/model` opens "Select Model and Effort" (numbered rows, "(current)" marks the current model), then "Select
    Reasoning Level for <model>" with the footer "enter default · s session · esc back". The chat picks with `s`
    (this session only), so Codex's global default stays the same.
  - Footer line: "<Model display> <effort> · <cwd>[ · <thread title>]".
  - Working line: "• Working (2s • esc to interrupt)".
  - Ctrl+C on an idle prompt twice exits and prints "codex resume <id>".
  - Tools in rollouts are `custom_tool_call` named `exec`, with JS input such as `tools.exec_command({cmd:"…"})`,
    plus `custom_tool_call_output`. Assistant messages carry `phase` (`commentary` or `final_answer`).
  - `codex resume <id>` does not need the thread databases (REQ-WCX-002).
  - No trust dialog appeared in a non-git folder. Questions (`request_user_input`) were not recorded. The screen
    parser treats any unknown numbered list with "enter" and "esc" in its footer as a dialog and shows it as
    text with its options.
- **T-002 Account folders and links** (`internal/claudeshare/codex.go`, REQ-WCX-002).
- **T-003 Conversation detection** (`internal/workbench/codex.go`, REQ-WCX-003).
- **T-004 Restore and switch** (`internal/workbench/{codex,resume,switch}.go`, REQ-WCX-004).
- **T-005 codexchat package** (transcript and screen, REQ-WCX-005).
- **T-006 Web chat wiring** (`web/workbench_chat.go` reader, endpoints) and **T-007 web UI** (popup group, chat
  context for Codex).
- **T-008 Usage index** (`internal/usage/codex.go`, REQ-WCX-006).
- **T-009 Live test** on a scratch daemon and a scratch Workbench core, never the owner's live panes.
