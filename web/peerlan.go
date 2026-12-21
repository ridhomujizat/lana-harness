package web

import (
	"context"
	"net/http"
	"strings"
)

// PeerLANHandler builds the HTTP handler served by the TLS 1.3 home-network
// peer listener (spec 95 §4a). It serves only /v1/peer/* and allowlisted
// proxied target routes (API-MDV-050). Browser routes always return 404.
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
				ctx := context.WithValue(r.Context(), peerContextKey, peerIdentity{FromLAN: true})
				s.mux.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			secret, ok := extractPeerSecret(r)
			if !ok {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
				return
			}
			peer, ok := rt.Store.FindBySecret(secret)
			if !ok {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "unknown or revoked peer secret")
				return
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
			secret, ok := extractPeerSecret(r)
			if !ok {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "peer authentication required")
				return
			}
			peer, ok := rt.Store.FindBySecret(secret)
			if !ok {
				writeAPIError(w, http.StatusUnauthorized, "peer_unknown", "unknown or revoked peer secret")
				return
			}
			ctx := context.WithValue(r.Context(), peerContextKey, peerIdentity{ID: peer.ID, Name: peer.Name, FromLAN: true})
			s.mux.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		http.NotFound(w, r)
	})
}
