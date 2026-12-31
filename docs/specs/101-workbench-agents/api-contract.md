# Contract: A Lana agent runs coding agents in the Workbench

- **Issue**: —
- **Requirements**: [requirements.md](requirements.md)
- **Requirements revision**: 1
- **Contract revision**: 1
- **Applies to**: config / tool / HTTP / events / CLI
- **Status**: Draft

The UI builds on this file. Errors use the existing JSON error form of the web API. Times are RFC 3339 in UTC.

## Operation index

| Operation | Type | Name | Requirements | Acceptance criteria |
|---|---|---|---|---|
| API-WBA-001 | config | `[agents.NAME.workbench]` | 001–005 | AC-WBA-001, 002 |
| API-WBA-002 | HTTP | `GET /v1/agents/workbench-options` | 003, 071 | AC-WBA-001 |
| API-WBA-003 | tool | `workbench_agent` | 010–047 | AC-WBA-003 to 007, 013, 014 |
| API-WBA-004 | HTTP | `GET /v1/sessions/{id}/coding-agents` | 060, 061, 064 | AC-WBA-016, 017 |
| API-WBA-005 | HTTP | `GET /v1/sessions/{id}/coding-agents/{agent}` | 047, 063 | AC-WBA-012 |
| API-WBA-006 | HTTP | `POST …/{agent}/answer` | 043, 050 | AC-WBA-013, 015 |
| API-WBA-007 | HTTP | `POST …/{agent}/stop`, `POST …/{agent}/resume` | 015, 050 | AC-WBA-015, 020 |
| API-WBA-008 | event | `coding_agents` | 060, 064 | AC-WBA-016 |
| API-WBA-009 | event log | `user/message` with `job.kind = "coding_agent"` | 030–035 | AC-WBA-008, 009, 010 |
| API-WBA-010 | CLI | `lana workbench dsh` | 070, 071 | AC-WBA-019 |

## API-WBA-001: Agent config

```toml
[agents.postman-creater.workbench]
enabled = true            # default false
max_agents = 3            # default 3, 1 to 10
answers = "light"         # "light" (default) or "full_auto"
folders = ["~/coding/project/apikit"]

[[agents.postman-creater.workbench.agents]]
id = "claude-code"        # claude-code, codex, antigravity, command-code, omp, dsh
account = "main"          # "" = the default; must be "" for command-code and dsh; a profile name for omp
model = "opus"            # "" = the default of the tool
permission = "accept-edits"
```

- `id` is unique in the list. An allowed coding agent is one that is in the list.
- A folder is absolute or starts with `~/`. It must exist when saved. `/` and the home folder itself are refused.
- `PUT /v1/agents/{name}` accepts and `GET /v1/config` returns the same object as `workbench`. A request without `workbench` leaves
  it unchanged.
- Validation errors are `400 invalid_config` with the field path.

| Tool | `permission` values that ask | Values that never ask (only with `full_auto`) |
|---|---|---|
| claude-code | `ask` (default), `accept-edits`, `plan` | `auto`, `bypass` |
| codex | `read-only`, `workspace` (default) | `workspace-never`, `bypass` |
| antigravity | `accept-edits` (default), `plan` | `auto`, `bypass` |
| command-code | `ask` (default), `accept-edits`, `plan` | `dont-ask`, `yolo` |
| omp | `ask`, `ask-to-run` (default) | `yolo` |
| dsh | `ask` | — |

## API-WBA-002: Options for the settings

`GET /v1/agents/workbench-options` → `200`

```json
{"agents":[{"id":"claude-code","name":"Claude Code","installed":true,"ready":"signed_in",
  "accounts":[{"id":"main","label":"Main"}],"models":[{"id":"opus","label":"Opus"}],
  "permissions":[{"id":"ask","label":"Ask"},{"id":"bypass","label":"Never ask","needs_full_auto":true}],
  "fixed":{"account":""},"limits":[]}]}
```

- `ready`: `signed_in`, `signed_out`, `key_set`, `key_missing` or `unknown`.
- `fixed.account` is text such as "Own sign-in" when no account can be chosen.
- `limits` holds the gaps from the table in the requirements, as short sentences.

## API-WBA-003: Tool `workbench_agent`

**Text for the model**: "Run coding agents (Claude Code, Codex and others) live in the Workbench and steer them yourself. Use this when the owner wants a
coding agent to do something now. For planned work with steps, checks and review use `orchestration_task`. Do not poll: you are
woken when one finishes, needs an answer or fails. You reach only the coding agents you started."

