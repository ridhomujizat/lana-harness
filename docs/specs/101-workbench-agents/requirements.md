# Requirements: A Lana agent runs coding agents in the Workbench

- **Issue**: — (Lana task `task_06HC4NEPECCTERZR8NR32V31TC`)
- **Status**: Draft (waits for the owner)
- **Revision**: 1
- **Owner**: Ridho
- **Contract**: [api-contract.md](api-contract.md) — Required
- **Related ADR**: [ADR index](../../adr/README.md) — —
- **Related diagram**: in [design.md](design.md)

## Sources

| Source | Reference | Used for |
|---|---|---|
| Owner's words | "agent chat bisa di suruh untuk mengendalikan agent claude code, codex dll (workbench) jadi di setting agent user bisa configuration itu" | goal, settings |
| Owner's words | "nnti ada muncul list chatnya user bisa buka chat ui dan bisa ganti terminal seperti di workbench" | list, panel, Chat/Terminal switch |
| Owner's words | "agent bisa nyuru beberapa multiple agent yang data di monitoring user" | several agents at once |
| Owner decisions 1–4 | the task text | who answers, own sessions only, worktree per agent, six tools |
| Specs | [55](../55-workbench/requirements.md), [71](../71-workbench-claude-chat/requirements.md), [66](../66-workbench-git/requirements.md), [73](../73-job-notify/requirements.md), [88](../88-workbench-codex/requirements.md) | chat view, worktrees, notices, Codex |
| Design file | `design/lana-design-system.figcraft`, page "101 · Workbench agents" | screens |
| Screen exports | `design/export/workbench-agents-*.png` | screens |

## Goal

The owner tells a Lana agent in a chat to get work done by coding agents. The Lana agent starts one or more
of them in the Workbench, steers them, and reports back. The owner sees all of them in the chat, opens
one as a chat or as its terminal, and answers what is too heavy for the Lana agent to decide.

## Actors

| Actor | Can |
|---|---|
| Owner | change the settings, talk to the Lana agent, open, message, answer, stop and resume every coding agent |
| Lana agent | start, list, read, message, answer and stop the coding agents it started itself |
| Coding agent | Claude Code, Codex, Antigravity, Command Code, OMP or dsh, running in a Workbench session |

## Definitions

- **Coding agent (controlled)**: one Workbench session that a Lana agent started with this feature.
- **Owning chat**: the chat session in which the coding agent was started. Reports go there.
- **Ask**: a permission request or a question that a coding agent waits on.
- **Light / heavy**: the class of an ask. See REQ-WBA-040 to 044.
- **Full auto**: the Lana agent also answers heavy asks. It comes from the setting, or from the owner's words
  in the chat for one piece of work.
- **Owner's request for this work**: for a start, the newest owner message in the chat; for a send, the later
  of that time and the coding agent's `started_at`.
- **Active**: starting, working, or waiting for an answer.

## Scope

### In scope

- A Workbench tab in the agent settings.
- One tool, `workbench_agent`.
- Reports that wake the owning chat.
- The list, the panel and the answer card, on desktop and phone.
- Chat view and state detection for Command Code, OMP and dsh.

### Out of scope

- Control of terminals the Lana agent did not start.
- Planned work with review. That stays with `orchestration_task`.
- Coding agents on a linked laptop.
- Use of the tool by subagents, workers of a Lana task and scheduled runs. No owner is in those chats.
- Automatic merge or clean up of worktrees.

## Behavior rules

### Settings

- **REQ-WBA-001** Each Lana agent has a Workbench tab with: on or off, the allowed coding agents, the allowed folders,
  most at once, and who answers.
- **REQ-WBA-002** The feature is off by default. Most at once is 3 by default. "Light requests only" is the default answer
  rule. No folder is allowed by default.
- **REQ-WBA-003** Each allowed coding agent has an account, a model and a permission mode. The Lana agent cannot
  choose other values. A part a tool does not have is shown as fixed text, not hidden.
- **REQ-WBA-004** The settings are stored in the agent config and apply to the next action. A coding agent that
  already runs keeps its account, model and permission mode. Turning the feature off stops no coding agent, but the Lana agent
  can no longer steer it. The owner can.
- **REQ-WBA-005** A permission mode that never asks can be saved only together with Full auto.

### Start and steer

- **REQ-WBA-010** The tool can start, list, read, send a message, answer and stop. It is offered only to an agent with the
  feature on, in a chat with the owner.
