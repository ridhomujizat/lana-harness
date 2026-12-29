# Spec 94 · API contract

Every stream codes against this file. Do not change a name here without the
orchestrator. Prefix `/v1/`, auth + CSRF as every other route, error envelope
`{"error":{"code","message","details"}}`.

## 1. Session field (stream pj-store)

- `core.SessionInfo.Project string` and `core.NewSession.Project string`
  (`""` = no project). `core.SessionFilter.Project string` matches exactly
  when non-empty; `core.SessionFilter.NoProject bool` matches `project = ''`.
- `core.SessionCreated` payload gets `Project string \`json:"project,omitempty"\``.
- Optional store extension in `core/session.go`:
  ```go
  // SessionProjectSetter moves a session into a project (or out with "").
  type SessionProjectSetter interface {
      SetSessionProject(ctx context.Context, sessionID, project string) error
  }
  ```
  Implemented by `store.Store` and `memstore`. Unknown session →
  `core.ErrSessionNotFound` (use the existing not-found error).
- Migration `store/migrations/0014_session_project.sql`:
  `ALTER TABLE sessions ADD COLUMN project TEXT NOT NULL DEFAULT '';`
  `CREATE INDEX IF NOT EXISTS sessions_project ON sessions(project) WHERE project <> '';`
  `schemaVersion = 14`, names map `14: "session_project"`.
- Child sessions (`agent/subagent.go`) inherit the parent's `Project`.
- Session JSON (`web/sessions.go` session view) adds `"project": "<id>"`
  (omit when empty).

## 2. Package `internal/projects` (stream pj-pkg)

```go
package projects

type Instructions struct {
    Source string `json:"source"` // "folder" (default) | "lana"
    Text   string `json:"text,omitempty"`  // used when Source == "lana"
    Notes  string `json:"notes,omitempty"` // added for both sources
}

type Project struct {
    ID                  string       `json:"id"`
    Name                string       `json:"name"`
    Description         string       `json:"description,omitempty"`
    Icon                string       `json:"icon"`  // lucide name, default "folder"
    Color               string       `json:"color"` // gray|blue|green|violet|red|amber|teal|rose
    Folder              string       `json:"folder"` // absolute, cleaned, symlinks resolved
    Linked              bool         `json:"linked"` // true = existing folder linked
    Lead                string       `json:"lead"`
    Members             []string     `json:"members"` // excludes the lead, no duplicates
    Groups              []string     `json:"groups"`  // team names (wave 2), may be empty
    Instructions        Instructions `json:"instructions"`
    AttachmentsInFolder bool         `json:"attachments_in_folder"`
    Pinned              bool         `json:"pinned"`
    ArchivedAt          int64        `json:"archived_at,omitempty"` // unix seconds, 0 = active
    CreatedAt           int64        `json:"created_at"`
    UpdatedAt           int64        `json:"updated_at"`
}

// Agents returns the lead then the members.
func (p Project) Agents() []string
func (p Project) HasAgent(name string) bool

// Store keeps one project.json per project under <home>/projects/<id>/.
type Store struct{ /* dir, mu */ }
func Open(home string) (*Store, error)            // creates <home>/projects (0700)
func (s *Store) List() ([]Project, error)          // sorted: pinned first, then UpdatedAt desc
func (s *Store) Get(id string) (Project, error)    // ErrNotFound
func (s *Store) Create(p Project) (Project, error) // assigns ID from Name (Slug, unique with -2, -3…), timestamps; ErrFolderTaken
func (s *Store) Update(id string, fn func(*Project) error) (Project, error) // bumps UpdatedAt; ErrFolderTaken on relink to a used folder
func (s *Store) Delete(id string) error            // removes <home>/projects/<id>/ only
func (s *Store) ByFolder(folder string) (Project, bool)
func (s *Store) Dir(id string) string              // <home>/projects/<id>

var ErrNotFound, ErrFolderTaken, ErrInvalid error

func Slug(name string) string // lower, a-z0-9 and '-', max 48, "project" when empty
func Validate(p Project) error // ErrInvalid: name 1–80 chars, icon/color known, Folder absolute, Source folder|lana

// Folder facts for the UI.
type FolderInfo struct {
    Exists    bool   `json:"exists"`
    Git       bool   `json:"git"`
    GitRoot   string `json:"git_root,omitempty"` // repo root (may equal Folder)
    Branch    string `json:"branch,omitempty"`
    Head      string `json:"head,omitempty"` // short sha
    AgentsMD  bool   `json:"agents_md"`
    ProjectMD bool   `json:"project_md"`
    ClaudeMD  bool   `json:"claude_md"`
}
func Inspect(folder string) FolderInfo

// AttachRoot is where a project's chat attachments live (attach.Dir under it).
func AttachRoot(s *Store, p Project) string // p.Folder when AttachmentsInFolder, else s.Dir(p.ID)
```

