package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

func TestEventsWSMultiplexesTopicsAndKeepsHTTP11Free(t *testing.T) {
	// Set up daemon A (with fake workbench + devices + rooms) and daemon B (remote).
	sA, rtA := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")
	sessionsA, err := loadBrowserSessions(t.TempDir(), sA.nowTime())
	if err != nil {
		t.Fatalf("loadBrowserSessions: %v", err)
	}
	sA.sessions = sessionsA
	sA.SetBackend(newFakeWebBackend())
	sA.SetWorkflows(newFakeWorkflowBackend())
	wb := newFakeWorkbench()
	wb.sessions = []workbench.Session{
		{ID: "s1", Title: "Claude 1", Agent: "claude", State: "idle"},
		{ID: "s2", Title: "Claude 2", Agent: "claude", State: "idle"},
	}
	sA.SetWorkbench(wb)

	// Start real HTTP/1.1 test server for A (plain HTTP/1.1 just like 127.0.0.1:18300).
	srvA := httptest.NewServer(sA.Handler())
	defer srvA.Close()
	addrA := strings.TrimPrefix(srvA.URL, "http://")
	sA.cfg.Addr = addrA

	// Set up remote daemon B with a linked peer on A.
	sB, rtB := newTestDaemonForDevices(t, "nix.tail.ts.net", "nadia@github")
	bBackend := newFakeWebBackend()
	sB.SetBackend(bBackend)
	wbB := newFakeWorkbench()
	wbB.sessions = []workbench.Session{
		{ID: "s_remote", Title: "Remote Shell", State: "idle"},
	}
	sB.SetWorkbench(wbB)
	srvB := httptest.NewTLSServer(sB.Handler())
	defer srvB.Close()
	hostB := strings.TrimPrefix(srvB.URL, "https://")
	sB.cfg.Addr = hostB
	tsB := newRecordingTailscale()
	tsB.status.DNSName = hostB
	tsB.status.Login = "nadia@github"
	sB.SetTailscaleClient(tsB)

	trToB := tsHeaderTransport{base: srvB.Client().Transport, host: hostB, login: "nadia@github"}
	rtA.Paths = devices.NewPathManager(rtA.Store, trToB)
	rtA.Client = devices.NewClient(rtA.Store, rtA.Paths)
	rtA.Client.HTTP = &http.Client{Transport: trToB}
	rtA.Monitor = devices.NewMonitor(rtA.Store, rtA.Client, rtA.Bus)

	// Pair A <-> B and connect B explicitly.
	secAIn, _ := devices.NewSecret()
	secBIn, _ := devices.NewSecret()
	_ = rtB.Store.Add(devices.Peer{
		ID: rtA.Store.SelfID(), Name: "Mac", Host: "mac.tail.ts.net",
		SecretIn: secBIn, SecretOut: secAIn, Connection: devices.ConnectionTailscale,
	})
	_ = rtA.Store.Add(devices.Peer{
		ID: rtB.Store.SelfID(), Name: "NixOS", Host: hostB,
		SecretIn: secAIn, SecretOut: secBIn, Connection: devices.ConnectionTailscale,
	})
	if _, err := rtA.Monitor.Connect(context.Background(), rtB.Store.SelfID()); err != nil {
		t.Fatalf("Connect B: %v", err)
	}

	// Authenticate browser session on A.
	cookie := workbenchSessionCookie(t, sA)

	// 1. Foreign Origin is rejected with 403.
	badHeaders := http.Header{
		"Origin": {"http://evil.example"},
		"Cookie": {cookie.String()},
	}
	if _, resp, err := websocket.Dial(context.Background(), "ws://"+addrA+"/v1/events/ws", &websocket.DialOptions{HTTPHeader: badHeaders}); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("foreign origin should fail with 403, got err=%v resp=%v", err, resp)
	}

	// 2. Open ONE multiplexed WebSocket and subscribe to 6 concurrent topics
	//    (rooms, devices, workbench, 2 split chat panes, and remote_rooms).
	headers := http.Header{
		"Origin": {"http://" + addrA},
		"Cookie": {cookie.String()},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://"+addrA+"/v1/events/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("dial /v1/events/ws: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	topics := []struct{ id, topic string }{
		{"1", "rooms"},
		{"2", "devices"},
		{"3", "workbench"},
		{"4", "workbench_chat:s1"},
		{"5", "workbench_chat:s2"},
		{"6", "remote_rooms:" + rtB.Store.SelfID()},
		{"7", "workflows"},
	}
	for _, tc := range topics {
		raw, _ := json.Marshal(eventWSCommand{Op: "sub", ID: tc.id, Topic: tc.topic})
		if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatalf("write sub %s: %v", tc.topic, err)
		}
	}

	ready := map[string]bool{}
	sawRooms := false
	sawRemoteRooms := false
	sawChat1 := false
	sawChat2 := false
	for len(ready) != len(topics) || !sawRooms || !sawRemoteRooms || !sawChat1 || !sawChat2 {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read frame (ready=%v rooms=%v remote=%v c1=%v c2=%v): %v", ready, sawRooms, sawRemoteRooms, sawChat1, sawChat2, err)
		}
		var frame eventWSFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		switch {
		case frame.Event == "ready":
			ready[frame.ID] = true
		case frame.ID == "1" && frame.Event == "rooms":
			sawRooms = true
		case frame.ID == "6" && frame.Event == "rooms":
			sawRemoteRooms = true
		case frame.ID == "4" && frame.Event == "chat":
			// P1 #1 regression: chat payload must be a JSON object, never a base64 string.
			obj, ok := frame.Data.(map[string]any)
			if !ok {
				t.Fatalf("workbench_chat payload must be JSON object, got %T (%v)", frame.Data, frame.Data)
			}
			if obj["agent"] != "claude" || obj["reset"] != true {
				t.Fatalf("unexpected workbench_chat payload: %+v", obj)
			}
			sawChat1 = true
		case frame.ID == "5" && frame.Event == "chat":
			if _, ok := frame.Data.(map[string]any); !ok {
				t.Fatalf("workbench_chat s2 payload must be JSON object, got %T", frame.Data)
			}
			sawChat2 = true
		}
	}

	// 3. Verify live fan-out: publish a device event and confirm delivery on sub "2".
	rtA.Bus.Publish(devices.Event{
		Type: devices.EventLANPairing,
		Data: map[string]any{"active": true},
	})
	sawLANEvent := false
	for !sawLANEvent {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for device/lan_pairing: %v", err)
		}
		var frame eventWSFrame
		_ = json.Unmarshal(data, &frame)
		if frame.ID == "2" && frame.Event == devices.EventLANPairing {
			sawLANEvent = true
		}
	}

	// 4. Simulate browser HTTP/1.1 6-connection cap: while all 6 topics stay
	//    open on the single WebSocket, 6 parallel API requests complete fast.
	http11Client := &http.Client{
		Transport: &http.Transport{
			MaxConnsPerHost:   6,
			ForceAttemptHTTP2: false,
		},
		Timeout: 3 * time.Second,
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srvA.URL+"/v1/devices", nil)
			req.AddCookie(cookie)
			resp, err := http11Client.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errCh <- context.DeadlineExceeded
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("HTTP/1.1 API request stalled or failed: %v", err)
	}

	// 5. P1 #3 + proxy Origin regressions:
	//    - Foreign Origin on the proxy terminal WS route is rejected with 403.
	//    - Valid browser Origin succeeds through proxy -> authenticated peer attach
	//      and keeps the laptop connected.
	//    - Missing remote session returns 404 without disconnecting the laptop.
	remoteWSURL := "ws://" + addrA + "/v1/devices/" + rtB.Store.SelfID() + "/api/workbench/sessions/s_remote/attach?mode=control"
	if _, resp, err := websocket.Dial(ctx, remoteWSURL, &websocket.DialOptions{HTTPHeader: badHeaders}); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("foreign origin on proxy terminal attach expected 403, got err=%v resp=%v", err, resp)
	}

	termConn, _, err := websocket.Dial(ctx, remoteWSURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("remote workbench attach failed: %v", err)
	}
	defer func() { _ = termConn.CloseNow() }()
	if err := termConn.Write(ctx, websocket.MessageBinary, []byte("hello")); err != nil {
		t.Fatalf("remote term write: %v", err)
	}
	// Wait for the fake workbench echo so the terminal stream is proven live
	// and has no buffered pre-disconnect data before testing Disconnect.
	if typ, echo, err := termConn.Read(ctx); err != nil || typ != websocket.MessageBinary || string(echo) != "hello" {
		t.Fatalf("remote term echo: typ=%v echo=%q err=%v", typ, string(echo), err)
	}
	if st, _ := rtA.Monitor.Get(rtB.Store.SelfID()); !st.Connected || st.Status != "online" {
		t.Fatalf("remote terminal attach must keep laptop connected, got %+v", st)
	}

	missingWSURL := "ws://" + addrA + "/v1/devices/" + rtB.Store.SelfID() + "/api/workbench/sessions/does_not_exist/attach?mode=control"
	if _, resp, err := websocket.Dial(ctx, missingWSURL, &websocket.DialOptions{HTTPHeader: headers}); err == nil || (resp != nil && resp.StatusCode != http.StatusNotFound) {
		t.Fatalf("missing remote session expected 404, got err=%v resp=%v", err, resp)
	}
	if st, _ := rtA.Monitor.Get(rtB.Store.SelfID()); !st.Connected || st.Status != "online" {
		t.Fatalf("404 on remote session must NOT disconnect laptop, got %+v", st)
	}

	// Direct browser attach to B with foreign Origin is still blocked with 403.
	sessionsB, err := loadBrowserSessions(t.TempDir(), sB.nowTime())
	if err != nil {
		t.Fatalf("loadBrowserSessions B: %v", err)
	}
	sB.sessions = sessionsB
	cookieB := workbenchSessionCookie(t, sB)
	badBrowserHeaders := http.Header{
		"Origin": {"http://evil.example"},
		"Cookie": {cookieB.String()},
	}
	if _, resp, err := websocket.Dial(ctx, "wss://"+hostB+"/v1/workbench/sessions/s_remote/attach?mode=control", &websocket.DialOptions{
		HTTPClient: srvB.Client(),
		HTTPHeader: badBrowserHeaders,
	}); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("browser foreign origin on attach expected 403, got err=%v resp=%v", err, resp)
	}

	// 6. P2 regression: cancelling a local browser proxy request mid-flight
	//    must NEVER disconnect the healthy remote laptop.
	cancelReqCtx, cancelReq := context.WithCancel(ctx)
	cancelReqHTTP, _ := http.NewRequestWithContext(cancelReqCtx, http.MethodGet, srvA.URL+"/v1/devices/"+rtB.Store.SelfID()+"/api/rooms/stream", nil)
	cancelReqHTTP.Header.Set("Accept", "text/event-stream")
	cancelReqHTTP.AddCookie(cookie)
	cancelResp, err := http11Client.Do(cancelReqHTTP)
	if err != nil {
		t.Fatalf("open cancellable proxy request: %v", err)
	}
	cancelReq()
	_ = cancelResp.Body.Close()
	// Also test cancellation before headers via a pre-cancelled request context.
	preCanceledCtx, preCancel := context.WithCancel(ctx)
	preCancel()
	preReq, _ := http.NewRequestWithContext(preCanceledCtx, http.MethodGet, srvA.URL+"/v1/devices/"+rtB.Store.SelfID()+"/api/rooms", nil)
	preReq.AddCookie(cookie)
	_, _ = http11Client.Do(preReq)
	time.Sleep(50 * time.Millisecond)
	if st, _ := rtA.Monitor.Get(rtB.Store.SelfID()); !st.Connected || st.Status != "online" {
		t.Fatalf("local request cancellation must NOT disconnect healthy peer, got %+v", st)
	}

	// 7. P1 regressions: keeping BOTH termConn AND a proxied SSE stream
	//    (/v1/devices/{id}/api/rooms/stream — same ReverseProxy path as
	//    /v1/sessions/{id}/stream) OPEN while disconnecting peer B must
	//    immediately terminate all active remote streams with zero post-disconnect events.
	proxiedSSEReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srvA.URL+"/v1/devices/"+rtB.Store.SelfID()+"/api/rooms/stream", nil)
	proxiedSSEReq.Header.Set("Accept", "text/event-stream")
	proxiedSSEReq.AddCookie(cookie)
	proxiedSSEResp, err := (&http.Client{}).Do(proxiedSSEReq)
	if err != nil {
		t.Fatalf("open proxied SSE stream: %v", err)
	}
	defer func() { _ = proxiedSSEResp.Body.Close() }()
	sseReader := bufio.NewReader(proxiedSSEResp.Body)
	// Read until initial rooms event proves the proxied SSE stream is live.
	for {
		line, err := sseReader.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for initial proxied SSE event: %v", err)
		}
		if strings.HasPrefix(line, "data:") {
			break
		}
	}

	rtA.Monitor.Disconnect(rtB.Store.SelfID())

	termReadCtx, termReadCancel := context.WithTimeout(ctx, 2*time.Second)
	defer termReadCancel()
	if _, _, err := termConn.Read(termReadCtx); err == nil {
		t.Fatalf("remote terminal stream remained open after peer Disconnect")
	} else if code := websocket.CloseStatus(err); code != websocket.StatusCode(4410) {
		t.Fatalf("remote terminal close status = %v (err=%v), want 4410", code, err)
	}

	// Publish a room event on B after Disconnect and verify the proxied HTTP SSE
	// stream terminates promptly without delivering the post-disconnect event.
	sB.roomHub.mu.Lock()
	sB.roomHub.sendLocked(roomEvent{name: "room", data: []byte(`{"name":"after_disconnect"}`)})
	sB.roomHub.mu.Unlock()

	sseRestCh := make(chan string, 1)
	go func() {
		rest, _ := io.ReadAll(sseReader)
		sseRestCh <- string(rest)
	}()
	select {
	case rest := <-sseRestCh:
		if strings.Contains(rest, "after_disconnect") {
			t.Fatalf("proxied SSE delivered event after Disconnect: %q", rest)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("proxied HTTP SSE stream remained open after peer Disconnect")
	}

	sawRemoteClosed := false
	for !sawRemoteClosed {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("expected remote_rooms error/close frame after Disconnect: %v", err)
		}
		var frame eventWSFrame
		_ = json.Unmarshal(data, &frame)
		if frame.ID == "6" && frame.Event == "error" {
			sawRemoteClosed = true
		}
	}
	readCtx, readCancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer readCancel()
	for {
		_, data, err := conn.Read(readCtx)
		if err != nil {
			break
		}
		var frame eventWSFrame
		_ = json.Unmarshal(data, &frame)
		if frame.ID == "6" && (frame.Event == "room" || frame.Event == "rooms") {
			t.Fatalf("received remote room event after Disconnect: %+v", frame)
		}
	}
}

