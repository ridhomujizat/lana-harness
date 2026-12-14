# Spec 87: ChatGPT subscription as a native Codex provider

- **Status**: Approved (owner 2026-12-14: "oke lanjut sampai selesai. gunakan ~/.codex token saya untuk test … jangan menghapus token yg udh ada")
- **Revision**: 2 (T-001 wire facts, 2026-12-14); 1 (owner 2026-12-14: "lana harnes di agent dan workbench sekarang selain claude code dan antigrafity
  buat support open ai subcribe"; interview: all four parts in the first release; "kalau openai lebih bebas"; native
  OAuth for agents and the Router, CLI for Workbench; spec first, then build)
- **Branch**: feature/codex (worktree ../lana-harness-worktree/codex)
- **ADR**: [0024](../../adr/0024-chatgpt-subscription-as-native-provider.md)
- **Related**: spec 37 (router, limits, call records), spec 39 (Claude Code accounts), spec 74 (Antigravity accounts),
  spec 75 (account failover), spec 76 (model and effort split), spec 86 (usage dashboard), spec 88 (Workbench Codex)

## Context

lana agents can run on API providers, on Claude Code, and on Antigravity. The owner also pays for ChatGPT and uses
the Codex CLI signed in with ChatGPT. ADR 0024 makes that subscription a native provider. lana calls the ChatGPT
Codex Responses endpoint with the login the CLI keeps in `CODEX_HOME/auth.json`. Everything lana does with an API
provider then works with it: the agent loop, lana tools, approvals, background passes, call records, and the
usage dashboard.

## Wire facts (T-001, codex 0.172.0 source and live calls on the owner's account, 2026-12-14)

