package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

// projectBodyLimit is the largest accepted POST/PATCH project body.
const projectBodyLimit = 64 << 10

// projectInstructionsLimit is the largest instruction file accepted.
const projectInstructionsLimit = 256 << 10

// projectInstructionsBodyLimit leaves room for JSON escaping of a 256 KB file.
const projectInstructionsBodyLimit = 2 << 20

// projectInstructionFiles are the instruction files agents may read, in the
// order the project Instructions tab prefers them.
var projectInstructionFiles = []string{"AGENTS.md", "CLAUDE.md", "PROJECT.md"}

// ProjectBackend is the optional runtime port of the project routes. A backend
// that does not implement it makes every project route answer 503
// projects_unavailable.
type ProjectBackend interface {
	ProjectStore() *projects.Store
	DefaultAgent() string
	AgentExists(name string) bool
	ProjectSessions(ctx context.Context, project string) ([]core.SessionInfo, error) // top-level, newest first
	FolderSessions(ctx context.Context, folder string) ([]core.SessionInfo, error)   // top-level, project == "", workspace == folder or inside it
	SetSessionProject(ctx context.Context, sessionID, project string) error
	SetSessionsProject(ctx context.Context, sessionIDs []string, project string) error
	AgentDesk(ctx context.Context, agent string) (Desk, error)
}

type Desk struct {
	Path     string       `json:"path"`
	Items    []DeskItem   `json:"items"`
	Detected []DeskFolder `json:"detected"`
}

type DeskItem struct {
	Kind  string `json:"kind"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type DeskFolder struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Chats  int    `json:"chats"`
}

var (
	errProjectFolderExists  = errors.New("folder already exists and is not empty")
	errProjectFolderMissing = errors.New("folder not found")
	errProjectNotAFolder    = errors.New("path is not a folder")
	errProjectForbidden     = errors.New("folder must be in your home folder")
	errProjectBadFolder     = errors.New("folder must be an absolute path")
)

type projectStatsJSON struct {
	Chats      int   `json:"chats"`
	NeedsYou   int   `json:"needs_you"`
	Working    int   `json:"working"`
	LastActive int64 `json:"last_active"`
}

// projectJSON is the Project+ response shape: the project fields plus folder
// facts, the attachment root and session stats.
type projectJSON struct {
	projects.Project
	FolderInfo projects.FolderInfo `json:"folder_info"`
	AttachRoot string              `json:"attach_root"`
	Stats      projectStatsJSON    `json:"stats"`
}

type projectChatJSON struct {
	SessionID string `json:"session_id"`
	Agent     string `json:"agent"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at"`
	CreatedAt int64  `json:"created_at"`
	Project   string `json:"project"`
}

type projectAttachmentJSON struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}

type folderInfoJSON struct {
	projects.FolderInfo
	TakenBy string `json:"taken_by,omitempty"`
}

type projectCreateRequest struct {
	Mode         string                 `json:"mode"`
	Name         string                 `json:"name"`
	Folder       string                 `json:"folder,omitempty"`
	Description  string                 `json:"description,omitempty"`
	Icon         string                 `json:"icon,omitempty"`
	Color        string                 `json:"color,omitempty"`
	Lead         string                 `json:"lead,omitempty"`
	Members      []string               `json:"members,omitempty"`
	Instructions *projects.Instructions `json:"instructions,omitempty"`
	Sessions     []string               `json:"sessions,omitempty"`
}

type projectPatchRequest struct {
	Name                *string                `json:"name,omitempty"`
	Description         *string                `json:"description,omitempty"`
	Icon                *string                `json:"icon,omitempty"`
	Color               *string                `json:"color,omitempty"`
	Lead                *string                `json:"lead,omitempty"`
	Members             *[]string              `json:"members,omitempty"`
	Instructions        *projects.Instructions `json:"instructions,omitempty"`
	AttachmentsInFolder *bool                  `json:"attachments_in_folder,omitempty"`
	Pinned              *bool                  `json:"pinned,omitempty"`
	Archived            *bool                  `json:"archived,omitempty"`
	Folder              *string                `json:"folder,omitempty"`
}

type projectChatsLinkRequest struct {
	SessionIDs []string `json:"session_ids"`
}

type listProjectsResponse struct {
	Projects []projectJSON `json:"projects"`
}

type listProjectChatsResponse struct {
	Chats []projectChatJSON `json:"chats"`
}

type linkProjectChatsResponse struct {
	Linked int `json:"linked"`
}

type listProjectAttachmentsResponse struct {
	Files []projectAttachmentJSON `json:"files"`
}

