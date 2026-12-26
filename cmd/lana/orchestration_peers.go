package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/web"
)

// wireDaemonOrchestrationWorkbench connects the daemon's real WorkbenchBackend
// to the runtime's orchestration CLI adapters (Round 2 Item D).
func wireDaemonOrchestrationWorkbench(rt *lana.Runtime, wb web.WorkbenchBackend) {
	if rt == nil || wb == nil {
		return
	}
	rt.SetWorkbenchPaneControl(daemonWorkbenchPaneControl{wb: wb})
}

// daemonPeerOrchTransport bridges orchestration.PeerTransport to Lana's real
// multi-device Lana-Peer HTTP/TLS client and monitor (Phase 7, REQ-OR-18).
type daemonPeerOrchTransport struct {
	store   *devices.Store
	monitor *devices.Monitor
	client  *devices.Client
}

func (t *daemonPeerOrchTransport) peerFor(deviceID string) (devices.Peer, error) {
	if t.store == nil || t.client == nil {
		return devices.Peer{}, orchestration.ErrDeviceOffline
	}
	peer, ok := t.store.FindByID(deviceID)
	if !ok {
		return devices.Peer{}, fmt.Errorf("%w: device %q is not linked", orchestration.ErrDeviceOffline, deviceID)
	}
	if t.monitor != nil {
		st, found := t.monitor.Get(deviceID)
		if !found || !st.Connected || st.Status != "online" {
			return devices.Peer{}, fmt.Errorf("%w: device %q is offline", orchestration.ErrDeviceOffline, peer.Name)
		}
	}
	return peer, nil
}

func (t *daemonPeerOrchTransport) Capabilities(ctx context.Context, deviceID string) (orchestration.RemoteCapabilities, error) {
	peer, err := t.peerFor(deviceID)
	if err != nil {
		return orchestration.RemoteCapabilities{}, err
	}
	var out orchestration.RemoteCapabilities
	if err := t.client.Orchestration(ctx, peer, http.MethodGet, "capabilities", 10*time.Second, nil, &out); err != nil {
		return orchestration.RemoteCapabilities{}, err
	}
	return out, nil
}

func (t *daemonPeerOrchTransport) Dispatch(ctx context.Context, deviceID string, req orchestration.RemoteDispatchRequest) (orchestration.RemoteAttemptReceipt, error) {
	peer, err := t.peerFor(deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	if err := t.client.Orchestration(ctx, peer, http.MethodPost, "dispatch", 30*time.Second, req, &out); err != nil {
		// The laptop answered no, so nothing runs there. A 409 can mean it already does.
		var refusal *devices.APIError
		if errors.As(err, &refusal) && refusal.Status < 500 && refusal.Status != http.StatusConflict {
			return orchestration.RemoteAttemptReceipt{}, fmt.Errorf("%w: %w", orchestration.ErrForbidden, err)
		}
		return orchestration.RemoteAttemptReceipt{}, err
	}
	return out, nil
}

func (t *daemonPeerOrchTransport) AttemptStatus(ctx context.Context, deviceID, attemptID string) (orchestration.RemoteAttemptReceipt, error) {
	peer, err := t.peerFor(deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	if err := t.client.Orchestration(ctx, peer, http.MethodGet, "attempts/"+attemptID, 10*time.Second, nil, &out); err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	return out, nil
}

func (t *daemonPeerOrchTransport) Cancel(ctx context.Context, deviceID string, req orchestration.RemoteCancelRequest) (orchestration.RemoteAttemptReceipt, error) {
	peer, err := t.peerFor(deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	if err := t.client.Orchestration(ctx, peer, http.MethodPost, "attempts/"+req.AttemptID+"/cancel", 10*time.Second, req, &out); err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	return out, nil
}

// daemonWorkbenchPaneControl adapts web.WorkbenchBackend to
// orchestration.WorkbenchPaneControl so executor adapters reuse and control
// real Workbench terminal/chat panes.
type daemonWorkbenchPaneControl struct {
	wb web.WorkbenchBackend
}

func (c daemonWorkbenchPaneControl) SessionState(ctx context.Context, sessionID string) (orchestration.WorkbenchPaneInfo, error) {
	if c.wb == nil || sessionID == "" {
		return orchestration.WorkbenchPaneInfo{}, nil
	}
	sess, err := c.wb.Get(ctx, sessionID)
	if err != nil {
		return orchestration.WorkbenchPaneInfo{}, err
	}
	dir := sess.WorkDir
	if dir == "" {
		dir = sess.Cwd
	}
	if dir == "" {
		dir = sess.Dir
	}
	exited := sess.State == "exited"
	busy := exited || sess.AgentState == "working" || sess.ResumePending
	return orchestration.WorkbenchPaneInfo{
		Exists:         true,
		Busy:           busy,
		Exited:         exited,
		Agent:          sess.Agent,
		AgentState:     sess.AgentState,
		Program:        sess.Program,
		WorkDir:        dir,
		ConversationID: sess.ConversationID,
	}, nil
}

func (c daemonWorkbenchPaneControl) TypeInput(ctx context.Context, sessionID, text string) error {
	if c.wb == nil {
		return fmt.Errorf("workbench backend unavailable")
	}
	return c.wb.TypeInput(ctx, sessionID, text)
}

func (c daemonWorkbenchPaneControl) KillSession(ctx context.Context, sessionID string) error {
	if c.wb == nil {
		return nil
	}
	return c.wb.Kill(ctx, sessionID)
}
