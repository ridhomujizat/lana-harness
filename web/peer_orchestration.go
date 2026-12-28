package web

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

// registerPeerOrchestrationRoutes mounts Phase 7 distributed orchestration
// endpoints on the authenticated peer mux (both Tailscale Serve and LAN TLS).
func (s *Server) registerPeerOrchestrationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/peer/orchestration/attempts/{attempt}/evidence/{evidence}", s.requirePeer(s.handlePeerEvidence))
	mux.HandleFunc("DELETE /v1/peer/orchestration/attempts/{attempt}/evidence", s.requirePeer(s.handlePeerEvidence))
	mux.HandleFunc("GET /v1/peer/orchestration/commits/{project}", s.requirePeer(s.handlePeerHaveCommits))
	mux.HandleFunc("PUT /v1/peer/orchestration/commits/{project}/{attempt}/{commit}", s.requirePeer(s.handlePeerImportCommits))
	mux.HandleFunc("GET /v1/peer/orchestration/parts/{project}/{attempt}/{digest}", s.requirePeer(s.handlePeerReceivedPart))
	mux.HandleFunc("PUT /v1/peer/orchestration/proof/{project}/{attempt}/{evidence}", s.requirePeer(s.handlePeerImportProof))
	mux.HandleFunc("GET /v1/peer/orchestration/attempts/{attempt}/commits", s.requirePeer(s.handlePeerExportCommits))
	mux.HandleFunc("GET /v1/peer/orchestration/capabilities", s.requirePeer(s.handlePeerOrchCapabilities))
	mux.HandleFunc("POST /v1/peer/orchestration/dispatch", s.requirePeer(s.handlePeerOrchDispatch))
	mux.HandleFunc("GET /v1/peer/orchestration/attempts/{attempt}", s.requirePeer(s.handlePeerOrchAttemptStatus))
	mux.HandleFunc("POST /v1/peer/orchestration/attempts/{attempt}/cancel", s.requirePeer(s.handlePeerOrchAttemptCancel))
}

// The three commit routes move Git bundles for a step that has no mapped folder
// on this laptop (REQ-OR-18). The peer names a project and an attempt, never a
// path, and reaches only the commits that it sent itself.
func (s *Server) handlePeerHaveCommits(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	have, err := svc.Remote().HaveCommits(r.Context(), peer.ID, r.PathValue("project"), s.devicesConfig().AllowInbound)
	if err != nil {
		s.writeOrchError(w, "list peer commits", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"commits": have})
}

// filePart reads which part of a file a peer sends. A wrong number gives a part
// that the service refuses.
func filePart(r *http.Request) orchestration.FilePart {
	q := r.URL.Query()
	number := func(name string) int64 {
		n, err := strconv.ParseInt(q.Get(name), 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	return orchestration.FilePart{Offset: number("offset"), Size: number("size"), Digest: q.Get("digest")}
}

func (s *Server) handlePeerReceivedPart(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	n, err := svc.Remote().ReceivedPart(r.Context(), peer.ID, r.PathValue("project"), r.PathValue("attempt"), r.PathValue("digest"), s.devicesConfig().AllowInbound)
	if err != nil {
		s.writeOrchError(w, "read a received part", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"received": n})
}

func (s *Server) handlePeerImportCommits(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	b := orchestration.CommitBundle{Project: r.PathValue("project"), Attempt: r.PathValue("attempt"), Commit: r.PathValue("commit"), Part: filePart(r)}
	if err := svc.Remote().ImportCommits(r.Context(), peer.ID, b, s.devicesConfig().AllowInbound, r.Body); err != nil {
		s.writeOrchError(w, "import peer commits", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePeerImportProof(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	p := orchestration.ProofFile{Project: r.PathValue("project"), Attempt: r.PathValue("attempt"), ID: r.PathValue("evidence"), Part: filePart(r)}
	if err := svc.Remote().ImportProof(r.Context(), peer.ID, p, s.devicesConfig().AllowInbound, r.Body); err != nil {
		s.writeOrchError(w, "import peer proof", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePeerExportCommits(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	peer, _ := peerFromContext(r.Context())
	path, err := svc.Remote().ExportCommits(r.Context(), peer.ID, r.PathValue("attempt"))
	if err != nil {
		s.writeOrchError(w, "export peer commits", err)
		return
	}
	servePart(w, r, path)
}

func (s *Server) handlePeerOrchCapabilities(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	name := "local"
	if rt := s.devicesRuntime(); rt != nil && rt.Store != nil {
		name = rt.Store.Name()
	}
	caps := svc.Remote().Capabilities(r.Context(), name, s.devicesConfig().AllowInbound)
	writeJSON(w, http.StatusOK, caps)
}

func (s *Server) handlePeerOrchDispatch(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.RemoteDispatchRequest
	if !decodeFlexibleJSON(w, r, orchestrationBodyLimit, &req) {
		return
	}
	peer, _ := peerFromContext(r.Context())
	req.AuthorityDevice = peer.ID
	var folders []string
	if backend := s.projectBackendForOrch(); backend != nil && backend.ProjectStore() != nil {
		if projects, err := backend.ProjectStore().List(); err == nil {
			for _, project := range projects {
				folders = append(folders, project.Folder)
			}
		}
	}
	if wb := s.workbenchBackend(); wb != nil {
		if raw, err := wb.Layout(r.Context()); err == nil {
			if layout, ok := parseWbLayout(raw); ok {
				for _, space := range layout.Spaces {
					folders = append(folders, expandWorkbenchDir(strings.TrimSpace(space.Dir)))
				}
			}
		}
	}
	receipt, err := svc.Remote().HandleDispatch(r.Context(), req, s.devicesConfig().AllowInbound, folders)
	if err != nil {
		s.writeOrchError(w, "peer orchestration dispatch", err)
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

func (s *Server) handlePeerOrchAttemptStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	rec, err := svc.Remote().HandleStatus(r.Context(), r.PathValue("attempt"))
	if err != nil {
		s.writeOrchError(w, "peer orchestration status", err)
		return
	}
	peer, _ := peerFromContext(r.Context())
	if peer.ID == "" || rec.AuthorityDevice != peer.ID {
		s.writeOrchError(w, "peer orchestration status", orchestration.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handlePeerOrchAttemptCancel(w http.ResponseWriter, r *http.Request) {
	svc := s.orchestrationOrError(w)
	if svc == nil {
		return
	}
	var req orchestration.RemoteCancelRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeFlexibleJSON(w, r, 16<<10, &req) {
			return
		}
	}
	if req.AttemptID != "" && req.AttemptID != r.PathValue("attempt") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "attempt ID does not match URL")
		return
	}
	req.AttemptID = r.PathValue("attempt")
	peer, _ := peerFromContext(r.Context())
	req.AuthorityDevice = peer.ID
	rec, err := svc.Remote().HandleCancel(r.Context(), req)
	if err != nil {
		s.writeOrchError(w, "peer orchestration cancel", err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// servePart serves a kept file so that a broken transfer can go on.
func servePart(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	// The kept file never changes, and a file that is made again has a new time.
	w.Header().Set("ETag", `"`+st.ModTime().UTC().Format(time.RFC3339Nano)+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
}
