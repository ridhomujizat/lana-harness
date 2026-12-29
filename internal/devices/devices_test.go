package devices

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreLifecycleAndLegacyAutoMigration(t *testing.T) {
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

	// "auto" is no longer a valid connection mode.
	if ValidConnection("auto") {
		t.Fatalf("expected ValidConnection(\"auto\") == false")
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
		Connection: ConnectionTailscale,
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

	// UpdateAddress updates Tailscale host manually.
	updated, err := s.UpdateAddress(p.ID, ConnectionTailscale, "new-nix.tail.ts.net", 18301)
	if err != nil || updated.Host != "new-nix.tail.ts.net" {
		t.Fatalf("UpdateAddress tailscale failed: updated=%+v err=%v", updated, err)
	}
	// Switching a Tailscale peer without a pinned LAN cert to LAN is rejected.
	if _, err := s.UpdateAddress(p.ID, ConnectionLAN, "192.168.1.20:18301", 18301); err == nil {
		t.Fatalf("expected error switching unpinned Tailscale peer to LAN")
	}

	// Legacy "auto" records on disk migrate cleanly to tailscale or lan.
	legacyPath := filepath.Join(dir, "legacy.json")
	legacyJSON := `{
  "version": 1,
  "self_id": "d_11111111",
  "name": "Mac",
  "peers": [
    {"id": "d_ts000001", "name": "TS", "host": "nix.ts.net", "connection": "auto", "secret_in": "a", "secret_out": "b"},
    {"id": "d_lan00001", "name": "LAN", "host": "", "lan_addrs": ["192.168.1.20"], "lan_port": 18301, "cert_sha256": "deadbeef", "connection": "auto", "secret_in": "c", "secret_out": "d"}
  ]
}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sLegacy, err := OpenStore(legacyPath)
	if err != nil {
		t.Fatalf("OpenStore legacy: %v", err)
	}
	if got, _ := sLegacy.FindByID("d_ts000001"); got.Connection != ConnectionTailscale {
		t.Fatalf("legacy TS peer migrated to %q, want tailscale", got.Connection)
	}
	if got, _ := sLegacy.FindByID("d_lan00001"); got.Connection != ConnectionLAN {
		t.Fatalf("legacy LAN peer migrated to %q, want lan", got.Connection)
	}
	// Manual LAN address update works on a LAN peer.
	lanUpd, err := sLegacy.UpdateAddress("d_lan00001", ConnectionLAN, "192.168.1.99:18302", 18301)
	if err != nil || lanUpd.PrimaryLANAddr() != "192.168.1.99:18302" {
		t.Fatalf("UpdateAddress LAN failed: upd=%+v err=%v", lanUpd, err)
	}

	// Remove works.
	if removed, err := s.Remove(p.ID); err != nil || !removed {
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
	req, err := pm.StartIncoming(from, "nadia@github", false, "")
	if err != nil {
		t.Fatalf("StartIncoming: %v", err)
	}
	if len(req.Code) != 6 {
		t.Fatalf("code length = %d, want 6", len(req.Code))
	}
	// Second concurrent start fails.
	if _, err := pm.StartIncoming(from, "nadia@github", false, ""); !IsPairError(err, "pair_pending") {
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
		r, err := pm.StartIncoming(from, "nadia@github", false, "")
		if err != nil {
			t.Fatalf("start %d: %v", i+2, err)
		}
		if !pm.DeclineIncoming(r.ID) {
			t.Fatalf("decline %d failed", i+2)
		}
	}
	if _, err := pm.StartIncoming(from, "nadia@github", false, ""); !IsPairError(err, "too_many_requests") {
		t.Fatalf("6th start: want too_many_requests, got %v", err)
	}

	// Advance past window, test expiry and Tailscale success.
	now = now.Add(PairRateWindow + time.Second)
	req, err = pm.StartIncoming(from, "nadia@github", false, "")
	if err != nil {
		t.Fatalf("after window start: %v", err)
	}
	now = now.Add(PairTTL + time.Second)
	if _, _, err := pm.FinishIncoming(PairFinishInput{RequestID: req.ID, Code: req.Code, Secret: "sec"}); !IsPairError(err, "pair_expired") {
		t.Fatalf("expired finish: want pair_expired, got %v", err)
	}

	req, err = pm.StartIncoming(from, "nadia@github", false, "")
	if err != nil {
		t.Fatalf("final Tailscale start: %v", err)
	}
	peerTS, secretIn, err := pm.FinishIncoming(PairFinishInput{
		RequestID: req.ID,
		Code:      req.Code,
		Secret:    "sec_out_from_peer",
		TSHost:    "mac.ts.net",
		LANAddrs:  []string{"192.168.1.9"}, // must be ignored for Tailscale pairing
		LANPort:   18301,
	})
	if err != nil {
		t.Fatalf("FinishIncoming TS success: %v", err)
	}
	if secretIn == "" || peerTS.Connection != ConnectionTailscale || len(peerTS.LANAddrs) != 0 || peerTS.CertSHA256 != "" {
		t.Fatalf("unexpected Tailscale linked peer: %+v", peerTS)
	}

	// LAN pairing saves ConnectionLAN and cert pin, ignoring Tailscale host.
	fromLAN := PairFrom{ID: "d_22334455", Name: "Home PC", Version: "0.6.0-beta.39", CertSHA256: "initcert"}
	reqLAN, err := pm.StartIncoming(fromLAN, "", true, "targetcert")
	if err != nil {
		t.Fatalf("StartIncoming LAN: %v", err)
	}
	if !reqLAN.FromLAN || reqLAN.TargetCertSHA256 != "targetcert" {
		t.Fatalf("unexpected LAN incoming request: %+v", reqLAN)
	}
	peerLAN, _, err := pm.FinishIncoming(PairFinishInput{
		RequestID:  reqLAN.ID,
		Code:       reqLAN.Code,
		Secret:     "sec_lan_out",
		CertSHA256: "abc123",
		LANAddrs:   []string{"192.168.1.20"},
		LANPort:    18301,
	})
	if err != nil {
		t.Fatalf("FinishIncoming LAN: %v", err)
	}
	if peerLAN.Connection != ConnectionLAN || peerLAN.CertSHA256 != "abc123" || peerLAN.Host != "" || peerLAN.PrimaryLANAddr() != "192.168.1.20:18301" {
		t.Fatalf("unexpected LAN linked peer: %+v", peerLAN)
	}
	if len(ch) == 0 {
		t.Fatalf("expected pairing events on bus")
	}
}

func TestFeaturesMissing(t *testing.T) {
	got := Missing(LocalFeatures(), []string{FeatureWorkbench, FeatureChats})
	if len(got) != 5 {
		t.Fatalf("Missing = %v, want 5 features", got)
	}
}

func TestManualConnectDisconnectAndNoFallback(t *testing.T) {
	s, _ := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	home := t.TempDir()
	cert, err := LoadOrCreateLANCert(home, s.SelfID())
	if err != nil {
		t.Fatalf("LoadOrCreateLANCert: %v", err)
	}

	var lanHits atomic.Int32
	lanSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lanHits.Add(1)
		if r.URL.Path == "/v1/peer/status" {
			_ = json.NewEncoder(w).Encode(StatusResponse{
				ID:           "d_peer1111",
				Name:         "Home PC",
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

	var tsHits atomic.Int32
	tsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tsHits.Add(1)
		_ = json.NewEncoder(w).Encode(StatusResponse{
			ID:           "d_peer1111",
			Name:         "Home PC",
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

	// Even if Host is also populated, ConnectionLAN must NEVER fall back to Tailscale.
	peer := Peer{
		ID:         "d_peer1111",
		Name:       "Home PC",
		Host:       strings.TrimPrefix(tsSrv.URL, "https://"),
		SecretIn:   "in",
		SecretOut:  "out",
		Connection: ConnectionLAN,
		LANAddrs:   []string{ip},
		LANPort:    port,
		CertSHA256: cert.Fingerprint,
	}
	_ = s.Add(peer)

	paths := NewPathManager(s, tsSrv.Client().Transport)
	client := NewClient(s, paths)
	bus := NewBus()
	mon := NewMonitor(s, client, bus)
	// Match production cmd/lana/devices.go wiring: client.OnFailed = mon.MarkFailed
	// must NOT bypass OfflineThreshold=3 during /v1/peer/status polls.
	client.OnFailed = mon.MarkFailed

	// 1. Disconnected at startup: PollAll sends ZERO requests.
	mon.PollAll(context.Background())
	if lanHits.Load() != 0 || tsHits.Load() != 0 {
		t.Fatalf("expected 0 requests while disconnected, got lan=%d ts=%d", lanHits.Load(), tsHits.Load())
	}
	if st, _ := mon.Get(peer.ID); st.Connected || st.Status != "offline" {
		t.Fatalf("expected disconnected/offline at startup, got %+v", st)
	}

	// 2. Explicit Connect succeeds over pinned LAN cert and marks online.
	st, err := mon.Connect(context.Background(), peer.ID)
	if err != nil || !st.Connected || st.Status != "online" {
		t.Fatalf("Connect failed: st=%+v err=%v", st, err)
	}
	if lanHits.Load() != 1 || tsHits.Load() != 0 {
		t.Fatalf("expected 1 LAN hit and 0 TS hits, got lan=%d ts=%d", lanHits.Load(), tsHits.Load())
	}

	// 3. Explicit Disconnect stops background polling.
	st, ok := mon.Disconnect(peer.ID)
	if !ok || st.Connected || st.Status != "offline" {
		t.Fatalf("Disconnect failed: ok=%v st=%+v", ok, st)
	}
	before := lanHits.Load()
	mon.PollAll(context.Background())
	if lanHits.Load() != before {
		t.Fatalf("PollAll polled disconnected peer! before=%d after=%d", before, lanHits.Load())
	}

	// 4. Wrong certificate on LAN fails Connect and NEVER falls back to Tailscale.
	peerBadCert := peer
	peerBadCert.CertSHA256 = strings.Repeat("0", 64)
	_ = s.Add(peerBadCert)
	if _, err := mon.Connect(context.Background(), peer.ID); err == nil {
		t.Fatalf("expected Connect to fail with wrong cert pin")
	}
	if tsHits.Load() != 0 {
		t.Fatalf("LAN peer must NEVER auto-fallback to Tailscale, got %d TS hits", tsHits.Load())
	}
	if mon.IsConnected(peer.ID) {
		t.Fatalf("peer must remain disconnected after failed Connect")
	}

	// 5. Re-connect with valid cert, then simulate Wi-Fi drop (3 poll failures):
	// monitor disconnects automatically and stops polling until manual Connect.
	_ = s.Add(peer)
	if _, err := mon.Connect(context.Background(), peer.ID); err != nil {
		t.Fatalf("re-connect failed: %v", err)
	}
	lanSrv.Close()
	mon.PollAll(context.Background())
	mon.PollAll(context.Background())
	if !mon.IsConnected(peer.ID) {
		t.Fatalf("should still be connected after 2 failures")
	}
	mon.PollAll(context.Background())
	if mon.IsConnected(peer.ID) {
		t.Fatalf("expected auto-disconnect after 3 failures")
	}
	if st, _ := mon.Get(peer.ID); st.Status != "offline" || st.Connected {
		t.Fatalf("expected offline+disconnected after 3 failures, got %+v", st)
	}

	// 6. A task step brings a broken link back, at most once per PollInterval,
	// and one failed call of the step does not end the link.
	back := httptest.NewUnstartedServer(lanSrv.Config.Handler)
	_ = back.Listener.Close()
	if back.Listener, err = net.Listen("tcp", lanSrv.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	back.TLS = &tls.Config{Certificates: []tls.Certificate{cert.Cert}}
	back.StartTLS()
	now := time.Now()
	mon.now = func() time.Time { return now }
	if !mon.Reconnect(context.Background(), peer.ID) || !mon.IsConnected(peer.ID) {
		t.Fatal("the broken link did not come back")
	}
	back.Close()
	if err := client.Orchestration(context.Background(), peer, http.MethodGet, "attempts/a", time.Second, nil, nil); err == nil || !mon.IsConnected(peer.ID) {
		t.Fatalf("one failed call ended the link: %v", err)
	}
	client.OnFailed(peer.ID)
	if hits := lanHits.Load(); mon.Reconnect(context.Background(), peer.ID) || lanHits.Load() != hits {
		t.Fatal("tried again too soon")
	}
	now = now.Add(PollInterval)
	if mon.Reconnect(context.Background(), peer.ID) || !mon.states[peer.ID].retried.Equal(now) {
		t.Fatal("expected one failed try")
	}

	// 7. A link that the owner disconnected stays down.
	mon.Disconnect(peer.ID)
	now = now.Add(PollInterval)
	if mon.Reconnect(context.Background(), peer.ID) || mon.states[peer.ID].retried.Equal(now) {
		t.Fatal("reconnected against the choice of the owner")
	}
}

func TestLANServerStaysOpenForWork(t *testing.T) {
	dir := t.TempDir()
	s, _ := OpenStore(filepath.Join(dir, "devices.json"))
	cert, err := LoadOrCreateLANCert(dir, s.SelfID())
	if err != nil {
		t.Fatal(err)
	}
	l := NewLANServer(s, cert, 0, "0.6.0", http.NotFoundHandler())
	defer l.Stop()
	now := time.Now()
	l.SetClock(func() time.Time { return now })
	l.TouchInbound("d_a")
	l.HoldInbound("d_b")
	l.TouchInbound("d_b") // A status poll must not shorten it.
	now = now.Add(LANInboundLease + time.Second)
	if !l.PeerRoutesOpen() {
		t.Fatal("closed while a step runs")
	}
	now = now.Add(LANWorkLease)
	if l.PeerRoutesOpen() {
		t.Fatal("still open long after the step")
	}
	l.HoldInbound("d_b")
	l.DropInbound("d_b")
	if l.PeerRoutesOpen() {
		t.Fatal("open after the owner disconnected")
	}
}

func TestLANServerClosedByDefaultAndExplicitLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, _ := OpenStore(filepath.Join(dir, "devices.json"))
	cert, err := LoadOrCreateLANCert(dir, s.SelfID())
	if err != nil {
		t.Fatalf("LoadOrCreateLANCert: %v", err)
	}
	// Even with a paired LAN peer in devices.json, LAN listener stays CLOSED when disconnected.
	_ = s.Add(Peer{
		ID:         "d_lan00011",
		Name:       "Home PC",
		Connection: ConnectionLAN,
		LANAddrs:   []string{"192.168.1.20"},
		LANPort:    18301,
		CertSHA256: "abc",
		SecretIn:   "in",
		SecretOut:  "out",
	})

	var activeOutbound atomic.Bool
	lanSrv := NewLANServer(s, cert, 0, "0.6.0", http.NotFoundHandler())
	// Use an ephemeral port via a free port check or high port for test isolation.
	lanSrv.port = 18391
	lanSrv.SetHasActiveLAN(activeOutbound.Load)
	defer lanSrv.Stop()

	if err := lanSrv.Reconcile(); err != nil {
		t.Fatalf("initial Reconcile: %v", err)
	}
	if lanSrv.IsOpen() {
		t.Fatalf("LAN listener must be CLOSED by default when no peer is connected and pairing is off")
	}

	// Allow LAN pairing opens the listener and enables pairing window.
	if _, err := lanSrv.AllowPairing(time.Minute); err != nil {
		t.Fatalf("AllowPairing: %v", err)
	}
	if !lanSrv.IsOpen() || !lanSrv.PairingAllowed() {
		t.Fatalf("expected listener open & pairing allowed")
	}

	// Disabling pairing closes listener when no active LAN connections exist.
	lanSrv.DisablePairing()
	if lanSrv.IsOpen() || lanSrv.PairingAllowed() {
		t.Fatalf("expected listener closed after DisablePairing")
	}

	// Active outbound LAN connection opens listener, and disconnecting closes it.
	activeOutbound.Store(true)
	if err := lanSrv.Reconcile(); err != nil {
		t.Fatalf("Reconcile with active outbound: %v", err)
	}
	if !lanSrv.IsOpen() {
		t.Fatalf("expected listener open while LAN peer is connected")
	}
	activeOutbound.Store(false)
	if err := lanSrv.Reconcile(); err != nil {
		t.Fatalf("Reconcile after disconnect: %v", err)
	}
	if lanSrv.IsOpen() {
		t.Fatalf("expected listener closed immediately after LAN disconnect")
	}

	// Inbound LAN lease keeps listener open until DropInbound.
	lanSrv.TouchInbound("d_lan00011")
	if err := lanSrv.Reconcile(); err != nil {
		t.Fatalf("Reconcile with inbound lease: %v", err)
	}
	if !lanSrv.IsOpen() {
		t.Fatalf("expected listener open with active inbound lease")
	}
	lanSrv.DropInbound("d_lan00011")
	if lanSrv.IsOpen() {
		t.Fatalf("expected listener closed immediately after DropInbound")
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
	if _, err := mon.Connect(context.Background(), peer.ID); !errors.Is(err, ErrPeerUnknown) {
		t.Fatalf("expected ErrPeerUnknown, got %v", err)
	}
	st, _ := mon.Get(peer.ID)
	if st.Connected || st.Status != "offline" || !st.UnlinkedRemotely {
		t.Fatalf("expected disconnected + offline + unlinked_remotely, got %+v", st)
	}
}

func TestStatusEventPropagatesPeerRename(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	peer := Peer{
		ID:         "d_rename01",
		Name:       "Old Name",
		Host:       "peer.tail.ts.net",
		SecretIn:   "in",
		SecretOut:  "out",
		Connection: ConnectionTailscale,
	}
	if err := s.Add(peer); err != nil {
		t.Fatal(err)
	}
	bus := NewBus()
	ch, unsub := bus.Subscribe()
	defer unsub()

	mon := NewMonitor(s, nil, bus)
	mon.MarkSuccess(peer, StatusResponse{
		ID:       peer.ID,
		Name:     "Old Name",
		Version:  "0.6.0",
		Protocol: ProtocolVersion,
		Features: LocalFeatures(),
	}, 10)
	// Drain initial online event.
	select {
	case ev := <-ch:
		data, ok := ev.Data.(StatusEventData)
		if !ok || data.Name != "Old Name" {
			t.Fatalf("unexpected initial status event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for initial status event")
	}

	// Simulate peer rename reported on next poll.
	mon.MarkSuccess(peer, StatusResponse{
		ID:       peer.ID,
		Name:     "Workstation",
		Version:  "0.6.0",
		Protocol: ProtocolVersion,
		Features: LocalFeatures(),
	}, 12)
	select {
	case ev := <-ch:
		data, ok := ev.Data.(StatusEventData)
		if !ok || data.ID != peer.ID || data.Name != "Workstation" {
			t.Fatalf("expected live rename status event, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected device/status event when peer name changed")
	}
}

func TestMemorySyncKeepsTheListenerOpenForItselfOnly(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := LoadOrCreateLANCert(t.TempDir(), store.SelfID())
	if err != nil {
		t.Fatal(err)
	}
	lan := NewLANServer(store, cert, 18397, "test", http.NotFoundHandler())
	defer lan.Stop()
	on := true
	lan.SetHasMemorySync(func() bool { return on })
	if err := lan.Reconcile(); err != nil {
		t.Fatal(err)
	}
	if !lan.IsOpen() || lan.PeerRoutesOpen() {
		t.Fatal("want an open listener for the memory routes only")
	}
	lan.TouchInbound("d_1")
	if !lan.PeerRoutesOpen() {
		t.Fatal("a connected laptop may use the other routes")
	}
	lan.DropInbound("d_1")
	if !lan.IsOpen() || lan.PeerRoutesOpen() {
		t.Fatal("back to the memory routes only")
	}
	on = false
	if err := lan.Reconcile(); err != nil {
		t.Fatal(err)
	}
	if lan.IsOpen() {
		t.Fatal("the listener must close with sync off")
	}
}

func TestMemoryFailureKeepsTheLaptopConnected(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	peer := Peer{ID: "d_1", Name: "nix", SecretIn: "i", SecretOut: "o", Connection: ConnectionLAN, LANAddrs: []string{"127.0.0.1"}, LANPort: 1, CertSHA256: "x"}
	client := NewClient(store, nil)
	client.OnFailed = func(string) { t.Error("disconnected") }
	if err := client.Memory(context.Background(), peer, "check", time.Second, map[string]any{}, nil); !errors.Is(err, ErrLaptopOffline) {
		t.Fatal(err)
	}
	if a, b := client.Paths.Candidates(peer), client.Paths.Candidates(peer); a[0].Transport != b[0].Transport {
		t.Fatal("every request opens a new connection pool")
	}
}

// answer is a laptop without a network.
type answer func(http.ResponseWriter, *http.Request)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	a(rec, r)
	return rec.Result(), nil
}

func TestOrchestrationRange(t *testing.T) {
	const file = "0123456789"
	client := NewClient(nil, NewPathManager(nil, answer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(file))
	})))
	peer := Peer{ID: "b", Host: "b.example.ts.net", Connection: ConnectionTailscale}
	for name, tc := range map[string]struct {
		offset int64
		tag    string
		from   int64
	}{
		"from the start":   {},
		"the rest":         {offset: 4, tag: `"v1"`, from: 4},
		"another file":     {offset: 4, tag: `"v0"`},
		"no tag was given": {offset: 4},
	} {
		body, from, tag, err := client.OrchestrationRange(t.Context(), peer, "attempts/a/commits", tc.offset, tc.tag)
		if err != nil {
			t.Fatal(name, err)
		}
		got, _ := io.ReadAll(body)
		_ = body.Close()
		if from != tc.from || tag != `"v1"` || string(got) != file[tc.from:] {
			t.Errorf("%s: %q from %d, tag %s", name, got, from, tag)
		}
	}
	_, _, _, err := client.OrchestrationRange(t.Context(), peer, "attempts/a/commits", 10, `"v1"`)
	var refused *APIError
	if err == nil || errors.As(err, &refused) {
		t.Fatalf("a part without a rest must start again, not fail: %v", err)
	}
}
