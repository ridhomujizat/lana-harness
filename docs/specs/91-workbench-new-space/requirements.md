# Spec 91: Workbench New space dialog

Status: approved by the owner 2026-12-15 (FigCraft page "Workbench · New
space", frames NS · 0–8, then "oke langsung implement").

## Problem

New space (⇧⌘T, "+ New space") opens a shell in the home folder. The owner
then types `cd` to reach the project, and opens ⌘T again to pick the agent
and its account, like a new tab. Three steps for one intent.

## New space dialog

- REQ-WNS-001: ⇧⌘T, the panel's "+ New space" and the phone space menu's New
  space open the New terminal launcher in New space mode instead of making a
  shell in `~`. The header reads "New space in [folder chip]".
- REQ-WNS-002: The START group is the launcher's own list (Shell, Claude
  Code, Antigravity, Codex, each agent with its account sub-rows behind → or
  the chevron). Enter on an agent row uses its default account (REQ-WNS-031);
  Enter on an account row uses that account.
- REQ-WNS-003: Launching makes a new space named after the folder, with the
  chosen program as its first tab. Every launcher launch (New space and ⌘T)
  records its folder as recent (REQ-WNS-020). With "Start with" = Agent + shell (REQ-WNS-030) an agent
  launch also opens a shell split right in the same folder; ⌘⏎ does the
  opposite of the setting for that launch. A Shell launch is one shell.
- REQ-WNS-004: The folder groups in New space mode are RECENT FOLDERS (from
  REQ-WNS-020, newest first), IN YOUR SPACES (the folders of the open
  terminals in every space, not already recent) and Browse…. The chosen
  folder carries a check. Picking a folder sets the chip and moves the
  selection back to START. The first folder chosen when the dialog opens is
  the newest recent folder, else the home folder.
- REQ-WNS-005: Clicking the chip shows the folder groups only (Tab still
  moves between the groups of the full list); typing filters them by name and path. Esc goes back to
  the full list without a change.
- REQ-WNS-006: A query starting with `~` or `/` is a path. The list shows the
  folders inside its parent folder whose names start with its last part
  (REQ-WNS-010), Tab completes the selected one (adding `/`), and START stays
  unfiltered so Enter starts the selected program in the typed folder when it
  exists.
- REQ-WNS-007: Browse… steps through folders inside the dialog (works on a
  phone): the header shows the folder as `~ › a › b`, → or a click opens a
  folder, ← or `..` goes up (not above the home folder), Enter on a row uses
  that folder, and "Use <folder>" uses the folder being shown. Git repos show
  their branch.
- REQ-WNS-008: On a phone the dialog is the launcher's bottom sheet.

## Daemon

- REQ-WNS-010: `GET /v1/workbench/folders?path=<p>` lists the folders in `p`
  (`~` or `~/…` allowed; default `~`). The path is cleaned and its symlinks
  resolved; it must be the home folder or inside it, else 403 `forbidden`. A
  missing path or a file is 404 `not_found`. The answer:
  `{"path": abs, "display": "~/…", "parent": abs or "" at home, "branch":
  "<branch of p or empty>", "entries": [{"name", "path", "git": bool,
  "branch"}], "truncated": bool}`. Entries are folders only (a symlink to a
  folder counts), names starting with `.` are skipped, sorted by name without
  case, at most 500 (`truncated` when cut).
- REQ-WNS-011: A folder is a git repo when it holds `.git` (a folder, or a
  worktree's `.git` file naming its gitdir). The branch comes from `HEAD`:
  `ref: refs/heads/<b>` gives `<b>`, a detached HEAD gives the first 7
  characters of the hash. No `git` process is run.
- REQ-WNS-020: Recent folders live in
  `<LANA_HOME>/workbench/recent-folders.json`,
  `{"folders": [{"path", "used_at"}]}`. `GET /v1/workbench/folders/recent`
  answers `{"folders": [{"path", "display", "used_at", "git", "branch"}]}`
  newest first, leaving out paths that are no longer folders.
  `POST /v1/workbench/folders/recent` with `{"path"}` moves or adds it to the
  front with the current time; the path follows REQ-WNS-010's rule (400
  `bad_request` for an empty or relative path, 403 outside home, 404
  missing). At most 30 are kept. `DELETE /v1/workbench/folders/recent` clears
  the list. Files are written 0600 in a 0700 folder.

## Settings and last pick

- REQ-WNS-030: `<LANA_HOME>/workbench/newspace.json` holds `{"start":
  "agent" | "agent_shell" | "shell", "agent": "last" | "shell" | "claude" |
  "agy" | "codex", "account": "auto" | "last", "last_program": "" | "shell" |
  "claude" | "agy" | "codex", "last_accounts": {"claude": name, "agy": name,
  "codex": name}}`. Defaults: start `agent`, agent `last`, account `auto`,
  no last pick. `GET /v1/workbench/newspace` answers the merged document;
  `PUT` takes any subset, validates each enum (400 `bad_request`), merges
  `last_accounts` key by key (an empty name removes the key; names at most
  128 bytes), saves and answers the result.
- REQ-WNS-031: The launcher (New space and ⌘T) selects the agent row first:
  `agent`, or the last program for `last` (when there is none: Claude Code
  in New space, Shell in ⌘T).
  That row shows a "Last used" tag when it is the last program. Enter on it
  uses, for `account` = `last`, the account last used with that program when
  it is still offered, else the account with the most room.
- REQ-WNS-032: Every launch from the launcher saves `last_program` and, for
  an agent, `last_accounts[program]` (the account actually used).
- REQ-WNS-033: Settings → Workbench gets a "New spaces" section: Start a new
  space with (Agent + shell / Agent / Shell), Agent (Last used / Claude Code
  / Antigravity / Codex / Shell), Account (Most room / Last used), and Recent
  folders with Clear.

## Out of scope

The shell pane's "Start Claude Code here" button (frame NS · 6) is later.
