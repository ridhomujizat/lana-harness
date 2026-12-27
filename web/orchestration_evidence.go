package web

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

func (s *Server) handleOrchEvidence(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	f, e, err := svc.OpenEvidence(r.Context(), scope, r.PathValue("task"), r.PathValue("evidence"))
	if err != nil {
		s.writeOrchError(w, "open evidence", err)
		return
	}
	defer func() { _ = f.Close() }()
	serveEvidence(w, r, f, e)
}

// handleOrchAttemptOutput returns what a background worker has shown since ?after.
func (s *Server) handleOrchAttemptOutput(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	out, err := svc.ReadAttemptOutput(r.Context(), scope, r.PathValue("task"), r.PathValue("attempt"), after)
	if err != nil {
		s.writeOrchError(w, "read worker output", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func serveEvidence(w http.ResponseWriter, r *http.Request, f *os.File, e orchestration.Evidence) {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	media := e.MediaType
	base, _, err := mime.ParseMediaType(media)
	if err != nil || base == "" {
		media = "application/octet-stream"
	}
	inline := inlineAttachment(media) || base == "text/plain" || base == "video/mp4" || base == "video/webm"
	disposition := "inline"
	if !inline || r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	name := strings.ReplaceAll(e.Title, "/", "_")
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	http.ServeContent(w, r, e.ID, st.ModTime(), f)
}

func (s *Server) cleanupProjectEvidence(ctx context.Context, id string) {
	if svc := s.orchestrationBackend(); svc != nil {
		if err := svc.DeleteScopeEvidence(context.WithoutCancel(ctx), orchestration.Scope{Kind: orchestration.ScopeProject, ProjectID: id}); err != nil {
			s.logger.Error("Could not delete project evidence", "error", err)
		}
	}
}

func (s *Server) handlePeerEvidence(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	f, e, err := svc.RemoteEvidence(r.Context(), peer.ID, r.PathValue("attempt"), r.PathValue("evidence"))
	if err != nil {
		s.writeOrchError(w, "transfer evidence", err)
		return
	}
	if f == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer func() { _ = f.Close() }()
	serveEvidence(w, r, f, e)
}

func (s *Server) cleanupRemovedSpaceEvidence(ctx context.Context, previous, current []byte) {
	svc := s.orchestrationBackend()
	if svc == nil {
		return
	}
	var before, after wbLayoutDoc
	if json.Unmarshal(previous, &before) != nil || json.Unmarshal(current, &after) != nil || after.Spaces == nil {
		return
	}
	keep := map[string]bool{}
	for _, sp := range after.Spaces {
		keep[sp.ID] = true
	}
	for _, sp := range before.Spaces {
		if sp.ID == "" || keep[sp.ID] {
			continue
		}
		if err := svc.DeleteScopeEvidence(context.WithoutCancel(ctx), orchestration.Scope{Kind: orchestration.ScopeWorkbench, SpaceID: sp.ID}); err != nil {
			s.logger.Error("Could not delete space evidence", "error", err)
		}
	}
}