Writes are atomic (temp file + rename), 0600. A broken project.json is
skipped by List (logged), not fatal.

## 3. Runtime (stream pj-runtime)

`lana.Runtime` gets `rt.projects *projects.Store` (opened in `New` from
`rt.home`) and:

```go
func (rt *Runtime) Projects() *projects.Store
// CreateProjectSession makes a top-level session in the project folder.
func (rt *Runtime) CreateProjectSession(ctx context.Context, channel, address, agent, projectID string) (core.SessionInfo, error)
// attachRoot returns the folder attachments of a session live under.
func (rt *Runtime) attachRoot(info core.SessionInfo) string
```

- `CreateProjectSession`: project must exist (ErrNotFound → web 404), not be
  archived (`ErrProjectArchived`), folder must exist (`ErrFolderMissing`),
  agent must be the lead, a member, or a team in `Groups`
  (`ErrNotInProject`). Workspace = project folder, Project = id.
- `attachRoot`: project session → `projects.AttachRoot`; else `info.Workspace`.
  Used by `SaveAttachment`, `AttachmentPath` (cmd/lana/web.go) and
  `validateAttachments` (lana.go).
- Agent hooks on `agent.Registry` (set by the runtime):
  ```go
  // ProjectPrompt is the project part of a chat's system prompt.
  type ProjectPrompt struct {
      Section             string // markdown, empty when the session has no project
      DisableContextFiles bool   // instructions source "lana"
  }
  func (r *Registry) SetProjectHooks(prompt func(ctx context.Context, info core.SessionInfo) ProjectPrompt, attachRoot func(info core.SessionInfo) string)
  ```
  `buildPrompt` appends `Section` after the project-context section and skips
  `projectctx.Discover` when `DisableContextFiles`. `ownerAttachmentBlocks`
  callers (turn.go, group.go, external.go) pass `attachRoot(info)` instead of
  `info.Workspace` when the hook is set.
- Section text:
  ```
  # Project: <name>
  You are working in the project "<name>" (folder <folder>).
  Lead: <lead>. Members: <a, b> (or "none").
  Files the owner sends in this project are saved under <attachRoot>/attachments/.
  [## Instructions\n<text>]      (source lana)
  [## Notes from the owner\n<notes>]
  ```
- Backend methods in `cmd/lana/web.go` (`*webBackend`), satisfying the web
  ports below, delegating to the runtime.

## 4. Web ports and routes (stream pj-web)

`web/projects.go` declares an optional port asserted in `SetBackend`:

```go
type ProjectBackend interface {
    ProjectStore() *projects.Store
    DefaultAgent() string
    AgentExists(name string) bool
    ProjectSessions(ctx context.Context, project string) ([]core.SessionInfo, error) // top-level, newest first
    FolderSessions(ctx context.Context, folder string) ([]core.SessionInfo, error)   // top-level, project == "", workspace == folder or inside it
    SetSessionProject(ctx context.Context, sessionID, project string) error
    AgentDesk(ctx context.Context, agent string) (Desk, error)
}
type Desk struct {
    Path     string       `json:"path"`
    Items    []DeskItem   `json:"items"`    // attachments, tmp, scripts (only existing)
    Detected []DeskFolder `json:"detected"` // git folders directly inside the Desk not linked to a project
}
type DeskItem struct{ Kind string `json:"kind"`; Files int `json:"files"`; Bytes int64 `json:"bytes"` }
type DeskFolder struct{ Name, Path, Branch string; Chats int } // json: name, path, branch, chats
```

