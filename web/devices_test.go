package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/tailscale"
)

type tsHeaderTransport struct {
	base   http.RoundTripper
	host   string
	login  string
}

func (t tsHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	cp := r.Clone(r.Context())
	cp.Header.Set("X-Forwarded-Host", t.host)
	cp.Header.Set("X-Forwarded-For", "100.64.0.9")
	cp.Header.Set("Tailscale-User-Login", t.login)
	return t.base.RoundTrip(cp)
}

func newTestDaemonForDevices(t *testing.T, tsHost, tsLogin string) (*Server, *DevicesRuntime) {
	t.Helper()
	home := t.TempDir()
	s, err := New(Config{Addr: "127.0.0.1:18300", Enabled: false, Home: home})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	store, err := devices.OpenStore(filepath.Join(home, "devices.json"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	cert, err := devices.LoadOrCreateLANCert(home, store.SelfID())
	if err != nil {
		t.Fatalf("LoadOrCreateLANCert: %v", err)
	}
	bus := devices.NewBus()
	pairing := devices.NewPairManager(store, bus)
	paths := devices.NewPathManager(store, nil)
	client := devices.NewClient(store, paths)
	mon := devices.NewMonitor(store, client, bus)
	rt := &DevicesRuntime{
		Store:   store,
		Bus:     bus,
		Pairing: pairing,
		Paths:   paths,
		Client:  client,
		Monitor: mon,
		Cert:    cert,
		Version: "0.6.0-beta.39",
		Counts:  func(context.Context) devices.Counts { return devices.Counts{Agents: 2, Spaces: 1} },
	}
	s.SetDevices(rt)
	s.SetDevicesConfig(core.DefaultDevicesConfig())
	ts := newRecordingTailscale()
	ts.status.DNSName = tsHost
	ts.status.Login = tsLogin
	s.SetTailscaleClient(ts)
	return s, rt
}

func TestPeerAllowlist(t *testing.T) {
	allowed := []struct{ m, p string }{
		{"GET", "workbench/sessions"},
		{"POST", "workbench/sessions"},
		{"GET", "workbench/sessions/s1/attach"},
		{"GET", "rooms"},
		{"GET", "rooms/stream"},
		{"POST", "rooms/lana/messages"},
		{"GET", "agents"},
		{"GET", "agents/lana/overview"},
		{"POST", "approvals/a1"},
		{"POST", "questions/q1"},
		{"GET", "knowledge/pages"},
		{"GET", "knowledge/graph"},
		{"GET", "projects"},
		{"GET", "projects/p1"},
		{"GET", "projects/p1/attachments"},
		{"GET", "projects/p1/attachments/notes/readme.md"},
		{"GET", "projects/p1/instructions"},
		{"GET", "sessions/s1/usage"},
		{"POST", "sessions/s1/compact"},
		{"GET", "sessions/s1/jobs"},
		{"POST", "sessions/s1/jobs/j1/stop"},
		{"POST", "sessions/s1/discussion/stop"},
	}
	for _, tc := range allowed {
		if !isPeerAllowedRoute(tc.m, tc.p) {
			t.Errorf("expected allowed: %s %s", tc.m, tc.p)
		}
	}
	denied := []struct{ m, p string }{
		{"POST", "workbench/agent-hook"},
		{"POST", "workbench/core"},
		{"GET", "secrets"},
		{"PUT", "config"},
		{"PUT", "devices/settings"},
		{"POST", "agents"},
		{"GET", "knowledge/review"},
		{"GET", "rooms/../secrets"},
		{"POST", "projects"},
		{"PATCH", "projects/p1"},
		{"DELETE", "projects/p1"},
		{"GET", "projects/candidates"},
		{"POST", "sessions/s1/usage"},
		{"GET", "sessions/s1/compact"},
		{"DELETE", "sessions/s1/jobs/j1"},
		{"GET", "sessions/s1/discussion/stop"},
	}
	for _, tc := range denied {
		if isPeerAllowedRoute(tc.m, tc.p) {
			t.Errorf("expected denied: %s %s", tc.m, tc.p)
		}
	}
}

func TestTwoDaemonPairStatusProxyUnlink(t *testing.T) {
	sA, rtA := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")
	sB, rtB := newTestDaemonForDevices(t, "nix.tail.ts.net", "nadia@github")

	srvB := httptest.NewTLSServer(sB.Handler())
	defer srvB.Close()
	hostB := strings.TrimPrefix(srvB.URL, "https://")

	// Update B's fake tailscale host to match the httptest server address.
	tsB := newRecordingTailscale()
	tsB.status.DNSName = hostB
	tsB.status.Login = "nadia@github"
	sB.SetTailscaleClient(tsB)

	trToB := tsHeaderTransport{base: srvB.Client().Transport, host: hostB, login: "nadia@github"}
	rtA.Paths = devices.NewPathManager(rtA.Store, trToB)
	rtA.Client = devices.NewClient(rtA.Store, rtA.Paths)
	rtA.Client.HTTP = &http.Client{Transport: trToB}
	rtA.Monitor = devices.NewMonitor(rtA.Store, rtA.Client, rtA.Bus)

	// 1. Wrong login is refused even with browser remote access off.
	reqBadLogin := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18300/v1/peer/hello", nil)
	reqBadLogin.RemoteAddr = "127.0.0.1:4444"
	reqBadLogin.Header.Set("X-Forwarded-Host", hostB)
	reqBadLogin.Header.Set("Tailscale-User-Login", "stranger@github")
	rr := httptest.NewRecorder()
	sB.Handler().ServeHTTP(rr, reqBadLogin)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("wrong login status=%d, want 403", rr.Code)
	}

	// 2. Pair start -> read code on B -> finish on B.
	hello, err := rtA.Client.Hello(context.Background(), hostB, 0)
	if err != nil || !hello.Lana || hello.ID != rtB.Store.SelfID() {
		t.Fatalf("Hello failed: %+v err=%v", hello, err)
	}
	start, err := rtA.Client.PairStart(context.Background(), "https://"+hostB, false, devices.PairFrom{
		ID: rtA.Store.SelfID(), Name: "Mac", Host: "mac.tail.ts.net", Version: "0.6.0-beta.39",
	})
	if err != nil {
		t.Fatalf("PairStart: %v", err)
	}
	reqs := rtB.Pairing.IncomingRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 incoming request on B, got %d", len(reqs))
	}
	secretAIn, _ := devices.NewSecret()
	fin, err := rtA.Client.PairFinish(context.Background(), "https://"+hostB, false, devices.PairFinishInput{
		RequestID: start.RequestID, Code: reqs[0].Code, Secret: secretAIn,
	})
	if err != nil {
		t.Fatalf("PairFinish: %v", err)
	}
	peerB := devices.Peer{
		ID: fin.Peer.ID, Name: fin.Peer.Name, Host: hostB,
		SecretIn: secretAIn, SecretOut: fin.Secret, Connection: devices.ConnectionTailscale,
	}
	_ = rtA.Store.Add(peerB)
	rtA.Monitor.AddPeer(peerB)

	// 3. Status poll succeeds with [web.remote] disabled (REQ-MDV-016).
	rtA.Monitor.PollAll(context.Background())
	st, ok := rtA.Monitor.Get(peerB.ID)
	if !ok || st.Status != "online" || st.Counts == nil || st.Counts.Agents != 2 {
		t.Fatalf("unexpected monitor state: ok=%v st=%+v", ok, st)
	}

	// 4. LAN handler rejects browser routes (404) and unauthenticated peer routes (401).
	lanH := sB.PeerLANHandler()
	rr404 := httptest.NewRecorder()
	lanH.ServeHTTP(rr404, httptest.NewRequest(http.MethodGet, "/v1/secrets", nil))
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("LAN browser route status=%d, want 404", rr404.Code)
	}
	rr401 := httptest.NewRecorder()
	lanH.ServeHTTP(rr401, httptest.NewRequest(http.MethodGet, "/v1/peer/status", nil))
	if rr401.Code != http.StatusUnauthorized {
		t.Fatalf("LAN unauth peer status=%d, want 401", rr401.Code)
	}

	// 5. Proxy blocks forbidden path with 403 peer_route_forbidden.
	pReq := httptest.NewRequest(http.MethodGet, "/v1/devices/"+peerB.ID+"/api/secrets", nil)
	pReq.SetPathValue("id", peerB.ID)
	pReq.SetPathValue("path", "secrets")
	rrP := httptest.NewRecorder()
	sA.handleDeviceProxy(rrP, pReq)
	if rrP.Code != http.StatusForbidden {
		t.Fatalf("proxy forbidden status=%d body=%s", rrP.Code, rrP.Body.String())
	}

	// 6. Unlink stops further calls (B refuses A's old secret with 401).
	if err := rtA.Client.Unlink(context.Background(), peerB); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if _, _, err := rtA.Client.Status(context.Background(), peerB); err == nil {
		t.Fatalf("expected Status to fail after unlink")
	}
	var env struct{ Error struct{ Code string } }
	_ = json.Unmarshal(rrP.Body.Bytes(), &env)
	if env.Error.Code != "peer_route_forbidden" {
		t.Fatalf("expected peer_route_forbidden, got %q", env.Error.Code)
	}
	_ = tailscale.Status{}
}

