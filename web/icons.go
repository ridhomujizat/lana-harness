package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg" // decoders of the accepted icon formats
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ridhomujizat/lana-harness/internal/projects"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// Uploaded icons (spec 100): one store of small pictures that projects,
// Workbench spaces and agent avatars name as "img:<id>". The id is the hash of
// the content, so the same picture is kept once and never changes.

const (
	// iconBodyLimit is the largest accepted icon. The web UI scales a picture
	// down before it sends it.
	iconBodyLimit = 512 << 10
	// iconMaxSide is the largest accepted width or height in pixels.
	iconMaxSide = 1024
)

type iconResponse struct {
	// Icon is the value to store in an icon field, "img:<id>".
	Icon string `json:"icon"`
}

func (s *Server) registerIconRoutes() {
	s.Handle("POST /v1/icons", http.HandlerFunc(s.handleUploadIcon))
	s.Handle("GET /v1/icons/{id}", http.HandlerFunc(s.handleGetIcon))
}

// iconFile returns the path of an uploaded icon, "" when the id or the home
// folder is not usable.
func (s *Server) iconFile(id string) string {
	home := s.agentHome()
	if home == "" || !projects.ValidIconID(id) {
		return ""
	}
	return filepath.Join(home, "icons", id)
}

// readIcon returns the bytes and the content type of an uploaded icon.
func (s *Server) readIcon(id string) ([]byte, string, error) {
	path := s.iconFile(id)
	if path == "" {
		return nil, "", os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	return data, http.DetectContentType(data), nil
}

// handleUploadIcon implements POST /v1/icons: one multipart "file", PNG or
// JPEG.
func (s *Server) handleUploadIcon(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, iconBodyLimit+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "send the picture as a multipart file")
		return
	}
	var data []byte
	for data == nil {
		part, err := reader.NextPart()
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "the request has no file")
			return
		}
		if part.FormName() != "file" {
			continue
		}
		data, err = io.ReadAll(io.LimitReader(part, iconBodyLimit+1))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "could not read the picture")
			return
		}
	}
	if len(data) > iconBodyLimit {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "icon_too_large", "the picture must be at most 512 KB")
		return
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, "invalid_icon", "the file is not a PNG or JPEG picture")
		return
	}
	if config.Width > iconMaxSide || config.Height > iconMaxSide {
		writeAPIError(w, http.StatusUnprocessableEntity, "invalid_icon", "the picture must be at most 1024 pixels wide and high")
		return
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:16])
	path := s.iconFile(id)
	if path == "" {
		s.logger.Error("web: agent home is not configured")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			s.logger.Error("web: create icon folder", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		if err := webfiles.AtomicWriteMode(path, data, 0o600); err != nil {
			s.logger.Error("web: write icon", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
	}
	writeJSON(w, http.StatusCreated, iconResponse{Icon: projects.IconPrefix + id})
}

// handleGetIcon implements GET /v1/icons/{id}. The content of an id never
// changes, so a browser may keep it.
func (s *Server) handleGetIcon(w http.ResponseWriter, r *http.Request) {
	data, contentType, err := s.readIcon(r.PathValue("id"))
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "icon not found")
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
