# Spec 86: Usage dashboard on Home

- **Status**: Approved (owner 2026-12-09: "buat dashboard seperti ini usage. jadi ga cuman hanya dari agent tapi dari workbench juga", "replace home aja", design approved with "oke lanjut build")
- **Revision**: 3 (owner 2026-12-10: "usage qouta cmdcode di router yg di pakai di env stric kok ga ke baca, ga ada di home dashboard"; "filternya bisa range date dong. jadi ketika di click picker ada pilihan pas 24 jam 7days 30 day 90 days"); r2 (owner 2026-12-09: "check usage dsh coder juga bisa ga? commandcode dan deepseek harness", "oke tambahin, harga deepseek juga")
- **Branch**: feature/usage-dashboard
- **Design**: design/lana-design-system.figcraft, page "Home · Usage" (1 Cost, 2 Tokens · by project, 3 Limits, 4 Environment menu, 5 Phone)
- **Related**: spec 37 (router, call records, limits), spec 39 (Claude Code runtime, usage probe), spec 60 (Workbench agent session lookup), spec 74 (Antigravity), spec 77 (Workbench accounts)

## Context

Home shows token charts of Lana agents only (API-DSH-001). Most spend on this Mac happens in coding agents the
owner runs in Workbench panes or in a plain terminal: Claude Code, OMP and Antigravity (agy). Each keeps a local
history with token counts. The owner wants one dashboard of all of it, on Home.

Decisions (owner interview 2026-12-09):

- Scope: everything on this Mac, not only Workbench panes.
- Money: an API price estimate ("API estimate"), next to tokens and limits. Subscription plans do not pay it.
- Placement: the dashboard replaces Home's charts. A one-line "N running · N waiting for you" from the old Home stays.

## Terms

- **Source**: the tool that spent the tokens: `claude` (Claude Code), `lana` (Lana agents through the router's API
  providers), `omp`, `agy` (Antigravity), `cmd` (Command Code), `dsh` (DeepSeek Harness).
- **Environment**: where it ran: `workbench` (a Workbench pane), `lana` (a Lana agent turn, including Lana's Claude
  Code and Antigravity runtimes), `terminal` (anything else).
- **Record**: the usage of one model call: time, source, environment, session id, project, model, speed, token
  counts, cost.

## Requirements

### Collection

- **REQ-USG-001** Claude Code. Lana reads every `*.jsonl` under `~/.claude/projects/` (one folder deep, plus
  `subagents/` folders below a session folder). A line counts when `type` is `assistant` and `message.usage` is
  present and `message.model` is not `<synthetic>`. Claude Code writes one line per content block with the same
  usage, so a call counts once per `message.id` (with `requestId` when present) within a file. Fields: `timestamp`,
  `sessionId`, `cwd`, `message.model`, `message.usage.input_tokens`, `cache_read_input_tokens`,
  `cache_creation.ephemeral_5m_input_tokens`, `cache_creation.ephemeral_1h_input_tokens` (when `cache_creation` is
  missing, all of `cache_creation_input_tokens` is 5 m), `output_tokens`, `speed` (`fast` or standard).
- **REQ-USG-002** OMP. Lana reads every `*.jsonl` under `~/.omp/agent/sessions/`. The `session` line gives the
  session `id` and `cwd`. A `message` line whose `message.role` is `assistant` and whose `message.usage.totalTokens`
  is above 0 counts. Fields: `message.model` (prefixed `provider/` when `message.provider` is set),
  `usage.input`, `usage.cacheRead`, `usage.cacheWrite`, `usage.output`, `usage.cost.total` (the cost; OMP prices it
  itself), `timestamp` of the line.
- **REQ-USG-003** Antigravity. Lana reads every `*.db` in `~/.gemini/antigravity-cli/conversations/`,
  `~/.gemini/antigravity-acp/conversations/`, `~/.gemini/antigravity/conversations/`, and the same folders under
  each Lana Antigravity account home `~/.lana/antigravity/<account>/.gemini/`. A database is opened read only
  with `immutable=1` (a closed conversation has no `-wal`/`-shm` files). A file without a `gen_metadata` table is
  skipped. Each `gen_metadata.data` row is a protobuf message (field numbers from CodexBar's
  AntigravityProtoReader, verified on this Mac): root field 1 = chat; chat field 4 = usage {2 new input,
  5 cache read, 9 reasoning, 10 output; field 1 is a model enum id, never tokens}; chat field 19 = model name; root
  field 2 = packed varints of the step indexes the call belongs to. The call time is the timestamp of its first
  step: `steps.metadata` field 1 = {1 seconds, 2 nanos}. A row with no step time uses the file's modification time.
  The session id is the file name without `.db`. The project is empty.
