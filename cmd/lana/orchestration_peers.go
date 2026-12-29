package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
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

func (t *daemonPeerOrchTransport) peerFor(ctx context.Context, deviceID string) (devices.Peer, error) {
	if t.store == nil || t.client == nil {
		return devices.Peer{}, orchestration.ErrDeviceOffline
	}
	peer, ok := t.store.FindByID(deviceID)
	if !ok {
		return devices.Peer{}, fmt.Errorf("%w: device %q is not linked", orchestration.ErrDeviceOffline, deviceID)
	}
	if t.monitor != nil {
		t.monitor.Reconnect(ctx, deviceID) // A broken link comes back by itself while a step needs it.
		st, found := t.monitor.Get(deviceID)
		if !found || !st.Connected || st.Status != "online" {
			return devices.Peer{}, fmt.Errorf("%w: device %q is offline", orchestration.ErrDeviceOffline, peer.Name)
		}
	}
	return peer, nil
}

func (t *daemonPeerOrchTransport) Capabilities(ctx context.Context, deviceID string) (orchestration.RemoteCapabilities, error) {
	peer, err := t.peerFor(ctx, deviceID)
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
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	err = t.client.Orchestration(ctx, peer, http.MethodPost, "dispatch", 30*time.Second, req, &out)
	return out, peerAnswer(err)
}

// peerAnswer keeps the reason of a laptop that answered no. Nothing runs there
// then, except that a conflict can mean it already does.
func peerAnswer(err error) error {
	var refusal *devices.APIError
	if !errors.As(err, &refusal) || refusal.Status >= 500 {
		return err
	}
	base := orchestration.ErrForbidden
	switch refusal.Status {
	case http.StatusNotFound:
		base = orchestration.ErrNotFound
	case http.StatusConflict:
		base = orchestration.ErrControlConflict
	}
	return &orchestration.CodedError{Err: base, Code: refusal.Code, Message: refusal.Error()}
}

// Laptops asks every online laptop that accepts work what it can run.
func (t *daemonPeerOrchTransport) Laptops(ctx context.Context) []orchestration.RemoteCapabilities {
	if t.monitor == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	online := t.monitor.Online()
	found := make([]orchestration.RemoteCapabilities, len(online))
	var wg sync.WaitGroup
	for i, p := range online {
		wg.Go(func() {
			if caps, err := t.Capabilities(ctx, p.ID); err == nil {
				caps.DeviceID, caps.DeviceName = p.ID, p.Name
				found[i] = caps
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(found, func(c orchestration.RemoteCapabilities) bool { return c.DeviceID == "" })
}

func (t *daemonPeerOrchTransport) HaveCommits(ctx context.Context, deviceID, project string) ([]string, error) {
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Commits []string `json:"commits"`
	}
	err = t.client.Orchestration(ctx, peer, http.MethodGet, "commits/"+url.PathEscape(project), 10*time.Second, nil, &out)
	return out.Commits, peerAnswer(err)
}

func (t *daemonPeerOrchTransport) SendCommits(ctx context.Context, deviceID string, b orchestration.CommitBundle, r io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, commitTransferTimeout)
	defer cancel()
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return err
	}
	step := "commits/" + url.PathEscape(b.Project) + "/" + url.PathEscape(b.Attempt) + "/" + url.PathEscape(b.Commit) + partQuery(b.Part)
	body, err := t.client.OrchestrationStream(ctx, peer, http.MethodPut, step, r)
	if err != nil {
		return peerAnswer(err)
	}
	return body.Close()
}

func (t *daemonPeerOrchTransport) SendProof(ctx context.Context, deviceID string, p orchestration.ProofFile, r io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, commitTransferTimeout)
	defer cancel()
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return err
	}
	step := "proof/" + url.PathEscape(p.Project) + "/" + url.PathEscape(p.Attempt) + "/" + url.PathEscape(p.ID) + partQuery(p.Part)
	body, err := t.client.OrchestrationStream(ctx, peer, http.MethodPut, step, r)
	if err != nil {
		return peerAnswer(err)
	}
	return body.Close()
}

// partQuery tells an up-to-date Lana which part of the file comes. An older one
// ignores it and gets the whole file.
func partQuery(p orchestration.FilePart) string {
	if p.Digest == "" {
		return ""
	}
	return fmt.Sprintf("?offset=%d&size=%d&digest=%s", p.Offset, p.Size, p.Digest)
}

func (t *daemonPeerOrchTransport) ReceivedPart(ctx context.Context, deviceID, project, attempt, digest string) (int64, error) {
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return 0, err
	}
	var out struct {
		Received int64 `json:"received"`
	}
	step := "parts/" + url.PathEscape(project) + "/" + url.PathEscape(attempt) + "/" + url.PathEscape(digest)
	err = t.client.Orchestration(ctx, peer, http.MethodGet, step, 10*time.Second, nil, &out)
	return out.Received, peerAnswer(err)
}

func (t *daemonPeerOrchTransport) ReceiveCommits(ctx context.Context, deviceID, attemptID string, offset int64, tag string) (io.ReadCloser, int64, string, error) {
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return nil, 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, commitTransferTimeout)
	body, from, now, err := t.client.OrchestrationRange(ctx, peer, "attempts/"+url.PathEscape(attemptID)+"/commits", offset, tag)
	if err != nil {
		cancel()
		return nil, 0, "", peerAnswer(err)
	}
	return &timedBody{ReadCloser: body, cancel: cancel}, from, now, nil
}

const commitTransferTimeout = 30 * time.Minute

type timedBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *timedBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (t *daemonPeerOrchTransport) AttemptStatus(ctx context.Context, deviceID, attemptID string) (orchestration.RemoteAttemptReceipt, error) {
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	if err := t.client.Orchestration(ctx, peer, http.MethodGet, "attempts/"+attemptID, 10*time.Second, nil, &out); err != nil {
		return orchestration.RemoteAttemptReceipt{}, peerAnswer(err)
	}
	return out, nil
}

func (t *daemonPeerOrchTransport) Cancel(ctx context.Context, deviceID string, req orchestration.RemoteCancelRequest) (orchestration.RemoteAttemptReceipt, error) {
	peer, err := t.peerFor(ctx, deviceID)
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, err
	}
	var out orchestration.RemoteAttemptReceipt
	if err := t.client.Orchestration(ctx, peer, http.MethodPost, "attempts/"+req.AttemptID+"/cancel", 10*time.Second, req, &out); err != nil {
		return orchestration.RemoteAttemptReceipt{}, peerAnswer(err)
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