- **REQ-WBA-011** Every limit is enforced in Go. A start with a coding agent, folder or count that is not
  allowed is refused, and the refusal says which limit it hit.
- **REQ-WBA-012** Most at once counts the active coding agents of that Lana agent in all its chats. The check also runs
  before a message that would wake an idle coding agent.
- **REQ-WBA-013** A Lana agent reaches only the coding agents it started itself. Every other session gets the
  same answer as a session that does not exist. Session labels are never proof of ownership.
- **REQ-WBA-014** The tool text says that this is live, direct control, and that `orchestration_task` is for planned work
  with steps and review.
- **REQ-WBA-015** A failed coding agent can be resumed in the same folder. If its tool can continue the conversation, it
  does. A start that fails after the Workbench session was created stops that session, so no live coding agent is left
  behind uncounted or unstoppable.
- **REQ-WBA-018** A coding agent is ready only when the core knows its tool and its empty input box is on the screen. A start
  that never gets ready fails with the last rows of the screen that hold text.
- **REQ-WBA-019** A typed message counts as taken only when a turn was seen. While the text is still in the input box of an idle
  agent, Lana presses Enter again, at most 5 times. Until a turn was seen the agent stays Working. If the text cannot be sent, or
  an idle agent shows no turn for 60 seconds, it becomes Failed with the reason. It is never Done.
- **REQ-WBA-016** Every text that reaches a coding agent's pane passes one cleaner: escape sequences are removed as a
  whole, all C0 and C1 control characters and DEL are removed except newline and tab, and CR and CRLF become newline.
  `PasteBytes` uses it, so panel text, attachment paths, start, send, resume and free-text answers are covered. Text from
  the Lana agent (start, send, resume, text answers) whose first visible character after white space, invisible Unicode
  spaces and zero-width characters is `!` or `/`, or another command/mode prefix of that tool (`#`, `@` for Claude Code;
  `@` for Antigravity and Command Code; `#`, `$`, `@` for OMP) is refused with `invalid_request`. The refusal tells it to
  put words before a path (for example `please read /path/to/file`) or ask the owner to type it. Text the owner types in
  the panel or terminal keeps working as before, apart from the control characters.
- **REQ-WBA-017** Stop on a Done coding agent ends its live process and moves it to Stopped; a repeat returns the item.
  The panel offers Stop for Done agents too.

### Folders and worktrees

- **REQ-WBA-020** In a git repository each coding agent gets a new worktree and branch, in the folder of
  [spec 66](../66-workbench-git/requirements.md). Two of them never share one.
- **REQ-WBA-021** It works in the original folder only if an owner message clearly asks to work there without a separate
  copy, for example `work in the original folder`, `langsung di folder asli`, `tanpa worktree` or `no worktree`. Ordinary
  phrases such as `this repo`, `the repo`, `repo ini`, `folder ini`, `here`, `di sini` and `in place` alone do not count.
  Go judges the whole message with the closed grammar of REQ-WBA-046, so `avoid working in the original folder`,
  `remove the no worktree option` and `work in the original folder. actually no, use a worktree.` keep the worktree.
  Every newer owner message must be harmless by the same grammar; any other newer message, such as `use a worktree` or
  `ga jadi`, ends the older request. When Go is unsure in a git repository, it uses a worktree and does not fail the
  start; in a folder without git the clear words are required and the start is refused without them.
- **REQ-WBA-022** In a folder without git, a second active coding agent is refused.
- **REQ-WBA-025** Two active coding agents overlap when one resolved folder is the same as or inside the other, or when
  both work in the same git checkout. Agents in their own worktrees do not overlap. One function checks this at start,
  resume, send to a Done agent and when the panel or terminal wakes a Done agent, under the same lock as the state
  change so two calls at once cannot both pass. When the owner wakes a Done agent from the panel or terminal, do not
  block the owner: keep it Working and show the overlap to the owner.
- **REQ-WBA-023** A new worktree starts from the committed state. If the original has uncommitted changes, the
  start result says so.
- **REQ-WBA-024** Worktrees stay after the work ends. The owner cleans them up as in spec 66.

### Reports

- **REQ-WBA-030** The owning chat is woken when a coding agent finishes, needs an answer that the daemon does not give, or
  dies.