func TestProxiedPreviewCSPAndPeerCheckHost(t *testing.T) {
	s, _ := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")

	// 1. Proxied preview path must not get shell frame-ancestors 'none' CSP.
	if !isPreviewPath("/v1/devices/d_91be04aa/api/workbench/preview/tok123/page.html") {
		t.Fatalf("expected proxied preview path to match isPreviewPath")
	}
	var gotCSP string
	h := s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCSP = w.Header().Get("Content-Security-Policy")
		w.WriteHeader(http.StatusOK)
	}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/devices/d_91be04aa/api/workbench/preview/tok123/page.html", nil))
	if gotCSP != "" {
		t.Fatalf("securityHeaders must skip shell CSP on proxied preview, got %q", gotCSP)
	}

	// 2. checkHost accepts authenticated peer even when Host differs from bind Addr.
	peerOK := httptest.NewRequest(http.MethodGet, "http://nix.tail.ts.net/v1/workbench/preview/tok123/page.html", nil)
	peerOK.Host = "nix.tail.ts.net"
	peerOK = peerOK.WithContext(context.WithValue(peerOK.Context(), peerContextKey, peerIdentity{ID: "d_mac", Name: "Mac"}))
	rrPeer := httptest.NewRecorder()
	s.checkHost(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrPeer, peerOK)
	if rrPeer.Code != http.StatusOK {
		t.Fatalf("authenticated peer rejected by checkHost: status=%d", rrPeer.Code)
	}

	// 3. Unauthenticated foreign Host is still rejected with 403.
	bad := httptest.NewRequest(http.MethodGet, "http://evil.example/v1/workbench/preview/tok123/page.html", nil)
	bad.Host = "evil.example"
	rrBad := httptest.NewRecorder()
	s.checkHost(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrBad, bad)
	if rrBad.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated foreign host status=%d, want 403", rrBad.Code)
	}
}
