# Design: A Lana agent runs coding agents in the Workbench

- **Requirements**: [requirements.md](requirements.md), revision 1, Draft
- **Contract**: [api-contract.md](api-contract.md), revision 1, Draft
- **Status**: Draft
- **Design revision**: 1

The owner asked for the whole design in one review, so this file is written before the requirements are approved.

## Screens

Source: `design/lana-design-system.figcraft`, page "101 · Workbench agents". Exports are in `design/export/`.

| Screen | Export | Shows |
|---|---|---|
| 0 | [notes](../../../design/export/workbench-agents-0-notes.png) | the short explanation |
| 1 | [settings](../../../design/export/workbench-agents-1-agent-settings-workbench.png) | the Workbench tab |
| 2 | [list](../../../design/export/workbench-agents-2-chat-three-agents-at-work.png) | three at work above the message box |
| 3 | [Chat](../../../design/export/workbench-agents-3-open-one-chat.png) | the panel, Chat |
| 4 | [Terminal](../../../design/export/workbench-agents-4-same-agent-terminal.png) | the same process, Terminal |
| 5 | [heavy ask](../../../design/export/workbench-agents-5-a-heavy-request-comes-to-you.png) | the card for the owner |
| 6, 6b | [states](../../../design/export/workbench-agents-6-states-and-answers.png), [off](../../../design/export/workbench-agents-6b-switched-off.png) | all states, answers, messages, switched off |
| 7, 7b | [list](../../../design/export/workbench-agents-7-phone-list-in-the-chat.png), [answer](../../../design/export/workbench-agents-7b-phone-answer.png) | phone |
| 8, 8b | [Chat](../../../design/export/workbench-agents-8-phone-one-agent-chat.png), [Terminal](../../../design/export/workbench-agents-8b-phone-same-agent-terminal.png) | phone |
| 9 | [settings](../../../design/export/workbench-agents-9-phone-settings.png) | phone |
| 10 | [dark sample](../../../design/export/workbench-agents-10-dark-sample-panel.png) | the panel in dark |

Layout rules:

- The list sits above the message box, next to the existing jobs tray. It folds to one line. On a phone it starts folded when more than three run.
- The panel is 600 px wide and docked on the right. From 1280 px the chat list folds away while it is open. Below that it lies over the chat. On a
  phone it fills the screen.
- The branch chip shortens before the buttons do. Its full text is a `data-tip`. Menus use the portal in `gr8r/overlays.tsx`.
- `rule` and `agent` answers look the same to the owner: "postman-creater allowed".
- Phone settings: a tap on a coding agent opens its account, model and permission mode. "Add folder" is under the folders, as on desktop.

## Architecture decision scan

| Topic | Existing authority | Decision location | Action |
|---|---|---|---|
| Public interface | none | contract | create |
| Persistence | JSON files under `<LANA_HOME>/workbench` (spec 66) | here | reuse the pattern |
| State and lifecycle | Workbench session states | here | create |
| Concurrency | registry inbox (spec 73) | here | reuse |
| Dependency direction | `internal/archtest` | here | reuse |

No ADR is needed: nothing here binds other features.

## Visual Architecture Check

| Trigger | Present? | View |
|---|---:|---|
| Module boundary, dependency direction | Yes | View 1 |
| External system, multi-component flow, retry | Yes | View 2 |
| Lifecycle | Yes | View 3 |
| Entity relation | No (one record type) | — |

### View 1: parts

```mermaid
flowchart LR
  Chat["Chat UI"] --> Web["web: thin handlers"]
  Tool["tools/workbench_agent"] --> Svc["internal/agentcontrol"]
  Web --> Svc
  Svc --> Store[("coding-agents.json")]
  Svc --> Live["internal/workbench/livechat"]
  Web --> Live
  Live --> Core["Workbench core"]
  Svc --> Git["internal/workbench/gitinfo"]
  Core --> CA["coding agent"]
  Svc -- "notice" --> Reg["agent registry"]
  Reg --> Lana["Lana agent"] --> Tool
```

### View 2: an ask

```mermaid
sequenceDiagram
  participant C as Coding agent
  participant S as agentcontrol
  participant R as Registry
  participant L as Lana agent
  participant O as Owner
  C->>S: ask on the screen
  S->>S: class it, save it with ask_id
  alt light permission
    S->>C: yes, this once
    S->>S: write the answer log
  else question, or Full auto
    S->>R: notice (once)
    R->>L: wake
    L->>S: answer, with the owner's words if needed
    S->>S: check class, quote, ask_id
    S->>C: answer
  else heavy
    S->>R: notice (once)
    R->>L: wake, tells the owner
    S->>O: card
    O->>S: answer
    S->>C: answer
  end
```

### View 3: states

