package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// peerContextKey carries the authenticated peerIdentity for a daemon-to-daemon
// request (spec 95 API-MDV-040).
const peerContextKey contextKey = 2

// peerIdentity describes the authenticated remote Lana daemon on a request.
type peerIdentity struct {
	ID      string
	Name    string
	FromLAN bool
}

func peerFromContext(ctx context.Context) (peerIdentity, bool) {
	p, ok := ctx.Value(peerContextKey).(peerIdentity)
	return p, ok
}

// PeerToolRunner executes remote tool calls on this laptop for API-MDV-046.
// The tools package implements this interface (wired in cmd/lana).
type PeerToolRunner interface {
	ListMCPTools(ctx context.Context) ([]devices.RemoteToolSpec, error)
	CallTool(ctx context.Context, peerName string, req devices.RemoteToolRequest) (devices.RemoteToolResponse, error)
}

// PeerKnowledge serves read-only knowledge search/read for API-MDV-048.
type PeerKnowledge interface {
	Search(ctx context.Context, query string, limit int) ([]devices.KnowledgeHit, error)
	Read(ctx context.Context, path string) (devices.KnowledgePage, error)
}

// PeerProviderCopier exports/imports API-key providers for API-MDV-010/047.
type PeerProviderCopier interface {
	ExportProvider(ctx context.Context, name string) (cfg map[string]any, key string, copyable bool, err error)
	ImportProvider(ctx context.Context, name string, cfg map[string]any, key string) (string, error)
}

// DevicesRuntime groups all multi-device dependencies attached to web.Server.
type DevicesRuntime struct {
	Store     *devices.Store
	Bus       *devices.Bus
	Pairing   *devices.PairManager
	Paths     *devices.PathManager
	Client    *devices.Client
	Monitor   *devices.Monitor
	LAN       *devices.LANServer
	Cert      *devices.LANCert
	Version   string
	Tools     PeerToolRunner
	Knowledge PeerKnowledge
	Providers PeerProviderCopier
	Memory    *sharedmemory.SyncService
	OnConfig  func(core.DevicesConfig)
	// Counts returns live local agent and space counts for GET /v1/peer/status.
	Counts func(ctx context.Context) devices.Counts
	// tsCache holds own ts.net host/login cached for 30s.
	tsMu      sync.Mutex
	tsHost    string
	tsLogin   string
	tsRunning bool
	tsServing bool
	tsAt      time.Time
}

func (s *Server) ownTailscaleInfo(ctx context.Context) (host, login string, running, serving bool) {
	rt := s.devicesRuntime()
	if rt == nil {
		return "", "", false, false
	}
	rt.tsMu.Lock()
	if time.Since(rt.tsAt) < 30*time.Second && !rt.tsAt.IsZero() {
		h, l, r, sv := rt.tsHost, rt.tsLogin, rt.tsRunning, rt.tsServing
		rt.tsMu.Unlock()
		return h, l, r, sv
	}
	rt.tsMu.Unlock()

	tc := s.tailscaleClient()
	if tc == nil {
		return "", "", false, false
	}
	st, err := tc.Status(ctx, s.Addr())
	if err != nil {
		return "", "", false, false
	}
	rt.tsMu.Lock()
	rt.tsHost = strings.TrimSuffix(strings.ToLower(st.DNSName), ".")
	rt.tsLogin = strings.ToLower(strings.TrimSpace(st.Login))
	rt.tsRunning = st.Running
	rt.tsServing = st.Serving
	rt.tsAt = time.Now()
	rt.tsMu.Unlock()
	return strings.TrimSuffix(strings.ToLower(st.DNSName), "."), strings.ToLower(strings.TrimSpace(st.Login)), st.Running, st.Serving
}

func (s *Server) invalidateTailscaleCache() {
	rt := s.devicesRuntime()
	if rt == nil {
		return
	}
	rt.tsMu.Lock()
	rt.tsAt = time.Time{}
	rt.tsMu.Unlock()
}

// isPeerPath reports whether path is one of the daemon-to-daemon routes.
func isPeerPath(path string) bool {
	return strings.HasPrefix(path, "/v1/peer/")
}

// isPeerPairingPath reports whether path may be called without a peer secret
// (hello, pair/start, pair/finish).
func isPeerPairingPath(path string) bool {
	switch path {
	case "/v1/peer/hello", "/v1/peer/pair/start", "/v1/peer/pair/finish", "/v1/peer/pair/cancel":
		return true
	}
	return false
}

