package web

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/ridhomujizat/lana-harness/internal/devices"
)

// isPeerAllowedRoute checks whether a proxied target path (without leading
// "/v1/") is permitted by the API-MDV-050 allowlist.
func isPeerAllowedRoute(method, rel string) bool {
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return false
	}
	// Reject path traversal tricks.
	if strings.Contains(rel, "..") {
		return false
	}
	segs := strings.Split(rel, "/")
	switch segs[0] {
	case "workbench":
		if rel == "workbench/agent-hook" || strings.HasPrefix(rel, "workbench/agent-hook/") {
			return false
		}
		if rel == "workbench/core" && method == http.MethodPost {
			return false
		}
		return true

	case "rooms":
		if len(segs) == 1 {
			return true
		}
		if len(segs) == 2 && segs[1] == "stream" {
			return method == http.MethodGet
		}
		if len(segs) >= 3 {
			switch segs[2] {
			case "segments", "messages", "read", "attachments":
				return true
			}
		}
		return false

	case "sessions":
		if len(segs) == 2 {
			return true
		}
		if len(segs) >= 3 {
			switch segs[2] {
			case "events", "stream", "attachments", "cancel":
				return true
			case "usage":
				return method == http.MethodGet && len(segs) == 3
			case "compact":
				return method == http.MethodPost && len(segs) == 3
			case "jobs":
				if method == http.MethodGet && len(segs) == 3 {
					return true
				}
				return method == http.MethodPost && len(segs) == 5 && segs[4] == "stop"
			case "discussion":
				return method == http.MethodPost && len(segs) == 4 && segs[3] == "stop"
			}
		}
		return false

	case "agents":
		if method != http.MethodGet {
			return false
		}
		if len(segs) == 1 {
			return true
		}
		if len(segs) == 3 && (segs[2] == "overview" || segs[2] == "avatar.svg") {
			return true
		}
		return false

	case "approvals":
		if method != http.MethodPost {
			return false
		}
		if len(segs) == 2 {
			return true
		}
		if len(segs) == 3 && segs[2] == "code" {
			return true
		}
		return false

	case "questions":
		return method == http.MethodPost && len(segs) == 2

	case "knowledge":
		if method != http.MethodGet || len(segs) != 2 {
			return false
		}
		switch segs[1] {
		case "pages", "page", "graph":
			return true
		}
		return false

	case "projects":
		if method != http.MethodGet {
			return false
		}
		if len(segs) == 1 {
			return true
		}
		if len(segs) == 2 {
			return segs[1] != "candidates"
		}
		if len(segs) >= 3 {
			switch segs[2] {
			case "chats", "attachments", "instructions", "groups":
				return true
			}
		}
		return false
	}
	return false
}

