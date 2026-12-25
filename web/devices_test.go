package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/tailscale"
)

type tsHeaderTransport struct {
	base  http.RoundTripper
	host  string
	login string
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
	lanSrv := devices.NewLANServer(store, cert, 18392, "0.6.0-beta.39", s.PeerLANHandler())
	lanSrv.SetBus(bus)
	lanSrv.SetHasActiveLAN(mon.HasConnectedLAN)
	mon.OnConnectionChange = func() { _ = lanSrv.Reconcile() }
	t.Cleanup(lanSrv.Stop)
	// A chat topic starts a hub that polls until it is stopped; left running it
	// races the chat tests that come after.
	stopHubsAfter(t, s)

	rt := &DevicesRuntime{
		Store:   store,
		Bus:     bus,
		Pairing: pairing,
		Paths:   paths,
		Client:  client,
		Monitor: mon,
		LAN:     lanSrv,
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
		{"PUT", "workbench/layout"},
		{"GET", "workbench/sessions/s1/chat/stream"},
		{"GET", "router/claude-agent"},
		{"GET", "router/antigravity"},
		{"GET", "router/codex"},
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
		{"GET", "router"},
		{"GET", "router/keys"},
		{"POST", "router/claude-agent"},
		{"GET", "router/codex/accounts"},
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

func TestTwoDaemonPairConnectDisconnectProxyUnlink(t *testing.T) {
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

	// 0. Auto-discovery endpoint is removed (no /v1/devices/discover route registered).
	_, pat := sA.mux.Handler(httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18300/v1/devices/discover", nil))
	if pat == "GET /v1/devices/discover" {
		t.Fatalf("/v1/devices/discover route must be removed, got pattern %q", pat)
	}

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

	// 2. Manual Tailscale link via owner HTTP routes (must NOT open LAN listener).
	startBody := bytes.NewBufferString(`{"connection":"tailscale","address":"` + hostB + `"}`)
	startReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18300/v1/devices/link", startBody)
	startReq.Header.Set("Content-Type", "application/json")
	rrStart := httptest.NewRecorder()
	sA.handleStartDeviceLink(rrStart, startReq)
	if rrStart.Code != http.StatusAccepted {
		t.Fatalf("startLink status=%d body=%s", rrStart.Code, rrStart.Body.String())
	}
	var startResp struct {
		RequestID  string `json:"request_id"`
		Connection string `json:"connection"`
	}
	_ = json.Unmarshal(rrStart.Body.Bytes(), &startResp)
	if startResp.Connection != devices.ConnectionTailscale {
		t.Fatalf("startLink connection=%q, want tailscale", startResp.Connection)
	}
	if rtA.LAN.IsOpen() || rtB.LAN.IsOpen() {
		t.Fatalf("Tailscale pairing must NEVER open LAN listener")
	}

	reqs := rtB.Pairing.IncomingRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 incoming request on B, got %d", len(reqs))
	}
	codeBody := bytes.NewBufferString(`{"code":"` + reqs[0].Code + `"}`)
	codeReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18300/v1/devices/link/"+startResp.RequestID+"/code", codeBody)
	codeReq.SetPathValue("request_id", startResp.RequestID)
	codeReq.Header.Set("Content-Type", "application/json")
	rrCode := httptest.NewRecorder()
	sA.handleSendDeviceLinkCode(rrCode, codeReq)
	if rrCode.Code != http.StatusOK {
		t.Fatalf("sendLinkCode status=%d body=%s", rrCode.Code, rrCode.Body.String())
	}
	peerID := rtB.Store.SelfID()

	// Stored peer on both sides must be Tailscale (never "auto") and start Disconnected.
	peerB, ok := rtA.Store.FindByID(peerID)
	if !ok || peerB.Connection != devices.ConnectionTailscale {
		t.Fatalf("unexpected stored peer on A: ok=%v peer=%+v", ok, peerB)
	}
	if st, _ := rtA.Monitor.Get(peerID); st.Connected || st.Status != "offline" {
		t.Fatalf("newly paired peer must start disconnected, got %+v", st)
	}
	if rtA.LAN.IsOpen() || rtB.LAN.IsOpen() {
		t.Fatalf("Tailscale pairing finish must NEVER open LAN listener")
	}

	// 3. Proxy rejects requests while Disconnected (409 laptop_offline).
	pReqOff := httptest.NewRequest(http.MethodGet, "/v1/devices/"+peerID+"/api/rooms", nil)
	pReqOff.SetPathValue("id", peerID)
	pReqOff.SetPathValue("path", "rooms")
	rrOff := httptest.NewRecorder()
	sA.handleDeviceProxy(rrOff, pReqOff)
	if rrOff.Code != http.StatusConflict {
		t.Fatalf("proxy while disconnected status=%d, want 409", rrOff.Code)
	}

	// 4. Explicit Connect enables status + proxy.
	connReq := httptest.NewRequest(http.MethodPost, "/v1/devices/"+peerID+"/connect", nil)
	connReq.SetPathValue("id", peerID)
	rrConn := httptest.NewRecorder()
	sA.handleConnectDevice(rrConn, connReq)
	if rrConn.Code != http.StatusOK {
		t.Fatalf("connect status=%d body=%s", rrConn.Code, rrConn.Body.String())
	}
	st, ok := rtA.Monitor.Get(peerID)
	if !ok || !st.Connected || st.Status != "online" || st.Counts == nil || st.Counts.Agents != 2 {
		t.Fatalf("unexpected connected monitor state: ok=%v st=%+v", ok, st)
	}

	// 5. Proxy blocks forbidden path with 403 peer_route_forbidden.
	pReq := httptest.NewRequest(http.MethodGet, "/v1/devices/"+peerID+"/api/secrets", nil)
	pReq.SetPathValue("id", peerID)
	pReq.SetPathValue("path", "secrets")
	rrP := httptest.NewRecorder()
	sA.handleDeviceProxy(rrP, pReq)
	if rrP.Code != http.StatusForbidden {
		t.Fatalf("proxy forbidden status=%d body=%s", rrP.Code, rrP.Body.String())
	}
	var env struct{ Error struct{ Code string } }
	_ = json.Unmarshal(rrP.Body.Bytes(), &env)
	if env.Error.Code != "peer_route_forbidden" {
		t.Fatalf("expected peer_route_forbidden, got %q", env.Error.Code)
	}

	// 6. Tailscale peer secret is rejected on LAN handler (403 lan_not_allowed).
	lanH := sB.PeerLANHandler()
	lanReqTS := httptest.NewRequest(http.MethodGet, "/v1/peer/status", nil)
	lanReqTS.Header.Set("Authorization", devices.AuthScheme+" "+peerB.SecretOut)
	rrLANTS := httptest.NewRecorder()
	lanH.ServeHTTP(rrLANTS, lanReqTS)
	if rrLANTS.Code != http.StatusForbidden {
		t.Fatalf("TS peer over LAN status=%d, want 403", rrLANTS.Code)
	}

	// 7. Explicit Disconnect turns peer offline and blocks proxy again.
	discReq := httptest.NewRequest(http.MethodPost, "/v1/devices/"+peerID+"/disconnect", nil)
	discReq.SetPathValue("id", peerID)
	rrD := httptest.NewRecorder()
	sA.handleDisconnectDevice(rrD, discReq)
	if rrD.Code != http.StatusOK {
		t.Fatalf("disconnect status=%d body=%s", rrD.Code, rrD.Body.String())
	}
	if st, _ := rtA.Monitor.Get(peerID); st.Connected || st.Status != "offline" {
		t.Fatalf("expected disconnected after Disconnect, got %+v", st)
	}

	// 8. Unlink stops further calls (B refuses A's old secret with 401).
	if err := rtA.Client.Unlink(context.Background(), peerB); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if _, _, err := rtA.Client.Status(context.Background(), peerB); err == nil {
		t.Fatalf("expected Status to fail after unlink")
	}
	// A 401 here would sign the owner out of the browser.
	rrGone := httptest.NewRecorder()
	sA.handleConnectDevice(rrGone, connReq)
	if rrGone.Code != http.StatusConflict {
		t.Fatalf("connect after unlink status=%d body=%s, want 409", rrGone.Code, rrGone.Body.String())
	}
	_ = tailscale.Status{}
}

func TestLANPairingRequiresExplicitWindowAndCertVerification(t *testing.T) {
	sA, rtA := newTestDaemonForDevices(t, "", "")
	sB, rtB := newTestDaemonForDevices(t, "", "")

	// Serve B's LAN handler over TLS 1.3 with B's real LANCert.
	lanSrvB := httptest.NewUnstartedServer(sB.PeerLANHandler())
	lanSrvB.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{rtB.Cert.Cert}}
	lanSrvB.StartTLS()
	defer lanSrvB.Close()
	lanAddrB := lanSrvB.Listener.Addr().String()

	// 1. Browser routes return 404; unauthenticated peer routes return 401.
	rr404 := httptest.NewRecorder()
	sB.PeerLANHandler().ServeHTTP(rr404, httptest.NewRequest(http.MethodGet, "/v1/secrets", nil))
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("LAN browser route status=%d, want 404", rr404.Code)
	}
	rr401 := httptest.NewRecorder()
	sB.PeerLANHandler().ServeHTTP(rr401, httptest.NewRequest(http.MethodGet, "/v1/peer/status", nil))
	if rr401.Code != http.StatusUnauthorized {
		t.Fatalf("LAN unauth peer status=%d, want 401", rr401.Code)
	}

	// 2. While "Allow LAN pairing" is OFF on B, HelloLAN fails with 403 lan_pairing_disabled.
	if _, err := rtA.Client.HelloLAN(context.Background(), lanAddrB, 2*time.Second); err == nil {
		t.Fatalf("expected HelloLAN to fail while Allow LAN pairing is disabled")
	}

	// 3. Enable "Allow LAN pairing" on B (5-min window).
	if _, err := rtB.LAN.AllowPairing(time.Minute); err != nil {
		t.Fatalf("AllowPairing on B: %v", err)
	}

	// 4. Start manual LAN link from A -> captures B's verified TLS cert fingerprint.
	startBody := bytes.NewBufferString(`{"connection":"lan","address":"` + lanAddrB + `"}`)
	startReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18300/v1/devices/link", startBody)
	startReq.Header.Set("Content-Type", "application/json")
	rrStart := httptest.NewRecorder()
	sA.handleStartDeviceLink(rrStart, startReq)
	if rrStart.Code != http.StatusAccepted {
		t.Fatalf("LAN startLink status=%d body=%s", rrStart.Code, rrStart.Body.String())
	}
	var startResp struct {
		RequestID  string `json:"request_id"`
		CertSHA256 string `json:"cert_sha256"`
		Connection string `json:"connection"`
	}
	_ = json.Unmarshal(rrStart.Body.Bytes(), &startResp)
	if startResp.Connection != devices.ConnectionLAN || startResp.CertSHA256 != rtB.Cert.Fingerprint {
		t.Fatalf("unexpected LAN startLink resp: %+v want cert=%s", startResp, rtB.Cert.Fingerprint)
	}

	// Target incoming request includes target_cert_sha256 and from_lan=true.
	reqs := rtB.Pairing.IncomingRequests()
	if len(reqs) != 1 || !reqs[0].FromLAN || reqs[0].TargetCertSHA256 != rtB.Cert.Fingerprint {
		t.Fatalf("unexpected incoming LAN request on B: %+v", reqs)
	}

	// 5. Complete pairing with 6-digit code.
	codeBody := bytes.NewBufferString(`{"code":"` + reqs[0].Code + `"}`)
	codeReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18300/v1/devices/link/"+startResp.RequestID+"/code", codeBody)
	codeReq.SetPathValue("request_id", startResp.RequestID)
	codeReq.Header.Set("Content-Type", "application/json")
	rrCode := httptest.NewRecorder()
	sA.handleSendDeviceLinkCode(rrCode, codeReq)
	if rrCode.Code != http.StatusOK {
		t.Fatalf("LAN sendLinkCode status=%d body=%s", rrCode.Code, rrCode.Body.String())
	}
	peerID := rtB.Store.SelfID()
	peerB, ok := rtA.Store.FindByID(peerID)
	if !ok || peerB.Connection != devices.ConnectionLAN || peerB.CertSHA256 != rtB.Cert.Fingerprint || peerB.PrimaryLANAddr() != lanAddrB {
		t.Fatalf("unexpected stored LAN peer: ok=%v peer=%+v", ok, peerB)
	}

	// 6. Disable pairing on B; B's real LAN listener closes because no peer is connected yet.
	rtB.LAN.DisablePairing()
	if rtB.LAN.IsOpen() {
		t.Fatalf("expected B LAN listener closed after DisablePairing with no connected peers")
	}

	// 7. Manual Connect over LAN is refused until B opens its window (the test
	// server answers where the real listener is closed or serves only memory
	// sync), then succeeds against the pinned TLS server.
	if st, err := rtA.Monitor.Connect(context.Background(), peerID); err == nil || st.Connected {
		t.Fatalf("Connect with B closed: st=%+v err=%v", st, err)
	}
	if _, err := rtB.LAN.AllowPairing(time.Minute); err != nil {
		t.Fatal(err)
	}
	st, err := rtA.Monitor.Connect(context.Background(), peerID)
	if err != nil || !st.Connected || st.Status != "online" {
		t.Fatalf("LAN Connect failed: st=%+v err=%v", st, err)
	}

	// 8. Manual address update disconnects the peer cleanly.
	updBody := bytes.NewBufferString(`{"connection":"lan","address":"192.168.1.99:18301"}`)
	updReq := httptest.NewRequest(http.MethodPut, "/v1/devices/"+peerID, updBody)
	updReq.SetPathValue("id", peerID)
	updReq.Header.Set("Content-Type", "application/json")
	rrUpd := httptest.NewRecorder()
	sA.handleUpdateDevice(rrUpd, updReq)
	if rrUpd.Code != http.StatusOK {
		t.Fatalf("handleUpdateDevice status=%d body=%s", rrUpd.Code, rrUpd.Body.String())
	}
	if st, _ := rtA.Monitor.Get(peerID); st.Connected || st.LANAddr != "192.168.1.99:18301" {
		t.Fatalf("expected disconnected + updated LANAddr, got %+v", st)
	}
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

func TestHandleUpdateSelfDeviceName(t *testing.T) {
	s, rt := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")

	req := httptest.NewRequest(http.MethodPut, "/v1/devices/self", strings.NewReader(`{"name":"Studio Desk"}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	s.handleUpdateSelfDevice(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rt.Store.Name(); got != "Studio Desk" {
		t.Fatalf("Store.Name()=%q, want Studio Desk", got)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["name"] != "Studio Desk" || resp["id"] != rt.Store.SelfID() {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// Empty name rejected with 422.
	bad := httptest.NewRequest(http.MethodPut, "/v1/devices/self", strings.NewReader(`{"name":"   "}`))
	bad.Header.Set("Content-Type", "application/json")
	rrBad := httptest.NewRecorder()
	s.handleUpdateSelfDevice(rrBad, bad)
	if rrBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty name status=%d, want 422", rrBad.Code)
	}
}