Without the port every route answers 503 `projects_unavailable`.

Project JSON in responses = `projects.Project` fields plus:
```json
{"folder_info": FolderInfo, "attach_root": "/abs",
 "stats": {"chats": 14, "needs_you": 1, "working": 2, "last_active": 1766130000}}
```
`needs_you` = sessions with status `waiting_input`; `working` = `running`.

| Method & path | Body / query | Answer |
|---|---|---|
| `GET /v1/projects` | `?archived=1` lists archived only | `{"projects":[Project+]}` |
| `POST /v1/projects` | `{"mode":"create"\|"link","name","folder?","description?","icon?","color?","lead?","members?","instructions?","sessions?":[ids]}` | 201 Project+ |
| `GET /v1/projects/{id}` | | Project+ |
| `PATCH /v1/projects/{id}` | any of name, description, icon, color, lead, members, instructions, attachments_in_folder, pinned, archived (bool), folder (relink) | Project+ |
| `DELETE /v1/projects/{id}` | | 204; its sessions get project "" |
| `GET /v1/projects/{id}/chats` | | `{"chats":[Chat]}` |
| `GET /v1/projects/candidates` | `?folder=<abs or ~>` | `{"chats":[Chat]}` earlier chats for 2b/2c |
| `POST /v1/projects/{id}/chats/link` | `{"session_ids":[...]}` | `{"linked":n}` |
| `GET /v1/projects/{id}/attachments` | | `{"files":[{"path":"attachments/…","name","size","mod_time"}]}` |
| `GET /v1/projects/{id}/attachments/{path...}` | | file bytes (attach.Resolve against attach_root) |
| `GET /v1/projects/folder-info` | `?folder=` | FolderInfo + `{"taken_by":"<id>"}` when linked |
| `GET /v1/agents/{name}/desk` | | Desk + `{"projects":[{"id","name","role":"lead"\|"member"}]}` |

`Chat` = `{"session_id","agent","title","status","updated_at","created_at","project"}`.

Create rules: `mode=create` → folder default `~/Lana Projects/<slug>`; it must
not exist or be an empty folder (409 `folder_exists`); MkdirAll 0755. `mode=link`
→ folder must exist (404 `folder_not_found`), be a directory (400
`not_a_folder`), be home or inside home after symlinks (403 `forbidden`),
not taken (409 `folder_taken`). Unknown lead/member agent → 400
`unknown_agent`. `sessions` are linked after create. `archived:true` sets
ArchivedAt=now, `false` clears it.

## 5. Rooms (stream pj-rooms)

- `POST /v1/rooms/{name}/messages` body gains `"project": "<id>"` (string,
  optional; `""` = Desk). The target session is the newest top-level
  web/owner session of the room whose project equals the requested project;
  `new_topic` or none found → create: project set → `CreateProjectSession`
  (via a new optional port `ProjectSessionCreator` with
  `CreateProjectSession(ctx, agent, project string) (core.SessionInfo, error)`),
  else the existing `CreateSession`. Errors map: not found 404
  `project_not_found`, 409 `project_archived` / `folder_missing` /
  `not_in_project`. An omitted `project` means `""`
  (changed 2026-12-29).
- `GET /v1/rooms/{name}/segments` gains `?project=<id>` (only that project's
  segments; `?project=none` only no-project segments). Each segment JSON
  gains `"project"`.
- `GET /v1/rooms` items: `presence.project` = project of the session in
  `presence.session_id` (omit when empty); `presence.project_agent` and
  `presence.project_session_id` are the agent and id of the root session of
  that project chat (set with `presence.project`, omitted when empty).
  `last_message`, `unread` and `last_active_at` cover no-project sessions
  only.