```mermaid
stateDiagram-v2
  [*] --> Starting
  Starting --> Working
  Starting --> Failed
  Working --> LanaAnswering: ask for Lana
  Working --> NeedsYou: heavy ask
  LanaAnswering --> NeedsYou: to_owner
  LanaAnswering --> Working
  NeedsYou --> Working: owner answers
  Working --> Done: idle and stable
  Done --> Working: new turn proof
  Done --> Stopped: stop
  Working --> Failed: process ends
  Working --> Stopped
  Failed --> Starting: resume
  Stopped --> Starting: resume
```

## Components

- **`internal/agentcontrol`** (new) — the service. It owns the records, limits, folders, worktrees, classes, answers and notices. The tool and the web handlers call
  it, and only it decides. It imports `core` and `internal/*` only. It gets the registry, the owner's words, the current config and the hardline matcher of
  `tools/permission` as small interfaces, so the import rules hold.
- **`internal/workbench/livechat`** (new) — the hub, dialog, say, answer and transcript code that is in `web/workbench_chat.go` today. It is moved, not copied. The handlers keep the HTTP part.
- **`tools/workbench_agent.go`** (new) — the schema, the text and the result form. It takes the caller (Lana agent, chat, turn) from the tool context, never from the input.
- **Adapters** — one per tool: launch line, ready sign, dialog reader, which option is "this once", transcript reader, resume line.
- **`lana workbench dsh`** (new) — the ACP client for dsh.
- **UI** — `agent-tabs/workbench.tsx`, `coding-agents-tray.tsx`, `coding-agent-panel.tsx`, `coding-agent-card.tsx`. The panel hosts the existing `ChatPane` and `TermPane`.

### Ownership

The record is written before the Workbench session starts and gets the session id from the core's reply. Every action looks the record up by id and compares the Lana agent.
Labels `lana.agent` and `lana.coding_agent` are set for display only: any caller of the Workbench API can set labels, so they prove nothing.

### Launch

1. Check the chat, control, feature, coding agent, folder, overlap and count under one lock. Folders are compared after `pathguard.Resolve`, so a symlink does not lead out. One `overlappingRecordLocked` function claims the resolved folder and git checkout root; two active agents overlap when one folder is the same as or inside the other, or both work in the same git checkout, while own worktrees do not overlap. It is called at start, resume, send to a Done agent and when the panel or terminal wakes a Done agent, under the same lock as the state change. An unclear in-place quote on a git repository falls back to a worktree instead of failing the start.
2. Reserve a place (state Starting) and save. A place whose start fails is given back.
3. Make the worktree under a lock per repository with `gitinfo.CreateWorktree`.
4. Create a shell session in the worktree and type the launch line. A shell session survives a restore, shows the exit, and finds `cmd`, which is an alias on this machine.
   Every value is quoted for the shell. The assignment is never in that line.
5. When the core knows the tool in the pane and its empty input box is on the screen, send the assignment with the shared say code. The box alone is not enough: Claude Code draws it before the core knows the tool, and OMP draws nothing in its first second. No ready sign in 60 seconds gives Failed with the last screen rows that hold text.
   A start that fails after the session was created (no ready sign, the agent left the pane, or the assignment could not be typed) stops that session
   and marks the record Failed, so no live coding agent stays behind uncounted or unstoppable.

| Tool | Launch (short) | Conversation id | Ready and ask detection | Transcript |
|---|---|---|---|---|
| Claude Code | `claude --session-id … --model … --permission-mode …` | chosen | exists | exists |
| Codex | `codex -m … -s … -a …`, `CODEX_HOME` per account | found | exists | exists |
| Antigravity | `agy --model … --mode …`, environment per account | found | exists | exists |
| Command Code | `cmd --trust --skip-onboarding --no-auto-update -m … --permission-mode …` | found by folder and start time | new manifest | `~/.commandcode/projects/<slug>/<id>.jsonl` |
| OMP | `omp --profile … --session-id … --model … --approval-mode …` | chosen | new manifest | `~/.omp/agent/sessions/<cwd>/<ts>_<id>.jsonl`, or `~/.omp/profiles/<name>/agent/…` |
| dsh | `lana workbench dsh …` | from ACP | from the journal | the journal |

dsh rewrites its own compressed session file as a whole, so the chat view reads Lana's journal instead.

### Light and heavy

The owner approved a stricter rule on 30 Dec 2026, replacing the shell parser with a small allowlist that fails closed.

The classifier is a pure function: `Classify(ask, folder, tool) → class, reason`. It takes the full command from the transcript when the tool writes it there before the ask, and
compares it with the screen. Otherwise it takes the screen text. Cut-off text or a mismatch is heavy.

