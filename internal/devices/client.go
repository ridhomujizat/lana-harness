package devices

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// AuthScheme is the Authorization header scheme for peer calls (API-MDV-040).
	AuthScheme = "Lana-Peer"
	// ControlTimeout bounds normal peer control requests.
	ControlTimeout = 10 * time.Second
)

// ErrPeerUnknown is returned on 401 peer_unknown (the other laptop unlinked).
var ErrPeerUnknown = errors.New("devices: peer rejected secret (peer_unknown)")

// ErrLaptopOffline is returned when a peer cannot be reached.
var ErrLaptopOffline = errors.New("devices: laptop is offline")

// HelloResponse is returned by GET /v1/peer/hello (API-MDV-041).
type HelloResponse struct {
	Lana       bool   `json:"lana"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Protocol   int    `json:"protocol"`
	CertSHA256 string `json:"cert_sha256,omitempty"`
	TSHost     string `json:"ts_host,omitempty"`
}

// StatusResponse is returned by GET /v1/peer/status (API-MDV-044).
type StatusResponse struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	Features     []string `json:"features"`
	Counts       Counts   `json:"counts"`
	AllowInbound bool     `json:"allow_inbound"`
	TSHost       string   `json:"ts_host,omitempty"`
	LANAddrs     []string `json:"lan_addrs,omitempty"`
	LANPort      int      `json:"lan_port,omitempty"`
}

// PairStartResponse is returned by POST /v1/peer/pair/start (API-MDV-042).
type PairStartResponse struct {
	RequestID string    `json:"request_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PairFinishResponse is returned by POST /v1/peer/pair/finish (API-MDV-043).
type PairFinishResponse struct {
	Secret string `json:"secret"`
	Peer   struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Host       string   `json:"host"`
		Version    string   `json:"version"`
		CertSHA256 string   `json:"cert_sha256,omitempty"`
		LANAddrs   []string `json:"lan_addrs,omitempty"`
		LANPort    int      `json:"lan_port,omitempty"`
	} `json:"peer"`
}

// RemoteToolSpec describes one MCP tool offered by a peer (API-MDV-046).
type RemoteToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// RemoteToolCaller identifies the calling agent in POST /v1/peer/tools/call.
type RemoteToolCaller struct {
	Laptop    string `json:"laptop"`
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
	CallID    string `json:"call_id"`
}

// RemoteToolRequest is the body of POST /v1/peer/tools/call (API-MDV-046).
type RemoteToolRequest struct {
	Tool     string           `json:"tool"`
	Input    json.RawMessage  `json:"input"`
	Caller   RemoteToolCaller `json:"caller"`
	TimeoutS int              `json:"-"`
}

// RefusalInfo describes a hardline refusal returned by the target laptop.
type RefusalInfo struct {
	Rule   string `json:"rule"`
	Tier   string `json:"tier"`
	Reason string `json:"reason"`
}

// RemoteToolResponse is the response of POST /v1/peer/tools/call (API-MDV-046).
type RemoteToolResponse struct {
	Output     string       `json:"output"`
	IsError    bool         `json:"is_error"`
	Truncated  bool         `json:"truncated"`
	DurationMS int64        `json:"duration_ms"`
	Refused    *RefusalInfo `json:"refused,omitempty"`
}

