package web

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// desktopClipboardLimit bounds the body: JSON may escape a character to six
// bytes, and the Workbench copies at most 1 MiB.
const desktopClipboardLimit = 6<<20 + 1024

func (s *Server) registerDesktopRoutes() {
	s.Handle("POST /v1/desktop/clipboard", s.refuseRemote(http.HandlerFunc(s.handleDesktopClipboard)))
}

// handleDesktopClipboard puts text on the clipboard of this laptop. The macOS
// app asks for it when WebKit refuses a copy that a terminal program made (OSC
// 52), since that does not come from a key or a click. Linked laptops cannot
// reach it: the peer allowlist has no desktop routes.
func (s *Server) handleDesktopClipboard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decodeJSONObject(w, r, desktopClipboardLimit, &body) {
		return
	}
	if body.Text == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "text is required")
		return
	}
	write := s.writeClipboard
	if write == nil {
		if runtime.GOOS != "darwin" {
			writeAPIError(w, http.StatusNotImplemented, "unsupported", "the clipboard is only supported on macOS")
			return
		}
		write = pbcopy
	}
	if err := write(r.Context(), body.Text); err != nil {
		s.logger.Warn("web: desktop clipboard", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pbcopy(ctx context.Context, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pbcopy")
	// launchd starts the daemon without a locale, and pbcopy then reads
	// the text as Mac Roman.
	cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
