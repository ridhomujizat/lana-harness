package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/preview"
)

// workbenchFolderLimit caps the folder entries of one listing (REQ-WNS-010).
const workbenchFolderLimit = 500

// workbenchRecentLimit caps the recent folders kept on disk (REQ-WNS-020).
const workbenchRecentLimit = 30

// workbenchFolderBodyLimit bounds the recent-folder POST body.
const workbenchFolderBodyLimit = 4 << 10

// workbenchFolderEntry is one folder row of GET /v1/workbench/folders.
type workbenchFolderEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Git    bool   `json:"git"`
	Branch string `json:"branch"`
}

// workbenchFoldersResponse is the GET /v1/workbench/folders answer
// (REQ-WNS-010).
type workbenchFoldersResponse struct {
	Path      string                 `json:"path"`
	Display   string                 `json:"display"`
	Parent    string                 `json:"parent"`
	Branch    string                 `json:"branch"`
	Entries   []workbenchFolderEntry `json:"entries"`
	Truncated bool                   `json:"truncated"`
}

// workbenchRecentFolder is one row of the recent-folders answer
// (REQ-WNS-020).
type workbenchRecentFolder struct {
	Path    string `json:"path"`
	Display string `json:"display"`
	UsedAt  string `json:"used_at"`
	Git     bool   `json:"git"`
	Branch  string `json:"branch"`
}

// workbenchRecentFoldersResponse is the GET, POST and DELETE answer of the
// recent-folders routes.
type workbenchRecentFoldersResponse struct {
	Folders []workbenchRecentFolder `json:"folders"`
}

// recentFolderEntry is one stored recent folder.
type recentFolderEntry struct {
	Path   string `json:"path"`
	UsedAt string `json:"used_at"`
}

// recentFoldersDocument is the content of recent-folders.json.
type recentFoldersDocument struct {
	Folders []recentFolderEntry `json:"folders"`
}

// folderResolveError is a folder path validation failure.
type folderResolveError struct {
	status  int
	code    string
	message string
}

// registerWorkbenchFolderRoutes registers the folder and recent-folder routes
// of spec 91 REQ-WNS-010, REQ-WNS-011 and REQ-WNS-020. They go through Handle,
// so the host, origin, cookie and CSRF checks apply like the other
// /v1/workbench routes.
func (s *Server) registerWorkbenchFolderRoutes() {
	s.Handle("GET /v1/workbench/folders", http.HandlerFunc(s.handleWorkbenchFoldersList))
	s.Handle("GET /v1/workbench/folders/recent", http.HandlerFunc(s.handleWorkbenchFoldersRecentList))
	s.Handle("POST /v1/workbench/folders/recent", http.HandlerFunc(s.handleWorkbenchFoldersRecentAdd))
	s.Handle("DELETE /v1/workbench/folders/recent", http.HandlerFunc(s.handleWorkbenchFoldersRecentDelete))
}

// resolvedPreviewHome is the preview home folder with its symlinks resolved,
// so path comparisons match on macOS /var and /private/var.
func (s *Server) resolvedPreviewHome() (string, bool) {
	home := s.previewHomeDir()
	if home == "" {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", false
	}
	return filepath.Clean(resolved), true
}