type projectInstructionsJSON struct {
	File    string `json:"file"`
	Exists  bool   `json:"exists"`
	Text    string `json:"text"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
	SHA256  string `json:"sha256,omitempty"`
}

type projectInstructionsPutRequest struct {
	File            string `json:"file"`
	Text            string `json:"text"`
	ExpectedModTime int64  `json:"expected_mod_time"`
	ExpectedSHA256  string `json:"expected_sha256,omitempty"`
	ExpectedExists  *bool  `json:"expected_exists,omitempty"`
}

var (
	errProjectInstructionsFolderMissing = errors.New("project folder is missing")
	errProjectInstructionsTooLarge      = errors.New("instructions file is too large")
)

type projectGroupCreateRequest struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Members     []string `json:"members"`
}

type projectGroupJSON struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Lead        string   `json:"lead"`
	Members     []string `json:"members"`
	Chats       int      `json:"chats"`
}

type listProjectGroupsResponse struct {
	Groups []projectGroupJSON `json:"groups"`
}

type projectGroupCreatedResponse struct {
	Group   projectGroupJSON `json:"group"`
	Project projectJSON      `json:"project"`
}

// projectGroupDisplayNameMax is the longest default display name, matching the
// agents.<name>.display_name limit.
const projectGroupDisplayNameMax = 40

// registerProjectRoutes installs the project and agent-desk routes. Handle
// applies the owner cookie, host, origin and CSRF checks.
func (s *Server) registerProjectRoutes() {
	s.Handle("GET /v1/projects", http.HandlerFunc(s.handleListProjects))
	s.Handle("POST /v1/projects", http.HandlerFunc(s.handleCreateProject))
	s.Handle("GET /v1/projects/candidates", http.HandlerFunc(s.handleProjectCandidates))
	s.Handle("GET /v1/projects/folder-info", http.HandlerFunc(s.handleProjectFolderInfo))
	s.Handle("GET /v1/projects/{id}", http.HandlerFunc(s.handleGetProject))
	s.Handle("PATCH /v1/projects/{id}", http.HandlerFunc(s.handlePatchProject))
	s.Handle("DELETE /v1/projects/{id}", http.HandlerFunc(s.handleDeleteProject))
	s.Handle("GET /v1/projects/{id}/chats", http.HandlerFunc(s.handleListProjectChats))
	s.Handle("POST /v1/projects/{id}/chats/link", http.HandlerFunc(s.handleLinkProjectChats))
	s.Handle("GET /v1/projects/{id}/attachments", http.HandlerFunc(s.handleListProjectAttachments))
	s.Handle("GET /v1/projects/{id}/attachments/{path...}", http.HandlerFunc(s.handleGetProjectAttachment))
	s.Handle("GET /v1/projects/{id}/instructions", http.HandlerFunc(s.handleGetProjectInstructions))
	s.Handle("PUT /v1/projects/{id}/instructions", http.HandlerFunc(s.handlePutProjectInstructions))
	s.Handle("POST /v1/projects/{id}/groups", http.HandlerFunc(s.handleCreateProjectGroup))
	s.Handle("GET /v1/projects/{id}/groups", http.HandlerFunc(s.handleListProjectGroups))
	s.Handle("DELETE /v1/projects/{id}/groups/{name}", http.HandlerFunc(s.handleDeleteProjectGroup))
	s.registerDeskRoutes()
}

func (s *Server) projectBackendOrError(w http.ResponseWriter) ProjectBackend {
	if s.projectBackend != nil {
		return s.projectBackend
	}
	if port, ok := s.backend.(ProjectBackend); ok {
		return port
	}
	writeAPIError(w, http.StatusServiceUnavailable, "projects_unavailable", "projects are not available")
	return nil
}

func (s *Server) projectStoreOrError(w http.ResponseWriter) (ProjectBackend, *projects.Store) {
	port := s.projectBackendOrError(w)
	if port == nil {
		return nil, nil
	}
	store := port.ProjectStore()
	if store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "projects_unavailable", "projects are not available")
		return nil, nil
	}
	return port, store
}

func (s *Server) writeProjectError(w http.ResponseWriter, operation string, err error) {
	if writeProjectSendError(w, err) {
		return
	}
	switch {
	case errors.Is(err, projects.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "project_not_found", "project not found")
	case errors.Is(err, projects.ErrFolderTaken):
		writeAPIError(w, http.StatusConflict, "folder_taken", "folder is already linked to a project")
	case errors.Is(err, projects.ErrInvalid):
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, ErrUnknownAgent):
		writeAPIError(w, http.StatusBadRequest, "unknown_agent", "unknown agent")
	case errors.Is(err, errProjectFolderExists):
		writeAPIError(w, http.StatusConflict, "folder_exists", "folder already exists and is not empty")
	case errors.Is(err, errProjectFolderMissing):
		writeAPIError(w, http.StatusNotFound, "folder_not_found", "folder not found")
	case errors.Is(err, errProjectNotAFolder):
		writeAPIError(w, http.StatusBadRequest, "not_a_folder", "path is not a folder")
	case errors.Is(err, errProjectForbidden):
		writeAPIError(w, http.StatusForbidden, "forbidden", "folder must be in your home folder")
	case errors.Is(err, errProjectBadFolder):
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, core.ErrNotFound), errors.Is(err, ErrSessionNotFound):
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
	default:
		s.logger.Error("web: "+operation, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	list, err := store.List()
	if err != nil {
		s.writeProjectError(w, "list projects", err)
		return
	}
	archivedQuery := r.URL.Query().Get("archived")
	archivedOnly := archivedQuery == "1" || archivedQuery == "true"
	out := make([]projectJSON, 0, len(list))
	for _, p := range list {
		if archivedOnly {
			if p.ArchivedAt == 0 {
				continue
			}
		} else if p.ArchivedAt != 0 {
			continue
		}
		item, err := s.projectResponse(r.Context(), port, store, p)
		if err != nil {
			s.writeProjectError(w, "project response", err)
			return
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, listProjectsResponse{Projects: out})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	var body projectCreateRequest
	if !decodeJSONObject(w, r, projectBodyLimit, &body) {
		return
	}
	if body.Mode != "create" && body.Mode != "link" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "mode must be create or link")
		return
	}
	name := strings.TrimSpace(body.Name)
	p := projects.Project{
		Name:        name,
		Description: body.Description,
		Icon:        body.Icon,
		Color:       body.Color,
		Lead:        strings.TrimSpace(body.Lead),
		Linked:      body.Mode == "link",
	}
	if p.Icon == "" {
		p.Icon = "folder"
	}
	if p.Color == "" {
		p.Color = "gray"
	}
	if body.Instructions != nil {
		p.Instructions = *body.Instructions
	}
	if p.Instructions.Source == "" {
		p.Instructions.Source = "folder"
	}
	if p.Lead == "" {
		p.Lead = port.DefaultAgent()
	}
	if p.Lead == "" {
		writeAPIError(w, http.StatusBadRequest, "unknown_agent", "no agent to lead the project")
		return
	}
	if !port.AgentExists(p.Lead) {
		writeAPIError(w, http.StatusBadRequest, "unknown_agent", "unknown agent")
		return
	}
	members, ok := normalizeProjectMembers(port, p.Lead, body.Members)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "unknown_agent", "unknown agent")
		return
	}
	p.Members = members
	p.Groups = []string{}

	if body.Mode == "link" {
		folder, err := resolveProjectLinkFolder(body.Folder)
		if err != nil {
			s.writeProjectError(w, "link project folder", err)
			return
		}
		p.Folder = folder
		created, err := store.Create(p)
		if err != nil {
			s.writeProjectError(w, "link project", err)
			return
		}
		s.writeCreatedProject(w, r.Context(), port, store, created, body.Sessions)
		return
	}

	home, err := projectHomeDir()
	if err != nil {
		s.logger.Error("web: resolve home for project create", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	folder, err := resolveProjectCreateFolder(body.Folder, home, projects.Slug(name))
	if err != nil {
		s.writeProjectError(w, "create project folder", err)
		return
	}
	if err := checkProjectCreateFolder(folder); err != nil {
		s.writeProjectError(w, "check project folder", err)
		return
	}
	p.Folder = folder
	created, err := store.Create(p)
	if err != nil {
		s.writeProjectError(w, "create project", err)
		return
	}
	_, statErr := os.Stat(created.Folder)
	createdDir := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(created.Folder, 0o755); err != nil {
		_ = store.Delete(created.ID)
		s.logger.Error("web: create project folder", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !s.writeCreatedProject(w, r.Context(), port, store, created, body.Sessions) {
		if createdDir {
			_ = os.Remove(created.Folder)
		}
	}
}

func (s *Server) writeCreatedProject(w http.ResponseWriter, ctx context.Context, port ProjectBackend, store *projects.Store, created projects.Project, sessions []string) bool {
	ids := nonEmptySessionIDs(sessions)
	if len(ids) > 0 {
		if err := port.SetSessionsProject(ctx, ids, created.ID); err != nil {
			if delErr := store.Delete(created.ID); delErr != nil {
				s.logger.Error("web: rollback created project", "id", created.ID, "error", delErr)
			}
			s.writeProjectError(w, "link project session", err)
			return false
		}
	}
	s.writeProject(w, ctx, port, store, created, http.StatusCreated)
	return true
}

func nonEmptySessionIDs(raw []string) []string {
	ids := make([]string, 0, len(raw))
	for _, id := range raw {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Server) writeProject(w http.ResponseWriter, ctx context.Context, port ProjectBackend, store *projects.Store, p projects.Project, status int) {
	out, err := s.projectResponse(ctx, port, store, p)
	if err != nil {
		s.writeProjectError(w, "project response", err)
		return
	}
	writeJSON(w, status, out)
}

func visibleProjectSessions(sessions []core.SessionInfo) []core.SessionInfo {
	out := make([]core.SessionInfo, 0, len(sessions))
	for _, info := range sessions {
		if core.IsChatHiddenChannel(info.Channel) {
			continue
		}
		out = append(out, info)
	}
	return out
}

func (s *Server) projectResponse(ctx context.Context, port ProjectBackend, store *projects.Store, p projects.Project) (projectJSON, error) {
	sessions, err := port.ProjectSessions(ctx, p.ID)
	if err != nil {
		return projectJSON{}, err
	}
	sessions = visibleProjectSessions(sessions)
	stats := projectStatsJSON{Chats: len(sessions)}
	for _, info := range sessions {
		switch info.Status {
		case SessionStatusWaitingInput:
			stats.NeedsYou++
		case SessionStatusRunning:
			stats.Working++
		}
		if info.UpdatedAt > stats.LastActive {
			stats.LastActive = info.UpdatedAt
		}
	}
	if p.Members == nil {
		p.Members = []string{}
	}
	if p.Groups == nil {
		p.Groups = []string{}
	}
	return projectJSON{
		Project:    p,
		FolderInfo: projects.Inspect(p.Folder),
		AttachRoot: projects.AttachRoot(store, p),
		Stats:      stats,
	}, nil
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "get project", err)
		return
	}
	s.writeProject(w, r.Context(), port, store, p, http.StatusOK)
}

func (s *Server) handlePatchProject(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	id := r.PathValue("id")
	var body projectPatchRequest
	if !decodeJSONObject(w, r, projectBodyLimit, &body) {
		return
	}
	updated, err := store.Update(id, func(p *projects.Project) error {
		if body.Name != nil {
			p.Name = strings.TrimSpace(*body.Name)
		}
		if body.Description != nil {
			p.Description = *body.Description
		}
		if body.Icon != nil {
			p.Icon = *body.Icon
		}
		if body.Color != nil {
			p.Color = *body.Color
		}
		if body.AttachmentsInFolder != nil {
			p.AttachmentsInFolder = *body.AttachmentsInFolder
		}
		if body.Pinned != nil {
			p.Pinned = *body.Pinned
		}
		if body.Archived != nil {
			if *body.Archived {
				p.ArchivedAt = time.Now().Unix()
			} else {
				p.ArchivedAt = 0
			}
		}
		if body.Folder != nil {
			folder, err := resolveProjectLinkFolder(*body.Folder)
			if err != nil {
				return err
			}
			p.Folder = folder
		}
		if body.Instructions != nil {
			ins := *body.Instructions
			if ins.Source == "" {
				ins.Source = "folder"
			}
			p.Instructions = ins
		}
		if body.Lead != nil {
			lead := strings.TrimSpace(*body.Lead)
			if lead == "" {
				lead = port.DefaultAgent()
			}
			if lead != "" && !port.AgentExists(lead) {
				return ErrUnknownAgent
			}
			p.Lead = lead
			p.Members = removeProjectMember(p.Members, lead)
		}
		if body.Members != nil {
			members, ok := normalizeProjectMembers(port, p.Lead, *body.Members)
			if !ok {
				return ErrUnknownAgent
			}
			p.Members = members
		}
		if p.Members == nil {
			p.Members = []string{}
		}
		return nil
	})
	if err != nil {
		s.writeProjectError(w, "patch project", err)
		return
	}
	s.writeProject(w, r.Context(), port, store, updated, http.StatusOK)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := store.Get(id); err != nil {
		s.writeProjectError(w, "delete project", err)
		return
	}
	// Spec 99: reject project deletion while active orchestration tasks are unresolved.
	if svc := s.orchestrationBackend(); svc != nil {
		if blockers, err := svc.ProjectActiveBlockers(r.Context(), id); err == nil && len(blockers) > 0 {
			writeAPIErrorDetails(w, http.StatusConflict, "active_tasks_exist", "project has active unresolved tasks", blockers)
			return
		}
	}
	sessions, err := port.ProjectSessions(r.Context(), id)
	if err != nil {
		s.writeProjectError(w, "delete project sessions", err)
		return
	}
	ids := make([]string, 0, len(sessions))
	for _, info := range sessions {
		if info.ID != "" {
			ids = append(ids, info.ID)
		}
	}
	if len(ids) > 0 {
		if err := port.SetSessionsProject(r.Context(), ids, ""); err != nil {
			s.writeProjectError(w, "unlink project session", err)
			return
		}
	}
	if err := store.Delete(id); err != nil {
		if len(ids) > 0 {
			if restoreErr := port.SetSessionsProject(context.WithoutCancel(r.Context()), ids, id); restoreErr != nil {
				s.logger.Error("web: restore project sessions after failed delete", "id", id, "error", restoreErr)
			}
		}
		s.writeProjectError(w, "delete project", err)
		return
	}
	s.cleanupProjectEvidence(r.Context(), id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListProjectChats(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := store.Get(id); err != nil {
		s.writeProjectError(w, "list project chats", err)
		return
	}
	sessions, err := port.ProjectSessions(r.Context(), id)
	if err != nil {
		s.writeProjectError(w, "list project chats", err)
		return
	}
	sessions = visibleProjectSessions(sessions)
	chats := make([]projectChatJSON, 0, len(sessions))
	for _, info := range sessions {
		chats = append(chats, projectChatFromSession(info, id))
	}
	writeJSON(w, http.StatusOK, listProjectChatsResponse{Chats: chats})
}

func (s *Server) handleProjectCandidates(w http.ResponseWriter, r *http.Request) {
	port, _ := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("folder"))
	if raw == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "folder is required")
		return
	}
	folder, err := expandProjectHomePath(raw)
	if err != nil {
		s.logger.Error("web: expand project candidate folder", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !filepath.IsAbs(folder) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "folder must be an absolute path")
		return
	}
	folder = filepath.Clean(folder)
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = filepath.Clean(resolved)
	}
	sessions, err := port.FolderSessions(r.Context(), folder)
	if err != nil {
		s.writeProjectError(w, "project candidates", err)
		return
	}
	sessions = visibleProjectSessions(sessions)
	chats := make([]projectChatJSON, 0, len(sessions))
	for _, info := range sessions {
		chats = append(chats, projectChatFromSession(info, ""))
	}
	writeJSON(w, http.StatusOK, listProjectChatsResponse{Chats: chats})
}

func (s *Server) handleLinkProjectChats(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := store.Get(id); err != nil {
		s.writeProjectError(w, "link project chats", err)
		return
	}
	var body projectChatsLinkRequest
	if !decodeJSONObject(w, r, projectBodyLimit, &body) {
		return
	}
	ids := nonEmptySessionIDs(body.SessionIDs)
	if len(ids) > 0 {
		if err := port.SetSessionsProject(r.Context(), ids, id); err != nil {
			s.writeProjectError(w, "link project chat", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, linkProjectChatsResponse{Linked: len(ids)})
}

func (s *Server) handleListProjectAttachments(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "list project attachments", err)
		return
	}
	root := projects.AttachRoot(store, p)
	dir := filepath.Join(root, attach.Dir)
	files := make([]projectAttachmentJSON, 0)
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		files = append(files, projectAttachmentJSON{
			Path:    filepath.ToSlash(rel),
			Name:    info.Name(),
			Size:    info.Size(),
			ModTime: info.ModTime().UnixMilli(),
		})
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.Error("web: walk project attachments", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].ModTime != files[j].ModTime {
			return files[i].ModTime > files[j].ModTime
		}
		return files[i].Path < files[j].Path
	})
	writeJSON(w, http.StatusOK, listProjectAttachmentsResponse{Files: files})
}

func (s *Server) handleGetProjectAttachment(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "get project attachment", err)
		return
	}
	root := projects.AttachRoot(store, p)
	rel := attach.Dir + "/" + r.PathValue("path")
	abs, err := attach.Resolve(root, rel)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "attachment not found")
		return
	}
	file, err := os.Open(abs)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "attachment not found")
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeAPIError(w, http.StatusNotFound, "not_found", "attachment not found")
		return
	}
	mediaType := attachmentMediaType(file, info.Name())
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if inlineAttachment(mediaType) {
		w.Header().Set("Content-Disposition", "inline")
	} else {
		w.Header().Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func isProjectInstructionFile(name string) bool {
	for _, allowed := range projectInstructionFiles {
		if name == allowed {
			return true
		}
	}
	return false
}

func checkProjectInstructionFolder(folder string) error {
	info, err := os.Stat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return errProjectInstructionsFolderMissing
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errProjectInstructionsFolderMissing
	}
	return nil
}

func (s *Server) writeProjectInstructionsError(w http.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, errProjectInstructionsFolderMissing):
		writeAPIError(w, http.StatusConflict, "folder_missing", "project folder is missing")
	case errors.Is(err, errProjectInstructionsTooLarge):
		writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "instructions file is larger than 256 KB")
	default:
		s.logger.Error("web: "+operation, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func instructionsSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readProjectInstructions(folder string) (projectInstructionsJSON, error) {
	if err := checkProjectInstructionFolder(folder); err != nil {
		return projectInstructionsJSON{}, err
	}
	for _, name := range projectInstructionFiles {
		path := filepath.Join(folder, name)
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return projectInstructionsJSON{}, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > projectInstructionsLimit {
			return projectInstructionsJSON{}, errProjectInstructionsTooLarge
		}
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return projectInstructionsJSON{}, err
		}
		if len(data) > projectInstructionsLimit {
			return projectInstructionsJSON{}, errProjectInstructionsTooLarge
		}
		return projectInstructionsJSON{
			File:    name,
			Exists:  true,
			Text:    string(data),
			Size:    int64(len(data)),
			ModTime: info.ModTime().Unix(),
			SHA256:  instructionsSHA256(data),
		}, nil
	}
	return projectInstructionsJSON{File: projectInstructionFiles[0], Exists: false, Text: ""}, nil
}

func (s *Server) handleGetProjectInstructions(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "get project instructions", err)
		return
	}
	out, err := readProjectInstructions(p.Folder)
	if err != nil {
		s.writeProjectInstructionsError(w, "read project instructions", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutProjectInstructions(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "put project instructions", err)
		return
	}
	if p.ArchivedAt != 0 {
		writeAPIError(w, http.StatusConflict, "project_archived", "project is archived")
		return
	}
	var body projectInstructionsPutRequest
	if !decodeJSONObject(w, r, projectInstructionsBodyLimit, &body) {
		return
	}
	name := body.File
	if name == "" {
		name = projectInstructionFiles[0]
	}
	if !isProjectInstructionFile(name) {
		writeAPIError(w, http.StatusBadRequest, "invalid_file", "file must be AGENTS.md, CLAUDE.md or PROJECT.md")
		return
	}
	if len(body.Text) > projectInstructionsLimit {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "instructions file is larger than 256 KB")
		return
	}
	if err := checkProjectInstructionFolder(p.Folder); err != nil {
		s.writeProjectInstructionsError(w, "check project instructions folder", err)
		return
	}
	s.projectInstructionsMu.Lock()
	defer s.projectInstructionsMu.Unlock()

	target := filepath.Join(p.Folder, name)
	mode := fs.FileMode(0o644)
	info, statErr := os.Stat(target)
	exists := false
	switch {
	case statErr == nil:
		exists = true
	case errors.Is(statErr, os.ErrNotExist):
		exists = false
	default:
		s.writeProjectInstructionsError(w, "stat project instructions", statErr)
		return
	}
	if body.ExpectedExists != nil && *body.ExpectedExists != exists {
		writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
		return
	}
	if exists {
		if !info.Mode().IsRegular() {
			writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
			return
		}
		if body.ExpectedSHA256 == "" {
			writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
			return
		}
		if info.Size() > projectInstructionsLimit {
			writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
			return
		}
		current, err := os.ReadFile(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
				return
			}
			s.writeProjectInstructionsError(w, "read project instructions", err)
			return
		}
		if instructionsSHA256(current) != body.ExpectedSHA256 {
			writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
			return
		}
		mode = info.Mode().Perm()
	} else if body.ExpectedSHA256 != "" || body.ExpectedModTime > 0 {
		writeAPIError(w, http.StatusConflict, "stale_file", "file changed on disk")
		return
	}
	tmp, err := os.CreateTemp(p.Folder, ".lana-instructions-*")
	if err != nil {
		s.writeProjectInstructionsError(w, "create project instructions temp", err)
		return
	}
	tmpName := tmp.Name()
	removeTemp := true
	defer func() {
		if removeTemp {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(body.Text); err != nil {
		_ = tmp.Close()
		s.writeProjectInstructionsError(w, "write project instructions temp", err)
		return
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		s.writeProjectInstructionsError(w, "chmod project instructions temp", err)
		return
	}
	if err := tmp.Close(); err != nil {
		s.writeProjectInstructionsError(w, "close project instructions temp", err)
		return
	}
	if err := os.Rename(tmpName, target); err != nil {
		s.writeProjectInstructionsError(w, "rename project instructions", err)
		return
	}
	removeTemp = false
	info, err = os.Stat(target)
	if err != nil {
		s.writeProjectInstructionsError(w, "stat written project instructions", err)
		return
	}
	writeJSON(w, http.StatusOK, projectInstructionsJSON{
		File:    name,
		Exists:  true,
		Text:    body.Text,
		Size:    int64(len(body.Text)),
		ModTime: info.ModTime().Unix(),
		SHA256:  instructionsSHA256([]byte(body.Text)),
	})
}

func (s *Server) handleProjectFolderInfo(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("folder"))
	if raw == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "folder is required")
		return
	}
	folder, err := expandProjectHomePath(raw)
	if err != nil {
		s.logger.Error("web: expand project folder info path", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !filepath.IsAbs(folder) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "folder must be an absolute path")
		return
	}
	folder = filepath.Clean(folder)
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = filepath.Clean(resolved)
	}
	out := folderInfoJSON{FolderInfo: projects.Inspect(folder)}
	if taken, ok := store.ByFolder(folder); ok {
		out.TakenBy = taken.ID
	}
	writeJSON(w, http.StatusOK, out)
}

// projectTeamDocument reads the current [teams.*] and [agents.*] name maps.
// A missing config file yields an empty document; team writes report the
// missing file themselves.
func (s *Server) projectTeamDocument(ctx context.Context, store ConfigStore) (teamDocument, error) {
	file, err := store.ConfigFile(ctx)
	if err != nil {
		return teamDocument{}, err
	}
	if !file.Exists {
		return teamDocument{}, nil
	}
	return parseTeamDocument(file.Raw)
}

func (s *Server) handleListProjectGroups(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	configStore := s.configStoreOrError(w)
	if configStore == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "list project groups", err)
		return
	}
	document, err := s.projectTeamDocument(r.Context(), configStore)
	if err != nil {
		s.writeTeamConfigError(w, "list project groups", err)
		return
	}
	sessions, err := port.ProjectSessions(r.Context(), p.ID)
	if err != nil {
		s.writeProjectError(w, "list project groups", err)
		return
	}
	sessions = visibleProjectSessions(sessions)
	groups := make([]projectGroupJSON, 0, len(p.Groups))
	for _, name := range p.Groups {
		table, ok := document.Teams[name]
		if !ok {
			continue
		}
		record := teamRecordFromMap(table)
		chats := 0
		for _, info := range sessions {
			if info.ParentSessionID == "" && info.Agent == name {
				chats++
			}
		}
		groups = append(groups, projectGroupFromRecord(name, record, chats))
	}
	writeJSON(w, http.StatusOK, listProjectGroupsResponse{Groups: groups})
}

func (s *Server) handleCreateProjectGroup(w http.ResponseWriter, r *http.Request) {
	port, store := s.projectStoreOrError(w)
	if port == nil {
		return
	}
	configStore := s.configStoreOrError(w)
	if configStore == nil {
		return
	}
	p, err := store.Get(r.PathValue("id"))
	if err != nil {
		s.writeProjectError(w, "create project group", err)
		return
	}
	var body projectGroupCreateRequest
	if !decodeJSONObject(w, r, projectBodyLimit, &body) {
		return
	}

	members := normalizeProjectGroupMembers(body.Members)
	if p.ArchivedAt != 0 {
		writeProjectSendError(w, ErrProjectArchived)
		return
	}
	for _, name := range members {
		if !p.HasAgent(name) {
			writeAPIError(w, http.StatusBadRequest, "not_in_project", "agent is not in this project")
			return
		}
	}
	if len(members) < 2 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "a group needs at least 2 members")
		return
	}
	lead, others := splitProjectGroupMembers(p.Lead, members)

	explicitName := strings.TrimSpace(body.Name)
	if explicitName != "" && !teamNameRE.MatchString(explicitName) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "name must match [a-z][a-z0-9_-]{0,31}")
		return
	}
	document, err := s.projectTeamDocument(r.Context(), configStore)
	if err != nil {
		s.writeTeamConfigError(w, "create project group", err)
		return
	}
	var name string
	if explicitName != "" {
		if projectGroupNameTaken(document, p, explicitName) {
			writeTeamNameTaken(w)
			return
		}
		name = explicitName
	} else {
		base := defaultProjectGroupName(p.ID)
		for n := 1; n <= 1000; n++ {
			candidate := projectGroupNameCandidate(base, n)
			if !projectGroupNameTaken(document, p, candidate) {
				name = candidate
				break
			}
		}
		if name == "" {
			writeTeamNameTaken(w)
			return
		}
	}

	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = projectGroupDefaultDisplayName(p.Name)
	}
	record := teamRecord{
		Lead:        lead,
		Members:     others,
		DisplayName: displayName,
		Mode:        core.TeamModeGroup,
	}
	if _, err := s.createTeamConfig(r.Context(), configStore, name, record, ""); err != nil {
		s.writeTeamConfigError(w, "create project group", err)
		return
	}
	updated, err := store.Update(p.ID, func(p *projects.Project) error {
		// The roster may have changed while the team config was saved.
		if p.ArchivedAt != 0 {
			return ErrProjectArchived
		}
		for _, member := range members {
			if !p.HasAgent(member) {
				return ErrNotInProject
			}
		}
		if !containsString(p.Groups, name) {
			p.Groups = append(p.Groups, name)
		}
		return nil
	})
	if err != nil {
		_, _ = s.deleteTeamConfig(r.Context(), configStore, name, "")
		s.writeProjectError(w, "update project groups", err)
		return
	}
	sessions, err := port.ProjectSessions(r.Context(), p.ID)
	if err != nil {
		s.writeProjectError(w, "create project group", err)
		return
	}
	sessions = visibleProjectSessions(sessions)
	chats := 0
	for _, info := range sessions {
		if info.ParentSessionID == "" && info.Agent == name {
			chats++
		}
	}
	responseProject, err := s.projectResponse(r.Context(), port, store, updated)
	if err != nil {
		s.writeProjectError(w, "project response", err)
		return
	}
	writeJSON(w, http.StatusCreated, projectGroupCreatedResponse{
		Group:   projectGroupFromRecord(name, record, chats),
		Project: responseProject,
	})
}

func (s *Server) handleDeleteProjectGroup(w http.ResponseWriter, r *http.Request) {
	_, store := s.projectStoreOrError(w)
	if store == nil {
		return
	}
	configStore := s.configStoreOrError(w)
	if configStore == nil {
		return
	}
	id := r.PathValue("id")
	name := r.PathValue("name")
	p, err := store.Get(id)
	if err != nil {
		s.writeProjectError(w, "delete project group", err)
		return
	}
	if !containsString(p.Groups, name) {
		writeAPIError(w, http.StatusNotFound, "not_found", "group is not in this project")
		return
	}
	if _, err := s.deleteTeamConfig(r.Context(), configStore, name, ""); err != nil && !errors.Is(err, errTeamNotConfigured) {
		s.writeTeamConfigError(w, "delete project group", err)
		return
	}
	if _, err := store.Update(id, func(p *projects.Project) error {
		p.Groups = removeProjectGroup(p.Groups, name)
		return nil
	}); err != nil {
		s.writeProjectError(w, "delete project group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func projectGroupFromRecord(name string, record teamRecord, chats int) projectGroupJSON {
	members := make([]string, 0, len(record.Members)+1)
	if record.Lead != "" {
		members = append(members, record.Lead)
	}
	for _, member := range record.Members {
		if member != record.Lead {
			members = append(members, member)
		}
	}
	return projectGroupJSON{
		Name:        name,
		DisplayName: record.DisplayName,
		Lead:        record.Lead,
		Members:     members,
		Chats:       chats,
	}
}

func normalizeProjectGroupMembers(raw []string) []string {
	members := make([]string, 0, len(raw))
	for _, name := range raw {
		name = strings.TrimSpace(name)
		if name == "" || containsString(members, name) {
			continue
		}
		members = append(members, name)
	}
	return members
}

func splitProjectGroupMembers(projectLead string, members []string) (string, []string) {
	lead := members[0]
	if projectLead != "" && containsString(members, projectLead) {
		lead = projectLead
	}
	others := make([]string, 0, len(members)-1)
	for _, member := range members {
		if member != lead {
			others = append(others, member)
		}
	}
	return lead, others
}

func projectGroupNameTaken(document teamDocument, p projects.Project, name string) bool {
	if _, exists := document.Teams[name]; exists {
		return true
	}
	if _, exists := document.Agents[name]; exists {
		return true
	}
	return containsString(p.Groups, name)
}

func defaultProjectGroupName(projectID string) string {
	base := projects.Slug(projectID + "-team")
	if len(base) > 32 {
		base = base[:32]
	}
	base = strings.Trim(base, "-")
	if base == "" {
		base = "team"
	}
	if base[0] < 'a' || base[0] > 'z' {
		base = "p-" + base
		if len(base) > 32 {
			base = base[:32]
		}
		base = strings.TrimRight(base, "-")
	}
	if !teamNameRE.MatchString(base) {
		base = "team"
	}
	return base
}

func projectGroupNameCandidate(base string, n int) string {
	if n <= 1 {
		return base
	}
	suffix := "-" + strconv.Itoa(n)
	maxBase := 32 - len(suffix)
	if maxBase < 1 {
		maxBase = 1
	}
	trimmed := base
	if len(trimmed) > maxBase {
		trimmed = trimmed[:maxBase]
	}
	trimmed = strings.TrimRight(trimmed, "-")
	if trimmed == "" {
		trimmed = "team"
	}
	return trimmed + suffix
}

func projectGroupDefaultDisplayName(projectName string) string {
	text := strings.TrimSpace(projectName + " team")
	runes := []rune(text)
	if len(runes) > projectGroupDisplayNameMax {
		text = strings.TrimSpace(string(runes[:projectGroupDisplayNameMax]))
	}
	return text
}

func removeProjectGroup(groups []string, name string) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		if group != name {
			out = append(out, group)
		}
	}
	return out
}

func projectChatFromSession(info core.SessionInfo, project string) projectChatJSON {
	return projectChatJSON{
		SessionID: info.ID,
		Agent:     info.Agent,
		Title:     info.Title,
		Status:    info.Status,
		UpdatedAt: info.UpdatedAt,
		CreatedAt: info.CreatedAt,
		Project:   project,
	}
}

func normalizeProjectMembers(port ProjectBackend, lead string, raw []string) ([]string, bool) {
	members := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, name := range raw {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !port.AgentExists(name) {
			return nil, false
		}
		if name == lead || seen[name] {
			continue
		}
		seen[name] = true
		members = append(members, name)
	}
	return members, true
}

func removeProjectMember(members []string, name string) []string {
	out := make([]string, 0, len(members))
	for _, member := range members {
		if member != name {
			out = append(out, member)
		}
	}
	return out
}

func projectHomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home = filepath.Clean(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = filepath.Clean(resolved)
	}
	return home, nil
}

func expandProjectHomePath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if raw == "~" {
			return filepath.Clean(home), nil
		}
		raw = filepath.Join(home, raw[2:])
	}
	return filepath.Clean(raw), nil
}

func resolveProjectCreateFolder(raw, home, slug string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return filepath.Join(home, "Lana Projects", slug), nil
	}
	expanded, err := expandProjectHomePath(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if expanded == "" || !filepath.IsAbs(expanded) {
		return "", errProjectBadFolder
	}
	return resolveProjectSymlinks(expanded), nil
}

func resolveProjectSymlinks(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolveProjectSymlinks(parent), filepath.Base(path))
}

func checkProjectCreateFolder(folder string) error {
	info, err := os.Stat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errProjectFolderExists
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return errProjectFolderExists
	}
	return nil
}

func resolveProjectLinkFolder(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errProjectFolderMissing
	}
	expanded, err := expandProjectHomePath(raw)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", errProjectBadFolder
	}
	info, err := os.Stat(expanded)
	if errors.Is(err, os.ErrNotExist) {
		return "", errProjectFolderMissing
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errProjectNotAFolder
	}
	resolved, err := filepath.EvalSymlinks(expanded)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errProjectFolderMissing
		}
		return "", err
	}
	resolved = filepath.Clean(resolved)
	home, err := projectHomeDir()
	if err != nil {
		return "", err
	}
	if !projectPathWithin(home, resolved) {
		return "", errProjectForbidden
	}
	return resolved, nil
}

func projectPathWithin(home, path string) bool {
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
