# 0024. Use the ChatGPT subscription as a native provider that shares the Codex CLI login

- **Status**: Proposed
- **Date**: 2026-12-14
- **Deciders**: Ridho
- **Related ADRs**: [0019](0019-llm-router-as-embeddable-core.md), [0020](0020-claude-code-as-router-target-with-lana-context.md), [0022](0022-antigravity-as-router-target-through-agy-acp.md), [0023](0023-claude-code-and-antigravity-through-the-router-endpoint.md)

## Context

The owner has a ChatGPT subscription and uses the official Codex CLI (`codex`, 0.172 on 2026-12-14, signed in
with ChatGPT). The owner wants it in lana in two places: in agents and the Router like Claude Code and
Antigravity, and in Workbench panes.

Claude Code (ADR 0020) and Antigravity (ADR 0022) run as external runtimes. lana never reads their tokens and
never calls their endpoints, because their terms are strict about third-party use. On 2026-12-14 the owner
chose a different rule for OpenAI: "kalau openai lebih bebas, ga se-stick antigravity atau claude". Several
open-source harnesses (for example opencode) call the ChatGPT Codex backend directly with the ChatGPT login.
The owner chose both paths:

- agents and the Router use the subscription natively, so lana's own agent loop, tools, and streaming work
  as with any API provider, without one CLI process per session;
- Workbench panes and their chat view run the `codex` CLI.

Facts checked on the owner's Mac (codex 0.172, 2026-12-14; token values not read):

- `~/.codex/auth.json` has `auth_mode`, `OPENAI_API_KEY`, `last_refresh`, and `tokens` with `access_token`,
  `refresh_token`, `id_token`, `account_id`, `login_owner_id`, `oauth_provenance`. The folder also holds
  `auth.json.lock` and `auth.lock`.
- `CODEX_HOME` moves the whole folder (login, config, sessions), so one folder per account keeps accounts
  apart.
- `~/.codex/models_cache.json` lists the models with `slug`, `visibility`, `default_reasoning_level`, and
  `supported_reasoning_levels` (low … ultra, per model).
- Rollouts (`sessions/YYYY/MM/DD/rollout-*.jsonl`) carry `token_count` events with `rate_limits`
  (`primary` 300-minute window and `secondary` window, `used_percent`, `resets_at`).
- `codex login --device-auth` signs in without a browser on this machine; the `hooks` feature is stable.

## Decision

1. **Kind `codex` is a native provider.** A new adapter `providers/codex` sends turns to the ChatGPT Codex
   Responses endpoint with the account's ChatGPT login. It behaves like any API adapter: lana's agent loop,
   tools, approvals, streaming, background passes, and call records all apply. There is no Codex runtime and
   no `codex` process per lana session.
2. **One login, shared with the CLI.** A Codex account is a `CODEX_HOME` folder. The built-in account `codex`
   is the owner's `~/.codex`; other accounts are `$LANA_HOME/codex/<name>`. lana reads the account's
   `auth.json` on use and never keeps its own copy. Sign-in always runs the CLI's own `codex login`.
3. **lana may refresh, but only in place.** When the access token is expired or rejected, lana refreshes it
   under Codex's lock, re-reads the file first, and writes the result back atomically in Codex's format.
   Refresh tokens are single-use, so two writers that do not share the lock would sign the account out.
4. **Account facts may be read.** lana may decode the `id_token` locally (e-mail, plan), read the rate-limit
   headers of its own calls, and call Codex's usage endpoint for the Quota cards. Tokens never appear in logs,
   call records, errors, or the web API.
5. **Failover is allowed without a terms warning.** Codex accounts form a pool like spec 75, ordered by the
   owner; a usage-limit answer moves the turn to the next account before output.
6. **Workbench uses the CLI.** Panes run `codex` with the account's `CODEX_HOME`. Chat view, restore, Switch
   here, and hooks follow the Claude Code and Antigravity designs (specs 60, 71, 77, 82, 83).

## Consequences

- Positive: lana's tools and persona work natively; turns cost no extra process; one sign-in serves both lana
  and the CLI.
- Negative: lana depends on a private endpoint, headers, and the `auth.json` format, which can change with any
  Codex release. Each such change breaks the provider until lana is updated.
- Negative: a refresh race with a running `codex` would sign the account out. The lock and re-read rules exist
  for this, and live tests must cover it.
- Neutral: ADR 0022 item 4 ("lana never handles the account") stays for Antigravity and Claude Code; this ADR
  applies to Codex accounts only.
