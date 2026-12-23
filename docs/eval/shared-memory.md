# Shared project memory

[Read project notes in Knowledge and publish selected decisions to the wiki](../knowledge-wiki.md).

A project can share one local Markdown catalog between Lana agents, Claude
Code, Codex and Antigravity. Prompt hooks add short summaries automatically.
Two tools let an agent fetch details and explicitly save durable decisions.
Search runs locally without an embedding service or background daemon.

## Set up a project

Use a build of Lana with `lana memory --help` available. Run the following
from the main checkout. Replace `demo` with a unique project id and
`assistant` with the actual Lana agent name. Omit `--worktrees` to bind just
the current folder. Omit `--writers` for read-only access by all clients.

```sh
lana memory init --worktrees \
  --readers claude,codex,agy,lana:assistant \
  --writers claude,codex,agy,lana:assistant demo
lana memory import "$HOME/.claude/projects/<project>/memory"
lana memory status
lana memory search "branch development"
```

Use the actual [Claude project memory folder](https://code.claude.com/docs/en/memory)
for the optional import. Review the notes first. The importer copies the
description, aliases, expiry and body, omits Claude session metadata and the
generated `MEMORY.md` index, and reports skipped counts. It leaves the source
intact. Files must be regular top-level Markdown notes with a frontmatter
description and a lowercase filename stem using letters, digits, underscores
or hyphens. Each note can use up to 128 KiB with an 8 KiB header. The active
folder holds at most 1,000 notes including expired entries.

Re-running import skips existing and archived ids and duplicate descriptions
after case and whitespace normalization. Imports are kept in sync with their
source folders, unless Lana or another client has edited the note. Use the
shared tools for new project decisions. To avoid competing copies, turn off
native auto memory for this project only after reviewing the imported notes
and verifying the hook. Lana leaves every client's native settings and
private memories alone until you explicitly install a hook.

Use `lana memory import --keep <directory>` to import a folder and remember it
for sync. `lana memory sync` refreshes imported notes from their source
folders. The daemon also runs sync about 20 seconds after it starts and every
5 minutes. Use `lana memory init --subfolders` to set `Project.Subfolders` and
accept any folder inside a bound workspace.

## Connect the clients

Lana CLI and web root turns automatically use the catalog for named readers.
Start `lana chat --agent assistant` from a bound root. For one-shot
`lana run --agent assistant`, an agent's configured `workspace` takes
precedence over the current directory. The library API stays isolated.
The same prompt builder covers external runtimes hosted by Lana. Child and
other channel turns are excluded. Existing private memory and knowledge
tools retain their scopes. Disable `shared_memory_read` to suppress native
recall, and `shared_memory_write` to suppress the write tool.

For standalone clients, run the pair of commands for each client in use.
The first installs a prompt hook and the second registers the stdio tools.
Use a stable binary path. Keep `LANA_HOME` consistent across clients.

```sh
lana memory hooks install claude
claude mcp add --scope user lana-memory -- "$(command -v lana)" memory mcp claude

lana memory hooks install codex
codex mcp add --env LANA_HOME="${LANA_HOME:-$HOME/.lana}" lana-memory -- "$(command -v lana)" memory mcp codex

lana memory hooks install agy
agy mcp add lana-memory "$(command -v lana)" memory mcp agy
```

Restart the clients in a bound workspace. In Codex CLI open `/hooks`, select
`UserPromptSubmit` and review the exact command ending in `memory hook codex`.
Press `t` on that entry to trust it and verify that it is active. Review
again if the executable path changes. Project trust alone leaves a new
hook pending. Approve memory writes separately when prompted. The hook
installer merges entries into the
user configuration and makes a one-time backup of an existing file.
[Claude Code](https://code.claude.com/docs/en/hooks) and
[Codex](https://developers.openai.com/codex/hooks) use `UserPromptSubmit`.
[Antigravity](https://antigravity.google/docs/hooks/) uses `PreInvocation`,
skipping multi-workspace calls. To uninstall, run `lana memory hooks remove
codex` (or `claude`, `agy`) and remove the `lana-memory` server in that client.

`lana memory hooks` and `lana memory hook` work with Claude, Codex and
Antigravity. `lana memory mcp` also accepts the MCP-only clients `cmd`, `omp`,
`cursor` and `dsh`.

The MCP process uses its launch directory. Launch it at a bound root.
Unmapped clients or directories receive an empty tool list. Tool calls
recheck the binding. Restart the MCP process to refresh its tool list
after changing permissions. Tools do not accept a client name, project
or directory from the model. Reader names are routing labels for trusted
local clients. Any process with full access to your account can also read
files and run the owner CLI.

## Verify with a new session

In a bound project, create a disposable note with two different values.

```sh
echo '{"id":"tunjung","description":"Tunjung project code is SEA-123","body":"Backup code is SKY-456"}' | lana memory write
```

1. Start a fresh conversation and ask "What is the Tunjung project code?
   Do not use tools." Expect `SEA-123` from automatic recall.
2. Ask "Use shared_memory_read on tunjung and give me its backup code."
   Expect `SKY-456`. The body is available only through an explicit read.
3. Ask a writer to read the latest revision and change the project code.
   Verify with `lana memory read tunjung` and a new session in another client.
4. Repeat the first question outside the project. No project code should be
   provided by Lana. Archive the test note using the current revision.

### Live check on 2026-12-22

All four clients passed recall, full reading, writing and the unbound
workspace check using temporary profiles and random codes. Claude Code
created a second note. Codex updated its revision. Lana, Claude Code and
Antigravity all recalled the updated value in fresh sessions. The live
check used the following clients and settings.

| Client | Conditions |
| --- | --- |
| Lana CLI | `lana run` with the built-in Codex provider and `gpt-6.2-sol`. A DeepSeek attempt returned HTTP 401. |
| Claude Code 2.1.355 | Haiku 5.5 in print mode with explicit settings, strict MCP config and the two memory tools allowed. |
| Codex CLI 0.177.4 | Read-only sandbox. The isolated automation used one-off hook trust for the verified test hook. The interactive `/hooks` flow was checked separately. |
| Antigravity CLI 1.6.2 | Print mode with a session-scoped write permission. |

Noninteractive writes initially failed in both Codex and Antigravity
because neither could ask for approval. In disposable test profiles only,
Codex used `approval_mode = "approve"` under
`[mcp_servers.lana-memory.tools.shared_memory_write]` and Antigravity used
`--settings '{"permissions":{"allow":["mcp(lana-memory/shared_memory_write)"]}}'`.
Keep interactive review enabled for everyday use.

## What the agent sees

On each prompt, the catalog ranks filenames, aliases and descriptions
against up to 64 distinct terms. Rare terms score higher. A match in the
filename or aliases counts 1.5 times a word in the description. At most
three 240-character lines follow a short warning. No matches add no note
text. Native turns suppress consecutive identical blocks. For hook events
with a session id, a small bounded cache of digests suppresses the last
identical block for up to 30 minutes. It stores no prompt or note text.

The optional owner-curated file `$LANA_HOME/shared-memory/preferences.md`
adds up to 400 characters of stable preferences across all bound projects.
Keep it under 4 KiB. Selected context and tool results may reach the
receiving model and its chat history. Review shared notes before enabling
access. Credential-pattern checks are a precaution and can miss secrets
or skip benign notes.

- `shared_memory_read` accepts a `query` for summaries or an `id` for the
  full note and revision. Follow the returned `offset` in 4,000-character
  pages. Expired notes stay available by id for explicit review.
- `shared_memory_write` creates a note with an `id` and `description`. Use
  `aliases` for multilingual terms, `body` for details and `expires` to stop
  automatic recall at midnight UTC on the given date. Updates and archives
  require the current revision. Omitted fields stay unchanged. A conflicting
  edit fails so the agent can reread before retrying. Writes are serialized
  and use atomic replacement. The user controls approvals in the client.

Example CLI operations use the same storage and revision checks.

```sh
echo '{"id":"branches","description":"Start features on development","aliases":["cabang"]}' | lana memory write
lana memory read branches
echo '{"id":"branches","revision":"<current-revision>","description":"Start features on main"}' | lana memory write
echo '{"id":"branches","revision":"<latest-revision>","archive":true}' | lana memory write
```

Bindings live in `$LANA_HOME/shared-memory.json` (default `~/.lana/shared-memory.json`).
Edit the readers, writers or exact workspace paths there. Remove a binding
to revoke access without deleting notes. A project with `"id":"demo"` owns
`$LANA_HOME/shared-memory/demo/`. Its archived notes move to `.archive/`.
The optional `worktrees` setting recognizes absolute Git worktree links
registered back to the main checkout. Unlisted subdirectories and unrelated
repositories are excluded. An external folder can instead be used as a
read-only catalog by specifying an absolute `directory` and omitting `id`.

## Local evaluation

Apple M4 Pro, Go 1.26.10, CGO off. Of 116 Claude notes, 115 passed the import
filter. One matched a credential pattern. A second pass added zero notes.
The local evaluation used 40 positive and 20 negative queries in Indonesian
and English. One positive referred to the excluded note and counted as a
miss. The first 24 positive and 12 control prompts informed tuning.
The remaining 16 positive and eight control prompts yielded 13 top-three
hits and three false positives after filtering. This small test measures
retrieval, with one designated answer per positive query.

All methods used the same rendering budget. SQLite results used a temporary
copy of the imported notes without embeddings. Latencies cover ten passes.
Token estimates use four Unicode characters per token and include empty
responses. They exclude protocol wrappers, tool definitions and inference.

| Method | Top 1 | Top 3 | False positives | Mean added tokens | p50 / p95 ms |
| --- | --- | --- | --- | --- | --- |
| Existing knowledge recall | 17/40 | 25/40 | 4/20 | 88 | 1.25 / 3.71 |
| Full text BM25 | 28/40 | 32/40 | 13/20 | 122 | 0.93 / 1.91 |
| Summary catalog in memory | 32/40 | 35/40 | 3/20 | 59 | 0.22 / 0.41 |
| Summary catalog with file reads | 32/40 | 35/40 | 3/20 | 59 | 4.35 / 4.83 |

The catalog averaged 88 estimated tokens per nonempty response, peaking
at 177 without global preferences. For each adapter the benchmark launched
180 CLI processes with fresh session ids. Each produced 120 nonempty replies.

| Hook payload | p50 ms | p95 ms | Max ms |
| --- | --- | --- | --- |
| Codex | 15.34 | 15.92 | 22.31 |
| Claude Code | 15.51 | 16.62 | 17.21 |
| Antigravity | 15.44 | 16.69 | 19.38 |

The earlier read-only prototype saw one unexplained 826 ms spike. These
measurements include CLI startup. Tests used local hook payloads, stdio
MCP clients and a mock Lana model. The live check above is separate. Following
[LongMemEval](https://github.com/xiaowu0162/LongMemEval), the tests cover
negative queries, edits and removal. [VibeMemBench](https://arxiv.org/abs/2609.23570)
motivates a separate test of coding outcomes with and without memory.

## Reproduce on a local corpus

Keep test data outside the repo. Use one TSV row per prompt with the
expected filename stem (or `-` for a negative control), a tab and the
prompt. For example, the first row below targets `branches.md`.

```text
branches	bikin cabang baru
-	hitung luas segitiga
```

```sh
export LANA_EVAL_NOTES=/absolute/path/to/imported/notes
export LANA_EVAL_QUERIES=/absolute/path/to/labels.tsv
export LANA_BENCH_BINARY="$(mktemp -d)/lana"
nix develop -c go build -o "$LANA_BENCH_BINARY" ./cmd/lana
nix develop -c go test ./internal/sharedmemory -run '^TestRecallEval$' -v -count=1
nix develop -c go test ./cmd/lana -run '^$' -bench '^BenchmarkMemoryHook$' -benchtime=180x
```
