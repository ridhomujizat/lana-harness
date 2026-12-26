package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/devices"
)

// PeerLANHandler builds the HTTP handler served by the TLS 1.3 local-network
// peer listener. It serves only /v1/peer/* and allowlisted proxied target
// routes. Browser routes always return 404.
//
// Security rules:
//   - Pairing routes (/v1/peer/hello, /v1/peer/pair/*) are rejected unless the
//     user explicitly enabled "Allow LAN pairing" (5-minute window).
//   - Authenticated peer routes require a valid Lana-Peer secret belonging to
//     a peer configured for LAN (never a Tailscale-only peer).
//   - While the listener is open for shared memory alone, only the memory
//     routes answer (spec 97 REQ-MSY-031).
func (s *Server) PeerLANHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt := s.devicesRuntime()
		if rt == nil || rt.Store == nil {
			http.NotFound(w, r)
			return
		}
		path := r.URL.Path
		if isPeerPath(path) {
			if isPeerPairingPath(path) {
				if rt.LAN != nil && !rt.LAN.PairingAllowed() {
					writeAPIError(w, http.StatusForbidden, "lan_pairing_disabled", "LAN pairing is not enabled on this laptop. Click Allow LAN pairing in Settings → Devices.")
					return
				}
				ctx := context.WithValue(r.Context(), peerContextKey, peerIdentity{FromLAN: true})
				s.mux.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			peer, ok := authenticateLANPeer(w, r, rt)
			if !ok {
				return
			}
			if rt.LAN != nil && path != "/v1/peer/disconnect" && path != "/v1/peer/unlink" && !isPeerMemoryPath(path) {
				if !lanPeerRoutesOpen(w, rt) {
					return
				}
				if strings.HasPrefix(path, "/v1/peer/orchestration/attempts/") {
					rt.LAN.HoldInbound(peer.ID)
				} else {
					rt.LAN.TouchInbound(peer.ID)
				}
			}
			ctx := context.WithValue(r.Context(), peerContextKey, peerIdentity{ID: peer.ID, Name: peer.Name, FromLAN: true})
			s.mux.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if strings.HasPrefix(path, "/v1/") {
			rel := strings.TrimPrefix(path, "/v1/")
			if !isPeerAllowedRoute(r.Method, rel) {
				http.NotFound(w, r)
				return
			}
			peer, ok := authenticateLANPeer(w, r, rt)
			if !ok {
				return
			}
			if rt.LAN != nil {
				if !lanPeerRoutesOpen(w, rt) {
					return
				}
				rt.LAN.TouchInbound(peer.ID)
			}
			ctx := context.WithValue(r.Context(), peerContextKey, peerIdentity{ID: peer.ID, Name: peer.Name, FromLAN: true})
			s.mux.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		http.NotFound(w, r)
	})
}

// lanPeerRoutesOpen writes the refusal when it returns false.
func lanPeerRoutesOpen(w http.ResponseWriter, rt *DevicesRuntime) bool {
	if rt.LAN.PeerRoutesOpen() {
		return true
	}
	writeAPIError(w, http.StatusForbidden, "not_connected", "This laptop only syncs shared memory now. Click Connect or Allow LAN pairing in Settings → Devices on it.")
	return false
}

func authenticateLANPeer(w http.ResponseWriter, r *http.Request, rt *DevicesRuntime) (devices.Peer, bool) {
	secret, ok := extractPeerSecret(r)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
		return devices.Peer{}, false
	}
	peer, ok := rt.Store.FindBySecret(secret)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "unknown or revoked peer secret")
		return devices.Peer{}, false
	}
	if !devices.AllowsLAN(peer.Connection) {
		writeAPIError(w, http.StatusForbidden, "lan_not_allowed", "this laptop is configured for Tailscale only")
		return devices.Peer{}, false
	}
	return peer, true
}
