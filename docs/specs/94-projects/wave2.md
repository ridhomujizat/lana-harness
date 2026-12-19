# Spec 94 · Wave 2: several agents in a project

Owner 2026-12-19: "lanjut semua sampai selesai". Frames: "Projects & Desk"
PR · 4b, 5, 5b, 5c, 5d, 5e, 5s, 6c, 6d, 8, 8b, 8c, 8d, 14c; "Chat ·
Project panel" CP · 5 (phone). Same rules as tasks.md (own files only,
STUB marker, dsh workers, no commits).

## What exists

- Group rooms are teams (`[teams.<name>]` in config.toml, `mode = "group"`,
  lead + members). `agent/group.go` runs a queue: no @mention → everyone,
  lead first; @mention → those, in order; a reply that @mentions a teammate
  queues it; a member may PASS; max 10 replies per owner message, 3 per agent.
- Live frame `Kind: "speaker", Name: <agent>` is published when an agent
  starts its part. Each part is an `assistant/message` with `Source:
  "agent"`, `SourceName`, `Passed`, `Failed`, `Tools`.
- A room message may carry `attachments` (paths relative to the session's
  attach root; for project sessions every chat of the project shares
  `<attach_root>/attachments/`).

## Contract additions

### Go: project groups (stream w2-go-groups)

- `POST /v1/projects/{id}/groups` body `{"name"?: string, "display_name"?: string, "members": [agent…]}` →
  201 `{"group": Group, "project": Project+}`. Members: 2+ agents, each the
  project lead or a member (400 `not_in_project`). Name default: slug of
  `<project id>-team`, unique against agents and teams (`-2`, `-3`…). Lead =
  the project lead when it is a member, else the first member. Writes
  `[teams.<name>]` (`mode = "group"`, `lead`, `members` = the others,
  `display_name` default "<Project name> team") through the same config
  write path as `POST /v1/teams` (lock, version check against the current
  file, `config.Check`, live apply), then appends the name to
  `project.Groups`.
- `GET /v1/projects/{id}/groups` → `{"groups": [Group]}` with `Group =
  {"name","display_name","lead","members":[all incl. lead],"chats": n}`.
- `DELETE /v1/projects/{id}/groups/{name}` → 204: removes it from
  `project.Groups` and deletes `[teams.<name>]`; its chats stay (project kept).
- Live frame `Kind: "queue"` with new field `core.LiveFrame.Queue []string`
  (`json:"queue,omitempty"`): published by `runGroupTurn` whenever the queue
  changes (after the owner message is routed, after each speaker, at the
  end with an empty queue). Also `Kind: "speaker_end"` with `Name` when a
  part ends (`Passed`/`Failed` are in the message event).
- The web live stream already forwards LiveFrames to the UI: make sure the
  new kinds reach the room/session SSE the UI listens to (find it).

### Go: file-in-use guard (stream w2-go-conflict)

- The runtime records, per project, the last write/edit tool call per file
  (absolute path → session, agent, time). Before a write/edit tool runs in
  a project session, if another session of the same project that is running
  touched the same file in the last 15 minutes, the call needs the owner:
  use the existing approval mechanism (the same one that asks before risky
  tools under `permission = "ask"`), even under `permission = "trust"`, with
  a reason text: `Another agent is editing this file: <rel path> is being
  changed by <agent> in "<title>" (<n> min ago).` Allow = continue anyway;
  deny = the tool returns "Waiting: <agent> is editing <rel path>. Try again
  after it finishes." Find the approval/permission module and add this as a
  rule there; no new UI is needed beyond the reason text, which the approval
  card shows.

### Web client additions (identical text in every stream that needs them;
add at the end of `web/ui/src/api/projects.ts` if missing)

```ts
export interface ProjectGroup { name: string; display_name: string; lead: string; members: string[]; chats: number }
export function listProjectGroups(id: string): Promise<ProjectGroup[]> {
  return request<{ groups: ProjectGroup[] }>("GET", `/v1/projects/${encodeURIComponent(id)}/groups`).then((r) => r.groups);
}
export function createProjectGroup(id: string, input: { name?: string; display_name?: string; members: string[] }): Promise<{ group: ProjectGroup; project: Project }> {
  return request("POST", `/v1/projects/${encodeURIComponent(id)}/groups`, input);
}
export function removeProjectGroup(id: string, name: string): Promise<void> {
  return request("DELETE", `/v1/projects/${encodeURIComponent(id)}/groups/${encodeURIComponent(name)}`);
}
```

## UI components and owners