| Field | Type | For | Meaning |
|---|---|---|---|
| `action` | string | all | `start`, `list`, `read`, `send`, `answer`, `stop` |
| `id` | string | all but `start`, `list` | the coding agent, for example `ca_7k2m` |
| `agent` | string | start | an allowed coding agent |
| `name` | string | start | short name in the list, at most 40 characters |
| `folder` | string | start | an allowed folder, or a folder inside one |
| `assignment` | string | start | the first message, at most 32 KiB |
| `branch` | string | start | optional; default is made from `name` |
| `in_place_quote` | string | start | the owner's words that clearly ask for work in the original folder without a separate copy |
| `full_auto_quote` | string | start, send | the owner's words that clearly ask for full auto, in a message where everything else is harmless |
| `text` | string | send, answer | the message, or a free answer |
| `ask_id` | string | answer | the ask that is answered |
| `option` | string | answer | the key of the option |
| `owner_quote` | string | answer | the owner's words that settle a question, or that answer a heavy ask |
| `to_owner` | string | answer | instead of an answer: why this ask is for the owner |
| `lines` | integer | read | last messages to read, default 20, at most 100 |

Result of `start`, `send`, `answer` and `stop`: the item of API-WBA-004, and `notes` (for example uncommitted changes that are not
in the worktree). `list` gives all own coding agents of this Lana agent. `read` gives the last messages, the state and the open ask with
`ask_id`, `class`, `reason` and `options`.

| Refusal code | When |
|---|---|
| `workbench_off` | the feature is off, or the chat may not use it |
| `agent_not_allowed`, `folder_not_allowed`, `limit_reached` | a limit from the settings |
| `not_found` | unknown, or not started by this Lana agent |
| `in_place_refused`, `folder_busy` | REQ-WBA-021, 022 |
| `ask_is_heavy` | the answer belongs to the owner |
| `quote_not_found` | the quoted words are in no matching owner message, or the whole message does not clearly ask for it |
| `invalid_request` | missing or malformed input, or text from the Lana agent that starts with a shell/slash command or mode prefix |
| `ask_gone` | the ask changed or is answered; nothing was typed |
| `ask_open` | `send` while an ask is open; answer it first |
| `control_locked` | REQ-WBA-050, 051 |
| `workbench_unavailable`, `start_failed` | the core is not running, or the tool did not start (its session is stopped) |

An `owner_quote` for a question matches whole consecutive words of one owner message in this chat, after white space is made equal, with at least two words
or the complete owner message and at least 2 characters; a two-letter fragment such as `th` or a partial word is refused. For a heavy ask the message must be
newer than the ask and the quote must be the whole message. `in_place_quote` and `full_auto_quote` are judged on the whole owner message that
holds the quote, never only the quoted part. The request counts only when every sentence, line and clause of that message, before and after it, is a clear
request, a plain task of known words (`fix the login test`) or a polite word; anything else refuses it, for example `use full auto. actually no, ask me first.`,
a question, a condition, quoted text, a code block or a typo (REQ-WBA-046). The quote must stand in exactly one sentence, the one that asks. In place accepts
only clear words that ask to work in the original folder without a separate copy (for example `work in the original folder`, `langsung di folder asli`,
`tanpa worktree`, `no worktree`); ordinary phrases such as `this repo`, `the repo`, `repo ini`, `folder ini`, `here`, `di sini` and `in place` do not count.
A newer owner message that is not harmless by the same rule ends the older request. On a git repository an in-place quote that does not count uses a worktree
and does not fail the start; in a folder without git it is refused with `quote_not_found` (or `in_place_refused` without any quote). Full auto accepts only
the closed asking forms in English and Indonesian (`full auto`, `full auto aja`, `pakai full auto`, `use full auto`, `suruh full auto`, `run it in full auto`,
`lanjut full auto aja`, `kamu full auto aja`, with an optional task before or after). Its message must not be older than the owner's request for this work:
the newest owner message for start, or the later of that time and the agent's `started_at` for send. On refusal the agent is told to ask the owner or go on without Full auto. A message from a device without
Workbench control is saved with `locked=true` on every runtime and never counts as an `owner_quote`.

Text from the Lana agent (start assignment, send text, resume and free-text answers) is cleaned before typing: escape sequences are removed as a whole, all C0
and C1 control characters and DEL except newline and tab are removed, and CR and CRLF become newline. In a write-in answer each
newline or Tab becomes one space, because it is typed as key presses. Its first visible character after white space, invisible
Unicode spaces and zero-width characters may not start a shell mode, slash command or command/mode prefix (`!`, `/`; plus `#`, `@` for Claude Code, `@` for
Antigravity and Command Code, `#`, `$`, `@` for OMP); such text is refused with `invalid_request` and the message tells the agent to put words before a path, for
example `please read /path/to/file`, or ask the owner to type it. Text typed by the owner in the panel or terminal keeps working as before apart from control
characters.

The light/heavy rule is the stricter allowlist approved by the owner on 30 Dec 2026 (REQ-WBA-040 to 045): only a single plain line whose
program, subcommand and every flag are on the explicit list, with every path resolved inside the assigned folder and not secret-like, is
light. Everything else is heavy, and outside by default, so Full auto answers a heavy ask only when it is proven to stay inside the
allowed folder. A Claude Code Bash dialog's `Runs in <folder>` row after the command is read as its working directory and compared with the
assigned folder; a directory outside, shortened or wrapped keeps the ask heavy and outside.

