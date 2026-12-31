# lana

lana is a personal AI agent harness. It runs agents with tools (files, shell, web, memory,
skills, MCP, subagents), keeps every session in SQLite, and talks to you through a terminal
chat, Telegram, and a web dashboard. It also keeps long-term knowledge: a searchable history of
your conversations and an Obsidian-compatible wiki that grows from what you share.

Current version: see [`VERSION`](VERSION) and [`CHANGELOG.md`](CHANGELOG.md). Releases are in
beta (`0.x.y-beta.N`): config keys, events, and tools may still change between betas.

## Requirements

- macOS (Apple silicon or Intel) or Linux.
- An API key for an OpenAI-compatible provider: DeepSeek, OpenAI, or OpenRouter.
- For the prebuilt binary: `curl` or the `gh` CLI, and GitHub access to the repository.
- To build from source, one of:
  - [Nix](https://nixos.org/download) with flakes. The dev shell in `flake.nix` provides Go,
    Node.js 22, SQLite, and make. This is the supported path.
  - Go 1.25 or newer, and make. Node.js 22 is needed only to rebuild the web dashboard; the
    built dashboard is already in `web/dist`.

No C compiler is needed: lana builds with `CGO_ENABLED=0`.

## Install

### Option A: prebuilt binary (recommended)

The repository is public, so no GitHub login is needed:

```sh
curl -fsSL https://raw.githubusercontent.com/ridhomujizat/lana-harness/main/install.sh | bash
```

The script picks the binary for your OS and CPU (macOS arm64/amd64, Linux amd64/arm64) from the
newest GitHub Release (betas included), checks it against `SHA256SUMS`, and installs it to
`~/.local/bin/lana`. Options:

```sh
LANA_VERSION=v0.1.0-beta.1 bash install.sh      # a specific version
LANA_INSTALL_DIR=/usr/local/bin bash install.sh # another folder
LANA_FROM_DIR=dist bash install.sh              # binaries from a local `make release checksums`
```

Run the same command again to upgrade, or use the update card in the dashboard (see
[Upgrade](#upgrade)). `main` is the stable branch: every push to `main` whose `VERSION` has no
release yet publishes one through `.github/workflows/release.yml`.

### Option B: build from source

1. Get the source:

   ```sh
   git clone https://github.com/ridhomujizat/lana-harness.git
   cd lana-harness
   git checkout main             # stable; development has the work in progress
   ```

2. Build and install. With Nix:

   ```sh
   nix develop -c make install
   ```

   Without Nix (Go 1.25+ on your PATH):

   ```sh
   CGO_ENABLED=0 make install
   ```

`make install` builds `./lana` with the version, commit, and build date, then copies it to
`~/.local/bin/lana`. Use `make install PREFIX=/usr/local` to install somewhere else.
`make build` alone writes `./lana` in the repo without installing it. `make release checksums`
builds the release binaries and `SHA256SUMS` into `dist/`.

### Put lana on your PATH

```sh
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc   # then open a new terminal
lana --version
# lana 0.1.0-beta.1 (61af960, 2026-11-01T17:36:08Z)
```

### 3. Create the config

```sh
lana init --provider deepseek     # or openai, openrouter, anthropic, claude-code
lana init --provider claude-code --fallback deepseek/deepseek-flash   # Claude plan first, DeepSeek when it fails
```

Every preset writes the router form: the agent's `model = "<provider>/<model>"`. `--provider claude-code` uses your
own Claude Code login (`claude-code/sonnet`, no API key; sign in once with `claude auth login`). `--fallback` adds a
second model and saves the pair as the combo `default`.

Prefer a browser? Start `lana daemon` and open the dashboard: the setup wizard connects Claude Code and any number of
API keys (each tested as you paste it), then picks the main model, an optional fallback, and the background model.

In the dashboard, name your first agent and optionally describe its job. Use **Agents → Hire an agent**
to add more. Under **Advanced settings → Working style**, select **View instructions** to read
a built-in style, **Customize** to edit a copy, or **Custom** to write your own. Creating an
agent opens its chat. You can change the style later under **Instructions & memory**.
For existing files, choose their **Working folder** on the
computer running Lana. Otherwise Lana gives each additional agent its own folder.

To reuse an agent’s setup, open **General → ⋯ → Duplicate agent**. The suggested copy
includes its working style, job, model, tools, permissions and skills. It gets a separate
working folder unless you choose to share files. You can also copy saved memories and a
custom avatar. The two agents learn independently. Chat history and schedules stay with
the original agent.

Each agent starts with its own memory. Give feedback in chat, for example
“For future weekly reports, lead with the risks.” Review or change what it learned in **Instructions & memory**.
Personal details and preferences that apply to every agent appear under **Shared across all agents**.
**General → Remember automatically** controls the background check after each turn. Agents with
`memory_write` can still save notes during a conversation.

This creates `~/.lana` (override with `LANA_HOME`):

| File | Purpose |
|---|---|
| `config.toml` | providers, agents, routes, channels, web, knowledge |
| `secrets.env` | API keys and tokens, mode `0600` |
| `agents/<name>/` | each agent's persona and memory |
| `lana.db` | the session database (created on first run) |

`lana init` asks for the API key and saves it to `secrets.env`. You can instead export it in your
shell, for example `export DEEPSEEK_API_KEY=...` in `~/.zshrc`. A shell variable wins over
`secrets.env`.

Check the result:

```sh
lana config check
```

### 4. Try it

```sh
lana chat                      # terminal chat (TUI)
lana run "summarize README.md" # one prompt, then exit
```

## Run the daemon

The daemon serves Telegram and the web dashboard, and runs background work such as knowledge
upkeep. Turn on at least one channel in `~/.lana/config.toml`:

```toml
[web]
enabled = true
addr = "127.0.0.1:18300"
```

Then start it:

```sh
lana daemon
```

On the first start the log prints a sign-in link, `http://127.0.0.1:18300/#/welcome?code=...`.
Open it to set the dashboard password. If you lose access, run `lana web reset-login`.

Telegram is connected from the dashboard (Channels page): it walks you through the bot token and
your chat id. Set `LANA_LOG=debug` for more detailed logs.

To keep the daemon running after you close the terminal, start it from a terminal multiplexer
(`tmux`) or a launchd/systemd service that runs `lana daemon`.

## macOS menu bar

On a Mac, a small menu bar app shows the lana mark next to the clock. Click it to see whether lana
runs, how much CPU and memory it uses on this Mac, and to open Chat, Workflows, Calendar, the
dashboard, or the Router in your browser. It can also start and stop the daemon.

Build it with Xcode or the Command Line Tools (Swift 5.9 or newer, macOS 13 or newer). It works
inside and outside `nix develop`: the target clears the Nix SDK variables for Swift.

```sh
make macos-app          # builds dist/Lana.app (ad-hoc signed)
open dist/Lana.app      # or drag it to /Applications first
make macos-app-test     # Swift unit tests
```

The app reads `~/.lana` (or `LANA_HOME` when you start it with one, e.g.
`LANA_HOME=~/lana-test open -n dist/Lana.app`). In **Settings…** you can set `LANA_HOME`, the
`lana` binary (by default `lana` on your login shell PATH, then `~/.local/bin`, `~/go/bin`,
`/opt/homebrew/bin`, `/usr/local/bin`), and **Open lana Menu at login**. Launch at login remembers
where the app is, so move `Lana.app` to its final place before you turn it on.

What the menu shows:

- **Running · v0.1.0 · up 2h 05m** — the version of the binary the daemon runs and how long it has
  run. The app reads `daemon.lock` and `daemon.secret` in `LANA_HOME`; it needs no password.
- **CPU** — CPU use of the daemon and every process it started (Claude Code, MCP servers, tool
  commands) over the last 2 seconds. 100% is one full core, as in Activity Monitor.
- **RAM** — resident memory of the same processes (the RSS `ps` shows) and its share of this Mac's
  memory. The line under it counts the child processes, e.g. "lana daemon + 1 Claude Code process".
  The numbers refresh every 2 seconds only while the menu is open; the small graphs show the last
  minute.
- **Chat, Workflows, Calendar, Open Dashboard, Router** open that page at the `[web] addr`. If the
  browser is not signed in, the dashboard asks for your password.
- **Sign In with One-Time Link…** opens a one-time link, like `lana web reset-login`: it lets you set
  a new password. Hold ⌥ while you click a page to get a link that opens that page afterwards.
- **Start lana** runs `lana daemon` in the background with your login shell PATH and writes its
  output to `~/.lana/menubar-daemon.log`. **Stop lana…** asks first, then stops the daemon the way
  Ctrl-C does.

### Notifications

The menu bar app also shows macOS notifications while lana runs. On its first launch macOS asks
whether lana may send notifications; if you said no, **Settings…** shows it with a button that opens
System Settings → Notifications.

- **Replies** — "coder · Fix the login bug" with the start of the answer (markdown removed, code
  blocks shown as `[code]`). No notification while that chat is open in a dashboard tab, and none for
  Telegram chats (Telegram already shows them).
- **Approvals** — "Approval needed · coder" with the tool and its argument, e.g. `bash: npm test`.
  **Allow once** and **Reject** answer it right from the banner; it disappears when you answer in
  the dashboard instead. Workflow approval steps show the same buttons.
- **Questions** — "Question from coder" with the question; click to answer in the dashboard.
- **Workflows** — "Workflow started" (silent), "Workflow done · Daily digest · 1m 05s" with the run
  summary, and "Workflow failed" with the error. A click opens the run.

**Settings…** has a toggle for each kind and **Show message preview** (off shows "New message"
instead of the text). The app reads the events from the daemon's local endpoint with the
`daemon.secret` value, so it needs no password; the daemon itself never shows a notification.

For debugging, `LanaMenu --watch-events` prints the events as they arrive,
`LanaMenu --simulate-event '<event JSON>'` posts one notification without the daemon, and
`--dump-status` includes the notification permission and the event connection.

`dist/Lana.app/Contents/MacOS/LanaMenu --dump-status` prints the same status and usage as JSON.

### Lana window and the bundled daemon

`Lana.app` also opens the dashboard in its own window: **Open lana** in the menu bar (⌘O), opening
Lana.app from Finder or Spotlight, or clicking a notification. While the window is open lana has a
Dock icon and a menu bar with Edit, View (⌘R reload, zoom), and Go (⌘1–⌘5 for Chat, Workflows,
Calendar, Dashboard, Router). The window signs itself in through the daemon, so you never type the
password there and your browsers stay signed in. Links to other sites open in your browser. In
**Settings…** you can send pages back to the browser.

`make app` (same as `make macos-app`) puts the lana daemon binary inside the bundle, at
`Lana.app/Contents/MacOS/lana`. To switch an existing install to it:

```sh
nix develop -c make app            # or: make app LANA_BIN=/path/to/the/lana/you/run
apps/macos/install-app.sh          # dry run: prints each step
apps/macos/install-app.sh --yes    # copies to /Applications, links ~/.local/bin/lana, updates launchd
```

The script never restarts the daemon; it prints how. Details and the undo steps are in
[spec #52](docs/specs/52-desktop-app/requirements.md).

## Router

Every model call goes through the router: chat turns, compaction, memory, knowledge, and the proxy
below. A provider is a `kind` plus a key. Five kinds exist: `openai`, `anthropic`, `deepseek`,
`openrouter` (each knows its URL), and `openai_compat` for any other OpenAI-compatible server
(needs `base_url`).

```toml
[providers.ds]
kind = "deepseek"
api_key_env = "DEEPSEEK_API_KEY"

[providers.claude]
kind = "anthropic"
api_key_env = "ANTHROPIC_API_KEY"

[combos.fast]
description = "Claude first, DeepSeek when it fails"
models = ["claude/claude-sonnet-5-5", "ds/deepseek-flash"]

[agents.lana]
model = "fast"                  # a combo, or one model: "ds/deepseek-flash"
```

How a call is served:

- The router tries the combo's models in order. A rate limit, server error, or network error is
  retried with backoff first; a bad key, a missing key, or an unknown model moves on at once.
- A request error (bad input, context too long) stops the call; no other model is tried.
- A model that ends with a rate limit or a bad key is skipped for 5 minutes
  (`[router] cooldown = "5m"`, `"0s"` turns it off).
- Changes to providers, combos, `[router]`, and keys in `secrets.env` apply without a restart.

The dashboard's **Router** page shows tokens and cost over time, every call with the model that
answered, the limits and balances each provider reports, and lets you edit providers, combos, and
models.

### Use the router from other apps

With the web server on, the daemon serves an OpenAI-compatible API at
`http://127.0.0.1:18300/router/v1`. Turn it on with `[router] proxy = true` or on the Router page
(Proxy tab), and create a proxy key there. `model` takes a combo or a `provider/model` address,
so other apps get the same fallback:

```sh
curl http://127.0.0.1:18300/router/v1/chat/completions \
  -H "Authorization: Bearer $LANA_PROXY_KEY" -H "Content-Type: application/json" \
  -d '{"model": "fast", "stream": true, "messages": [{"role": "user", "content": "hi"}]}'
```

The `X-Lana-Served-By` response header names the model that answered.

### Use the router from another Go service

The `router` package works without the daemon (see [examples/router](examples/router/main.go)):

```go
import (
	"github.com/ridhomujizat/lana-harness/core"
	_ "github.com/ridhomujizat/lana-harness/providers/openai" // openai, deepseek, openrouter, openai_compat
	"github.com/ridhomujizat/lana-harness/router"
)

type envSecrets struct{}

func (envSecrets) Lookup(name string) (core.Secret, bool) {
	value := os.Getenv(name)
	return core.NewSecret(value), value != ""
}

r, err := router.New(router.Config{
	Providers: map[string]core.ProviderConfig{"ds": {Kind: "deepseek", APIKeyEnv: "DEEPSEEK_API_KEY"}},
	Combos:    map[string]router.Combo{"fast": {Models: []string{"ds/deepseek-flash"}}},
}, router.WithSecrets(envSecrets{}))
// handle err; defer r.Close()
stream, err := r.Stream(ctx, "fast", req, router.CallMeta{Source: "my-service"})
for event, err := range stream { /* core.ChatTextDelta, core.ChatUsage, ... */ }
```

`router.WithRecorder` receives one record per attempt, with tokens and cost.

## Share MCP tools with another agent harness

Register Lana as one stdio MCP server in the other harness. For a client that uses
`mcpServers`, add this entry to its configuration (use an absolute path if
`lana` is outside the client's PATH).

```json
{
  "mcpServers": {
    "lana": { "command": "lana", "args": ["mcp", "proxy"] }
  }
}
```

The client starts Lana directly. No running daemon is required. By default the
client can call tools from **every server** in `lana mcp list`, including ones
that no Lana agent uses. To share only selected servers, pass their names.
For example, a TOML client with a server table can use

```toml
[mcp_servers.lana]
command = "lana"
args = ["mcp", "proxy", "docs", "github"]
```

Lana reads the same `LANA_HOME`, stdio commands, environment variables and HTTP
headers as `lana mcp tools <server>`. Make sure the harness supplies any environment
variables referenced by that config. The harness controls tool approvals. Lana
agent permissions do not apply, so choose servers you trust the harness to use.

The proxy exposes tools as `mcp__<server>__<tool>` and skips unavailable servers
and ambiguous tool names with a warning on stderr. Restart the client's MCP
connection after changing the config or bringing a server back online.

## Claude Agent

A Claude Agent runs your own [Claude Code](https://code.claude.com/docs) as the
agent's engine, so lana can use your Claude subscription. Install `claude`, run it once, and log in
with `/login`. lana starts `claude` as a child process and never reads, copies, or stores Claude
credentials.

```toml
[agents.claude]
runtime = "claude-code"
model = "sonnet"                # passed to claude --model; empty uses Claude Code's default
workspace = "~/code/my-project"
permission = "ask"
# allow_scheduled = true        # let calendar items and workflows run it (off by default)
```

Create one from the dashboard (Agents → Create agent → Claude Agent) or in `config.toml`, then chat
with it like any agent.

- Claude Code's tool calls go through lana's approvals: `permission`, `rules.deny`, and the
  approval cards in web chat and Telegram apply.
- Claude Code brings its own tools; lana's tools, memory, and knowledge are not used inside it.
  At most two `claude` processes run at once.
- The Router page shows a Claude Agent card: install and login state, version, and the 5-hour and
  weekly plan windows Claude Code reports. Turns are recorded with tokens and cost like other calls.

See [ADR 0018](docs/adr/0018-claude-code-as-external-agent-runtime.md) for the design.

## Coding agents in the Workbench

A Lana agent can start and steer coding agents (Claude Code, Codex, Antigravity, Command Code, OMP
and dsh) in the Workbench, keep several at work from one chat, and report back.

Open an agent's settings and choose the **Workbench** tab:

- **Run coding agents** turns the feature on for this agent (off by default). An agent that is off
  does not get the `workbench_agent` tool.
- **Coding agents** lists the six tools. For each one you allow, pick its account, model and
  permission mode. Command Code and dsh have no account to choose; dsh always asks and uses a simple
  terminal view made by Lana. Command Code and OMP can send images only from the terminal; dsh cannot
  send images.
- **Folders** are the folders the coding agents may work in. Each coding agent gets its own git
  worktree, so two agents never edit the same files. Starting work in the original folder needs clear
  words in your newest message (for example “work in the original folder”, “langsung di folder asli”,
  “tanpa worktree” or “no worktree”); ordinary phrases such as “in this repo”, “here” or “in place”
  still get a worktree, and unclear wording falls back to one. Two active agents may not share a
  folder, a folder inside the other, or the same git checkout.
- **Most at once** is the limit across all chats of this agent (1–10, default 3).
- **When a coding agent asks something**: *Light requests only* lets the Lana agent answer light
  requests (reading, edits in its worktree, tests and builds) and sends heavy ones (deleting data,
  push or publish, anything outside the folder, credentials, money, scope or product choices) to you
  as a card. *Full auto* lets it answer inside the allowed folders; anything outside still comes to
  you. Say clearly in your newest message that you want full auto (for example “use full auto”,
  “pakai full auto”, “full auto aja” or “run it in full auto”); questions, negations such as
  “do not use full auto”, conditions, quoted text and code blocks do not count, and a later “jangan
  full auto” wins over an earlier yes. When unsure Lana asks you or goes on without Full auto.

In a chat, ask the Lana agent to run a coding agent. A list appears above the message box with each
agent's name, tool, branch or folder, what it is doing and its state. Open one to see its Chat or
Terminal; both show the same running process and switching does not restart it. The panel has the
message box, Stop (also for a Done agent), Resume, Open in Workbench and the answers log showing who
answered what. Heavy requests also appear as a card in the chat. The list, the Chat/Terminal switch
and the answers survive a reload and a daemon restart. A finished agent goes back to Working only on
a new turn, so opening its terminal or a repaint does not wake the chat again; if another agent is
already working in its folder, it stays Working and shows you the overlap. Text the Lana agent types
is cleaned of control characters and may not start a shell or slash command; text you type keeps
working as before.

The settings in `config.toml` look like this:

```toml
[agents.coder.workbench]
enabled = true
max_agents = 3
answers = "light"            # "light" or "full_auto"
folders = ["~/coding/project/apikit"]

[[agents.coder.workbench.agents]]
id = "claude-code"
account = ""                 # "" = the default; a profile name for omp; "" only for command-code and dsh
model = "opus"               # "" = the tool's default
permission = "accept-edits"
```

Lana agents control only the Workbench sessions they started themselves; they never read, message or
stop your other Workbench terminals.

## Turn on memory and knowledge

### Shared project memory

Lana, Claude Code, Codex and Antigravity can share local Markdown notes.
Run this at the main Git checkout with the name of your Lana agent.

```sh
lana memory init --worktrees --readers lana:assistant,claude,codex,agy --writers lana:assistant,claude,codex,agy demo
lana memory import "$HOME/.claude/projects/<project>/memory"
lana memory status
```

The import is optional and keeps Claude's original files intact. Lana adds up
to three relevant summaries to a prompt. Standalone clients use hooks for
recall and MCP for full reads and edits. See the [setup instructions and
benchmarks](docs/eval/shared-memory.md) for client registration and access controls.

### Private memory and the knowledge vault

Agents get only the tools listed in their `tools` array. Add these to each agent that should
remember and learn:

```toml
[agents.lana]
tools = [
  "read_file", "write_file", "edit_file", "glob", "grep", "bash", "web_fetch",
  "memory_read", "memory_write",
  "session_search",
  "knowledge_search", "knowledge_read", "knowledge_write", "knowledge_ingest",
]

[knowledge]
agent = "lana"              # model used for inbox, journal promotion, and lint
# path = "~/Documents/Knowledge"   # default: ~/.lana/knowledge
# consolidate_at = "03:00"         # nightly run; "" turns it off
# embedding_provider = "openai"    # optional hybrid search
# embedding_model = "text-embedding-3-small"
```

The vault in `~/.lana/knowledge` is a plain folder of markdown. Open it in Obsidian with "Open
folder as vault". Add knowledge by:

- asking an agent to save something (`knowledge_write`, `knowledge_ingest`),
- dropping `.md`, `.txt`, `.pdf`, or `.html` files into `~/.lana/knowledge/inbox/`,
- `/save` in Telegram (reply to a message or document, or `/save <text or URL>`),
- the Upload button on the dashboard's Knowledge page.

See [spec 30](docs/specs/30-knowledge/requirements.md) and
[spec 31](docs/specs/31-knowledge-upkeep/requirements.md) for the details.

## Upgrade

When a newer release is out, the web dashboard shows a card in the corner. Click **Update now**:
lana downloads the new binary, checks its checksum, tries it on a copy of your data, waits for
running turns, backs up the databases, `config.toml`, and the old binary to
`~/.lana/updates/backups/`, and restarts on the new version. If the new version fails to start,
lana puts the old binary and the old data back by itself and the card says why. To go back by
hand, stop the daemon and run `lana update rollback`.

The card offers stable releases. To get betas too, set it in Settings → Updates, or:

```toml
[update]
channel = "beta"   # default "stable"
check = true       # check every 6 hours
```

Self-update needs a binary lana can replace, such as `~/.local/bin/lana` from the install script.
For a binary in the Nix store or Homebrew, the card shows the manual command.

With the prebuilt binary, you can also run the install command again. From source:

```sh
cd lana-harness
git fetch --tags
git pull origin main            # or: git checkout v<new-version>
nix develop -c make install
```

Then restart `lana daemon`. Read the "Upgrade notes" of the new version in
[`CHANGELOG.md`](CHANGELOG.md) first. When they mention a database migration, back up
`~/.lana/lana.db`: older binaries refuse an upgraded database.

## Uninstall

```sh
rm ~/.local/bin/lana
rm -rf ~/.lana    # deletes config, sessions, memory, and the knowledge vault
```

## Development

```sh
nix develop                     # Go, Node, SQLite, make
go vet ./... && go test -count=1 ./...
cd web/ui && npx vitest run && npm run build   # dashboard; unset NODE_ENV first
```

Feature specs live in [`docs/specs`](docs/specs/README.md). Releases follow
[`docs/releasing.md`](docs/releasing.md).