// withinWorkbenchHome reports whether path is home or inside it.
func withinWorkbenchHome(home, path string) bool {
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// workbenchFolderDisplay renders path as "~" at home or "~/rel" inside it.
func workbenchFolderDisplay(home, path string) string {
	if path == home {
		return "~"
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return "~/" + filepath.ToSlash(rel)
}

// resolveWorkbenchFolder validates a folder path of REQ-WNS-010: "~" and
// "~/..." expand to home, a relative path is 400, a missing path or a file is
// 404, and a path outside home is 403. allowDefault makes an empty path mean
// "~"; the recent POST passes false.
func (s *Server) resolveWorkbenchFolder(raw string, allowDefault bool) (home, path string, failure *folderResolveError) {
	home, ok := s.resolvedPreviewHome()
	if !ok {
		return "", "", &folderResolveError{http.StatusNotFound, "not_found", "no such folder"}
	}
	if raw == "" {
		if !allowDefault {
			return "", "", &folderResolveError{http.StatusBadRequest, "bad_request", "path is required"}
		}
		raw = "~"
	}
	var expanded string
	switch {
	case raw == "~" || strings.HasPrefix(raw, "~/"):
		expanded = preview.ExpandHome(raw, home)
	case strings.HasPrefix(raw, "/"):
		expanded = raw
	default:
		return "", "", &folderResolveError{http.StatusBadRequest, "bad_request", "path must be absolute or start with ~"}
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(expanded))
	if err != nil {
		return "", "", &folderResolveError{http.StatusNotFound, "not_found", "no such folder"}
	}
	resolved = filepath.Clean(resolved)
	if !withinWorkbenchHome(home, resolved) {
		return "", "", &folderResolveError{http.StatusForbidden, "forbidden", "path is outside the home folder"}
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", "", &folderResolveError{http.StatusNotFound, "not_found", "no such folder"}
	}
	return home, resolved, nil
}

// workbenchGitInfo reports whether dir is a git repo and its HEAD branch
// (REQ-WNS-011). It reads .git and HEAD directly and never runs git. A .git
// folder or a worktree's .git file counts; a missing or unreadable HEAD leaves
// the branch empty.
func workbenchGitInfo(dir string) (bool, string) {
	gitPath := filepath.Join(dir, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return false, ""
	}
	gitDir := gitPath
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return true, ""
		}
		data, err := os.ReadFile(gitPath)
		if err != nil {
			return true, ""
		}
		line := strings.TrimSpace(string(data))
		const prefix = "gitdir:"
		if !strings.HasPrefix(line, prefix) {
			return true, ""
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		if target == "" {
			return true, ""
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		gitDir = filepath.Clean(target)
	}
	return true, readWorkbenchGitBranch(filepath.Join(gitDir, "HEAD"))
}

// readWorkbenchGitBranch reads a git HEAD file (REQ-WNS-011): a ref gives its
// branch name, a detached 40-hex hash gives its first 7 characters, anything
// else gives "".
func readWorkbenchGitBranch(headPath string) string {
	data, err := os.ReadFile(headPath)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	const refPrefix = "ref: refs/heads/"
	if strings.HasPrefix(line, refPrefix) {
		return strings.TrimSpace(strings.TrimPrefix(line, refPrefix))
	}
	if isGitHash40(line) {
		return line[:7]
	}
	return ""
}

// isGitHash40 reports whether value is a 40-character hex hash.
func isGitHash40(value string) bool {
	if len(value) != 40 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// workbenchFolderEntries lists the sub-folders of dir (REQ-WNS-010). Symlinks
// to folders count because os.Stat follows them; hidden names and files are
// skipped; entries sort by lower-cased name then name; more than 500 entries
// are cut and truncated is true.
func workbenchFolderEntries(dir string) ([]workbenchFolderEntry, bool) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return []workbenchFolderEntry{}, false
	}
	entries := make([]workbenchFolderEntry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		child := filepath.Join(dir, name)
		info, err := os.Stat(child)
		if err != nil || !info.IsDir() {
			continue
		}
		git, branch := workbenchGitInfo(child)
		entries = append(entries, workbenchFolderEntry{
			Name:   name,
			Path:   child,
			Git:    git,
			Branch: branch,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		left, right := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if left != right {
			return left < right
		}
		return entries[i].Name < entries[j].Name
	})
	if len(entries) > workbenchFolderLimit {
		return entries[:workbenchFolderLimit], true
	}
	return entries, false
}

// handleWorkbenchFoldersList answers GET /v1/workbench/folders (REQ-WNS-010).
func (s *Server) handleWorkbenchFoldersList(w http.ResponseWriter, r *http.Request) {
	home, path, failure := s.resolveWorkbenchFolder(r.URL.Query().Get("path"), true)
	if failure != nil {
		writeAPIError(w, failure.status, failure.code, failure.message)
		return
	}
	_, branch := workbenchGitInfo(path)
	parent := ""
	if path != home {
		parent = filepath.Dir(path)
	}
	entries, truncated := workbenchFolderEntries(path)
	writeJSON(w, http.StatusOK, workbenchFoldersResponse{
		Path:      path,
		Display:   workbenchFolderDisplay(home, path),
		Parent:    parent,
		Branch:    branch,
		Entries:   entries,
		Truncated: truncated,
	})
}

// recentFoldersPath is the recent folders file:
// <LANA_HOME>/workbench/recent-folders.json.
func (s *Server) recentFoldersPath() string {
	if s.cfg.Home == "" {
		return ""
	}
	return filepath.Join(s.cfg.Home, "workbench", "recent-folders.json")
}

// loadRecentFolders reads the recent folders. A missing or corrupt file is
// an empty list. It never rewrites the file.
func (s *Server) loadRecentFolders() []recentFolderEntry {
	path := s.recentFoldersPath()
	if path == "" {
		return []recentFolderEntry{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return []recentFolderEntry{}
	}
	var doc recentFoldersDocument
	if err := json.Unmarshal(data, &doc); err != nil || doc.Folders == nil {
		return []recentFolderEntry{}
	}
	return doc.Folders
}

// saveRecentFolders writes the recent folders list, creating the workbench
// folder 0700 and the file 0600 with a trailing newline.
func (s *Server) saveRecentFolders(list []recentFolderEntry) error {
	path := s.recentFoldersPath()
	if path == "" {
		return nil
	}
	if list == nil {
		list = []recentFolderEntry{}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(recentFoldersDocument{Folders: list})
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// workbenchRecentFoldersResponseOf builds the recent-folders answer, leaving
// out paths that are no longer directories (REQ-WNS-020).
func workbenchRecentFoldersResponseOf(home string, list []recentFolderEntry) workbenchRecentFoldersResponse {
	folders := make([]workbenchRecentFolder, 0, len(list))
	for _, item := range list {
		if item.Path == "" {
			continue
		}
		info, err := os.Stat(item.Path)
		if err != nil || !info.IsDir() {
			continue
		}
		git, branch := workbenchGitInfo(item.Path)
		folders = append(folders, workbenchRecentFolder{
			Path:    item.Path,
			Display: workbenchFolderDisplay(home, item.Path),
			UsedAt:  item.UsedAt,
			Git:     git,
			Branch:  branch,
		})
	}
	return workbenchRecentFoldersResponse{Folders: folders}
}

// handleWorkbenchFoldersRecentList answers GET /v1/workbench/folders/recent
// (REQ-WNS-020). It reads the file and never rewrites it.
func (s *Server) handleWorkbenchFoldersRecentList(w http.ResponseWriter, r *http.Request) {
	home := s.previewHomeDir()
	if resolved, ok := s.resolvedPreviewHome(); ok {
		home = resolved
	}
	writeJSON(w, http.StatusOK, workbenchRecentFoldersResponseOf(home, s.loadRecentFolders()))
}

// handleWorkbenchFoldersRecentAdd answers POST /v1/workbench/folders/recent
// (REQ-WNS-020): it validates the path like the listing, moves it to the front
// with the current time, drops duplicates, keeps at most 30 and saves.
func (s *Server) handleWorkbenchFoldersRecentAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !decodeJSONObject(w, r, workbenchFolderBodyLimit, &body) {
		return
	}
	home, resolved, failure := s.resolveWorkbenchFolder(body.Path, false)
	if failure != nil {
		writeAPIError(w, failure.status, failure.code, failure.message)
		return
	}
	list := s.loadRecentFolders()
	updated := make([]recentFolderEntry, 0, workbenchRecentLimit)
	updated = append(updated, recentFolderEntry{
		Path:   resolved,
		UsedAt: s.nowTime().UTC().Format(time.RFC3339),
	})
	for _, item := range list {
		if item.Path == resolved {
			continue
		}
		if len(updated) >= workbenchRecentLimit {
			break
		}
		updated = append(updated, item)
	}
	if err := s.saveRecentFolders(updated); err != nil {
		s.logger.Error("web: save recent folders", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, workbenchRecentFoldersResponseOf(home, updated))
}

// handleWorkbenchFoldersRecentDelete answers DELETE /v1/workbench/folders/recent
// (REQ-WNS-020): it clears the list and answers the empty recent list.
func (s *Server) handleWorkbenchFoldersRecentDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.saveRecentFolders([]recentFolderEntry{}); err != nil {
		s.logger.Error("web: clear recent folders", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, workbenchRecentFoldersResponse{Folders: []workbenchRecentFolder{}})
}