// extractPeerSecret parses "Authorization: Lana-Peer <secret>".
func extractPeerSecret(r *http.Request) (string, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return "", false
	}
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, devices.AuthScheme) {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

// authenticateTailscalePeer checks API-MDV-040 rules 1, 2, and (unless pairing)
// 3 for a request arriving through Tailscale Serve.
// Returns (peer, handled): if handled is true the caller must return immediately
// because an error response was already written.
func (s *Server) authenticateTailscalePeer(w http.ResponseWriter, r *http.Request, remote remoteRequest) (peerIdentity, bool, bool) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil {
		return peerIdentity{}, false, false
	}
	secret, hasPeerAuth := extractPeerSecret(r)
	peerRoute := isPeerPath(r.URL.Path)
	if !hasPeerAuth && !peerRoute {
		return peerIdentity{}, false, false
	}
	ownHost, ownLogin, running, _ := s.ownTailscaleInfo(r.Context())
	if !running || ownHost == "" || !strings.EqualFold(remote.Host, ownHost) {
		if peerRoute || hasPeerAuth {
			refuseRemoteDisabled(w, r)
			return peerIdentity{}, false, true
		}
		return peerIdentity{}, false, false
	}
	if ownLogin == "" || !strings.EqualFold(remote.Login, ownLogin) {
		if peerRoute || hasPeerAuth {
			refuseRemoteDisabled(w, r)
			return peerIdentity{}, false, true
		}
		return peerIdentity{}, false, false
	}
	if peerRoute && isPeerPairingPath(r.URL.Path) {
		return peerIdentity{ID: "", Name: "", FromLAN: false}, true, false
	}
	if !hasPeerAuth {
		writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
		return peerIdentity{}, false, true
	}
	peer, ok := rt.Store.FindBySecret(secret)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "unknown or revoked peer secret")
		return peerIdentity{}, false, true
	}
	if !devices.AllowsTailscale(peer.Connection) {
		writeAPIError(w, http.StatusForbidden, "tailscale_not_allowed", "this laptop is configured for LAN only")
		return peerIdentity{}, false, true
	}
	return peerIdentity{ID: peer.ID, Name: peer.Name, FromLAN: false}, true, false
}

// registerPeerRoutes registers /v1/peer/* on a mux. When requireLANAuth is
// false (main loopback mux), Tailscale peer checks ran in remoteGate.
func (s *Server) registerPeerRoutesOnMux(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/peer/hello", s.handlePeerHello)
	mux.HandleFunc("POST /v1/peer/pair/start", s.handlePeerPairStart)
	mux.HandleFunc("POST /v1/peer/pair/finish", s.handlePeerPairFinish)
	mux.HandleFunc("POST /v1/peer/pair/cancel", s.handlePeerPairCancel)
	mux.HandleFunc("GET /v1/peer/status", s.requirePeer(s.handlePeerStatus))
	mux.HandleFunc("POST /v1/peer/disconnect", s.requirePeer(s.handlePeerDisconnect))
	mux.HandleFunc("POST /v1/peer/unlink", s.requirePeer(s.handlePeerUnlink))
	mux.HandleFunc("GET /v1/peer/tools", s.requirePeer(s.handlePeerTools))
	mux.HandleFunc("POST /v1/peer/tools/call", s.requirePeer(s.handlePeerToolCall))
	mux.HandleFunc("POST /v1/peer/providers", s.requirePeer(s.handlePeerProviders))
	mux.HandleFunc("POST /v1/peer/knowledge/search", s.requirePeer(s.handlePeerKnowledgeSearch))
	mux.HandleFunc("GET /v1/peer/knowledge/read", s.requirePeer(s.handlePeerKnowledgeRead))
	mux.HandleFunc("POST "+peerMemoryPrefix+"check", s.requirePeer(s.handlePeerMemoryCheck))
	mux.HandleFunc("POST "+peerMemoryPrefix+"exchange", s.requirePeer(s.handlePeerMemoryExchange))
	s.registerPeerOrchestrationRoutes(mux)
}

func (s *Server) registerPeerRoutes() {
	s.registerPeerRoutesOnMux(s.mux)
}

func (s *Server) requirePeer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := peerFromContext(r.Context())
		if !ok || p.ID == "" {
			writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
			return
		}
		next(w, r)
	}
}

func (s *Server) requirePeerContext(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := peerFromContext(r.Context()); !ok {
		writeAPIError(w, http.StatusForbidden, "remote_disabled", remoteDisabledMessage)
		return false
	}
	return true
}

func (s *Server) peerCertFingerprint() string {
	rt := s.devicesRuntime()
	if rt == nil || rt.Cert == nil {
		return ""
	}
	return rt.Cert.Fingerprint
}

