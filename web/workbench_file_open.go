package web

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/workbench/preview"
)

// workbenchFileOpenBody is the POST /v1/workbench/file/open body: path is an
// absolute file or folder path; mode is "open" (default OS app) or "reveal"
// (select in Finder).
type workbenchFileOpenBody struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

// handleWorkbenchFileOpen opens a local file with its default desktop app or
// reveals it in Finder (macOS only, refused for remote browsers).
func (s *Server) handleWorkbenchFileOpen(w http.ResponseWriter, r *http.Request) {
	if s.workbenchOrError(w) == nil {
		return
	}
	var body workbenchFileOpenBody
	if !decodeJSONObject(w, r, workbenchBodyLimit, &body) {
		return
	}
	rawPath := strings.TrimSpace(body.Path)
	if rawPath == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path is required")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode == "" {
		mode = "open"
	}
	if mode != "open" && mode != "reveal" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "mode must be open or reveal")
		return
	}
	if runtime.GOOS != "darwin" {
		writeAPIError(w, http.StatusNotImplemented, "unsupported", "opening files on desktop is only supported on macOS")
		return
	}
	expanded := preview.ExpandHome(rawPath, s.previewHomeDir())
	if !filepath.IsAbs(expanded) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path must be absolute")
		return
	}
	resolved := preview.Resolve(expanded)
	policy := preview.NewPolicy(s.previewHomeDir(), s.previewTempDirs())
	if !policy.Allowed(resolved) || policy.Refused(resolved) {
		writeAPIError(w, http.StatusForbidden, "forbidden_path", "the path is not allowed")
		return
	}
	if _, err := os.Stat(resolved); err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	reveal := mode == "reveal"
	if err := s.openDesktopPath(r.Context(), resolved, reveal); err != nil {
		s.logger.Warn("web: workbench file open", "path", resolved, "reveal", reveal, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	s.logger.Info("web: workbench file open", "path", resolved, "reveal", reveal)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) openDesktopPath(ctx context.Context, abs string, reveal bool) error {
	if s.openDesktopFile != nil {
		return s.openDesktopFile(ctx, abs, reveal)
	}
	if reveal {
		return exec.CommandContext(ctx, "open", "-R", abs).Run()
	}
	return exec.CommandContext(ctx, "open", abs).Run()
}