## API-WBA-004: List

`GET /v1/sessions/{id}/coding-agents` → `200`

```json
{"core":"running","max_agents":3,"active":2,"can_control":true,
 "items":[{"id":"ca_7k2m","name":"Import cURL","agent":"claude-code","workbench_session":"wb_…",
  "chat":"ses_…","repo":"~/coding/project/apikit","folder":"…","worktree":true,"branch":"feat/import-curl",
  "state":"working","now":"Running go test ./importer/...","full_auto":false,"answers":4,
  "ask":null,"error":"","can_resume":false,"started_at":"…","ended_at":null}]}
```

- `state`: `starting`, `working`, `lana_answering`, `needs_owner`, `done`, `failed`, `stopped`.
- `ask`: `{ask_id, kind: "permission"|"question", title, body, options:[{key,label,description}], class: "light"|"heavy", reason, asked_at}`.
- The server sorts: `needs_owner`, then active, then the newest that ended.
- `can_control` is false for a locked remote device. `core` is `running` or `stopped`.
- `error` carries the failure reason, or the overlap text when the owner wakes a Done agent from the panel or terminal while another active coding agent works in its folder; the woken agent stays `working` and the panel and list show the overlap.
- Unknown chat: `404`.

The panel uses the existing Workbench routes for the chat view, the message box and the terminal, with `workbench_session`. A message or key from there is
recorded as the owner's.

## API-WBA-005: One coding agent

`GET …/{agent}` → the item, and

```json
{"assignment":"…","log":[{"at":"…","ask_id":"ask_…","by":"agent","who":"postman-creater","asked":"go build ./...",
  "answer":"Yes, this once","class":"light","reason":"build","quote":""}]}
```

`by`: `rule` (light, answered by the daemon), `agent`, `owner` or `terminal` (answered there, answer unknown). The UI shows `rule` and
`agent` with the name of the Lana agent.

## API-WBA-006: Answer by the owner

`POST …/{agent}/answer` with `{"ask_id":"…","option":"1"}` or `{"ask_id":"…","text":"…"}`, or an option with text for "No, and tell it what to do".

| Condition | Status | Code |
|---|---:|---|
| Answered | 200 | the item |
| The ask changed or is gone | 409 | `ask_gone` |
| Device locked | 403 | `control_locked` |
| Core not running | 503 | `workbench_unavailable` |

A repeat with the same `ask_id` types nothing and returns 409. An open ask keeps its `ask_id` when a pane width change wraps rows differently: the fingerprint joins dialog rows without white space and leaves out rows that draw only the frame. Two asks that differ in any other character stay different, and an answer still checks that the screen shows the same ask.

## API-WBA-007: Stop and resume

- `POST …/{agent}/stop` ends the process. Stop on a `done` agent ends its live process and moves it to `stopped`; the panel offers Stop for it. A repeat returns the item. The worktree stays.
- `POST …/{agent}/resume` works for `failed` and `stopped`. It checks the limits of today again: `409 limit_reached`, `409 not_resumable`, `409 folder_missing`, `409 folder_busy` when another active agent overlaps the folder or checkout.
- A `send` to a `done` agent that would overlap an active agent returns `409 folder_busy` and types nothing. One agent per original folder is checked at start, resume, send to a Done agent and a Done agent woken by the panel or terminal, under the lock of the state change.
- Both return `403 control_locked` on a locked device.

## API-WBA-008: Event

Topic `coding_agents:<chat id>` on `/v1/events/ws`. Payload: the full body of API-WBA-004, at most 4 times per second. A client that reconnects gets the
current body first.

## API-WBA-009: Notice in the chat

The existing `job` object gets optional fields. Old clients show `label`.

```json
{"id":"ca_7k2m","command":"Import cURL","status":"needs_owner","exit_code":0,"label":"Codex wants to push a branch",
 "kind":"coding_agent","notices":["ntc_…"],"agents":[{"id":"ca_7k2m","event":"ask","ask_id":"ask_…"}]}
```

- `event`: `finished`, `ask`, `failed` or `wake_limit`. `notices` is the proof that a notice was heard.
- The card is drawn from the live list. When `ask_id` is no longer open, the card shows who answered and what.

## API-WBA-010: `lana workbench dsh`

`lana workbench dsh --cwd <folder> [--model <id>] [--resume <session>] --journal <file>`

- Runs `dsh --profile acp` as a child, draws the conversation in the terminal, and reads messages and answers from it.
- Writes one JSON line per message, tool step, ask and answer to the journal (mode 0600).
- Exit code 0 after a normal end, 1 when dsh fails, 2 for wrong flags.

## Compatibility

- **Breaking change**: No. All fields and routes are new. `GET/PUT /v1/coding-agents` (hook setup) stays as it is.

## Blocking contract questions

None.

## Approval

- **Approved by**: —
- **Approved on**: —
