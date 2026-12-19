package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/projects"
)

// projectBodyLimit is the largest accepted POST/PATCH project body.
const projectBodyLimit = 64 << 10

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
	if err := os.MkdirAll(created.Folder, 0o755); err != nil {
		_ = store.Delete(created.ID)
		s.logger.Error("web: create project folder", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	s.writeCreatedProject(w, r.Context(), port, store, created, body.Sessions)
}

func (s *Server) writeCreatedProject(w http.ResponseWriter, ctx context.Context, port ProjectBackend, store *projects.Store, created projects.Project, sessions []string) {
	for _, sessionID := range sessions {
		if sessionID == "" {
			continue
		}
		if err := port.SetSessionProject(ctx, sessionID, created.ID); err != nil {
			s.writeProjectError(w, "link project session", err)
			return
		}
	}
	s.writeProject(w, ctx, port, store, created, http.StatusCreated)
}

func (s *Server) writeProject(w http.ResponseWriter, ctx context.Context, port ProjectBackend, store *projects.Store, p projects.Project, status int) {
	out, err := s.projectResponse(ctx, port, store, p)
	if err != nil {
		s.writeProjectError(w, "project response", err)
		return
	}
	writeJSON(w, status, out)
}

func (s *Server) projectResponse(ctx context.Context, port ProjectBackend, store *projects.Store, p projects.Project) (projectJSON, error) {
	sessions, err := port.ProjectSessions(ctx, p.ID)
	if err != nil {
		return projectJSON{}, err
	}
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
	sessions, err := port.ProjectSessions(r.Context(), id)
	if err != nil {
		s.writeProjectError(w, "delete project sessions", err)
		return
	}
	for _, info := range sessions {
		if err := port.SetSessionProject(r.Context(), info.ID, ""); err != nil {
			s.writeProjectError(w, "unlink project session", err)
			return
		}
	}
	if err := store.Delete(id); err != nil {
		s.writeProjectError(w, "delete project", err)
		return
	}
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
	linked := 0
	for _, sessionID := range body.SessionIDs {
		if sessionID == "" {
			continue
		}
		if err := port.SetSessionProject(r.Context(), sessionID, id); err != nil {
			s.writeProjectError(w, "link project chat", err)
			return
		}
		linked++
	}
	writeJSON(w, http.StatusOK, linkProjectChatsResponse{Linked: linked})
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