## 6. Web client `web/ui/src/api/projects.ts` (stream pj-ui-api)

```ts
export type ProjectColor = "gray"|"blue"|"green"|"violet"|"red"|"amber"|"teal"|"rose";
export interface FolderInfo { exists: boolean; git: boolean; git_root?: string; branch?: string; head?: string; agents_md: boolean; project_md: boolean; claude_md: boolean; taken_by?: string }
export interface ProjectInstructions { source: "folder"|"lana"; text?: string; notes?: string }
export interface ProjectStats { chats: number; needs_you: number; working: number; last_active: number }
export interface Project { id: string; name: string; description?: string; icon: string; color: ProjectColor; folder: string; linked: boolean; lead: string; members: string[]; groups: string[]; instructions: ProjectInstructions; attachments_in_folder: boolean; pinned: boolean; archived_at?: number; created_at: number; updated_at: number; folder_info: FolderInfo; attach_root: string; stats: ProjectStats }
export interface ProjectChat { session_id: string; agent: string; title: string; status: string; updated_at: number; created_at: number; project?: string }
export interface ProjectAttachment { path: string; name: string; size: number; mod_time: number }
export interface DeskItem { kind: "attachments"|"tmp"|"scripts"; files: number; bytes: number }
export interface DeskFolder { name: string; path: string; branch: string; chats: number }
export interface AgentDesk { path: string; items: DeskItem[]; detected: DeskFolder[]; projects: { id: string; name: string; role: "lead"|"member" }[] }
export interface CreateProjectInput { mode: "create"|"link"; name: string; folder?: string; description?: string; icon?: string; color?: ProjectColor; lead?: string; members?: string[]; instructions?: ProjectInstructions; sessions?: string[] }
export type ProjectPatch = Partial<Pick<Project, "name"|"description"|"icon"|"color"|"lead"|"members"|"instructions"|"attachments_in_folder"|"pinned"|"folder">> & { archived?: boolean };

export function listProjects(opts?: { archived?: boolean }): Promise<Project[]>;
export function getProject(id: string): Promise<Project>;
export function createProject(input: CreateProjectInput): Promise<Project>;
export function updateProject(id: string, patch: ProjectPatch): Promise<Project>;
export function removeProject(id: string): Promise<void>;
export function listProjectChats(id: string): Promise<ProjectChat[]>;
export function listFolderCandidates(folder: string): Promise<ProjectChat[]>;
export function linkProjectChats(id: string, sessionIds: string[]): Promise<number>;
export function listProjectAttachments(id: string): Promise<ProjectAttachment[]>;
export function projectAttachmentURL(id: string, path: string): string;
export function getFolderInfo(folder: string): Promise<FolderInfo>;
export function getAgentDesk(name: string): Promise<AgentDesk>;
export const PROJECT_ICONS: readonly string[]; // folder rocket globe book-open heart briefcase languages palette code-xml pen-tool camera coffee plane leaf gem star
export const PROJECT_COLORS: Record<ProjectColor, { fg: string; bg: string }>; // CSS var pairs
```

Room API additions in `web/ui/src/api/rooms.ts` (stream pj-ui-chat owns the
edit): `sendToRoom(..., { project?: string })`, `roomSegments(name, { project? })`,
segment and room types gain `project?: string`.

Shared UI component `web/ui/src/views/project-icon.tsx` (stream pj-ui-api):
`<ProjectIcon icon color size />` (tinted tile like the design).

Preview fixtures: `web/ui/src/preview/projects-fixtures.ts` with
`mockProjects(method, url, body)` hooked into `preview/fixtures.ts`
`mockApi` for `parts[1] === "projects"` and `/v1/agents/{name}/desk`; data:
Postmen (linked git, lead postman-creater, members ui-designer, qa-engineer,
pinned), Skripsi Analisis Sentimen, Bisnis 2027, Lana Website, Pernikahan
(no description), Belajar Bahasa Jepang.