- **REQ-WBA-031** One event wakes the chat once. This holds after a daemon restart and for an event that happened while the daemon
  was down. A Done agent goes back to Working only on proof of a new turn: a dialog, the tool's working state, or a new
  owner or agent message or transcript turn. A redraw, an attach, a resize or a late status line does not wake the chat again.
- **REQ-WBA-032** Events that arrive while the Lana agent works, or close together, are joined into one wake.
- **REQ-WBA-033** A stop by the Lana agent or the owner, and an ask that is already answered, do not wake the chat.
- **REQ-WBA-034** After 20 wakes without a new owner message, the chat is not woken again. The owner gets one card that says so.
  The list stays live.
- **REQ-WBA-035** Reports work the same when the Lana agent runs on the built-in, the Claude Code or the Antigravity runtime.

### Who answers

- **REQ-WBA-040** Lana classes each ask with a strict allowlist in Go that fails closed (table below). Only a single plain line read
  in full, whose program, subcommand and every flag are on a short explicit list and whose paths stay inside the assigned folder, is
  light. Any other ask is heavy. `make` takes only the explicit target names test, tests, build, lint, fmt, format, check, vet,
  verify and unit; compound names such as `build-push` are heavy. The owner approved this stricter rule, which replaces the shell
  parser, on 30 Dec 2026.
- **REQ-WBA-041** A light permission request is answered at once with "yes, this once", under the name of the Lana agent. It does not
  wake the chat. Lana never picks a standing option such as "don't ask again" or "accept edits".
- **REQ-WBA-042** A question is light only if the Lana agent quotes the owner's own words that settle it, and Go finds
  that quote in an owner message of this chat. The quote must be whole consecutive words with at least two words or the
  complete owner message; a two-letter fragment such as `th` or a single partial word is refused. A question about scope
  or a product choice without such words is heavy.
- **REQ-WBA-043** A heavy ask goes to the owner as a card in the chat. The Lana agent cannot answer it itself. It can pass on an answer
  the owner gives in the chat after the ask appeared.
- **REQ-WBA-044** The Lana agent can always make a light ask heavy, never the other way round.
- **REQ-WBA-045** With Full auto the Lana agent answers a heavy ask only when it can read the whole ask and prove that it stays
  inside the allowed folders. Everything else counts as outside and goes to the owner; outside is the default, not something to
  detect. This covers `find -exec`, `git rebase -x`, wrappers and global installs such as `uv tool install`.
- **REQ-WBA-046** The owner can turn on Full auto for one coding agent by saying so in the chat. Go judges the whole
  owner message that holds `full_auto_quote`, never only the quoted part. The request counts only when everything else in
  that message is clearly harmless. The judge is a closed grammar with closed word lists, not a list of bad words. Every
  sentence, line and clause, before and after the request, must be one of these:
  - a request in one of the closed asking forms in English or Indonesian: `full auto`, `full auto aja`, `pakai full auto`,
    `use full auto`, `suruh full auto`, `run it in full auto`, `lanjut full auto aja`, `kamu full auto aja`, with an
    optional task before or after, or a clear request for the original folder (REQ-WBA-021);
  - a plain task: a known verb and an object made only of known work words or a file name, for example
    `fix the login test` or `perbaiki halaman login`;
  - polite words, for example `please`, `thanks`, `makasih`.

  Any other word, mark or order refuses the request: a question, a condition, quoted text, a code block, a typo or a
  withdrawal such as `use full auto. actually no, ask me first.` or `pakai full auto. eh jangan, tanya aku dulu`. No list
  of withdrawal words exists. A request that a task only names is refused too (`fix the bug in full auto`,
  `add buttons: login, full auto`). Natural messages with words outside the lists are refused as well; that is safe, and
  the owner can say `full auto` in a new message. The message must not be older than the owner's request for this work,
  so any newer owner message ends an older request unless it asks again. The refusal is `quote_not_found` and tells the
  agent to ask the owner or to go on without Full auto.
- **REQ-WBA-047** Every answer is kept with the time, who answered, what was asked, the answer and the reason.
- **REQ-WBA-053** A relative path in a file dialog is read from the folder the session runs in before it is compared with the
  absolute path in the transcript. The same file is not cut off, so a light edit stays light; another file is cut off and heavy.
- **REQ-WBA-054** A write-in answer is typed as key presses, so each newline or Tab in it becomes one space.
- **REQ-WBA-048** An open ask keeps one `ask_id` across pane width changes: the fingerprint joins the dialog rows without
  white space and leaves out rows that only draw the frame. Two asks that differ in any other character stay different,
  and answering still checks that the screen shows the same ask.