func TestDeviceProxyCancelBeforeHeadersDoesNotDisconnect(t *testing.T) {
	sA, rtA := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")
	sessionsA, err := loadBrowserSessions(t.TempDir(), sA.nowTime())
	if err != nil {
		t.Fatalf("loadBrowserSessions: %v", err)
	}
	sA.sessions = sessionsA
	srvA := httptest.NewServer(sA.Handler())
	defer srvA.Close()
	sA.cfg.Addr = strings.TrimPrefix(srvA.URL, "http://")

	// Upstream peer server that answers /v1/peer/status immediately, and blocks
	// /v1/rooms until the client cancels (guaranteeing ReverseProxy.ErrorHandler runs).
	started := make(chan struct{})
	peerSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/peer/status" {
			_ = json.NewEncoder(w).Encode(devices.StatusResponse{
				ID:       "d_slowpeer",
				Name:     "SlowPeer",
				Version:  "0.6.0-beta.39",
				Protocol: 1,
				Features: devices.LocalFeatures(),
			})
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer peerSrv.Close()
	hostB := strings.TrimPrefix(peerSrv.URL, "https://")

	rtA.Paths = devices.NewPathManager(rtA.Store, peerSrv.Client().Transport)
	rtA.Client = devices.NewClient(rtA.Store, rtA.Paths)
	rtA.Client.HTTP = peerSrv.Client()
	rtA.Monitor = devices.NewMonitor(rtA.Store, rtA.Client, rtA.Bus)

	_ = rtA.Store.Add(devices.Peer{
		ID: "d_slowpeer", Name: "SlowPeer", Host: hostB,
		SecretIn: "in", SecretOut: "out", Connection: devices.ConnectionTailscale,
	})
	if _, err := rtA.Monitor.Connect(context.Background(), "d_slowpeer"); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	cookie := workbenchSessionCookie(t, sA)
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srvA.URL+"/v1/devices/d_slowpeer/api/rooms", nil)
	req.AddCookie(cookie)

	done := make(chan error, 1)
	go func() {
		resp, err := (&http.Client{}).Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()

	<-started
	cancelReq()
	<-done //nolint:errcheck // only waits for the handler to return
	time.Sleep(50 * time.Millisecond)

	if st, ok := rtA.Monitor.Get("d_slowpeer"); !ok || !st.Connected || st.Status != "online" {
		t.Fatalf("browser cancel before headers must NOT disconnect peer, got ok=%v st=%+v", ok, st)
	}
}