- **REQ-USG-004** Lana agents. Lana reads the router's call records (API-RTR-012) with outcome `ok`. Records of a
  runtime account (provider kind Claude Code or Antigravity, and the legacy provider `claude-agent`) are skipped:
  their router cost is 0 and their tokens are counted from the runtime's own history (REQ-USG-001, 003). Cost is
  the record's `cost_usd`; a record without a price counts its tokens and marks the cost partial. The project is
  the agent name. Router records are kept 30 days (REQ-RTR-009), so older Lana agent usage is what the index
  (REQ-USG-007) kept from earlier scans.
- **REQ-USG-005** Environment. A Claude Code or Antigravity session whose id is a Lana runtime session id (the
  `claude_session_id` of a `system/message` event with subtype `runtime`) is `lana`; an Antigravity database under
  `~/.lana/antigravity/` is `lana` too. A session id the Workbench recorded (REQ-USG-006) is `workbench`. Every
  other session is `terminal`. Router records are `lana`. The environment is resolved when the dashboard is read,
  so a session recorded later moves.
- **REQ-USG-006** The Workbench core appends one line `{"agent":"claude","id":"…","at":<unix ms>}` to
  `<lana home>/workbench/agent-sessions.jsonl` each time a pane's agent session id is found or changes (spec 60
  lookup; claude, omp and agy). Failures to write are logged and ignored.

- **REQ-USG-012** (r2) Command Code. Lana reads `~/.commandcode/projects/*/<uuid>.jsonl` (sidecars such as
  `*.checkpoints.jsonl` are skipped). The `session` line gives `id` and `cwd`; a `message` line with a top-level
  `usage` counts once per line `id`. Command Code's `inputTokens` includes the cache reads, so input =
  `inputTokens - cacheReadTokens`. Cost is `usage.costUsd` (verified against every call: DeepSeek Flash at
  $0.15 / $0.003 / $0.60 per MTok); without it the price table applies.
- **REQ-USG-013** (r2) DeepSeek Harness. Lana reads `~/.dsh/sessions/*/session-*/session.v4.jsonl.zstd`
  (zstd JSONL, rewritten whole, so a changed file is read again). The `session` line gives `id` (without `session-`)
  and `cwd`; each `assistant/message` line counts with `time`, `data.usage` (input excludes cache reads) and
  `data.message.source.model`. dsh keeps no cost; the price table applies.
- **REQ-USG-014** (r3) Router proxy. A router call with source `proxy` comes from a client outside Lana that uses a
  proxy key (spec 37), such as a tool in another environment. No local history Lana reads has these calls (r2
  assumed dsh and Command Code; the records showed 4,562 calls of key `pentes` that no history has), so they count
  from the router as source `proxy` ("Router proxy"), environment `terminal`, project = the key's name (the key id
  when the key is gone). A dsh or Command Code session pointed at the proxy is then counted twice; that is accepted.
- **REQ-USG-015** (r3) Router call price. A router record without `cost_usd` is priced from the table
  (REQ-USG-009) instead of marked partial. A call to a provider of kind `commandcode` keeps the model id
  `commandcode/<model>` and prices at Command Code's rates (DeepSeek Flash $0.15 / $0.003 / $0.60 per MTok, as
  REQ-USG-012 verified), not DeepSeek's own. Its cost splits by token type like a table-priced row.
- **REQ-USG-016** (r3) The index format version goes up to 2. An index of version 1 keeps its history-file rows and
  drops its router rows and cursor, so the router records fold again under REQ-USG-014/015.
- **REQ-USG-017** (r3) Date range. Besides the four presets the dashboard takes a custom range: a first and a last
  day (local dates of the daemon, both included). One day shows 24 hourly buckets; more days show one bucket per
  day. The range may not end before it starts and may span at most 400 days (REQ-USG-007 retention).

### Index

- **REQ-USG-007** Lana keeps the folded usage in `<lana home>/usage/index.json`: per history file its path, size,
  modification time, read offset (JSONL) and its rows; a row sums the records of one hour, session, project, model
  and speed. A JSONL file that only grew is read from its offset; a file that shrank or changed otherwise is read
  again from the start and its rows replaced; a missing file keeps its rows (history the tool deleted still
  happened). Rows older than 400 days are dropped.
- **REQ-USG-008** A scan runs in the background when the daemon starts and again when the dashboard is read and the
  last scan finished more than 60 s ago. Only one scan runs at a time. The first scan of 3+ GB must not block
  requests: the endpoint answers with what the index has and `scan` progress.