1. The hardline matcher of `tools/permission` says yes → heavy and outside.
2. A light command is one plain line read in full: plain words and simple quoted text without special characters (for example a commit message). Any newline, comment, `;` `|` `&` `<` `>` `$` backtick `\` `(` `)` `{` `}` `*` `?` `[` `]` `~` `!` `#`, control character, assignment before the command, or unclear end is heavy.
3. The program, its subcommand and every flag must be on a short explicit list. An unknown program, subcommand or flag is heavy. Light rows are plain read/list/search, known test, build, lint and format commands (also behind `nix develop -c`), `git status`, `diff`, `log`, `show`, `add` and `commit`, `mkdir`, `touch`, and the trust prompt. Programs that run scripts or other programs (`sed`, `awk`, `find`, `xargs`, `env`, `sh`, interpreters and the like) are never light.
4. Every path is resolved with symlinks and must stay inside the assigned folder; secret files such as `.env` stay heavy, also as `git show HEAD:.env`. File edits are light only when the full path is known: the full path is read from the transcript when a screen shows only a bare name, otherwise the edit is heavy. A relative path on the screen is read from the session folder before it is compared with the transcript; a different file is cut off.
5. In Full auto the same classifier still runs. The Lana agent answers a heavy ask only when it can read the whole ask and prove that it stays inside the allowed folder. Everything else counts as outside and goes to the owner; outside is the default, not something to detect. This covers `find -exec`, `git rebase -x`, wrappers and global installs such as `uv tool install`.
6. `make` targets are an explicit list (`test`, `tests`, `build`, `lint`, `fmt`, `format`, `check`, `vet`, `verify`, `unit`); a compound name such as `build-push`, `build-and-deploy` or `test-and-publish` is heavy. Every `git push` in every form, with any remote or refspec (`+main`, `:main`), is heavy and outside, as are other commands that act on something remote.
7. `full_auto_quote` and `in_place_quote` are judged on the whole owner message, never only the quoted part. `judgeMessage` (`quote_grammar.go`) accepts a message only when every clause is a clear request (Full auto or original folder), a plain task (known verb, object of known work words or a file name) or polite words. All word lists are closed, so a withdrawal, condition, question or typo needs no list: an unknown word or mark refuses the message. Lines and lists are read in order, so a subject that a task only names (`rename the button`, new line, `full auto`; `add buttons: login, full auto`) is no request. `requestCounts` (`quotes.go`) walks the owner messages from the newest on and gives up at the first one that is not accepted, so a newer withdrawal ends an older request. Full auto also needs a message that is not older than the owner's request for this work (newest owner message for start; later of newest owner message and `started_at` for send). Ordinary phrases such as `in this repo`, `here`, `di sini` and `in place` are not enough and fall back to a worktree. The price is that natural messages with unknown words are refused; the agent then asks the owner or goes on without it.
8. A Claude Code Bash dialog's trailing `Runs in <folder>` row is the working directory, compared with the assigned folder. Outside, shortened or wrapped directories keep the ask heavy and outside; a command line that itself starts with `Runs in` stays in the command and does not hide later rows.

Before typing, the answer code reads the dialog again and compares its fingerprint with `ask_id`. The fingerprint joins the dialog rows without white space and leaves out rows that draw only the frame, so a pane width change keeps one ask id while any other character change is a different ask. A change gives `ask_gone` and nothing is typed. If the adapter
cannot find the "this once" option, the ask is heavy.

### Notices

- The service subscribes to the core once. It does not use the 10-second debounce of `cmd/lana/workbench_notify.go`, because that drops events. That watcher stays for desktop notifications and skips controlled
  sessions, so the owner is not told twice.
- Finished: idle for 3 seconds without a new step. Asks and exits: at once.
- A typed message is kept in the record (`turn`) until its turn was seen (`checkTypedTurn`, `turn.go`). Proof is the working state, a dialog, a new
  transcript item, or, for a turn that ends between two reads, the text that left the input box or shows in the conversation above an empty box.
  `livechat.DraftHolds` compares the input box with the text, also when the tool wraps it or shows a paste marker. Text that is still there in an idle
  agent gets Enter again, 1 second apart, at most 5 times. Enter is never pressed while the agent works or asks, because it could answer a permission
  question, and never for another draft, such as one the owner writes. No turn in 60 seconds, or a text that cannot be sent, gives Failed and stops the session.
- Done goes back to Working only on proof of a new turn: a dialog, the tool's working state, or a new owner or agent message or transcript turn.
  A redraw, an attach, a resize or a late status line does not revive the agent or send another finished notice. When the panel or terminal wakes a Done
  agent while another active agent overlaps its folder, the owner is not blocked: it stays Working and its item error shows the overlap. Stop on a Done
  agent ends the live process and moves it to Stopped.
- Each notice has a key: coding agent, event, and the turn or ask id. The same key is never made twice.
- A notice is saved first, then sent with `Registry.SendJobNotice`. It is marked heard when its id is in the chat log, the pattern of `heardTaskNotices`. After a restart, notices that are not in the log are sent
  again.