| Component (file) | Owner | Used by |
|---|---|---|
| `ChatWithMenu({project, current, onPick({kind:"agent"\|"group", name}), onNewGroup, onAddAgent})` (`views/chat-with-menu.tsx`) | w2-ui-groups | composer agent/To chip, project New chat ▾ |
| `NewGroupDialog({project, open, onClose, onCreated(group)})`, `AddAgentToProjectDialog` reuse (`views/project-groups.tsx`) | w2-ui-groups | Agents tab, ChatWithMenu |
| `InviteDialog({project, fromAgent, invitee, inProject, open, onClose, onInvited(room)})` (`views/project-invite.tsx`) | w2-ui-flows | room composer on @mention |
| `SendToAgentDialog({project, file:{path,name}, fromAgent, open, onClose})` (`views/project-send.tsx`) | w2-ui-flows | file cards in agent messages |
| `ContinueElsewhereDialog({fromProject, agent, sessionId, open, onClose})` (`views/project-continue.tsx`) | w2-ui-flows | locked project chip menu |
| group states in the room (`views/room-timeline.tsx`, new `views/group-status.tsx`, `styles/pages/group-chat.css`) | w2-ui-groupchat | — |
| phone pass (`styles/pages/projects.css`, `project-page.css`, `project-tabs.css`, `project-panel.css`, `agent-desk.css` media queries only) | w2-ui-phone | — |

A stream that uses a component it does not own creates the STUB file when
it is missing (exports with the exact props above, minimal body).

## UI behavior

- Group chat in a project = the team's room with `project` set
  (`ProjectChatView agent={team}`). The project rail lists group chats with
  the avatar stack.
- Composer (one layout everywhere): attach · project chip · agent/To chip ·
  send. In an agent room the chip names the agent; its menu = ChatWithMenu
  (switching opens that room with the same project). In a group room the
  chip reads "To <stack> <group> · N agents"; while the text contains
  @mentions of members it reads "To <names>" (live). Typing `@` opens a
  mention popover: members of this chat; for a project chat, "NOT IN THIS
  CHAT" (other project agents → Invite) and "NOT IN THIS PROJECT" (other
  agents → Add to project & invite).
- Group room states (PR · 5, 5d, 5s): header roster = each member with a
  state chip: Working (live `speaker`), Waiting (in live `queue`), Done
  (replied this turn), Failed (`Failed`), No reply (`Passed`), Stopped
  (turn cancelled before its part), Idle (not involved). Header chip =
  "Working · <agent>" / "1 failed" / "Done". Each agent part shows its state
  chip; a running part shows its live steps and a Stop button (cancels the
  turn); between two parts where the earlier one @mentions the next agent
  show a divider "→ Handed off to <agent>". A failed part shows "Retry
  <agent>" which sends `@<agent> Retry your last step.` (only that agent
  runs; others keep their work).
- Agents tab (PR · 8): add "Group chats" section: groups with avatar stack,
  "N agents · N chats", Open, ··· (Remove group); "New group chat" opens
  NewGroupDialog (name, members checkboxes from the project agents, lead
  marked, note "Without an @mention everyone may answer, lead first.
  Agents hand over with @mentions.").
- Invite (PR · 5e): in a 1:1 project chat, sending a message that @mentions
  a project agent not in this chat opens InviteDialog first ("Invite <b> to
  this chat? <b> will see this conversation and the project's shared
  context. The chat becomes a group chat."); Invite = create or reuse the
  project group with exactly {current agent, invitee}, then send the
  message into that group room with the project and a context block (the
  last 6 messages of the current topic as a quoted excerpt, header "Context
  from your chat with <agent>:") and navigate there. Not in the project →
  "Add <b> to <project> and invite?" (PATCH members first).
- Send to agent (PR · 6c): file cards of agent messages in a project chat
  get Open · Send to agent…; the dialog picks a project agent, "Continue in
  <their newest project chat>" or "Start a new chat", optional message;
  sends `sendToRoom(agent, text, {project, attachments:[path], new_topic})`.
- Continue in another project (PR · 5b): destination project select, an
  editable summary prefilled from the last messages of this topic (bullets,
  max ~1200 chars), "Link back to the original chat" (adds
  `From: #/projects/<p>/chats/<agent>?session=<id>`); sends a new topic in
  the destination with the agent (Add to project first when it is not in it).
- Phone (CP · 5, PR · 14, 14b, 14c): below 720 px project pages stack, tabs
  scroll horizontally, the Project panel becomes a bottom sheet (max 85 vh,
  handle, drag area), New project dialog becomes a sheet, group roster wraps.