- **REQ-WBA-049** A Claude Code Bash dialog's `Runs in <folder>` row after the command is read as the working directory
  and compared with the coding agent's folder. A directory outside, shortened or wrapped so it cannot be read in full
  keeps the ask heavy and outside. A command line that itself starts with `Runs in` stays part of the command and does
  not hide later lines.

**The rule approved by the owner on 30 Dec 2026 (stricter allowlist)**

| Class | Permission request |
|---|---|
| Light | One plain line read in full: plain words and simple quoted text without special characters (for example a commit message). Any newline, comment, `;` `\|` `&` `<` `>` `$` backtick `\` `(` `)` `{` `}` `*` `?` `[` `]` `~` `!` `#`, control character, assignment before the command, or unclear end is heavy |
| Light | Plain read, list and search commands on the explicit list with listed flags (`cat`, `ls`, `grep`, `rg`, `head`, `tail`, `diff` and the like), every path resolved with symlinks inside the assigned folder |
| Light | Known test, build, lint and format commands with listed subcommands and flags (`go test`, `go build`, `npm test`, `cargo check`, `pytest`, `make test`, `ruff`, `gofmt` and the like), also behind `nix develop -c` |
| Light | `git status`, `diff`, `log`, `show`, `add` and `commit` in its own worktree with listed flags |
| Light | Create or edit files inside the assigned folder: file tools only with a known full path (read from the transcript when a screen shows a bare name), `mkdir` and `touch` |
| Light | "Trust this folder" for the worktree Lana just made |
| Heavy | Anything not on the explicit allowlist: an unknown program, subcommand or flag, any special character or newline, a compound line, redirect, substitution or assignment |
| Heavy | Programs that run scripts or other programs (`sed`, `awk`, `find`, `xargs`, `env`, `sh`, interpreters and the like) are never light |
| Heavy | Delete files or data, `git reset --hard`, `clean`, `rebase`, `--amend`, a forced change of history |
| Heavy | `git push`, a pull request, publish, deploy, any message to an outside service |
| Heavy | Anything that reads or writes outside the assigned folder, also through a symlink |
| Heavy | Credentials: secret files such as `.env`, keys, sign-in, keychain, also as `git show HEAD:.env` |
| Heavy | Paid actions, installing packages (runs new code from the network), global installs such as `uv tool install` |
| Heavy | Web fetch and MCP tools, `sudo`, commands Lana does not know or cannot read in full |
| Heavy | A file edit without a known full path, or a command line with one heavy part, a command substitution, or a redirect out of the folder |

### Remote devices

- **REQ-WBA-050** A device whose Workbench control is locked can watch. It cannot start, message, answer, stop or resume a
  coding agent, also not by asking the Lana agent in the chat.
- **REQ-WBA-051** After a message from a locked device, the chat stays locked for these actions until the owner writes
  from a device with control. Wake turns in between are locked too. Light asks are still answered by the rule. Every path
  that saves an owner message (built-in runtime, Claude Code/Antigravity runtime and group rooms) carries the locked mark,
  so a locked message never counts as the owner's words.
- **REQ-WBA-052** Linked laptops count as devices with control, as in the Workbench. A Telegram chat follows the
  rules of its channel, as the bash tool does today.

### Chat UI

- **REQ-WBA-060** The chat shows a list with the name, the coding agent, the branch or folder, what it does now, and the state.
- **REQ-WBA-061** The states are Starting, Working, Lana is answering, Needs you, Failed, Done and Stopped. Each has its own word. "Needs
  you" comes first.
- **REQ-WBA-062** Opening one shows a panel with Chat and Terminal. Both show the same process. Switching does not restart
  it.
- **REQ-WBA-063** The panel has a message box, Stop, "Open in Workbench", the answers, and tabs to the other coding agents of this
  chat.
- **REQ-WBA-064** The list, the states and the answers are the same after a page reload and a daemon restart.
- **REQ-WBA-065** All of this works on a phone and in light and dark.

### All six tools

- **REQ-WBA-070** Claude Code, Codex, Antigravity, Command Code, OMP and dsh can each be started, read, messaged, answered and
  stopped.
- **REQ-WBA-071** A part that a tool cannot support is named below. The settings or the panel say it, and the terminal
  stays available.