// requiredFeatureForRoute maps a proxied path to the capability flag a peer
// must advertise (REQ-MDV-021, API-MDV-050).
func requiredFeatureForRoute(rel string) string {
	rel = strings.TrimPrefix(rel, "/")
	switch {
	case strings.HasPrefix(rel, "workbench"):
		return devices.FeatureWorkbench
	case strings.HasPrefix(rel, "rooms"), strings.HasPrefix(rel, "sessions"), strings.HasPrefix(rel, "agents"), strings.HasPrefix(rel, "approvals"), strings.HasPrefix(rel, "questions"):
		return devices.FeatureChats
	case strings.HasPrefix(rel, "knowledge"):
		return devices.FeatureKnowledge
	}
	return ""
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// handleDeviceProxy answers ANY /v1/devices/{id}/api/{path...} (API-MDV-050).
func (s *Server) handleDeviceProxy(w http.ResponseWriter, r *http.Request) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil || rt.Client == nil {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "devices runtime is not configured")
		return
	}
	id := r.PathValue("id")
	rel := strings.TrimPrefix(r.PathValue("path"), "/")
	if !isPeerAllowedRoute(r.Method, rel) {
		writeAPIError(w, http.StatusForbidden, "peer_route_forbidden", "this route is not proxied to linked laptops")
		return
	}
	peer, ok := rt.Store.FindByID(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "peer_unknown", "linked laptop not found")
		return
	}
	st, hasState := rt.Monitor.Get(id)
	if !hasState || !st.Connected || st.Status != "online" {
		details := map[string]any{}
		if st.LastSeen != nil {
			details["last_seen"] = st.LastSeen.UTC().Format(time.RFC3339)
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{
				"code":    "laptop_offline",
				"message": peer.Name + " is offline.",
				"details": details,
			},
		})
		return
	}
	if feat := requiredFeatureForRoute(rel); feat != "" && !devices.HasFeature(st.Features, feat) {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error": map[string]any{
				"code":    "feature_missing",
				"message": peer.Name + " runs an older version of Lana.",
				"details": map[string]any{"feature": feat},
			},
		})
		return
	}

	ep, err := rt.Client.Transport(peer)
	if err != nil {
		rt.Monitor.MarkFailed(id)
		writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
		return
	}

	if isWebSocketUpgrade(r) {
		s.proxyWebSocket(w, r, peer, ep, rel)
		return
	}

	target, err := url.Parse(ep.BaseURL)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	proxy := &httputil.ReverseProxy{
		Transport:     ep.Transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = "/v1/" + rel
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = target.Host
			// Forward only allowed headers plus peer auth.
			pr.Out.Header = http.Header{}
			for _, h := range []string{"Accept", "Content-Type", "Last-Event-ID", "Range"} {
				if v := pr.In.Header.Get(h); v != "" {
					pr.Out.Header.Set(h, v)
				}
			}
			pr.Out.Header.Set("Authorization", devices.AuthScheme+" "+peer.SecretOut)
			if ip, _, err := net.SplitHostPort(pr.In.RemoteAddr); err == nil {
				pr.Out.Header.Set("X-Forwarded-For", ip)
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			rt.Monitor.MarkFailed(id)
			writeAPIError(rw, http.StatusConflict, "laptop_offline", peer.Name+" went offline.")
		},
	}
	proxy.ServeHTTP(w, r)
}

func (s *Server) proxyWebSocket(w http.ResponseWriter, r *http.Request, peer devices.Peer, ep devices.Endpoint, rel string) {
	rt := s.devicesRuntime()
	wsScheme := "wss"
	u, err := url.Parse(ep.BaseURL)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "peer_unreachable", err.Error())
		return
	}
	if u.Scheme == "http" {
		wsScheme = "ws"
	}
	targetURL := url.URL{
		Scheme:   wsScheme,
		Host:     u.Host,
		Path:     "/v1/" + rel,
		RawQuery: r.URL.RawQuery,
	}

	dialOpts := &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: ep.Transport},
		HTTPHeader: http.Header{
			"Authorization": {devices.AuthScheme + " " + peer.SecretOut},
		},
	}
	dialCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	peerConn, _, err := websocket.Dial(dialCtx, targetURL.String(), dialOpts)
	cancel()
	if err != nil {
		rt.Monitor.MarkFailed(peer.ID)
		writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
		return
	}
	defer func() { _ = peerConn.Close(websocket.StatusNormalClosure, "") }()

	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin/CSRF already checked by owner auth middleware.
	})
	if err != nil {
		return
	}
	defer func() { _ = clientConn.Close(websocket.StatusNormalClosure, "") }()

	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	errCh := make(chan error, 2)
	pump := func(src, dst *websocket.Conn) {
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if err := dst.Write(ctx, typ, data); err != nil {
				errCh <- err
				return
			}
		}
	}
	go pump(clientConn, peerConn)
	go pump(peerConn, clientConn)
	<-errCh //nolint:errcheck // only waits for either pump to end before closing the client
	_ = clientConn.Close(websocket.StatusCode(4410), "laptop offline")
}