func (s *Server) peerVersion() string {
	rt := s.devicesRuntime()
	if rt != nil && rt.Version != "" {
		return rt.Version
	}
	return "dev"
}

func (s *Server) peerCounts(ctx context.Context) devices.Counts {
	rt := s.devicesRuntime()
	if rt != nil && rt.Counts != nil {
		return rt.Counts(ctx)
	}
	return devices.Counts{}
}

func (s *Server) handlePeerHello(w http.ResponseWriter, r *http.Request) {
	if !s.requirePeerContext(w, r) {
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	tsHost, _, _, _ := s.ownTailscaleInfo(r.Context())
	writeJSON(w, http.StatusOK, devices.HelloResponse{
		Lana:       true,
		ID:         rt.Store.SelfID(),
		Name:       rt.Store.Name(),
		Version:    s.peerVersion(),
		Protocol:   devices.ProtocolVersion,
		CertSHA256: s.peerCertFingerprint(),
		TSHost:     tsHost,
	})
}

func (s *Server) handlePeerPairStart(w http.ResponseWriter, r *http.Request) {
	if !s.requirePeerContext(w, r) {
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Pairing == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	p, _ := peerFromContext(r.Context())
	if p.FromLAN && rt.LAN != nil && !rt.LAN.PairingAllowed() {
		writeAPIError(w, http.StatusForbidden, "lan_pairing_disabled", "LAN pairing is not enabled on this laptop. Click Allow LAN pairing in Settings → Devices.")
		return
	}
	var body struct {
		From devices.PairFrom `json:"from"`
	}
	if !decodeJSONObject(w, r, 16<<10, &body) {
		return
	}
	login := strings.TrimSpace(r.Header.Get(remoteUserLoginHeader))
	targetCert := ""
	if p.FromLAN {
		login = ""
		targetCert = s.peerCertFingerprint()
	}
	req, err := rt.Pairing.StartIncoming(body.From, login, p.FromLAN, targetCert)
	if err != nil {
		writePairError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, devices.PairStartResponse{
		RequestID: req.ID,
		ExpiresAt: req.ExpiresAt,
	})
}

func (s *Server) handlePeerPairFinish(w http.ResponseWriter, r *http.Request) {
	if !s.requirePeerContext(w, r) {
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Pairing == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "devices_unavailable", "devices runtime is not configured")
		return
	}
	p, _ := peerFromContext(r.Context())
	if p.FromLAN && rt.LAN != nil && !rt.LAN.PairingAllowed() {
		writeAPIError(w, http.StatusForbidden, "lan_pairing_disabled", "LAN pairing is not enabled on this laptop.")
		return
	}
	var in devices.PairFinishInput
	if !decodeJSONObject(w, r, 16<<10, &in) {
		return
	}
	peer, secretIn, err := rt.Pairing.FinishIncoming(in)
	if err != nil {
		writePairError(w, err)
		return
	}
	if rt.Monitor != nil {
		// Add as Paired & Disconnected (user clicks Connect explicitly).
		rt.Monitor.AddPeer(peer)
	}
	if rt.LAN != nil {
		_ = rt.LAN.Reconcile()
	}
	resp := devices.PairFinishResponse{Secret: secretIn}
	resp.Peer.ID = rt.Store.SelfID()
	resp.Peer.Name = rt.Store.Name()
	resp.Peer.Version = s.peerVersion()
	if p.FromLAN {
		lanPort := s.devicesConfig().LanPort
		if lanPort <= 0 {
			lanPort = core.DefaultDevicesLanPort
		}
		resp.Peer.CertSHA256 = s.peerCertFingerprint()
		resp.Peer.LANAddrs = devices.LocalLANAddrs()
		resp.Peer.LANPort = lanPort
	} else {
		tsHost, _, _, _ := s.ownTailscaleInfo(r.Context())
		resp.Peer.Host = tsHost
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePeerPairCancel(w http.ResponseWriter, r *http.Request) {
	if !s.requirePeerContext(w, r) {
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Pairing == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body struct {
		RequestID string `json:"request_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.RequestID != "" {
		rt.Pairing.CancelIncoming(body.RequestID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePeerStatus(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	cfg := s.devicesConfig()
	writeJSON(w, http.StatusOK, devices.StatusResponse{
		ID:           rt.Store.SelfID(),
		Name:         rt.Store.Name(),
		Version:      s.peerVersion(),
		Protocol:     devices.ProtocolVersion,
		Features:     devices.LocalFeatures(),
		Counts:       s.peerCounts(r.Context()),
		AllowInbound: cfg.AllowInbound,
	})
}

func (s *Server) handlePeerDisconnect(w http.ResponseWriter, r *http.Request) {
	p, _ := peerFromContext(r.Context())
	rt := s.devicesRuntime()
	if rt != nil && rt.LAN != nil && p.FromLAN {
		rt.LAN.DropInbound(p.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePeerUnlink(w http.ResponseWriter, r *http.Request) {
	p, _ := peerFromContext(r.Context())
	rt := s.devicesRuntime()
	if rt.Store != nil {
		_, _ = rt.Store.Remove(p.ID)
	}
	if rt.Monitor != nil {
		rt.Monitor.RemovePeer(p.ID)
	}
	if rt.Paths != nil {
		rt.Paths.ClearLast(p.ID)
	}
	if rt.Bus != nil {
		rt.Bus.Publish(devices.Event{Type: devices.EventUnlinked, Data: map[string]any{"id": p.ID}})
	}
	if rt.LAN != nil {
		rt.LAN.DropInbound(p.ID)
		_ = rt.LAN.Reconcile()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePeerTools(w http.ResponseWriter, r *http.Request) {
	if !s.devicesConfig().AllowInbound {
		writeAPIError(w, http.StatusForbidden, "inbound_off", "This laptop does not allow remote tool calls.")
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Tools == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tools": []devices.RemoteToolSpec{}})
		return
	}
	tools, err := rt.Tools.ListMCPTools(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if tools == nil {
		tools = []devices.RemoteToolSpec{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

func (s *Server) handlePeerToolCall(w http.ResponseWriter, r *http.Request) {
	if !s.devicesConfig().AllowInbound {
		writeAPIError(w, http.StatusForbidden, "inbound_off", "This laptop does not allow remote tool calls.")
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Tools == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "tools_unavailable", "remote tools are not configured")
		return
	}
	p, _ := peerFromContext(r.Context())
	var req devices.RemoteToolRequest
	if !decodeJSONObject(w, r, 1<<20, &req) {
		return
	}
	if req.Tool == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "tool is required")
		return
	}
	resp, err := rt.Tools.CallTool(r.Context(), p.Name, req)
	if err != nil {
		var ae *devices.APIError
		if errors.As(err, &ae) {
			writeAPIError(w, ae.Status, ae.Code, ae.Message)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePeerProviders(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Providers == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "providers_unavailable", "provider copy is not configured")
		return
	}
	var body struct {
		Name   string         `json:"name"`
		Config map[string]any `json:"config"`
		Key    string         `json:"key"`
	}
	if !decodeJSONObject(w, r, 64<<10, &body) {
		return
	}
	if body.Name == "" || body.Key == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "name and key are required")
		return
	}
	savedName, err := rt.Providers.ImportProvider(r.Context(), body.Name, body.Config, body.Key)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if s.cfg.Home != "" {
		_ = webfiles.AppendAudit(webfiles.AuditPath(s.cfg.Home), webfiles.AuditEntry{
			Time:   time.Now().UnixMilli(),
			Kind:   "devices.provider_import",
			Target: savedName,
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": savedName})
}

func (s *Server) handlePeerKnowledgeSearch(w http.ResponseWriter, r *http.Request) {
	if !s.devicesConfig().AllowInbound {
		writeAPIError(w, http.StatusForbidden, "inbound_off", "This laptop does not allow remote knowledge reads.")
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Knowledge == nil {
		writeJSON(w, http.StatusOK, map[string]any{"results": []devices.KnowledgeHit{}})
		return
	}
	var body struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if !decodeJSONObject(w, r, 16<<10, &body) {
		return
	}
	if body.Limit <= 0 {
		body.Limit = 10
	}
	hits, err := rt.Knowledge.Search(r.Context(), body.Query, body.Limit)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if hits == nil {
		hits = []devices.KnowledgeHit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": hits})
}

func (s *Server) handlePeerKnowledgeRead(w http.ResponseWriter, r *http.Request) {
	if !s.devicesConfig().AllowInbound {
		writeAPIError(w, http.StatusForbidden, "inbound_off", "This laptop does not allow remote knowledge reads.")
		return
	}
	rt := s.devicesRuntime()
	if rt == nil || rt.Knowledge == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "knowledge page not found")
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "bad_input", "path is required")
		return
	}
	page, err := rt.Knowledge.Read(r.Context(), path)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", fmt.Sprintf("knowledge page not found: %s", path))
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func writePairError(w http.ResponseWriter, err error) {
	var pe *devices.PairError
	if errors.As(err, &pe) {
		status := pe.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]any{
			"error": map[string]any{
				"code":    pe.Code,
				"message": pe.Message,
				"details": pe.Details,
			},
		})
		return
	}
	writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
}