// KnowledgeHit is one hit from POST /v1/peer/knowledge/search (API-MDV-048).
type KnowledgeHit struct {
	Path    string  `json:"path"`
	Title   string  `json:"title"`
	Scope   string  `json:"scope"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

// KnowledgePage is returned by GET /v1/peer/knowledge/read (API-MDV-048).
type KnowledgePage struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Scope string `json:"scope"`
	Body  string `json:"body"`
}

// APIError is an error envelope returned by a peer daemon.
type APIError struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("peer error %d (%s)", e.Status, e.Code)
}

// Client calls peer routes on linked laptops with Authorization: Lana-Peer.
type Client struct {
	Store     *Store
	Paths     *PathManager
	HTTP      *http.Client // optional override for Tailscale requests in tests
	OnFailed  func(peerID string)
	OnUnknown func(peerID string)
}

// NewClient constructs a Client backed by store and paths.
func NewClient(store *Store, paths *PathManager) *Client {
	if paths == nil {
		paths = NewPathManager(store, nil)
	}
	return &Client{
		Store: store,
		Paths: paths,
	}
}

func (c *Client) tsTransport() http.RoundTripper {
	if c.HTTP != nil && c.HTTP.Transport != nil {
		return c.HTTP.Transport
	}
	return http.DefaultTransport
}

// Hello probes a Tailscale host with GET /v1/peer/hello (no peer secret).
func (c *Client) Hello(ctx context.Context, host string, timeout time.Duration) (HelloResponse, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	urlStr := "https://" + normalizeHost(host) + "/v1/peer/hello"
	return c.doHello(ctx, urlStr, c.tsTransport(), false)
}

// HelloLAN probes a LAN address ("ip:port") with GET /v1/peer/hello using TLS
// and verifies that the JSON cert_sha256 (if present) matches the actual TLS
// peer certificate presented during the handshake.
func (c *Client) HelloLAN(ctx context.Context, lanAddr string, timeout time.Duration) (HelloResponse, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	urlStr := "https://" + strings.TrimSpace(lanAddr) + "/v1/peer/hello"
	return c.doHello(ctx, urlStr, PairingLANTransport(timeout), true)
}

func (c *Client) doHello(ctx context.Context, urlStr string, tr http.RoundTripper, requireTLSCert bool) (HelloResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return HelloResponse{}, err
	}
	hc := &http.Client{Transport: tr}
	resp, err := hc.Do(req)
	if err != nil {
		return HelloResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return HelloResponse{}, parseAPIError(resp)
	}
	var out HelloResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return HelloResponse{}, err
	}
	if requireTLSCert {
		if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			return HelloResponse{}, errors.New("devices lan: peer presented no TLS certificate")
		}
		sum := sha256.Sum256(resp.TLS.PeerCertificates[0].Raw)
		actual := hex.EncodeToString(sum[:])
		if out.CertSHA256 != "" && subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(out.CertSHA256))), []byte(actual)) != 1 {
			return HelloResponse{}, errors.New("devices lan: reported certificate fingerprint does not match TLS certificate")
		}
		out.CertSHA256 = actual
	}
	return out, nil
}

// PairStart calls POST /v1/peer/pair/start on either a LAN address or a ts.net host.
// For LAN, certPin should be the SHA-256 fingerprint returned by HelloLAN.
func (c *Client) PairStart(ctx context.Context, targetURL string, isLAN bool, certPin string, from PairFrom) (PairStartResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	tr := c.tsTransport()
	if isLAN {
		if certPin != "" {
			tr = PinnedLANTransport(certPin, 3*time.Second)
		} else {
			tr = PairingLANTransport(3 * time.Second)
		}
	}
	var out PairStartResponse
	err := c.doJSON(ctx, http.Client{Transport: tr}, http.MethodPost, targetURL+"/v1/peer/pair/start", "", map[string]any{"from": from}, &out)
	return out, err
}

// PairFinish calls POST /v1/peer/pair/finish on either a LAN address or a ts.net host.
// For LAN, certPin should be the SHA-256 fingerprint captured during HelloLAN.
func (c *Client) PairFinish(ctx context.Context, targetURL string, isLAN bool, certPin string, in PairFinishInput) (PairFinishResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	tr := c.tsTransport()
	if isLAN {
		if certPin != "" {
			tr = PinnedLANTransport(certPin, 3*time.Second)
		} else {
			tr = PairingLANTransport(3 * time.Second)
		}
	}
	var out PairFinishResponse
	err := c.doJSON(ctx, http.Client{Transport: tr}, http.MethodPost, targetURL+"/v1/peer/pair/finish", "", in, &out)
	return out, err
}

// PairCancel notifies the target laptop best-effort that an outgoing pair was cancelled.
func (c *Client) PairCancel(ctx context.Context, targetURL string, isLAN bool, certPin, requestID string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tr := c.tsTransport()
	if isLAN {
		if certPin != "" {
			tr = PinnedLANTransport(certPin, 3*time.Second)
		} else {
			tr = PairingLANTransport(3 * time.Second)
		}
	}
	return c.doJSON(ctx, http.Client{Transport: tr}, http.MethodPost, targetURL+"/v1/peer/pair/cancel", "", map[string]any{"request_id": requestID}, nil)
}

// Status calls GET /v1/peer/status on peer using its configured path only.
func (c *Client) Status(ctx context.Context, peer Peer) (StatusResponse, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	start := time.Now()
	var out StatusResponse
	err := c.doPeerJSON(ctx, peer, http.MethodGet, "/v1/peer/status", nil, &out)
	return out, time.Since(start).Milliseconds(), err
}

// Disconnect notifies peer best-effort that this laptop disconnected so it can
// release any inbound LAN listener lease immediately.
func (c *Client) Disconnect(ctx context.Context, peer Peer) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.doPeerJSON(ctx, peer, http.MethodPost, "/v1/peer/disconnect", map[string]any{}, nil)
}

// Unlink calls POST /v1/peer/unlink best effort.
func (c *Client) Unlink(ctx context.Context, peer Peer) error {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	return c.doPeerJSON(ctx, peer, http.MethodPost, "/v1/peer/unlink", map[string]any{}, nil)
}

// Tools calls GET /v1/peer/tools (API-MDV-046).
func (c *Client) Tools(ctx context.Context, peer Peer) ([]RemoteToolSpec, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	var resp struct {
		Tools []RemoteToolSpec `json:"tools"`
	}
	if err := c.doPeerJSON(ctx, peer, http.MethodGet, "/v1/peer/tools", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Tools, nil
}

// CallTool calls POST /v1/peer/tools/call (API-MDV-046). It never retries a
// tool call that already started executing on the target laptop (REQ-MDV-054).
func (c *Client) CallTool(ctx context.Context, peer Peer, req RemoteToolRequest) (RemoteToolResponse, error) {
	timeout := 120*time.Second + 10*time.Second
	if req.TimeoutS > 0 {
		timeout = time.Duration(req.TimeoutS)*time.Second + 10*time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out RemoteToolResponse
	err := c.doPeerJSON(ctx, peer, http.MethodPost, "/v1/peer/tools/call", req, &out)
	if errors.Is(err, ErrLaptopOffline) {
		return RemoteToolResponse{}, ErrLaptopOffline
	}
	return out, err
}

// KnowledgeSearch calls POST /v1/peer/knowledge/search (API-MDV-048).
func (c *Client) KnowledgeSearch(ctx context.Context, peer Peer, query string, limit int) ([]KnowledgeHit, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var resp struct {
		Results []KnowledgeHit `json:"results"`
	}
	body := map[string]any{"query": query}
	if limit > 0 {
		body["limit"] = limit
	}
	if err := c.doPeerJSON(ctx, peer, http.MethodPost, "/v1/peer/knowledge/search", body, &resp); err != nil {
		return nil, err
	}
	return resp.Results, nil
}

// KnowledgeRead calls GET /v1/peer/knowledge/read?path=... (API-MDV-048).
func (c *Client) KnowledgeRead(ctx context.Context, peer Peer, path string) (KnowledgePage, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	var out KnowledgePage
	p := "/v1/peer/knowledge/read?path=" + url.QueryEscape(path)
	if err := c.doPeerJSON(ctx, peer, http.MethodGet, p, nil, &out); err != nil {
		return KnowledgePage{}, err
	}
	return out, nil
}

// CopyProvider calls POST /v1/peer/providers (API-MDV-047).
func (c *Client) CopyProvider(ctx context.Context, peer Peer, name string, cfg any, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ControlTimeout)
	defer cancel()
	var resp struct {
		Name string `json:"name"`
	}
	body := map[string]any{"name": name, "config": cfg, "key": key}
	if err := c.doPeerJSON(ctx, peer, http.MethodPost, "/v1/peer/providers", body, &resp); err != nil {
		return "", err
	}
	return resp.Name, nil
}

// memoryPath is the prefix of the shared memory routes (spec 97). They run
// whether or not the owner connected the laptop.
const memoryPath = "/v1/peer/memory/"

// workPath is the prefix of the task step routes (spec 99).
const workPath = "/v1/peer/orchestration/"

// Memory calls POST /v1/peer/memory/<step>. A failure does not disconnect the
// laptop, since terminals and chats have their own checks.
func (c *Client) Memory(ctx context.Context, peer Peer, step string, timeout time.Duration, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.doPeerJSON(ctx, peer, http.MethodPost, memoryPath+step, in, out)
}

// Orchestration calls /v1/peer/orchestration/<step> on a linked peer (spec 99).
func (c *Client) Orchestration(ctx context.Context, peer Peer, method, step string, timeout time.Duration, in, out any) error {
	if timeout <= 0 {
		timeout = ControlTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.doPeerJSON(ctx, peer, method, "/v1/peer/orchestration/"+strings.TrimPrefix(step, "/"), in, out)
}

// OrchestrationStream sends or reads a file on a peer orchestration route. The
// caller closes the body of the answer.
func (c *Client) OrchestrationStream(ctx context.Context, peer Peer, method, step string, body io.Reader) (io.ReadCloser, error) {
	resp, err := c.orchestrationDo(ctx, peer, method, step, body, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// OrchestrationRange reads a file from offset on, when the file on the peer still
// has this tag. Else it reads the whole file. It returns where the body starts.
func (c *Client) OrchestrationRange(ctx context.Context, peer Peer, step string, offset int64, tag string) (body io.ReadCloser, from int64, now string, err error) {
	header := http.Header{}
	if offset > 0 && tag != "" {
		header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		header.Set("If-Range", tag)
	}
	resp, err := c.orchestrationDo(ctx, peer, http.MethodGet, step, nil, header)
	var refused *APIError
	if errors.As(err, &refused) && refused.Status == http.StatusRequestedRangeNotSatisfiable {
		return nil, 0, "", errors.New("the part of the file here does not fit")
	}
	if err != nil {
		return nil, 0, "", err
	}
	if resp.StatusCode == http.StatusPartialContent {
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
			_ = resp.Body.Close()
			return nil, 0, "", errors.New("the other laptop sent another part of the file")
		}
		from = offset
	}
	return resp.Body, from, resp.Header.Get("ETag"), nil
}

func (c *Client) orchestrationDo(ctx context.Context, peer Peer, method, step string, body io.Reader, header http.Header) (*http.Response, error) {
	ep, err := c.Paths.BestEndpoint(peer)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLaptopOffline, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, ep.BaseURL+"/v1/peer/orchestration/"+strings.TrimPrefix(step, "/"), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", AuthScheme+" "+peer.SecretOut)
	hc := http.Client{Transport: ep.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLaptopOffline, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer func() { _ = resp.Body.Close() }()
		return nil, parseAPIError(resp)
	}
	return resp, nil
}

// Transport returns the endpoint (base URL + RoundTripper) for proxying to peer.
func (c *Client) Transport(peer Peer) (Endpoint, error) {
	return c.Paths.BestEndpoint(peer)
}

func (c *Client) doPeerJSON(ctx context.Context, peer Peer, method, path string, body, out any) error {
	cands := c.Paths.Candidates(peer)
	if len(cands) == 0 {
		if c.OnFailed != nil && !strings.HasPrefix(path, memoryPath) && !strings.HasPrefix(path, workPath) {
			c.OnFailed(peer.ID)
		}
		return ErrLaptopOffline
	}
	var lastErr error
	// For non-idempotent tool calls, never retry across candidates.
	isToolCall := path == "/v1/peer/tools/call"
	for _, ep := range cands {
		err := c.doJSON(ctx, http.Client{Transport: ep.Transport}, method, ep.BaseURL+path, peer.SecretOut, body, out)
		if err == nil {
			c.Paths.Remember(peer.ID, ep)
			return nil
		}
		if errors.Is(err, ErrPeerUnknown) {
			if c.OnUnknown != nil {
				c.OnUnknown(peer.ID)
			}
			return ErrPeerUnknown
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			// Server answered — path works.
			c.Paths.Remember(peer.ID, ep)
			return err
		}
		lastErr = err
		if isToolCall {
			break
		}
	}
	// Status polls are managed by Monitor.recordFailure (OfflineThreshold = 3);
	// do not immediately disconnect on a single poll failure. A task step asks
	// again by itself, so one failed call does not end the link either.
	if c.OnFailed != nil && path != "/v1/peer/disconnect" && path != "/v1/peer/status" && !strings.HasPrefix(path, memoryPath) && !strings.HasPrefix(path, workPath) {
		c.OnFailed(peer.ID)
	}
	if lastErr != nil {
		return fmt.Errorf("%w: %v", ErrLaptopOffline, lastErr)
	}
	return ErrLaptopOffline
}

func (c *Client) doJSON(ctx context.Context, hc http.Client, method, urlStr, secret string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, urlStr, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if secret != "" {
		req.Header.Set("Authorization", AuthScheme+" "+secret)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		ae := parseAPIError(resp)
		if ae.Code == "peer_unknown" {
			return ErrPeerUnknown
		}
		return ae
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseAPIError(resp)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func parseAPIError(resp *http.Response) *APIError {
	ae := &APIError{Status: resp.StatusCode}
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&env); err == nil && env.Error.Code != "" {
		ae.Code = env.Error.Code
		ae.Message = env.Error.Message
		ae.Details = env.Error.Details
	}
	return ae
}
