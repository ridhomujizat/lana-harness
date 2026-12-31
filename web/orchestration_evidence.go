package web

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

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

// handleOrchArtifact shows or downloads one version of a result.
func (s *Server) handleOrchArtifact(w http.ResponseWriter, r *http.Request, scope orchestration.Scope) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	id := r.PathValue("artifact")
	f, err := svc.OpenArtifact(r.Context(), scope, r.PathValue("task"), id)
	if err != nil {
		s.writeOrchError(w, "open a result", err)
		return
	}
	defer func() { _ = f.Close() }()
	serveAgentFile(w, r, f, id, f.Name, f.MediaType, f.ModTime)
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
	serveAgentFile(w, r, f, e.ID, e.Title, e.MediaType, st.ModTime())
}

// serveAgentFile serves a file that an agent made. Only types that cannot run
// code open in the browser. All other types are downloads.
func serveAgentFile(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, id, title, media string, mod time.Time) {
	base, _, err := mime.ParseMediaType(media)
	if err != nil || base == "" {
		media = "application/octet-stream"
	}
	// canPreview in web/ui/src/views/task-plan-model.ts names the same types.
	inline := inlineAttachment(media) || slices.Contains([]string{
		"text/plain", "video/mp4", "video/webm", "video/quicktime", "audio/mpeg", "audio/mp4", "audio/wav",
	}, base)
	disposition := "inline"
	if !inline || r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	name := strings.ReplaceAll(title, "/", "_")
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if base == "application/pdf" {
		setPDFPolicy(w)
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	http.ServeContent(w, r, id, mod, f)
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
