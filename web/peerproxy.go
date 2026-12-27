package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		// Task settings hold Git permissions: only the laptop's own owner changes them.
		if len(segs) >= 4 && segs[1] == "spaces" && segs[3] == "orchestration" {
			return method == http.MethodGet || method == http.MethodHead
		}
		if rel == "workbench/agent-hook" || strings.HasPrefix(rel, "workbench/agent-hook/") {
			return false
		}
		if rel == "workbench/core" && method == http.MethodPost {
			return false
		}
		return true

	case "router":
		// The account lists only (no tokens): the Workbench launcher and the
		// Accounts popup start agents on the laptop's own accounts.
		if method != http.MethodGet || len(segs) != 2 {
			return false
		}
		switch segs[1] {
		case "claude-agent", "antigravity", "codex":
			return true
		}
		return false

	case "icons":
		// Uploaded icons of the laptop's projects, spaces and agents (spec 100).
		return len(segs) == 1 && method == http.MethodPost ||
			len(segs) == 2 && (method == http.MethodGet || method == http.MethodHead)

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
			case "tasks":
				return len(segs) == 6 && segs[4] == "evidence" && segs[3] != "" && segs[5] != ""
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
	case strings.HasPrefix(rel, "workbench"), strings.HasPrefix(rel, "router/"):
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

	// Tie every proxied HTTP/SSE request (including /v1/sessions/{id}/stream)
	// to the peer's live connection state so Disconnect, Unlink, or offline
	// cancels active streams immediately.
	proxyCtx, cancelProxy := context.WithCancel(r.Context())
	defer cancelProxy()
	var disconnected atomic.Bool
	if rt.Bus != nil {
		busCh, unsubBus := rt.Bus.Subscribe()
		defer unsubBus()
		if cur, curOK := rt.Monitor.Get(id); !curOK || !cur.Connected || cur.Status != "online" {
			writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
			return
		}
		go func() {
			for {
				select {
				case <-proxyCtx.Done():
					return
				case <-s.stopping():
					cancelProxy()
					return
				case ev, ok := <-busCh:
					if !ok {
						return
					}
					if isDeviceDisconnectedEvent(ev, id) {
						disconnected.Store(true)
						cancelProxy()
						return
					}
				}
			}
		}()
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
		// A 401 from the other laptop is about the peer link (an older Lana that
		// does not know a route answers one); passed on, it would sign the owner
		// out of this browser.
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode != http.StatusUnauthorized {
				resp.Body = &onlinePeerBody{ReadCloser: resp.Body, monitor: rt.Monitor, id: id}
				return nil
			}
			_ = resp.Body.Close()
			body, err := json.Marshal(map[string]any{"error": map[string]any{
				"code":    "peer_refused",
				"message": peer.Name + " refused the request. Update Lana there.",
			}})
			if err != nil {
				return err
			}
			resp.StatusCode = http.StatusForbidden
			resp.Status = http.StatusText(http.StatusForbidden)
			resp.Body = io.NopCloser(bytes.NewReader(body))
			resp.ContentLength = int64(len(body))
			resp.Header = http.Header{
				"Content-Type":   {"application/json"},
				"Content-Length": {strconv.Itoa(len(body))},
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			// A browser cancelling its own request must never disconnect the peer.
			if r.Context().Err() != nil || (errors.Is(err, context.Canceled) && !disconnected.Load()) {
				return
			}
			if !disconnected.Load() {
				rt.Monitor.MarkFailed(id)
			}
			writeAPIError(rw, http.StatusConflict, "laptop_offline", peer.Name+" went offline.")
		},
	}
	proxy.ServeHTTP(w, r.WithContext(proxyCtx))
}

// onlinePeerBody ends a proxied response at the first read after its laptop was
// disconnected, so nothing the laptop sent later reaches the browser. The bus
// event cancels an idle stream; it can come after such a read.
type onlinePeerBody struct {
	io.ReadCloser
	monitor *devices.Monitor
	id      string
}

