package web

import (
	"context"
	"encoding/json"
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
	sB.SetBackend(newFakeWebBackend())
	srvB := httptest.NewTLSServer(sB.Handler())
	defer srvB.Close()
	hostB := strings.TrimPrefix(srvB.URL, "https://")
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
	for !(len(ready) == len(topics) && sawRooms && sawRemoteRooms && sawChat1 && sawChat2) {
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
			sawChat1 = true
		case frame.ID == "5" && frame.Event == "chat":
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
}
