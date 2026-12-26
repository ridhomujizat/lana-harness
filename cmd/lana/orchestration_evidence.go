package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/devices"
)

func (t *daemonPeerOrchTransport) ReadEvidence(ctx context.Context, device, path string) (io.ReadCloser, error) {
	peer, err := t.peerFor(ctx, device)
	if err != nil {
		return nil, err
	}
	ep, err := t.client.Transport(peer)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", devices.AuthScheme+" "+peer.SecretOut)
	client := http.Client{Transport: ep.Transport, Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("evidence transfer returned %d", resp.StatusCode)
	}
	return resp.Body, nil
}
func (t *daemonPeerOrchTransport) ReleaseEvidence(ctx context.Context, device, attempt string) error {
	peer, err := t.peerFor(ctx, device)
	if err != nil {
		return err
	}
	return t.client.Orchestration(ctx, peer, http.MethodDelete, "attempts/"+url.PathEscape(attempt)+"/evidence", 10*time.Second, nil, nil)
}