func (b *onlinePeerBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if cur, ok := b.monitor.Get(b.id); !ok || !cur.Connected || cur.Status != "online" {
		return 0, context.Canceled
	}
	return n, err
}

func isDeviceDisconnectedEvent(ev devices.Event, deviceID string) bool {
	switch ev.Type {
	case devices.EventUnlinked:
		if m, ok := ev.Data.(map[string]any); ok {
			if evID, _ := m["id"].(string); evID == deviceID {
				return true
			}
		}
	case devices.EventStatus:
		switch d := ev.Data.(type) {
		case devices.StatusEventData:
			return d.ID == deviceID && (!d.Connected || d.Status != "online")
		case *devices.StatusEventData:
			return d != nil && d.ID == deviceID && (!d.Connected || d.Status != "online")
		}
	}
	return false
}

func (s *Server) proxyWebSocket(w http.ResponseWriter, r *http.Request, peer devices.Peer, ep devices.Endpoint, rel string) {
	// Browser WebSocket upgrades use GET, so owner auth middleware does not
	// verify Origin. Enforce the same exact-Origin rule as local terminal attach.
	if origin := r.Header.Get("Origin"); origin != s.expectedOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
		return
	}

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

	// Subscribe to device lifecycle events BEFORE dialing so Disconnect, Unlink,
	// or offline transitions terminate active remote terminals immediately.
	var busCh <-chan devices.Event
	if rt != nil && rt.Bus != nil {
		var unsubBus func()
		busCh, unsubBus = rt.Bus.Subscribe()
		defer unsubBus()
		if st, ok := rt.Monitor.Get(peer.ID); !ok || !st.Connected || st.Status != "online" {
			writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
			return
		}
	}

	dialOpts := &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: ep.Transport},
		HTTPHeader: http.Header{
			"Authorization": {devices.AuthScheme + " " + peer.SecretOut},
		},
	}
	dialCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	peerConn, resp, err := websocket.Dial(dialCtx, targetURL.String(), dialOpts)
	cancel()
	if err != nil {
		if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		if resp != nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized {
				rt.Monitor.MarkUnlinkedRemotely(peer.ID)
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", peer.Name+" rejected authentication.")
				return
			}
			// Peer answered with an application error (e.g. 404 session not found,
			// 403 forbidden) — the laptop is still online, so do NOT disconnect it.
			writeAPIError(w, resp.StatusCode, "peer_ws_rejected", err.Error())
			return
		}
		rt.Monitor.MarkFailed(peer.ID)
		writeAPIError(w, http.StatusConflict, "laptop_offline", peer.Name+" is offline.")
		return
	}
	defer func() { _ = peerConn.CloseNow() }()

	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin verified above against s.expectedOrigin(r).
	})
	if err != nil {
		return
	}
	defer func() { _ = clientConn.CloseNow() }()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	var closeOnce sync.Once
	closeBoth := func(code websocket.StatusCode, reason string) {
		closeOnce.Do(func() {
			// Send clean WebSocket close frames BEFORE cancelling ctx so
			// coder/websocket delivers status 4410 instead of abruptly closing TCP.
			_ = clientConn.Close(code, reason)
			_ = peerConn.Close(websocket.StatusNormalClosure, reason)
			stop()
		})
	}

	done := make(chan struct{})
	if busCh != nil {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-s.stopping():
					closeBoth(websocket.StatusGoingAway, "server stopping")
					return
				case ev, ok := <-busCh:
					if !ok {
						return
					}
					if isDeviceDisconnectedEvent(ev, peer.ID) {
						closeBoth(websocket.StatusCode(4410), "laptop offline")
						return
					}
				}
			}
		}()
	}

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
	go func() {
		pump(clientConn, peerConn)
		close(done)
	}()
	go pump(peerConn, clientConn)

	select {
	case <-errCh: //nolint:errcheck // either pump ending is enough to close both sides
	case <-ctx.Done():
	}
	closeBoth(websocket.StatusCode(4410), "laptop offline")
	<-done
}