- **REQ-USG-009** Prices (USD per million tokens) are built in, keyed by model id prefix; the longest prefix wins and
  a model id with a date suffix matches its base id. A Claude price has input, output, cache read, cache write
  5 m and cache write 1 h. Fast mode doubles every rate (Opus 5.5, Opus 5, Fable 5.2). A model with no price counts
  its tokens and adds nothing to cost; the dashboard marks the cost partial and lists unpriced tokens. Table
  (input / output / cache read; writes are 1.25x and 2x input unless given):
  `claude-fable-5-2` 8 / 40 / 0.20 (writes 10, 16); `claude-mythos-5-2` same; `claude-fable-5-1`,
  `claude-mythos-5-1` 10 / 50 / 0.25; `claude-fable-5` 10 / 50 / 1.00; `claude-opus-5-5` 4 / 20 / 0.20;
  `claude-opus-5` 5 / 25 / 0.50; `claude-opus-4-8`, `-4-7`, `-4-6`, `-4-5` 5 / 25 / 0.50; `claude-opus-4-1`,
  `claude-opus-4` 15 / 75 / 1.50; `claude-sonnet-5-5` 2 / 10 / 0.10; `claude-sonnet-5` 2 / 10 / 0.20;
  `claude-sonnet-4` (4, 4-5, 4-6) 3 / 15 / 0.30; `claude-haiku-5-5` 0.10 / 0.50 / 0.01; `claude-haiku-4-5`
  1 / 5 / 0.10; `claude-3-5-haiku` 0.80 / 4 / 0.08. (r2) `deepseek-flash`, `deepseek-v4-flash`, `deepseek-v4.1-flash`
  0.30 / 1.20 / 0.006, cache writes 0.30 (DeepSeek's peak rates; off-peak is half). A model id with a provider
  path (`deepseek/deepseek-v4-flash`) also matches its last path segment. OMP rows use OMP's own cost. Gemini models of Antigravity have
  no built-in price in revision 1.

### Endpoint

- **API-USG-001** `GET /v1/usage?range=24h|7d|30d|90d|custom[&from=YYYY-MM-DD&to=YYYY-MM-DD]&env=all|workbench|lana|terminal&source=all|claude|lana|omp|agy|cmd|dsh|proxy`
  (defaults 30d, all, all; anything else is `400 invalid_request`). `range=custom` (r3, REQ-USG-017) needs `from`
  and `to`; a missing or malformed date, `to` before `from`, or a span over 400 days is `400 invalid_request`. With
  a preset, `from` and `to` are ignored. The body's `range` is `custom` and `from`/`to` are the window in unix ms. Through `Handle`, so the host, origin, cookie
  and CSRF checks apply. Body:

  ```json
  {
    "range": "30d", "env": "all", "source": "all",
    "from": 0, "to": 0, "bucket_ms": 86400000,
    "scan": {"running": false, "files_done": 0, "files_total": 0, "finished_at": 0},
    "now": {"sessions_running": 0, "sessions_waiting_input": 0},
    "totals": {"cost_usd": 0, "cost_partial": false, "unpriced_tokens": 0, "sessions": 0,
               "tokens": 0, "input_tokens": 0, "cache_read_tokens": 0, "cache_write_tokens": 0,
               "output_tokens": 0, "reasoning_tokens": 0, "cache_savings_usd": 0, "fast_cost_usd": 0},
    "cost_by_type": {"input": 0, "cache_read": 0, "cache_write": 0, "output": 0, "other": 0},
    "sources": [{"source": "claude", "sessions": 0, "cost_usd": 0, "tokens": 0, "cached_tokens": 0, "first_at": 0}],
    "environments": [{"env": "workbench", "sessions": 0, "cost_usd": 0, "tokens": 0}],
    "series": [{"start": 0, "sources": {"claude": {"cost_usd": 0, "tokens": 0}}}],
    "by_model": [{"model": "claude-opus-5-5", "source": "claude", "cost_usd": 0, "tokens": 0, "sessions": 0}],
    "by_project": [{"project": "lana-harness", "source": "claude", "cost_usd": 0, "tokens": 0, "sessions": 0}],
    "by_day": [{"start": 0, "cost_usd": 0, "tokens": 0, "sessions": 0}]
  }
  ```

  `tokens` = input + cache read + cache write + output (+ reasoning where it is counted apart). Buckets: 1 h for
  24h, 1 day (local time) otherwise; the series has every bucket, empty ones included. `sources` and
  `environments` list every value with at least one record in range, largest cost first, then tokens. `by_model`,
  `by_project` at most 50 rows each. A source row's `first_at` is its oldest record in the index. `cache_savings_usd`
  is what cache reads would have cost at the input price minus what they cost. `sessions` counts distinct
  (source, session id). `now` comes from the same place as the old Home's "Right now".

### Page

- **REQ-USG-010** Home is the usage dashboard of the design: breadcrumb with environment and source menus, range
  (r3: a date picker button; its panel lists Past 24 hours, 7 days, 30 days, 90 days and a month calendar where two
  clicks choose a custom first and last day, REQ-USG-017), mode (Cost, Tokens, Limits), refresh. Cost and Tokens show the total, the
  running/waiting line, one row per source, the stacked daily chart per source, totals, by type and by environment
  bars, and the breakdown table (Model, Project, Day). Limits shows one card per Router limit snapshot (API-RTR-013)
  with its plan windows, credit or balance, reusing the Router page's limit pieces. Phone stacks the same blocks.
- **REQ-USG-011** While the first scan runs, the page says "Reading usage history… N of M files" and refreshes every
  3 s until it ends. A partial cost says "+ N unpriced tokens".
