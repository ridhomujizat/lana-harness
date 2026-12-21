package devices

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreLifecycleAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")

	s, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore missing: %v", err)
	}
	if !strings.HasPrefix(s.SelfID(), "d_") || len(s.SelfID()) != 10 {
		t.Fatalf("unexpected SelfID %q", s.SelfID())
	}
	if len(s.Peers()) != 0 {
		t.Fatalf("expected empty peers")
	}

	in, _ := NewSecret()
	out, _ := NewSecret()
	p := Peer{
		ID:         "d_91be04aa",
		Name:       "NixOS laptop",
		Host:       "nixos-laptop.tail.ts.net",
		Login:      "nadia@github",
		SecretIn:   in,
		SecretOut:  out,
		Connection: ConnectionAuto,
		LANAddrs:   []string{"192.168.1.12"},
		LANPort:    18301,
		CertSHA256: "deadbeef",
	}
	if err := s.Add(p); err != nil {
		t.Fatalf("Add: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}
	if got, ok := s.FindBySecret(in); !ok || got.ID != p.ID {
		t.Fatalf("FindBySecret failed: ok=%v got=%+v", ok, got)
	}
	if _, ok := s.FindBySecret("wrong"); ok {
		t.Fatalf("FindBySecret matched wrong secret")
	}

	// Reload from disk.
	s2, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if s2.SelfID() != s.SelfID() || len(s2.Peers()) != 1 {
		t.Fatalf("reload mismatch: id=%s peers=%d", s2.SelfID(), len(s2.Peers()))
	}
	if _, err := s2.UpdateConnection(p.ID, ConnectionTailscale); err != nil {
		t.Fatalf("UpdateConnection: %v", err)
	}
	if s2.AnyAllowsLAN() {
		t.Fatalf("expected AnyAllowsLAN false for tailscale-only")
	}
	if removed, err := s2.Remove(p.ID); err != nil || !removed {
		t.Fatalf("Remove: removed=%v err=%v", removed, err)
	}

	// Corrupt file fails cleanly.
	corrupt := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(corrupt); err == nil {
		t.Fatalf("expected error on corrupt devices.json")
	}
}

func TestPairingFlowTriesExpiryRateLimit(t *testing.T) {
	s, _ := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	bus := NewBus()
	ch, unsub := bus.Subscribe()
	defer unsub()
	pm := NewPairManager(s, bus)
	now := time.Unix(1_700_000_000, 0).UTC()
	pm.SetClock(func() time.Time { return now })

	from := PairFrom{ID: "d_aabbccdd", Name: "Mac", Host: "mac.ts.net", Version: "0.6.0-beta.39"}
	req, err := pm.StartIncoming(from, "nadia@github")
	if err != nil {
		t.Fatalf("StartIncoming: %v", err)
	}
	if len(req.Code) != 6 {
		t.Fatalf("code length = %d, want 6", len(req.Code))
	}
	// Second concurrent start fails.
	if _, err := pm.StartIncoming(from, "nadia@github"); !IsPairError(err, "pair_pending") {
		t.Fatalf("want pair_pending, got %v", err)
	}

	// 4 wrong codes decrement tries_left; 5th cancels.
	for i := 1; i <= 4; i++ {
		_, _, err := pm.FinishIncoming(PairFinishInput{RequestID: req.ID, Code: "000000", Secret: "sec_caller"})
		var pe *PairError
		if !errors.As(err, &pe) || pe.Code != "invalid_code" {
			t.Fatalf("try %d: want invalid_code, got %v", i, err)
		}
		if pe.Details["tries_left"] != PairMaxTries-i {
			t.Fatalf("try %d: tries_left=%v, want %d", i, pe.Details["tries_left"], PairMaxTries-i)
		}
	}
	if _, _, err := pm.FinishIncoming(PairFinishInput{RequestID: req.ID, Code: "000000", Secret: "sec_caller"}); !IsPairError(err, "pair_cancelled") {
		t.Fatalf("5th wrong try: want pair_cancelled, got %v", err)
	}

	// Rate limit: 5 starts in 10 minutes (we already used 1).
	for i := 0; i < 4; i++ {
		r, err := pm.StartIncoming(from, "nadia@github")
		if err != nil {
			t.Fatalf("start %d: %v", i+2, err)
		}
		if !pm.DeclineIncoming(r.ID) {
			t.Fatalf("decline %d failed", i+2)
		}
	}
	if _, err := pm.StartIncoming(from, "nadia@github"); !IsPairError(err, "too_many_requests") {
		t.Fatalf("6th start: want too_many_requests, got %v", err)
	}

	// Advance past window, test expiry and success.
	now = now.Add(PairRateWindow + time.Second)
	req, err = pm.StartIncoming(from, "nadia@github")
	if err != nil {
		t.Fatalf("after window start: %v", err)
	}
	now = now.Add(PairTTL + time.Second)
	if _, _, err := pm.FinishIncoming(PairFinishInput{RequestID: req.ID, Code: req.Code, Secret: "sec"}); !IsPairError(err, "pair_expired") {
		t.Fatalf("expired finish: want pair_expired, got %v", err)
	}

	req, err = pm.StartIncoming(from, "nadia@github")
	if err != nil {
		t.Fatalf("final start: %v", err)
	}
	peer, secretIn, err := pm.FinishIncoming(PairFinishInput{
		RequestID:  req.ID,
		Code:       req.Code,
		Secret:     "sec_out_from_peer",
		CertSHA256: "abc123",
		LANAddrs:   []string{"192.168.1.9"},
		LANPort:    18301,
	})
	if err != nil {
		t.Fatalf("FinishIncoming success: %v", err)
	}
	if secretIn == "" || peer.SecretOut != "sec_out_from_peer" || peer.CertSHA256 != "abc123" {
		t.Fatalf("unexpected linked peer: %+v", peer)
	}
	// Ensure pairing events were emitted.
	if len(ch) == 0 {
		t.Fatalf("expected pairing events on bus")
	}
}

func TestFeaturesMissing(t *testing.T) {
	got := Missing(LocalFeatures(), []string{FeatureWorkbench, FeatureChats})
	if len(got) != 3 {
		t.Fatalf("Missing = %v, want 3 features", got)
	}
}

func TestPathPinningAndAutoFallback(t *testing.T) {
	s, _ := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	home := t.TempDir()
	cert, err := LoadOrCreateLANCert(home, s.SelfID())
	if err != nil {
		t.Fatalf("LoadOrCreateLANCert: %v", err)
	}
	// Start TLS LAN test server.
	lanSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/peer/status" {
			_ = json.NewEncoder(w).Encode(StatusResponse{
				ID:           "d_peer1111",
				Name:         "NixOS",
				Version:      "0.6.0-beta.39",
				Protocol:     1,
				Features:     LocalFeatures(),
				AllowInbound: true,
			})
			return
		}
		http.NotFound(w, r)
	}))
	lanSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert.Cert}}
	lanSrv.StartTLS()
	defer lanSrv.Close()

	// Tailscale fallback server.
	var tsHits atomic.Int32
	tsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tsHits.Add(1)
		_ = json.NewEncoder(w).Encode(StatusResponse{
			ID:           "d_peer1111",
			Name:         "NixOS",
			Version:      "0.6.0-beta.39",
			Protocol:     1,
			Features:     LocalFeatures(),
			AllowInbound: true,
		})
	}))
	defer tsSrv.Close()

	ip, port, err := ParseLANAddr(lanSrv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("ParseLANAddr: %v", err)
	}

	peer := Peer{
		ID:         "d_peer1111",
		Name:       "NixOS",
		Host:       strings.TrimPrefix(tsSrv.URL, "https://"),
		SecretIn:   "in",
		SecretOut:  "out",
		Connection: ConnectionAuto,
		LANAddrs:   []string{ip},
		LANPort:    port,
		CertSHA256: cert.Fingerprint,
	}
	_ = s.Add(peer)

	paths := NewPathManager(s, tsSrv.Client().Transport)
	client := NewClient(s, paths)
	bus := NewBus()
	ch, unsub := bus.Subscribe()
	defer unsub()
	mon := NewMonitor(s, client, bus)

	// 1. Auto prefers LAN when pinned cert matches.
	mon.PollAll(context.Background())
	if ep, ok := paths.LastEndpoint(peer.ID); !ok || ep.Path != PathLAN {
		t.Fatalf("expected LAN path, got ok=%v ep=%+v", ok, ep)
	}
	if tsHits.Load() != 0 {
		t.Fatalf("expected 0 Tailscale hits while LAN works, got %d", tsHits.Load())
	}
	st, _ := mon.Get(peer.ID)
	if st.Status != "online" {
		t.Fatalf("expected online, got %s", st.Status)
	}
	// Drain initial online event.
	<-ch

	// 2. Wrong certificate on LAN falls back silently to Tailscale with NO offline event.
	peerBadCert := peer
	peerBadCert.CertSHA256 = strings.Repeat("0", 64)
	_ = s.Add(peerBadCert)
	mon.PollAll(context.Background())
	if ep, ok := paths.LastEndpoint(peer.ID); !ok || ep.Path != PathTailscale {
		t.Fatalf("expected fallback to Tailscale, got ok=%v ep=%+v", ok, ep)
	}
	if tsHits.Load() == 0 {
		t.Fatalf("expected Tailscale fallback hit")
	}
	select {
	case ev := <-ch:
		t.Fatalf("path switch must not emit status event, got %+v", ev)
	default:
	}

	// 3. Home-network-only refuses bad cert and goes offline after 3 failures.
	peerLANOnly := peerBadCert
	peerLANOnly.Connection = ConnectionLAN
	_ = s.Add(peerLANOnly)
	paths.ClearLast(peer.ID)
	mon.PollAll(context.Background())
	mon.PollAll(context.Background())
	st, _ = mon.Get(peer.ID)
	if st.Status != "online" {
		t.Fatalf("should still be online after 2 failures, got %s", st.Status)
	}
	mon.PollAll(context.Background())
	st, _ = mon.Get(peer.ID)
	if st.Status != "offline" {
		t.Fatalf("expected offline after 3 failures, got %s", st.Status)
	}
}

func TestMonitorUnlinkedRemotely(t *testing.T) {
	s, _ := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "peer_unknown", "message": "unknown"}})
	}))
	defer srv.Close()
	peer := Peer{
		ID:         "d_gone0001",
		Name:       "Gone",
		Host:       strings.TrimPrefix(srv.URL, "https://"),
		SecretOut:  "stale",
		Connection: ConnectionTailscale,
	}
	_ = s.Add(peer)
	paths := NewPathManager(s, srv.Client().Transport)
	client := NewClient(s, paths)
	mon := NewMonitor(s, client, NewBus())
	mon.PollAll(context.Background())
	st, _ := mon.Get(peer.ID)
	if st.Status != "offline" || !st.UnlinkedRemotely {
		t.Fatalf("expected offline + unlinked_remotely, got %+v", st)
	}
}