| Part | Claude Code | Codex | Antigravity | Command Code | OMP | dsh |
|---|---|---|---|---|---|---|
| Start, message, stop | Yes | Yes | Yes | Yes | Yes | Yes |
| Chat view | Yes | Yes | Yes | New | New | New |
| Terminal | Own | Own | Own | Own | Own | **Simple view by Lana** |
| Permission requests | Yes | Yes | Yes | Yes | Yes | Allow once or reject |
| Questions with options | Yes | Yes | Yes | From the screen | From the screen | **No, asks in text** |
| Choose an account | Yes | Yes | Yes | **No** | Yes, a profile | **No, API key** |
| Choose a permission mode | Yes | Yes | Yes | Yes | Yes | **No, always asks** |
| Images in a message | Yes | Yes | Yes | Terminal | Terminal | **No** |
| Resume the conversation | Yes | Yes | Yes | Yes | Yes | Yes |

Proof for the bold cells, measured on this machine on 2026-12-29:

- **dsh 0.3.0-rc.4** ships the profiles `web`, `headless` and `acp`. It has no terminal profile. The third-party `dsh-tui`
  0.18.0 is refused as incompatible. `dsh --profile acp` answered `initialize` with protocol 1, `image: false`,
  and the session options `model` and `reasoning_effort` only. Its ACP code offers "Allow once" and "Reject" for a permission and has no
  request for a question.
- **Command Code 1.100.3** has no launch flag for an account, and its code reads the sign-in from the fixed file
  `~/.commandcode/auth.json`. It also reads the variable `COMMAND_CODE_API_KEY`. Lana stores no such key, so this version does not use it.
- **OMP 19.6.0** has `--profile`, "an isolated profile for auth, sessions, settings, and caches". Lana offers its profiles as accounts.

## Assumptions

- The Workbench core keeps the processes alive during a daemon restart, as today.
- Command Code and OMP show their asks on the screen. Their texts are in the programs, but no real ask was recorded in the design
  step. The first development task for each tool records one (T-007, T-008).

## Acceptance criteria

| ID | Criterion | Requirements |
|---|---|---|
| AC-WBA-001 | The owner sets every value in the Workbench tab, saves and reloads. The values are the same and are in the agent config. The default is off. | 001, 002, 003, 004 |
| AC-WBA-002 | Saving a never-ask mode with "Light requests only" is refused in Go. | 005 |
| AC-WBA-003 | An agent with the feature off does not get the tool, and a direct call is refused. | 010, 014 |
| AC-WBA-004 | Go tests prove that a coding agent, folder (also through a symlink) or count that is not allowed is refused at start, and the count also at a message. | 011, 012 |
| AC-WBA-005 | Go tests prove that an agent cannot read, message, answer or stop a session it did not start, also when the session has copied labels. | 013 |
| AC-WBA-006 | Two starts at the same moment in one repository give two worktrees and two branches. | 020, 023, 024 |
| AC-WBA-007 | Ordinary words such as `in this repo` or `in place` still get a worktree; unclear or negated quotes use a worktree without failing a git start; clear original-folder words start there. A second start in a folder without git is refused. Two active agents in the same or nested folder or same checkout are refused at start, resume and send to a Done agent; a panel/terminal wake shows the overlap. | 021, 022, 025 |
| AC-WBA-008 | Finish, ask and death each wake the owning chat exactly once, also over a daemon restart. | 030, 031 |
| AC-WBA-009 | Joined events give one wake. Own stops and answered asks give none. Wake 21 gives a card instead. | 032, 033, 034 |
| AC-WBA-010 | AC-WBA-008 passes with a Lana agent on the Claude Code runtime. | 035 |
| AC-WBA-011 | A table test covers every bypass named in the goal and earlier findings, and a fuzz or property test proves no input with a character outside the plain set is ever light. Unknown is heavy. | 040, 044 |
| AC-WBA-012 | A light permission request is answered once with "this once", without a wake, and is in the answers. | 041, 047 |
| AC-WBA-013 | A question is answered only with a quote that exists. A heavy ask shows a card and the agent's own answer is refused. | 042, 043 |
| AC-WBA-014 | With Full auto, from the setting or the chat, the agent answers a push inside the folder. A request outside goes to the owner. | 045, 046 |
| AC-WBA-015 | A chat from a locked remote device cannot start, message, answer, stop or resume, directly or in a later wake turn. | 050, 051, 052 |
| AC-WBA-016 | The chat shows several coding agents at once with correct states. The owner opens one, and switches between Chat and Terminal of the same process. | 060, 061, 062, 063 |
| AC-WBA-017 | After a page reload and a daemon restart the list, states and answers are the same. | 064 |
| AC-WBA-018 | The screens match the design on desktop and phone, and in dark. | 065 |
| AC-WBA-019 | Each of the six tools runs start, message, answer and stop on a real process. Every gap is in the table above. | 070, 071 |
| AC-WBA-020 | A coding agent whose process was killed shows Failed and can be resumed. | 015 |
| AC-WBA-021 | A send or assignment with ESC/control text or a leading shell/slash prefix is cleaned and refused with guidance; multi-line normal text passes unchanged and a fuzz test proves no paste body holds an escape or control character except newline and tab. | 016 |
| AC-WBA-022 | A full auto or original-folder quote does not count when anything else in the message is not a plain task, a polite word or a clear request, for example a withdrawal, question, condition, quoted text or code; a newer message that is not harmless ends an older request, and an older full auto message does not count. | 021, 046 |
| AC-WBA-023 | A resized pane keeps the same open ask id and still types only when the screen shows the same ask; the six real dialog fixtures match at several widths. | 048 |
| AC-WBA-024 | The real Claude Code `Runs in` screen keeps the command separate, records the directory, and stays heavy outside when shortened, outside or wrapped; Stop on a Done agent ends its live process. | 017, 049 |
| AC-WBA-025 | A start waits for the tool and its input box. An assignment that is still in the input box is sent again and gives one finished wake after its turn; one that cannot be sent gives one failed wake and no finished wake. The real unsent screens of Claude Code, Antigravity, Command Code and OMP are recognized. | 018, 019 |