- Responses: `POST https://chatgpt.com/backend-api/codex/responses`. The standard Responses shape works:
  `instructions`, `input`, `tools` (function tools), `tool_choice`, `parallel_tool_calls`, `reasoning`
  `{effort, summary}`, `store: false`, `stream: true`, `include: ["reasoning.encrypted_content"]`,
  `prompt_cache_key`, `max_output_tokens`, `text.verbosity`. `temperature` is rejected (400 "Unsupported
  parameter"), and so is effort `none`. When lana asks for no thinking, the adapter sends the model's lowest
  level. Codex itself sends an internal "responses-lite" shape; lana does not copy it.
- Headers: `Authorization: Bearer <access_token>`, `chatgpt-account-id: <tokens.account_id>`,
  `originator: lana`, `accept: text/event-stream`, `content-type: application/json`,
  `user-agent: lana/<version>`, and `session-id: <lana session id>` when known. The backend accepted all of them.
- Stream events: `response.created`, `response.in_progress`, `response.metadata`, `response.output_item.added`
  and `.done` (items `message`, `function_call` with `call_id`, `name`, and `arguments`, and `reasoning` with
  `encrypted_content` and `summary[]`), `response.output_text.delta` and `.done`,
  `response.function_call_arguments.delta` and `.done`, `response.reasoning_summary_text.delta`, and
  `response.completed` with `usage` (`input_tokens`, `input_tokens_details.cached_tokens`, `output_tokens`,
  `output_tokens_details.reasoning_tokens`). Errors also arrive as `response.failed` and `error`.
- Reasoning replay: a `reasoning` item is sent back with or without its `id` and both are accepted (tested).
  lana stores it as a thinking block. The block's `Signature` holds `codex_reasoning:` followed by the item JSON
  (id, summary, encrypted_content). The text is the summary.
- Errors: 401 `{"detail":"Unauthorized"}`. 400 `model_not_found` ("… not supported when using Codex with a
  ChatGPT account"). 429 `{"error":{"type":"usage_limit_reached","plan_type","resets_at","limit_window_minutes"}}`
  is the quota class, resting until `resets_at`. 429 `usage_not_included` is the auth class. `insufficient_quota`
  is the quota class.
- Limit headers: `x-codex-primary-used-percent`, `x-codex-primary-window-minutes`, `x-codex-primary-reset-at`
  (unix seconds), and the same for `secondary`, plus `x-codex-plan-type`, `x-codex-active-limit`, and
  `x-codex-credits-*`. On the owner's account (plan `plus`) the primary window is 300 min and the secondary
  10080 min.
- Usage: `GET https://chatgpt.com/backend-api/wham/usage` (same headers) returns `plan_type`,
  `rate_limit.{primary_window,secondary_window}.{used_percent,limit_window_seconds,reset_at}`, and `credits`.
- Models: `GET https://chatgpt.com/backend-api/codex/models?client_version=0.172.0` returns `models[]` with
  `slug`, `display_name`, `visibility`, `context_window`, `input_modalities`, `supported_reasoning_levels[].effort`,
  `default_reasoning_level`, and `supports_parallel_tool_calls`. `models_cache.json` has the same rows.
- Refresh: `POST https://auth.openai.com/oauth/token`, JSON body `{"client_id":"app_EMoamEEZ73f0CkXaXp7hrann",
  "grant_type":"refresh_token","refresh_token":…}`. The answer holds `id_token`, `access_token`, and optionally a
  new `refresh_token`. Refresh tokens are single-use (`refresh_token_reused`). Codex refreshes when the access
  token's `exp` is within 5 minutes, or `last_refresh` is more than 8 days old.
- Locks: Codex serializes the whole read-modify-write with an exclusive `flock` on `<home>/auth.lock`, and the
  commit with a `flock` on `auth.json.lock` (5 s try). It never holds them during the network call, and it
  compares the file before saving ("Account credentials changed during refresh"). After a 401 a running Codex
  reloads `auth.json` from disk before it refreshes, so a token lana wrote is picked up.

## Requirements

### REQ-CDX-001: Codex accounts

A Codex account is a provider of kind `codex` whose `home` is its `CODEX_HOME`. The built-in account `codex` always
exists and uses `$CODEX_HOME`, else `~/.codex`. Its optional `[providers.codex]` table holds only `label`,
`priority`, and `disabled`. Every other account has `home` = `$LANA_HOME/codex/<name>` when `home` is empty. A
leading `~` and `$LANA_HOME` are expanded. Names follow the provider name rules. Addresses are
`<account>/<model>`, for example `codex/gpt-6.2-sol`. `api_key_env`, `base_url`, and `headers` are not allowed on
this kind; config validation rejects them with the key named.

### REQ-CDX-002: Login from auth.json

On each call the adapter reads `<home>/auth.json`. Only `auth_mode` `chatgpt` (or a file with `tokens` and no
`auth_mode`) is a login. A missing file, an API-key file, or a file without `tokens.access_token` fails the call
with the auth class and the message "Codex account <name> is not signed in. Sign in on the Router page."
lana keeps no copy of the tokens. It caches the parsed file only while its size and mtime stay the same.

### REQ-CDX-003: Refresh in place

A token is due when its JWT `exp` (decoded locally, no signature check) is less than 5 minutes away, or when the
endpoint answers 401. lana refreshes as follows:

1. Take an exclusive `flock` on `<home>/auth.lock` (Codex's read-modify-write lock). Wait for it at most 10
   seconds.
2. Re-read `auth.json`. If the tokens changed since the failed attempt, use them and stop.
3. POST the refresh grant (wire facts). lana holds `auth.lock` during the call, so two lana processes never
   race.
4. Under an exclusive `flock` on `<home>/auth.json.lock`, re-read the file. If it still holds the tokens lana
   refreshed from, write the new `access_token`, `id_token`, `refresh_token` (when given), and `last_refresh`
   (RFC 3339 UTC). Keep every other key, and any unknown fields, as they are. Write a temp file in the same folder
   with mode 0600, then rename it. If the file changed, lana drops its result and uses the file.
5. Release the lock.

On `invalid_grant` lana re-reads the file once. If the tokens are still the same, the account is signed out: the
call fails with the auth class and REQ-CDX-002's message. Only one refresh per account runs at a time inside lana.
Tokens never appear in logs, errors, call records, or web answers.

### REQ-CDX-004: Requests and streaming

The adapter sends a streamed Responses request: `model`, `instructions` (lana's system prompt), `input` (lana's
messages and tool results as Responses items), `tools` (lana tools as function tools), `tool_choice: "auto"`,
`parallel_tool_calls`, `stream: true`, `store: false`, `reasoning: {effort, summary: "auto"}` when the target has
an effort, and `include: ["reasoning.encrypted_content"]`. Encrypted reasoning items of a turn are kept on the
assistant message and sent back on the next request, so reasoning continues across tool calls. Headers carry the
access token, the `chatgpt-account-id` from `tokens.account_id`, and the headers of the wire facts.
Images in user messages go as `input_image` items. The adapter maps text deltas, reasoning summary deltas,
function calls, and the final usage (input, cached input, output, reasoning tokens) to lana's stream events.

### REQ-CDX-005: Errors and failover

A usage-limit or rate-limit answer is the quota class with the reset time when the answer gives one. 401 after a
refresh is the auth class. 5xx and a stream cut before output are the retryable class. Codex accounts form a pool
like spec 75: the turn moves to the next account in the owner's order only before any output, and the limited
account rests until its reset time. The pool shows no terms warning (ADR 0024).

### REQ-CDX-006: Models and effort

`Models(account)` lists the models of the models endpoint (cached 1 hour). When the endpoint fails it uses
`<home>/models_cache.json`. Only models whose `visibility` is `list` are shown, in their order, with
each model's `supported_reasoning_levels` as its efforts and `default_reasoning_level` as the default (spec 76).
When the file is missing or unreadable, the list is the one built into lana (updated with each release). Model
labels are "ChatGPT · <slug>". An effort the model does not list is rejected by config validation and by the
picker.

### REQ-CDX-007: Limits and quota cards

Response headers of every call update the account's limits: the primary and secondary windows' used percent,
window minutes, and reset time (wire facts). The Router's Codex page and the Home usage cards
(spec 86) show both windows per account. A Refresh button calls `wham/usage` for an account that
has made no call yet. Plan and e-mail come from the `id_token` claims.

### REQ-CDX-008: Sign-in and accounts on the Router page

The Router gets a **ChatGPT (Codex)** page like Antigravity's: account rows (label → e-mail → name, plan, the two
windows, a Signed in or Sign in state), drag to order the pool, Add account, Rename, Disable, and Sign in.
Sign in runs `codex login --device-auth` with `CODEX_HOME=<home>` and shows the link and the one-time code that
Codex prints. lana watches until the process exits and `auth.json` holds a login. Cancel kills the process. The
built-in account signs in in `~/.codex`, which also signs in the owner's own `codex`. New account folders get
links to the owner's `config.toml`, `AGENTS.md`, `skills/`, and `plugins/` when those exist (MCP servers and
instructions shared, as spec 77 does for agy).

### REQ-CDX-009: Agents and the picker

The agent model picker shows a **ChatGPT** group with one row per model. When more than one account offers the
model, it shows an Account select and then the effort (spec 76, spec 77 rev 6). Codex targets may appear in agent
chains, background chains, workflow nodes, and calendar items like any API target.

## API

- `GET /v1/router/codex` returns the accounts with name, label, home, signed_in, email, plan, priority, disabled,
  and limits (no tokens, no token-derived ids except the plan).
- `POST /v1/router/codex/accounts` with `{"label"?}` creates the next `codex-N` account and its folder.
- `POST|GET|DELETE /v1/router/codex/accounts/{name}/sign-in` starts, polls (`{state, url, code, error}`), and
  cancels sign-in.
- `PUT /v1/router/codex/accounts/{name}/label` renames the account.
- `POST /v1/router/codex/accounts/{name}/usage` refreshes the account's limits.

## Acceptance

- `AC-CDX-001`: config cases: built-in without a table, a named account with empty home, rejected `api_key_env`,
  rejected unknown effort.
- `AC-CDX-002`: adapter against a fake endpoint: text, reasoning summary, two tool calls in one turn, encrypted
  reasoning sent back on the next request, usage mapped, headers present, no token in any error text.
- `AC-CDX-003`: refresh: an expired token refreshes once under the lock and the file keeps its other keys; a
  token changed by another writer while lana waits is used without a refresh; `invalid_grant` with an unchanged
  file gives the signed-out error; ten parallel calls cause one refresh.
- `AC-CDX-004`: a usage-limit answer before output moves to the next account; after output it does not.
- `AC-CDX-005`: `Models` reads a `models_cache.json` fixture and falls back to the built-in list.
- `AC-CDX-006`: the sign-in endpoint with a fake `codex` that prints a link and code and then writes
  `auth.json`.
- Live (owner's Mac): an agent on `codex/<model>` answers with lana tools; a refresh by lana while `codex` runs in
  a pane leaves both signed in; a second ChatGPT account signs in and fails over.
- `go test ./...`, `golangci-lint run`, web typecheck, tests, and eslint are green. Tests never call OpenAI and
  never read the real `~/.codex`.

## Out of scope

API-key Codex logins (use kind `openai`), round-robin across accounts, Codex's own tools (shell, apply_patch,
web search) in the native provider, and the Codex CLI as an agent runtime.

## Tasks

- **T-001 Verify the wire.** Done 2026-12-14 (wire facts above). `~/.codex/auth.json` was not changed.
- **T-002 Config and router kind.** `core/config.go`, `config/validate.go`, `router/codex.go`: kind, built-in
  account, home, pool membership, model list (REQ-CDX-001, 005, 006).
- **T-003 Auth package.** `providers/codex/auth.go`: read, cache, refresh under the lock, atomic write
  (REQ-CDX-002, 003).
- **T-004 Adapter.** `providers/codex/{adapter,wire,stream,classify,limits}.go` (REQ-CDX-004, 005, 007).
- **T-005 Web API and sign-in.** `web/codex.go`, `lana_codex_*.go` (REQ-CDX-008, API).
- **T-006 Web UI.** Router ChatGPT page, picker group, Home quota cards (REQ-CDX-007..009).
- **T-007 Live test** on a scratch daemon with its own `LANA_HOME`, the owner's built-in account, and a second
  account.
