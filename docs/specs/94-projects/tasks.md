# Spec 94 · Tasks and streams

Each stream runs in its own worktree `../lana-harness-worktree/pj-<stream>` on
branch `pj/<stream>`, branched from `feature/projects`. All code is written by
dsh workers. Read `requirements.md` and `api-contract.md` first. FigCraft
pages: "Projects & Desk" (frames PR · 0–14c) and "Chat · Project panel"
(CP · 0–6) in `design/lana-design-system.figcraft`.

## Rules for every stream

- Touch only the files your stream owns (below). Another stream owns the rest.
- Names, routes, JSON and TS signatures come from `api-contract.md`. If you
  need something that is not there, add the smallest local helper inside your
  own files and say so in the report.
- A file listed as a STUB for you: create it with the exported names only,
  first line `// STUB(<stream>): replaced at merge by <owner stream>.` and the
  smallest body that compiles. Never put real logic in a stub.
- Go: `nix develop -c go build ./...` and `nix develop -c go test` for the
  packages you touched (include `./cmd/lana` when you touch it). Check the
  exit status, never through `| tail`.
- Web: from `web/ui`, `npm run typecheck`, `npx vitest run <your tests>`,
  `npm run lint`. Gr8r components only (`web/ui/src/ui/gr8r`), Lucide via
  `Ic`, tooltips only with `data-tip` (CLAUDE.md), no native `<select>`.
  Light and dark themes through the existing CSS tokens. Add a CSS file under
  `web/ui/src/styles/pages/` for your views.
- Do not commit. Do not edit `docs/`.

## Wave A (no dependencies, run now)

| Stream | Owns | Task |
|---|---|---|
| pj-store | `core/session.go`, `core/event.go`, `store/store.go`, `store/migrations/0014_session_project.sql`, `store/memstore/memstore.go`, `agent/subagent.go` (inherit line only), their tests | Contract §1 except the session JSON line |
| pj-pkg | `internal/projects/**` | Contract §2 with tests (create, link, slug clash, folder taken, atomic write, broken file skipped, Inspect on a git folder and a plain folder) |
| pj-agent | `agent/registry.go` (hook setter + fields), `agent/turn.go` (buildPrompt + attachment root at the owner-attachment call), `agent/group.go` and `agent/external.go` (attachment root only), new `agent/project.go`, tests | Contract §3 "Agent hooks": `ProjectPrompt`, `SetProjectHooks`; prompt append + DisableContextFiles; attachRoot used when set. Without hooks behavior is unchanged |
| pj-ui-api | `web/ui/src/api/projects.ts`, `web/ui/src/views/project-icon.tsx`, `web/ui/src/preview/projects-fixtures.ts` + hook in `preview/fixtures.ts`, `app/router.ts`, `app/App.tsx`, `app/Sidebar.tsx`, their tests; STUBS `views/projects.tsx` (`ProjectsPage`), `views/project-page.tsx` (`ProjectPage`) | Contract §6; routes REQ-PJ-020; Sidebar item; App dispatch (lazy) |

## Wave B (after wave A merges into feature/projects)

| Stream | Owns | Task |
|---|---|---|
| pj-web | `web/projects.go`, `web/desk.go`, `web/server.go` (register only), tests | Contract §4 with a fake `ProjectBackend` |
| pj-rooms | `web/rooms.go`, `web/sessions.go` (session/segment JSON `project`), tests | Contract §5 + session JSON field |
| pj-runtime | `lana.go`, `lana_channel.go`, new `lana_projects.go`, `cmd/lana/web.go`, tests | Contract §3: store open, `CreateProjectSession`, `attachRoot` in SaveAttachment / AttachmentPath / validateAttachments, `SetProjectHooks` wiring, backend methods for `ProjectBackend`, `ProjectSessionCreator`, `AgentDesk` |
| pj-ui-list | `views/projects.tsx`, `views/project-new.tsx` (dialogs 2, 2b, 2c, 2i), `styles/pages/projects.css`, tests | REQ-PJ-021, 022 |
| pj-ui-page | `views/project-page.tsx` (header, tabs shell, Chats tab, empty state PR · 3, folder-missing banner), `views/workbench.tsx` (`#/workbench?dir=` deep link, REQ-PJ-037), `styles/pages/project-page.css`, tests; STUBS `views/project-tabs.tsx` (`ProjectFilesTab`, `ProjectInstructionsTab`, `ProjectAgentsTab`, `ProjectSettingsTab`, all `({project, onChange})`), `views/project-chat.tsx` (`ProjectChatView({project, agent, sessionId?})`) | REQ-PJ-023–026 shell, 031, 037 |
| pj-ui-tabs | `views/project-tabs.tsx`, `styles/pages/project-tabs.css`, tests | REQ-PJ-027–030 incl. Add agent, Make lead, Remove, Archive, Remove from Lana dialogs |
| pj-ui-chat | `views/room-timeline.tsx`, `views/chats.tsx`, `api/rooms.ts`, new `views/project-panel.tsx`, `views/project-chat.tsx`, `styles/pages/project-panel.css`, tests | REQ-PJ-026 view, 033–036: project chip + menu, `RoomView` props `project?: string` (filter segments + send with project) and `lockedProject?: boolean`, divider label, list subtitle, Project panel slider |
| pj-ui-desk | `views/agent-tabs/workspace.tsx`, `views/agent-detail.tsx` (tab label only), `styles/pages/agent-desk.css`, tests | REQ-PJ-032 |

## Wave C

Merge, live test on a scratch daemon, phone pass (REQ-PJ-038), then wave 2
(REQ-PJ-050–054) planned from what wave 1 shipped.