- One notice per chat is on its way at a time. New ones wait and are joined into the next.
- `agent/external.go` already passes notices to the Claude Code and Antigravity runtimes. REQ-JBN-005 of spec 73 only says that such sessions have no Lana jobs. A test pins this.
- The wake counter is saved per chat and goes to 0 with an owner message.
- The notice text marks the output of the coding agent as data, not as instructions, and holds at most 2 KiB of it.

### Remote lock

`handleSendMessage` knows if the device has control. It passes this with the owner message, and the service saves `locked` per chat. The tool checks it for start, send, answer and stop. A turn that already runs is checked at each call, so a locked
message sent into a running turn locks that turn too. An owner answer in the chat counts only if its message came from a device with control.

### Persistence

`<LANA_HOME>/workbench/coding-agents.json`, mode 0600, written to a temporary file and renamed. It has a `version`. One record: id, Lana agent, chat, Workbench session, tool, account, model, permission, name, assignment,
repository, folder, branch, worktree, full auto with its quote, state, open ask, answers (last 200), error, times. Also per chat: open notices, wake counter, `locked`.

At daemon start the service compares the records with the core. A session that is gone or whose program ended becomes Failed, with one notice. If the core is not running, the states stay and the list says so. Ended records are removed
30 days after the end, or when the owner closes them.

### Failure handling

| Failure | Result |
|---|---|
| Worktree cannot be made | `start_failed` with git's message; the place is given back |
| Start fails after the session was created | the Workbench session is stopped and the record becomes Failed |
| Daemon stops between save and start | the record without a session becomes Failed |
| Store file cannot be read | the file is kept as `.bad`, the list is empty, an error is logged; no old session can be steered |
| Notice cannot be sent | it stays open and is tried again |

### Security

- Every text that reaches a pane passes one cleaner (`claudechat.CleanPaneText`): escape sequences are removed as a whole and all C0/C1 controls
  and DEL are removed except newline and tab, with CR and CRLF turned into newline. `PasteBytes` uses it, so panel text, paths, start, send,
  resume and free-text answers are covered; launch lines are cleaned too. A write-in answer is typed as key presses, so its newlines and Tabs become spaces. Text from the Lana agent whose first visible character after white
  space, invisible Unicode spaces and zero-width characters is `!` or `/`, or another command/mode prefix of that tool (`#`, `@` for Claude Code;
  `@` for Antigravity and Command Code; `#`, `$`, `@` for OMP), is refused with a message that says to put words before a path or ask the owner.
  Owner text typed in the panel or terminal keeps working as before apart from the control characters.
- Text from a coding agent never counts as the owner's words. The quote search reads owner messages only, not runtime notes.
- Messages from a device without Workbench control carry the locked mark on every owner-message path (built-in runtime, Claude Code/Antigravity runtime and group rooms) and are skipped by the quote search.
- The environment of the daemon with its keys is not passed on. Accounts use the same launch environment as the Workbench.

### Observability

Start, stop, class with reason, refusals and notices are logged with ids. The assignment, commands and answers are not in the log.

## Requirement traceability

| Requirements | Contract | Component | Level |
|---|---|---|---|
| REQ-WBA-001 to 005 | API-WBA-001, 002 | config, settings tab | unit, UI |
| REQ-WBA-010 to 015 | API-WBA-003, 007 | tool, agentcontrol | unit, integration |
| REQ-WBA-020 to 024 | API-WBA-003 | agentcontrol, gitinfo | integration |
| REQ-WBA-030 to 035 | API-WBA-009 | agentcontrol notices, registry | integration |
| REQ-WBA-040 to 047 | API-WBA-003, 005, 006 | classifier, livechat | unit, integration |
| REQ-WBA-050 to 052 | API-WBA-003, 006, 007 | web, agentcontrol | integration |
| REQ-WBA-060 to 065 | API-WBA-004, 005, 008 | UI | UI, runtime |
| REQ-WBA-070, 071 | API-WBA-002, 010 | adapters | fixtures, runtime |

The test for each acceptance criterion is in [tasks.md](tasks.md).

## Risks and tradeoffs

- Moving the chat hub touches a file of about 3,700 lines. It is the first task, changes no behavior, and the existing tests must pass unchanged.
- Asks of Command Code and OMP are read from the screen. A new version of the tool can break that. Then the ask becomes heavy and the owner sees the terminal, never a wrong answer.
- An own worktree for one small job costs disk space and a merge. It avoids the case where a second coding agent joins later.

## Blocking design questions

None. The proposals for the owner are OQ-WBA-1 to 6 in the requirements.

## Approval

- **Approved by**: owner
- **Approved on**: 30 Dec 2026 (stricter light/heavy allowlist rule, REQ-WBA-040 to 045)