## State matrix

| State | Counts as active | Owner can | Next |
|---|---|---|---|
| Starting | Yes | open, stop | Working, Failed |
| Working | Yes | open, message, stop | Lana is answering, Needs you, Done, Failed |
| Lana is answering | Yes | open, answer, stop | Working, Needs you |
| Needs you | Yes | answer, open, stop | Working, Failed |
| Done | No | open, message, stop, close | Working, Stopped |
| Failed | No | open, resume | Starting |
| Stopped | No | open, resume | Starting |

## Failure cases

| Case | What the owner or the agent sees |
|---|---|
| Limit reached | "3 of 3 coding agents are at work", with their names |
| Folder not allowed | the folder, and a link to the Workbench tab |
| Coding agent not installed or not signed in | the start fails with the reason; the terminal stays open for sign-in |
| Workbench core not running | the last known list, and Start |
| Ask gone before the answer arrives | nothing is typed; the list updates |
| Lana cannot read the screen of a tool | the ask becomes heavy, and the card offers the terminal |
| Owning chat deleted | the coding agent goes on and stays in the Workbench; nobody is woken |

## Authorization and data

- The new HTTP routes need the normal sign-in. Every write also needs Workbench control (REQ-WBA-050).
- The store keeps the assignment, asks and answers. It never keeps environment values or keys. Text that looks like a secret
  is masked.
- A record and its Workbench session are matched by the session id that the core gave at the start.

## Accessibility

- States are words, not only colours. The list and the tabs work with the keyboard. A new "Needs you" is announced once.

## Remaining risks

- A coding agent has its own allow list. A command on that list runs without an ask, and Lana cannot see it first.
- The folder limit decides where a coding agent starts. It does not stop a tool that can read elsewhere without asking.
- A test command runs code of the repository. Light means "the owner would normally say yes", not "harmless".
- A Lana agent with the `bash` tool can start programs itself. This feature does not change what `bash` may do.

## Blocking open questions

None for the design. The owner approves or changes these proposals together with the design:

| ID | Proposal |
|---|---|
| OQ-WBA-1 | The light and heavy table, with the daemon answering light permission requests at once |
| OQ-WBA-2 | Full auto still sends a request outside the allowed folders to the owner |
| OQ-WBA-3 | A never-ask mode only together with Full auto |
| OQ-WBA-4 | Always an own worktree in a git repository, also for the first coding agent |
| OQ-WBA-5 | dsh gets a simple terminal made by Lana, because it has none of its own |
| OQ-WBA-6 | Telegram chats may use the tool; scheduled runs, subagents and task workers may not |

## Approval

- [ ] The owner approved the requirements and the proposals above.
- **Approved by**: —
- **Approved on**: —
