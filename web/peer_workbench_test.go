package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ridhomujizat/lana-harness/internal/devices"
)

// A Workbench of a linked laptop, seen from this one: its chat stream comes
// over the event socket, and a refusal there never reads as a sign-out here.
func TestRemoteWorkbenchChatTopicAndRefusal(t *testing.T) {
	sA, rtA := newTestDaemonForDevices(t, "mac.tail.ts.net", "nadia@github")
	sessionsA, err := loadBrowserSessions(t.TempDir(), sA.nowTime())
	if err != nil {
		t.Fatalf("loadBrowserSessions: %v", err)
	}
	sA.sessions = sessionsA
	srvA := httptest.NewServer(sA.Handler())
	defer srvA.Close()
	addrA := strings.TrimPrefix(srvA.URL, "http://")
	sA.cfg.Addr = addrA

	peerSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/peer/status":
			_ = json.NewEncoder(w).Encode(devices.StatusResponse{
				ID: "d_nix", Name: "NixOS", Version: "0.6.0-beta.40", Protocol: 1, Features: devices.LocalFeatures(),
			})
		case "/v1/workbench/sessions/s9/chat/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: chat\ndata: {\"from\":\"s9\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized"}}`)
		}
	}))
	defer peerSrv.Close()

	rtA.Paths = devices.NewPathManager(rtA.Store, peerSrv.Client().Transport)
	rtA.Client = devices.NewClient(rtA.Store, rtA.Paths)
	rtA.Client.HTTP = peerSrv.Client()
	rtA.Monitor = devices.NewMonitor(rtA.Store, rtA.Client, rtA.Bus)
	if err := rtA.Store.Add(devices.Peer{
		ID: "d_nix", Name: "NixOS", Host: strings.TrimPrefix(peerSrv.URL, "https://"),
		SecretIn: "in", SecretOut: "out", Connection: devices.ConnectionTailscale,
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := rtA.Monitor.Connect(context.Background(), "d_nix"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	cookie := workbenchSessionCookie(t, sA)

	req, _ := http.NewRequest(http.MethodGet, srvA.URL+"/v1/devices/d_nix/api/router/claude-agent", nil)
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxied request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "peer_refused") {
		t.Fatalf("a 401 of the peer must become 403 peer_refused, got %d %s", resp.StatusCode, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://"+addrA+"/v1/events/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"http://" + addrA}, "Cookie": {cookie.String()}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	raw, _ := json.Marshal(eventWSCommand{Op: "sub", ID: "1", Topic: "remote_workbench_chat:d_nix:s9"})
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("no chat event from the peer: %v", err)
		}
		if strings.Contains(string(data), `"from":"s9"`) {
			return
		}
	}
}
