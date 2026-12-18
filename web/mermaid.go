package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/mermaid"
)

const maxMermaidBody = 512 << 10

// registerMermaidRoutes installs POST /v1/render/mermaid through Handle so the
// Host, Origin, cookie, and CSRF checks apply.
func (s *Server) registerMermaidRoutes() {
	s.Handle("POST /v1/render/mermaid", http.HandlerFunc(s.handleRenderMermaid))
}

func (s *Server) mermaidRenderer() *mermaid.Renderer {
	s.mermaidOnce.Do(func() {
		s.mermaid = mermaid.NewRenderer()
	})
	return s.mermaid
}

func (s *Server) handleRenderMermaid(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string `json:"source"`
		Theme  string `json:"theme"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMermaidBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		if isMaxBytesError(err) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "bad_request", "request body must be a JSON object with source and theme")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if isMaxBytesError(err) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "bad_request", "request body must contain one JSON object")
		return
	}
	if strings.TrimSpace(body.Source) == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "source is required")
		return
	}
	theme := body.Theme
	if theme == "" {
		theme = mermaid.ThemeLight
	}
	if theme != mermaid.ThemeLight && theme != mermaid.ThemeDark {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "theme must be light or dark")
		return
	}
	result, err := s.mermaidRenderer().Render(r.Context(), body.Source, theme)
	if err != nil {
		var syntax *mermaid.SyntaxError
		switch {
		case errors.Is(err, mermaid.ErrTooLarge):
			writeAPIError(w, http.StatusRequestEntityTooLarge, "too_large", "mermaid source is too large")
		case errors.As(err, &syntax):
			message := syntax.Message
			if message == "" {
				message = "mermaid syntax error"
			}
			writeAPIError(w, http.StatusUnprocessableEntity, "mermaid_syntax", message)
		case errors.Is(err, mermaid.ErrTimeout), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			writeAPIError(w, http.StatusGatewayTimeout, "timeout", "mermaid render timed out")
		default:
			s.logger.Error("web: render mermaid", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func isMaxBytesError(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}
