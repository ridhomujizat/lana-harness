# Spec 94: Projects and the agent Desk

Status: designs approved by the owner 2026-12-19 (FigCraft pages "Projects &
Desk" r4 and "Chat · Project panel"), then "sip skrng kerjakan itu". All code
is written by dsh workers in parallel (owner: "yg kerjakan semua dsh worker
semua ya termasuk fronted").

## Problem

Every agent works in one folder, `~/.lana/workspaces/<agent>`. Attachments,
temp files, helper scripts and real work (an app, a thesis, a video) all land
there. Real work has no home of its own: its chats, files and instructions
are scattered over agents.

## Concepts

- **Project**: a folder of the owner's work, with its own chats,
  instructions and agents (one lead, members). Any kind of work: no types,
  no templates, no starter folders.
- **Desk**: today's per-agent folder `~/.lana/workspaces/<agent>`, renamed in
  the UI. It holds attachments of chats outside projects, temp files and the
  agent's own helper scripts.
- **Project chat**: a session whose `project` is set. It runs in the project
  folder and is shown only in the project, not in the agent's room on the
  Chats page (REQ-PJ-035).

## Rules

- REQ-PJ-001: A project is stored by Lana at `<home>/projects/<id>/project.json`
  (owner only, 0600; folder 0700). Lana's own data (attachments, notes) lives
  under `<home>/projects/<id>/`. Linking a folder never writes into it.
- REQ-PJ-002: "Create new" makes `~/Lana Projects/<slug>` (or the chosen
  location) and nothing inside it. "Use existing folder" links a folder that
  exists, is a folder, and is the home folder or inside it.
- REQ-PJ-003: One folder belongs to at most one project (409 `folder_taken`).
- REQ-PJ-004: Only the name is required. Defaults: lead = the default agent,
  icon `folder`, color `gray`, instructions from the folder.
- REQ-PJ-005: Instructions source `folder` (default): the agent reads the
  folder's AGENTS.md / CLAUDE.md through the existing context-file discovery
  (spec 64). Source `lana`: context files are off for project chats and the
  text written in Lana is the instructions. Extra notes (both sources) are
  added to every project chat's prompt.
- REQ-PJ-006: Every project chat's system prompt names the project, its
  folder, its lead and members, and where attachments of this project live.
- REQ-PJ-007: Attachments sent in a project chat are saved in
  `<home>/projects/<id>/attachments/<date>/` unless the project's
  `attachments_in_folder` is on, then in `<folder>/attachments/<date>/`.
  Turning that on never edits `.gitignore`.
- REQ-PJ-008: The project of a chat is fixed when the chat is created.
  Earlier chats can be added to a project by explicit choice only (nothing
  pre-selected); that changes their `project`, not their folder.
- REQ-PJ-009: Archive hides a project from the default list and makes its
  chats read-only (send returns 409 `project_archived`); restore undoes it.
- REQ-PJ-010: Remove from Lana deletes `<home>/projects/<id>/` and sets the
  project of its chats to empty (they become "No project"). The project
  folder is never deleted.
- REQ-PJ-011: A project whose folder is missing shows "Folder not found" with
  Relink and Remove; sends return 409 `folder_missing`.
- REQ-PJ-012: Agents read only what they open; there is no pinning.
- REQ-PJ-013: A project chat is created when the first message is sent, never
  as an empty chat.

## Web UI

- REQ-PJ-020: Sidebar WORKSPACE group gets "Projects" (icon `folder`) after
  Chats; routes `#/projects`, `#/projects/{id}` and `#/projects/{id}/{tab}` with
  tabs `chats` (default), `files`, `instructions`, `agents`, `settings`.
- REQ-PJ-021: Projects list (frame PR · 1): title + New project, filters All ·
  Needs you N · Working N · Archived, search, sort Recent / Name, cards with
  icon, name, optional description, status chips only when non-zero, agent
  avatars, chats count and last activity, pin icon. Card menu: Pin/Unpin,
  Rename, Icon & color, Archive/Restore, Remove from Lana. Pinned first.
- REQ-PJ-022: New project dialog (PR · 2, 2b, 2c, 2i): segmented Create new /
  Use existing folder. Create: name (with icon button → Icon & color popover),
  location (default `~/Lana Projects/<slug>`, Change = folder picker), lead
  agent (default agent), Advanced options (description, more agents,
  instructions). Existing: folder + Browse…, "Found in this folder" (.git
  branch, AGENTS.md / PROJECT.md with "Use as instructions" toggle), name from
  the folder name, "N earlier chats worked in this folder · Choose chats…"
  (dialog with nothing ticked), lead agent, Link project.
- REQ-PJ-023: After Create the project opens in its empty state (PR · 3):
  icon, name, "What would you like to work on?", Add files / Add
  instructions, a composer with the project chip and the agent chip; the
  first message creates the chat and opens it.
- REQ-PJ-024: Project page header (PR · 4): icon, name, agent avatars + "<lead>
  leads · N agents", chats count, git branch; Open in Workbench; New chat
  split button (main = lead, menu = pick agent). Tabs as REQ-PJ-020.
- REQ-PJ-025: Chats tab: NEEDS YOUR ATTENTION (sessions waiting for the
  owner, Answer button), WORKING, RECENT (others), "Show N older chats";
  right: a collapsible Summary card (folder, git, agents, instructions,
  files). Clicking a chat opens it in the project chat view (REQ-PJ-026).
- REQ-PJ-026: Project chat view (PR · 4/5 rail): left rail with the project's
  chats grouped as in REQ-PJ-025 and mini tabs; right the agent's room
  timeline showing only the picked chat (each chat has its own history; a new
  chat gets a short list of the project's latest tasks and other chats in its
  turn context), composer with the locked
  project chip and the agent chip. Locked chip menu (PR · 5b): Open project,
  New chat in another project…, Continue in another project… (wave 2).
- REQ-PJ-027: Files tab (PR · 6) is the Workbench Files component (filter,
  tree with git status, preview with File/Diff) rooted at the project folder,
  with "Attachments · N" at the bottom of the tree listing Lana-kept
  attachments.
- REQ-PJ-028: Instructions tab (PR · 7): source segmented "Use AGENTS.md from
  the folder" / "Write them in Lana"; folder source shows the file read-only
  with Open; Lana source edits the text; Extra notes textarea; Save / Revert.
- REQ-PJ-029: Agents tab (PR · 8): agents with role (Lead / Member), status
  (Working / Waiting / Needs you / Idle) and activity line, Chat button, menu
  Make lead / Chat with / Remove from project (with confirmation, PR · 8d);
  Add agent dialog (PR · 8b).
- REQ-PJ-030: Settings tab (PR · 9): name, icon & color, description; folder
  with Reveal and Relink…; "Save attachments inside the project folder"
  toggle; Archive project; Remove from Lana (PR · 10, chats kept as No
  project).
- REQ-PJ-031: Folder missing banner (PR · 11) on every project tab; New chat
  disabled; working chats show Paused.
- REQ-PJ-032: Agent page tab "Working folder" becomes "Desk & projects"
  (PR · 12): Projects (lead/member, Open, + Add to project), a suggestion
  "Create a project from <folder>?" for a git folder inside the Desk that no
  project uses (Create project / Not now, dismissed per agent in
  localStorage), then Agent desk: Attachments, Temporary files, Helper
  scripts counts, Open folder; the existing folder setting stays under
  "Change".
- REQ-PJ-033: Chat page (CP · 1–3): the room header gets a Project button.
  It slides a 600 px panel in from the right over a scrim, like the Durable
  tasks session slider; the chat list is not folded. Panel: project icon,
  name ▾ (switch), "<lead> leads · N agents", branch chip + path, Open
  project, close; tabs Files (REQ-PJ-027), Chats, Instructions (read-only),
  Agents. Esc / scrim / ✕ close it.
- REQ-PJ-034: In the panel a file's menu has Mention in chat (closes the panel,
  adds `@<relative path>` to the composer as a chip), Open in Workbench,
  Copy path, Reveal in Finder.
- REQ-PJ-035 (changed 2026-12-29): the Chats page and the floating agent show
  and continue only the agent's no-project sessions; project sessions live in
  the project chat view (REQ-PJ-026). A message in one never lands in the
  other. "Choose a project…" in the Chats menu opens the agent's chat in that
  project. A room send without `project` means no project. Workflow posts and
  calendar prompts go to the no-project chat.
- REQ-PJ-036 (changed 2026-12-29): a room row's last message, unread count and
  last activity cover no-project sessions only, and so does Clear chat.
  Presence stays agent-wide: `presence.project` names the project the agent
  is busy in. The chat list row and the floating agent show it as a chip; the
  room header does not (owner 2026-12-29). Home decisions and the floating
  agent link to that project chat.
  A reply notification of a project session opens the project chat.
- REQ-PJ-037: Open in Workbench opens (or reuses) a Workbench space whose
  folder is the project folder: `#/workbench?dir=<abs path>`. A space without
  terminals opens the New terminal launcher, so the owner picks the agent and
  account first (2026-12-26). In a task's own folder new terminals stay in
  that folder instead of the main checkout.
- REQ-PJ-038: Light and dark themes both; phone: the project page stacks, the
  Project panel is a bottom sheet (CP · 5).

## Wave 2 (after wave 1 merges)

- REQ-PJ-050: Group chats inside a project (teams whose members are project
  agents), "Chat with" picker with groups, New group chat.
- REQ-PJ-051: Per-agent states in group chats (Working, Waiting, Needs you,
  Done, Failed, Stopped, No reply), handoff dividers, Stop, retry one agent.
- REQ-PJ-052: To chip follows @mentions while typing; invite from a 1:1 chat
  (and Add to project & invite).
- REQ-PJ-053: Send result to agent; file-in-use warning (Wait / Continue
  anyway / separate worktree).
- REQ-PJ-054: Continue in another project with an editable summary.
